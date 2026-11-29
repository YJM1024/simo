package chat

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionTurnApprovalRecoveryNeverReplaysUnsettledWrite(t *testing.T) {
	type fault struct {
		name, reason, state string
		breakStore          func(*testing.T, *Module, string)
		repairStore         func(*testing.T, *Module)
	}
	cases := []fault{
		{
			name: "approval catalogue unavailable", reason: "no such table: approvals", state: "ready",
			breakStore: func(t *testing.T, chat *Module, _ string) {
				i95ChatExec(t, chat, "ALTER TABLE approvals RENAME TO unavailable_task_approvals")
			},
			repairStore: func(t *testing.T, chat *Module) {
				i95ChatExec(t, chat, "ALTER TABLE unavailable_task_approvals RENAME TO approvals")
			},
		},
		{
			name: "already executing", reason: "之前的审批执行结果尚未确认", state: "executing",
			breakStore: func(t *testing.T, chat *Module, id string) {
				i95ChatExec(t, chat, "UPDATE approvals SET dispatch_state='executing' WHERE id=?", id)
			},
		},
		{
			name: "claim storage failure", reason: "approval claim temporarily unavailable", state: "ready",
			breakStore: func(t *testing.T, chat *Module, _ string) {
				i95ChatExec(t, chat, `CREATE TRIGGER failure_claim BEFORE UPDATE OF dispatch_state ON approvals
					WHEN NEW.dispatch_state='executing' BEGIN SELECT RAISE(ABORT,'approval claim temporarily unavailable'); END`)
			},
			repairStore: func(t *testing.T, chat *Module) { i95ChatExec(t, chat, "DROP TRIGGER failure_claim") },
		},
		{
			name: "conditional claim makes no change", reason: "审批已被另一个执行器领取", state: "ready",
			breakStore: func(t *testing.T, chat *Module, _ string) {
				i95ChatExec(t, chat, `CREATE TRIGGER no_claim BEFORE UPDATE OF dispatch_state ON approvals
					WHEN NEW.dispatch_state='executing' BEGIN SELECT RAISE(IGNORE); END`)
			},
			repairStore: func(t *testing.T, chat *Module) { i95ChatExec(t, chat, "DROP TRIGGER no_claim") },
		},
		{
			name: "legacy approval arguments unreadable", reason: "invalid character", state: "executing",
			breakStore: func(t *testing.T, chat *Module, id string) {
				i95ChatExec(t, chat, "UPDATE approvals SET args='unreadable legacy arguments' WHERE id=?", id)
			},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			const name = "approval-recovery.txt"
			const content = "exactly one approved file"
			const complete = "已按新批准保存一份唯一凭证。"
			call := llm.MockScript{ToolCalls: []llm.ToolCall{{ID: "write-delivery", Type: "function", Function: llm.FunctionCall{
				Name: "write_file", Arguments: `{"path":"approval-recovery.txt","content":"exactly one approved file"}`,
			}}}}
			model := llm.NewMockWithScripts(call, call, llm.MockScript{Deltas: []string{complete}})
			site := newFollowupSite(t, model)
			executor := &i95GatedApprovalExecutor{Module: site.chat, pauseAt: 2, entered: make(chan struct{}), released: make(chan struct{})}
			t.Cleanup(executor.release)
			site.tasks.StartDelay = 0
			site.tasks.SetExecutor(executor)
			mux := http.NewServeMux()
			site.chat.Register(mux)
			site.tasks.Register(mux)

			base := "/api/sessions/" + site.work + "/tasks"
			batch := fiveHTTP(t, mux, "POST", base, map[string]string{
				"mode": "react", "title": "写入独立批准凭证", "payload": "写入批准的文件 approval-recovery.txt",
			}, 201)
			id := batch["tasks"].([]any)[0].(map[string]any)["id"].(string)
			path := base + "/" + id
			first := waitI95ToolTask(t, site, id, func(task coretask.Task) bool { return task.WaitingReason == "confirmation" })
			old := i95ApprovalIDForTaskAttempt(t, site, id, first.Attempt)
			approve := func() {
				t.Helper()
				fiveHTTP(t, mux, "POST", path+"/confirmation", map[string]string{"decision": "confirm"}, 200)
			}
			approve()
			select {
			case <-executor.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("confirmation did not dispatch the original worker")
			}
			var ready string
			if err := site.store.QueryRow(t.Context(), "SELECT dispatch_state FROM approvals WHERE id=?", old).Scan(&ready); err != nil || ready != "ready" {
				t.Fatalf("user confirmation did not persist an attempt-scoped ready claim: %q (%v)", ready, err)
			}
			test.breakStore(t, site.chat, old)
			executor.release()
			failed := waitI95ToolTask(t, site, id, func(task coretask.Task) bool {
				return task.Status == coretask.StatusFailed && task.EndMessageID != ""
			})
			if failed.Attempt != first.Attempt || !strings.Contains(failed.FailReason, test.reason) || len(model.Requests()) != 1 {
				t.Fatalf("recovering the old approval performed unsound work: %+v, model calls=%d", failed, len(model.Requests()))
			}
			output := filepath.Join(site.chat.sandbox.Workspace, name)
			if _, err := os.Stat(output); !os.IsNotExist(err) {
				t.Fatalf("the old approval performed filesystem work: %v", err)
			}
			if test.repairStore != nil {
				test.repairStore(t, site.chat)
			}
			var dispatch string
			if err := site.store.QueryRow(t.Context(), "SELECT dispatch_state FROM approvals WHERE id=?", old).Scan(&dispatch); err != nil || dispatch != test.state {
				t.Fatalf("recovery changed the old approval's recorded claim: %q (%v)", dispatch, err)
			}
			files := "/api/sessions/" + site.work + "/files?kind=workspace"
			if visible := fiveHTTP(t, mux, "GET", files, nil, 200)["files"].([]any); len(visible) != 0 {
				t.Fatalf("failed claim published a file: %v", visible)
			}

			fiveHTTP(t, mux, "POST", path+"/retry", nil, 200)
			newAttempt := waitI95ToolTask(t, site, id, func(task coretask.Task) bool { return task.WaitingReason == "confirmation" })
			fresh := i95ApprovalIDForTaskAttempt(t, site, id, newAttempt.Attempt)
			if newAttempt.Attempt != first.Attempt+1 || old == fresh || len(model.Requests()) != 2 {
				t.Fatalf("retry inherited approval from the failed attempt: %+v %q %q", newAttempt, old, fresh)
			}
			approve()
			finished := waitI95ToolTask(t, site, id, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
			if finished.Attempt != newAttempt.Attempt || finished.Summary != complete || len(model.Requests()) != 3 {
				t.Fatalf("new authorization did not complete an independent attempt: %+v", finished)
			}
			published := fiveHTTP(t, mux, "GET", files, nil, 200)["files"].([]any)
			if len(published) != 1 || published[0].(map[string]any)["name"] != name ||
				generationHTTP(t, mux, published[0].(map[string]any)["downloadUrl"].(string)).Body.String() != content {
				t.Fatalf("approved retry did not produce one exact durable file: %v", published)
			}
		})
	}
}

type i95GatedApprovalExecutor struct {
	*Module
	calls    atomic.Int32
	pauseAt  int32
	once     sync.Once
	entered  chan struct{}
	released chan struct{}
}

func (g *i95GatedApprovalExecutor) release() {
	g.once.Do(func() { close(g.released) })
}

func (g *i95GatedApprovalExecutor) ExecuteTask(ctx context.Context, request coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
	return g.ExecuteTaskWithTrace(ctx, request, nil)
}

func (g *i95GatedApprovalExecutor) ExecuteTaskWithTrace(ctx context.Context, request coretask.ExecutionRequest, trace func(string, string)) (coretask.ExecutionResult, error) {
	if g.calls.Add(1) == g.pauseAt {
		close(g.entered)
		select {
		case <-ctx.Done():
			return coretask.ExecutionResult{}, ctx.Err()
		case <-g.released:
		}
	}
	return g.Module.ExecuteTaskWithTrace(ctx, request, trace)
}

func i95ApprovalIDForTaskAttempt(t *testing.T, site *followupSite, taskID string, attempt int) string {
	t.Helper()
	var id string
	if err := site.store.QueryRow(t.Context(), "SELECT id FROM approvals WHERE task_id=? AND task_attempt=? AND status='pending'", taskID, attempt).Scan(&id); err != nil {
		t.Fatalf("worker did not persist its attempt-scoped approval: %v", err)
	}
	return id
}

func TestIntegrationI95ProjectionTurnDeniedToolReceiptLetsTaskContinueWithoutWriting(t *testing.T) {
	const output = "declined-tool.txt"
	const final = "文件写入未获批准，只核对原始记录。"
	model := llm.NewMockWithScripts(
		llm.MockScript{ToolCalls: []llm.ToolCall{{ID: "not-authorized-write", Type: "function", Function: llm.FunctionCall{
			Name: "write_file", Arguments: `{"path":"declined-tool.txt","content":"not permitted by the operator"}`,
		}}}},
		llm.MockScript{Deltas: []string{final}},
	)
	site := newFollowupSite(t, model)
	site.tasks.StartDelay = 0
	site.tasks.SetExecutor(site.chat)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)

	base := "/api/sessions/" + site.work
	batch := fiveHTTP(t, mux, "POST", base+"/tasks", map[string]string{
		"mode": "react", "title": "检查交付前提", "payload": "核对内容，如果获批则写入 declined-tool.txt 文件",
	}, 201)
	id := batch["tasks"].([]any)[0].(map[string]any)["id"].(string)
	pending := waitI95ToolTask(t, site, id, func(task coretask.Task) bool { return task.WaitingReason == "confirmation" })
	approval := i95ApprovalIDForTaskAttempt(t, site, id, pending.Attempt)
	denied := fiveHTTP(t, mux, "POST", "/api/approvals/"+approval+"?sessionId="+site.work, map[string]string{"decision": "deny"}, 200)
	if denied["status"] != "denied" || denied["result"] != "denied by user" {
		t.Fatalf("denied tool did not preserve an explicit user receipt: %v", denied)
	}
	fiveHTTP(t, mux, "POST", base+"/tasks/"+id+"/confirmation", map[string]string{"decision": "confirm"}, 200)
	complete := waitI95ToolTask(t, site, id, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
	calls := model.Requests()
	if complete.Attempt != pending.Attempt || complete.Summary != final || len(calls) != 2 {
		t.Fatalf("user resumed a different or unauthorized task: %+v", complete)
	}
	var denial string
	for _, message := range calls[1].Messages {
		if message.Role == "tool" && message.ToolCallID == approval {
			denial = message.Content
		}
	}
	if denial != "denied by user" {
		t.Fatalf("previous denial was lost when reassembling model history: %q", denial)
	}
	if _, err := os.Stat(filepath.Join(site.chat.sandbox.Workspace, output)); !os.IsNotExist(err) {
		t.Fatalf("continuing after denial performed a prohibited write: %v", err)
	}
	if files := fiveHTTP(t, mux, "GET", base+"/files?kind=workspace", nil, 200)["files"].([]any); len(files) != 0 {
		t.Fatalf("the continued task advertised a denied file: %v", files)
	}
}
