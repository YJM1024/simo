package chat

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
	"simo/internal/platform/tokenmeter"
)

func TestIntegrationTaskResumeActionRequiresApprovalAndContinuesThePersistedAttempt(t *testing.T) {
	const output = "task-resume-action-budget.txt"
	model := llm.NewMockWithScripts(
		llm.MockScript{
			ToolCalls: []llm.ToolCall{{ID: "budget-blocked-write", Type: "function", Function: llm.FunctionCall{
				Name: "write_file", Arguments: `{"path":"task-resume-action-budget.txt","content":"must not be written"}`,
			}}},
			Usage: &llm.Usage{PromptTokens: 5, CompletionTokens: 2, TotalTokens: 7, Model: "task-resume-action"},
		},
		llm.MockScript{
			Deltas: []string{"预算恢复后完成同一任务"},
			Usage:  &llm.Usage{PromptTokens: 2, CompletionTokens: 1, TotalTokens: 3, Model: "task-resume-action"},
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

	ctx := t.Context()
	stream, unsubscribe := site.events.Subscribe(ctx)
	defer unsubscribe()
	task, err := site.tasks.Create(ctx, coretask.NewTask{
		SessionID: site.work, Title: "预算暂停后的恢复动作", Payload: "完成受限预算下的报告",
	})
	if err != nil {
		t.Fatal(err)
	}
	paused := waitI95PersistedConfirmationEvent(t, site, stream, task.ID, "resource budget pause",
		func(current coretask.Task) bool {
			return current.WaitingReason == "resource" && current.Outcome == "budget_exceeded"
		}, func() {})
	if paused.Status != coretask.StatusRunning || paused.Attempt != 1 || paused.Progress != 5 {
		t.Fatalf("task did not persist the original budget-held attempt: %+v", paused)
	}
	detailPath := "/api/sessions/" + site.work + "/tasks/" + task.ID
	before := fiveHTTP(t, mux, http.MethodGet, detailPath, nil, http.StatusOK)
	stepID, _ := before["currentStepId"].(string)
	budget, _ := before["budget"].(map[string]any)
	if stepID == "" || budget["usedTokens"] != float64(7) || budget["maxTokens"] != float64(7) {
		t.Fatalf("paused action task has no matching persisted step/budget: %v", before)
	}
	if _, err := os.Stat(filepath.Join(site.chat.sandbox.Workspace, output)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("out-of-budget tool ran before the resume decision: %v", err)
	}

	resumeArgs := map[string]any{"sessionId": site.work, "taskId": task.ID, "reason": "继续完成原报告"}
	pending := fiveHTTP(t, mux, http.MethodPost, "/api/actions/task.resume", resumeArgs, http.StatusConflict)
	approvalID := stringArg(sol30ErrorCode(t, pending, "APPROVAL_REQUIRED"), "approvalId")
	if approvalID == "" {
		t.Fatalf("task.resume did not return its approval receipt: %v", pending)
	}
	// Raising the in-process allowance represents the existing approved budget
	// extension; it does not rewrite the task's persisted usage or attempt.
	site.tasks.MaxTokens = 100
	approved := i95ChatObjectAction(t, mux, "permission.approve", map[string]any{
		"sessionId": site.work, "id": approvalID, "decision": "allow_once",
	})
	if approved["approvalId"] != approvalID {
		t.Fatalf("resume approval returned a different receipt: %v", approved)
	}
	completed := waitI95PersistedConfirmationEvent(t, site, stream, task.ID, "approved task resume",
		func(current coretask.Task) bool { return current.Status == coretask.StatusDone }, func() {})
	if completed.Attempt != paused.Attempt || completed.WaitingReason != "" || completed.Outcome != "success" {
		t.Fatalf("approved resume changed attempt or failed to clear the hold: paused=%+v completed=%+v", paused, completed)
	}
	after := fiveHTTP(t, mux, http.MethodGet, detailPath, nil, http.StatusOK)
	pausedSteps, _ := before["steps"].([]any)
	completedSteps, _ := after["steps"].([]any)
	if len(pausedSteps) == 0 || len(completedSteps) != len(pausedSteps) {
		t.Fatalf("resume changed the persisted step set: before=%v after=%v", before["steps"], after["steps"])
	}
	resumedCurrentStepCompleted := false
	for index, raw := range completedSteps {
		completed, _ := raw.(map[string]any)
		paused, _ := pausedSteps[index].(map[string]any)
		if completed["id"] != paused["id"] || completed["seq"] != paused["seq"] {
			t.Fatalf("resume changed step identity/order at %d: before=%v after=%v", index, paused, completed)
		}
		if completed["status"] != "done" {
			t.Fatalf("resumed task left a step incomplete at %d: %v", index, completed)
		}
		if completed["id"] == stepID {
			resumedCurrentStepCompleted = true
		}
	}
	if !resumedCurrentStepCompleted {
		t.Fatalf("step active when approval was requested was not completed with its original identity: step=%s after=%v", stepID, completedSteps)
	}
	if !strings.Contains(completed.Summary, "预算恢复后完成同一任务") || len(model.Requests()) != 2 {
		t.Fatalf("resume did not continue once through the model: task=%+v requests=%d", completed, len(model.Requests()))
	}
	if _, err := os.Stat(filepath.Join(site.chat.sandbox.Workspace, output)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the denied write was replayed after resume: %v", err)
	}
}
