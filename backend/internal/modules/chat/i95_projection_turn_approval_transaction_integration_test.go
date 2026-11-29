package chat

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionTurnApprovalTransactionRemainsRetryableAfterTaskWriteFails(t *testing.T) {
	const output = "reconciled.txt"
	const contents = "reconciled balance: 52 units"
	const summary = "凭证已复核并保存。"
	model := llm.NewMockWithScripts(
		llm.MockScript{ToolCalls: []llm.ToolCall{{ID: "publish-reconciled", Type: "function", Function: llm.FunctionCall{
			Name: "write_file", Arguments: `{"path":"reconciled.txt","content":"reconciled balance: 52 units"}`,
		}}}},
		llm.MockScript{Deltas: []string{summary}},
	)
	site := newFollowupSite(t, model)
	site.tasks.SetExecutor(site.chat)
	site.tasks.StartDelay = 0
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	base := "/api/sessions/" + site.work
	created := fiveHTTP(t, mux, "POST", base+"/tasks", map[string]string{
		"mode": "react", "title": "复核并登记收支凭证", "payload": "保存复核结果 reconciled.txt",
	}, 201)
	id := created["tasks"].([]any)[0].(map[string]any)["id"].(string)
	taskPath := base + "/tasks/" + id
	pending := waitI95ToolTask(t, site, id, func(task coretask.Task) bool { return task.WaitingReason == "confirmation" })
	approvalID := i95ApprovalIDForTaskAttempt(t, site, id, pending.Attempt)
	approvalPath := "/api/approvals/" + approvalID
	i95ChatExec(t, site.chat, `CREATE TRIGGER prevent_confirmation_task_commit BEFORE UPDATE OF waiting_reason ON tasks
		WHEN OLD.waiting_reason='confirmation' AND NEW.waiting_reason='' BEGIN
		SELECT RAISE(ABORT,'task resume cannot be saved'); END`)
	confirm := map[string]string{"decision": "confirm"}
	fiveHTTP(t, mux, "POST", taskPath+"/confirmation", confirm, 500)
	afterFailure := fiveHTTP(t, mux, "GET", taskPath, nil, 200)["task"].(map[string]any)
	if afterFailure["waitingReason"] != "confirmation" || afterFailure["attempt"] != float64(pending.Attempt) {
		t.Fatalf("failed confirmation discarded its original task state: %+v", afterFailure)
	}
	receipt := fiveHTTP(t, mux, "GET", approvalPath, nil, 200)["approval"].(map[string]any)
	if receipt["status"] != "pending" || stringArg(receipt, "decision") != "" || len(model.Requests()) != 1 {
		t.Fatalf("failed task transition committed its approval or resumed the model: %v", receipt)
	}
	if _, err := os.Stat(filepath.Join(site.chat.sandbox.Workspace, output)); !os.IsNotExist(err) {
		t.Fatalf("uncommitted confirmation performed a file operation: %v", err)
	}
	i95ChatExec(t, site.chat, "DROP TRIGGER prevent_confirmation_task_commit")
	fiveHTTP(t, mux, "POST", taskPath+"/confirmation", confirm, 200)
	complete := waitI95ToolTask(t, site, id, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
	if complete.Attempt != pending.Attempt || complete.Summary != summary || len(model.Requests()) != 2 {
		t.Fatalf("the same approval did not complete exactly one continuation: %+v", complete)
	}
	receipt = fiveHTTP(t, mux, "GET", approvalPath, nil, 200)["approval"].(map[string]any)
	if receipt["status"] != "approved" || receipt["decision"] != "allow_once" || receipt["decidedBy"] != "task_confirmation" {
		t.Fatalf("user cannot recover the original approval receipt: %v", receipt)
	}
	published := fiveHTTP(t, mux, "GET", base+"/files?kind=workspace", nil, 200)["files"].([]any)
	if len(published) != 1 || published[0].(map[string]any)["name"] != output ||
		generationHTTP(t, mux, published[0].(map[string]any)["downloadUrl"].(string)).Body.String() != contents {
		t.Fatalf("confirmation duplicated or lost its output: %v", published)
	}
}
