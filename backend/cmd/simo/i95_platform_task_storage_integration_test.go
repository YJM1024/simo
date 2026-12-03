package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	coretask "simo/internal/core/task"
	"simo/internal/modules/tasks"
	"simo/internal/platform/config"
	"simo/internal/platform/sqlite"
)

func TestIntegrationReportPublicationRecoversFromDiskAndReceiptFailures(t *testing.T) {
	waitLimit := 8 * time.Second
	if runtime.GOOS == "windows" {
		// Hosted Windows runners can spend longer in durable SQLite startup
		// or claim writes under concurrent I/O. Keep the same bounded barrier.
		waitLimit = 45 * time.Second
	}
	for _, fault := range []string{"blocked report directory", "blocked task directory", "metadata insert", "end receipt identity", "end notice"} {
		t.Run(fault, func(t *testing.T) {
			started, finish := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					i95ModelEvents(w, `{"choices":[{"delta":{"reasoning_content":"等待报告落盘"}}]}`)
					close(started)
					select {
					case <-finish:
					case <-r.Context().Done():
						return
					}
				}
				i95ModelEvents(w, `{"choices":[{"delta":{"content":"已核准 C-42 对账结果"}}]}`, "[DONE]")
			}))
			i95WorkflowService(t, site).StartDelay = 0
			requested := time.Now()
			item := i95StartTask(t, site, "读取已核准对账记录")
			select {
			case <-started:
				t.Logf("native model handshake after %s for %s (calls=%d)", time.Since(requested), item.ID, calls.Load())
			case <-time.After(waitLimit):
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				var status, waiting, failure string
				var attempt int
				err := site.db.QueryRow(ctx, "SELECT status,attempt,waiting_reason,fail_reason FROM tasks WHERE id=?", item.ID).
					Scan(&status, &attempt, &waiting, &failure)
				t.Fatalf("no native model handshake after %s: task=%s status=%q attempt=%d waiting=%q failure=%q modelCalls=%d lookup=%v",
					time.Since(requested), item.ID, status, attempt, waiting, failure, calls.Load(), err)
			}
			path := "/api/sessions/main/tasks/" + item.ID
			awaitReport := func(transition string, since time.Time, ready func(coretask.Task) bool) coretask.Task {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
				defer cancel()
				var last coretask.Task
				defer func() {
					t.Logf("%s after %s: task=%s status=%q attempt=%d waiting=%q failure=%q endMessageId=%q modelCalls=%d",
						transition, time.Since(since), item.ID, last.Status, last.Attempt, last.WaitingReason, last.FailReason, last.EndMessageID, calls.Load())
				}()
				i95AwaitWithin(t, transition, waitLimit, func() bool {
					code, body, err := i95HTTPCall(ctx, site, http.MethodGet, path, nil)
					if err != nil || code != http.StatusOK {
						t.Fatalf("reading task during %s returned %d (%v): %s", transition, code, err, body)
					}
					last = i95Decode[struct{ Task coretask.Task }](t, body).Task
					return ready(last)
				})
				return last
			}
			dir := i95TaskArtifactArea(t, site, []string{"main"}, item.ID, "_internal")
			original := ""
			switch fault {
			case "blocked report directory":
				original = dir
			case "blocked task directory":
				original = filepath.Dir(dir)
			case "metadata insert":
				i95ExecSQL(t, site.db, `CREATE TRIGGER reject_report_publication BEFORE INSERT ON task_artifacts
					WHEN NEW.name LIKE 'report-attempt-%' BEGIN SELECT RAISE(ABORT, 'report index unavailable'); END`)
			case "end receipt identity":
				i95ExecSQL(t, site.db, `CREATE TRIGGER reject_report_publication BEFORE UPDATE OF end_message_id ON tasks
					WHEN NEW.status='done' AND OLD.end_message_id='' AND NEW.end_message_id<>''
					BEGIN SELECT RAISE(ABORT, 'success receipt ID unavailable'); END`)
			case "end notice":
				i95ExecSQL(t, site.db, `CREATE TRIGGER reject_report_publication BEFORE INSERT ON messages
					WHEN NEW.category='progress' AND NEW.text LIKE '任务结束：%状态：已完成%'
					BEGIN SELECT RAISE(ABORT, 'success receipt unavailable'); END`)
			}
			if original != "" {
				if err := os.MkdirAll(filepath.Dir(original), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(original, []byte("保留原凭证"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			released := time.Now()
			close(finish)
			failed := awaitReport("durable publication failure", released, func(task coretask.Task) bool {
				return task.Status == coretask.StatusFailed && task.EndMessageID != ""
			})
			if failed.Attempt != 1 || !strings.Contains(failed.FailReason, "保存任务报告失败") || calls.Load() != 1 {
				t.Fatalf("report publication lost its terminal failure: %+v / %d", failed, calls.Load())
			}
			if original != "" {
				if data, err := os.ReadFile(original); err != nil || string(data) != "保留原凭证" {
					t.Fatalf("publication overwrote the conflict: %q / %v", data, err)
				}
			} else {
				i95RequireNoTaskArtifactFiles(t, dir)
			}
			for _, query := range []string{
				"SELECT count(*) FROM task_artifacts WHERE task_id=?",
				"SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务结束：%状态：已完成%'",
				"SELECT count(*) FROM task_steps WHERE task_id=? AND status='done'",
			} {
				var n int
				if err := site.db.QueryRow(t.Context(), query, item.ID).Scan(&n); err != nil || n != 0 {
					t.Fatalf("failed publication escaped transaction: %s = %d / %v", query, n, err)
				}
			}
			if original != "" {
				if err := os.Remove(original); err != nil {
					t.Fatal(err)
				}
			} else {
				i95ExecSQL(t, site.db, "DROP TRIGGER reject_report_publication")
			}
			orphan := filepath.Join(dir, "art-abrupt-stop.md")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(orphan, []byte("未登记的上次写入"), 0600); err != nil {
				t.Fatal(err)
			}
			retriedAt := time.Now()
			retryCtx, cancelRetry := context.WithTimeout(t.Context(), waitLimit)
			code, body, err := i95HTTPCall(retryCtx, site, http.MethodPost, path+"/retry", nil)
			cancelRetry()
			if err != nil || code != http.StatusOK {
				t.Fatalf("retry failed after %s on %s: HTTP %d (%v): %s", time.Since(retriedAt), item.ID, code, err, body)
			}
			retried := i95Decode[struct{ Task coretask.Task }](t, body).Task
			t.Logf("accepted retry after %s: task=%s status=%q attempt=%d", time.Since(retriedAt), retried.ID, retried.Status, retried.Attempt)
			if retried.ID != item.ID || retried.Attempt != 2 || retried.Status != coretask.StatusQueued {
				t.Fatalf("retry did not admit the next attempt for the same task: %+v", retried)
			}
			done := awaitReport("durable retry completion", retriedAt, func(task coretask.Task) bool {
				return task.Status == coretask.StatusDone && task.EndMessageID != ""
			})
			if done.Attempt != 2 || done.EndMessageID == failed.EndMessageID || calls.Load() != 2 {
				t.Fatalf("repaired report did not commit in a new attempt: %+v / %d", done, calls.Load())
			}
			if report := i95ReadTaskArtifactReport(t, site, dir, item.ID, 2); !strings.Contains(report, "C-42") {
				t.Fatalf("committed report = %q", report)
			}
			if prior, err := os.ReadFile(orphan); err != nil || string(prior) != "未登记的上次写入" {
				t.Fatalf("retry altered the prior unregistered report = %q (%v)", prior, err)
			}
			var name string
			if err := site.db.QueryRow(t.Context(), "SELECT name FROM task_artifacts WHERE task_id=?", item.ID).Scan(&name); err != nil || name != "report-attempt-2.md" {
				t.Fatalf("report index preserved a stale attempt: %q / %v", name, err)
			}
		})
	}
}

func TestIntegrationInterruptedRecoveryCommitsTheTaskAndItsRunningStepTogether(t *testing.T) {
	started := make(chan struct{})
	var modelCalls atomic.Int32
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if modelCalls.Add(1) == 1 {
			i95ModelEvents(w, `{"choices":[{"delta":{"reasoning_content":"核对交付记录"}}]}`)
			close(started)
			<-r.Context().Done()
			return
		}
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"交付记录核对完成"}}]}`, "[DONE]")
	}))
	i95WorkflowService(t, site).StartDelay = 0
	created := i95StartTask(t, site, "交付记录")
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("task never started the real model stream")
	}
	read := func(site i95LiveSite) tasks.ConvDetail {
		t.Helper()
		return i95Decode[tasks.ConvDetail](t, i95HTTP(t, site, "GET", "/api/sessions/main/tasks/"+created.ID, nil, 200))
	}
	closeSite := func(site i95LiveSite) {
		t.Helper()
		site.Server.Close()
		if err := site.app.Close(); err != nil {
			t.Fatal(err)
		}
	}
	before := read(site)
	if before.Task.Status != coretask.StatusRunning || before.Task.ReportMessageID == "" ||
		len(before.Steps) == 0 || before.Steps[0].Status != "running" {
		t.Fatalf("initial start receipt and running step were not durable: %+v", before)
	}
	closeSite(site)
	store, err := sqlite.Open(site.cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	i95ExecSQL(t, store, `CREATE TRIGGER refuse_interruption_recovery BEFORE UPDATE OF status ON task_steps
		WHEN OLD.status='running' AND NEW.status='pending' BEGIN SELECT RAISE(ABORT,'step recovery unavailable'); END`)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	assertUnchanged := func(reopened i95LiveSite, capture *i95LogCapture, fault string) {
		t.Helper()
		current := read(reopened)
		if current.Task.Status != coretask.StatusRunning || current.Task.ReportMessageID != before.Task.ReportMessageID ||
			current.Task.EndMessageID != "" || current.Task.Attempt != 1 || len(current.Steps) == 0 ||
			current.Steps[0].ID != before.Steps[0].ID || current.Steps[0].Status != "running" ||
			current.Steps[0].StartedAt != before.Steps[0].StartedAt || modelCalls.Load() != 1 {
			t.Fatalf("%s left a partial repair or model replay: %+v / %d", fault, current, modelCalls.Load())
		}
		if log := capture.snapshot(); !strings.Contains(log, "恢复任务状态失败") || !strings.Contains(log, fault) {
			t.Fatalf("startup did not diagnose %s: %s", fault, log)
		}
		var recovered int
		if err := reopened.db.QueryRow(t.Context(), `SELECT count(*) FROM recovery_actions WHERE scope='task' AND ref_id=?`, created.ID).Scan(&recovered); err != nil || recovered != 0 {
			t.Fatalf("%s recorded a successful recovery: %d / %v", fault, recovered, err)
		}
	}
	var stepLog i95LogCapture
	stepBlocked := i95OpenSiteWithLogger(t, site.cfg, slog.New(slog.NewTextHandler(&stepLog, nil)))
	assertUnchanged(stepBlocked, &stepLog, "step recovery unavailable")
	i95ExecSQL(t, stepBlocked.db, "DROP TRIGGER refuse_interruption_recovery")
	i95ExecSQL(t, stepBlocked.db, `CREATE TRIGGER refuse_interruption_recovery BEFORE UPDATE OF status ON tasks
		WHEN NEW.status='interrupted' BEGIN SELECT RAISE(ABORT,'task recovery unavailable'); END`)
	closeSite(stepBlocked)
	var taskLog i95LogCapture
	taskBlocked := i95OpenSiteWithLogger(t, site.cfg, slog.New(slog.NewTextHandler(&taskLog, nil)))
	assertUnchanged(taskBlocked, &taskLog, "task recovery unavailable")
	i95ExecSQL(t, taskBlocked.db, "DROP TRIGGER refuse_interruption_recovery")
	closeSite(taskBlocked)
	healed := i95OpenSite(t, site.cfg)
	after := read(healed)
	if after.Task.Status != coretask.StatusInterrupted || after.Task.ReportMessageID != before.Task.ReportMessageID ||
		after.Task.Attempt != 1 || len(after.Steps) == 0 || after.Steps[0].ID != before.Steps[0].ID ||
		after.Steps[0].Status != "pending" || after.Steps[0].StartedAt != 0 || modelCalls.Load() != 1 {
		t.Fatalf("clean startup did not atomically reset the interrupted attempt: %+v / %d", after, modelCalls.Load())
	}
	var recovered int
	if err := healed.db.QueryRow(t.Context(), `SELECT count(*) FROM recovery_actions WHERE scope='task' AND ref_id=? AND action='marked_interrupted'`, created.ID).Scan(&recovered); err != nil || recovered != 1 {
		t.Fatalf("recovery action count %d / %v", recovered, err)
	}
	i95WorkflowService(t, healed).StartDelay = 0
	i95HTTP(t, healed, "POST", "/api/sessions/main/tasks/"+created.ID+"/retry", nil, 200)
	done := i95ReadTask(t, healed, created.ID, func(task coretask.Task) bool {
		return task.Status == coretask.StatusDone && task.EndMessageID != ""
	})
	if done.Attempt != 2 || done.ReportMessageID == before.Task.ReportMessageID || modelCalls.Load() != 2 {
		t.Fatalf("user retry failed to complete the next attempt independently: %+v / %d", done, modelCalls.Load())
	}
}

func TestIntegrationNativeWorkerCompletesAnOldReportWithoutResettingCompletedSteps(t *testing.T) {
	var calls atomic.Int32
	first := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"以原始验收记录生成汇总"}}]}`, "[DONE]")
	}))
	i95WorkflowService(t, first).StartDelay = time.Hour
	item := i95StartTask(t, first, "旧结算验收汇总")
	const finishedAt = int64(1700000000000)
	i95ExecSQL(t, first.db, `UPDATE task_steps SET status='done', summary='历史验收', started_at=?, finished_at=? WHERE task_id=?`, finishedAt-100, finishedAt, item.ID)
	var previousSteps int
	if err := first.db.QueryRow(t.Context(), `SELECT count(*) FROM task_steps WHERE task_id=?`, item.ID).Scan(&previousSteps); err != nil || previousSteps == 0 {
		t.Fatalf("the admitted task did not have stored steps: %d / %v", previousSteps, err)
	}
	first.Server.Close()
	if err := first.app.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := i95OpenSite(t, first.cfg)
	done := i95ReadTask(t, restarted, item.ID, func(task coretask.Task) bool {
		return task.Status == coretask.StatusDone && task.EndMessageID != ""
	})
	if done.Attempt != 1 || calls.Load() != 1 || !strings.Contains(done.Summary, "原始验收") {
		t.Fatalf("queued report did not complete independently: %+v / %d", done, calls.Load())
	}
	var retained int
	if err := restarted.db.QueryRow(t.Context(), `SELECT count(*) FROM task_steps WHERE task_id=? AND
		status='done' AND summary='历史验收' AND started_at=? AND finished_at=?`, item.ID, finishedAt-100, finishedAt).Scan(&retained); err != nil || retained != previousSteps {
		t.Fatalf("resuming the old report rewrote its finished steps: %d/%d / %v", retained, previousSteps, err)
	}
	var rerun int
	if err := restarted.db.QueryRow(t.Context(), `SELECT count(*) FROM events WHERE type='task.step'
		AND json_extract(payload,'$.taskId')=? AND json_extract(payload,'$.status')='running'`, item.ID).Scan(&rerun); err != nil || rerun != 0 {
		t.Fatalf("resuming the old report announced already complete steps as running: %d / %v", rerun, err)
	}
}

func TestIntegrationNativeStartupNeverDispatchesAQueueItCouldNotReadCompletely(t *testing.T) {
	var modelCalls atomic.Int32
	initial := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		modelCalls.Add(1)
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"已核对原始凭据"}}]}`, "[DONE]")
	}))
	i95WorkflowService(t, initial).StartDelay = time.Hour
	first := i95StartTask(t, initial, "首次核对")
	older := i95StartTask(t, initial, "遗留任务核对")
	i95ExecSQL(t, initial.db, `UPDATE tasks SET progress='unreadable old progress' WHERE id=?`, older.ID)
	initial.Server.Close()
	if err := initial.app.Close(); err != nil {
		t.Fatal(err)
	}
	var capture i95LogCapture
	broken := i95OpenSiteWithLogger(t, initial.cfg, slog.New(slog.NewTextHandler(&capture, nil)))
	read := func(site i95LiveSite, item coretask.Task) coretask.Task {
		t.Helper()
		return i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "GET", "/api/sessions/main/tasks/"+item.ID, nil, 200)).Task
	}
	queued := read(broken, first)
	if queued.Status != coretask.StatusQueued || queued.Attempt != 1 || queued.ReportMessageID != "" || modelCalls.Load() != 0 {
		t.Fatalf("unreadable recovery queue dispatched or rewrote a readable task: %+v / %d", queued, modelCalls.Load())
	}
	if log := capture.snapshot(); !strings.Contains(log, "扫描中断任务失败") || !strings.Contains(log, "扫描遗留 queued 任务失败") {
		t.Fatalf("startup did not report the incomplete recovery scans: %s", log)
	}
	i95ExecSQL(t, broken.db, `UPDATE tasks SET progress=0 WHERE id=?`, older.ID)
	if recovered := read(broken, older); recovered.Attempt != 1 || recovered.Status != coretask.StatusQueued || recovered.ReportMessageID != "" {
		t.Fatalf("unreadable legacy queue item was changed: %+v", recovered)
	}
	broken.Server.Close()
	if err := broken.app.Close(); err != nil {
		t.Fatal(err)
	}
	recovered := i95OpenSite(t, initial.cfg)
	for _, original := range []coretask.Task{first, older} {
		finished := i95ReadTask(t, recovered, original.ID, func(task coretask.Task) bool {
			return task.Status == coretask.StatusDone && task.EndMessageID != ""
		})
		if finished.Attempt != 1 || finished.Title != original.Title || finished.ReportMessageID == "" {
			t.Fatalf("repaired import did not execute its original attempt: %+v", finished)
		}
		var starts int
		if err := recovered.db.QueryRow(t.Context(), `SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务开始：%'`, original.ID).Scan(&starts); err != nil || starts != 1 {
			t.Fatalf("start receipt count for %s = %d / %v", original.ID, starts, err)
		}
	}
	if got := modelCalls.Load(); got != 2 {
		t.Fatalf("native model calls after recovering the two queue items = %d", got)
	}
}

func TestIntegrationFailedNativeTransitionsRequireACommittedTaskAndReceipt(t *testing.T) {
	for _, scenario := range []struct {
		name, trigger string
		budget        bool
	}{
		{"terminal task write", `BEFORE UPDATE OF status ON tasks WHEN NEW.status='failed'`, false},
		{"terminal step write", `BEFORE UPDATE OF status ON task_steps WHEN NEW.status='failed'`, false},
		{"resource wait write", `BEFORE UPDATE OF waiting_reason ON tasks WHEN NEW.waiting_reason='resource'`, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Setenv("SIMO_TASK_MAX_TOKENS", "50")
			var calls atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) == 1 {
					if scenario.budget {
						i95ModelEvents(w, `{"choices":[{"delta":{"content":"接近预算上限"}}],"usage":{"total_tokens":80}}`, "[DONE]")
					} else {
						http.Error(w, "controlled model degradation", http.StatusBadGateway)
					}
					return
				}
				i95ModelEvents(w, `{"choices":[{"delta":{"content":"重新核验完成"}}],"usage":{"total_tokens":8}}`, "[DONE]")
			}))
			t.Cleanup(model.Close)
			cfg := i95IsolatedConfig(t)
			cfg.ModelMode = config.ModelReal
			cfg.LLM.APIKey, cfg.LLM.BaseURL = "native-transition-fixture", model.URL
			var capture i95LogCapture
			site := i95OpenSiteWithLogger(t, cfg, slog.New(slog.NewTextHandler(&capture, nil)))
			i95WorkflowService(t, site).StartDelay = 0
			i95ExecSQL(t, site.db, `CREATE TRIGGER refuse_native_transition `+scenario.trigger+
				` BEGIN SELECT RAISE(ABORT,'state commit unavailable'); END`)
			item := i95StartTask(t, site, "核验原始核销记录")
			i95Await(t, "formal task transition observes the database failure", func() bool {
				log := capture.snapshot()
				return strings.Contains(log, "保存任务执行状态失败") && strings.Contains(log, "state commit unavailable")
			})
			path := "/api/sessions/main/tasks/" + item.ID
			current := i95Decode[tasks.ConvDetail](t, i95HTTP(t, site, "GET", path, nil, 200))
			if current.Task.Status != coretask.StatusRunning || current.Task.Attempt != 1 || current.Task.EndMessageID != "" ||
				current.Task.WaitingReason != "" || current.Task.FailReason != "" || current.Task.ReportMessageID == "" ||
				len(current.Steps) == 0 || current.Steps[0].Status != "running" || calls.Load() != 1 {
				t.Fatalf("failed transition exposed partial state: %+v / %d", current, calls.Load())
			}
			var announced int
			if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM events WHERE type='task.updated' AND json_extract(payload,'$.id')=? AND
				(json_extract(payload,'$.status')='failed' OR json_extract(payload,'$.waitingReason')='resource')`, item.ID).Scan(&announced); err != nil || announced != 0 {
				t.Fatalf("uncommitted task transition published an event: %d / %v", announced, err)
			}
			i95ExecSQL(t, site.db, `DROP TRIGGER refuse_native_transition`)
			site.Server.Close()
			if err := site.app.Close(); err != nil {
				t.Fatal(err)
			}
			restarted := i95OpenSite(t, cfg)
			i95WorkflowService(t, restarted).StartDelay = 0
			interrupted := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, restarted, "GET", path, nil, 200)).Task
			if interrupted.Status != coretask.StatusInterrupted || interrupted.Attempt != 1 || interrupted.ReportMessageID != current.Task.ReportMessageID {
				t.Fatalf("recovery changed the attempted task history: %+v", interrupted)
			}
			i95HTTP(t, restarted, "POST", path+"/retry", nil, 200)
			finished := i95ReadTask(t, restarted, item.ID, func(task coretask.Task) bool {
				return task.Status == coretask.StatusDone && task.EndMessageID != ""
			})
			if finished.Attempt != 2 || finished.ReportMessageID == interrupted.ReportMessageID || calls.Load() != 2 {
				t.Fatalf("a successful retry did not start a fresh native attempt: %+v / %d", finished, calls.Load())
			}
		})
	}
}

func TestIntegrationWorkflowQueueCanBeResumedAfterItsCatalogueBecomesReadable(t *testing.T) {
	t.Setenv("SIMO_MAX_CONCURRENCY", "1")
	started, finish := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-finish:
			case <-r.Context().Done():
				return
			}
		}
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"已核对提交的凭证"}}]}`, "[DONE]")
	}))
	t.Cleanup(model.Close)
	cfg := i95IsolatedConfig(t)
	cfg.ModelMode = config.ModelReal
	cfg.LLM.APIKey, cfg.LLM.BaseURL = "workflow-catalogue-fixture", model.URL
	var capture i95LogCapture
	site := i95OpenSiteWithLogger(t, cfg, slog.New(slog.NewTextHandler(&capture, nil)))
	svc := i95WorkflowService(t, site)
	svc.StartDelay = 0
	open := func(title string) coretask.Workflow {
		t.Helper()
		wf, err := svc.CreateWorkflow(t.Context(), coretask.NewWorkflow{
			SessionID: "main", Title: title, Tasks: []coretask.NewWorkflowTask{{Key: "record", Title: title}},
		})
		if err != nil || len(wf.Tasks) != 1 {
			t.Fatalf("workflow admission: %+v / %v", wf, err)
		}
		return wf
	}
	first := open("本期凭证")
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("first workflow never occupied the native execution slot")
	}
	waiting := open("上期凭证")
	if got := i95WorkflowHTTP(t, site, waiting.ID); got.Tasks[0].Status != coretask.StatusPending {
		t.Fatalf("second workflow did not remain queued: %+v", got)
	}
	i95ExecSQL(t, site.db, `ALTER TABLE workflows RENAME TO unavailable_workflow_catalogue`)
	close(finish)
	completed := i95ReadTask(t, site, first.Tasks[0].ID, func(task coretask.Task) bool {
		return task.Status == coretask.StatusDone && task.EndMessageID != ""
	})
	i95Await(t, "completion observes unavailable workflow catalogue", func() bool {
		return strings.Contains(capture.snapshot(), "查询等待执行的工作流失败")
	})
	i95HTTP(t, site, "GET", "/api/workflows/"+waiting.ID, nil, 500)
	i95ExecSQL(t, site.db, `ALTER TABLE unavailable_workflow_catalogue RENAME TO workflows`)
	stillWaiting := i95WorkflowHTTP(t, site, waiting.ID).Tasks[0]
	if stillWaiting.Status != coretask.StatusPending || stillWaiting.Attempt != 1 || stillWaiting.ReportMessageID != "" || calls.Load() != 1 {
		t.Fatalf("unreadable catalogue produced a phantom claim: %+v / %d", stillWaiting, calls.Load())
	}
	i95HTTP(t, site, "POST", "/api/workflows/"+first.ID+"/resume", nil, 200)
	sealed := i95WorkflowHTTP(t, site, first.ID)
	if sealed.Status != "done" || sealed.Tasks[0].Attempt != 1 || sealed.Tasks[0].EndMessageID != completed.EndMessageID || calls.Load() != 1 {
		t.Fatalf("resume after catalogue restoration replayed completed work: %+v / %d", sealed, calls.Load())
	}
	i95HTTP(t, site, "POST", "/api/workflows/"+waiting.ID+"/resume", nil, 200)
	i95Await(t, "preserved waiting workflow completes after public resume", func() bool {
		return i95WorkflowHTTP(t, site, waiting.ID).Status == "done"
	})
	last := i95WorkflowHTTP(t, site, waiting.ID).Tasks[0]
	if last.ID != stillWaiting.ID || last.Attempt != 1 || last.EndMessageID == "" || calls.Load() != 2 {
		t.Fatalf("resumed workflow lost its queued identity: %+v / %d", last, calls.Load())
	}
}

func TestIntegrationStartupRecoversAReadableWorkflowWhileOneLegacyMemberNeedsRepair(t *testing.T) {
	t.Setenv("SIMO_MAX_CONCURRENCY", "3")
	var calls atomic.Int32
	first := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"交付验收已完成"}}]}`, "[DONE]")
	}))
	svc := i95WorkflowService(t, first)
	svc.StartDelay = time.Hour
	create := func(title string, members ...coretask.NewWorkflowTask) coretask.Workflow {
		t.Helper()
		wf, err := svc.CreateWorkflow(t.Context(), coretask.NewWorkflow{SessionID: "main", Title: title, Tasks: members})
		if err != nil || len(wf.Tasks) != len(members) {
			t.Fatalf("workflow admission: %+v / %v", wf, err)
		}
		return wf
	}
	bad := create("待修复的旧交付", coretask.NewWorkflowTask{Key: "first", Title: "原始验收"},
		coretask.NewWorkflowTask{Key: "rest", Title: "后续验收", DependsOn: []string{"first"}})
	healthy := create("正常工作流", coretask.NewWorkflowTask{Key: "first", Title: "核对已提交收据"})
	i95ExecSQL(t, first.db, `UPDATE tasks SET progress='invalid archived member' WHERE id=?`, bad.Tasks[1].ID)
	first.Server.Close()
	if err := first.app.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := i95OpenSite(t, first.cfg)
	completed := i95ReadTask(t, restarted, healthy.Tasks[0].ID, func(task coretask.Task) bool {
		return task.Status == coretask.StatusDone && task.EndMessageID != ""
	})
	if completed.Attempt != 1 || calls.Load() != 1 {
		t.Fatalf("recovering a healthy workflow dispatched unverifiable work: %+v / %d", completed, calls.Load())
	}
	var status string
	var badRecovery int
	if err := restarted.db.QueryRow(t.Context(), `SELECT status,
		(SELECT count(*) FROM recovery_actions WHERE scope='workflow' AND ref_id=?) FROM workflows WHERE id=?`, bad.ID, bad.ID).
		Scan(&status, &badRecovery); err != nil || status != "running" || badRecovery != 0 {
		t.Fatalf("startup modified or claimed a workflow it could not read: %s / %d / %v", status, badRecovery, err)
	}
	i95HTTP(t, restarted, "GET", "/api/workflows/"+bad.ID, nil, 500)
	i95ExecSQL(t, restarted.db, `UPDATE tasks SET progress=0 WHERE id=?`, bad.Tasks[1].ID)
	// Pause parks the queued legacy generation. Resume then uses the same public
	// admission path as a user restarting a recovered workflow.
	i95HTTP(t, restarted, "POST", "/api/workflows/"+bad.ID+"/pause", nil, 200)
	i95WorkflowService(t, restarted).StartDelay = 0
	i95HTTP(t, restarted, "POST", "/api/workflows/"+bad.ID+"/resume", nil, 200)
	i95Await(t, "repaired workflow completes without redispatching its healthy sibling", func() bool {
		return i95WorkflowHTTP(t, restarted, bad.ID).Status == "done"
	})
	if calls.Load() != 3 || i95WorkflowHTTP(t, restarted, healthy.ID).Tasks[0].EndMessageID != completed.EndMessageID {
		t.Fatalf("repaired startup replayed already committed work: %d calls", calls.Load())
	}
}

func TestIntegrationFailedWorkflowMemberDoesNotPublishClaimsAboutUnreadableDependents(t *testing.T) {
	upstream, reject := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	first := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(upstream)
			select {
			case <-reject:
				http.Error(w, "temporary receipt source outage", http.StatusBadGateway)
			case <-r.Context().Done():
			}
			return
		}
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"旧凭证已重新核验"}}]}`, "[DONE]")
	}))
	svc := i95WorkflowService(t, first)
	svc.StartDelay = time.Hour
	workflow, err := svc.CreateWorkflow(t.Context(), coretask.NewWorkflow{
		SessionID: "main", Title: "历史交付依赖", Tasks: []coretask.NewWorkflowTask{
			{Key: "source", Title: "读取旧凭证"}, {Key: "child", Title: "复核旧凭证", DependsOn: []string{"source"}},
		},
	})
	if err != nil || len(workflow.Tasks) != 2 {
		t.Fatalf("workflow admission: %+v / %v", workflow, err)
	}
	source, dependent := workflow.Tasks[0].ID, workflow.Tasks[1].ID
	i95ExecSQL(t, first.db, `UPDATE tasks SET attempt=3 WHERE id=?`, source)
	first.Server.Close()
	if err := first.app.Close(); err != nil {
		t.Fatal(err)
	}
	var capture i95LogCapture
	restarted := i95OpenSiteWithLogger(t, first.cfg, slog.New(slog.NewTextHandler(&capture, nil)))
	select {
	case <-upstream:
	case <-time.After(10 * time.Second):
		t.Fatal("the real model never received the recovered source attempt")
	}
	i95ExecSQL(t, restarted.db, `UPDATE tasks SET progress='unknown older projection' WHERE id=?`, dependent)
	close(reject)
	failed := i95ReadTask(t, restarted, source, func(task coretask.Task) bool {
		return task.Status == coretask.StatusFailed && task.EndMessageID != ""
	})
	i95Await(t, "dependent propagation observes the unreadable legacy member", func() bool {
		return strings.Contains(capture.snapshot(), "读取受影响工作流任务失败")
	})
	var status, end string
	if err := restarted.db.QueryRow(t.Context(), `SELECT status,end_message_id FROM tasks WHERE id=?`, dependent).Scan(&status, &end); err != nil ||
		status != coretask.StatusPending || end != "" || failed.Attempt != 3 || calls.Load() != 1 {
		t.Fatalf("failed source invented a status or dispatch for an unreadable dependent: %q / %q / %v / %d", status, end, err, calls.Load())
	}
	i95HTTP(t, restarted, "GET", "/api/workflows/"+workflow.ID, nil, 500)
	i95ExecSQL(t, restarted.db, `UPDATE tasks SET progress=0 WHERE id=?`, dependent)
	i95HTTP(t, restarted, "POST", "/api/sessions/main/tasks/"+source+"/retry", nil, 200)
	i95AwaitWithin(t, "the repaired workflow consumes its original dependent after new successful source", 18*time.Second, func() bool {
		return i95WorkflowHTTP(t, restarted, workflow.ID).Status == "done"
	})
	completed := i95WorkflowHTTP(t, restarted, workflow.ID)
	if completed.Tasks[0].ID != source || completed.Tasks[0].Attempt != 4 || completed.Tasks[0].EndMessageID == failed.EndMessageID ||
		completed.Tasks[1].ID != dependent || completed.Tasks[1].Attempt != 1 || completed.Tasks[1].EndMessageID == "" || calls.Load() != 3 {
		t.Fatalf("repaired workflow duplicated or rewrote prior native work: %+v / %d", completed, calls.Load())
	}
}

func TestIntegrationWorkflowVerdictCanCommitAfterItsCompletedTaskWithoutReplayingIt(t *testing.T) {
	var requests atomic.Int32
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"供应凭据已核准"}}]}`, "[DONE]")
	}))
	svc := i95WorkflowService(t, site)
	svc.StartDelay = 0
	i95ExecSQL(t, site.db, `CREATE TRIGGER refuse_workflow_verdict BEFORE UPDATE OF status ON workflows
		WHEN NEW.status='done' BEGIN SELECT RAISE(ABORT,'verdict unavailable'); END`)
	flow, err := svc.CreateWorkflow(t.Context(), coretask.NewWorkflow{
		SessionID: "main", Title: "供应商核对", Tasks: []coretask.NewWorkflowTask{{Key: "receipts", Title: "核对供应凭据"}},
	})
	if err != nil || len(flow.Tasks) != 1 {
		t.Fatalf("workflow admission: %+v / %v", flow, err)
	}
	item := flow.Tasks[0]
	finished := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool {
		return task.Status == coretask.StatusDone && task.EndMessageID != ""
	})
	resume := func() coretask.Workflow {
		t.Helper()
		return i95Decode[struct{ Workflow coretask.Workflow }](t, i95HTTP(t, site, "POST", "/api/workflows/"+flow.ID+"/resume", nil, 200)).Workflow
	}
	countVerdicts := func() int {
		t.Helper()
		var n int
		if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM workflow_events WHERE workflow_id=? AND type='workflow.done'`, flow.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := resume(); got.Status != "running" || got.Tasks[0].EndMessageID != finished.EndMessageID ||
		got.Tasks[0].Status != coretask.StatusDone || requests.Load() != 1 || countVerdicts() != 0 {
		t.Fatalf("uncommitted workflow verdict altered task output or published completion: %+v / %d", got, requests.Load())
	}
	i95ExecSQL(t, site.db, `DROP TRIGGER refuse_workflow_verdict`)
	i95Await(t, "public resume seals the completed workflow", func() bool { return resume().Status == "done" })
	i95Await(t, "the committed workflow emits a completion receipt", func() bool { return countVerdicts() > 0 })
	verdict := i95WorkflowHTTP(t, site, flow.ID)
	var artifacts int
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM task_artifacts WHERE task_id=? AND name='report-attempt-1.md'`, item.ID).Scan(&artifacts); err != nil {
		t.Fatal(err)
	}
	if verdict.Status != "done" || !strings.Contains(verdict.Summary, "1/1") || verdict.Tasks[0].Attempt != 1 ||
		verdict.Tasks[0].EndMessageID != finished.EndMessageID || requests.Load() != 1 || countVerdicts() != 1 || artifacts != 1 {
		t.Fatalf("workflow verdict was not sealed once using its previous report: %+v / %d", verdict, requests.Load())
	}
}

func TestIntegrationBatchDependencyRecoversWhenItsWakeupCannotCommit(t *testing.T) {
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"原始账册已核查"}}]}`, "[DONE]")
	}))
	t.Cleanup(model.Close)
	cfg := i95IsolatedConfig(t)
	cfg.ModelMode = config.ModelReal
	cfg.LLM.APIKey, cfg.LLM.BaseURL = "test-local-bookkeeper", model.URL
	var logs i95LogCapture
	before := i95OpenSiteWithLogger(t, cfg, slog.New(slog.NewTextHandler(&logs, nil)))
	i95WorkflowService(t, before).StartDelay = 0
	i95ExecSQL(t, before.db, `CREATE TRIGGER reject_batch_dependency_release BEFORE UPDATE OF waiting_reason ON tasks
		WHEN OLD.waiting_reason='dependency' AND NEW.waiting_reason=''
		BEGIN SELECT RAISE(ABORT, 'dependency notification store unavailable'); END`)
	const base = "/api/sessions/main/tasks"
	batch := i95Decode[coretask.BatchCreateResult](t, i95HTTP(t, before, "POST", base, coretask.BatchCreateInput{
		Mode: "react",
		Tasks: []coretask.BatchTaskInput{
			{Key: "source", Title: "读取原始账册"},
			{Key: "child", Title: "生成已审汇总", DependsOn: []string{"source"}},
		},
	}, 201))
	if len(batch.Tasks) != 2 {
		t.Fatalf("batch creation = %+v", batch)
	}
	source, child := batch.Tasks[0], batch.Tasks[1]
	i95Await(t, "actual predecessor worker reporting the rejected wakeup", func() bool {
		captured := logs.snapshot()
		return strings.Contains(captured, "保存依赖唤醒状态失败") && strings.Contains(captured, child.ID) &&
			strings.Contains(captured, "dependency notification store unavailable")
	})
	current := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, before, "GET", base+"/"+child.ID, nil, 200)).Task
	if current.WaitingReason != "dependency" || current.TriggerCount != 0 || current.Attempt != 1 ||
		current.Status != coretask.StatusPending || current.ReportMessageID != "" || requests.Load() != 1 {
		t.Fatalf("failed wakeup altered the dependent: %+v / %d", current, requests.Load())
	}
	completed := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, before, "GET", base+"/"+source.ID, nil, 200)).Task
	if completed.Status != coretask.StatusDone || completed.EndMessageID == "" {
		t.Fatalf("dependent outage undid its completed source: %+v", completed)
	}
	i95ExecSQL(t, before.db, "DROP TRIGGER reject_batch_dependency_release")
	before.Server.Close()
	if err := before.app.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := i95OpenSite(t, cfg)
	done := i95ReadTask(t, reopened, child.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
	if done.Attempt != 1 || done.TriggerCount != 1 || done.WaitingReason != "" || requests.Load() != 2 {
		t.Fatalf("the repaired scheduler did not process the original dependent once: %+v / %d", done, requests.Load())
	}
	if retained := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, reopened, "GET", base+"/"+source.ID, nil, 200)).Task; retained.EndMessageID != completed.EndMessageID {
		t.Fatalf("recovery reissued completed source evidence: %+v", retained)
	}
}
