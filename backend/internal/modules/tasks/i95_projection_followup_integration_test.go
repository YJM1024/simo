package tasks_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	coretask "simo/internal/core/task"
)

func TestIntegrationI95ProjectionFollowupEvidenceAndRejectionCommitAtomically(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("决策历史")
	ctx := t.Context()
	sourceMessage(t, s, owner, "original-input", "需要核对剩余预算", 1)
	planned := followupInput(owner, "original-input")
	planned.Authorized, planned.AuthorizationText = false, ""
	pending, err := s.tasks.ProposeFollowup(ctx, planned)
	if err != nil || pending.Status != "pending" || pending.PlanID == "" {
		t.Fatalf("new evidence did not produce a pending approval: %+v (%v)", pending, err)
	}
	readPlan := func() coretask.TaskPlan {
		t.Helper()
		read, err := s.tasks.GetTaskPlan(ctx, owner, pending.PlanID)
		if err != nil {
			t.Fatal(err)
		}
		return read
	}
	before := readPlan()
	sourceMessage(t, s, owner, "extra-input", "第二份核对清单", 2)
	extra := planned
	extra.SourceMessageID, extra.Summary = "extra-input", "追加明细 U-917"
	for _, failure := range []struct{ name, table, condition string }{
		{"draft plan write unavailable", "task_plans", ""},
		{"visible notice write unavailable", "messages", " WHEN OLD.id = '" + before.PlanMessageID + "'"},
	} {
		t.Run(failure.name, func(t *testing.T) {
			planSQL(t, s, "CREATE TRIGGER i95_refuse_evidence BEFORE UPDATE ON "+failure.table+failure.condition+" BEGIN SELECT RAISE(ABORT,'evidence unavailable'); END")
			if _, err := s.tasks.ProposeFollowup(ctx, extra); err == nil {
				t.Fatal("evidence became visible without a completed projection write")
			}
			planSQL(t, s, "DROP TRIGGER i95_refuse_evidence")
			if views := followupsOn(t, s, owner); len(views) != 1 || views[0].ID != pending.ID {
				t.Fatalf("pending history changed on rollback: %v", views)
			}
			if after := readPlan(); !reflect.DeepEqual(after, before) {
				t.Fatalf("approval noticed half of an uncommitted update: before=%+v after=%+v", before, after)
			}
		})
	}
	accepted, err := s.tasks.ProposeFollowup(ctx, extra)
	if err != nil || accepted.PlanID != pending.PlanID || accepted.SourceMessageID != "extra-input" {
		t.Fatalf("retry did not reuse original approval: %+v (%v)", accepted, err)
	}
	if read := readPlan(); !reflect.DeepEqual(read.PlanSteps, []string{planned.Summary, extra.Summary}) {
		t.Fatalf("approval card lost old or new facts: %+v", read)
	}
	if count := s.number("SELECT COUNT(*) FROM messages WHERE id=? AND instr(text,'U-917')>0", before.PlanMessageID); count != 1 {
		t.Fatalf("supplement did not reach visible notice: %d", count)
	}

	// A later, distinct source message can cite a fact already displayed on
	// the pending card. Keep its provenance without duplicating that fact.
	sourceMessage(t, s, owner, "repeated-evidence", "另一条线索引用了首份清单", 3)
	again := planned
	again.SourceMessageID = "repeated-evidence"
	referenced, err := s.tasks.ProposeFollowup(ctx, again)
	if err != nil || referenced.ID == pending.ID || referenced.PlanID != pending.PlanID || referenced.SourceMessageID != again.SourceMessageID {
		t.Fatalf("separate source did not retain its provenance on the original approval: %+v (%v)", referenced, err)
	}
	if current := readPlan(); !reflect.DeepEqual(current.PlanSteps, []string{planned.Summary, extra.Summary}) {
		t.Fatalf("repeated evidence was duplicated on the user confirmation card: %+v", current)
	}

	route := "/api/sessions/" + owner + "/task-plans/" + pending.PlanID
	planSQL(t, s, `CREATE TRIGGER i95_refuse_decision BEFORE UPDATE ON session_followups WHEN NEW.status='rejected'
		BEGIN SELECT RAISE(ABORT,'decision write unavailable'); END`)
	s.request("POST", route+"/reject", map[string]string{"reason": "保持在原会话"}, 500)
	if read := readPlan(); read.Status != "pending" {
		t.Fatalf("plan escaped rejected-relation rollback: %+v", read)
	}
	for _, row := range followupsOn(t, s, owner) {
		if row.Status != "pending" || row.TaskID != "" || row.ChildSessionID != "" {
			t.Fatalf("uncommitted decision changed history: %+v", row)
		}
	}
	planSQL(t, s, "DROP TRIGGER i95_refuse_decision")
	rejected := s.request("POST", route+"/reject", map[string]string{"reason": "撤回分工"}, 200).Plan
	if rejected == nil || rejected.Status != "rejected" || rejected.RejectedReason != "撤回分工" {
		t.Fatalf("successful decision not readable: %+v", rejected)
	}
	sourceMessage(t, s, owner, "late-evidence", "追加，不构成授权", time.Now().Add(time.Second).UnixMilli())
	extra.SourceMessageID = "late-evidence"
	late, err := s.tasks.ProposeFollowup(ctx, extra)
	if err != nil || late.Status != "rejected" || late.PlanID != pending.PlanID || late.TaskID != "" {
		t.Fatalf("a rejected issue was revived by evidence alone: %+v (%v)", late, err)
	}
	if n := s.number("SELECT COUNT(*) FROM sessions WHERE parent_id=?", owner); n != 0 {
		t.Fatalf("rejected issue created a child: %d", n)
	}
}

func TestIntegrationI95ProjectionFollowupCanReadArchivedChildAndRecoverCatalogue(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("历史审计线索")
	sourceMessage(t, s, owner, "initial-grant", explicitGrant, 1)
	request := followupInput(owner, "initial-grant")
	resolved, err := s.tasks.ProposeFollowup(t.Context(), request)
	if err != nil || resolved.ChildSessionID == "" || resolved.TaskID == "" {
		t.Fatalf("authorized proposal failed: %+v (%v)", resolved, err)
	}
	// Independent session archive requires no active task. Update via the normal
	// task action before archiving to retain the source reference and readable child.
	s.request("POST", "/api/sessions/"+resolved.ChildSessionID+"/tasks/"+resolved.TaskID+"/cancel", nil, 200)
	s.request("POST", "/api/sessions/"+resolved.ChildSessionID+"/archive", nil, 200)
	route := "/api/sessions/" + resolved.ChildSessionID + "/followups"
	i95TaskHTTP(t, s, "GET", "/api/sessions/unknown-for-followup/followups", "", http.StatusNotFound, nil)
	current := followupsOn(t, s, resolved.ChildSessionID)
	if len(current) != 1 || current[0].TaskID != resolved.TaskID || current[0].SourceMessageID != "initial-grant" {
		t.Fatalf("archived child lost its follow-up relationship: %+v", current)
	}
	planSQL(t, s, "ALTER TABLE session_followups RENAME TO unavailable_followup_catalogue")
	failed := i95TaskHTTP(t, s, "GET", route, "", http.StatusInternalServerError, nil)
	var body map[string]json.RawMessage
	if err := json.Unmarshal(failed.Body.Bytes(), &body); err != nil || body["followups"] != nil || strings.Contains(failed.Body.String(), resolved.Summary) {
		t.Fatalf("fault returned partial follow-up history: %s (%v)", failed.Body, err)
	}
	if _, err := s.tasks.ProposeFollowup(t.Context(), request); err == nil {
		t.Fatal("idempotency cannot be established without catalogue")
	}
	planSQL(t, s, "ALTER TABLE unavailable_followup_catalogue RENAME TO session_followups")
	planSQL(t, s, "ALTER TABLE session_followups RENAME TO complete_followup_catalogue")
	planSQL(t, s, "CREATE TABLE session_followups AS SELECT * FROM complete_followup_catalogue")
	planSQL(t, s, "UPDATE session_followups SET title=NULL WHERE id=?", resolved.ID)
	malformed := i95TaskHTTP(t, s, "GET", route, "", http.StatusInternalServerError, nil)
	if strings.Contains(malformed.Body.String(), resolved.ID) {
		t.Fatalf("scan error exposed relationship: %s", malformed.Body)
	}
	planSQL(t, s, "DROP TABLE session_followups")
	planSQL(t, s, "ALTER TABLE complete_followup_catalogue RENAME TO session_followups")
	if fixed := followupsOn(t, s, resolved.ChildSessionID); !reflect.DeepEqual(fixed, current) {
		t.Fatalf("catalogue recovery changed visible history: %+v / %+v", fixed, current)
	}
	replayed, err := s.tasks.ProposeFollowup(t.Context(), request)
	if err != nil || replayed.ID != resolved.ID || replayed.TaskID != resolved.TaskID {
		t.Fatalf("restored idempotent request produced different work: %+v (%v)", replayed, err)
	}
}

func TestIntegrationI95ProjectionConfirmedFollowupLeavesNoChildUntilPublicationCommits(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("批准分工落盘")
	sourceMessage(t, s, owner, "initial", "发现付款记录需要进一步核对", 1)
	proposal := followupInput(owner, "initial")
	proposal.Authorized, proposal.AuthorizationText = false, ""
	pending, err := s.tasks.ProposeFollowup(t.Context(), proposal)
	if err != nil || pending.PlanID == "" {
		t.Fatalf("could not prepare pending follow-up: %+v (%v)", pending, err)
	}
	uri := "/api/sessions/" + owner + "/task-plans/" + pending.PlanID
	beforeEvents := s.number("SELECT COUNT(*) FROM events")
	for _, downgrade := range []struct{ label, op, table, filter string }{
		{"child creation", "INSERT", "sessions", " WHEN NEW.parent_id='" + owner + "'"},
		{"child specification", "INSERT", "specs", ""},
		{"task storage", "INSERT", "tasks", ""},
		{"responsible actor", "UPDATE", "tasks", " WHEN NEW.executor_agent_id<>''"},
		{"task steps", "INSERT", "task_steps", ""},
		{"visible task card", "INSERT", "messages", " WHEN NEW.category='task'"},
		{"approved relation", "UPDATE", "session_followups", " WHEN NEW.status='active'"},
	} {
		t.Run(downgrade.label, func(t *testing.T) {
			planSQL(t, s, "CREATE TRIGGER i95_refuse_handoff BEFORE "+downgrade.op+" ON "+downgrade.table+downgrade.filter+" BEGIN SELECT RAISE(ABORT,'unavailable follow-up storage'); END")
			s.request("POST", uri+"/confirm", nil, 500)
			planSQL(t, s, "DROP TRIGGER i95_refuse_handoff")
			read := s.request("GET", uri, nil, 200).Plan
			if read == nil || read.Status != "pending" || len(read.TaskIDs) != 0 || len(read.ChildSessionIDs) != 0 {
				t.Fatalf("failed approval persisted derived identities: %+v", read)
			}
			for _, query := range []string{
				"SELECT COUNT(*) FROM sessions WHERE parent_id=?",
				"SELECT COUNT(*) FROM tasks WHERE session_id IN (SELECT id FROM sessions WHERE parent_id=?)",
				"SELECT COUNT(*) FROM specs WHERE session_id IN (SELECT id FROM sessions WHERE parent_id=?)",
				"SELECT COUNT(*) FROM session_followups WHERE source_session_id=? AND status<>'pending'",
			} {
				if n := s.number(query, owner); n != 0 {
					t.Fatalf("amended follow-up storage after failure (%s): %d", query, n)
				}
			}
			if now := s.number("SELECT COUNT(*) FROM events"); now != beforeEvents {
				t.Fatalf("published events for uncommitted child: %d vs %d", now, beforeEvents)
			}
		})
	}
	approved := s.request("POST", uri+"/confirm", nil, 200).Plan
	if approved == nil || approved.Status != "confirmed" || len(approved.TaskIDs) != 1 || len(approved.ChildSessionIDs) != 1 {
		t.Fatalf("same pending approval did not recover after restoring storage: %+v", approved)
	}
	child := approved.ChildSessionIDs[0]
	project := s.request("GET", "/api/sessions/"+child+"/tasks/"+approved.TaskIDs[0], nil, 200).Task
	if project.ID != approved.TaskIDs[0] || project.SessionID != child || len(project.Inputs) != 2 || !strings.Contains(project.Inputs[1], "/initial") {
		t.Fatalf("recovered task doesn't carry approved scope: %+v", project)
	}
}

func TestIntegrationI95ProjectionFollowupApprovalReusesMatchingChildCreatedAfterProposal(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("分工复用")
	sourceMessage(t, s, owner, "invoice", "核对剩余对账单", 1)
	request := followupInput(owner, "invoice")
	request.Authorized, request.AuthorizationText = false, ""
	follow, err := s.tasks.ProposeFollowup(t.Context(), request)
	if err != nil || follow.PlanID == "" || follow.ChildSessionID != "" {
		t.Fatalf("expected pending without a destination: %+v (%v)", follow, err)
	}
	manual, err := s.sessions.Create(t.Context(), owner, request.Title)
	if err != nil {
		t.Fatal(err)
	}
	uri := "/api/sessions/" + owner + "/task-plans/" + follow.PlanID
	first := s.request("POST", uri+"/confirm", nil, 200).Plan
	second := s.request("POST", uri+"/confirm", nil, 200).Plan
	if first == nil || second == nil || len(first.TaskIDs) != 1 ||
		!reflect.DeepEqual(first.ChildSessionIDs, []string{manual.ID}) ||
		!reflect.DeepEqual(first.TaskIDs, second.TaskIDs) || s.number("SELECT COUNT(*) FROM sessions WHERE parent_id=?", owner) != 1 {
		t.Fatalf("approval cloned the already-owned destination: first=%+v replay=%+v", first, second)
	}
	if history := followupsOn(t, s, manual.ID); len(history) != 1 || history[0].ID != follow.ID || history[0].TaskID != first.TaskIDs[0] {
		t.Fatalf("existing child did not inherit the correct relation: %+v", history)
	}
}

func TestIntegrationI95ProjectionFollowupFromUnapprovedRunningTaskRemainsPending(t *testing.T) {
	started := make(chan coretask.Task, 1)
	s := newTaskSite(t, executionFunc(func(ctx context.Context, request coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		started <- request.Task
		<-ctx.Done()
		return coretask.ExecutionResult{}, ctx.Err()
	}))
	owner := s.child("未批准来源")
	live := s.launch(owner)
	select {
	case running := <-started:
		if running.ID != live.ID || running.Status != coretask.StatusRunning {
			t.Fatalf("worker received the wrong running task: %+v", running)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("submitted task did not reach the worker")
	}
	request := followupInput(owner, "")
	request.SourceTaskID, request.Attempt, request.EventID = live.ID, live.Attempt, "received-evidence"
	follow, err := s.tasks.ProposeFollowup(t.Context(), request)
	if err != nil || follow.Status != "pending" || follow.TaskID != "" || follow.PlanID == "" {
		t.Fatalf("running task gained authorization from its own tool parameters: %+v (%v)", follow, err)
	}
	if n := s.number("SELECT COUNT(*) FROM sessions WHERE parent_id=?", owner); n != 0 {
		t.Fatalf("unapproved follow-up created a destination: %d", n)
	}
	request.Attempt++
	request.EventID = "next-attempt"
	if other, err := s.tasks.ProposeFollowup(t.Context(), request); err == nil || other.ID != "" {
		t.Fatalf("ineligible task attempt entered the same user's history: %+v (%v)", other, err)
	}
	if views := followupsOn(t, s, owner); len(views) != 1 || views[0].ID != follow.ID {
		t.Fatalf("attempt validation altered pending follow-up: %+v", views)
	}
}

func TestIntegrationI95ProjectionFollowupContinuesOnlyAfterRejectedPlanHistoryIsReadable(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("恢复决策日志")
	sourceMessage(t, s, owner, "proposal", "需要确认发票来源", 1)
	proposal := followupInput(owner, "proposal")
	proposal.Authorized, proposal.AuthorizationText = false, ""
	prior, err := s.tasks.ProposeFollowup(t.Context(), proposal)
	if err != nil || prior.PlanID == "" {
		t.Fatalf("proposal = %+v (%v)", prior, err)
	}
	rejectRoute := "/api/sessions/" + owner + "/task-plans/" + prior.PlanID + "/reject"
	answer := s.request("POST", rejectRoute, map[string]string{"reason": "未看到完整来源"}, 200).Plan
	if answer == nil || answer.Status != "rejected" {
		t.Fatalf("reject = %+v", answer)
	}
	// A user's later explicit approval cannot be interpreted without reading
	// the former decision's time and ownership. Lose only that storage index.
	sourceMessage(t, s, owner, "later-approval", explicitGrant, time.Now().Add(time.Second).UnixMilli())
	next := followupInput(owner, "later-approval")
	planSQL(t, s, "ALTER TABLE task_plans RENAME TO unavailable_decision_history")
	if _, err := s.tasks.ProposeFollowup(t.Context(), next); err == nil {
		t.Fatal("new approval applied without being able to validate prior decision")
	}
	log := followupsOn(t, s, owner)
	if len(log) != 1 || log[0].ID != prior.ID || log[0].Status != "rejected" ||
		s.number("SELECT COUNT(*) FROM sessions WHERE parent_id=?", owner) != 0 {
		t.Fatalf("unavailable decision catalog changed the observed history: %+v", log)
	}
	planSQL(t, s, "ALTER TABLE unavailable_decision_history RENAME TO task_plans")
	accepted, err := s.tasks.ProposeFollowup(t.Context(), next)
	if err != nil || accepted.Status != "active" || accepted.ChildSessionID == "" || accepted.TaskID == "" {
		t.Fatalf("user's fresh approval did not work after storage restored: %+v (%v)", accepted, err)
	}
	if after := followupsOn(t, s, owner); len(after) != 2 || after[0].Status != "rejected" || after[1].Status != "active" {
		t.Fatalf("new decision erased earlier history or was lost: %+v", after)
	}
}
