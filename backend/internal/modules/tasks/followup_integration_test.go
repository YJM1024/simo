package tasks_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/core/store"
	coretask "simo/internal/core/task"
	"simo/internal/modules/tasks"
	"simo/internal/platform/sqlite"
)

const explicitGrant = "我授权你在本次预算核查中自行创建或复用子会话跟进"

func seedFollowup(t *testing.T, s *taskSite, q string, args ...any) {
	t.Helper()
	if err := s.db.Write(s.ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(s.ctx, q, args...); return err }); err != nil {
		t.Fatal(err)
	}
}

func sourceMessage(t *testing.T, s *taskSite, session, id, text string, at int64) {
	t.Helper()
	seedFollowup(t, s, "INSERT INTO messages(id,session_id,role,text,at,status) VALUES(?,?,'user',?,?,'done')", id, session, text, at)
}

func followupInput(parent, msg string) coretask.FollowupRequest {
	return coretask.FollowupRequest{SourceSessionID: parent, SourceMessageID: msg, IssueKey: "  BUDGET  2026 ", Title: "差额凭证核对", Summary: "核对报销与预算的两万元差额", AuthorizationText: explicitGrant, Authorized: true}
}

func followupsOn(t *testing.T, s *taskSite, session string) []coretask.Followup {
	t.Helper()
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sessions/"+session+"/followups", nil))
	if w.Code != 200 {
		t.Fatalf("%d: %s", w.Code, w.Body.String())
	}
	var result struct{ Followups []coretask.Followup }
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result.Followups
}

func TestIntegrationFollowupsConcurrentReplayAndOwnership(t *testing.T) {
	s := newTaskSite(t, nil)
	parent := s.child("预算核对工作")
	seedFollowup(t, s, "UPDATE sessions SET owner_agent_id='agent:auditor' WHERE id=?", parent)
	sourceMessage(t, s, parent, "budget-1", explicitGrant, 1)
	req := followupInput(parent, "budget-1")
	const clients = 12
	out := make([]coretask.Followup, clients)
	errs := make([]error, clients)
	var wg sync.WaitGroup
	for i := range out {
		wg.Add(1)
		go func(i int) { defer wg.Done(); out[i], errs[i] = s.tasks.ProposeFollowup(s.ctx, req) }(i)
	}
	wg.Wait()
	first := out[0]
	for i, f := range out {
		if errs[i] != nil || f != first || f.Status != "active" || f.TaskID == "" || f.ChildSessionID == "" {
			t.Fatalf("delivery %d: %+v err=%v", i, f, errs[i])
		}
	}
	// Open a new service object, with no in-memory attempt/issue state, on the same store.
	resumed := tasks.New(store.New(s.db), eventlog.New(store.New(s.db)), nil, nil)
	f, err := resumed.ProposeFollowup(s.ctx, req)
	if err != nil || f != first {
		t.Fatalf("replayed after service restart: %+v, %v", f, err)
	}
	if n := s.number("SELECT count(*) FROM tasks WHERE session_id=?", first.ChildSessionID); n != 1 {
		t.Fatal(n)
	}
	if n := s.number("SELECT count(*) FROM sessions WHERE id=? AND parent_id=? AND owner_agent_id='agent:auditor'", first.ChildSessionID, parent); n != 1 {
		t.Fatal(n)
	}
	task, err := s.tasks.Get(s.ctx, first.TaskID)
	if err != nil || task.ExecutorAgentID != "agent:auditor" || len(task.Inputs) != 2 || task.Inputs[0] != req.Summary {
		t.Fatalf("%+v %v", task, err)
	}
	if len(followupsOn(t, s, parent)) != 1 || len(followupsOn(t, s, first.ChildSessionID)) != 1 || len(followupsOn(t, s, "main")) != 0 {
		t.Fatal("unexpected source/child/root visibility")
	}
	if n := s.number("SELECT COUNT(*) FROM messages WHERE session_id='main'"); n != 0 {
		t.Fatal(n)
	}
	if n := s.number("SELECT COUNT(*) FROM tasks WHERE session_id IN ('main',?)", parent); n != 0 {
		t.Fatal(n)
	}
	if n := s.number("SELECT COUNT(*) FROM turns WHERE session_id='main'"); n != 0 {
		t.Fatal(n)
	}

	// A distinct update on the live issue is visible inside the existing child, without a second task.
	sourceMessage(t, s, parent, "budget-2", "收到凭证 Q-220", 2)
	req.SourceMessageID, req.Summary = "budget-2", "收到凭证 Q-220"
	f, err = s.tasks.ProposeFollowup(s.ctx, req)
	if err != nil || f.ChildSessionID != first.ChildSessionID || f.TaskID != first.TaskID || f.ID == first.ID {
		t.Fatalf("%+v %v", f, err)
	}
	if n := s.number("SELECT count(*) FROM messages WHERE session_id=? AND task_id=? AND text LIKE '%Q-220%'", f.ChildSessionID, f.TaskID); n != 1 {
		t.Fatal(n)
	}
}

func TestIntegrationFollowupsApprovalReuseAndBoundaries(t *testing.T) {
	s := newTaskSite(t, nil)
	parent := s.child("检查预算")
	child, err := s.sessions.Create(s.ctx, parent, "差额凭证核对")
	if err != nil {
		t.Fatal(err)
	}
	other := s.child("其他事项")
	sourceMessage(t, s, parent, "m-1", "发现两万元差额", 1)
	req := followupInput(parent, "m-1")
	req.ExistingChildID = other
	if _, err = s.tasks.ProposeFollowup(s.ctx, req); err == nil {
		t.Fatal("unrelated session accepted")
	}
	req.ExistingChildID = child.ID
	f, err := s.tasks.ProposeFollowup(s.ctx, req)
	if err != nil || f.Status != "pending" || f.PlanID == "" || f.TaskID != "" {
		t.Fatalf("%+v %v", f, err)
	}
	if n := s.number("SELECT count(*) FROM tasks WHERE session_id=?", child.ID); n != 0 {
		t.Fatal(n)
	}
	if _, _, err = s.tasks.ConfirmTaskPlan(s.ctx, other, f.PlanID); err == nil {
		t.Fatal("other parent confirmed plan")
	}
	// Two equivalent sources awaiting a decision show the same approval.
	sourceMessage(t, s, parent, "m-2", "重复上报同一差额", 2)
	req.SourceMessageID = "m-2"
	g, err := s.tasks.ProposeFollowup(s.ctx, req)
	if err != nil || g.PlanID != f.PlanID {
		t.Fatalf("%+v %v", g, err)
	}
	plan, built, err := s.tasks.ConfirmTaskPlan(s.ctx, parent, f.PlanID)
	if err != nil || len(built) != 1 || built[0].SessionID != child.ID || len(plan.ChildSessionIDs) != 1 || plan.ChildSessionCount != 0 {
		t.Fatalf("%+v %+v %v", plan, built, err)
	}
	_, again, err := s.tasks.ConfirmTaskPlan(s.ctx, parent, f.PlanID)
	if err != nil || len(again) != 1 || again[0].ID != built[0].ID {
		t.Fatalf("%+v %v", again, err)
	}
	if _, err := s.tasks.RejectTaskPlan(s.ctx, parent, f.PlanID, "late"); err == nil {
		t.Fatal("confirmed plan was rejected")
	}
	for _, f := range followupsOn(t, s, child.ID) {
		if f.Status != "active" || f.TaskID != built[0].ID || f.ChildSessionID != child.ID {
			t.Fatal(f)
		}
	}
	if n := s.number("SELECT count(*) FROM sessions WHERE parent_id=?", parent); n != 1 {
		t.Fatal(n)
	}

	req.IssueKey, req.SourceMessageID, req.Summary = "supplier", "m-3", "核对其他供应商的合同"
	sourceMessage(t, s, parent, "m-3", "供应商还有合同差异", 3)
	g, err = s.tasks.ProposeFollowup(s.ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.tasks.RejectTaskPlan(s.ctx, parent, g.PlanID, "不办理"); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.tasks.ConfirmTaskPlan(s.ctx, parent, g.PlanID); err == nil {
		t.Fatal("rejected plan was confirmed")
	}
	g, err = s.tasks.ProposeFollowup(s.ctx, req)
	if err != nil || g.Status != "rejected" || g.TaskID != "" {
		t.Fatalf("%+v %v", g, err)
	}
	sourceMessage(t, s, parent, "m-4", "留在本会话处理", 4)
	req.SourceMessageID = "m-4"
	req.Authorized = true
	if _, err = s.tasks.ProposeFollowup(s.ctx, req); err == nil {
		t.Fatal("local-only request delegated")
	}
	req.SourceSessionID = other
	if _, err = s.tasks.ProposeFollowup(s.ctx, req); err == nil {
		t.Fatal("foreign source message accepted")
	}
	if n := s.number("SELECT count(*) FROM tasks WHERE session_id=?", child.ID); n != 1 {
		t.Fatal(n)
	}
}

func TestIntegrationFollowupsProgressAndRollback(t *testing.T) {
	s := newTaskSite(t, nil)
	parent := s.child("预算任务")
	sourceMessage(t, s, parent, "m-grant", explicitGrant, 1)
	seedFollowup(t, s, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at,attempt) VALUES('running-task',?,'原工作','mock','running','工作',2,2,1)`, parent)
	seedFollowup(t, s, `INSERT INTO task_plans(id,session_id,complexity,status,request_text,task_ids_json,created_at) VALUES('original-plan',?,'C2','confirmed',?,'["running-task"]',2)`, parent, explicitGrant)
	r := followupInput(parent, "")
	r.SourceTaskID, r.Attempt, r.EventID = "running-task", 2, "step1"
	if _, err := s.tasks.ProposeFollowup(s.ctx, r); err == nil {
		t.Fatal("stale attempt accepted")
	}
	r.Attempt = 1
	// Force the final insert to fail after creating the child and original task.
	seedFollowup(t, s, "CREATE TRIGGER deny_handoff BEFORE INSERT ON session_followups BEGIN SELECT RAISE(ABORT,'interrupted'); END")
	if _, err := s.tasks.ProposeFollowup(s.ctx, r); err == nil {
		t.Fatal("transaction partially committed")
	}
	if n := s.number("SELECT count(*) FROM sessions WHERE parent_id=?", parent); n != 0 {
		t.Fatal(n)
	}
	seedFollowup(t, s, "DROP TRIGGER deny_handoff")
	f, err := s.tasks.ProposeFollowup(s.ctx, r)
	if err != nil || f.Status != "active" || f.SourceTaskID != "running-task" {
		t.Fatalf("%+v %v", f, err)
	}
	if n := s.number("SELECT count(*) FROM tasks WHERE id='running-task' AND session_id=? AND status='running'", parent); n != 1 {
		t.Fatal(n)
	}
	seedFollowup(t, s, "UPDATE tasks SET status='done' WHERE id='running-task'")
	dup, err := s.tasks.ProposeFollowup(s.ctx, r)
	if err != nil || dup.ID != f.ID {
		t.Fatalf("%+v %v", dup, err)
	}
	late := r
	late.EventID = "new-event"
	if _, err = s.tasks.ProposeFollowup(s.ctx, late); err == nil {
		t.Fatal("new event accepted on terminal task")
	}
	if err := s.tasks.Stop(s.ctx); err != nil {
		t.Fatal(err)
	}
	database := s.db.Path()
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sqlite.Open(database)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	workers := tasks.New(store.New(reopened), eventlog.New(store.New(reopened)), nil, nil)
	const parallel = 8
	var group sync.WaitGroup
	proposals := make([]coretask.Followup, parallel)
	replayErrors := make([]error, parallel)
	for index := range proposals {
		group.Add(1)
		go func() {
			defer group.Done()
			proposals[index], replayErrors[index] = workers.ProposeFollowup(s.ctx, r)
		}()
	}
	group.Wait()
	for index, proposal := range proposals {
		if replayErrors[index] != nil || proposal != f {
			t.Fatalf("progress replay %d after reopening SQLite changed the durable relation: %+v / %v", index, proposal, replayErrors[index])
		}
	}
	var children, work, inputs int
	err = reopened.QueryRow(s.ctx, `SELECT
		(SELECT count(*) FROM sessions WHERE parent_id=?),
		(SELECT count(*) FROM tasks WHERE session_id=?),
		(SELECT count(*) FROM session_followup_inputs WHERE followup_id=?)`, parent, f.ChildSessionID, f.ID).
		Scan(&children, &work, &inputs)
	if err != nil || children != 1 || work != 1 || inputs != 1 {
		t.Fatalf("replayed progress produced duplicate durable side effects: children=%d tasks=%d inputs=%d / %v", children, work, inputs, err)
	}
	t.Logf("eight concurrent progress replays after database reopen reused relation=%s child=%s task=%s exactly once", f.ID, f.ChildSessionID, f.TaskID)
}

func TestIntegrationFollowupsUpgradeLegacyTaskDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	ctx := context.Background()
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	m := tasks.New(store.New(db), nil, nil, nil)
	var old []sqlite.Migration
	for _, step := range m.Migrations() {
		if step.Version < 12 {
			old = append(old, step)
		}
	}
	if err = db.Migrate(ctx, m.ID(), old); err != nil {
		t.Fatal(err)
	}
	err = db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at) VALUES('legacy','main','原任务','mock','done','old',1,2)`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i := 0; i < 2; i++ {
		if err = db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM session_followups").Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d %v", n, err)
	}
	if err = db.QueryRow(ctx, "SELECT count(*) FROM tasks WHERE id='legacy' AND payload='old'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
}

func TestIntegrationFollowupsRestartedDatabaseAndConcurrentIssue(t *testing.T) {
	s := newTaskSite(t, nil)
	parent := s.child("预算核对")
	const workers = 6
	requests := make([]coretask.FollowupRequest, workers)
	results := make([]coretask.Followup, workers)
	errs := make([]error, workers)
	var group sync.WaitGroup
	for i := range requests {
		id := fmt.Sprintf("source-%d", i)
		sourceMessage(t, s, parent, id, explicitGrant, int64(i)+1)
		requests[i] = followupInput(parent, id)
		requests[i].Summary = fmt.Sprintf("核对差额，新凭证编号 Q-%d", i)
	}
	for i := range requests {
		group.Add(1)
		go func(i int) { defer group.Done(); results[i], errs[i] = s.tasks.ProposeFollowup(s.ctx, requests[i]) }(i)
	}
	group.Wait()
	first := results[0]
	for i, f := range results {
		if errs[i] != nil || f.ChildSessionID != first.ChildSessionID || f.TaskID != first.TaskID || f.TaskID == "" {
			t.Fatalf("parallel source %d: %+v %v", i, f, errs[i])
		}
	}
	if n := s.number("SELECT count(*) FROM sessions WHERE parent_id=?", parent); n != 1 {
		t.Fatal(n)
	}
	if n := s.number("SELECT count(*) FROM tasks WHERE session_id=?", first.ChildSessionID); n != 1 {
		t.Fatal(n)
	}
	if n := s.number("SELECT count(*) FROM session_followups WHERE task_id=?", first.TaskID); n != workers {
		t.Fatal(n)
	}
	if err := s.tasks.Stop(s.ctx); err != nil {
		t.Fatal(err)
	}
	path := s.db.Path()
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	reopened := tasks.New(store.New(db), nil, nil, nil)
	if err = db.Migrate(s.ctx, reopened.ID(), reopened.Migrations()); err != nil {
		t.Fatal(err)
	}
	row, err := reopened.ProposeFollowup(s.ctx, requests[0])
	if err != nil || row != first {
		t.Fatalf("%+v %v", row, err)
	}
	var count int
	if err = db.QueryRow(s.ctx, "SELECT count(*) FROM tasks WHERE session_id=?", first.ChildSessionID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("tasks after replay %d: %v", count, err)
	}
}

func TestIntegrationFollowupsRevocationSurvivesUnrelatedMessage(t *testing.T) {
	s := newTaskSite(t, nil)
	parent := s.child("财务凭证")
	sourceMessage(t, s, parent, "first", "供应商发票需要单独核查", 5)
	req := followupInput(parent, "first")
	req.Authorized = false
	pending, err := s.tasks.ProposeFollowup(s.ctx, req)
	if err != nil || pending.Status != "pending" {
		t.Fatalf("%+v %v", pending, err)
	}
	sourceMessage(t, s, parent, "stop", "请留在本会话核对", 6)
	sourceMessage(t, s, parent, "info", "凭证单已收到", 7)
	if _, _, err = s.tasks.ConfirmTaskPlan(s.ctx, parent, pending.PlanID); err == nil {
		t.Fatal("stale confirmation bypassed local-only restriction")
	}
	req.SourceMessageID = "info"
	if _, err = s.tasks.ProposeFollowup(s.ctx, req); err == nil {
		t.Fatal("new notification bypassed local-only restriction")
	}
	if n := s.number("SELECT count(*) FROM sessions WHERE parent_id=?", parent); n != 0 {
		t.Fatal(n)
	}
	if n := s.number("SELECT count(*) FROM task_plans WHERE status='pending' AND session_id=?", parent); n != 1 {
		t.Fatal(n)
	}
}

func TestIntegrationFollowupsUnauthorisedProgressAgainstActiveCandidate(t *testing.T) {
	s := newTaskSite(t, nil)
	parent := s.child("财务工作")
	sourceMessage(t, s, parent, "m-source", explicitGrant, 1)
	first, err := s.tasks.ProposeFollowup(s.ctx, followupInput(parent, "m-source"))
	if err != nil {
		t.Fatal(err)
	}
	seedFollowup(t, s, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at,attempt) VALUES('unrelated',?,'无关工作','mock','running','无关工作',2,2,1)`, parent)
	req := followupInput(parent, "")
	req.SourceTaskID = "unrelated"
	req.EventID = "different"
	req.Attempt = 1
	req.ExistingChildID = first.ChildSessionID
	req.Summary = "本来未授权的另一个事项"
	req.IssueKey = "other"
	pending, err := s.tasks.ProposeFollowup(s.ctx, req)
	if err != nil || pending.Status != "pending" || pending.TaskID != "" {
		t.Fatalf("%+v %v", pending, err)
	}
	seedFollowup(t, s, "UPDATE sessions SET archived=1 WHERE id=?", first.ChildSessionID)
	if _, _, err = s.tasks.ConfirmTaskPlan(s.ctx, parent, pending.PlanID); err == nil {
		t.Fatal("approval wrote to archived target")
	}
	if n := s.number("SELECT count(*) FROM tasks WHERE session_id=?", first.ChildSessionID); n != 1 {
		t.Fatal(n)
	}
}

func TestIntegrationFollowupsContinueWithinTheGrantedScope(t *testing.T) {
	s := newTaskSite(t, nil)
	parent := s.child("凭证核查")
	sourceMessage(t, s, parent, "first-grant", explicitGrant, 1)
	req := followupInput(parent, "first-grant")
	first, err := s.tasks.ProposeFollowup(s.ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	seedFollowup(t, s, "UPDATE tasks SET status='done' WHERE id=?", first.TaskID)
	sourceMessage(t, s, parent, "voucher", "原事项补充凭证 Q-600", 2)
	req.SourceMessageID, req.Summary = "voucher", "原事项补充凭证 Q-600"
	req.ContinueWithinScope = true
	req.Authorized = false
	req.AuthorizationText = ""
	next, err := s.tasks.ProposeFollowup(s.ctx, req)
	if err != nil || next.Status != "active" || first.ChildSessionID != next.ChildSessionID || next.TaskID == first.TaskID {
		t.Fatalf("%+v %v", next, err)
	}
	sourceMessage(t, s, parent, "expanded", "变更目标为申请付款", 3)
	req.SourceMessageID, req.Title, req.Summary = "expanded", "申请付款", "申请付款两万元"
	next, err = s.tasks.ProposeFollowup(s.ctx, req)
	if err != nil || next.Status != "pending" || next.TaskID != "" {
		t.Fatalf("unexpected authority for new scope: %+v %v", next, err)
	}
}

func TestIntegrationFollowupsLateEvidenceAfterLastModelRead(t *testing.T) {
	s := newTaskSite(t, nil)
	parent := s.child("核查任务")
	sourceMessage(t, s, parent, "m1", explicitGrant, 1)
	r := followupInput(parent, "m1")
	first, err := s.tasks.ProposeFollowup(s.ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	// The original model response has consumed every input. Its task status
	// is still running while output finalization is being committed.
	seedFollowup(t, s, "UPDATE tasks SET status='running' WHERE id=?", first.TaskID)
	seedFollowup(t, s, "INSERT INTO task_followup_receipts(task_id,attempt,closed) VALUES(?,1,1)", first.TaskID)
	sourceMessage(t, s, parent, "m2", "收到旧模型最后一次读取后的新凭证", 2)
	r.SourceMessageID = "m2"
	r.Summary = "新凭证 N-484"
	next, err := s.tasks.ProposeFollowup(s.ctx, r)
	if err != nil || next.TaskID == first.TaskID || next.ChildSessionID != first.ChildSessionID {
		t.Fatalf("late evidence dropped: %+v %v", next, err)
	}
	dup, err := s.tasks.ProposeFollowup(s.ctx, r)
	if err != nil || dup.ID != next.ID || dup.TaskID != next.TaskID {
		t.Fatalf("%+v %v", dup, err)
	}
}

func TestIntegrationFollowupsPendingEvidenceAndExplicitNewGrant(t *testing.T) {
	s := newTaskSite(t, nil)
	parent := s.child("预算核实")
	sourceMessage(t, s, parent, "initial", "需要核实发票", 1)
	r := followupInput(parent, "initial")
	r.Authorized = false
	r.AuthorizationText = ""
	pending, err := s.tasks.ProposeFollowup(s.ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	sourceMessage(t, s, parent, "next", "又收到发票 N-500", 2)
	r.SourceMessageID, r.Summary = "next", "新发票 N-500"
	next, err := s.tasks.ProposeFollowup(s.ctx, r)
	if err != nil || next.PlanID != pending.PlanID || next.Status != "pending" {
		t.Fatalf("%+v %v", next, err)
	}
	plan, err := s.tasks.GetTaskPlan(s.ctx, parent, pending.PlanID)
	if err != nil || !strings.Contains(plan.RequestText, r.Summary) || len(plan.PlanSteps) != 2 {
		t.Fatalf("%+v %v", plan, err)
	}
	if n := s.number("SELECT count(*) FROM messages WHERE session_id=? AND id=? AND instr(text,'N-500')>0", parent, plan.PlanMessageID); n != 1 {
		t.Fatal(n)
	}
	if _, err = s.tasks.RejectTaskPlan(s.ctx, parent, plan.ID, "范围未获授权"); err != nil {
		t.Fatal(err)
	}
	sourceMessage(t, s, parent, "late", "新进度，仍属于被拒绝的事项", 3)
	r.SourceMessageID, r.Summary = "late", "未获授权的新进度"
	next, err = s.tasks.ProposeFollowup(s.ctx, r)
	if err != nil || next.Status != "rejected" {
		t.Fatalf("%+v %v", next, err)
	}
	if n := s.number("SELECT COUNT(*) FROM sessions WHERE parent_id=?", parent); n != 0 {
		t.Fatal(n)
	}
	sourceMessage(t, s, parent, "grant", explicitGrant, time.Now().Add(time.Second).UnixMilli())
	r.SourceMessageID = "grant"
	r.Authorized = true
	r.AuthorizationText = explicitGrant
	next, err = s.tasks.ProposeFollowup(s.ctx, r)
	if err != nil || next.Status != "active" || next.TaskID == "" {
		t.Fatalf("%+v %v", next, err)
	}
}

func TestIntegrationFollowupsLocalInstructionBelongsToItsIssue(t *testing.T) {
	for _, instruction := range []string{"差额凭证核对留在本会话处理", "这个事项留在本会话处理", "所有事项留在本会话处理"} {
		t.Run(instruction, func(t *testing.T) {
			s := newTaskSite(t, nil)
			parent := s.child("多项工作")
			sourceMessage(t, s, parent, "budget", explicitGrant, 1)
			r := followupInput(parent, "budget")
			f, err := s.tasks.ProposeFollowup(s.ctx, r)
			if err != nil || f.Status != "active" {
				t.Fatalf("%+v %v", f, err)
			}
			sourceMessage(t, s, parent, "local-order", instruction, 2)
			sourceMessage(t, s, parent, "budget-update", "补充预算凭证", 3)
			r.SourceMessageID = "budget-update"
			r.Summary = "补充预算凭证"
			if _, err := s.tasks.ProposeFollowup(s.ctx, r); err == nil {
				t.Fatal("local item reopened")
			}
			sourceMessage(t, s, parent, "catalog", "另有目录损坏需独立修复", 4)
			r.SourceMessageID, r.Title, r.Summary, r.IssueKey = "catalog", "目录损坏", "目录索引第 7 行缺失", "catalog"
			r.Authorized = false
			other, err := s.tasks.ProposeFollowup(s.ctx, r)
			if strings.Contains(instruction, "所有") {
				if err == nil {
					t.Fatal("global refusal ignored")
				}
				return
			}
			if err != nil || other.Status != "pending" {
				t.Fatalf("other issue blocked: %+v %v", other, err)
			}
		})
	}
}

func TestIntegrationFollowupsOldGrantCannotAuthorizeUnrelatedMessage(t *testing.T) {
	s := newTaskSite(t, nil)
	parent := s.child("部门工作")
	sourceMessage(t, s, parent, "budget", explicitGrant, 1)
	r := followupInput(parent, "budget")
	if _, err := s.tasks.ProposeFollowup(s.ctx, r); err != nil {
		t.Fatal(err)
	}
	sourceMessage(t, s, parent, "hr", "另外要核对人事档案", 2)
	r.SourceMessageID = "hr"
	r.IssueKey = "hr"
	r.Title = "档案"
	r.Summary = "核对人事档案"
	r.ContinueWithinScope = true
	result, err := s.tasks.ProposeFollowup(s.ctx, r)
	if err != nil || result.Status != "pending" || result.ChildSessionID != "" || result.TaskID != "" {
		t.Fatalf("unrelated grant reused: %+v %v", result, err)
	}
}

func TestIntegrationFollowupsDispatchSequenceForLateApproval(t *testing.T) {
	s := newTaskSite(t, nil)
	parent := s.child("预算")
	sourceMessage(t, s, parent, "initial", explicitGrant, 1)
	r := followupInput(parent, "initial")
	first, err := s.tasks.ProposeFollowup(s.ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	sourceMessage(t, s, parent, "early", "新线索待审", 2)
	r.SourceMessageID, r.Summary, r.Authorized = "early", "请确认额外凭据", false
	pending, err := s.tasks.ProposeFollowup(s.ctx, r)
	if err != nil || pending.Status != "pending" {
		t.Fatalf("%+v %v", pending, err)
	}
	// An independent dispatcher already delivered an input to the still-running
	// task while approval was pending. The worker has read through this cursor.
	seedFollowup(t, s, `INSERT INTO session_followups(id,source_session_id,event_key,source_message_id,source_task_id,issue_key,title,summary,child_session_id,task_id,status,created_at)
		VALUES('delivered',?,'separate','later','','budget 2026','差额凭证核对','先到的进度',?,?,'active',3)`, parent, first.ChildSessionID, first.TaskID)
	cursor := s.number("SELECT seq FROM session_followup_inputs WHERE followup_id='delivered'")
	if n := s.number("SELECT COUNT(*) FROM session_followup_inputs WHERE followup_id=?", pending.ID); n != 0 {
		t.Fatal("unapproved input was visible")
	}
	_, work, err := s.tasks.ConfirmTaskPlan(s.ctx, parent, pending.PlanID)
	if err != nil || len(work) != 1 || work[0].ID != first.TaskID {
		t.Fatalf("%+v %v", work, err)
	}
	query := `SELECT COUNT(*) FROM session_followup_inputs i JOIN session_followups f ON f.id=i.followup_id
		WHERE f.child_session_id=? AND f.task_id=? AND i.seq>? AND f.id=?`
	if n := s.number(query, first.ChildSessionID, first.TaskID, cursor, pending.ID); n != 1 {
		t.Fatal("already-advanced cursor missed approved evidence")
	}
	if _, _, err = s.tasks.ConfirmTaskPlan(s.ctx, parent, pending.PlanID); err != nil {
		t.Fatal(err)
	}
	if n := s.number("SELECT COUNT(*) FROM session_followup_inputs WHERE followup_id=?", pending.ID); n != 1 {
		t.Fatal("second approval duplicated input")
	}
}

func TestIntegrationFollowupsInternalMessagesCannotDelegateOrVeto(t *testing.T) {
	s := newTaskSite(t, nil)
	parent := s.child("公开核查")
	sourceMessage(t, s, parent, "hidden-grant", explicitGrant, 1)
	seedFollowup(t, s, "UPDATE messages SET internal=1 WHERE id='hidden-grant'")
	r := followupInput(parent, "hidden-grant")
	if _, err := s.tasks.ProposeFollowup(s.ctx, r); err == nil {
		t.Fatal("internal user message accepted as a source")
	}
	sourceMessage(t, s, parent, "public", "请核查", 2)
	r.SourceMessageID = "public"
	plan, err := s.tasks.ProposeFollowup(s.ctx, r)
	if err != nil || plan.Status != "pending" {
		t.Fatalf("hidden grant was applied: %+v %v", plan, err)
	}
	sourceMessage(t, s, parent, "hidden-veto", "所有事项留在本会话", 3)
	seedFollowup(t, s, "UPDATE messages SET internal=1 WHERE id='hidden-veto'")
	if _, tasks, err := s.tasks.ConfirmTaskPlan(s.ctx, parent, plan.PlanID); err != nil || len(tasks) != 1 {
		t.Fatalf("internal veto was applied: %+v %v", tasks, err)
	}
}

func TestIntegrationFollowupsReuseOnlyCannotCreate(t *testing.T) {
	s := newTaskSite(t, nil)
	parent := s.child("复用限定")
	const instruction = "请复用已有子会话，不要新建"
	sourceMessage(t, s, parent, "reuse-only", instruction, 1)
	r := followupInput(parent, "reuse-only")
	r.AuthorizationText = instruction
	if _, err := s.tasks.ProposeFollowup(s.ctx, r); err == nil {
		t.Fatal("created missing child despite explicit limit")
	}
	if n := s.number("SELECT COUNT(*) FROM sessions WHERE parent_id=?", parent); n != 0 {
		t.Fatal(n)
	}
	branch, err := s.sessions.Create(s.ctx, parent, r.Title)
	if err != nil {
		t.Fatal(err)
	}
	f, err := s.tasks.ProposeFollowup(s.ctx, r)
	if err != nil || f.Status != "active" || f.ChildSessionID != branch.ID {
		t.Fatalf("%+v %v", f, err)
	}

	seedFollowup(t, s, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at,attempt)
		VALUES('reuse-task',?,'原工作','mock','running','工作',2,2,1)`, parent)
	seedFollowup(t, s, `INSERT INTO task_plans(id,session_id,complexity,status,request_text,task_ids_json,created_at)
		VALUES('reuse-plan',?,'C2','confirmed',?,'["reuse-task"]',2)`, parent, instruction)
	sourceMessage(t, s, parent, "grant-all", explicitGrant, 3)
	r.SourceMessageID = ""
	r.SourceTaskID = "reuse-task"
	r.Attempt = 1
	r.EventID = "substep"
	r.IssueKey = "unknown"
	r.Title = "另一分支"
	if _, err = s.tasks.ProposeFollowup(s.ctx, r); err == nil {
		t.Fatal("overrode confirmed reuse-only task with an unrelated grant")
	}
	if n := s.number("SELECT COUNT(*) FROM sessions WHERE parent_id=?", parent); n != 1 {
		t.Fatal(n)
	}
}

func TestIntegrationFollowupsBackfillDispatchOrder(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "existing13.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m := tasks.New(store.New(db), nil, nil, nil)
	var old []sqlite.Migration
	for _, step := range m.Migrations() {
		if step.Version < 14 {
			old = append(old, step)
		}
	}
	if err = db.Migrate(ctx, m.ID(), old); err != nil {
		t.Fatal(err)
	}
	err = db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_plans(id,session_id,complexity,status,created_at,decided_at) VALUES('approved','parent','C3','confirmed',1,8)`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO session_followups(id,source_session_id,event_key,source_message_id,source_task_id,issue_key,title,summary,plan_id,status,created_at) VALUES
			('early-request','parent','one','u1','','issue','goal','approved later','approved','active',1),
			('already-delivered','parent','two','u2','','issue','goal','approved first','','active',3),
			('awaiting','parent','three','u3','','issue','goal','no approval','','pending',5)`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(ctx, "SELECT followup_id FROM session_followup_inputs ORDER BY seq")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		got = append(got, id)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "already-delivered" || got[1] != "early-request" {
		t.Fatal(got)
	}
}

func TestIntegrationFollowupsNamedAuthorityAndActualChild(t *testing.T) {
	const named = "发票核对和合同复核均存在差异。我授权你在子会话跟进发票核对。"
	for _, taskSource := range []bool{false, true} {
		for _, tc := range []struct {
			name, title string
			destination bool
			want        string
		}{
			{"matching", "发票核对", false, "active"},
			{"other named target", "合同复核", false, "pending"},
			{"legitimate title with wrong child", "发票核对", true, "rejected"},
		} {
			t.Run(fmt.Sprintf("%s/task=%t", tc.name, taskSource), func(t *testing.T) {
				s := newTaskSite(t, nil)
				parent := s.child("季度对账")
				sourceMessage(t, s, parent, "current", named, 2)
				r := followupInput(parent, "current")
				r.Title, r.IssueKey, r.AuthorizationText = tc.title, tc.title, "我授权你在子会话跟进"
				if tc.destination {
					dest, err := s.sessions.Create(s.ctx, parent, "合同复核")
					if err != nil {
						t.Fatal(err)
					}
					r.ExistingChildID = dest.ID
				}
				if taskSource {
					seedFollowup(t, s, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at,attempt) VALUES('work',?,'季度对账','mock','running','任务',2,2,1)`, parent)
					seedFollowup(t, s, `INSERT INTO task_plans(id,session_id,complexity,status,request_text,task_ids_json,created_at) VALUES('plan',?,'C2','confirmed',?,'["work"]',1)`, parent, named)
					r.SourceMessageID = ""
					r.SourceTaskID = "work"
					r.Attempt = 1
					r.EventID = "e1"
				}
				got, err := s.tasks.ProposeFollowup(s.ctx, r)
				if tc.want == "rejected" {
					if err == nil {
						t.Fatalf("mismatched child received %+v", got)
					}
				} else if err != nil || got.Status != tc.want {
					t.Fatalf("%+v %v", got, err)
				}
				want := 0
				if tc.want == "active" {
					want = 1
				}
				if n := s.number("SELECT count(*) FROM tasks WHERE kind='followup'"); n != want {
					t.Fatalf("created %d tasks", n)
				}
			})
		}
	}
}

func TestIntegrationFollowupsNamedGrantCannotResumeAnotherActiveTopic(t *testing.T) {
	s := newTaskSite(t, nil)
	parent := s.child("季度审查")
	sourceMessage(t, s, parent, "first", "我授权你在子会话跟进合同复核。", 1)
	r := followupInput(parent, "first")
	r.Title, r.IssueKey, r.AuthorizationText = "合同复核", "contract", "我授权你在子会话跟进合同复核"
	first, err := s.tasks.ProposeFollowup(s.ctx, r)
	if err != nil || first.Status != "active" {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	sourceMessage(t, s, parent, "new", "合同复核和发票核对都有差额。我授权你在子会话跟进发票核对。", 2)
	r.SourceMessageID, r.Summary, r.AuthorizationText = "new", "又有一份合同待复核", "我授权你在子会话跟进"
	r.ExistingChildID, r.ContinueWithinScope = first.ChildSessionID, true
	next, err := s.tasks.ProposeFollowup(s.ctx, r)
	if err != nil || next.Status != "pending" || next.TaskID != "" {
		t.Fatalf("next=%+v err=%v", next, err)
	}
	if n := s.number("SELECT count(*) FROM session_followups WHERE task_id=? AND status='active'", first.TaskID); n != 1 {
		t.Fatalf("old task received unapproved evidence: %d", n)
	}
}
