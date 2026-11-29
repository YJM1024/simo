package sessions

import (
	"net/http"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
)

func TestIntegrationI95FollowupCreationRetriesAfterItsPendingNoticeFails(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	owner := a.create(t, "main", "原始成本记录", false)
	const sourceID = "retained-expense-evidence"
	a.exec(t, `INSERT INTO messages(id,session_id,role,text,at,status)
		VALUES(?,?,'user','旧清单需要继续检查',1,'done')`, sourceID, owner.ID)
	input := coretask.FollowupRequest{SourceSessionID: owner.ID, SourceMessageID: sourceID,
		IssueKey: "expense-review", Title: "核对旧费用凭证", Summary: "核对原税票与已付金额"}
	ownerPath := "/api/sessions/" + owner.ID
	assertNothingPublished := func() {
		t.Helper()
		var view struct{ Followups []coretask.Followup }
		a.request(t, http.MethodGet, ownerPath+"/followups", "", 200, &view)
		if len(view.Followups) != 0 ||
			i95RowCount(t, a, `SELECT count(*) FROM task_plans WHERE session_id=?`, owner.ID) != 0 ||
			i95RowCount(t, a, `SELECT count(*) FROM messages WHERE session_id=?`, owner.ID) != 1 ||
			i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE parent_id=?`, owner.ID) != 0 {
			t.Fatalf("an uncommitted follow-up changed the original session: %+v", view)
		}
	}
	a.request(t, http.MethodPost, ownerPath+"/archive", "", 200, nil)
	if result, err := a.tasks.ProposeFollowup(t.Context(), input); err == nil || result.ID != "" {
		t.Fatalf("an archived owner admitted a new plan: %+v / %v", result, err)
	}
	assertNothingPublished()
	a.request(t, http.MethodPost, ownerPath+"/unarchive", "", 200, nil)
	a.exec(t, `CREATE TRIGGER reject_initial_followup_notice BEFORE INSERT ON messages WHEN NEW.category='confirmation'
		BEGIN SELECT RAISE(ABORT,'pending handoff notice unavailable'); END`)
	if result, err := a.tasks.ProposeFollowup(t.Context(), input); err == nil || !strings.Contains(err.Error(), "pending handoff notice unavailable") || result.ID != "" {
		t.Fatalf("late notice rejection appeared as an operable plan: %+v / %v", result, err)
	}
	assertNothingPublished()
	a.exec(t, `DROP TRIGGER reject_initial_followup_notice`)
	saved, err := a.tasks.ProposeFollowup(t.Context(), input)
	replay, replayErr := a.tasks.ProposeFollowup(t.Context(), input)
	if err != nil || replayErr != nil || saved.ID == "" || saved.ID != replay.ID || saved.PlanID == "" ||
		replay.PlanID != saved.PlanID || saved.Status != "pending" || saved.TaskID != "" {
		t.Fatalf("repair did not preserve a unique pending plan: %+v / %+v / %v %v", saved, replay, err, replayErr)
	}
	var visible struct{ Plan coretask.TaskPlan }
	a.request(t, http.MethodGet, ownerPath+"/task-plans/"+saved.PlanID, "", 200, &visible)
	if visible.Plan.ID != saved.PlanID || visible.Plan.Status != "pending" ||
		i95RowCount(t, a, `SELECT count(*) FROM messages WHERE id=? AND session_id=? AND category='confirmation'`, visible.Plan.PlanMessageID, owner.ID) != 1 ||
		i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE parent_id=?`, owner.ID) != 0 {
		t.Fatalf("recovery did not publish exactly one real decision notice: %+v", visible.Plan)
	}
	const supplement = "旧凭证后的补充签字页"
	a.exec(t, `INSERT INTO messages(id,session_id,role,text,at,status) VALUES('new-expense-evidence',?,'user',?,2,'done')`, owner.ID, supplement)
	additional := input
	additional.SourceMessageID, additional.Summary = "new-expense-evidence", supplement
	a.exec(t, `UPDATE task_plans SET task_count='unreadable older task count' WHERE id=?`, saved.PlanID)
	if refused, err := a.tasks.ProposeFollowup(t.Context(), additional); err == nil || refused.ID != "" ||
		i95RowCount(t, a, `SELECT count(*) FROM session_followups WHERE source_session_id=?`, owner.ID) != 1 ||
		i95RowCount(t, a, `SELECT count(*) FROM messages WHERE id=? AND instr(text,?)>0`, visible.Plan.PlanMessageID, supplement) != 0 {
		t.Fatalf("unreadable pending plan accepted new evidence without its review card: %+v / %v", refused, err)
	}
	a.exec(t, `UPDATE task_plans SET task_count=? WHERE id=?`, visible.Plan.TaskCount, saved.PlanID)
	withEvidence, err := a.tasks.ProposeFollowup(t.Context(), additional)
	if err != nil || withEvidence.PlanID != saved.PlanID || withEvidence.Status != "pending" {
		t.Fatalf("repair did not reuse the original decision: %+v / %v", withEvidence, err)
	}
	a.request(t, http.MethodGet, ownerPath+"/task-plans/"+saved.PlanID, "", 200, &visible)
	if len(visible.Plan.PlanSteps) != 2 || visible.Plan.PlanSteps[0] != input.Summary || visible.Plan.PlanSteps[1] != supplement ||
		i95RowCount(t, a, `SELECT count(*) FROM messages WHERE id=? AND instr(text,?)>0`, visible.Plan.PlanMessageID, supplement) != 1 {
		t.Fatalf("restoring the source plan lost its original and new evidence: %+v", visible.Plan)
	}
}

func TestIntegrationI95FollowupKeepsSibling(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	owner := a.create(t, "main", "归档复核父会话", false)
	original := a.create(t, owner.ID, "发票核对", false)
	other := a.create(t, owner.ID, "发票核对", false)
	const grant = "请复用「发票核对」子会话，只处理发票，不要新建。"
	for i, source := range []string{"first-reviewed-handoff", "second-reviewed-handoff"} {
		a.exec(t, `INSERT INTO messages(id,session_id,role,text,at,status) VALUES(?,?,'user',?,?,'done')`, source, owner.ID, grant, i+1)
	}
	i95StartModule(t, a.tasks)
	input := coretask.FollowupRequest{SourceSessionID: owner.ID, SourceMessageID: "first-reviewed-handoff",
		IssueKey: "same-invoice-review", Title: original.Title, Summary: "确认发票收讫", ExistingChildID: original.ID,
		Authorized: true, AuthorizationText: grant}
	first, err := a.tasks.ProposeFollowup(t.Context(), input)
	if err != nil || first.Status != "active" || first.ChildSessionID != original.ID || first.TaskID == "" {
		t.Fatalf("first legitimate handoff failed: %+v / %v", first, err)
	}
	input.SourceMessageID, input.ExistingChildID = "second-reviewed-handoff", other.ID
	if failed, err := a.tasks.ProposeFollowup(t.Context(), input); err == nil || !strings.Contains(err.Error(), "归属另一个直接子会话") || failed.ID != "" ||
		i95RowCount(t, a, `SELECT count(*) FROM tasks WHERE session_id=?`, other.ID) != 0 ||
		i95RowCount(t, a, `SELECT count(*) FROM session_followups WHERE source_session_id=?`, owner.ID) != 1 {
		t.Fatalf("handoff reassigned an established issue to a different valid sibling: %+v / %v", failed, err)
	}
	input.ExistingChildID = original.ID
	kept, err := a.tasks.ProposeFollowup(t.Context(), input)
	if err != nil || kept.Status != "active" || kept.ChildSessionID != original.ID || kept.TaskID == "" ||
		i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE parent_id=?`, owner.ID) != 2 ||
		i95RowCount(t, a, `SELECT count(*) FROM tasks WHERE session_id=?`, other.ID) != 0 {
		t.Fatalf("legitimate retry changed original child or dispatch scope: %+v / %v", kept, err)
	}
}
