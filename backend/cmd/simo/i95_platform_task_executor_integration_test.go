package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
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
	"simo/internal/modules/tasks"
	"simo/internal/platform/config"
	platformlog "simo/internal/platform/log"
	"simo/internal/platform/sqlite"
)

func i95ExecSQL(t *testing.T, db *sqlite.DB, statement string, values ...any) {
	t.Helper()
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), statement, values...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func i95TaskModelSite(t *testing.T, model http.Handler) i95LiveSite {
	t.Helper()
	return i95TaskModelSiteWithLogger(t, model, platformlog.Discard())
}

func i95TaskModelSiteWithLogger(t *testing.T, model http.Handler, logger *slog.Logger) i95LiveSite {
	t.Helper()
	server := httptest.NewServer(model)
	t.Cleanup(server.Close)
	cfg := i95IsolatedConfig(t)
	cfg.ModelMode = config.ModelReal
	cfg.LLM.APIKey, cfg.LLM.BaseURL, cfg.LLM.Model = "local-task-fixture", server.URL+"/v1", "offline-report"
	return i95OpenSiteWithLogger(t, cfg, logger)
}

func i95StartTask(t *testing.T, site i95LiveSite, title string) coretask.Task {
	t.Helper()
	data := i95HTTP(t, site, "POST", "/api/sessions/main/tasks", coretask.BatchCreateInput{
		Mode: "react", Title: title, Goal: title, Payload: "Read the simulated invoice and summarize it.",
	}, 201)
	result := i95Decode[coretask.BatchCreateResult](t, data)
	if len(result.Tasks) != 1 || result.Tasks[0].ID == "" || result.Tasks[0].SessionID != "main" {
		t.Fatalf("task admission = %+v", result)
	}
	return result.Tasks[0]
}

func i95ReadTask(t *testing.T, site i95LiveSite, id string, ready func(coretask.Task) bool) coretask.Task {
	t.Helper()
	if site.events == nil {
		t.Fatal("task event journal is unavailable for event-driven task wait")
	}
	stream, unsubscribe := site.events.Subscribe(t.Context())
	defer unsubscribe()
	read := func() coretask.Task {
		return i95Decode[struct{ Task coretask.Task }](t,
			i95HTTP(t, site, "GET", "/api/sessions/main/tasks/"+id, nil, 200)).Task
	}
	result := read()
	if ready(result) {
		return result
	}
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	// Persisted task.updated events are the normal wakeup. A low-frequency
	// readback also covers a durable event whose post-commit broadcast failed,
	// without hammering the single SQLite connection every few milliseconds.
	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case event, open := <-stream:
			if !open {
				t.Fatalf("task event stream closed before task %s reached the requested state", id)
			}
			if event.Type != eventlog.TypeTaskUpdated {
				continue
			}
			var payload struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(event.Payload, &payload) != nil || payload.ID != id {
				continue
			}
			result = read()
			if ready(result) {
				return result
			}
		case <-poll.C:
			result = read()
			if ready(result) {
				return result
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for user-visible task state; last read: %+v", result)
		}
	}
}

func i95TaskArtifactArea(t *testing.T, site i95LiveSite, owner []string, taskID, area string) string {
	t.Helper()
	relative, err := site.sandbox.TaskArtifactDir(owner, taskID, area)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(site.sandbox.Artifacts, relative)
}

func i95RequireNoTaskArtifactFiles(t *testing.T, directory string) {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if !os.IsNotExist(err) && (err != nil || len(entries) != 0) {
		t.Fatalf("uncommitted directory %s contains files %v (%v)", directory, entries, err)
	}
}

func i95ReadTaskArtifactReport(t *testing.T, site i95LiveSite, directory string, id string, attempt int) string {
	t.Helper()
	var scope, relative string
	name := fmt.Sprintf("report-attempt-%d.md", attempt)
	if err := site.db.QueryRow(t.Context(), `SELECT storage_scope,rel_path FROM task_artifacts
		WHERE task_id=? AND name=? AND delivery_kind='internal'`, id, name).Scan(&scope, &relative); err != nil {
		t.Fatal(err)
	}
	path, err := site.sandbox.ResolveArtifact(filepath.FromSlash(relative))
	if err != nil || scope != coretask.ArtifactStorageArtifacts || filepath.Dir(path) != directory {
		t.Fatalf("formal report %s recorded %q under %q (%v)", name, relative, scope, err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestIntegrationRealTaskReportRollbackRemovesUncommittedFileBeforeSuccessfulRetry(t *testing.T) {
	var calls atomic.Int32
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		i95ModelEvents(w,
			`{"choices":[{"delta":{"content":"核验完成，已支付 451 元。"}}],"usage":{"prompt_tokens":9,"completion_tokens":6,"total_tokens":15}}`, "[DONE]")
	}))
	i95ExecSQL(t, site.db, `CREATE TRIGGER block_complete_report BEFORE UPDATE OF status ON tasks
		WHEN NEW.status='done' BEGIN SELECT RAISE(ABORT, 'report commit fixture'); END`)
	item := i95StartTask(t, site, "付款凭证核验")
	failed := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusFailed && task.EndMessageID != "" })
	if failed.Attempt != 1 || !strings.Contains(failed.FailReason, "保存任务报告失败") || !strings.Contains(failed.FailReason, "report commit fixture") || calls.Load() != 1 {
		t.Fatalf("report write failure not visible: %+v", failed)
	}
	area := i95TaskArtifactArea(t, site, []string{"main"}, item.ID, "_internal")
	i95RequireNoTaskArtifactFiles(t, area)
	var rows int
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM task_artifacts WHERE task_id=?`, item.ID).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("rolled-back report metadata exists: %d / %v", rows, err)
	}
	i95ExecSQL(t, site.db, `DROP TRIGGER block_complete_report`)
	retryPath := "/api/sessions/main/tasks/" + item.ID + "/retry"
	var originalFailedSteps int
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM task_steps WHERE task_id=? AND status='failed'`, item.ID).Scan(&originalFailedSteps); err != nil || originalFailedSteps == 0 {
		t.Fatalf("execution failure was not visible in its durable step: %d / %v", originalFailedSteps, err)
	}
	i95ExecSQL(t, site.db, `CREATE TRIGGER reserve_failed_attempt BEFORE UPDATE OF attempt ON tasks WHEN NEW.attempt > OLD.attempt
		BEGIN SELECT RAISE(ABORT, 'retry storage unavailable'); END`)
	i95HTTP(t, site, "POST", retryPath, nil, 500)
	stored := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "GET", "/api/sessions/main/tasks/"+item.ID, nil, 200)).Task
	if stored.Status != coretask.StatusFailed || stored.Attempt != 1 || stored.EndMessageID != failed.EndMessageID || calls.Load() != 1 {
		t.Fatalf("failed retry published an attempt: %+v / %d", stored, calls.Load())
	}
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM task_steps WHERE task_id=? AND status='failed'`, item.ID).Scan(&rows); err != nil || rows != originalFailedSteps {
		t.Fatalf("failed retry erased the previous attempt's steps: %d / %v", rows, err)
	}
	i95ExecSQL(t, site.db, `DROP TRIGGER reserve_failed_attempt`)
	retry := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "POST", retryPath, nil, 200))
	if retry.Task.ID != item.ID || retry.Task.Attempt != 2 || retry.Task.Progress != 0 || retry.Task.Status != coretask.StatusQueued {
		t.Fatalf("retry returned %+v", retry.Task)
	}
	finished := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
	if finished.Attempt != 2 || finished.Progress != 100 || finished.EndMessageID == failed.EndMessageID || calls.Load() != 2 {
		t.Fatalf("second attempt did not finish independently: %+v", finished)
	}
	if report := i95ReadTaskArtifactReport(t, site, area, item.ID, 2); !strings.Contains(report, "451 元") {
		t.Fatalf("committed report = %q", report)
	}
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM messages WHERE id IN (?,?) AND task_id=?`, failed.EndMessageID, finished.EndMessageID, item.ID).Scan(&rows); err != nil || rows != 2 {
		t.Fatalf("failure and success receipts = %d / %v", rows, err)
	}
}

func TestIntegrationRealModelExhaustedBudgetResumesTheSameAttemptAndStep(t *testing.T) {
	t.Setenv("SIMO_TASK_MAX_TOKENS", "50")
	var calls atomic.Int32
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokens := 8
		if calls.Add(1) == 1 {
			tokens = 80
		}
		i95ModelEvents(w, fmt.Sprintf(`{"choices":[{"delta":{"content":"凭证核验完成"}}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":%d}}`, tokens), "[DONE]")
	}))
	item := i95StartTask(t, site, "待追加预算的凭证核对")
	paused := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool { return task.WaitingReason == "resource" })
	if paused.Attempt != 1 || paused.ReportMessageID == "" || paused.Outcome != "budget_exceeded" || paused.EndMessageID != "" || paused.Progress >= 100 {
		t.Fatalf("budget hold = %+v", paused)
	}
	var expectedStep string
	if err := site.db.QueryRow(t.Context(), `SELECT id FROM task_steps WHERE task_id = ? AND status = 'running'`, item.ID).Scan(&expectedStep); err != nil {
		t.Fatalf("running step not persisted: %v", err)
	}
	resumePath := "/api/sessions/main/tasks/" + item.ID + "/resume"
	invalid := i95HTTP(t, site, "POST", resumePath, map[string]string{"reason": strings.Repeat("补", 201)}, 400)
	if !strings.Contains(string(invalid), "invalid_argument") || !strings.Contains(string(invalid), "200") {
		t.Fatalf("invalid budget approval explanation = %s", invalid)
	}
	// An older budget checkpoint can contain a normalized pending step even
	// though the task itself retains the running/resource state.
	i95ExecSQL(t, site.db, `UPDATE task_steps SET status='pending', started_at=0 WHERE id=?`, expectedStep)
	i95ExecSQL(t, site.db, `CREATE TRIGGER refuse_budget_step BEFORE UPDATE OF status ON task_steps
		WHEN OLD.status='pending' AND NEW.status='running' BEGIN SELECT RAISE(ABORT,'step storage unavailable'); END`)
	i95HTTP(t, site, "POST", resumePath, map[string]string{"reason": "追加凭证核验预算"}, 500)
	waiting := i95Decode[tasks.ConvDetail](t, i95HTTP(t, site, "GET", "/api/sessions/main/tasks/"+item.ID, nil, 200))
	if waiting.Task.WaitingReason != "resource" || waiting.Task.TriggerCount != paused.TriggerCount ||
		waiting.Task.ReportMessageID != paused.ReportMessageID || calls.Load() != 1 || len(waiting.Steps) == 0 ||
		waiting.Steps[0].ID != expectedStep || waiting.Steps[0].Status != "pending" {
		t.Fatalf("failed normalized step update exposed a budget resume: %+v / %d", waiting, calls.Load())
	}
	i95ExecSQL(t, site.db, `DROP TRIGGER refuse_budget_step`)
	i95ExecSQL(t, site.db, `CREATE TRIGGER temporarily_refuse_budget_resume BEFORE UPDATE OF waiting_reason ON tasks
		WHEN OLD.waiting_reason='resource' AND NEW.waiting_reason='' BEGIN SELECT RAISE(ABORT, 'budget store unavailable'); END`)
	i95HTTP(t, site, "POST", resumePath, map[string]string{"reason": "追加凭证核验预算"}, 500)
	current := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "GET", "/api/sessions/main/tasks/"+item.ID, nil, 200)).Task
	if current.WaitingReason != "resource" || current.TriggerCount != paused.TriggerCount || current.Attempt != paused.Attempt ||
		current.ReportMessageID != paused.ReportMessageID || calls.Load() != 1 {
		t.Fatalf("failed resource transaction resumed upstream work: %+v / %d", current, calls.Load())
	}
	var rolledBack string
	if err := site.db.QueryRow(t.Context(), `SELECT status FROM task_steps WHERE id=?`, expectedStep).Scan(&rolledBack); err != nil || rolledBack != "pending" {
		t.Fatalf("failed task write retained the earlier step transition: %q / %v", rolledBack, err)
	}
	i95ExecSQL(t, site.db, `DROP TRIGGER temporarily_refuse_budget_resume`)
	resumed := i95Decode[struct {
		Task          coretask.Task
		ResumedStepID string
	}](t, i95HTTP(t, site, "POST", resumePath, map[string]string{"reason": "追加凭证核验预算"}, 200))
	if resumed.Task.Attempt != 1 || resumed.Task.WaitingReason != "" || resumed.ResumedStepID != expectedStep || resumed.Task.ReportMessageID != paused.ReportMessageID {
		t.Fatalf("resource resume = %+v; original step %q", resumed, expectedStep)
	}
	final := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
	if final.Attempt != 1 || final.Progress != 100 || final.EndMessageID == "" || final.ReportMessageID != paused.ReportMessageID || calls.Load() != 2 {
		t.Fatalf("resumed model did not finish the original attempt: %+v", final)
	}
}

func TestIntegrationNativeCancellationRetriesAfterItsStepResetCannotCommit(t *testing.T) {
	started, halted := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) != 1 {
			http.Error(w, "unexpected native replay", http.StatusServiceUnavailable)
			return
		}
		i95ModelEvents(w, `{"choices":[{"delta":{"reasoning_content":"等待验收"}}]}`)
		close(started)
		<-r.Context().Done()
		close(halted)
	}))
	i95WorkflowService(t, site).StartDelay = 0
	item := i95StartTask(t, site, "待停止的供应核查")
	select {
	case <-started:
	case <-time.After(8 * time.Second):
		t.Fatal("active task did not reach the real model")
	}
	path := "/api/sessions/main/tasks/" + item.ID
	read := func() tasks.ConvDetail {
		t.Helper()
		return i95Decode[tasks.ConvDetail](t, i95HTTP(t, site, "GET", path, nil, 200))
	}
	active := read()
	if len(active.Steps) == 0 || active.Steps[0].Status != "running" || active.Task.ReportMessageID == "" {
		t.Fatalf("model ran without its durable start and step: %+v", active)
	}
	i95ExecSQL(t, site.db, `CREATE TRIGGER refuse_cancellation_step BEFORE UPDATE OF status ON task_steps
		WHEN OLD.status='running' AND NEW.status='pending' BEGIN SELECT RAISE(ABORT,'step reset unavailable'); END`)
	i95HTTP(t, site, "POST", path+"/cancel", nil, 500)
	select {
	case <-halted:
	case <-time.After(4 * time.Second):
		t.Fatal("cancellation left the remote model stream open")
	}
	retained := read()
	if retained.Task.Status != coretask.StatusRunning || retained.Task.EndMessageID != "" ||
		retained.Task.ReportMessageID != active.Task.ReportMessageID || len(retained.Steps) == 0 ||
		retained.Steps[0].ID != active.Steps[0].ID || retained.Steps[0].Status != "running" {
		t.Fatalf("failed step reset published a partial cancellation: %+v", retained)
	}
	i95ExecSQL(t, site.db, `DROP TRIGGER refuse_cancellation_step`)
	cancel := func() struct {
		Task    coretask.Task
		Changed bool
	} {
		t.Helper()
		return i95Decode[struct {
			Task    coretask.Task
			Changed bool
		}](t, i95HTTP(t, site, "POST", path+"/cancel", nil, 200))
	}
	stopped := cancel()
	if !stopped.Changed || stopped.Task.Status != coretask.StatusCancelled || stopped.Task.EndMessageID == "" || stopped.Task.Attempt != 1 {
		t.Fatalf("same-attempt cancellation could not recover: %+v", stopped)
	}
	settled := read()
	if len(settled.Steps) == 0 || settled.Steps[0].ID != active.Steps[0].ID || settled.Steps[0].Status != "pending" || settled.Steps[0].StartedAt != 0 {
		t.Fatalf("terminal cancellation left the original step running: %+v", settled)
	}
	if replayed := cancel(); replayed.Changed || replayed.Task.EndMessageID != stopped.Task.EndMessageID || calls.Load() != 1 {
		t.Fatalf("repeated cancel issued another receipt or model request: %+v / %d", replayed, calls.Load())
	}
}

func TestIntegrationRealTaskConfirmationOwnsToolApprovalAndItsDurableFile(t *testing.T) {
	for _, decision := range []string{"confirm", "cancel"} {
		t.Run(decision, func(t *testing.T) {
			const (
				fileName = "monthly-audit.txt"
				contents = "Q-804 settlement: checked"
			)
			var requests atomic.Int32
			modelHistory := make(chan string, 1)
			arguments, err := json.Marshal(map[string]string{"file_path": fileName, "content": contents})
			if err != nil {
				t.Fatal(err)
			}
			call := fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"write-audit","type":"function","function":{"name":"write","arguments":%q}}]},"finish_reason":"tool_calls"}]}`, arguments)
			site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request i95ModelRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					http.Error(w, "invalid task model request", http.StatusBadRequest)
					return
				}
				switch requests.Add(1) {
				case 1:
					i95ModelEvents(w, call, "[DONE]")
				case 2:
					var toolResult string
					for _, message := range request.Messages {
						if message.Role == "tool" {
							toolResult = message.Content
						}
					}
					modelHistory <- toolResult
					i95ModelEvents(w, `{"choices":[{"delta":{"content":"凭证写入并已验收"}}]}`, "[DONE]")
				default:
					http.Error(w, "unexpected extra task run", http.StatusInternalServerError)
				}
			}))
			item := i95StartTask(t, site, "写入本月凭证核验文件")
			waiting := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool { return task.WaitingReason == "confirmation" })
			if waiting.Status != coretask.StatusRunning || waiting.Outcome != "paused" || waiting.Attempt != 1 {
				t.Fatalf("pending confirmation = %+v", waiting)
			}
			path := "/api/sessions/main/tasks/" + item.ID
			file := filepath.Join(site.sandbox.Workspace, fileName)
			if _, err := os.Stat(file); !os.IsNotExist(err) {
				t.Fatalf("unconfirmed task wrote file: %v", err)
			}
			var approvalID, approvalStatus, storedDecision, dispatchState, decidedBy string
			readApproval := func() {
				t.Helper()
				if err := site.db.QueryRow(t.Context(), `SELECT id,status,decision,dispatch_state,decided_by FROM approvals
					WHERE task_id=? AND task_attempt=?`, item.ID, item.Attempt).Scan(&approvalID, &approvalStatus, &storedDecision, &dispatchState, &decidedBy); err != nil {
					t.Fatal(err)
				}
			}
			readApproval()
			originalApprovalID := approvalID
			if approvalStatus != "pending" || requests.Load() != 1 {
				t.Fatalf("task approval before decision = %q / %d", approvalStatus, requests.Load())
			}
			for _, invalid := range []struct {
				input tasks.ConfirmationInput
				want  string
			}{
				{tasks.ConfirmationInput{Decision: "postpone"}, "confirm 或 cancel"},
				{tasks.ConfirmationInput{Decision: decision, Note: strings.Repeat("请", 501)}, "500"},
			} {
				body := i95HTTP(t, site, "POST", path+"/confirmation", invalid.input, 400)
				if !strings.Contains(string(body), "invalid_argument") || !strings.Contains(string(body), invalid.want) {
					t.Fatalf("invalid confirmation returned %s", body)
				}
			}
			i95ExecSQL(t, site.db, `CREATE TRIGGER postpone_task_approval BEFORE UPDATE OF status ON approvals
				WHEN NEW.decided_by='task_confirmation' BEGIN SELECT RAISE(ABORT, 'approval storage unavailable'); END`)
			i95HTTP(t, site, "POST", path+"/confirmation", tasks.ConfirmationInput{Decision: decision}, 500)
			readApproval()
			parked := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "GET", path, nil, 200)).Task
			if approvalStatus != "pending" || storedDecision != "" || parked.WaitingReason != "confirmation" ||
				parked.ReportMessageID != waiting.ReportMessageID || parked.EndMessageID != "" || requests.Load() != 1 {
				t.Fatalf("uncommitted approval escaped its transaction: %+v / %s / %q", parked, approvalStatus, storedDecision)
			}
			i95ExecSQL(t, site.db, "DROP TRIGGER postpone_task_approval")
			type outcome struct {
				code int
				data []byte
				err  error
			}
			admit := make(chan struct{})
			responses := make(chan outcome, 2)
			for range 2 {
				go func() {
					<-admit
					code, body, err := i95HTTPCall(t.Context(), site, "POST", path+"/confirmation", tasks.ConfirmationInput{Decision: decision})
					responses <- outcome{code, body, err}
				}()
			}
			close(admit)
			type decisionReceipt struct {
				Task   coretask.Task
				StepID string
			}
			var receipt decisionReceipt
			codes := map[int]int{}
			for range 2 {
				response := <-responses
				if response.err != nil {
					t.Error(response.err)
				}
				codes[response.code]++
				if response.code == 200 {
					receipt = i95Decode[decisionReceipt](t, response.data)
				}
				if response.code == 409 && !strings.Contains(string(response.data), "task_state_conflict") {
					t.Errorf("pending confirmation conflict returned %s", response.data)
				}
			}
			if codes[200] != 1 || codes[409] != 1 {
				t.Fatalf("concurrent confirmation writers returned %v", codes)
			}
			if receipt.StepID == "" || receipt.Task.Attempt != 1 || receipt.Task.WaitingReason != "" {
				t.Fatalf("task decision receipt = %+v", receipt)
			}
			if decision == "cancel" {
				readApproval()
				if approvalID != originalApprovalID || approvalStatus != "denied" || storedDecision != "deny" || dispatchState != "done" ||
					decidedBy != "task_confirmation" || receipt.Task.Status != coretask.StatusFailed || receipt.Task.Outcome != "cancelled_by_user" ||
					receipt.Task.EndMessageID == "" || requests.Load() != 1 {
					t.Fatalf("cancel result = %+v / %s %s %s %s %d", receipt, approvalID, approvalStatus, dispatchState, decidedBy, requests.Load())
				}
				if _, err := os.Stat(file); !os.IsNotExist(err) {
					t.Fatalf("cancelled task wrote file: %v", err)
				}
				return
			}
			finished := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
			readApproval()
			if approvalID != originalApprovalID || approvalStatus != "approved" || storedDecision != "allow_once" || dispatchState != "done" ||
				decidedBy != "task_confirmation" || finished.Attempt != 1 || finished.EndMessageID == "" || requests.Load() != 2 {
				t.Fatalf("confirm result = %+v / %s %s %s %s %d", finished, approvalID, approvalStatus, dispatchState, decidedBy, requests.Load())
			}
			select {
			case history := <-modelHistory:
				if !strings.Contains(history, fileName) {
					t.Fatalf("model continuation lost approved tool result: %q", history)
				}
			default:
				t.Fatal("task completed without a model continuation")
			}
			if data, err := os.ReadFile(file); err != nil || string(data) != contents {
				t.Fatalf("approved native file = %q / %v", data, err)
			}
			deliveries := i95Decode[struct{ Deliverables []coretask.Artifact }](t, i95HTTP(t, site, "GET", path, nil, 200)).Deliverables
			var matches int
			for _, delivery := range deliveries {
				if delivery.Name == fileName {
					matches++
					if data := i95HTTP(t, site, "GET", "/api/artifacts/"+delivery.ID+"/content", nil, 200); string(data) != contents {
						t.Fatalf("task delivery response = %q", data)
					}
				}
			}
			if matches != 1 {
				t.Fatalf("task delivery count = %d / %+v", matches, deliveries)
			}
		})
	}
}

func TestIntegrationReadOnlyTaskAuditsDeniedWritesAndKeepsOriginalFile(t *testing.T) {
	for _, terminal := range []string{coretask.StatusDone, coretask.StatusFailed} {
		t.Run(terminal, func(t *testing.T) {
			var requests atomic.Int32
			observedTools := make(chan []i95ModelMessage, 1)
			site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if requests.Add(1) == 1 {
					i95ModelEvents(w, `{"choices":[{"delta":{"tool_calls":[`+
						`{"index":0,"id":"write-note","type":"function","function":{"name":"write","arguments":"{\"file_path\":\"new-note.txt\",\"content\":\"draft\"}"}},`+
						`{"index":1,"id":"edit-note","type":"function","function":{"name":"edit","arguments":"{\"file_path\":\"signed-note.txt\",\"old_string\":\"signed\",\"new_string\":\"revised\"}"}}]},"finish_reason":"tool_calls"}]}`, "[DONE]")
					return
				}
				var input i95ModelRequest
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					http.Error(w, "invalid task model request", http.StatusBadRequest)
					return
				}
				var tools []i95ModelMessage
				for _, message := range input.Messages {
					if message.Role == "tool" {
						tools = append(tools, message)
					}
				}
				select {
				case observedTools <- tools:
				default:
				}
				if terminal == coretask.StatusFailed {
					http.Error(w, "local model unavailable", http.StatusServiceUnavailable)
					return
				}
				i95ModelEvents(w, `{"choices":[{"delta":{"content":"只读核验完成，未修改已签收文件。"}}]}`, "[DONE]")
			}))
			root := site.sandbox.Workspace
			existing := filepath.Join(root, "signed-note.txt")
			if err := os.WriteFile(existing, []byte("signed"), 0600); err != nil {
				t.Fatal(err)
			}
			i95HTTP(t, site, "POST", "/api/permissions", map[string]string{"sessionId": "main", "sandbox": "read-only"}, 200)
			item := i95StartTask(t, site, "读取并核验已签收文件")
			got := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool { return task.Status == terminal && task.EndMessageID != "" })
			if got.Attempt != 1 || got.WaitingReason != "" || requests.Load() != 2 {
				t.Fatalf("read-only task stayed pending or reran: %+v / %d", got, requests.Load())
			}
			select {
			case tools := <-observedTools:
				if len(tools) != 2 || !strings.Contains(tools[0].Content, "sandbox_denied") || !strings.Contains(tools[1].Content, "sandbox_denied") {
					t.Fatalf("provider missed authoritative tool denials: %+v", tools)
				}
			default:
				t.Fatal("model did not observe the read-only tool decisions")
			}
			if terminal == coretask.StatusDone {
				detail := i95Decode[struct {
					Traces []struct{ Category, Tool, Text string }
				}](t, i95HTTP(t, site, "GET", "/api/sessions/main/tasks/"+item.ID, nil, 200))
				denials := map[string]string{}
				for _, trace := range detail.Traces {
					if trace.Category == "observe" && strings.Contains(trace.Text, "403 permission_denied") {
						denials[trace.Tool] = trace.Text
					}
				}
				if len(denials) != 2 || !strings.Contains(denials["write"], "new-note.txt") || !strings.Contains(denials["edit"], "signed-note.txt") {
					t.Fatalf("task's durable denial audit = %v", denials)
				}
			} else if !strings.Contains(got.FailReason, "permission_denied tool=write path=new-note.txt") ||
				!strings.Contains(got.FailReason, "另有 1 个工具调用被拒绝") {
				t.Fatalf("model failure hid the read-only rejection: %q", got.FailReason)
			}
			if data, err := os.ReadFile(existing); err != nil || string(data) != "signed" {
				t.Fatalf("signed file changed: %q / %v", data, err)
			}
			if _, err := os.Stat(filepath.Join(root, "new-note.txt")); !os.IsNotExist(err) {
				t.Fatalf("forbidden new document appeared: %v", err)
			}
			var approvals int
			if err := site.db.QueryRow(t.Context(), "SELECT count(*) FROM approvals WHERE task_id=?", item.ID).Scan(&approvals); err != nil || approvals != 0 {
				t.Fatalf("read-only cap emitted a pending write approval: %d / %v", approvals, err)
			}
		})
	}
}

func TestIntegrationNativeTaskInterruptedByServiceRestartCanRunNewAttempt(t *testing.T) {
	var calls atomic.Int32
	streamStarted, streamCanceled := make(chan struct{}), make(chan struct{})
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			i95ModelEvents(w, `{"choices":[{"delta":{"reasoning_content":"核验原始订单"}}]}`)
			close(streamStarted)
			<-r.Context().Done()
			close(streamCanceled)
		case 2:
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"已校验订单 Q-804"}}]}`, "[DONE]")
		default:
			http.Error(w, "unexpected task replay", http.StatusInternalServerError)
		}
	}))
	task := i95StartTask(t, site, "读取本月订单")
	select {
	case <-streamStarted:
	case <-time.After(8 * time.Second):
		t.Fatal("first app did not dispatch the task to the live model")
	}
	running := i95ReadTask(t, site, task.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusRunning })
	if running.ReportMessageID == "" || running.Attempt != 1 || running.StartedAt <= 0 {
		t.Fatalf("attempt did not persist its startup receipt: %+v", running)
	}
	site.Server.Close()
	if err := site.app.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-streamCanceled:
	case <-time.After(5 * time.Second):
		t.Fatal("closed app left an upstream model connection running")
	}
	reopened := i95OpenSite(t, site.cfg)
	path := "/api/sessions/main/tasks/" + task.ID
	type durableAttempt struct {
		Task  coretask.Task
		Steps []struct{ ID, Status string }
	}
	recovered := i95Decode[durableAttempt](t, i95HTTP(t, reopened, "GET", path, nil, 200))
	if recovered.Task.Status != coretask.StatusInterrupted || recovered.Task.Attempt != 1 ||
		recovered.Task.ReportMessageID != running.ReportMessageID || recovered.Task.StartedAt != running.StartedAt ||
		recovered.Task.EndMessageID != "" || calls.Load() != 1 {
		t.Fatalf("startup did not preserve the interrupted attempt: %+v / %d", recovered, calls.Load())
	}
	if len(recovered.Steps) == 0 {
		t.Fatal("restart discarded normalized steps")
	}
	for _, step := range recovered.Steps {
		if step.ID == "" || step.Status != "pending" {
			t.Fatalf("interrupted execution still shows an active step: %+v", step)
		}
	}
	retry := i95Decode[durableAttempt](t, i95HTTP(t, reopened, "POST", path+"/retry", nil, 200))
	if retry.Task.ID != task.ID || retry.Task.Attempt != 2 || retry.Task.ReportMessageID != "" || retry.Task.Progress != 0 {
		t.Fatalf("retry did not start a new attempt: %+v", retry)
	}
	final := i95ReadTask(t, reopened, task.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
	if final.Attempt != 2 || final.ReportMessageID == "" || final.ReportMessageID == running.ReportMessageID || calls.Load() != 2 ||
		!strings.Contains(final.Summary, "Q-804") {
		t.Fatalf("task after restart and manual retry = %+v / %d", final, calls.Load())
	}
	var receipts int
	if err := reopened.db.QueryRow(t.Context(), `SELECT count(*) FROM messages WHERE task_id=? AND id IN (?,?,?) AND category='progress'`,
		task.ID, running.ReportMessageID, final.ReportMessageID, final.EndMessageID).Scan(&receipts); err != nil || receipts != 3 {
		t.Fatalf("attempt receipts not retained through restart: %d / %v", receipts, err)
	}
}

func TestIntegrationUncommittedTaskStartCannotDispatchAndRestartsWithOneNotice(t *testing.T) {
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"待处理记录核对完成"}}]}`, "[DONE]")
	}))
	t.Cleanup(model.Close)
	cfg := i95IsolatedConfig(t)
	cfg.ModelMode = config.ModelReal
	cfg.LLM.APIKey, cfg.LLM.BaseURL, cfg.LLM.Model = "local-task-fixture", model.URL+"/v1", "offline-report"
	var capture i95LogCapture
	site := i95OpenSiteWithLogger(t, cfg, slog.New(slog.NewTextHandler(&capture, nil)))
	i95ExecSQL(t, site.db, `CREATE TRIGGER unavailable_task_start_receipt BEFORE INSERT ON messages
		WHEN NEW.category='progress' AND NEW.text LIKE '任务开始：%'
		BEGIN SELECT RAISE(ABORT, 'task receipt storage unavailable'); END`)
	item := i95StartTask(t, site, "读取待处理记录")
	i95Await(t, "task worker to report the start receipt failure", func() bool {
		log := capture.snapshot()
		return strings.Contains(log, "写任务开始消息失败") && strings.Contains(log, item.ID) &&
			strings.Contains(log, "task receipt storage unavailable")
	})
	path := "/api/sessions/main/tasks/" + item.ID
	before := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "GET", path, nil, 200)).Task
	if before.Status != coretask.StatusQueued || before.Attempt != 1 || before.StartedAt != 0 ||
		before.ReportMessageID != "" || before.EndMessageID != "" || calls.Load() != 0 {
		t.Fatalf("worker ran without the durable start receipt: %+v / %d", before, calls.Load())
	}
	i95ExecSQL(t, site.db, "DROP TRIGGER unavailable_task_start_receipt")
	site.Server.Close()
	if err := site.app.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := i95OpenSite(t, cfg)
	done := i95ReadTask(t, reopened, item.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
	if calls.Load() != 1 || done.Attempt != 1 || done.Progress != 100 || done.ReportMessageID == "" || done.StartedAt == 0 {
		t.Fatalf("repair did not run exactly one original attempt: %+v / %d", done, calls.Load())
	}
	var receipts, starts int
	if err := reopened.db.QueryRow(t.Context(), `SELECT count(*),SUM(text LIKE '任务开始：%') FROM messages
		WHERE task_id=? AND category='progress'`, item.ID).Scan(&receipts, &starts); err != nil || receipts != 2 || starts != 1 {
		t.Fatalf("recovered task receipts = %d / %d starts / %v", receipts, starts, err)
	}
}

func TestIntegrationStartupKeepsQueuedTaskWhenStorageIsOfflineThenDispatchesOnce(t *testing.T) {
	var calls atomic.Int32
	first := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"已核对暂存发票"}}]}`, "[DONE]")
	}))
	// This first process only creates a durable queued row for the offline-startup
	// scenario. Real-mode services normally dispatch immediately, so hold this
	// one worker explicitly instead of racing shutdown against its zero-delay
	// dispatcher. The offline and repaired services below retain their normal
	// zero-delay production behavior.
	i95WorkflowService(t, first).StartDelay = time.Hour
	item := i95StartTask(t, first, "读取暂存发票")
	if item.Status != coretask.StatusQueued || item.Attempt != 1 {
		t.Fatalf("original queue receipt = %+v", item)
	}
	first.Server.Close()
	if err := first.app.Close(); err != nil {
		t.Fatal(err)
	}
	storage, err := sqlite.Open(first.cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	var status string
	var progress, attempt int
	var startedAt int64
	var reportMessageID, endMessageID string
	if err := storage.QueryRow(t.Context(), `SELECT status,progress,attempt,started_at,report_message_id,end_message_id
		FROM tasks WHERE id=?`, item.ID).Scan(&status, &progress, &attempt, &startedAt, &reportMessageID, &endMessageID); err != nil {
		t.Fatal(err)
	}
	var startReceipts int
	if err := storage.QueryRow(t.Context(), `SELECT COUNT(*) FROM messages
		WHERE task_id=? AND category='progress' AND text LIKE '任务开始：%'`, item.ID).Scan(&startReceipts); err != nil {
		t.Fatal(err)
	}
	if status != string(coretask.StatusQueued) || progress != 0 || attempt != 1 || startedAt != 0 ||
		reportMessageID != "" || endMessageID != "" || startReceipts != 0 || calls.Load() != 0 {
		t.Fatalf("first service did not leave one committed, undispatched queue entry: status=%s progress=%d attempt=%d started=%d report=%q end=%q starts=%d calls=%d",
			status, progress, attempt, startedAt, reportMessageID, endMessageID, startReceipts, calls.Load())
	}
	i95ExecSQL(t, storage, "ALTER TABLE tasks RENAME TO offline_tasks")
	if err := storage.Close(); err != nil {
		t.Fatal(err)
	}
	var capture i95LogCapture
	offline := i95OpenSiteWithLogger(t, first.cfg, slog.New(slog.NewTextHandler(&capture, nil)))
	const missing = "no such table"
	diagnostics := capture.snapshot()
	if !strings.Contains(diagnostics, "恢复中断任务查询失败") || !strings.Contains(diagnostics, "调度遗留 queued 任务失败") || !strings.Contains(diagnostics, missing) {
		t.Fatalf("offline startup omitted restricted diagnostics: %s", diagnostics)
	}
	reply := i95HTTP(t, offline, "GET", "/api/sessions/main/tasks/"+item.ID, nil, 500)
	if strings.Contains(string(reply), missing) || calls.Load() != 0 {
		t.Fatalf("offline task became observable as a work result: %s / %d", reply, calls.Load())
	}
	i95ExecSQL(t, offline.db, "ALTER TABLE offline_tasks RENAME TO tasks")
	waiting := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, offline, "GET", "/api/sessions/main/tasks/"+item.ID, nil, 200)).Task
	if waiting.Status != coretask.StatusQueued || waiting.StartedAt != 0 || waiting.Attempt != 1 || waiting.ReportMessageID != "" || calls.Load() != 0 {
		t.Fatalf("unavailable-task startup changed the committed queue: %+v / %d", waiting, calls.Load())
	}
	offline.Server.Close()
	if err := offline.app.Close(); err != nil {
		t.Fatal(err)
	}
	repaired := i95OpenSite(t, first.cfg)
	final := i95ReadTask(t, repaired, item.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
	if final.Attempt != 1 || final.ReportMessageID == "" || !strings.Contains(final.Summary, "已核对暂存发票") || calls.Load() != 1 {
		t.Fatalf("repair did not dispatch the original queue entry: %+v / %d", final, calls.Load())
	}
}

func TestIntegrationCancellingAnApprovedTaskStopsItsNativePythonWork(t *testing.T) {
	const startFile = "approved-python-started.txt"
	const finishFile = "approved-python-finished.txt"
	arguments, err := json.Marshal(map[string]any{
		"code": "from pathlib import Path\nimport time\n" +
			"Path('" + startFile + "').write_text('started', encoding='utf-8')\n" +
			"time.sleep(15)\n" +
			"Path('" + finishFile + "').write_text('finished', encoding='utf-8')\n",
		"timeout_ms": 25000,
	})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	packet := fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"local-calc","type":"function","function":{"name":"run_python","arguments":%q}}]},"finish_reason":"tool_calls"}]}`, arguments)
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) != 1 {
			http.Error(w, "unexpected continuation", http.StatusServiceUnavailable)
			return
		}
		i95ModelEvents(w, packet, "[DONE]")
	}))
	if site.cfg.Tools.Python == "" {
		t.Skip("native process cancellation requires SIMO_PYTHON")
	}
	item := i95StartTask(t, site, "执行已核准的本地汇总")
	waiting := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool { return task.WaitingReason == "confirmation" })
	if waiting.Attempt != 1 || waiting.Outcome != "paused" {
		t.Fatalf("native tool is not waiting for permission: %+v", waiting)
	}
	started := filepath.Join(site.sandbox.Workspace, startFile)
	if _, err := os.Stat(started); !os.IsNotExist(err) {
		t.Fatalf("unconfirmed Python ran: %v", err)
	}
	path := "/api/sessions/main/tasks/" + item.ID
	i95HTTP(t, site, "POST", path+"/confirmation", tasks.ConfirmationInput{Decision: "confirm"}, 200)
	i95Await(t, "approved interpreter writing the start marker", func() bool {
		data, err := os.ReadFile(started)
		return err == nil && string(data) == "started"
	})
	var dispatch string
	if err := site.db.QueryRow(t.Context(), `SELECT dispatch_state FROM approvals WHERE task_id=? AND task_attempt=1`, item.ID).Scan(&dispatch); err != nil || dispatch != "executing" {
		t.Fatalf("actual native program did not own this task's receipt: %q / %v", dispatch, err)
	}
	type cancelReceipt struct {
		Task      coretask.Task
		Cancelled []string
		Changed   bool
	}
	first := i95Decode[cancelReceipt](t, i95HTTP(t, site, "POST", path+"/cancel?scope=self", nil, 200))
	if !first.Changed || len(first.Cancelled) != 1 || first.Cancelled[0] != item.ID || first.Task.Status != coretask.StatusCancelled || first.Task.EndMessageID == "" {
		t.Fatalf("cancel signal did not settle the task: %+v", first)
	}
	var processResult string
	if err := site.db.QueryRow(t.Context(), `SELECT dispatch_state,result FROM approvals WHERE task_id=? AND task_attempt=1`, item.ID).Scan(&dispatch, &processResult); err != nil ||
		dispatch != "done" || !strings.Contains(processResult, "[exit code: -1]") {
		t.Fatalf("canceled interpreter result never settled: %q %q / %v", dispatch, processResult, err)
	}
	if _, err := os.Stat(filepath.Join(site.sandbox.Workspace, finishFile)); !os.IsNotExist(err) || calls.Load() != 1 {
		t.Fatalf("canceled script finished or continued upstream: calls=%d / %v", calls.Load(), err)
	}
	second := i95Decode[cancelReceipt](t, i95HTTP(t, site, "POST", path+"/cancel?scope=self", nil, 200))
	if second.Changed || len(second.Cancelled) != 0 || second.Task.EndMessageID != first.Task.EndMessageID {
		t.Fatalf("duplicate cancel changed the settled receipt: %+v", second)
	}
}

func i95WorkflowService(t *testing.T, site i95LiveSite) *tasks.Module {
	t.Helper()
	for _, registered := range site.registry.Modules() {
		if taskModule, ok := registered.(*tasks.Module); ok {
			return taskModule
		}
	}
	t.Fatal("tasks service is missing from the assembled runtime")
	return nil
}

func i95WorkflowHTTP(t *testing.T, site i95LiveSite, id string) coretask.Workflow {
	t.Helper()
	return i95Decode[struct{ Workflow coretask.Workflow }](t, i95HTTP(t, site, "GET", "/api/workflows/"+id, nil, 200)).Workflow
}

func TestIntegrationRecoveredWorkflowQuarantinesUnknownEffectsWithoutReplayingNativeWork(t *testing.T) {
	began := time.Now()
	var calls atomic.Int32
	var enteredAt, flushedAt atomic.Int64
	started := make(chan struct{})
	var initialLog i95LogCapture
	fixtureDone := t.Context().Done()
	first := i95TaskModelSiteWithLogger(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) != 1 {
			http.Error(w, "unexpected replay", http.StatusServiceUnavailable)
			return
		}
		enteredAt.Store(int64(time.Since(began)))
		i95ModelEvents(w, `{"choices":[{"delta":{"reasoning_content":"对照待签字的订单"}}]}`)
		flushedAt.Store(int64(time.Since(began)))
		close(started)
		select {
		case <-r.Context().Done():
		case <-fixtureDone:
		}
	}), slog.New(slog.NewTextHandler(&initialLog, nil)))
	creationStarted := time.Now()
	workflow, err := i95WorkflowService(t, first).CreateWorkflow(t.Context(), coretask.NewWorkflow{
		SessionID: "main", Title: "核对待签字订单", Tasks: []coretask.NewWorkflowTask{
			{Key: "source", Title: "源材料校对"},
			{Key: "dependent", Title: "发出签字前预览", DependsOn: []string{"source"}},
		},
	})
	if err != nil || len(workflow.Tasks) != 2 {
		t.Fatalf("workflow admission = %+v / %v", workflow, err)
	}
	admittedAt := time.Since(began)
	t.Logf("workflow admitted: workflow=%s source=%s dependent=%s elapsed=%s", workflow.ID,
		workflow.Tasks[0].ID, workflow.Tasks[1].ID, time.Since(creationStarted))
	select {
	case <-started:
	case <-time.After(8 * time.Second):
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		status, view, readErr := i95HTTPCall(ctx, first, http.MethodGet, "/api/workflows/"+workflow.ID, nil)
		t.Fatalf("source did not reach real model dispatch: requests=%d entered=%s flushed=%s initial_admission=%s workflow_http=%d read_error=%v body=%s\nstartup logs:\n%s",
			calls.Load(), time.Duration(enteredAt.Load()), time.Duration(flushedAt.Load()), admittedAt, status, readErr, view, initialLog.snapshot())
	}
	t.Logf("real source model request: requests=%d entered=%s flushed=%s admitted=%s", calls.Load(),
		time.Duration(enteredAt.Load()), time.Duration(flushedAt.Load()), admittedAt)
	source := i95WorkflowHTTP(t, first, workflow.ID).Tasks[0]
	if source.Status != coretask.StatusRunning || source.ReportMessageID == "" {
		t.Fatalf("source has no pre-restart commitment: %+v", source)
	}
	first.Server.Close()
	if err := first.app.Close(); err != nil {
		t.Fatal(err)
	}
	migrated, err := sqlite.Open(first.cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = migrated.Close() })
	i95ExecSQL(t, migrated, "ALTER TABLE tool_effects RENAME TO recovering_tool_effects")
	if err := migrated.Close(); err != nil {
		t.Fatal(err)
	}
	var capture i95LogCapture
	reopened := i95OpenSiteWithLogger(t, first.cfg, slog.New(slog.NewTextHandler(&capture, nil)))
	held := i95WorkflowHTTP(t, reopened, workflow.ID)
	if held.Status != "paused" || len(held.Tasks) != 2 || !strings.Contains(held.Summary, "结果未知") ||
		held.Tasks[0].Status != coretask.StatusBlocked || held.Tasks[0].Outcome != "waiting_person" ||
		held.Tasks[0].ReportMessageID != source.ReportMessageID || held.Tasks[0].EndMessageID != "" ||
		held.Tasks[1].Status != coretask.StatusPending || calls.Load() != 1 {
		t.Fatalf("unverifiable work was re-run or prematurely marked complete: %+v / %d", held, calls.Load())
	}
	log := capture.snapshot()
	if !strings.Contains(log, "无法确认任务工具副作用") || !strings.Contains(log, source.ID) {
		t.Fatalf("missing effect storage did not produce the expected diagnostic: %s", log)
	}
	i95ExecSQL(t, reopened.db, "ALTER TABLE recovering_tool_effects RENAME TO tool_effects")
	for _, item := range []struct{ scope, ref string }{{"task", source.ID}, {"workflow", workflow.ID}} {
		var n int
		if err := reopened.db.QueryRow(t.Context(), `SELECT count(*) FROM recovery_actions
			WHERE scope=? AND ref_id=? AND action='marked_blocked'`, item.scope, item.ref).Scan(&n); err != nil || n != 1 {
			t.Fatalf("uncertain %s recovery disposition not retained: %d / %v", item.scope, n, err)
		}
	}
	if after := i95WorkflowHTTP(t, reopened, workflow.ID); after.Status != "paused" || after.Tasks[0].Attempt != source.Attempt || calls.Load() != 1 {
		t.Fatalf("repairing lookup storage silently resumed blocked work: %+v / %d", after, calls.Load())
	}
}

func TestIntegrationWorkflowBudgetHoldResumesBeforePassingVerifiedDependencyToModel(t *testing.T) {
	t.Setenv("SIMO_TASK_MAX_TOKENS", "50")
	var calls atomic.Int32
	dependencyPrompt := make(chan string, 1)
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"需要额外凭证预算"}}],"usage":{"prompt_tokens":40,"completion_tokens":20,"total_tokens":60}}`, "[DONE]")
		case 2:
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"订单 Q-804 已复核"}}],"usage":{"prompt_tokens":6,"completion_tokens":4,"total_tokens":10}}`, "[DONE]")
		case 3:
			var request i95ModelRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				http.Error(w, "invalid task model request", http.StatusBadRequest)
				return
			}
			var prompt string
			for _, message := range request.Messages {
				if message.Role == "user" {
					prompt += message.Content
				}
			}
			dependencyPrompt <- prompt
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"核验汇总已签发"}}]}`, "[DONE]")
		default:
			http.Error(w, "unexpected replay", http.StatusServiceUnavailable)
		}
	}))
	created, err := i95WorkflowService(t, site).CreateWorkflow(t.Context(), coretask.NewWorkflow{
		SessionID: "main", Title: "订单审核流程", Tasks: []coretask.NewWorkflowTask{
			{Key: "verify", Title: "核对源订单"},
			{Key: "close", Title: "合并核验汇总", DependsOn: []string{"verify"}},
		},
	})
	if err != nil || len(created.Tasks) != 2 {
		t.Fatalf("order workflow admission = %+v / %v", created, err)
	}
	i95Await(t, "workflow to expose the resource hold", func() bool {
		return i95WorkflowHTTP(t, site, created.ID).Status == "paused"
	})
	waiting := i95WorkflowHTTP(t, site, created.ID)
	source, dependent := waiting.Tasks[0], waiting.Tasks[1]
	if source.WaitingReason != "resource" || source.EndMessageID != "" ||
		dependent.Status != coretask.StatusPending || dependent.StartedAt != 0 || calls.Load() != 1 {
		t.Fatalf("budget hold attempted a dependent or lost the resource reason: %+v / %d", waiting, calls.Load())
	}
	i95HTTP(t, site, "POST", "/api/workflows/"+created.ID+"/resume", nil, 200)
	i95HTTP(t, site, "POST", "/api/sessions/main/tasks/"+source.ID+"/resume", map[string]string{"reason": "补充订单预算"}, 200)
	i95AwaitWithin(t, "both real model tasks to finish in dependency order", 16*time.Second, func() bool {
		return i95WorkflowHTTP(t, site, created.ID).Status == "done"
	})
	finished := i95WorkflowHTTP(t, site, created.ID)
	if finished.Progress != 100 || len(finished.Tasks) != 2 || finished.Tasks[0].Attempt != 1 ||
		finished.Tasks[0].ReportMessageID != source.ReportMessageID || finished.Tasks[0].EndMessageID == "" ||
		finished.Tasks[1].Attempt != 1 || finished.Tasks[1].EndMessageID == "" || calls.Load() != 3 {
		t.Fatalf("workflow continuation duplicated a task attempt or missed a receipt: %+v / %d", finished, calls.Load())
	}
	select {
	case prompt := <-dependencyPrompt:
		if !strings.Contains(prompt, "核对源订单：订单 Q-804 已复核") || strings.Contains(prompt, "需要额外凭证预算") {
			t.Fatalf("dependent consumed the wrong persisted predecessor result: %q", prompt)
		}
	default:
		t.Fatal("the dependent did not reach the native model protocol")
	}
}

func TestIntegrationWorkflowRecoversWhenStorageRefusesToClaimReadyDependent(t *testing.T) {
	var calls atomic.Int32
	prompts := make(chan string, 2)
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid task model request", http.StatusBadRequest)
			return
		}
		var prompt string
		for _, part := range request.Messages {
			if part.Role == "user" {
				prompt += part.Content
			}
		}
		switch calls.Add(1) {
		case 1:
			prompts <- prompt
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"发票 C-42 已复核"}}]}`, "[DONE]")
		case 2:
			prompts <- prompt
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"后续汇总已确认"}}]}`, "[DONE]")
		default:
			http.Error(w, "unexpected replay", http.StatusServiceUnavailable)
		}
	}))
	i95ExecSQL(t, site.db, `CREATE TABLE delayed_task_claim (task_id TEXT NOT NULL)`)
	i95ExecSQL(t, site.db, `CREATE TRIGGER delay_reconciliation_child BEFORE UPDATE OF status ON tasks
		WHEN OLD.status='pending' AND NEW.status='queued' AND NEW.title='检查后续汇总'
		BEGIN INSERT INTO delayed_task_claim VALUES (NEW.id); SELECT RAISE(IGNORE); END`)
	created, err := i95WorkflowService(t, site).CreateWorkflow(t.Context(), coretask.NewWorkflow{
		SessionID: "main", Title: "月底对账", Tasks: []coretask.NewWorkflowTask{
			{Key: "review", Title: "复核发票"},
			{Key: "total", Title: "检查后续汇总", DependsOn: []string{"review"}},
		},
	})
	if err != nil || len(created.Tasks) != 2 {
		t.Fatalf("workflow admission = %+v / %v", created, err)
	}
	sourceID, dependentID := created.Tasks[0].ID, created.Tasks[1].ID
	i95Await(t, "durable evidence of the refused claim", func() bool {
		var refused int
		if err := site.db.QueryRow(t.Context(), "SELECT count(*) FROM delayed_task_claim WHERE task_id=?", dependentID).Scan(&refused); err != nil {
			t.Fatal(err)
		}
		return refused > 0
	})
	deferred := i95WorkflowHTTP(t, site, created.ID)
	if deferred.Status != "running" || deferred.Tasks[0].Status != coretask.StatusDone ||
		deferred.Tasks[0].EndMessageID == "" || deferred.Tasks[1].Status != coretask.StatusPending ||
		deferred.Tasks[1].ReportMessageID != "" || calls.Load() != 1 {
		t.Fatalf("storage refusal exposed either early dependent work or lost predecessor: %+v", deferred)
	}
	i95ExecSQL(t, site.db, "DROP TRIGGER delay_reconciliation_child")
	path := "/api/workflows/" + created.ID
	i95HTTP(t, site, "POST", path+"/pause", nil, 200)
	i95HTTP(t, site, "POST", path+"/resume", nil, 200)
	i95Await(t, "reconciled dependency to finish after a new claim", func() bool {
		return i95WorkflowHTTP(t, site, created.ID).Status == "done"
	})
	done := i95WorkflowHTTP(t, site, created.ID)
	if done.Tasks[0].EndMessageID != deferred.Tasks[0].EndMessageID || done.Tasks[0].Attempt != 1 ||
		done.Tasks[1].Attempt != 1 || done.Tasks[1].EndMessageID == "" || calls.Load() != 2 {
		t.Fatalf("manual recovery lost durable work or duplicated an attempt: %+v / %d", done, calls.Load())
	}
	firstPrompt, dependencyPrompt := <-prompts, <-prompts
	if !strings.Contains(firstPrompt, "当前任务：复核发票") ||
		!strings.Contains(dependencyPrompt, "复核发票：发票 C-42 已复核") {
		t.Fatalf("model did not see the committed prerequisite: %q / %q", firstPrompt, dependencyPrompt)
	}
	var starts int
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM messages WHERE task_id IN (?,?) AND text LIKE '任务开始：%'`,
		sourceID, dependentID).Scan(&starts); err != nil || starts != 2 {
		t.Fatalf("repaired workflow started a member twice: %d / %v", starts, err)
	}
}

func TestIntegrationPauseWorkflowRollsBackBeforePublishingPartialQueueState(t *testing.T) {
	var upstream atomic.Int32
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream.Add(1)
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"实际开始处理"}}]}`, "[DONE]")
	}))
	svc := i95WorkflowService(t, site)
	svc.StartDelay = time.Hour
	workflow, err := svc.CreateWorkflow(t.Context(), coretask.NewWorkflow{
		SessionID: "main", Title: "两份待发凭证", Tasks: []coretask.NewWorkflowTask{
			{Key: "ledger", Title: "预备第一份凭证"},
			{Key: "receipt", Title: "预备第二份凭证"},
		},
	})
	if err != nil || len(workflow.Tasks) != 2 {
		t.Fatalf("workflow admission = %+v / %v", workflow, err)
	}
	i95ExecSQL(t, site.db, `CREATE TRIGGER cannot_pause_second_member BEFORE UPDATE OF status ON tasks
		WHEN OLD.status='queued' AND NEW.status='pending' AND OLD.title='预备第二份凭证'
		BEGIN SELECT RAISE(ABORT, 'workflow queue storage fault'); END`)
	path := "/api/workflows/" + workflow.ID
	i95HTTP(t, site, "POST", path+"/pause", nil, 500)
	observed := i95WorkflowHTTP(t, site, workflow.ID)
	if observed.Status != "running" || len(observed.Tasks) != 2 || observed.Tasks[0].Status != coretask.StatusQueued ||
		observed.Tasks[1].Status != coretask.StatusQueued || upstream.Load() != 0 {
		t.Fatalf("failed pause published some member decisions: %+v", observed)
	}
	var pausedEvents int
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM events WHERE type='workflow.updated'
		AND json_extract(payload,'$.workflowId')=? AND json_extract(payload,'$.status')='paused'`, workflow.ID).Scan(&pausedEvents); err != nil || pausedEvents != 0 {
		t.Fatalf("rolled-back pause emitted an event: %d / %v", pausedEvents, err)
	}
	i95ExecSQL(t, site.db, "DROP TRIGGER cannot_pause_second_member")
	i95HTTP(t, site, "POST", path+"/pause", nil, 200)
	paused := i95WorkflowHTTP(t, site, workflow.ID)
	if paused.Status != "paused" || paused.Tasks[0].Status != coretask.StatusPending || paused.Tasks[1].Status != coretask.StatusPending {
		t.Fatalf("retry did not atomically park both members: %+v", paused)
	}
	i95HTTP(t, site, "POST", path+"/cancel", nil, 200)
	canceled := i95WorkflowHTTP(t, site, workflow.ID)
	if canceled.Status != "cancelled" || upstream.Load() != 0 {
		t.Fatalf("canceled queue dispatched model requests: %+v / %d", canceled, upstream.Load())
	}
	for _, member := range canceled.Tasks {
		if member.Status != coretask.StatusCancelled || member.Attempt != 1 || member.ReportMessageID != "" || member.EndMessageID == "" {
			t.Fatalf("cancelled but never started member receipts = %+v", member)
		}
	}
}

func TestIntegrationLiveWorkflowsShareExecutionSlotAndCancelOnlyOwnedModelStream(t *testing.T) {
	t.Setenv("SIMO_MAX_CONCURRENCY", "1")
	t.Setenv("SIMO_WORKFLOW_CONCURRENCY", "1")
	firstStarted, secondStarted := make(chan struct{}), make(chan struct{})
	finishFirst, secondCanceled := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	var firstRequestAt, secondRequestAt atomic.Int64
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch requests.Add(1) {
		case 1:
			firstRequestAt.Store(time.Now().UnixNano())
			i95ModelEvents(w, `{"choices":[{"delta":{"reasoning_content":"核对排队中的回执"}}]}`)
			close(firstStarted)
			select {
			case <-finishFirst:
				i95ModelEvents(w, `{"choices":[{"delta":{"content":"排队前序完成"}}]}`, "[DONE]")
			case <-r.Context().Done():
			}
		case 2:
			secondRequestAt.Store(time.Now().UnixNano())
			i95ModelEvents(w, `{"choices":[{"delta":{"reasoning_content":"等待当前工作流结束"}}]}`)
			close(secondStarted)
			<-r.Context().Done()
			close(secondCanceled)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	state := func(workflowID, taskID string) string {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		var workflowStatus string
		var taskStatus, waiting, receipt, endReceipt string
		var attempt int
		var startedAt, updatedAt int64
		workflowErr := site.db.QueryRow(ctx, `SELECT status FROM workflows WHERE id=?`, workflowID).Scan(&workflowStatus)
		taskErr := site.db.QueryRow(ctx, `SELECT status,attempt,waiting_reason,started_at,report_message_id,end_message_id,updated_at
			FROM tasks WHERE id=?`, taskID).Scan(&taskStatus, &attempt, &waiting, &startedAt, &receipt, &endReceipt, &updatedAt)
		return fmt.Sprintf("workflow=%s/%v task=%s/%v attempt=%d waiting=%q started=%d receipt=%q end=%q updated=%d",
			workflowStatus, workflowErr, taskStatus, taskErr, attempt, waiting, startedAt, receipt, endReceipt, updatedAt)
	}
	assertDurableStart := func(taskID string, requestAt time.Time) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		var startedAt int64
		var receipt string
		err := site.db.QueryRow(ctx, `SELECT t.started_at,m.id FROM tasks t
			JOIN messages m ON m.id=t.report_message_id AND m.session_id=t.session_id
			WHERE t.id=? AND t.status='running' AND t.attempt=1`, taskID).Scan(&startedAt, &receipt)
		if err != nil || startedAt <= 0 || startedAt > requestAt.UnixMilli() || receipt == "" {
			t.Fatalf("model opened without its task's durable start: task=%s started=%d request=%s receipt=%q (%v)",
				taskID, startedAt, requestAt.Format(time.RFC3339Nano), receipt, err)
		}
	}
	wait := func(signal <-chan struct{}, name string) {
		t.Helper()
		select {
		case <-signal:
		case <-time.After(6 * time.Second):
			t.Fatalf("did not observe %s", name)
		}
	}
	svc := i95WorkflowService(t, site)
	if svc.StartDelay != 0 {
		t.Fatalf("real application registered an artificial initial wait: %s", svc.StartDelay)
	}
	start := func(title string) coretask.Workflow {
		t.Helper()
		flow, err := svc.CreateWorkflow(t.Context(), coretask.NewWorkflow{SessionID: "main", Title: title,
			Tasks: []coretask.NewWorkflowTask{{Key: "review", Title: title, Payload: title}}})
		if err != nil || len(flow.Tasks) != 1 {
			t.Fatalf("workflow creation = %+v / %v", flow, err)
		}
		return flow
	}
	events, unsubscribe := site.events.Subscribe(t.Context())
	defer unsubscribe()
	firstSubmittedAt := time.Now()
	first := start("上月已核对凭证")
	select {
	case <-firstStarted:
	case <-time.After(6 * time.Second):
		t.Fatalf("did not observe first live model stream: requests=%d submitted=%s first={%s}",
			requests.Load(), firstSubmittedAt.Format(time.RFC3339Nano), state(first.ID, first.Tasks[0].ID))
	}
	firstModelAt := time.Unix(0, firstRequestAt.Load())
	assertDurableStart(first.Tasks[0].ID, firstModelAt)
	second := start("本月待核对凭证")
	if observed := i95WorkflowHTTP(t, site, second.ID); len(observed.Tasks) != 1 || observed.Tasks[0].Status != coretask.StatusPending || requests.Load() != 1 {
		t.Fatalf("workflow occupied an unavailable global slot: %+v", observed)
	}
	firstReleasedAt := time.Now()
	close(finishFirst)
	select {
	case <-secondStarted:
	case <-time.After(6 * time.Second):
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		rows, queryErr := site.db.Query(ctx, `SELECT id,at,type,json_extract(payload,'$.status') FROM events
			WHERE json_extract(payload,'$.id') IN (?,?) OR json_extract(payload,'$.taskId') IN (?,?) ORDER BY id DESC LIMIT 12`,
			first.Tasks[0].ID, second.Tasks[0].ID, first.Tasks[0].ID, second.Tasks[0].ID)
		var latestEvents []string
		if queryErr == nil {
			for rows.Next() {
				var id, at int64
				var kind, status string
				if rows.Scan(&id, &at, &kind, &status) == nil {
					latestEvents = append(latestEvents, fmt.Sprintf("%d@%d:%s:%s", id, at, kind, status))
				}
			}
			_ = rows.Close()
		}
		t.Fatalf("next workflow did not take the released slot within 6s: releasedAt=%s firstRequestAt=%s secondRequestAt=%s requests=%d first={%s} second={%s} recentEvents=%v eventReadErr=%v",
			firstReleasedAt.Format(time.RFC3339Nano), time.Unix(0, firstRequestAt.Load()).Format(time.RFC3339Nano),
			time.Unix(0, secondRequestAt.Load()).Format(time.RFC3339Nano), requests.Load(),
			state(first.ID, first.Tasks[0].ID), state(second.ID, second.Tasks[0].ID), latestEvents, queryErr)
	}
	secondModelAt := time.Unix(0, secondRequestAt.Load())
	assertDurableStart(second.Tasks[0].ID, secondModelAt)
	t.Logf("live model first dispatch=%s, next dispatch after slot release=%s", firstModelAt.Sub(firstSubmittedAt), secondModelAt.Sub(firstReleasedAt))
	i95RequireLiveWorkflowTerminal(t, site, events, first.ID, "done", 8*time.Second)
	path := "/api/workflows/" + second.ID
	for _, step := range []struct{ action, want string }{{"pause", "paused"}, {"resume", "running"}, {"cancel", "cancelled"}} {
		result := i95Decode[struct{ Workflow coretask.Workflow }](t, i95HTTP(t, site, "POST", path+"/"+step.action, nil, 200))
		if result.Workflow.ID != second.ID || result.Workflow.Status != step.want {
			t.Fatalf("workflow %s = %+v", step.action, result)
		}
	}
	wait(secondCanceled, "cancel propagating to local upstream context")
	if canceled := i95WorkflowHTTP(t, site, second.ID); canceled.Tasks[0].Status != coretask.StatusCancelled || requests.Load() != 2 {
		t.Fatalf("cancelled workflow or its request count drifted: %+v / %d", canceled, requests.Load())
	}
	members := i95Decode[struct {
		Total   int
		Members []struct{ TaskID, Status string }
	}](t, i95HTTP(t, site, "GET", "/api/workflows/"+first.ID+"/members", nil, 200))
	if members.Total != 1 || members.Members[0].TaskID != first.Tasks[0].ID || members.Members[0].Status != coretask.StatusDone {
		t.Fatalf("second workflow cancellation changed the first's roster: %+v", members)
	}
}

func i95RequireLiveWorkflowTerminal(t *testing.T, site i95LiveSite, events <-chan eventlog.Event, id, want string, limit time.Duration) coretask.Workflow {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()
	path := "/api/workflows/" + id
	for {
		select {
		case <-ctx.Done():
			diagnostic, done := context.WithTimeout(t.Context(), 2*time.Second)
			code, body, err := i95HTTPCall(diagnostic, site, http.MethodGet, path, nil)
			done()
			t.Fatalf("workflow %s did not emit a terminal event within %s: last HTTP %d (%v) %s", id, limit, code, err, body)
		case event, open := <-events:
			if !open {
				t.Fatalf("workflow event stream closed before %s settled", id)
			}
			if event.Type != eventlog.TypeWorkflowDone {
				continue
			}
			payload := i95Decode[struct{ ID, Status string }](t, event.Payload)
			if payload.ID != id {
				continue
			}
			code, body, err := i95HTTPCall(ctx, site, http.MethodGet, path, nil)
			if err != nil || code != http.StatusOK {
				t.Fatalf("workflow %s terminal event %d has no durable HTTP projection: status %d (%v) %s", id, event.ID, code, err, body)
			}
			settled := i95Decode[struct{ Workflow coretask.Workflow }](t, body).Workflow
			if payload.Status != want || settled.Status != want || settled.ID != id {
				t.Fatalf("workflow %s event/projection terminal state = %q/%q, want %q", id, payload.Status, settled.Status, want)
			}
			return settled
		}
	}
}

func TestIntegrationRealWorkflowRetriesUpstreamFailureBeforeBlockingDependent(t *testing.T) {
	var failures, accepted, premature atomic.Int32
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid task request", http.StatusBadRequest)
			return
		}
		for _, part := range request.Messages {
			if part.Role != "user" {
				continue
			}
			switch {
			case strings.Contains(part.Content, "当前任务：识别源材料"):
				failures.Add(1)
				http.Error(w, "local model unavailable: "+strings.Repeat("暂", 600), http.StatusServiceUnavailable)
				return
			case strings.Contains(part.Content, "当前任务：核对已入账凭证"):
				accepted.Add(1)
				i95ModelEvents(w, `{"choices":[{"delta":{"content":"已入账凭证保持有效"}}]}`, "[DONE]")
				return
			}
		}
		premature.Add(1)
		http.Error(w, "dependent ran prematurely", http.StatusServiceUnavailable)
	}))
	svc := i95WorkflowService(t, site)
	events, unsubscribe := site.events.Subscribe(t.Context())
	defer unsubscribe()
	submittedAt := time.Now()
	flow, err := svc.CreateWorkflow(t.Context(), coretask.NewWorkflow{SessionID: "main", Title: "核对应付转账", Tasks: []coretask.NewWorkflowTask{
		{Key: "source", Title: "识别源材料", Payload: "Read one receipt"},
		{Key: "posted", Title: "核对已入账凭证"},
		{Key: "dependent", Title: "整理核验汇总", DependsOn: []string{"posted", "source"}},
		{Key: "file", Title: "记录汇总到卷宗", DependsOn: []string{"dependent"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("workflow actors: upstream failures=%d, accepted=%d, premature=%d", failures.Load(), accepted.Load(), premature.Load())
		}
	})
	failed := i95RequireLiveWorkflowTerminal(t, site, events, flow.ID, "failed", 20*time.Second)
	t.Logf("workflow retries reached terminal state in %s: upstream failures=%d, successful sibling=%d, premature dependents=%d",
		time.Since(submittedAt), failures.Load(), accepted.Load(), premature.Load())
	if len(failed.Tasks) != 4 || failed.Tasks[0].Status != coretask.StatusFailed || failed.Tasks[0].Attempt != 3 ||
		!strings.Contains(failed.Tasks[0].FailReason, "HTTP 503") || len([]rune(failed.Tasks[0].FailReason)) != 500 ||
		failed.Tasks[1].Status != coretask.StatusDone || failed.Tasks[1].Attempt != 1 || failed.Tasks[1].EndMessageID == "" ||
		failures.Load() != 3 || accepted.Load() != 1 || premature.Load() != 0 {
		t.Fatalf("real upstream failure did not block dependents after retries or keep an independent result: %+v", failed)
	}
	for _, dependent := range failed.Tasks[2:] {
		if dependent.Status != coretask.StatusBlocked || dependent.Attempt != 1 || dependent.ReportMessageID != "" {
			t.Fatalf("dependent ran in spite of failed prerequisite: %+v", dependent)
		}
	}
}
