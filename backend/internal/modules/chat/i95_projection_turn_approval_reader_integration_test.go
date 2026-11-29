package chat

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionTurnApprovalReadFailurePreservesPriorPublication(t *testing.T) {
	for _, fault := range []struct {
		name, projection, reason string
	}{
		{"unreadable receipt column", "NULL", "converting NULL to string"},
		{"receipt iteration failure", "json_extract('unreadable receipt','$')", "malformed JSON"},
	} {
		t.Run(fault.name, func(t *testing.T) {
			const firstFile = "first-receipt.txt"
			const secondFile = "second-receipt.txt"
			const finished = "保留第一张已保存的凭证。"
			writeReceipt := func(id, args string) llm.MockScript {
				return llm.MockScript{ToolCalls: []llm.ToolCall{{ID: id, Type: "function", Function: llm.FunctionCall{
					Name: "write_file", Arguments: args,
				}}}}
			}
			model := llm.NewMockWithScripts(
				writeReceipt("first-receipt", `{"path":"first-receipt.txt","content":"first credited receipt"}`),
				writeReceipt("second-receipt", `{"path":"second-receipt.txt","content":"second credited receipt"}`),
				llm.MockScript{Deltas: []string{finished}},
			)
			site := newFollowupSite(t, model)
			executor := &i95GatedApprovalExecutor{Module: site.chat, pauseAt: 3, entered: make(chan struct{}), released: make(chan struct{})}
			t.Cleanup(executor.release)
			site.tasks.SetExecutor(executor)
			site.tasks.StartDelay = 0
			mux := http.NewServeMux()
			site.chat.Register(mux)
			site.tasks.Register(mux)
			base := "/api/sessions/" + site.work
			created := fiveHTTP(t, mux, "POST", base+"/tasks", map[string]string{
				"mode": "react", "title": "按各自批准保存凭证", "payload": "分开批准并保存两张凭证",
			}, 201)
			id := created["tasks"].([]any)[0].(map[string]any)["id"].(string)
			path := base + "/tasks/" + id
			approve := func() {
				t.Helper()
				fiveHTTP(t, mux, "POST", path+"/confirmation", map[string]string{"decision": "confirm"}, 200)
			}
			waiting := waitI95ToolTask(t, site, id, func(task coretask.Task) bool { return task.WaitingReason == "confirmation" })
			first := i95ApprovalIDForTaskAttempt(t, site, id, waiting.Attempt)
			approve()
			waitI95ToolTask(t, site, id, func(task coretask.Task) bool {
				return task.WaitingReason == "confirmation" && len(model.Requests()) == 2
			})
			second := i95ApprovalIDForTaskAttempt(t, site, id, waiting.Attempt)
			if first == second {
				t.Fatal("the second file did not receive an independent approval in the same attempt")
			}
			verifyFiles := func() {
				t.Helper()
				items := fiveHTTP(t, mux, "GET", base+"/files?kind=workspace", nil, 200)["files"].([]any)
				if len(items) != 1 || items[0].(map[string]any)["name"] != firstFile ||
					generationHTTP(t, mux, items[0].(map[string]any)["downloadUrl"].(string)).Body.String() != "first credited receipt" {
					t.Fatalf("the prior approved output was lost or duplicated: %v", items)
				}
				if _, err := os.Stat(filepath.Join(site.chat.sandbox.Workspace, secondFile)); !os.IsNotExist(err) {
					t.Fatalf("the unreadable receipt ran its file operation: %v", err)
				}
			}
			verifyFiles()
			approve()
			select {
			case <-executor.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("the second confirmation did not dispatch task recovery")
			}
			i95ChatExec(t, site.chat, "ALTER TABLE approvals RENAME TO recorded_approvals")
			// The actual approvals remain persisted. Only decoding the second
			// receipt fails at the SELECT used by the worker.
			i95ChatExec(t, site.chat, `CREATE VIEW approvals AS
				SELECT CASE WHEN id='`+second+`' THEN `+fault.projection+` ELSE args END AS args,
				       recorded_approvals.* FROM recorded_approvals`)
			executor.release()
			failed := waitI95ToolTask(t, site, id, func(task coretask.Task) bool {
				return task.Status == coretask.StatusFailed && task.EndMessageID != ""
			})
			if failed.Attempt != waiting.Attempt || !strings.Contains(failed.FailReason, fault.reason) || len(model.Requests()) != 2 {
				t.Fatalf("the worker continued with incomplete approved history: %+v requests=%d", failed, len(model.Requests()))
			}
			i95ChatExec(t, site.chat, "DROP VIEW approvals")
			i95ChatExec(t, site.chat, "ALTER TABLE recorded_approvals RENAME TO approvals")
			var firstState, secondState string
			if err := site.store.QueryRow(t.Context(), `SELECT
				(SELECT dispatch_state FROM approvals WHERE id=?),
				(SELECT dispatch_state FROM approvals WHERE id=?)`, first, second).Scan(&firstState, &secondState); err != nil || firstState != "done" || secondState != "ready" {
				t.Fatalf("incomplete history changed approval claims: %q, %q (%v)", firstState, secondState, err)
			}
			verifyFiles()
			fiveHTTP(t, mux, "POST", path+"/retry", nil, 200)
			done := waitI95ToolTask(t, site, id, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
			if done.Attempt != failed.Attempt+1 || done.Summary != finished || len(model.Requests()) != 3 {
				t.Fatalf("retry did not finish in an independent attempt: %+v", done)
			}
			verifyFiles()
		})
	}
}
