package chat

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionTurnLateApprovalResultPreservesTheCommittedReceipt(t *testing.T) {
	const filename = "one-verified-copy.txt"
	const contents = "verified shipment invoice"
	const winner = "committed tool receipt"
	model := llm.NewMockWithScripts(
		llm.MockScript{ToolCalls: []llm.ToolCall{{ID: "one-delivery", Type: "function", Function: llm.FunctionCall{
			Name: "write_file", Arguments: `{"path":"one-verified-copy.txt","content":"verified shipment invoice"}`,
		}}}},
		llm.MockScript{Deltas: []string{"保留已经确认的唯一凭证。"}},
	)
	site := newFollowupSite(t, model)
	site.tasks.SetExecutor(site.chat)
	site.tasks.StartDelay = 0
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	base := "/api/sessions/" + site.work
	create := fiveHTTP(t, mux, "POST", base+"/tasks", map[string]string{
		"mode": "react", "title": "保存已核对的唯一凭证", "payload": "写入凭证文件 one-verified-copy.txt",
	}, 201)
	id := create["tasks"].([]any)[0].(map[string]any)["id"].(string)
	pending := waitI95ToolTask(t, site, id, func(task coretask.Task) bool {
		return task.WaitingReason == "confirmation"
	})
	approval := i95ApprovalIDForTaskAttempt(t, site, id, pending.Attempt)
	// Commit an already-settled receipt at the persistence boundary where the
	// authorized operation's file is published. The late completion must lose.
	i95ChatExec(t, site.chat, `CREATE TRIGGER settled_approval BEFORE INSERT ON task_artifacts
		WHEN NEW.name='one-verified-copy.txt' BEGIN
		UPDATE approvals SET dispatch_state='done',result='committed tool receipt' WHERE id='`+approval+`';
		END`)
	route := base + "/tasks/" + id
	fiveHTTP(t, mux, "POST", route+"/confirmation", map[string]string{"decision": "confirm"}, 200)
	failed := waitI95ToolTask(t, site, id, func(task coretask.Task) bool {
		return task.Status == coretask.StatusFailed && task.EndMessageID != ""
	})
	if failed.Attempt != pending.Attempt || !strings.Contains(failed.FailReason, "不在执行中") || len(model.Requests()) != 1 {
		t.Fatalf("late worker advanced the model after losing its receipt update: %+v", failed)
	}
	verify := func() {
		t.Helper()
		result := fiveHTTP(t, mux, "GET", "/api/approvals/"+approval, nil, 200)["approval"].(map[string]any)
		if result["result"] != winner || result["status"] != "approved" {
			t.Fatalf("late worker replaced the already committed approval receipt: %v", result)
		}
		items := fiveHTTP(t, mux, "GET", base+"/files?kind=workspace", nil, 200)["files"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["name"] != filename ||
			generationHTTP(t, mux, items[0].(map[string]any)["downloadUrl"].(string)).Body.String() != contents {
			t.Fatalf("late worker lost or duplicated the actual output: %v", items)
		}
	}
	verify()
	i95ChatExec(t, site.chat, "DROP TRIGGER settled_approval")
	fiveHTTP(t, mux, "POST", route+"/retry", nil, 200)
	complete := waitI95ToolTask(t, site, id, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
	if complete.Attempt != failed.Attempt+1 || complete.Summary != "保留已经确认的唯一凭证。" || len(model.Requests()) != 2 {
		t.Fatalf("explicit retry did not keep an independent result: %+v", complete)
	}
	verify()
	if data, err := os.ReadFile(filepath.Join(site.chat.sandbox.Workspace, filename)); err != nil || string(data) != contents {
		t.Fatalf("the original workspace bytes were changed: %q (%v)", data, err)
	}
}
