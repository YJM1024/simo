package tasks_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

// Both public approval surfaces use the same transaction. A workflow failure
// after the task and approval writes must not release the pending file write.
func TestIntegrationWorkflowApprovalCanRetryAfterFinalCommitIsRefused(t *testing.T) {
	for _, decision := range []string{"allow_once", "cancel"} {
		t.Run(decision, func(t *testing.T) {
			s := newTaskSiteWithProvider(t, nil, approvalProvider{llm.NewMock()})
			session := s.child("审批后交付文件")
			flow, err := s.tasks.CreateWorkflow(s.ctx, coretask.NewWorkflow{
				SessionID: session, Title: "准备交付", Tasks: []coretask.NewWorkflowTask{{Key: "review", Title: "交付甲.txt"}},
			})
			if err != nil || len(flow.Tasks) != 1 {
				t.Fatal(flow, err)
			}
			id := flow.Tasks[0].ID
			s.awaitTask(id, func(task coretask.Task) bool {
				return task.WaitingReason == "confirmation" && s.number("SELECT count(*) FROM workflows WHERE id=? AND status='paused'", flow.ID) == 1
			})
			var approval string
			if err := s.db.QueryRow(s.ctx, "SELECT id FROM approvals WHERE task_id=? AND status='pending' AND task_attempt=1", id).Scan(&approval); err != nil {
				t.Fatal(err)
			}
			uri := "/api/sessions/" + session + "/tasks/" + id
			approve := "/api/approvals/" + approval + "?sessionId=" + session
			target := approve
			if decision == "cancel" {
				target = uri + "/confirmation"
			}
			payload := map[string]string{"decision": decision}
			file := filepath.Join(s.workspace, "甲.txt")
			checkPending := func() {
				t.Helper()
				if _, err := os.Stat(file); !os.IsNotExist(err) {
					t.Fatalf("file became visible before the approval committed: %v", err)
				}
				current := s.request("GET", uri, nil, 200).Task
				if current.ID != id || current.Attempt != 1 || current.WaitingReason != "confirmation" || current.EndMessageID != "" ||
					s.number("SELECT COUNT(*) FROM approvals WHERE id=? AND status='pending' AND decision=''", approval) != 1 ||
					s.number("SELECT COUNT(*) FROM workflows WHERE id=? AND status='paused'", flow.ID) != 1 ||
					s.number("SELECT COUNT(*) FROM approval_grants WHERE session_id=?", session) != 0 {
					t.Fatalf("partial decision: %+v", current)
				}
			}
			checkPending()
			i95TaskWrite(t, s, `CREATE TRIGGER reject_workflow_resume BEFORE UPDATE OF status ON workflows WHEN OLD.status='paused' AND NEW.status='running'
 BEGIN SELECT RAISE(ABORT,'workflow state unavailable'); END`)
			failed := s.request("POST", target, payload, 500)
			if strings.Contains(failed.Error, "workflow state unavailable") {
				t.Fatal("private storage diagnostic returned to the browser")
			}
			i95TaskWrite(t, s, "DROP TRIGGER reject_workflow_resume")
			checkPending()
			s.request("POST", target, payload, 200)
			final := s.awaitTask(id, func(task coretask.Task) bool { return task.EndMessageID != "" })
			if final.Attempt != 1 || final.WaitingReason != "" || s.number("SELECT count(*) FROM messages WHERE task_id=? AND id=?", id, final.EndMessageID) != 1 {
				t.Fatal(final)
			}
			if decision == "cancel" {
				if final.Outcome != "cancelled_by_user" || s.number("SELECT count(*) FROM approvals WHERE id=? AND status='denied' AND dispatch_state='done'", approval) != 1 {
					t.Fatal(final)
				}
				if _, err := os.Stat(file); !os.IsNotExist(err) {
					t.Fatal("cancelled delivery wrote a file", err)
				}
			} else {
				raw, err := os.ReadFile(file)
				if err != nil || string(raw) != "审批通过后的文件内容" || final.Status != coretask.StatusDone || s.number("SELECT count(*) FROM approvals WHERE id=? AND status='approved' AND dispatch_state='done'", approval) != 1 {
					t.Fatal(final, string(raw), err)
				}
			}
			s.request("POST", approve, map[string]string{"decision": "allow_once"}, 409)
			if got := s.request("GET", uri, nil, 200).Task; got.EndMessageID != final.EndMessageID || got.Attempt != 1 || got.Outcome != final.Outcome {
				t.Fatalf("late decision changed task result: %+v", got)
			}
		})
	}
}
