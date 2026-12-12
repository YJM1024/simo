package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	coresession "simo/internal/core/session"
	coretask "simo/internal/core/task"
	"simo/internal/modules/chat"
	"simo/internal/modules/tasks"
	"simo/internal/platform/config"
)

func i95OpenOfflineFaultSite(t *testing.T, cfg config.Config, capture *i95LogCapture) i95LiveSite {
	t.Helper()
	a, err := buildApp(t.Context(), cfg, slog.New(slog.NewTextHandler(capture, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	site := i95LiveSite{app: a}
	service := i95WorkflowService(t, site)
	service.StartDelay, service.RunDelay = 0, 15*time.Millisecond
	if err := a.registry.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	site.Server = httptest.NewServer(a.handler)
	t.Cleanup(site.Server.Close)
	return site
}

func TestIntegrationOfflineWorkerRecoversItsAtomicTaskAndStepWrites(t *testing.T) {
	for _, fault := range []struct {
		name, sql, observed, step, final string
		title                            string
		freshAttempt                     bool
	}{
		{"start claim", `BEFORE UPDATE OF report_message_id ON tasks WHEN NEW.status='running' AND OLD.report_message_id='' AND NEW.report_message_id<>''`, coretask.StatusQueued, "pending", coretask.StatusDone, "初次读取记录", false},
		{"first step start", `BEFORE UPDATE OF status ON task_steps WHEN OLD.status='pending' AND NEW.status='running'`, coretask.StatusRunning, "pending", coretask.StatusDone, "读取待签记录", false},
		{"first step finish", `BEFORE UPDATE OF status ON task_steps WHEN OLD.status='running' AND NEW.status='done'`, coretask.StatusRunning, "running", coretask.StatusDone, "检查待签记录", false},
		{"terminal failure", `BEFORE UPDATE OF status ON tasks WHEN NEW.status='failed'`, coretask.StatusRunning, "done", coretask.StatusFailed, "mock:fail 未能归档的记录", false},
		{"terminal report", `BEFORE UPDATE OF status ON tasks WHEN NEW.status='done'`, coretask.StatusFailed, "done", coretask.StatusDone, "归档原始核验记录", true},
	} {
		t.Run(fault.name, func(t *testing.T) {
			cfg := i95IsolatedConfig(t)
			var capture i95LogCapture
			site := i95OpenOfflineFaultSite(t, cfg, &capture)
			i95ExecSQL(t, site.db, `CREATE TRIGGER refuse_offline_transition `+fault.sql+
				` BEGIN SELECT RAISE(ABORT,'offline transition storage unavailable'); END`)
			item := i95StartTask(t, site, fault.title)
			i95Await(t, "the offline worker encountered its configured SQLite fault", func() bool {
				return strings.Contains(capture.snapshot(), "offline transition storage unavailable")
			})
			base := "/api/sessions/main/tasks/" + item.ID
			if fault.freshAttempt {
				i95ReadTask(t, site, item.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusFailed && task.EndMessageID != "" })
			}
			before := i95Decode[tasks.ConvDetail](t, i95HTTP(t, site, "GET", base, nil, 200))
			if before.Task.Status != fault.observed || before.Task.Attempt != 1 || len(before.Steps) == 0 || before.Steps[0].Status != fault.step ||
				(before.Task.ReportMessageID == "") != (fault.observed == coretask.StatusQueued) || (before.Task.EndMessageID != "") != fault.freshAttempt {
				t.Fatalf("rejected offline transition left a partial receipt or step: %+v", before)
			}
			var reports int
			if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM task_artifacts WHERE task_id=?`, item.ID).Scan(&reports); err != nil || reports != 0 {
				t.Fatalf("rejected offline transition left a report: %d / %v", reports, err)
			}
			reportFolder := i95TaskArtifactArea(t, site, []string{"main"}, item.ID, "_internal")
			i95RequireNoTaskArtifactFiles(t, reportFolder)
			i95ExecSQL(t, site.db, `DROP TRIGGER refuse_offline_transition`)
			if fault.freshAttempt {
				i95HTTP(t, site, "POST", base+"/retry", nil, 200)
			} else {
				site.Server.Close()
				if err := site.app.Close(); err != nil {
					t.Fatal(err)
				}
				site = i95OpenOfflineFaultSite(t, cfg, &i95LogCapture{})
			}
			after := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool {
				return task.Status == fault.final && task.EndMessageID != ""
			})
			wantStarts := 1
			if fault.freshAttempt {
				wantStarts = 2
			}
			if after.Attempt != wantStarts || after.ReportMessageID == "" ||
				(!fault.freshAttempt && before.Task.ReportMessageID != "" && after.ReportMessageID != before.Task.ReportMessageID) {
				t.Fatalf("offline recovery changed its committed start identity: before %+v, after %+v", before.Task, after)
			}
			var started, ended int
			if err := site.db.QueryRow(t.Context(), `SELECT count(CASE WHEN text LIKE '任务开始：%' THEN 1 END),
				count(CASE WHEN text LIKE '任务结束：%' THEN 1 END) FROM messages WHERE task_id=?`, item.ID).Scan(&started, &ended); err != nil || started != wantStarts || ended != wantStarts {
				t.Fatalf("offline repair published extra receipts: %d starts, %d ends / %v", started, ended, err)
			}
			if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM task_artifacts WHERE task_id=?`, item.ID).Scan(&reports); err != nil ||
				(reports == 1) != (fault.final == coretask.StatusDone) {
				t.Fatalf("repair did not produce the expected report: %d / %v", reports, err)
			}
			if fault.final == coretask.StatusDone {
				content := i95ReadTaskArtifactReport(t, site, reportFolder, item.ID, after.Attempt)
				if !strings.Contains(content, fault.title) || !strings.Contains(content, after.Summary) {
					t.Fatalf("published offline report did not match its committed outcome: %q", content)
				}
			}
		})
	}
}

func TestIntegrationNativeToolTraceRecoversItsStepQuerySequenceAndInsert(t *testing.T) {
	t.Setenv("SIMO_TASK_MAX_STEPS", "8")
	type round struct {
		toolResult string
		next       chan string
	}
	rounds := make(chan round)
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid native task request", http.StatusBadRequest)
			return
		}
		step := round{next: make(chan string, 1)}
		for _, message := range request.Messages {
			if message.Role == "tool" {
				step.toolResult = message.Content
			}
		}
		select {
		case rounds <- step:
		case <-r.Context().Done():
			return
		}
		select {
		case frame := <-step.next:
			i95ModelEvents(w, frame, "[DONE]")
		case <-r.Context().Done():
		}
	}))
	i95WorkflowService(t, site).StartDelay = 0
	const file, contents = "approved-slip.txt", "缴款凭据 V-104 已核对"
	if err := os.WriteFile(filepath.Join(site.sandbox.Workspace, file), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	item := i95StartTask(t, site, "读取工作区里的缴款报告")
	receive := func() round {
		t.Helper()
		select {
		case result := <-rounds:
			return result
		case <-time.After(8 * time.Second):
			t.Fatal("native model did not receive its real tool result")
			return round{}
		}
	}
	call := func(index int) string {
		return fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"read-%d","type":"function","function":{"name":"read","arguments":"{\"file_path\":\"approved-slip.txt\"}"}}]},"finish_reason":"tool_calls"}]}`, index)
	}
	current := receive()
	var stepID string
	var started int64
	if err := site.db.QueryRow(t.Context(), `SELECT id,started_at FROM task_steps WHERE task_id=? AND status='running'`, item.ID).Scan(&stepID, &started); err != nil {
		t.Fatal(err)
	}
	write := func(sql string, args ...any) { i95ExecSQL(t, site.db, sql, args...) }
	count := func() int {
		t.Helper()
		var n int
		if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM task_traces WHERE task_id=? AND category='action'`, item.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for n, fault := range []struct {
		name          string
		apply, repair func()
	}{
		{"running step row", func() { write(`UPDATE task_steps SET started_at='unreadable old time' WHERE id=?`, stepID) }, func() { write(`UPDATE task_steps SET started_at=? WHERE id=?`, started, stepID) }},
		{"trace sequence", func() { write(`ALTER TABLE task_traces RENAME COLUMN seq TO old_trace_sequence`) }, func() { write(`ALTER TABLE task_traces RENAME COLUMN old_trace_sequence TO seq`) }},
		{"trace insert", func() {
			write(`CREATE TRIGGER reject_native_trace BEFORE INSERT ON task_traces WHEN NEW.category='action'
				BEGIN SELECT RAISE(ABORT,'trace writer unavailable'); END`)
		}, func() { write(`DROP TRIGGER reject_native_trace`) }},
	} {
		fault.apply()
		current.next <- call(n)
		current = receive()
		if !strings.Contains(current.toolResult, contents) || count() != 0 {
			t.Fatalf("%s altered a legitimate read or manufactured an audit row: %q / %d", fault.name, current.toolResult, count())
		}
		fault.repair()
	}
	current.next <- call(4)
	final := receive()
	if !strings.Contains(final.toolResult, contents) || count() != 1 {
		t.Fatalf("healthy read did not commit exactly one trace: %q / %d", final.toolResult, count())
	}
	final.next <- `{"choices":[{"delta":{"content":"已保存核对结果"}}]}`
	done := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
	path := "/api/sessions/main/tasks/" + item.ID
	projection := i95Decode[tasks.ConvDetail](t, i95HTTP(t, site, "GET", path, nil, 200))
	var actions int
	for _, trace := range projection.Traces {
		if trace.Category == "action" {
			actions++
			if trace.StepID != stepID || trace.Tool != "read" {
				t.Fatalf("recovered action trace attached to a different step or tool: %+v", trace)
			}
		}
	}
	if actions != 1 || done.Attempt != 1 || projection.Task.EndMessageID != done.EndMessageID {
		t.Fatalf("failed trace attempts changed user-visible execution or duplicated the result: %+v", projection)
	}
}

func TestIntegrationConcurrentWorkflowResumeStartsAnAcceptedQueuedRetryOnce(t *testing.T) {
	t.Setenv("SIMO_MAX_CONCURRENCY", "1")
	t.Setenv("SIMO_WORKFLOW_CONCURRENCY", "1")
	site, calls := i95GuardedWorkflowModel(t)
	owner := i95StartTask(t, site, "正在复核的独立任务")
	active := i95WaitForWorkflowModel(t, calls, owner.Title)
	requested := i95MakeWorkflow(t, site, "恢复本期工作", "本期资料", "本期汇总")
	other := i95MakeWorkflow(t, site, "保持暂停", "暂不派发", "")
	closed := i95MakeWorkflow(t, site, "保持结束", "禁止再次派发", "")
	for _, flow := range []coretask.Workflow{requested, other} {
		i95HTTP(t, site, "POST", "/api/workflows/"+flow.ID+"/pause", nil, 200)
		for _, member := range flow.Tasks {
			i95CancelAndRetryPausedMember(t, site, member.ID)
		}
	}
	i95HTTP(t, site, "POST", "/api/workflows/"+closed.ID+"/cancel", nil, 200)
	closedBefore := i95WorkflowHTTP(t, site, closed.ID)
	i95ResumeWorkflowConcurrently(t, site, closed.ID, "cancelled")
	i95ResumeWorkflowConcurrently(t, site, requested.ID, "running")
	for _, member := range i95WorkflowHTTP(t, site, requested.ID).Tasks {
		if member.Status != coretask.StatusQueued || member.ReportMessageID != "" || member.EndMessageID != "" {
			t.Fatalf("an accepted retry occupied the existing standalone worker's slot: %+v", member)
		}
	}
	i95AssertNoNewWorkflowModel(t, calls)
	close(active.release)
	first := i95WaitForWorkflowModel(t, calls, requested.Tasks[0].Title)
	i95ResumeWorkflowConcurrently(t, site, requested.ID, "running")
	i95AssertNoNewWorkflowModel(t, calls)
	select {
	case <-first.contextDone:
		t.Fatal("concurrent resume replaced the live worker")
	default:
	}
	close(first.release)
	second := i95WaitForWorkflowModel(t, calls, requested.Tasks[1].Title)
	close(second.release)
	done := i95AwaitWorkflowDone(t, site, requested.ID)
	for _, member := range done.Tasks {
		i95AssertOneRetriedTaskReceipt(t, site, member)
	}
	parked := i95WorkflowHTTP(t, site, other.ID)
	end := i95WorkflowHTTP(t, site, closed.ID)
	if parked.Status != "paused" || parked.Tasks[0].ReportMessageID != "" || parked.Tasks[0].Attempt != 2 ||
		end.Status != "cancelled" || end.Tasks[0].EndMessageID != closedBefore.Tasks[0].EndMessageID {
		t.Fatalf("resuming selected work changed an unrelated or closed workflow: %+v / %+v", parked, end)
	}
	i95AssertNoNewWorkflowModel(t, calls)
}

func TestIntegrationResumedQueuedRetryWaitsForAnUnfinishedDependencyEvenWithFreeSlots(t *testing.T) {
	t.Setenv("SIMO_MAX_CONCURRENCY", "2")
	t.Setenv("SIMO_WORKFLOW_CONCURRENCY", "2")
	site, calls := i95GuardedWorkflowModel(t)
	flow := i95MakeWorkflow(t, site, "等待原始凭证", "准备原始凭据", "复核下游清单")
	first := i95WaitForWorkflowModel(t, calls, flow.Tasks[0].Title)
	i95HTTP(t, site, "POST", "/api/workflows/"+flow.ID+"/pause", nil, 200)
	i95CancelAndRetryPausedMember(t, site, flow.Tasks[1].ID)
	i95ResumeWorkflowConcurrently(t, site, flow.ID, "running")
	i95AssertNoNewWorkflowModel(t, calls)
	still := i95WorkflowHTTP(t, site, flow.ID)
	if still.Tasks[0].Status != coretask.StatusRunning || still.Tasks[1].Status != coretask.StatusQueued || still.Tasks[1].ReportMessageID != "" {
		t.Fatalf("resume admitted a dependent before its predecessor: %+v", still)
	}
	close(first.release)
	second := i95WaitForWorkflowModelForTask(t, calls, site, flow.ID, flow.Tasks[1].ID, flow.Tasks[1].Title)
	close(second.release)
	done := i95AwaitWorkflowDone(t, site, flow.ID)
	i95AssertOneRetriedTaskReceipt(t, site, done.Tasks[1])
}

func i95WaitForWorkflowModelForTask(t *testing.T, calls <-chan i95GuardedModelCall, site i95LiveSite,
	workflowID, taskID, title string) i95GuardedModelCall {
	t.Helper()
	select {
	case call := <-calls:
		if call.title != title {
			t.Fatalf("native slot was granted to %q, want %q", call.title, title)
		}
		return call
	case <-time.After(8 * time.Second):
		var status, waiting, report, end string
		var attempt, trigger int
		var started int64
		taskErr := site.db.QueryRow(t.Context(), `SELECT status,attempt,trigger_count,waiting_reason,report_message_id,end_message_id,started_at
			FROM tasks WHERE id=?`, taskID).Scan(&status, &attempt, &trigger, &waiting, &report, &end, &started)
		var starts, ends, dispatches int
		countErr := site.db.QueryRow(t.Context(), `SELECT count(CASE WHEN text LIKE '任务开始：%' THEN 1 END),
			count(CASE WHEN text LIKE '任务结束：%' THEN 1 END) FROM messages WHERE task_id=?`, taskID).Scan(&starts, &ends)
		if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM runtime_checkpoints WHERE scope='task' AND ref_id=? AND attempt=? AND reason='dispatch'`,
			taskID, attempt).Scan(&dispatches); countErr == nil {
			countErr = err
		}
		var eventRows []string
		rows, eventErr := site.db.Query(t.Context(), `SELECT id,type,payload FROM events
			WHERE json_extract(payload,'$.id')=? OR json_extract(payload,'$.taskId')=? ORDER BY id DESC LIMIT 8`, taskID, taskID)
		if eventErr == nil {
			for rows.Next() {
				var id int64
				var kind string
				var payload []byte
				if err := rows.Scan(&id, &kind, &payload); err != nil {
					eventRows = append(eventRows, "scan-error="+err.Error())
					break
				}
				eventRows = append(eventRows, fmt.Sprintf("%d:%s:%s", id, kind, payload))
			}
			eventErr = rows.Err()
			rows.Close()
		}
		workflow := i95WorkflowHTTP(t, site, workflowID)
		t.Fatalf("native model did not receive %q; task status=%q attempt=%d trigger=%d waiting=%q startReceipt=%q endReceipt=%q startedAt=%d taskErr=%v receipts=%d/%d dispatch=%d countErr=%v workflow=%+v recentEvents=%v eventErr=%v",
			title, status, attempt, trigger, waiting, report, end, started, taskErr, starts, ends, dispatches, countErr, workflow.Tasks, eventRows, eventErr)
		return i95GuardedModelCall{}
	}
}

type i95GuardedModelCall struct {
	title       string
	release     chan struct{}
	contextDone <-chan struct{}
}

func i95GuardedWorkflowModel(t *testing.T) (i95LiveSite, <-chan i95GuardedModelCall) {
	t.Helper()
	calls := make(chan i95GuardedModelCall, 12)
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid task model request", http.StatusBadRequest)
			return
		}
		call := i95GuardedModelCall{release: make(chan struct{}), contextDone: r.Context().Done()}
		for _, message := range request.Messages {
			if message.Role == "user" && strings.HasPrefix(message.Content, "当前任务：") {
				call.title, _, _ = strings.Cut(strings.TrimPrefix(message.Content, "当前任务："), "\n")
				break
			}
		}
		select {
		case calls <- call:
		case <-call.contextDone:
			return
		}
		select {
		case <-call.release:
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"验收通过，凭证已经交付。"}}]}`, "[DONE]")
		case <-call.contextDone:
		}
	}))
	i95WorkflowService(t, site).StartDelay = 0
	return site, calls
}

func i95WaitForWorkflowModel(t *testing.T, calls <-chan i95GuardedModelCall, title string) i95GuardedModelCall {
	t.Helper()
	select {
	case call := <-calls:
		if call.title != title {
			t.Fatalf("native slot was granted to %q, want %q", call.title, title)
		}
		return call
	case <-time.After(8 * time.Second):
		t.Fatalf("native model did not receive %q", title)
		return i95GuardedModelCall{}
	}
}

func i95AssertNoNewWorkflowModel(t *testing.T, calls <-chan i95GuardedModelCall) {
	t.Helper()
	select {
	case call := <-calls:
		t.Fatalf("unavailable slot or dependency dispatched %q", call.title)
	default:
	}
}

func i95MakeWorkflow(t *testing.T, site i95LiveSite, title, first, dependent string) coretask.Workflow {
	t.Helper()
	members := []coretask.NewWorkflowTask{{Key: "source", Title: first}}
	if dependent != "" {
		members = append(members, coretask.NewWorkflowTask{Key: "dependent", Title: dependent, DependsOn: []string{"source"}})
	}
	flow, err := i95WorkflowService(t, site).CreateWorkflow(t.Context(), coretask.NewWorkflow{SessionID: "main", Title: title, Tasks: members})
	if err != nil || len(flow.Tasks) != len(members) {
		t.Fatalf("workflow admission = %+v / %v", flow, err)
	}
	return flow
}

func i95CancelAndRetryPausedMember(t *testing.T, site i95LiveSite, id string) {
	t.Helper()
	path := "/api/sessions/main/tasks/" + id
	stopped := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "POST", path+"/cancel", nil, 200)).Task
	retry := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "POST", path+"/retry", nil, 200)).Task
	if stopped.EndMessageID == "" || retry.ID != id || retry.Status != coretask.StatusQueued || retry.Attempt != 2 || retry.ReportMessageID != "" {
		t.Fatalf("retry lost its queued success contract: canceled %+v, retry %+v", stopped, retry)
	}
}

func i95ResumeWorkflowConcurrently(t *testing.T, site i95LiveSite, id, expected string) {
	t.Helper()
	type response struct {
		status int
		body   []byte
		err    error
	}
	results := make(chan response, 4)
	for range cap(results) {
		go func() {
			status, body, err := i95HTTPCall(t.Context(), site, "POST", "/api/workflows/"+id+"/resume", nil)
			results <- response{status, body, err}
		}()
	}
	for range cap(results) {
		result := <-results
		if result.status != 200 || result.err != nil {
			t.Fatalf("concurrent public workflow resume = %d %s / %v", result.status, result.body, result.err)
		}
		workflow := i95Decode[struct{ Workflow coretask.Workflow }](t, result.body).Workflow
		if workflow.ID != id || workflow.Status != expected {
			t.Fatalf("concurrent resume returned the wrong workflow: %+v", workflow)
		}
	}
}

func i95AwaitWorkflowDone(t *testing.T, site i95LiveSite, id string) coretask.Workflow {
	t.Helper()
	var done coretask.Workflow
	i95Await(t, "workflow completion with task receipts", func() bool {
		done = i95WorkflowHTTP(t, site, id)
		return done.Status == "done"
	})
	return done
}

func i95AssertOneRetriedTaskReceipt(t *testing.T, site i95LiveSite, member coretask.Task) {
	t.Helper()
	var starts, endings, final int
	if err := site.db.QueryRow(t.Context(), `SELECT count(CASE WHEN text LIKE '任务开始：%' THEN 1 END),
		count(CASE WHEN text LIKE '任务结束：%' THEN 1 END),
		count(CASE WHEN id=? AND text LIKE '任务结束：%' THEN 1 END) FROM messages WHERE task_id=?`, member.EndMessageID, member.ID).Scan(&starts, &endings, &final); err != nil ||
		starts != 1 || endings != 2 || final != 1 || member.Attempt != 2 || member.ReportMessageID == "" || member.Status != coretask.StatusDone {
		t.Fatalf("resumed generation did not commit one start and one additional terminal identity: %+v / %d / %d / %d / %v", member, starts, endings, final, err)
	}
}

func TestIntegrationApprovalCannotExecuteWhenItsTaskWaitFailedToCommit(t *testing.T) {
	const file, text = "approved-release-note.txt", "本期验收人已签名"
	var requests atomic.Int32
	toolResult := make(chan string, 1)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid native task request", http.StatusBadRequest)
			return
		}
		call := requests.Add(1)
		if call <= 2 {
			arguments, _ := json.Marshal(map[string]string{"file_path": file, "content": text})
			frame := fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"release-%d","type":"function","function":{"name":"write","arguments":%q}}]},"finish_reason":"tool_calls"}]}`, call, arguments)
			i95ModelEvents(w, frame, "[DONE]")
			return
		}
		for _, message := range request.Messages {
			if message.Role == "tool" {
				select {
				case toolResult <- message.Content:
				default:
				}
			}
		}
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"交付文件已落盘"}}]}`, "[DONE]")
	}))
	t.Cleanup(model.Close)
	cfg := i95IsolatedConfig(t)
	cfg.ModelMode = config.ModelReal
	cfg.LLM.APIKey, cfg.LLM.BaseURL = "approval-transition-fixture", model.URL
	var capture i95LogCapture
	site := i95OpenSiteWithLogger(t, cfg, slog.New(slog.NewTextHandler(&capture, nil)))
	i95WorkflowService(t, site).StartDelay = 0
	i95ExecSQL(t, site.db, `CREATE TRIGGER refuse_task_confirmation_state BEFORE UPDATE OF waiting_reason ON tasks
		WHEN NEW.waiting_reason='confirmation' BEGIN SELECT RAISE(ABORT,'confirmation wait unavailable'); END`)
	item := i95StartTask(t, site, "把验收签名写入正式文件")
	i95Await(t, "native task could not persist its requested approval wait", func() bool {
		return strings.Contains(capture.snapshot(), "confirmation wait unavailable")
	})
	old := i95Approval(t, site, "write")
	readApprovalAttempt := func(id string) int {
		t.Helper()
		var attempt int
		if err := site.db.QueryRow(t.Context(), `SELECT task_attempt FROM approvals WHERE id=? AND task_id=?`, id, item.ID).Scan(&attempt); err != nil {
			t.Fatal(err)
		}
		return attempt
	}
	if old.ID == "" || readApprovalAttempt(old.ID) != 1 {
		t.Fatalf("the pending approval did not retain its old attempt scope: %+v", old)
	}
	decision := map[string]string{"decision": "allow_once"}
	oldRoute := "/api/approvals/" + old.ID + "?sessionId=main"
	i95HTTP(t, site, "POST", oldRoute, decision, 409)
	path := filepath.Join(site.sandbox.Workspace, file)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("a task without a committed approval wait gained write authority: %v", err)
	}
	itemRoute := "/api/sessions/main/tasks/" + item.ID
	i95HTTP(t, site, "POST", itemRoute+"/cancel", nil, 200)
	i95ExecSQL(t, site.db, "DROP TRIGGER refuse_task_confirmation_state")
	i95HTTP(t, site, "POST", itemRoute+"/retry", nil, 200)
	waiting := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool { return task.WaitingReason == "confirmation" })
	all := i95Decode[struct{ Approvals []chat.Approval }](t, i95HTTP(t, site, "GET", "/api/approvals?sessionId=main", nil, 200)).Approvals
	var fresh string
	for _, approval := range all {
		if approval.ID != old.ID && approval.Tool == "write" && approval.Status == "pending" {
			fresh = approval.ID
		}
	}
	if waiting.Attempt != 2 || fresh == "" || readApprovalAttempt(fresh) != 2 {
		t.Fatalf("legitimate retry did not require its own approval: %+v / %+v", waiting, all)
	}
	i95HTTP(t, site, "POST", oldRoute, decision, 409)
	i95HTTP(t, site, "POST", itemRoute+"/confirmation", map[string]string{"decision": "confirm"}, 200)
	done := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
	if content, err := os.ReadFile(path); err != nil || string(content) != text || done.Attempt != 2 || requests.Load() != 3 {
		t.Fatalf("current approval did not execute exactly once: %q / %+v / %d / %v", content, done, requests.Load(), err)
	}
	select {
	case result := <-toolResult:
		if strings.HasPrefix(result, "Error:") {
			t.Fatalf("worker did not receive its own approved tool result: %q", result)
		}
	default:
		t.Fatal("the native request omitted the decided tool result")
	}
}

func TestIntegrationChildReportKeepsItsOwnerOnRetry(t *testing.T) {
	answering := make(chan struct{})
	started := make(chan struct{})
	var calls atomic.Int32
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-answering:
			case <-r.Context().Done():
				return
			}
		}
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"子会话的交付凭据已核验"}}]}`, "[DONE]")
	}))
	i95WorkflowService(t, site).StartDelay = 0
	create := func(title, parent string) coresession.Session {
		t.Helper()
		return i95Decode[struct{ Session coresession.Session }](t, i95HTTP(t, site, "POST", "/api/sessions", map[string]any{
			"title": title, "parentId": parent, "draft": false,
		}, 201)).Session
	}
	child := create("本月明细", "main")
	base := "/api/sessions/" + child.ID + "/tasks"
	admitted := i95Decode[coretask.BatchCreateResult](t, i95HTTP(t, site, "POST", base, coretask.BatchCreateInput{Mode: "react", Title: "复核本月明细"}, 201))
	if len(admitted.Tasks) != 1 || admitted.Tasks[0].SessionID != child.ID {
		t.Fatalf("nested admission returned %+v", admitted)
	}
	item := admitted.Tasks[0]
	select {
	case <-started:
	case <-time.After(8 * time.Second):
		t.Fatal("authorized nested task did not start the real model")
	}
	area := i95TaskArtifactArea(t, site, []string{"main", child.ID}, item.ID, "_internal")
	i95ExecSQL(t, site.db, `ALTER TABLE sessions RENAME COLUMN parent_id TO stored_parent_owner`)
	close(answering)
	var failureID string
	i95Await(t, "unreadable ancestry leaves one failed task and no report", func() bool {
		var status, reason string
		if err := site.db.QueryRow(t.Context(), `SELECT status,fail_reason,end_message_id FROM tasks WHERE id=?`, item.ID).Scan(&status, &reason, &failureID); err != nil {
			t.Fatal(err)
		}
		return status == coretask.StatusFailed && failureID != "" && strings.Contains(reason, "保存任务报告失败")
	})
	i95RequireNoTaskArtifactFiles(t, area)
	var reports int
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM task_artifacts WHERE task_id=?`, item.ID).Scan(&reports); err != nil || reports != 0 {
		t.Fatalf("the unverifiable scope published metadata: %d / %v", reports, err)
	}
	i95ExecSQL(t, site.db, `ALTER TABLE sessions RENAME COLUMN stored_parent_owner TO parent_id`)
	path := base + "/" + item.ID
	failed := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "GET", path, nil, 200)).Task
	if failed.EndMessageID != failureID || failed.Attempt != 1 || calls.Load() != 1 {
		t.Fatalf("restored session altered the failed receipt: %+v", failed)
	}
	i95HTTP(t, site, "POST", path+"/retry", nil, 200)
	var done coretask.Task
	i95Await(t, "same authorized nested workspace receives the repaired report", func() bool {
		done = i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "GET", path, nil, 200)).Task
		return done.Status == coretask.StatusDone && done.EndMessageID != ""
	})
	if content := i95ReadTaskArtifactReport(t, site, area, item.ID, 2); !strings.Contains(content, "子会话的交付凭据已核验") ||
		done.SessionID != child.ID || done.Attempt != 2 || done.EndMessageID == failureID || calls.Load() != 2 {
		t.Fatalf("repaired work did not publish in its original nested scope: %+v / %q", done, content)
	}
}

func TestIntegrationWorkflowDoesNotAssumeCapacityFromUnreadableGlobalRows(t *testing.T) {
	t.Setenv("SIMO_MAX_CONCURRENCY", "1")
	var capture i95LogCapture
	site := i95OpenOfflineFaultSite(t, i95IsolatedConfig(t), &capture)
	service := i95WorkflowService(t, site)
	service.StartDelay = time.Hour
	queued := i95StartTask(t, site, "待执行的独立核对")
	flow := i95MakeWorkflow(t, site, "保留调度请求", "核验分支凭证", "")
	i95ExecSQL(t, site.db, `CREATE TABLE old_capacity_row(id TEXT PRIMARY KEY)`)
	i95ExecSQL(t, site.db, `INSERT INTO old_capacity_row(id) VALUES (?)`, queued.ID)
	i95ExecSQL(t, site.db, `ALTER TABLE tasks RENAME TO saved_capacity_tasks`)
	i95ExecSQL(t, site.db, `ALTER TABLE saved_capacity_tasks RENAME COLUMN status TO saved_status`)
	i95ExecSQL(t, site.db, `CREATE VIEW tasks AS SELECT task.*,
		CASE WHEN old.id IS NULL THEN task.saved_status ELSE json_extract(task.saved_status,'$.status') END AS status
		FROM saved_capacity_tasks task LEFT JOIN old_capacity_row old ON old.id=task.id`)
	wf := "/api/workflows/" + flow.ID
	i95HTTP(t, site, "POST", wf+"/resume", nil, 200)
	if log := capture.snapshot(); !strings.Contains(log, "读取任务并发数失败") {
		t.Fatalf("resumed workflow did not encounter the incomplete capacity: %s", log)
	}
	if waiting := i95WorkflowHTTP(t, site, flow.ID).Tasks[0]; waiting.Status != coretask.StatusPending || waiting.ReportMessageID != "" || waiting.EndMessageID != "" {
		t.Fatalf("unknown global capacity was treated as an empty queue: %+v", waiting)
	}
	i95ExecSQL(t, site.db, `DROP VIEW tasks`)
	i95ExecSQL(t, site.db, `ALTER TABLE saved_capacity_tasks RENAME COLUMN saved_status TO status`)
	i95ExecSQL(t, site.db, `ALTER TABLE saved_capacity_tasks RENAME TO tasks`)
	i95HTTP(t, site, "POST", wf+"/pause", nil, 200)
	entry := "/api/sessions/main/tasks/" + queued.ID
	i95HTTP(t, site, "POST", entry+"/cancel", nil, 200)
	service.StartDelay = 0
	i95HTTP(t, site, "POST", wf+"/resume", nil, 200)
	settled := i95AwaitWorkflowDone(t, site, flow.ID)
	if settled.Tasks[0].ID != flow.Tasks[0].ID || settled.Tasks[0].Attempt != 1 || settled.Tasks[0].EndMessageID == "" {
		t.Fatalf("repair did not resume the actual original task: %+v", settled)
	}
}

func TestIntegrationWorkerRetainsStepIdentitiesAfterStepStorageIsRepaired(t *testing.T) {
	for _, fault := range []struct {
		name, breakSQL, repairSQL, observed string
	}{
		{"trace metadata read", `ALTER TABLE task_traces RENAME TO removed_step_trace_metadata`, `ALTER TABLE removed_step_trace_metadata RENAME TO task_traces`, "pending"},
		{"normalized write", `CREATE TRIGGER refuse_running_step BEFORE INSERT ON task_steps WHEN NEW.status='running'
			BEGIN SELECT RAISE(ABORT,'running step unavailable'); END`, `DROP TRIGGER refuse_running_step`, "pending"},
		{"legacy mirror", `CREATE TRIGGER refuse_running_step BEFORE UPDATE OF steps ON tasks
			WHEN json_extract(NEW.steps,'$[0].status')='running' BEGIN SELECT RAISE(ABORT,'legacy step projection unavailable'); END`,
			`DROP TRIGGER refuse_running_step`, "running"},
		{"damaged legacy payload", `CREATE TRIGGER refuse_running_step AFTER INSERT ON task_steps WHEN NEW.status='running'
			BEGIN UPDATE tasks SET steps='unreadable legacy steps' WHERE id=NEW.task_id; END`, `DROP TRIGGER refuse_running_step`, "running"},
	} {
		t.Run(fault.name, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			releaseModel := func() { releaseOnce.Do(func() { close(release) }) }
			var calls atomic.Int32
			site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					close(started)
				}
				select {
				case <-release:
					i95ModelEvents(w, `{"choices":[{"delta":{"content":"已核对原始步骤凭证"}}]}`, "[DONE]")
				case <-r.Context().Done():
				}
			}))
			t.Cleanup(releaseModel)
			i95WorkflowService(t, site).StartDelay = 0
			i95ExecSQL(t, site.db, fault.breakSQL)
			item := i95StartTask(t, site, "核对阶段凭证")
			select {
			case <-started:
			case <-time.After(8 * time.Second):
				t.Fatal("real model did not begin the admitted task")
			}
			var stepID, observed string
			if err := site.db.QueryRow(t.Context(), `SELECT id,status FROM task_steps WHERE task_id=? ORDER BY seq LIMIT 1`, item.ID).Scan(&stepID, &observed); err != nil || observed != fault.observed {
				t.Fatalf("partial step update from %s = %q / %q / %v", fault.name, stepID, observed, err)
			}
			var premature int
			if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM events WHERE type='task.step'
				AND json_extract(payload,'$.taskId')=? AND json_extract(payload,'$.status')='running'`, item.ID).Scan(&premature); err != nil || premature != 0 {
				t.Fatalf("failed storage published an incomplete step update: %d / %v", premature, err)
			}
			i95ExecSQL(t, site.db, fault.repairSQL)
			releaseModel()
			done := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
			projection := i95Decode[tasks.ConvDetail](t, i95HTTP(t, site, "GET", "/api/sessions/main/tasks/"+item.ID, nil, 200))
			if len(projection.Steps) == 0 || projection.Steps[0].ID != stepID || projection.Steps[0].Status != "done" ||
				len(done.Steps) == 0 || done.Steps[0].ID != stepID || done.Steps[0].Status != "done" || done.Attempt != 1 || calls.Load() != 1 {
				t.Fatalf("repair changed the stage identity or restarted the task: %+v / %d", projection, calls.Load())
			}
		})
	}
}

func TestIntegrationWorkflowResumeAvoidsAnnouncementsWhenItsUpdatedRowIsUnreadable(t *testing.T) {
	site := i95OpenOfflineFaultSite(t, i95IsolatedConfig(t), &i95LogCapture{})
	service := i95WorkflowService(t, site)
	service.StartDelay = 3 * time.Second
	flow := i95MakeWorkflow(t, site, "先存恢复再汇报", "核验用户文件", "")
	path := "/api/workflows/" + flow.ID
	i95HTTP(t, site, "POST", path+"/pause", nil, 200)
	i95ExecSQL(t, site.db, `CREATE TRIGGER fail_resumed_workflow_projection AFTER UPDATE OF status ON workflows
		WHEN NEW.status='running' BEGIN UPDATE workflows SET updated_at='unreadable checkpoint time' WHERE id=NEW.id; END`)
	i95HTTP(t, site, "POST", path+"/resume", nil, 500)
	member := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "GET", "/api/sessions/main/tasks/"+flow.Tasks[0].ID, nil, 200)).Task
	if member.Status != coretask.StatusPending || member.Attempt != 1 || member.ReportMessageID != "" || member.EndMessageID != "" {
		t.Fatalf("unreadable workflow receipt launched a task or reset its attempt: %+v", member)
	}
	countResumeReports := func() int {
		t.Helper()
		var n int
		if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM events WHERE type='task.report'
			AND json_extract(payload,'$.workflowId')=? AND json_extract(payload,'$.text') LIKE '工作流已恢复%'`, flow.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := countResumeReports(); got != 0 {
		t.Fatalf("user was told work resumed before its state could be read: %d reports", got)
	}
	i95ExecSQL(t, site.db, `DROP TRIGGER fail_resumed_workflow_projection`)
	i95ExecSQL(t, site.db, `UPDATE workflows SET updated_at=created_at WHERE id=?`, flow.ID)
	i95HTTP(t, site, "POST", path+"/resume", nil, 200)
	done := i95AwaitWorkflowDone(t, site, flow.ID)
	if done.Tasks[0].ID != member.ID || done.Tasks[0].Attempt != 1 || done.Tasks[0].EndMessageID == "" || countResumeReports() != 1 {
		t.Fatalf("a repaired workflow did not complete and report its original task once: %+v", done)
	}
}

func TestIntegrationWorkflowKeepsSchedulingAfterOneTaskCannotBeClaimed(t *testing.T) {
	t.Setenv("SIMO_MAX_CONCURRENCY", "1")
	t.Setenv("SIMO_WORKFLOW_CONCURRENCY", "1")
	site, calls := i95GuardedWorkflowModel(t)
	active := i95StartTask(t, site, "现有任务继续占用额度")
	held := i95WaitForWorkflowModel(t, calls, active.Title)
	flow, err := i95WorkflowService(t, site).CreateWorkflow(t.Context(), coretask.NewWorkflow{SessionID: "main", Title: "独立分支公平调度", Tasks: []coretask.NewWorkflowTask{
		{Key: "first", Title: "核查采购目录"}, {Key: "second", Title: "核查付款流水"},
	}})
	if err != nil || len(flow.Tasks) != 2 {
		t.Fatalf("workflow admission = %+v / %v", flow, err)
	}
	i95ExecSQL(t, site.db, `CREATE TRIGGER reject_one_workflow_claim BEFORE UPDATE OF status ON tasks
		WHEN OLD.status='pending' AND NEW.status='queued' AND OLD.title='核查采购目录'
		BEGIN SELECT RAISE(ABORT,'one member temporarily cannot queue'); END`)
	close(held.release)
	next := i95WaitForWorkflowModel(t, calls, flow.Tasks[1].Title)
	waiting := i95WorkflowHTTP(t, site, flow.ID).Tasks[0]
	if waiting.Status != coretask.StatusPending || waiting.Attempt != 1 || waiting.ReportMessageID != "" || waiting.EndMessageID != "" {
		t.Fatalf("a failed claim changed the original pending task: %+v", waiting)
	}
	i95ExecSQL(t, site.db, `DROP TRIGGER reject_one_workflow_claim`)
	close(next.release)
	original := i95WaitForWorkflowModel(t, calls, flow.Tasks[0].Title)
	close(original.release)
	done := i95AwaitWorkflowDone(t, site, flow.ID)
	for _, member := range done.Tasks {
		var starts int
		if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务开始：%'`, member.ID).Scan(&starts); err != nil ||
			starts != 1 || member.Status != coretask.StatusDone || member.Attempt != 1 || member.EndMessageID == "" {
			t.Fatalf("dispatch repair lost or repeated an independent member: %+v / %d / %v", member, starts, err)
		}
	}
	i95AssertNoNewWorkflowModel(t, calls)
}

func TestIntegrationWorkflowRollsBackDependentBlocksAndRetriesItsCanceledSource(t *testing.T) {
	t.Setenv("SIMO_MAX_CONCURRENCY", "1")
	t.Setenv("SIMO_WORKFLOW_CONCURRENCY", "1")
	site, calls := i95GuardedWorkflowModel(t)
	flow, err := i95WorkflowService(t, site).CreateWorkflow(t.Context(), coretask.NewWorkflow{SessionID: "main", Title: "共享凭证验收", Tasks: []coretask.NewWorkflowTask{
		{Key: "source", Title: "取回共享凭证"},
		{Key: "review", Title: "复核凭证用途", DependsOn: []string{"source"}},
		{Key: "archive", Title: "归档共享凭证", DependsOn: []string{"source"}},
	}})
	if err != nil || len(flow.Tasks) != 3 {
		t.Fatalf("workflow admission = %+v / %v", flow, err)
	}
	active := i95WaitForWorkflowModel(t, calls, flow.Tasks[0].Title)
	i95ExecSQL(t, site.db, `CREATE TRIGGER reject_second_workflow_block BEFORE UPDATE OF status ON tasks
		WHEN NEW.status='blocked' AND OLD.title='归档共享凭证'
		BEGIN SELECT RAISE(ABORT,'dependent block unavailable'); END`)
	sourcePath := "/api/tasks/" + flow.Tasks[0].ID
	canceled := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "POST", sourcePath+"/cancel", nil, 200)).Task
	if canceled.Attempt != 1 || canceled.Status != coretask.StatusCancelled || canceled.EndMessageID == "" {
		t.Fatalf("actual source cancellation did not settle: %+v", canceled)
	}
	select {
	case <-active.contextDone:
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not end the original model stream")
	}
	waiting := i95WorkflowHTTP(t, site, flow.ID)
	if waiting.Status != "running" || waiting.Tasks[0].EndMessageID != canceled.EndMessageID {
		t.Fatalf("dependent transaction undid or duplicated the committed source cancellation: %+v", waiting)
	}
	for _, member := range waiting.Tasks[1:] {
		var blockedEvents int
		if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM events WHERE type='task.updated' AND json_extract(payload,'$.id')=?
			AND json_extract(payload,'$.status')='blocked'`, member.ID).Scan(&blockedEvents); err != nil || blockedEvents != 0 ||
			member.Status != coretask.StatusPending || member.ReportMessageID != "" || member.EndMessageID != "" {
			t.Fatalf("dependent transaction published a partial block: %+v / %d / %v", member, blockedEvents, err)
		}
	}
	i95AssertNoNewWorkflowModel(t, calls)
	i95ExecSQL(t, site.db, `DROP TRIGGER reject_second_workflow_block`)
	i95HTTP(t, site, "POST", sourcePath+"/retry", nil, 200)
	for _, member := range flow.Tasks {
		worker := i95WaitForWorkflowModel(t, calls, member.Title)
		close(worker.release)
	}
	done := i95AwaitWorkflowDone(t, site, flow.ID)
	if done.Tasks[0].Attempt != 2 || done.Tasks[0].EndMessageID == canceled.EndMessageID || done.Tasks[1].Attempt != 1 || done.Tasks[2].Attempt != 1 {
		t.Fatalf("user retry rewrote the original cancellation or re-created a dependent: %+v", done)
	}
	var retained int
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM messages WHERE id=? AND task_id=? AND text LIKE '任务结束：%'`, canceled.EndMessageID, canceled.ID).Scan(&retained); err != nil || retained != 1 {
		t.Fatalf("retry did not preserve the original cancellation receipt: %d / %v", retained, err)
	}
	i95AssertNoNewWorkflowModel(t, calls)
}

func TestIntegrationWorkflowRestartOnlyReportsCommittedRecoveryStates(t *testing.T) {
	t.Setenv("SIMO_MAX_CONCURRENCY", "2")
	site, calls := i95GuardedWorkflowModel(t)
	uncertain := i95MakeWorkflow(t, site, "等待核对上次结果", "整理待确认记录", "")
	uncertainCall := i95WaitForWorkflowModel(t, calls, uncertain.Tasks[0].Title)
	known := i95MakeWorkflow(t, site, "保留已知中断状态", "核对申请时间", "")
	knownCall := i95WaitForWorkflowModel(t, calls, known.Tasks[0].Title)
	uncertainTask := i95WorkflowHTTP(t, site, uncertain.ID).Tasks[0]
	knownTask := i95WorkflowHTTP(t, site, known.ID).Tasks[0]
	if uncertainTask.ReportMessageID == "" || knownTask.ReportMessageID == "" {
		t.Fatalf("actual pre-restart tasks did not persist dispatch: %+v / %+v", uncertainTask, knownTask)
	}
	// The older worker can leave a durable attempted tool receipt without a known result.
	i95ExecSQL(t, site.db, `INSERT INTO tool_effects(effect_key,session_id,task_id,attempt,tool,status,created_at)
		VALUES('old-unsettled-tool-receipt','main',?,?,'write','attempted',?)`, uncertainTask.ID, uncertainTask.Attempt, uncertainTask.StartedAt)
	i95ExecSQL(t, site.db, `CREATE TRIGGER refuse_quarantine_restore BEFORE UPDATE OF status ON tasks
		WHEN NEW.status='blocked' AND OLD.title='整理待确认记录'
		BEGIN SELECT RAISE(ABORT,'quarantine storage unavailable'); END`)
	i95ExecSQL(t, site.db, `CREATE TRIGGER refuse_paused_restore BEFORE UPDATE OF status ON workflows
		WHEN NEW.status='paused' AND OLD.title='保留已知中断状态'
		BEGIN SELECT RAISE(ABORT,'workflow recovery storage unavailable'); END`)
	closeSite := func(site i95LiveSite) {
		t.Helper()
		site.Server.Close()
		if err := site.app.Close(); err != nil {
			t.Fatal(err)
		}
	}
	closeSite(site)
	for _, call := range []i95GuardedModelCall{uncertainCall, knownCall} {
		select {
		case <-call.contextDone:
		case <-time.After(5 * time.Second):
			t.Fatalf("the prior process left %q running", call.title)
		}
	}
	recoveryActions := func(site i95LiveSite, scope, id, action string) int {
		t.Helper()
		var n int
		if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM recovery_actions WHERE scope=? AND ref_id=? AND action=?`, scope, id, action).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	var capture i95LogCapture
	broken := i95OpenSiteWithLogger(t, site.cfg, slog.New(slog.NewTextHandler(&capture, nil)))
	stillUnknown := i95WorkflowHTTP(t, broken, uncertain.ID).Tasks[0]
	if stillUnknown.Status != coretask.StatusRunning || stillUnknown.ReportMessageID != uncertainTask.ReportMessageID ||
		recoveryActions(broken, "task", uncertainTask.ID, "marked_blocked") != 0 || !strings.Contains(capture.snapshot(), "quarantine storage unavailable") {
		t.Fatalf("uncommitted quarantine was announced or replayed: %+v / %s", stillUnknown, capture.snapshot())
	}
	stillRunning := i95WorkflowHTTP(t, broken, known.ID)
	if stillRunning.Status != "running" || stillRunning.Tasks[0].Status != coretask.StatusInterrupted ||
		stillRunning.Tasks[0].ReportMessageID != knownTask.ReportMessageID || recoveryActions(broken, "task", knownTask.ID, "marked_interrupted") != 1 ||
		recoveryActions(broken, "workflow", known.ID, "marked_interrupted") != 0 {
		t.Fatalf("recovery did not preserve the independently committed task interruption: %+v", stillRunning)
	}
	var interruptedReports int
	if err := broken.db.QueryRow(t.Context(), `SELECT count(*) FROM events WHERE type='task.report' AND json_extract(payload,'$.taskId')=?
		AND json_extract(payload,'$.status')='interrupted' AND json_extract(payload,'$.text') LIKE '%服务重启，任务已中断%'`, knownTask.ID).Scan(&interruptedReports); err != nil || interruptedReports != 1 {
		t.Fatalf("committed task interruption had %d workflow reports / %v", interruptedReports, err)
	}
	i95AssertNoNewWorkflowModel(t, calls)
	i95ExecSQL(t, broken.db, `DROP TRIGGER refuse_quarantine_restore`)
	i95ExecSQL(t, broken.db, `DROP TRIGGER refuse_paused_restore`)
	closeSite(broken)
	fixed := i95OpenSite(t, site.cfg)
	held := i95WorkflowHTTP(t, fixed, uncertain.ID)
	paused := i95WorkflowHTTP(t, fixed, known.ID)
	if held.Status != "paused" || held.Tasks[0].Status != coretask.StatusBlocked || held.Tasks[0].ReportMessageID != uncertainTask.ReportMessageID ||
		paused.Status != "paused" || paused.Tasks[0].Status != coretask.StatusInterrupted ||
		recoveryActions(fixed, "task", uncertainTask.ID, "marked_blocked") != 1 || recoveryActions(fixed, "task", knownTask.ID, "marked_interrupted") != 1 ||
		recoveryActions(fixed, "workflow", known.ID, "marked_interrupted") != 1 {
		t.Fatalf("healthy restart lost an original outcome: %+v / %+v", held, paused)
	}
	retry := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, fixed, "POST", "/api/sessions/main/tasks/"+knownTask.ID+"/retry", nil, 200)).Task
	if retry.Status != coretask.StatusQueued || retry.Attempt != knownTask.Attempt+1 || retry.ReportMessageID != "" {
		t.Fatalf("paused workflow did not accept a distinct user retry: %+v", retry)
	}
	i95HTTP(t, fixed, "POST", "/api/workflows/"+known.ID+"/resume", nil, 200)
	restarted := i95WaitForWorkflowModel(t, calls, knownTask.Title)
	close(restarted.release)
	completed := i95AwaitWorkflowDone(t, fixed, known.ID).Tasks[0]
	if completed.Attempt != knownTask.Attempt+1 || completed.ReportMessageID == knownTask.ReportMessageID || completed.EndMessageID == "" {
		t.Fatalf("explicit retry rewrote the prior interrupted attempt: %+v", completed)
	}
	if held = i95WorkflowHTTP(t, fixed, uncertain.ID); held.Tasks[0].Attempt != uncertainTask.Attempt || held.Tasks[0].Status != coretask.StatusBlocked {
		t.Fatalf("known work's retry accidentally resumed the uncertain task: %+v", held)
	}
	i95AssertNoNewWorkflowModel(t, calls)
}

func TestIntegrationOfflineEffectReceiptRequiresSuccessfulTaskAdmission(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t, "-debug"))
	// This tests admission and effect durability. The demonstration executor
	// otherwise spends the entire 8s readback window on its 3s queue + 5s run.
	service := i95WorkflowService(t, site)
	service.StartDelay, service.RunDelay = 0, 40*time.Millisecond
	i95ExecSQL(t, site.db, `CREATE TRIGGER reject_effect_task BEFORE INSERT ON tasks
		WHEN NEW.title='幂等副作用校验' BEGIN SELECT RAISE(ABORT, 'effect task intake unavailable'); END`)
	type effect struct {
		EffectKey, SessionID, TaskID, ResultRef, Status string
		Attempt                                         int
		Idempotent                                      bool
	}
	readEffects := func() []effect {
		t.Helper()
		return i95Decode[struct{ ToolEffects []effect }](t, i95HTTP(t, site, "GET", "/api/debug/runtime?sessionId=main", nil, 200)).ToolEffects
	}
	const legacyTasks = "/api/tasks?sessionId=main"
	readTasks := func() []coretask.Task {
		t.Helper()
		return i95Decode[struct{ Tasks []coretask.Task }](t, i95HTTP(t, site, "GET", legacyTasks, nil, 200)).Tasks
	}
	i95SendOfflineTurn(t, site, "首次核对 mock:effect-dup")
	if effects, tasks := readEffects(), readTasks(); len(effects) != 0 || len(tasks) != 0 {
		t.Fatalf("failed task admission published a ghost effect or a task: %+v / %+v", effects, tasks)
	}
	var unavailableCheckpoint int
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM runtime_checkpoints WHERE scope='task'`).Scan(&unavailableCheckpoint); err != nil || unavailableCheckpoint != 0 {
		t.Fatalf("failed admission wrote an effect checkpoint: %d / %v", unavailableCheckpoint, err)
	}
	i95ExecSQL(t, site.db, `DROP TRIGGER reject_effect_task`)
	i95SendOfflineTurn(t, site, "修复后核对 mock:effect-dup")
	effects, tasks := readEffects(), readTasks()
	if len(effects) != 1 || len(tasks) != 1 || effects[0].EffectKey == "" || effects[0].TaskID != tasks[0].ID ||
		effects[0].ResultRef != tasks[0].ID || effects[0].SessionID != "main" || effects[0].Attempt != 1 || effects[0].Status != "committed" || !effects[0].Idempotent {
		t.Fatalf("healthy task admission did not publish one associated effect: %+v / %+v", effects, tasks)
	}
	settled := i95ReadTask(t, site, tasks[0].ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
	var checkpoints int
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM runtime_checkpoints WHERE scope='task' AND ref_id=? AND attempt=1 AND reason='dispatch'`, settled.ID).Scan(&checkpoints); err != nil || checkpoints == 0 {
		t.Fatalf("admitted offline task had no durable checkpoint: %+v / %v", settled, err)
	}
}

func TestIntegrationCLITaskRosterRejectsPartialRowsAndRecoversInTheSameScope(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	i95WorkflowService(t, site).StartDelay = time.Hour
	t.Setenv("SIMO_BASE_URL", site.URL)
	first := i95StartTask(t, site, "第一份已登记凭证")
	second := i95StartTask(t, site, "第二份已登记凭证")
	// Control ordering so a healthy row precedes the unreadable one in both fault cases.
	i95ExecSQL(t, site.db, `UPDATE tasks SET created_at=1 WHERE id=?`, first.ID)
	i95ExecSQL(t, site.db, `UPDATE tasks SET created_at=2 WHERE id=?`, second.ID)
	list := func() i95CLIResult {
		t.Helper()
		return i95Command(t, "task", "list", "--session", "main", "--json")
	}
	assertComplete := func(result i95CLIResult) {
		t.Helper()
		result.require(t, 0, first.ID)
		envelope := i95Decode[struct {
			OK   bool
			Data []coretask.Task
		}](t, []byte(result.stdout))
		if !envelope.OK || len(envelope.Data) != 2 || envelope.Data[0].ID != first.ID || envelope.Data[1].ID != second.ID ||
			envelope.Data[0].SessionID != "main" || envelope.Data[1].Status != coretask.StatusQueued {
			t.Fatalf("CLI did not return both original scoped tasks: %+v", envelope)
		}
	}
	assertFailed := func() {
		t.Helper()
		result := list()
		result.require(t, 1, "ACTION_INTERNAL")
		var envelope map[string]json.RawMessage
		if err := json.Unmarshal([]byte(result.stdout), &envelope); err != nil || string(envelope["ok"]) != "false" || len(envelope["data"]) != 0 ||
			strings.Contains(result.stdout, first.Title) {
			t.Fatalf("failed catalogue returned a partial task roster: %s / %v", result.stdout, err)
		}
	}
	assertComplete(list())
	i95ExecSQL(t, site.db, `UPDATE tasks SET progress='unreadable imported progress' WHERE id=?`, second.ID)
	assertFailed()
	i95ExecSQL(t, site.db, `UPDATE tasks SET progress=0 WHERE id=?`, second.ID)
	i95ExecSQL(t, site.db, `CREATE TABLE task_roster_legacy_projection(id TEXT PRIMARY KEY, raw TEXT)`)
	i95ExecSQL(t, site.db, `INSERT INTO task_roster_legacy_projection VALUES (?, 'incomplete saved JSON')`, second.ID)
	i95ExecSQL(t, site.db, `ALTER TABLE tasks RENAME TO saved_task_roster`)
	i95ExecSQL(t, site.db, `ALTER TABLE saved_task_roster RENAME COLUMN progress TO stored_progress`)
	// Preserve streaming traversal so the SQL projection may fail after the first row.
	i95ExecSQL(t, site.db, `CREATE INDEX legacy_task_roster_order ON saved_task_roster(session_id, created_at, id)`)
	i95ExecSQL(t, site.db, `CREATE VIEW tasks AS SELECT restored.*,
		CASE WHEN old.id IS NULL THEN restored.stored_progress ELSE json_extract(old.raw,'$.progress') END AS progress
		FROM saved_task_roster restored LEFT JOIN task_roster_legacy_projection old ON old.id=restored.id`)
	assertFailed()
	i95ExecSQL(t, site.db, `DROP VIEW tasks`)
	i95ExecSQL(t, site.db, `ALTER TABLE saved_task_roster RENAME COLUMN stored_progress TO progress`)
	i95ExecSQL(t, site.db, `ALTER TABLE saved_task_roster RENAME TO tasks`)
	t.Setenv("SIMO_BASE_URL", "")
	assertComplete(i95Command(t, "task", "list", "--session", "main", "--base-url", site.URL, "--json"))
	var executions int
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM events WHERE type='action.executed' AND json_extract(payload,'$.action')='task.list'`).Scan(&executions); err != nil || executions != 2 {
		t.Fatalf("failed CLI reads were recorded as successful actions: %d / %v", executions, err)
	}
}

func TestIntegrationTaskReportWaitsForAReadableDeliveryReceipt(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			close(started)
			select {
			case <-finish:
			case <-r.Context().Done():
				return
			}
		}
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"原始签字送达记录已复核"}}]}`, "[DONE]")
	}))
	t.Cleanup(model.Close)
	cfg := i95IsolatedConfig(t)
	cfg.ModelMode = config.ModelReal
	cfg.LLM.APIKey, cfg.LLM.BaseURL = "receipt-fixture", model.URL
	var capture i95LogCapture
	site := i95OpenSiteWithLogger(t, cfg, slog.New(slog.NewTextHandler(&capture, nil)))
	i95WorkflowService(t, site).StartDelay = 0
	item := i95StartTask(t, site, "核验签字送达凭证")
	select {
	case <-started:
	case <-time.After(8 * time.Second):
		t.Fatal("the task did not reach the real local model")
	}
	const artifactID, document, contents = "old-signed-delivery", "signed-note.txt", "用户已确认的送达凭证"
	if err := os.WriteFile(filepath.Join(site.sandbox.Artifacts, document), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	i95ExecSQL(t, site.db, `INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope,workspace_rel_path)
		VALUES(?,?,?,?,'text/plain','unknown imported bytes',1,'user_delivery','legacy_artifacts','')`, artifactID, item.ID, document, document)
	close(finish)
	i95Await(t, "the worker to reject both terminal receipts while the delivery size is unreadable", func() bool {
		return strings.Count(capture.snapshot(), "unknown imported bytes") >= 2
	})
	area := i95TaskArtifactArea(t, site, []string{"main"}, item.ID, "_internal")
	var status, end string
	var internal, completion int
	if err := site.db.QueryRow(t.Context(), `SELECT status,end_message_id,
		(SELECT count(*) FROM task_artifacts WHERE task_id=tasks.id AND delivery_kind='internal'),
		(SELECT count(*) FROM messages WHERE task_id=tasks.id AND text LIKE '任务结束：%') FROM tasks WHERE id=?`, item.ID).
		Scan(&status, &end, &internal, &completion); err != nil || status != coretask.StatusRunning || end != "" || internal != 0 || completion != 0 || requests.Load() != 1 {
		t.Fatalf("unreadable delivery published a premature report or receipt: %q %q / %d %d / %v", status, end, internal, completion, err)
	}
	i95RequireNoTaskArtifactFiles(t, area)
	i95ExecSQL(t, site.db, `UPDATE task_artifacts SET size=? WHERE id=?`, len(contents), artifactID)
	path := "/api/sessions/main/tasks/" + item.ID
	canceled := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "POST", path+"/cancel", nil, 200)).Task
	if canceled.Status != coretask.StatusCancelled || canceled.EndMessageID == "" {
		t.Fatalf("repair did not let the user settle the suspended attempt: %+v", canceled)
	}
	i95HTTP(t, site, "POST", path+"/retry", nil, 200)
	done := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
	var receipt string
	if err := site.db.QueryRow(t.Context(), `SELECT text FROM messages WHERE id=? AND task_id=? AND session_id='main'`, done.EndMessageID, item.ID).Scan(&receipt); err != nil ||
		done.Attempt != 2 || done.EndMessageID == canceled.EndMessageID || requests.Load() != 2 || !strings.Contains(receipt, document) || !strings.Contains(receipt, "状态：已完成") {
		t.Fatalf("repaired terminal receipt did not describe the retained deliverable: %+v / %q / %v", done, receipt, err)
	}
	if data := i95HTTP(t, site, "GET", "/api/artifacts/"+artifactID+"/content", nil, 200); string(data) != contents {
		t.Fatalf("retry rewrote the user's existing delivery: %q", data)
	}
	if bytes := i95ReadTaskArtifactReport(t, site, area, item.ID, 2); !strings.Contains(bytes, "原始签字送达记录已复核") {
		t.Fatalf("repaired task did not write the new attempt's report: %q", bytes)
	}
}

type i95TaskEventWriteBarrier struct {
	slog.Handler
	reason   string
	rejected func()
}

func (barrier i95TaskEventWriteBarrier) Handle(ctx context.Context, record slog.Record) error {
	if record.Message == "写任务事件失败" {
		record.Attrs(func(attr slog.Attr) bool {
			if attr.Key == "err" && strings.Contains(attr.Value.String(), barrier.reason) {
				barrier.rejected()
				return false
			}
			return true
		})
	}
	return barrier.Handler.Handle(ctx, record)
}

func (barrier i95TaskEventWriteBarrier) WithAttrs(attrs []slog.Attr) slog.Handler {
	barrier.Handler = barrier.Handler.WithAttrs(attrs)
	return barrier
}

func (barrier i95TaskEventWriteBarrier) WithGroup(name string) slog.Handler {
	barrier.Handler = barrier.Handler.WithGroup(name)
	return barrier
}

func TestIntegrationAUserRetrySupersedesLateWorkflowFailurePublication(t *testing.T) {
	first, releaseFirst := make(chan struct{}), make(chan struct{})
	second, releaseSecond := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch requests.Add(1) {
		case 1:
			close(first)
			select {
			case <-releaseFirst:
				http.Error(w, "source temporarily unavailable", http.StatusServiceUnavailable)
			case <-r.Context().Done():
			}
		case 2:
			close(second)
			select {
			case <-releaseSecond:
				i95ModelEvents(w, `{"choices":[{"delta":{"content":"正式重试后取得原始核验记录"}}]}`, "[DONE]")
			case <-r.Context().Done():
			}
		default:
			http.Error(w, "unexpected extra model dispatch", http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(upstream.Close)
	holdingLog, unblockLog := make(chan struct{}), make(chan struct{})
	var enter, leave sync.Once
	releaseLog := func() { leave.Do(func() { close(unblockLog) }) }
	defer releaseLog()
	var capture i95LogCapture
	barrier := i95TaskEventWriteBarrier{Handler: slog.NewTextHandler(&capture, nil), reason: "original failure event unavailable", rejected: func() {
		enter.Do(func() { close(holdingLog) })
		<-unblockLog
	}}
	cfg := i95IsolatedConfig(t)
	cfg.ModelMode = config.ModelReal
	cfg.LLM.APIKey, cfg.LLM.BaseURL = "task-attempt-order-fixture", upstream.URL
	site := i95OpenSiteWithLogger(t, cfg, slog.New(barrier))
	service := i95WorkflowService(t, site)
	service.StartDelay = 0
	flow := i95MakeWorkflow(t, site, "保留用户明确重试", "复核批准记录", "")
	select {
	case <-first:
	case <-time.After(8 * time.Second):
		t.Fatal("original worker did not reach native model")
	}
	id := flow.Tasks[0].ID
	i95ExecSQL(t, site.db, `CREATE TRIGGER pause_after_original_failed_event BEFORE INSERT ON events
		WHEN NEW.type='task.updated' AND json_extract(NEW.payload,'$.status')='failed' AND json_extract(NEW.payload,'$.attempt')=1
		BEGIN SELECT RAISE(ABORT,'original failure event unavailable'); END`)
	close(releaseFirst)
	select {
	case <-holdingLog:
	case <-time.After(8 * time.Second):
		t.Fatal("worker did not encounter the rejected first-attempt event")
	}
	failed := i95WorkflowHTTP(t, site, flow.ID).Tasks[0]
	if failed.Attempt != 1 || failed.Status != coretask.StatusFailed || failed.ReportMessageID == "" {
		t.Fatalf("old generation did not commit its failure before the event outage: %+v", failed)
	}
	path := "/api/sessions/main/tasks/" + id
	accepted := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "POST", path+"/retry", nil, 200)).Task
	if accepted.ID != id || accepted.Attempt != 2 || accepted.Status != coretask.StatusQueued || accepted.EndMessageID != "" {
		t.Fatalf("actual user retry did not supersede the old generation: %+v", accepted)
	}
	select {
	case <-second:
	case <-time.After(8 * time.Second):
		t.Fatal("the accepted user retry did not start a new native model request")
	}
	i95ExecSQL(t, site.db, `DROP TRIGGER pause_after_original_failed_event`)
	releaseLog()
	close(releaseSecond)
	done := i95AwaitWorkflowDone(t, site, flow.ID).Tasks[0]
	if err := service.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	var oldReports, settledReports, starts int
	if err := site.db.QueryRow(t.Context(), `SELECT count(CASE WHEN json_extract(payload,'$.status')='failed' THEN 1 END),
		count(CASE WHEN json_extract(payload,'$.status')='done' AND json_extract(payload,'$.reportId')=? THEN 1 END)
		FROM events WHERE type='task.report' AND json_extract(payload,'$.taskId')=?`, done.EndMessageID, id).Scan(&oldReports, &settledReports); err != nil {
		t.Fatal(err)
	}
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务开始：%'`, id).Scan(&starts); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 2 || done.Attempt != 2 || done.EndMessageID == "" || oldReports != 0 || settledReports != 1 || starts != 2 ||
		!strings.Contains(done.Summary, "正式重试后取得原始核验记录") {
		t.Fatalf("old worker published a stale report or replaced the explicit retry: %+v / model requests=%d old reports=%d settled=%d starts=%d", done, requests.Load(), oldReports, settledReports, starts)
	}
}

func TestIntegrationAStaleCancelCannotBlockANewerWorkflowAttempt(t *testing.T) {
	modelCalls := make(chan i95GuardedModelCall, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid task model request", http.StatusBadRequest)
			return
		}
		call := i95GuardedModelCall{release: make(chan struct{}), contextDone: r.Context().Done()}
		for _, message := range request.Messages {
			if message.Role == "user" && strings.HasPrefix(message.Content, "当前任务：") {
				call.title, _, _ = strings.Cut(strings.TrimPrefix(message.Content, "当前任务："), "\n")
				break
			}
		}
		modelCalls <- call
		select {
		case <-call.release:
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"已根据新尝试复核原始回执"}}]}`, "[DONE]")
		case <-call.contextDone:
		}
	}))
	t.Cleanup(upstream.Close)
	paused, release := make(chan struct{}), make(chan struct{})
	var enter, leave sync.Once
	finishPublication := func() { leave.Do(func() { close(release) }) }
	defer finishPublication()
	var capture i95LogCapture
	barrier := i95TaskEventWriteBarrier{Handler: slog.NewTextHandler(&capture, nil), reason: "cancel event temporarily unavailable", rejected: func() {
		enter.Do(func() { close(paused) })
		<-release
	}}
	cfg := i95IsolatedConfig(t)
	cfg.ModelMode = config.ModelReal
	cfg.LLM.APIKey, cfg.LLM.BaseURL = "cancel-generation-fixture", upstream.URL
	site := i95OpenSiteWithLogger(t, cfg, slog.New(barrier))
	i95WorkflowService(t, site).StartDelay = 0
	flow := i95MakeWorkflow(t, site, "核验依赖交接", "读取用户凭证", "归档已复核凭证")
	first, dependent := flow.Tasks[0], flow.Tasks[1]
	oldWorker := i95WaitForWorkflowModel(t, modelCalls, first.Title)
	i95ExecSQL(t, site.db, `CREATE TRIGGER delay_original_cancel_notice BEFORE INSERT ON events
		WHEN NEW.type='task.updated' AND json_extract(NEW.payload,'$.status')='cancelled' AND json_extract(NEW.payload,'$.attempt')=1
		BEGIN SELECT RAISE(ABORT,'cancel event temporarily unavailable'); END`)
	path := "/api/tasks/" + first.ID
	type result struct {
		status int
		body   []byte
		err    error
	}
	canceled := make(chan result, 1)
	go func() {
		status, body, err := i95HTTPCall(t.Context(), site, "POST", path+"/cancel", nil)
		canceled <- result{status, body, err}
	}()
	select {
	case <-paused:
	case <-time.After(8 * time.Second):
		t.Fatal("the old cancellation never reached its notification stage")
	}
	select {
	case <-oldWorker.contextDone:
	case <-time.After(8 * time.Second):
		t.Fatal("the original model request survived committed cancellation")
	}
	stored := i95WorkflowHTTP(t, site, flow.ID)
	oldEnd := stored.Tasks[0].EndMessageID
	if oldEnd == "" || stored.Tasks[0].Status != coretask.StatusCancelled || stored.Tasks[1].Status != coretask.StatusPending {
		t.Fatalf("cancel had not committed independently of its notification: %+v", stored)
	}
	i95HTTP(t, site, "POST", path+"/retry", nil, 200)
	newWorker := i95WaitForWorkflowModel(t, modelCalls, first.Title)
	i95ExecSQL(t, site.db, `DROP TRIGGER delay_original_cancel_notice`)
	finishPublication()
	select {
	case reply := <-canceled:
		if reply.status != 200 || reply.err != nil {
			t.Fatalf("original cancel failed to return its committed response: %d %s / %v", reply.status, reply.body, reply.err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("original cancellation callback remained blocked")
	}
	current := i95WorkflowHTTP(t, site, flow.ID)
	if current.Tasks[0].Status != coretask.StatusRunning || current.Tasks[0].Attempt != 2 || current.Tasks[1].Status != coretask.StatusPending || current.Tasks[1].ReportMessageID != "" {
		t.Fatalf("old cancellation callback affected the new attempt or its dependency: %+v", current)
	}
	i95AssertNoNewWorkflowModel(t, modelCalls)
	close(newWorker.release)
	finalWorker := i95WaitForWorkflowModel(t, modelCalls, dependent.Title)
	close(finalWorker.release)
	done := i95AwaitWorkflowDone(t, site, flow.ID)
	if done.Tasks[0].EndMessageID == oldEnd || done.Tasks[0].Attempt != 2 || done.Tasks[1].Attempt != 1 || done.Tasks[1].EndMessageID == "" {
		t.Fatalf("repeat execution lost distinct task receipts: %+v", done)
	}
	var staleBlocks, retained int
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM events WHERE type='task.updated' AND json_extract(payload,'$.id')=?
		AND json_extract(payload,'$.status')='blocked'`, dependent.ID).Scan(&staleBlocks); err != nil || staleBlocks != 0 {
		t.Fatalf("old cancellation published %d stale dependency blocks / %v", staleBlocks, err)
	}
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM messages WHERE id=? AND task_id=? AND text LIKE '任务结束：%'`, oldEnd, first.ID).Scan(&retained); err != nil || retained != 1 {
		t.Fatalf("new attempt did not retain the independent cancellation receipt: %d / %v", retained, err)
	}
	i95AssertNoNewWorkflowModel(t, modelCalls)
}

func TestIntegrationDelayedRetryCannotReplaceANewerNativeWorker(t *testing.T) {
	const title = "核对最近一期授权回执"
	modelCalls := make(chan i95GuardedModelCall, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid native task request", http.StatusBadRequest)
			return
		}
		call := i95GuardedModelCall{title: title, release: make(chan struct{}), contextDone: r.Context().Done()}
		select {
		case modelCalls <- call:
		case <-call.contextDone:
			return
		}
		select {
		case <-call.release:
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"新尝试已核对最近一期回执"}}]}`, "[DONE]")
		case <-call.contextDone:
		}
	}))
	t.Cleanup(upstream.Close)
	t.Cleanup(upstream.CloseClientConnections)
	oldRetryWaiting, release := make(chan struct{}), make(chan struct{})
	var enter, leave sync.Once
	finishOldRetry := func() { leave.Do(func() { close(release) }) }
	defer finishOldRetry()
	var capture i95LogCapture
	barrier := i95TaskEventWriteBarrier{Handler: slog.NewTextHandler(&capture, nil), reason: "second attempt event unavailable", rejected: func() {
		enter.Do(func() { close(oldRetryWaiting) })
		<-release
	}}
	cfg := i95IsolatedConfig(t)
	cfg.ModelMode = config.ModelReal
	cfg.LLM.APIKey, cfg.LLM.BaseURL = "delayed-retry-fixture", upstream.URL
	site := i95OpenSiteWithLogger(t, cfg, slog.New(barrier))
	i95WorkflowService(t, site).StartDelay = 0
	item := i95StartTask(t, site, title)
	path := "/api/sessions/main/tasks/" + item.ID
	first := i95WaitForWorkflowModel(t, modelCalls, title)
	cancel := func() coretask.Task {
		t.Helper()
		return i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "POST", path+"/cancel", nil, 200)).Task
	}
	firstCanceled := cancel()
	select {
	case <-first.contextDone:
	case <-time.After(8 * time.Second):
		t.Fatal("first attempt's model connection did not close")
	}
	i95ExecSQL(t, site.db, `CREATE TRIGGER hold_second_retry_event BEFORE INSERT ON events
		WHEN NEW.type='task.updated' AND json_extract(NEW.payload,'$.status')='queued' AND json_extract(NEW.payload,'$.attempt')=2
		BEGIN SELECT RAISE(ABORT,'second attempt event unavailable'); END`)
	type retryResponse struct {
		status int
		body   []byte
		err    error
	}
	delayed := make(chan retryResponse, 1)
	go func() {
		status, body, err := i95HTTPCall(t.Context(), site, "POST", path+"/retry", nil)
		delayed <- retryResponse{status, body, err}
	}()
	select {
	case <-oldRetryWaiting:
	case <-time.After(8 * time.Second):
		t.Fatal("second retry did not commit before its notification failed")
	}
	secondCanceled := cancel()
	if firstCanceled.Status != coretask.StatusCancelled || firstCanceled.EndMessageID == "" || secondCanceled.Status != coretask.StatusCancelled ||
		secondCanceled.Attempt != 2 || secondCanceled.EndMessageID == "" || secondCanceled.EndMessageID == firstCanceled.EndMessageID || secondCanceled.ReportMessageID != "" {
		t.Fatalf("two cancellations did not preserve their respective receipts: %+v / %+v", firstCanceled, secondCanceled)
	}
	third := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "POST", path+"/retry", nil, 200)).Task
	if third.Attempt != 3 || third.Status != coretask.StatusQueued {
		t.Fatalf("new user retry was not accepted: %+v", third)
	}
	worker := i95WaitForWorkflowModel(t, modelCalls, title)
	i95ExecSQL(t, site.db, `DROP TRIGGER hold_second_retry_event`)
	finishOldRetry()
	select {
	case response := <-delayed:
		if response.status != 200 || response.err != nil || i95Decode[struct{ Task coretask.Task }](t, response.body).Task.Attempt != 2 {
			t.Fatalf("delayed retry lost its original accepted receipt: %d / %s / %v", response.status, response.body, response.err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("older retry did not finish after releasing its notification")
	}
	select {
	case <-worker.contextDone:
		t.Fatal("older retry replaced the latest native request")
	default:
	}
	i95AssertNoNewWorkflowModel(t, modelCalls)
	close(worker.release)
	completed := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
	var starts, endings int
	if err := site.db.QueryRow(t.Context(), `SELECT count(CASE WHEN text LIKE '任务开始：%' THEN 1 END),
		count(CASE WHEN text LIKE '任务结束：%' THEN 1 END) FROM messages WHERE task_id=?`, item.ID).Scan(&starts, &endings); err != nil ||
		completed.Attempt != 3 || starts != 2 || endings != 3 || !strings.Contains(completed.Summary, "新尝试已核对") {
		t.Fatalf("latest worker did not retain its own receipt and both canceled attempts: %+v / %d / %d / %v", completed, starts, endings, err)
	}
}
