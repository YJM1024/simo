package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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
			began := time.Now()
			var providerStarted atomic.Int64
			provider := loopProvider{func(ctx context.Context, request llm.ChatRequest) (<-chan llm.Event, error) {
				providerStarted.CompareAndSwap(0, int64(time.Since(began)))
				return model.Stream(ctx, request)
			}}
			site := newFollowupSite(t, provider)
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
			// Subscribe before admission, then verify the committed state when it
			// is published without continuously querying the worker's connection.
			stream, unsubscribe := site.events.Subscribe(ctx)
			defer unsubscribe()
			task, err := site.tasks.Create(ctx, coretask.NewTask{
				SessionID: site.work, Title: "读取并写入对账报表", Payload: "读取文件 closing-ledger.txt 并写入独立报告",
			})
			if err != nil {
				t.Fatal(err)
			}
			admittedAt := time.Since(began)
			wait := func(phase string, ready func(task coretask.Task) bool) coretask.Task {
				t.Helper()
				return waitI95PersistedConfirmationEvent(t, site, stream, task.ID, phase, ready, func() {
					t.Logf("confirmation fixture: admitted=%s provider_entered=%s provider_requests=%d elapsed=%s",
						admittedAt, time.Duration(providerStarted.Load()), len(model.Requests()), time.Since(began))
				})
			}
			wait("requires confirmation", func(task coretask.Task) bool { return task.WaitingReason == "confirmation" })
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
			completed := wait("decision persisted", func(row coretask.Task) bool { return row.Status == wantStatus })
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

func waitI95PersistedConfirmationEvent(t *testing.T, site *followupSite, stream <-chan eventlog.Event, taskID, phase string,
	ready func(coretask.Task) bool, diagnostic func()) coretask.Task {
	t.Helper()
	const limit = 3 * time.Second
	started := time.Now()
	defer diagnostic()
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	var published coretask.Task
	for {
		select {
		case event, open := <-stream:
			if !open {
				t.Fatalf("task events closed before %s for %s", phase, taskID)
			}
			if event.Type != eventlog.TypeTaskUpdated {
				continue
			}
			var state coretask.Task
			if err := json.Unmarshal(event.Payload, &state); err != nil {
				t.Fatalf("reading durable task update %d: %v", event.ID, err)
			}
			if state.ID != taskID {
				continue
			}
			published = state
			if !ready(state) {
				continue
			}
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			durable, err := site.tasks.Get(ctx, taskID)
			if err != nil || !ready(durable) || durable.Attempt != state.Attempt {
				t.Fatalf("%s event %d does not match committed task state: %+v / %v", phase, event.ID, durable, err)
			}
			t.Logf("committed task %s: elapsed=%s event=%d attempt=%d progress=%d start=%s end=%s",
				phase, time.Since(started), event.ID, durable.Attempt, durable.Progress, durable.ReportMessageID, durable.EndMessageID)
			return durable
		case <-deadline.C:
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			last, readErr := site.tasks.Get(ctx, taskID)
			var approvalCount, traceCount int
			approvalErr := site.store.QueryRow(ctx, "SELECT COUNT(*) FROM approvals WHERE task_id=?", taskID).Scan(&approvalCount)
			traceErr := site.store.QueryRow(ctx, `SELECT COUNT(*) FROM events
				WHERE type=? AND json_extract(payload,'$.taskId')=?`, eventlog.TypeTaskTrace, taskID).Scan(&traceCount)
			t.Fatalf("task did not reach %s in %s: published=%+v persisted=%+v read_error=%v approvals=%d/%v traces=%d/%v",
				phase, limit, published, last, readErr, approvalCount, approvalErr, traceCount, traceErr)
		}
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
