package tasks_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/core/module"
	"simo/internal/core/store"
	coretask "simo/internal/core/task"
	"simo/internal/modules/chat"
	"simo/internal/modules/sessions"
	"simo/internal/modules/tasks"
	"simo/internal/platform/llm"
	platformlog "simo/internal/platform/log"
	"simo/internal/platform/sqlite"
	"simo/internal/platform/workspace"
)

type executionFunc func(context.Context, coretask.ExecutionRequest) (coretask.ExecutionResult, error)

func (f executionFunc) ExecuteTask(ctx context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
	return f(ctx, req)
}

type taskSite struct {
	t         *testing.T
	mux       *http.ServeMux
	db        *sqlite.DB
	events    *eventlog.Logger
	workspace string
	tasks     *tasks.Module
	chat      *chat.Module
	sessions  *sessions.Module
	ctx       context.Context
}

func newTaskSite(t *testing.T, executor coretask.Executor) *taskSite {
	t.Helper()
	return newTaskSiteWithProvider(t, executor, nil)
}
func newTaskSiteWithProvider(t *testing.T, executor coretask.Executor, provider llm.Provider) *taskSite {
	t.Helper()
	return newTaskSiteWithDatabase(t, executor, provider, sqlite.Open)
}

func newTaskSiteWithDatabase(t *testing.T, executor coretask.Executor, provider llm.Provider, open func(string) (*sqlite.DB, error)) *taskSite {
	t.Helper()
	return newTaskSiteWithDatabaseAndLog(t, executor, provider, open, platformlog.Discard())
}

func newTaskSiteWithDatabaseAndLog(t *testing.T, executor coretask.Executor, provider llm.Provider,
	open func(string) (*sqlite.DB, error), logger *slog.Logger) *taskSite {
	t.Helper()
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "simo-p2-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	db, err := open(filepath.Join(dir, "simo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	st := store.New(db)
	events := eventlog.New(st)
	sandbox, err := workspace.New(dir, filepath.Join(dir, "workspace"), filepath.Join(dir, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	tm := tasks.New(st, events, logger, sandbox)
	sm := sessions.New(st, logger, sessions.Options{Tasks: tm, Workspace: sandbox})
	cm := chat.New(st, events, provider, tm, nil, sandbox, logger, chat.Options{MockMode: true, Sessions: sm, Spec: sm})
	tm.SetSessions(sm)
	if provider != nil {
		executor = cm
	}
	tm.SetExecutor(executor)
	// Cases using a controlled executor explicitly unblock each transition. Queued
	// contract cases leave the timer untriggered until test cleanup.
	if executor == nil {
		tm.StartDelay = time.Hour
	} else {
		tm.StartDelay = 0
	}
	tm.MaxSteps = 3
	tm.MaxTokens = 500
	if err := db.Migrate(ctx, "core/eventlog", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	for _, m := range []module.Module{sm, cm, tm} {
		if err := db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
			t.Fatal(err)
		}
		m.Register(mux)
	}
	if err := tm.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tm.Stop(ctx); err != nil {
			t.Error(err)
		}
	})
	return &taskSite{t: t, ctx: ctx, db: db, events: events, workspace: sandbox.Workspace, tasks: tm, sessions: sm, chat: cm, mux: mux}
}

type taskResponse struct {
	Tasks      []coretask.Task    `json:"tasks"`
	Task       coretask.Task      `json:"task"`
	Plan       *coretask.TaskPlan `json:"plan"`
	Complexity string             `json:"complexity"`
	Total      int                `json:"total"`
	Budget     map[string]int     `json:"budget"`
	Error      string             `json:"error"`
	Code       string             `json:"code"`
}

func (s *taskSite) request(method, path string, input any, status int) taskResponse {
	s.t.Helper()
	var body []byte
	var err error
	if input != nil {
		body, err = json.Marshal(input)
		if err != nil {
			s.t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	r.RemoteAddr = "127.0.0.1:12345"
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, r)
	if w.Code != status {
		s.t.Fatalf("%s %s status %d (want %d): %s", method, path, w.Code, status, w.Body.String())
	}
	var result taskResponse
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		s.t.Fatal(err)
	}
	return result
}
func (s *taskSite) number(query string, args ...any) int {
	s.t.Helper()
	var n int
	if err := s.db.QueryRow(s.ctx, query, args...).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}
func (s *taskSite) child(title string) string {
	s.t.Helper()
	session, err := s.sessions.Create(s.ctx, "main", title)
	if err != nil {
		s.t.Fatal(err)
	}
	return session.ID
}
func (s *taskSite) awaitTask(id string, ready func(coretask.Task) bool) coretask.Task {
	s.t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for {
		item, err := s.tasks.Get(s.ctx, id)
		if err != nil {
			s.t.Fatal(err)
		}
		if ready(item) {
			return item
		}
		select {
		case <-ticker.C:
		case <-timer.C:
			s.t.Fatalf("task did not transition: %+v", item)
		}
	}
}
func (s *taskSite) plan(sessionID string, input coretask.TaskPlanInput) taskResponse {
	s.t.Helper()
	return s.request("POST", "/api/sessions/"+sessionID+"/task-plans", input, http.StatusCreated)
}

func TestIntegrationPlanClassificationAndOwnership(t *testing.T) {
	s := newTaskSite(t, nil)
	cases := []struct {
		level           string
		steps           []string
		multi, cross    bool
		children, count int
	}{
		{"C0", nil, false, false, 0, 0}, {"C1", []string{"核对", "整理"}, false, false, 0, 0},
		{"C2", []string{"核对", "整理", "交付"}, false, false, 0, 1},
		{"C3", nil, true, false, 1, 1}, {"C4", nil, false, true, 3, 3},
	}
	for _, c := range cases {
		t.Run(c.level, func(t *testing.T) {
			sub := *s
			sub.t = t
			s := &sub
			parent := s.child(c.level)
			base := "/api/sessions/" + parent
			r := s.plan(parent, coretask.TaskPlanInput{RequestText: "整理清单", Steps: c.steps, MultiRound: c.multi, CrossDomain: c.cross})
			if r.Complexity != c.level {
				t.Fatalf("level %s, want %s", r.Complexity, c.level)
			}
			if n := s.number("SELECT count(*) FROM tasks WHERE session_id=?", parent); n != 0 {
				t.Fatalf("premature tasks %d", n)
			}
			if n := s.number("SELECT count(*) FROM sessions WHERE parent_id=?", parent); n != 0 {
				t.Fatalf("premature branches %d", n)
			}
			if s.number("SELECT count(*) FROM events WHERE type='complexity_classified' AND json_extract(payload, '$.session_id')=? AND json_extract(payload, '$.complexity')=?", parent, c.level) != 1 {
				t.Fatal("missing classification audit record")
			}
			if c.count == 0 {
				if r.Plan != nil {
					t.Fatal("simple chat created a plan")
				}
				return
			}
			if r.Plan == nil || r.Plan.Status != "pending" || r.Plan.Attempt != 0 {
				t.Fatalf("pending plan %+v", r.Plan)
			}
			if n := s.number("SELECT count(*) FROM messages WHERE session_id=? AND category='confirmation'", parent); n != 1 {
				t.Fatalf("cards %d", n)
			}
			path := base + "/task-plans/" + r.Plan.ID
			done := s.request("POST", path+"/confirm", nil, 200)
			again := s.request("POST", path+"/confirm", nil, 200)
			if done.Plan.Status != "confirmed" || done.Plan.Attempt != 1 || len(done.Plan.ChildSessionIDs) != c.children || len(done.Tasks) != c.count || len(again.Tasks) != c.count {
				t.Fatalf("wrong confirmed plan %+v / %+v", done, again)
			}
			if s.number("SELECT count(*) FROM events WHERE type='task_confirmed' AND json_extract(payload, '$.session_id')=? AND json_extract(payload, '$.plan_id')=?", parent, r.Plan.ID) != 1 {
				t.Fatal("confirmation audit record missing or duplicated")
			}
			if n := s.number("SELECT count(*) FROM sessions WHERE parent_id=?", parent); n != c.children {
				t.Fatalf("branches after repeated confirm: %d", n)
			}
			if n := s.number("SELECT count(*) FROM tasks WHERE session_id=?", parent); n != c.count-c.children {
				t.Fatalf("tasks visible on parent: %d", n)
			}
			for i, task := range done.Tasks {
				owner := parent
				if c.children > 0 {
					owner = done.Plan.ChildSessionIDs[i]
				}
				detail := s.request("GET", "/api/tasks/"+task.ID+"?sessionId="+owner, nil, 200).Task
				if detail.ID != again.Tasks[i].ID || detail.SessionID != owner || detail.Status != "queued" || detail.Progress != 0 || detail.Attempt != 1 || detail.Title == "" {
					t.Fatalf("detail: %+v", detail)
				}
				if len(s.request("GET", "/api/tasks?sessionId="+owner+"&status=queued", nil, 200).Tasks) != 1 {
					t.Fatal("owner list missing task")
				}
				denied := s.request("GET", "/api/sessions/main/tasks/"+task.ID, nil, 404)
				if denied.Code != "task_not_found" || denied.Error != "任务不存在" {
					t.Fatalf("foreign detail: %+v", denied.Error)
				}
			}
			if c.children > 0 {
				if _, err := s.sessions.Archive(s.ctx, parent); err != nil {
					t.Fatal(err)
				}
				task := done.Tasks[0]
				s.request("GET", "/api/tasks/"+task.ID+"?sessionId="+task.SessionID, nil, 200)
			}
		})
	}
	parent := s.child("拒绝")
	r := s.plan(parent, coretask.TaskPlanInput{RequestText: "协作核对", CrossDomain: true})
	path := "/api/sessions/" + parent + "/task-plans/" + r.Plan.ID
	for i := 0; i < 2; i++ {
		if rejected := s.request("POST", path+"/reject", map[string]string{"reason": "停止"}, 200).Plan; rejected.Status != "rejected" {
			t.Fatal(rejected)
		}
	}
	s.request("POST", path+"/confirm", nil, 409)
	if s.number("SELECT count(*) FROM events WHERE type='task_confirmed' AND json_extract(payload, '$.session_id')=?", parent) != 0 {
		t.Fatal("rejected plan audited as confirmed")
	}
	if n := s.number("SELECT count(*) FROM sessions WHERE parent_id=?", parent); n != 0 {
		t.Fatalf("rejected children %d", n)
	}
	if len(s.request("GET", "/api/sessions/"+parent+"/tasks", nil, 200).Tasks) != 0 {
		t.Fatal("rejected plan started a task")
	}
}

func (s *taskSite) launch(sessionID string) coretask.Task {
	s.t.Helper()
	r := s.plan(sessionID, coretask.TaskPlanInput{RequestText: "核对并交付", Steps: []string{"核对", "分析", "交付"}})
	return s.request("POST", "/api/sessions/"+sessionID+"/task-plans/"+r.Plan.ID+"/confirm", nil, 200).Tasks[0]
}

func TestIntegrationTaskCancelRetryAndNotices(t *testing.T) {
	started := make(chan int, 2)
	s := newTaskSite(t, executionFunc(func(ctx context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		started <- req.Task.Attempt
		if req.Task.Attempt == 1 {
			<-ctx.Done()
			return coretask.ExecutionResult{Report: "被取消的迟到结果"}, nil
		}
		return coretask.ExecutionResult{Report: "核对完成", Steps: 3, Tokens: 12}, nil
	}))
	session := s.child("独立工作")
	task := s.launch(session)
	select {
	case attempt := <-started:
		if attempt != 1 {
			t.Fatal(attempt)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("execution did not start")
	}
	before := s.request("GET", "/api/tasks/"+task.ID+"?sessionId="+session, nil, 200).Task
	if before.Status != "running" || before.ReportMessageID == "" || before.EndMessageID != "" {
		t.Fatalf("running task: %+v", before)
	}
	path := "/api/sessions/" + session + "/tasks/" + task.ID
	cancelled := s.request("POST", path+"/cancel", map[string]string{"scope": "self"}, 200).Task
	again := s.request("POST", path+"/cancel", map[string]string{"scope": "self"}, 200).Task
	if cancelled.Status != "cancelled" || cancelled.UpdatedAt != again.UpdatedAt || cancelled.Attempt != 1 {
		t.Fatalf("cancelled: %+v / %+v", cancelled, again)
	}
	if n := s.number("SELECT count(*) FROM task_steps WHERE task_id=? AND status='running'", task.ID); n != 0 {
		t.Fatalf("cancel left %d running steps", n)
	}
	if n := s.number("SELECT count(*) FROM task_artifacts WHERE task_id=?", task.ID); n != 0 {
		t.Fatal("cancelled execution published artifact")
	}
	retry := s.request("POST", path+"/retry", nil, 200).Task
	if retry.ID != task.ID || retry.Attempt != 2 || retry.Progress != 0 || retry.Status != "queued" {
		t.Fatalf("retry: %+v", retry)
	}
	finished := s.awaitTask(task.ID, func(task coretask.Task) bool { return task.EndMessageID != "" })
	if finished.Status != "done" || finished.Progress != 100 || finished.Attempt != 2 || finished.EndMessageID == before.ReportMessageID || finished.ReportMessageID == before.ReportMessageID {
		t.Fatalf("completed: %+v", finished)
	}
	if s.number("SELECT count(*) FROM task_steps WHERE task_id=? AND status='done'", task.ID) != 3 {
		t.Fatal("not all steps complete")
	}
	if s.number("SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务开始：%'", task.ID) != 2 {
		t.Fatal("expected one start per attempt")
	}
	if s.number("SELECT count(*) FROM messages WHERE id=? AND text LIKE '%产物：无%' AND text NOT LIKE '%report-attempt%'", finished.EndMessageID) != 1 {
		t.Fatal("private debug report surfaced as deliverable")
	}
	if s.number("SELECT count(*) FROM task_artifacts WHERE task_id=? AND delivery_kind='internal'", task.ID) != 1 {
		t.Fatal("missing private execution report")
	}
	if s.number("SELECT count(*) FROM messages WHERE session_id='main'") != 0 {
		t.Fatal("main received a child's messages")
	}
	s.request("POST", path+"/retry", nil, 409)
	done := s.request("POST", path+"/cancel", map[string]string{"scope": "self"}, 200).Task
	if done.Status != "done" || done.UpdatedAt != finished.UpdatedAt {
		t.Fatal("cancel changed completed task")
	}
}

func TestIntegrationTaskResourcePauseAndResume(t *testing.T) {
	requests := make(chan coretask.ExecutionRequest, 2)
	s := newTaskSite(t, executionFunc(func(ctx context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		requests <- req
		if req.MaxSteps == 3 {
			return coretask.ExecutionResult{Budget: true, Steps: 3, Tokens: 499, Summary: "预算用完"}, nil
		}
		return coretask.ExecutionResult{Report: "已完成", Steps: 1, Tokens: 51}, nil
	}))
	session := s.child("预算测试")
	task := s.launch(session)
	paused := s.awaitTask(task.ID, func(task coretask.Task) bool { return task.WaitingReason == "resource" })
	req := <-requests
	if req.MaxTokens != 500 || paused.Status != "running" || paused.Outcome != "budget_exceeded" || paused.EndMessageID != "" {
		t.Fatalf("paused: %+v, req %+v", paused, req)
	}
	if s.number("SELECT count(*) FROM task_artifacts WHERE task_id=?", task.ID) != 0 {
		t.Fatal("pause wrote an artifact")
	}
	path := "/api/sessions/" + session + "/tasks/" + task.ID + "/resume"
	resumed := s.request("POST", path, map[string]string{"reason": "追加预算后继续"}, 200).Task
	if resumed.WaitingReason != "" || resumed.Outcome != "" || resumed.Attempt != 1 {
		t.Fatalf("resume: %+v", resumed)
	}
	finished := s.awaitTask(task.ID, func(task coretask.Task) bool { return task.EndMessageID != "" })
	req = <-requests
	if req.MaxTokens <= 500 || req.MaxSteps <= 3 || finished.Status != "done" || finished.ReportMessageID != paused.ReportMessageID {
		t.Fatalf("resumed request %+v, final %+v", req, finished)
	}
	s.request("POST", path, nil, 409)
	if s.number("SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务开始：%'", task.ID) != 1 || s.number("SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务结束：%'", task.ID) != 1 {
		t.Fatal("notices repeated on resume")
	}
}

func TestIntegrationTaskRestartInterruptsRealWork(t *testing.T) {
	s := newTaskSite(t, executionFunc(func(ctx context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		<-ctx.Done()
		return coretask.ExecutionResult{}, ctx.Err()
	}))
	session := s.child("重启")
	task := s.launch(session)
	running := s.awaitTask(task.ID, func(task coretask.Task) bool { return task.Status == "running" && task.ReportMessageID != "" })
	if err := s.tasks.Stop(s.ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.tasks.Start(s.ctx); err != nil {
		t.Fatal(err)
	}
	interrupted := s.awaitTask(task.ID, func(task coretask.Task) bool { return task.Status == "interrupted" })
	if interrupted.ReportMessageID != running.ReportMessageID || interrupted.EndMessageID != "" || interrupted.Attempt != 1 {
		t.Fatalf("incorrect interruption %+v", interrupted)
	}
	if s.number("SELECT count(*) FROM task_steps WHERE task_id=? AND status='running'", task.ID) != 0 {
		t.Fatal("orphaned step still shown running after restart")
	}
	if s.number("SELECT count(*) FROM messages WHERE task_id=? AND category='progress'", task.ID) != 1 {
		t.Fatal("recovery wrote a spurious notice")
	}
	s.request("POST", "/api/sessions/"+session+"/tasks/"+task.ID+"/retry", nil, 200)
	rerun := s.awaitTask(task.ID, func(task coretask.Task) bool { return task.Status == "running" && task.Attempt == 2 })
	if rerun.ReportMessageID == running.ReportMessageID || rerun.EndMessageID != "" {
		t.Fatalf("retried interruption: %+v", rerun)
	}
}

// The provider asks for one ordinary workspace write per task. Only a successful
// tool result may cause it to report completion after an approval.
type approvalProvider struct{ *llm.Mock }

func (approvalProvider) Stream(ctx context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
	out := make(chan llm.Event, 1)
	defer close(out)
	file := "甲.txt"
	for _, msg := range req.Messages {
		if msg.Role == "user" && strings.Contains(msg.Content, "乙.txt") {
			file = "乙.txt"
		}
		if msg.Role == "tool" && strings.HasPrefix(msg.Content, "OK:") {
			out <- llm.Event{Kind: llm.KindDelta, Delta: "文件写入成功"}
			return out, nil
		}
	}
	args, _ := json.Marshal(map[string]string{"file_path": file, "content": "审批通过后的文件内容"})
	out <- llm.Event{Kind: llm.KindToolCall, ToolCall: &llm.ToolCall{ID: "write", Type: "function", Function: llm.FunctionCall{Name: "write", Arguments: string(args)}}}
	return out, nil
}

func TestIntegrationTaskApprovalsBelongToOneAttempt(t *testing.T) {
	s := newTaskSiteWithProvider(t, nil, approvalProvider{llm.NewMock()})
	id := s.child("待审批工作")
	var pending []coretask.Task
	for _, file := range []string{"甲.txt", "乙.txt"} {
		r := s.plan(id, coretask.TaskPlanInput{RequestText: "写文件 " + file, Title: "写文件 " + file, Steps: []string{"准备", "写入", "检查"}})
		task := s.request("POST", "/api/sessions/"+id+"/task-plans/"+r.Plan.ID+"/confirm", nil, 200).Tasks[0]
		pending = append(pending, s.awaitTask(task.ID, func(task coretask.Task) bool { return task.WaitingReason == "confirmation" }))
	}
	path := func(item coretask.Task) string { return "/api/sessions/" + id + "/tasks/" + item.ID + "/confirmation" }
	req := map[string]string{"decision": "confirm"}
	s.request("POST", path(pending[0]), req, 200)
	final := s.awaitTask(pending[0].ID, func(task coretask.Task) bool { return task.Status == "done" && task.EndMessageID != "" })
	if final.Attempt != 1 {
		t.Fatal("confirmation unexpectedly started a new attempt")
	}
	if s.number("SELECT count(*) FROM approvals WHERE session_id=? AND task_id=? AND task_attempt=1 AND status='approved' AND decision='allow_once' AND dispatch_state='done'", id, pending[0].ID) != 1 {
		t.Fatal("expected exactly one completed approval")
	}
	if s.number("SELECT count(*) FROM approvals WHERE session_id=? AND task_id=? AND task_attempt=1 AND status='pending'", id, pending[1].ID) != 1 || s.number("SELECT count(*) FROM approval_grants WHERE session_id=?", id) != 0 {
		t.Fatal("scope of approval broadened")
	}
	got, err := os.ReadFile(filepath.Join(s.workspace, "甲.txt"))
	if err != nil || string(got) != "审批通过后的文件内容" {
		t.Fatalf("approved file=%q err=%v", got, err)
	}
	detail, err := s.tasks.ConvTaskDetail(s.ctx, id, pending[0].ID, 10, 0)
	if err != nil || len(detail.Deliverables) != 1 || detail.Deliverables[0].Name != "甲.txt" {
		t.Fatalf("delivered task file: %+v %v", detail.Deliverables, err)
	}
	delivered := detail.Deliverables[0]
	if s.number("SELECT count(*) FROM messages WHERE id=? AND text LIKE '%结论：%' AND text LIKE '%产物：甲.txt%' AND text NOT LIKE '%report-attempt%'", final.EndMessageID) != 1 {
		t.Fatal("end notice does not match user deliverable")
	}
	download := httptest.NewRecorder()
	s.mux.ServeHTTP(download, httptest.NewRequest("GET", delivered.DownloadURL, nil))
	if download.Code != 200 || download.Body.String() != "审批通过后的文件内容" {
		t.Fatalf("download: %d %q", download.Code, download.Body.String())
	}
	if _, err := os.Stat(filepath.Join(s.workspace, "乙.txt")); !os.IsNotExist(err) {
		t.Fatal("other file changed")
	}
	s.request("POST", path(pending[0]), req, 409)
	s.request("POST", path(pending[1]), map[string]string{"decision": "cancel"}, 200)
	if s.number("SELECT count(*) FROM approvals WHERE task_id=? AND status='denied'", pending[1].ID) != 1 {
		t.Fatal("user rejection lost")
	}
	if _, err := os.Stat(filepath.Join(s.workspace, "乙.txt")); !os.IsNotExist(err) {
		t.Fatal("rejected file changed")
	}
}

func TestIntegrationTaskBatchConcurrentReplay(t *testing.T) {
	s := newTaskSite(t, nil)
	id := s.child("批量提交")
	type callResult struct {
		reply coretask.BatchCreateResult
		err   error
	}
	results := make(chan callResult, 8)
	start := make(chan struct{})
	for i := 0; i < cap(results); i++ {
		go func() {
			<-start
			reply, err := s.tasks.CreateBatch(s.ctx, id, coretask.BatchCreateInput{ClientMutationID: "new-tasks-1", Tasks: []coretask.BatchTaskInput{{Key: "a", Title: "检查资料"}, {Key: "b", Title: "汇总检查", DependsOn: []string{"a"}}}})
			results <- callResult{reply, err}
		}()
	}
	close(start)
	var first coretask.BatchCreateResult
	original := 0
	for i := 0; i < cap(results); i++ {
		next := <-results
		if next.err != nil {
			t.Fatal(next.err)
		}
		if first.BatchID == "" {
			first = next.reply
		}
		if !next.reply.Idempotent {
			original++
		}
		if next.reply.BatchID != first.BatchID || next.reply.MessageID != first.MessageID || next.reply.Total != 2 || len(next.reply.Tasks) != 2 || next.reply.Tasks[0].ID != first.Tasks[0].ID {
			t.Fatalf("different work for same submission: %+v", next.reply)
		}
	}
	if original != 1 || s.number("SELECT count(*) FROM task_batches WHERE session_id=?", id) != 1 || s.number("SELECT count(*) FROM messages WHERE batch_id=?", first.BatchID) != 1 || s.number("SELECT count(*) FROM tasks WHERE session_id=?", id) != 2 {
		t.Fatal("batch replay created duplicate work")
	}
}

func TestIntegrationTaskDependencyReleaseAndScopedGraph(t *testing.T) {
	allowA, allowB := make(chan struct{}), make(chan struct{})
	entered := make(chan string, 2)
	s := newTaskSite(t, executionFunc(func(ctx context.Context, r coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		var gate chan struct{}
		switch r.Task.Title {
		case "原始数据":
			gate = allowA
		case "核对材料":
			gate = allowB
		}
		if gate != nil {
			entered <- r.Task.ID
			select {
			case <-gate:
			case <-ctx.Done():
				return coretask.ExecutionResult{}, ctx.Err()
			}
		}
		return coretask.ExecutionResult{Summary: "已核对", Steps: 1}, nil
	}))
	id := s.child("多任务")
	batch, err := s.tasks.CreateBatch(s.ctx, id, coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{
		{Key: "a", Title: "原始数据"}, {Key: "b", Title: "核对材料"},
		{Key: "c", Title: "两项都齐", DependsOn: []string{"a", "b"}, JoinMode: "all"},
		{Key: "d", Title: "其中一项", DependsOn: []string{"a", "b"}, JoinMode: "any"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	graph, err := s.tasks.TaskGraph(s.ctx, id, batch.BatchID)
	if err != nil || graph.Total != 4 || len(graph.Edges) != 4 || len(graph.Layers) != 2 {
		t.Fatalf("graph %+v %v", graph, err)
	}
	other, err := s.tasks.TaskGraph(s.ctx, "main", batch.BatchID)
	if err != nil || len(other.Nodes) != 0 {
		t.Fatal("wrong session graph")
	}
	for _, item := range batch.Tasks[2:] {
		if item.WaitingReason != "dependency" {
			t.Fatalf("missing dependency wait %+v", item)
		}
	}
	// Pin the two running roots at their executor gates before paging by updated_at.
	for range 2 {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("dependency roots did not reach their gates")
		}
	}
	firstPage, more, cursor, err := s.tasks.ListConvTasks(s.ctx, id, tasks.ListFilter{BatchID: batch.BatchID, Limit: 2})
	next, more2, _, err2 := s.tasks.ListConvTasks(s.ctx, id, tasks.ListFilter{BatchID: batch.BatchID, Limit: 2, Before: cursor})
	if err != nil || err2 != nil || !more || more2 || len(firstPage) != 2 || len(next) != 2 {
		t.Fatal("invalid task pagination", firstPage, next, more, more2, err, err2)
	}
	seen := map[string]bool{}
	for _, p := range append(firstPage, next...) {
		if seen[p.ID] {
			t.Fatal("repeated page row")
		}
		seen[p.ID] = true
	}
	close(allowA)
	completed := func(x coretask.Task) bool { return x.Status == "done" && x.EndMessageID != "" }
	s.awaitTask(batch.Tasks[3].ID, completed)
	pending, err := s.tasks.Get(s.ctx, batch.Tasks[2].ID)
	if err != nil || pending.WaitingReason != "dependency" || pending.ReportMessageID != "" {
		t.Fatalf("all ran prematurely: %+v %v", pending, err)
	}
	close(allowB)
	s.awaitTask(batch.Tasks[2].ID, completed)
	for _, status := range []string{"running", "done"} {
		items := s.request("GET", "/api/tasks?sessionId="+id+"&status="+status, nil, 200).Tasks
		expected := 0
		if status == "done" {
			expected = 4
		}
		if len(items) != expected {
			t.Fatalf("%s: %d, want %d", status, len(items), expected)
		}
	}
	for _, item := range batch.Tasks {
		if s.number("SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务开始：%'", item.ID) != 1 {
			t.Fatal("duplicate dispatch", item.ID)
		}
	}
}

func TestIntegrationQueuedBatchRestartsWithAnUnobservedDependency(t *testing.T) {
	s := newTaskSite(t, nil)
	id := s.child("重新启动")
	batch, err := s.tasks.CreateBatch(s.ctx, id, coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{
		{Key: "legacy", Title: "旧版本排队任务"}, {Key: "done", Title: "已完成检查"}, {Key: "dependent", Title: "继续汇总", DependsOn: []string{"done"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.tasks.Stop(s.ctx); err != nil {
		t.Fatal(err)
	}
	// Model an upgrade/crash after one prerequisite committed but before its
	// notification was dispatched. Old batch versions persisted runnable rows as pending.
	if err := s.db.Write(s.ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE tasks SET status='pending' WHERE id=?", batch.Tasks[0].ID); err != nil {
			return err
		}
		_, err := tx.Exec("UPDATE tasks SET status='done',progress=100 WHERE id=?", batch.Tasks[1].ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	s.tasks.StartDelay = 0
	s.tasks.SetExecutor(executionFunc(func(context.Context, coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		return coretask.ExecutionResult{Summary: "完成"}, nil
	}))
	if err := s.tasks.Start(s.ctx); err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{0, 2} {
		final := s.awaitTask(batch.Tasks[i].ID, func(item coretask.Task) bool { return item.Status == "done" && item.EndMessageID != "" })
		if final.Attempt != 1 || s.number("SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务开始：%'", final.ID) != 1 {
			t.Fatalf("restart rescheduled twice: %+v", final)
		}
	}
	if s.number("SELECT count(*) FROM messages WHERE task_id=? AND category='progress'", batch.Tasks[1].ID) != 0 {
		t.Fatal("already finished prerequisite re-executed")
	}
}

func TestIntegrationCancelCommitsWithNoticeAndRetryPreservesArtifacts(t *testing.T) {
	s := newTaskSite(t, nil)
	session := s.child("历史任务")
	task := s.launch(session)
	path := "/api/sessions/" + session + "/tasks/" + task.ID
	// Model two files from an already installed older version of the product.
	// Current retry must retain both their public IDs and their classification.
	if err := s.db.Write(s.ctx, func(tx *sql.Tx) error {
		for _, f := range []struct{ id, name, kind string }{
			{"old-delivery", "说明.txt", "user_delivery"}, {"old-report", "诊断.txt", "internal"},
		} {
			if _, err := tx.ExecContext(s.ctx, `INSERT INTO task_artifacts
				(id,task_id,name,rel_path,mime,size,created_at,storage_scope,delivery_kind)
				VALUES (?,?,?,?,'text/plain',4,1,?,?)`, f.id, task.ID, f.name, f.name, coretask.ArtifactStorageLegacy, f.kind); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(s.ctx, `CREATE TRIGGER temporary_notice_error BEFORE INSERT ON messages
			WHEN NEW.text LIKE '任务结束：%' BEGIN SELECT RAISE(ABORT,'notice unavailable'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	input := map[string]string{"scope": "self"}
	s.request("POST", path+"/cancel", input, 500)
	if got := s.request("GET", path, nil, 200).Task; got.Status != "queued" || got.EndMessageID != "" {
		t.Fatalf("cancel persisted without its end notice: %+v", got)
	}
	if err := s.db.Write(s.ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(s.ctx, "DROP TRIGGER temporary_notice_error")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	stop := s.request("POST", path+"/cancel", input, 200).Task
	if stop.Status != "cancelled" || stop.EndMessageID == "" {
		t.Fatalf("repeated cancellation: %+v", stop)
	}
	if s.number("SELECT count(*) FROM messages WHERE id=? AND text LIKE '%说明.txt%' AND text NOT LIKE '%诊断.txt%'", stop.EndMessageID) != 1 {
		t.Fatal("receipt did not honor historical file visibility")
	}
	retry := s.request("POST", path+"/retry", nil, 200).Task
	if retry.Attempt != 2 || retry.ID != task.ID || retry.EndMessageID != "" || retry.Summary != "" || retry.Progress != 0 {
		t.Fatalf("retry: %+v", retry)
	}
	if s.number("SELECT count(*) FROM task_artifacts WHERE task_id=?", task.ID) != 2 || s.number("SELECT count(*) FROM task_artifacts WHERE task_id=? AND id IN ('old-delivery','old-report')", task.ID) != 2 {
		t.Fatal("retry changed historical file IDs")
	}
}

func TestIntegrationWorkflowAndStandaloneTaskNotices(t *testing.T) {
	s := newTaskSiteWithProvider(t, nil, approvalProvider{llm.NewMock()})
	if err := s.chat.Start(s.ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.chat.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	session := s.child("工作流回执")
	standalone := s.plan(session, coretask.TaskPlanInput{RequestText: "写文件 甲.txt", Title: "写文件 甲.txt", Steps: []string{"准备", "提交", "核对"}})
	single := s.request("POST", "/api/sessions/"+session+"/task-plans/"+standalone.Plan.ID+"/confirm", nil, 200).Tasks[0]
	flow, err := s.tasks.CreateWorkflow(s.ctx, coretask.NewWorkflow{SessionID: session, Title: "交付", Tasks: []coretask.NewWorkflowTask{{Key: "produce", Title: "写文件 乙.txt", Payload: "写文件 乙.txt"}}})
	if err != nil || len(flow.Tasks) != 1 {
		t.Fatalf("workflow: %+v %v", flow, err)
	}
	for i, task := range []coretask.Task{single, flow.Tasks[0]} {
		s.awaitTask(task.ID, func(task coretask.Task) bool { return task.WaitingReason == "confirmation" })
		if task.WorkflowID != "" {
			detail, err := s.tasks.ConvTaskDetail(s.ctx, session, task.ID, 5, 0)
			if err != nil || len(detail.Steps) != 3 || detail.Steps[0].Status != "running" || detail.Task.Steps[0].PhaseID != "plan" || detail.Task.Steps[0].Status != "running" {
				t.Fatalf("workflow step/phase while waiting: %+v %+v %v", detail.Steps, detail.Task.Steps, err)
			}
			s.awaitTask(task.ID, func(coretask.Task) bool {
				return s.number("SELECT count(*) FROM workflows WHERE id=? AND status='paused'", flow.ID) == 1
			})
			if _, err := s.tasks.ResumeWorkflow(s.ctx, flow.ID); err != nil {
				t.Fatal(err)
			}
		}
		s.request("POST", "/api/sessions/"+session+"/tasks/"+task.ID+"/confirmation", map[string]string{"decision": "confirm"}, 200)
		final := s.awaitTask(task.ID, func(task coretask.Task) bool { return task.Status == "done" && task.EndMessageID != "" })
		filename := []string{"甲.txt", "乙.txt"}[i]
		if s.number(`SELECT count(*) FROM messages WHERE id=? AND task_id=? AND session_id=? AND workflow_id=?
			AND category='progress' AND role='agent' AND text LIKE ? AND text LIKE '%结论：%'`,
			final.EndMessageID, task.ID, session, task.WorkflowID, "%产物："+filename+"%") != 1 {
			t.Fatalf("incorrect end receipt for %s", filename)
		}
		if s.number("SELECT count(*) FROM messages WHERE id=? AND task_id=? AND text LIKE '任务开始：%'", final.ReportMessageID, task.ID) != 1 {
			t.Fatal("start receipt overwritten")
		}
		if task.WorkflowID != "" {
			s.awaitTask(task.ID, func(coretask.Task) bool {
				return s.number(`SELECT count(*) FROM events WHERE type='task.report' AND json_extract(payload,'$.reportId')=?
					AND json_extract(payload,'$.taskId')=? AND json_extract(payload,'$.status')='done'
					AND json_extract(payload,'$.artifacts[0].name')=? AND json_array_length(payload,'$.artifacts')=1`, final.EndMessageID, task.ID, filename) == 1 &&
					s.number("SELECT count(*) FROM messages WHERE workflow_id=? AND task_id='' AND text LIKE '工作流已完成：%'", task.WorkflowID) == 1
			})
			if s.number("SELECT count(*) FROM messages WHERE workflow_id=? AND task_id=? AND (text LIKE '任务结束：%' OR text LIKE '%下一任务：%工作流已完成%') AND text NOT LIKE '%已暂停%'", flow.ID, task.ID) != 1 {
				t.Fatal("workflow consumer published a second terminal receipt")
			}
		}
	}
}

type threeReadsProvider struct{ *llm.Mock }

func (threeReadsProvider) Stream(ctx context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
	out := make(chan llm.Event, 1)
	defer close(out)
	completed := 0
	for _, msg := range req.Messages {
		if msg.Role == "tool" && strings.Contains(msg.Content, "资料条目") {
			completed++
		}
	}
	if completed == 3 {
		out <- llm.Event{Kind: llm.KindDelta, Delta: "三份资料核对完成"}
		return out, nil
	}
	name := "资料" + strconv.Itoa(completed+1) + ".txt"
	args, _ := json.Marshal(map[string]any{"file_path": name})
	out <- llm.Event{Kind: llm.KindToolCall, ToolCall: &llm.ToolCall{ID: "read-" + strconv.Itoa(completed+1), Type: "function", Function: llm.FunctionCall{Name: "read", Arguments: string(args)}}}
	return out, nil
}

func TestIntegrationBudgetResumeRestoresCompletedToolSteps(t *testing.T) {
	s := newTaskSiteWithProvider(t, nil, threeReadsProvider{llm.NewMock()})
	for i := 1; i <= 3; i++ {
		if err := os.WriteFile(filepath.Join(s.workspace, "资料"+strconv.Itoa(i)+".txt"), []byte("资料条目"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	session := s.child("预算续跑")
	proposal := s.plan(session, coretask.TaskPlanInput{RequestText: "读取三份资料文件", Title: "读取资料文件", Steps: []string{"准备", "阅读", "核对"}})
	task := s.request("POST", "/api/sessions/"+session+"/task-plans/"+proposal.Plan.ID+"/confirm", nil, 200).Tasks[0]
	paused := s.awaitTask(task.ID, func(task coretask.Task) bool { return task.WaitingReason == "resource" })
	countReads := func() int {
		return s.number("SELECT count(*) FROM task_traces WHERE task_id=? AND category='action' AND tool='read'", task.ID)
	}
	if count := countReads(); count != 3 {
		t.Fatalf("read %d files before pause", count)
	}
	if err := s.tasks.Stop(s.ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.tasks.Start(s.ctx); err != nil {
		t.Fatal(err)
	}
	s.request("POST", "/api/sessions/"+session+"/tasks/"+task.ID+"/resume", map[string]string{"reason": "完成汇总"}, 200)
	done := s.awaitTask(task.ID, func(task coretask.Task) bool { return task.Status == "done" && task.EndMessageID != "" })
	if count := countReads(); count != 3 {
		t.Fatalf("read %d files in a three-file job after budget resume", count)
	}
	if done.Summary != "三份资料核对完成" || done.ReportMessageID != paused.ReportMessageID || done.Attempt != 1 {
		t.Fatalf("resumed job: %+v", done)
	}
}

func TestIntegrationTaskApprovalHonorsRemainingBudget(t *testing.T) {
	s := newTaskSiteWithProvider(t, nil, approvalProvider{llm.NewMock()})
	s.tasks.MaxSteps = 1
	session := s.child("审批与预算")
	proposal := s.plan(session, coretask.TaskPlanInput{RequestText: "写文件 甲.txt", Title: "写文件 甲.txt", Steps: []string{"准备", "写入", "核对"}})
	task := s.request("POST", "/api/sessions/"+session+"/task-plans/"+proposal.Plan.ID+"/confirm", nil, 200).Tasks[0]
	s.awaitTask(task.ID, func(task coretask.Task) bool { return task.WaitingReason == "confirmation" })
	path := "/api/sessions/" + session + "/tasks/" + task.ID
	s.request("POST", path+"/confirmation", map[string]string{"decision": "confirm"}, 200)
	paused := s.awaitTask(task.ID, func(task coretask.Task) bool { return task.WaitingReason == "resource" })
	if paused.Outcome != "budget_exceeded" || paused.Attempt != 1 || s.number("SELECT count(*) FROM approvals WHERE task_id=? AND dispatch_state='ready'", task.ID) != 1 {
		t.Fatal("approval consumed another round beyond the allowed budget", paused)
	}
	if _, err := os.Stat(filepath.Join(s.workspace, "甲.txt")); !os.IsNotExist(err) {
		t.Fatal("file dispatched before budget was extended", err)
	}
	s.request("POST", path+"/resume", nil, 200)
	done := s.awaitTask(task.ID, func(task coretask.Task) bool { return task.Status == "done" && task.EndMessageID != "" })
	if done.Attempt != 1 || s.number("SELECT count(*) FROM approvals WHERE task_id=? AND dispatch_state='done'", task.ID) != 1 {
		t.Fatal(done)
	}
}

// Go's test clock advances all goroutines in this isolated fixture, including
// task scheduling. Persisted rows are inspected after each virtual interval.
func TestIntegrationPlanAndTerminalObservationWindows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTaskSiteWithProvider(t, nil, approvalProvider{llm.NewMock()})
		parent := s.child("待确认方案")
		proposal := s.plan(parent, coretask.TaskPlanInput{RequestText: "持续整理这批资料", MultiRound: true})
		if proposal.Plan == nil || proposal.Plan.Attempt != 0 || proposal.Plan.Status != "pending" {
			t.Fatal(proposal.Plan)
		}
		pendingSince := time.Now()
		work := s.child("终态回执")
		results := make([]coretask.Task, 0, 2)
		for _, filename := range []string{"甲.txt", "乙.txt"} {
			p := s.plan(work, coretask.TaskPlanInput{RequestText: "写文件 " + filename, Title: "写文件 " + filename, Steps: []string{"准备", "写入", "核对"}})
			task := s.request("POST", "/api/sessions/"+work+"/task-plans/"+p.Plan.ID+"/confirm", nil, 200).Tasks[0]
			s.awaitTask(task.ID, func(task coretask.Task) bool { return task.WaitingReason == "confirmation" })
			path := "/api/sessions/" + work + "/tasks/" + task.ID
			if filename == "甲.txt" {
				s.request("POST", path+"/confirmation", map[string]string{"decision": "confirm"}, 200)
			} else {
				s.request("POST", path+"/cancel", nil, 200)
			}
			results = append(results, s.awaitTask(task.ID, func(task coretask.Task) bool { return task.EndMessageID != "" }))
		}
		type totals struct{ messages, files int }
		count := func(taskID string) totals {
			return totals{s.number("SELECT count(*) FROM messages WHERE task_id=?", taskID), s.number("SELECT count(*) FROM task_artifacts WHERE task_id=?", taskID)}
		}
		before := []totals{count(results[0].ID), count(results[1].ID)}
		if results[0].Status != "done" || results[1].Status != "cancelled" || before[0].files < 1 || before[1].files != 0 {
			t.Fatal(results, before)
		}
		for _, task := range results {
			if s.number("SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务结束：%'", task.ID) != 1 {
				t.Fatal("missing or repeated end message", task)
			}
		}
		synctest.Wait()
		time.Sleep(30 * time.Second)
		synctest.Wait()
		for i, task := range results {
			if after := count(task.ID); after != before[i] {
				t.Fatalf("late mutation on %s after 30 seconds: %v -> %v", task.ID, before[i], after)
			}
		}
		time.Sleep(time.Until(pendingSince.Add(time.Minute)))
		synctest.Wait()
		if s.number("SELECT count(*) FROM task_plans WHERE id=? AND status='pending' AND attempt=0", proposal.Plan.ID) != 1 ||
			s.number("SELECT count(*) FROM sessions WHERE parent_id=?", parent) != 0 || s.number("SELECT count(*) FROM tasks WHERE session_id=?", parent) != 0 {
			t.Fatal("premature execution of unconfirmed plan")
		}
		confirmed := s.request("POST", "/api/sessions/"+parent+"/task-plans/"+proposal.Plan.ID+"/confirm", nil, 200)
		if len(confirmed.Tasks) != 1 || len(confirmed.Plan.ChildSessionIDs) != 1 || confirmed.Tasks[0].SessionID != confirmed.Plan.ChildSessionIDs[0] {
			t.Fatalf("confirmed after one minute: %+v", confirmed)
		}
	})
}

func TestIntegrationPlanStartsFromChatAndLightRequestsReceiveAnswers(t *testing.T) {
	s := newTaskSiteWithProvider(t, nil, llm.NewMock())
	t.Cleanup(func() {
		if err := s.chat.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	session := s.child("从会话开始")
	waitCount := func(query string, n int) {
		t.Helper()
		until := time.Now().Add(5 * time.Second)
		for time.Now().Before(until) {
			if s.number(query, session) == n {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("did not reach %d: %s", n, query)
	}
	send := func(msg string) {
		t.Helper()
		begin := time.Now()
		s.request("POST", "/api/chat", map[string]string{"text": msg, "sessionId": session}, 202)
		if time.Since(begin) > 5*time.Second {
			t.Fatal("turn creation blocked on asynchronous task")
		}
	}
	for i, msg := range []string{"请写一句欢迎词。", "请按两步处理：1. 提取标题 2. 汇总标题。"} {
		send(msg)
		waitCount("SELECT count(*) FROM messages WHERE session_id=? AND role='agent' AND status='done' AND text<>'' AND internal=0", i+1)
		for _, query := range []string{"SELECT count(*) FROM tasks WHERE session_id=?", "SELECT count(*) FROM sessions WHERE parent_id=?", "SELECT count(*) FROM messages WHERE session_id=? AND category='confirmation'"} {
			if s.number(query, session) != 0 {
				t.Fatalf("lightweight request created work: %s", query)
			}
		}
	}
	send("请按三步完成验收台账：1. 汇总输入凭证 2. 核对明细 3. 生成可供用户下载的 Markdown 台账文件与核对结论。")
	waitCount("SELECT count(*) FROM messages WHERE session_id=? AND category='confirmation'", 1)
	var planID string
	if err := s.db.QueryRow(s.ctx, "SELECT id FROM task_plans WHERE session_id=? AND status='pending' AND complexity='C2'", session).Scan(&planID); err != nil {
		t.Fatal(err)
	}
	if s.number("SELECT count(*) FROM tasks WHERE session_id=?", session) != 0 {
		t.Fatal("executed before user confirmation")
	}
	result := s.request("POST", "/api/sessions/"+session+"/task-plans/"+planID+"/confirm", nil, 200)
	if len(result.Tasks) != 1 || result.Tasks[0].SessionID != session || len(result.Plan.ChildSessionIDs) != 0 {
		t.Fatal(result)
	}
}
