package chat

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
	"simo/internal/platform/tokenmeter"
)

func TestIntegrationI95ToolsTaskConfirmationKeepsCheckpointAndDispatchesOnce(t *testing.T) {
	for _, decision := range []string{"confirm", "cancel"} {
		t.Run(decision, func(t *testing.T) {
			const output = "confirmed-report.txt"
			const input = "closing-ledger.txt"
			model := llm.NewMockWithScripts(
				llm.MockScript{ToolCalls: []llm.ToolCall{
					{ID: "prior-read", Type: "function", Function: llm.FunctionCall{Name: "read_file", Arguments: `{"path":"closing-ledger.txt"}`}},
					{ID: "paused-write", Type: "function", Function: llm.FunctionCall{Name: "write_file", Arguments: `{"path":"confirmed-report.txt","content":"confirmed total 41"}`}},
				}, ReasoningDeltas: []string{"原始表先只读核对"}},
				llm.MockScript{Deltas: []string{"已整理对账报表\n复核完成。"}},
			)
			site := newFollowupSite(t, model)
			site.tasks.StartDelay = 0
			site.tasks.SetExecutor(site.chat)
			mux := http.NewServeMux()
			site.chat.Register(mux)
			site.tasks.Register(mux)

			if err := os.WriteFile(filepath.Join(site.chat.sandbox.Workspace, input), []byte("original amount 41"), 0600); err != nil {
				t.Fatal(err)
			}
			outPath := filepath.Join(site.chat.sandbox.Workspace, output)
			ctx := t.Context()
			task, err := site.tasks.Create(ctx, coretask.NewTask{
				SessionID: site.work, Title: "读取并写入对账报表", Payload: "读取文件 closing-ledger.txt 并写入独立报告",
			})
			if err != nil {
				t.Fatal(err)
			}
			waitI95ToolTask(t, site, task.ID, func(task coretask.Task) bool { return task.WaitingReason == "confirmation" })
			if _, err := os.Stat(outPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("output appeared before approval: %v", err)
			}
			pause := fiveHTTP(t, mux, "GET", "/api/sessions/"+site.work+"/tasks/"+task.ID, nil, http.StatusOK)
			pauseStep := pause["currentStepId"].(string)
			if pauseStep == "" {
				t.Fatal("paused task has no in-flight step")
			}
			approvals := fiveHTTP(t, mux, "GET", "/api/approvals?sessionId="+site.work, nil, http.StatusOK)["approvals"].([]any)
			if len(approvals) != 1 {
				t.Fatalf("read did not finish or gated write lost its receipt: %v", approvals)
			}
			operation := approvals[0].(map[string]any)
			if operation["status"] != "pending" || operation["tool"] != "write_file" {
				t.Fatalf("bad pending receipt: %v", operation)
			}
			approvalID := operation["id"].(string)
			route := "/api/sessions/" + site.work + "/tasks/" + task.ID + "/confirmation"
			remote := httptest.NewRequest("POST", route, strings.NewReader(`{"decision":"confirm"}`))
			remote.RemoteAddr = "192.0.2.30:3210"
			answer := httptest.NewRecorder()
			mux.ServeHTTP(answer, remote)
			if answer.Code != http.StatusForbidden || !strings.Contains(answer.Body.String(), "local_approval_required") {
				t.Fatalf("non-local confirmation was not rejected: %d %s", answer.Code, answer.Body.String())
			}
			decisionReceipt := fiveHTTP(t, mux, "POST", route, map[string]string{"decision": decision}, http.StatusOK)
			if decisionReceipt["stepId"] != pauseStep {
				t.Fatalf("decision skipped the paused step: %+v", decisionReceipt)
			}
			wantStatus := coretask.StatusDone
			wantApproval := "approved"
			if decision == "cancel" {
				wantStatus, wantApproval = coretask.StatusFailed, "denied"
			}
			completed := waitI95ToolTask(t, site, task.ID, func(row coretask.Task) bool { return row.Status == wantStatus })
			if completed.Attempt != task.Attempt || completed.WaitingReason != "" {
				t.Fatalf("unexpected final attempt: %+v", completed)
			}
			fiveHTTP(t, mux, "POST", route, map[string]string{"decision": decision}, http.StatusConflict)
			done := fiveHTTP(t, mux, "GET", "/api/approvals/"+approvalID, nil, http.StatusOK)["approval"].(map[string]any)
			if done["status"] != wantApproval || done["decidedBy"] != "task_confirmation" {
				t.Fatalf("decision and approval diverged: %+v", done)
			}
			all := model.Requests()
			if decision == "cancel" {
				if _, err := os.Stat(outPath); !errors.Is(err, os.ErrNotExist) || len(all) != 1 || completed.FailReason != "用户取消" {
					t.Fatalf("cancelled task resumed or wrote: %+v, calls=%d, stat=%v", completed, len(all), err)
				}
				return
			}
			if payload, err := os.ReadFile(outPath); err != nil || string(payload) != "confirmed total 41" {
				t.Fatalf("approved output = %q, err=%v", payload, err)
			}
			if len(all) != 2 || completed.Progress != 100 || completed.ReportMessageID == "" {
				t.Fatalf("task completed without the persisted report: %+v, calls=%d", completed, len(all))
			}
			results := map[string]string{}
			calls := map[string]bool{}
			for _, message := range all[1].Messages {
				for _, call := range message.ToolCalls {
					calls[call.ID] = true
				}
				if message.Role == "tool" {
					if !calls[message.ToolCallID] || results[message.ToolCallID] != "" {
						t.Fatalf("invalid tool history at resume: %+v", all[1].Messages)
					}
					results[message.ToolCallID] = message.Content
				}
			}
			if len(calls) != 2 || results["prior-read"] != "original amount 41" || !strings.Contains(results[approvalID], "OK:") {
				t.Fatalf("saved read and approval result not passed into resumed model: %v, calls=%v", results, calls)
			}
			if got := site.scalar(t, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.taskId')=? AND json_extract(payload,'$.tool')='write'", eventlog.TypeTaskTrace, task.ID); got != 1 {
				t.Fatalf("approved write produced %d action traces, want one", got)
			}
		})
	}
}

func waitI95ToolTask(t *testing.T, site *followupSite, id string, predicate func(coretask.Task) bool) coretask.Task {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var actual coretask.Task
	for time.Now().Before(deadline) {
		loaded, err := site.tasks.Get(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		actual = loaded
		if predicate(actual) {
			return actual
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("task did not reach required state: %+v", actual)
	return actual
}

func waitI95ApprovalResult(t *testing.T, mux *http.ServeMux, path string) map[string]any {
	t.Helper()
	deadline := time.NewTimer(35 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for {
		receipt := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, http.StatusOK)["approval"])
		if result := stringArg(receipt, "result"); result != "" {
			return receipt
		}
		select {
		case <-deadline.C:
			t.Fatalf("approved tool did not publish a result: %v", receipt)
		case <-poll.C:
		}
	}
}

func TestIntegrationI95ToolsModelTokenBudgetPausesAndResumesBeforeSideEffects(t *testing.T) {
	const output = "not-authorized-at-token-limit.txt"
	model := llm.NewMockWithScripts(
		llm.MockScript{
			ToolCalls: []llm.ToolCall{{ID: "blocked-by-budget", Type: "function", Function: llm.FunctionCall{
				Name: "write_file", Arguments: `{"path":"not-authorized-at-token-limit.txt","content":"never written"}`,
			}}},
			Usage: &llm.Usage{PromptTokens: 5, CompletionTokens: 2, TotalTokens: 7, Model: "test-model"},
		},
		llm.MockScript{
			Deltas: []string{"采用现有审计记录完成报表"},
			Usage:  &llm.Usage{PromptTokens: 2, CompletionTokens: 1, TotalTokens: 3, Model: "test-model"},
		},
	)
	site := newFollowupSite(t, model)
	site.chat.meter = tokenmeter.New()
	site.chat.maxOutputTokens = 100
	site.tasks.StartDelay = 0
	site.tasks.MaxTokens = 7
	site.tasks.SetExecutor(site.chat)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)

	task, err := site.tasks.Create(t.Context(), coretask.NewTask{
		SessionID: site.work, Title: "写入工作报告", Payload: "根据内部账目编制报告",
	})
	if err != nil {
		t.Fatal(err)
	}
	paused := waitI95ToolTask(t, site, task.ID, func(task coretask.Task) bool { return task.WaitingReason == "resource" })
	if paused.Status != coretask.StatusRunning || paused.Outcome != "budget_exceeded" || !strings.Contains(paused.Summary, "已用 7，上限 7") {
		t.Fatalf("wrong outcome at token budget: %+v", paused)
	}
	if n := site.scalar(t, "SELECT COUNT(*) FROM approvals WHERE task_id=?", task.ID); n != 0 {
		t.Fatalf("out-of-budget call created %d approval records", n)
	}
	route := "/api/sessions/" + site.work + "/tasks/" + task.ID
	details := fiveHTTP(t, mux, "GET", route, nil, http.StatusOK)
	if budget := details["budget"].(map[string]any); budget["usedTokens"] != float64(7) || budget["maxTokens"] != float64(7) {
		t.Fatalf("details disagree with model usage: %v", budget)
	}
	resume := fiveHTTP(t, mux, "POST", route+"/resume", map[string]string{"reason": "继续完成原报告"}, http.StatusOK)
	if resume["resumedStepId"] == "" || resume["resumedStepId"] != details["currentStepId"] {
		t.Fatalf("resume moved to a different step: %v", resume)
	}
	completed := waitI95ToolTask(t, site, task.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
	if completed.Summary != "采用现有审计记录完成报表" || completed.Attempt != task.Attempt || completed.TriggerCount != 1 {
		t.Fatalf("wrong completed report or attempt: %+v", completed)
	}
	if _, err := os.Stat(filepath.Join(site.chat.sandbox.Workspace, output)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending model tool escaped token budget: %v", err)
	}
	requests := model.Requests()
	if len(requests) != 2 {
		t.Fatalf("provider called %d times, want one call on each side of the pause", len(requests))
	}
	if requests[0].MaxTokens != 7 || requests[1].MaxTokens != 100 {
		t.Fatalf("model received token limits %d and %d, want 7 and 100 after extension", requests[0].MaxTokens, requests[1].MaxTokens)
	}
	for _, msg := range requests[1].Messages {
		if msg.Role == "tool" || len(msg.ToolCalls) != 0 {
			t.Fatalf("unfinished tool was replayed after budget resume: %+v", msg)
		}
	}
	usage := fiveHTTP(t, mux, "GET", "/api/usage", nil, http.StatusOK)["byRole"].(map[string]any)["task"].(map[string]any)
	if usage["totalTokens"] != float64(10) || usage["model"] != "test-model" {
		t.Fatalf("usage endpoint lost recorded provider totals: %v", usage)
	}
}
