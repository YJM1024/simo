package tasks

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coresession "simo/internal/core/session"
	coretask "simo/internal/core/task"
)

type sol30ConvPage struct {
	OK         bool
	Code       string
	Tasks      []coretask.Task
	Counts     map[string]int
	Total      int
	HasMore    bool
	NextBefore string
}

func TestUnitSessionTaskRoutesKeepCursorIndependentOfTotals(t *testing.T) {
	const filters = "mode=plan&status=pending,failed&batchId=batch-000000000000abcd&before=60:old&limit=1"
	for _, path := range []string{"/api/sessions/owner/tasks?" + filters, "/api/tasks?sessionId=owner&" + filters} {
		t.Run(path, func(t *testing.T) {
			u := taskUnitFixture(t)
			u.SetSessions(planReadScope{})
			first := unitTaskRow("current", coretask.StatusInterrupted)
			first.UpdatedAt = 50
			later := unitTaskRow("older", coretask.StatusQueued)
			later.UpdatedAt = 40
			args := []driver.Value{
				"owner", "pending", "queued", "blocked", "failed", "cancelled", "interrupted", "plan", "batch-000000000000abcd",
			}
			pageArgs := append(append([]driver.Value(nil), args...), 60, 60, "old", 2)
			u.mock.ExpectQuery("FROM tasks WHERE session_id = .*AND status IN .*AND mode = .*AND batch_id = .*AND .*updated_at").
				WithArgs(pageArgs...).WillReturnRows(taskRows(first, later))
			u.mock.ExpectQuery("SELECT parent_id, id FROM sessions").WithArgs("owner").WillReturnRows(unitRows("parent child"))
			u.mock.ExpectQuery("SELECT status, COUNT").WithArgs("owner").WillReturnRows(unitRows("status count",
				[]driver.Value{"interrupted", 2}, []driver.Value{"queued", 1}, []driver.Value{"done", 4}))
			u.mock.ExpectQuery("SELECT COUNT.*FROM tasks WHERE session_id = .*AND status IN").WithArgs(args...).
				WillReturnRows(unitRows("count", []driver.Value{3}))

			got := sol30HTTP[sol30ConvPage](t, u.Module, "GET", path, "", 200)
			if !got.OK || !got.HasMore || got.NextBefore != "50:current" || got.Total != 3 ||
				len(got.Tasks) != 1 || got.Tasks[0].ID != first.ID || got.Tasks[0].DisplayStatus != "failed" ||
				!reflect.DeepEqual(got.Counts, map[string]int{"all": 7, "pending": 1, "running": 0, "failed": 2, "done": 4}) {
				t.Fatalf("task page = %+v", got)
			}
			u.quiet(t)
		})
	}
}

func TestUnitSessionTaskPageRejectsIncompleteAggregates(t *testing.T) {
	for _, stage := range []string{"page", "session counts", "filtered total"} {
		t.Run(stage, func(t *testing.T) {
			u := taskUnitFixture(t)
			lost := errors.New("query failed")
			page := u.mock.ExpectQuery("FROM tasks WHERE session_id = .*LIMIT").WithArgs("owner", defaultListLimit+1)
			if stage == "page" {
				page.WillReturnError(lost)
			} else {
				page.WillReturnRows(taskRows())
				counts := u.mock.ExpectQuery("SELECT status, COUNT").WithArgs("owner")
				if stage == "session counts" {
					counts.WillReturnError(lost)
				} else {
					counts.WillReturnRows(unitRows("status count"))
					u.mock.ExpectQuery("SELECT COUNT.*FROM tasks WHERE session_id").WithArgs("owner").WillReturnError(lost)
				}
			}
			got := sol30HTTP[sol30ConvPage](t, u.Module, "GET", "/api/sessions/owner/tasks", "", 500)
			if got.OK || got.Code != "internal" || got.Tasks != nil || got.Counts != nil {
				t.Fatalf("incomplete response = %+v", got)
			}
			u.quiet(t)
		})
	}
}

func TestUnitSessionTaskBatchHTTPReplayReturnsTheOriginalReceipt(t *testing.T) {
	u := taskUnitFixture(t)
	u.SetSessions(planReadScope{})
	u.mock.ExpectBegin()
	u.mock.ExpectQuery("SELECT id,message_id FROM task_batches").WithArgs("owner", "same-request").
		WillReturnRows(unitRows("id msg", []driver.Value{"batch-original", "message-original"}))
	u.mock.ExpectCommit()
	task := unitTaskRow("work", coretask.StatusDone)
	task.BatchID = "batch-original"
	u.mock.ExpectQuery("FROM tasks WHERE batch_id").WithArgs(task.BatchID).WillReturnRows(taskRows(task))
	u.mock.ExpectQuery("SELECT status, COUNT").WithArgs("owner").
		WillReturnRows(unitRows("status count", []driver.Value{"done", 3}, []driver.Value{"running", 1}))

	got := sol30HTTP[struct {
		OK bool
		BatchCreateResult
	}](t, u.Module, "POST", "/api/sessions/owner/tasks", `{"title":"重发请求","clientMutationId":"same-request"}`, 201)
	if !got.OK || !got.Idempotent || got.BatchID != task.BatchID || got.MessageID != "message-original" ||
		len(got.Tasks) != 1 || got.Tasks[0].ID != task.ID || got.Total != 1 || got.Counts["all"] != 4 {
		t.Fatalf("replayed batch = %+v", got)
	}
	u.quiet(t)
}

func TestUnitSessionTaskDetailHTTPBoundsTracePageAndReturnsDeliverables(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("work", coretask.StatusRunning)
	task.Goal = "核对清单"
	task.BudgetJSON = `{"maxSteps":7,"maxTokens":100}`
	u.readTask(task)
	u.mock.ExpectQuery("SELECT parent_id, id FROM sessions").WithArgs("owner").WillReturnRows(unitRows("parent child"))
	u.expectSteps(task.ID, []driver.Value{"active", task.ID, 1, "核对", "running", "", "", 14, 0})
	u.mock.ExpectQuery("FROM task_traces WHERE task_id = .*AND seq < .*LIMIT").
		WithArgs(task.ID, 10, 2).WillReturnRows(unitRows("id task step seq category tool text at",
		[]driver.Value{"trace-9", task.ID, "active", 9, "action", "read_file", "已读", 16},
		[]driver.Value{"trace-8", task.ID, "active", 8, "observe", "", "记录", 15}))
	u.mock.ExpectQuery("FROM task_artifacts a WHERE task_id = . AND delivery_kind = 'user_delivery'").WithArgs(task.ID).
		WillReturnRows(unitRows("id task name mime size created", []driver.Value{"f", task.ID, "月结.csv", "text/csv", 64, 17}))

	got := sol30HTTP[struct {
		OK bool
		ConvDetail
	}](t, u.Module, "GET", "/api/sessions/owner/tasks/work?traceBefore=10&traceLimit=1", "", 200)
	if !got.OK || got.Task.ID != task.ID || got.Task.DisplayStatus != "running" || got.CurrentStepID != "active" ||
		len(got.Steps) != 1 || got.Steps[0].ID != "active" || len(got.Traces) != 1 || got.Traces[0].Seq != 9 ||
		!got.TracesHasMore || len(got.Deliverables) != 1 || got.Deliverables[0].TypeBadge != "sheet" ||
		got.Deliverables[0].PreviewURL != "/api/artifacts/f/content" || got.Context["goal"] != task.Goal ||
		got.Budget["maxSteps"] != float64(7) {
		t.Fatalf("session detail = %+v", got)
	}
	u.quiet(t)
}

func sol30ExpectConvActionDetail(u *taskUnit, task coretask.Task) {
	u.readTask(task)
	u.mock.ExpectQuery("SELECT parent_id, id FROM sessions").WithArgs(task.SessionID).WillReturnRows(unitRows("parent child"))
	u.expectSteps(task.ID)
	u.mock.ExpectQuery("FROM task_traces WHERE task_id").WithArgs(task.ID, 2).
		WillReturnRows(unitRows("id task step seq category tool text at"))
	u.mock.ExpectQuery("FROM task_artifacts a WHERE task_id = . AND delivery_kind = 'user_delivery'").WithArgs(task.ID).
		WillReturnRows(unitRows("id task name mime size created"))
}

func TestUnitSessionTaskCancelReturnsEmptyListForTerminalTask(t *testing.T) {
	u := taskUnitFixture(t)
	done := unitTaskRow("work", coretask.StatusDone)
	sol30ExpectConvActionDetail(u, done)
	u.readTask(done)
	got := sol30HTTP[sol30TaskResponse](t, u.Module, "POST", "/api/sessions/owner/tasks/work/cancel", "", 200)
	if !got.OK || got.Changed || got.Cancelled == nil || len(got.Cancelled) != 0 ||
		got.Task == nil || got.Task.ID != done.ID || got.Task.Status != coretask.StatusDone {
		t.Fatalf("terminal cancellation = %+v", got)
	}
	u.quiet(t)
}

func TestUnitSessionTaskCancelRejectsUnsupportedScope(t *testing.T) {
	u := taskUnitFixture(t)
	sol30ExpectConvActionDetail(u, unitTaskRow("work", coretask.StatusRunning))
	got := sol30HTTP[sol30TaskResponse](t, u.Module, "POST", "/api/sessions/owner/tasks/work/cancel?scope=other", "", 400)
	if got.OK || got.Code != "invalid_argument" || got.Changed || got.Task != nil {
		t.Fatalf("invalid scope = %+v", got)
	}
	u.quiet(t)
}

func TestUnitSessionTaskRetryReturnsAttemptAndResetStepCount(t *testing.T) {
	u := taskUnitFixture(t)
	u.cancel()
	task := unitTaskRow("work", coretask.StatusCancelled)
	task.Attempt = 3
	sol30ExpectConvActionDetail(u, task)
	u.readTask(task)
	u.mock.ExpectBegin()
	u.readTask(task)
	u.mock.ExpectQuery("SELECT count.*FROM task_steps WHERE task_id=.*status!='pending'").WithArgs(task.ID).
		WillReturnRows(unitRows("count", []driver.Value{2}))
	u.mock.ExpectExec("UPDATE task_steps SET status='pending'").WithArgs(task.ID).WillReturnResult(sqlmock.NewResult(0, 3))
	u.expectTaskSave(map[string]driver.Value{"id": task.ID, "status": "queued", "attempt": 4, "progress": 0}).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectCommit()
	u.mock.ExpectQuery("SELECT task_id FROM task_deps WHERE dep_id").WithArgs(task.ID).WillReturnRows(unitRows("id"))

	got := sol30HTTP[struct {
		sol30TaskResponse
		Attempt, ResetStepCount int
	}](t, u.Module, "POST", "/api/sessions/owner/tasks/work/retry", "", 200)
	if !got.OK || got.Attempt != 4 || got.ResetStepCount != 2 || got.Task == nil ||
		got.Task.ID != task.ID || got.Task.Attempt != 4 || got.Task.Status != coretask.StatusQueued ||
		got.Task.DisplayStatus != "pending" || got.Task.StateReason == "" {
		t.Fatalf("retry response = %+v, task = %+v", got, got.Task)
	}
}

func TestUnitSessionTaskConfirmationUsesRequestPeerForToolDecision(t *testing.T) {
	for _, tc := range []struct {
		peer  string
		local bool
	}{
		{"127.0.0.1:8000", true},
		{"192.0.2.31:8000", false},
	} {
		t.Run(tc.peer, func(t *testing.T) {
			u := taskUnitFixture(t)
			u.cancel()
			approval := &taskApprovalProbe{allowed: tc.local}
			u.SetExecutor(approval)
			task := unitTaskRow("work", coretask.StatusRunning)
			task.WaitingReason, task.TriggerCount = WaitingConfirmation, 2
			sol30ExpectConvActionDetail(u, task)
			u.readTask(task)
			u.expectSteps(task.ID, []driver.Value{"current", task.ID, 1, "确认内容", "running", "", "", 1, 0})
			u.mock.ExpectBegin()
			u.mock.ExpectQuery("SELECT waiting_reason, status, attempt").WithArgs(task.ID).
				WillReturnRows(unitRows("wait status attempt", []driver.Value{WaitingConfirmation, coretask.StatusRunning, task.Attempt}))
			status := 200
			if tc.local {
				u.expectTaskSave(map[string]driver.Value{"id": task.ID, "waiting_reason": "", "trigger_count": 2}).
					WillReturnResult(sqlmock.NewResult(0, 1))
				u.mock.ExpectCommit()
			} else {
				u.mock.ExpectRollback()
				status = 403
			}
			request := httptest.NewRequest("POST", "/api/sessions/owner/tasks/work/confirmation", strings.NewReader(`{"decision":"confirm"}`))
			request.RemoteAddr = tc.peer
			mux := http.NewServeMux()
			u.Register(mux)
			got := sol30Response[struct {
				sol30TaskResponse
				StepID, Decision string
			}](t, mux, request, status)
			if approval.called != 1 || approval.local != tc.local || !approval.confirm ||
				approval.task.ID != task.ID || approval.task.Attempt != task.Attempt {
				t.Fatalf("approval call = %+v", approval)
			}
			if tc.local {
				if !got.OK || got.Task == nil || got.Task.WaitingReason != "" || got.Task.TriggerCount != 2 ||
					got.StepID != "current" || got.Decision != "confirm" || got.Task.DisplayStatus != "running" {
					t.Fatalf("confirmation = %+v", got)
				}
			} else {
				if got.OK || got.Code != "local_approval_required" || got.Task != nil || got.StepID != "" {
					t.Fatalf("rejected confirmation = %+v", got)
				}
				u.quiet(t)
			}
		})
	}
}

func TestUnitSessionTaskResumeAcceptsEmptyBodyAndReturnsCurrentStep(t *testing.T) {
	u := taskUnitFixture(t)
	u.cancel()
	u.MaxSteps, u.MaxTokens = 8, 12000
	task := unitTaskRow("work", coretask.StatusRunning)
	task.WaitingReason, task.TriggerCount = WaitingResource, 3
	task.BudgetJSON = `{"maxSteps":8,"maxTokens":12000,"usedSteps":8,"usedTokens":98}`
	sol30ExpectConvActionDetail(u, task)
	u.mock.ExpectBegin()
	u.readTask(task)
	u.mock.ExpectQuery("SELECT id FROM task_steps WHERE task_id").WithArgs(task.ID).
		WillReturnRows(unitRows("id", []driver.Value{"current"}))
	u.mock.ExpectExec("UPDATE task_steps SET status='running'").WithArgs(sqlmock.AnyArg(), task.ID, "current").
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.expectTaskSave(map[string]driver.Value{"id": task.ID, "waiting_reason": "", "attempt": 1, "trigger_count": 4,
		"budget_json": `{"maxSteps":16,"maxTokens":24000,"usedSteps":0,"usedTokens":0}`}).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectCommit()
	got := sol30HTTP[struct {
		sol30TaskResponse
		ResumedStepID string
	}](t, u.Module, "POST", "/api/sessions/owner/tasks/work/resume", "", 200)
	if !got.OK || got.ResumedStepID != "current" || got.Task == nil || got.Task.WaitingReason != "" ||
		got.Task.TriggerCount != 4 || got.Task.DisplayStatus != "running" {
		t.Fatalf("resumed result = %+v", got)
	}
	events := u.recorded.items
	if len(events) != 1 || events[0].kind != eventlog.TypeTaskUpdated || events[0].payload["waitingReason"] != "" {
		t.Fatalf("resume events = %+v", events)
	}
}

func TestUnitSessionTaskHTTPRequiresKnownSessionBeforeEndpointWork(t *testing.T) {
	for _, tc := range []struct{ method, path string }{
		{"POST", "/tasks"}, {"GET", "/tasks"}, {"GET", "/tasks/work"},
		{"POST", "/tasks/work/cancel"}, {"POST", "/tasks/work/retry"},
		{"POST", "/tasks/work/confirmation"}, {"POST", "/tasks/work/resume"},
		{"GET", "/tasks/graph"}, {"GET", "/deliverables"},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			u := taskUnitFixture(t)
			u.SetSessions(detailSessionScope{err: coresession.ErrNotFound})
			got := sol30HTTP[sol30TaskResponse](t, u.Module, tc.method, "/api/sessions/unknown"+tc.path, "{", 404)
			if got.OK || got.Code != "task_not_found" || got.Error != "会话不存在" || got.Task != nil {
				t.Fatalf("unknown session = %+v", got)
			}
			u.quiet(t)
		})
	}
}

type detailSessionScope struct {
	coresession.Service
	err error
}

func (s detailSessionScope) Get(context.Context, string) (coresession.Session, error) {
	return coresession.Session{}, s.err
}

func TestUnitTaskDetailSessionStoreFailureIsNotTaskNotFound(t *testing.T) {
	u := taskUnitFixture(t)
	u.SetSessions(detailSessionScope{err: errors.New("private session database failure")})
	got := sol30HTTP[sol30TaskResponse](t, u.Module, "GET", "/api/sessions/owner/tasks/work", "", 500)
	if got.OK || got.Code != "internal" || got.Error != "任务操作失败" || got.Task != nil {
		t.Fatalf("session store error disguised as a task miss: %+v", got)
	}
}

func TestUnitSessionTaskGraphHTTPReturnsLayersAndStableEmptyCollections(t *testing.T) {
	for _, empty := range []bool{false, true} {
		t.Run(map[bool]string{false: "linked tasks", true: "empty session"}[empty], func(t *testing.T) {
			u := taskUnitFixture(t)
			batch := "batch-000000000000abcd"
			query := u.mock.ExpectQuery("FROM tasks WHERE session_id = . AND batch_id").WithArgs("owner", batch)
			if empty {
				query.WillReturnRows(taskRows())
			} else {
				source := unitTaskRow("source", coretask.StatusDone)
				target := unitTaskRow("target", coretask.StatusPending)
				query.WillReturnRows(taskRows(source, target))
				u.mock.ExpectQuery("SELECT dep_id, join_mode").WithArgs(source.ID).WillReturnRows(unitRows("dep mode"))
				u.mock.ExpectQuery("SELECT dep_id, join_mode").WithArgs(target.ID).
					WillReturnRows(unitRows("dep mode", []driver.Value{source.ID, "all"}, []driver.Value{"external", "all"}))
			}
			got := sol30HTTP[struct {
				OK bool
				ConvGraph
			}](t, u.Module, "GET", "/api/sessions/owner/tasks/graph?batchId=%20"+batch, "", 200)
			if !got.OK || got.Nodes == nil || got.Edges == nil || got.Layers == nil {
				t.Fatalf("graph = %+v", got)
			}
			if empty {
				if got.Total != 0 || len(got.Nodes) != 0 || len(got.Edges) != 0 || len(got.Layers) != 0 {
					t.Fatalf("empty graph = %+v", got)
				}
			} else if got.Total != 2 || len(got.Nodes) != 2 || got.Nodes[1].ID != "target" || got.Nodes[1].Layer != 1 ||
				!reflect.DeepEqual(got.Edges, []GraphEdge{{From: "source", To: "target", JoinMode: "all", Style: "solid"}}) ||
				!reflect.DeepEqual(got.Layers, []GraphLayer{{Index: 0, NodeIDs: []string{"source"}}, {Index: 1, NodeIDs: []string{"target"}}}) {
				t.Fatalf("linked graph = %+v", got)
			}
			u.quiet(t)
		})
	}
}

func TestUnitSessionTaskGraphAndDeliverablesHTTPTranslateErrors(t *testing.T) {
	for _, tc := range []struct {
		path, code string
		status     int
	}{
		{"/tasks/graph?batchId=invalid", "invalid_argument", 400},
		{"/deliverables?limit=101", "invalid_task_limit", 400},
		{"/deliverables?taskId=work", "internal", 500},
	} {
		t.Run(tc.path, func(t *testing.T) {
			u := taskUnitFixture(t)
			if tc.status == 500 {
				u.mock.ExpectQuery("LEFT JOIN task_artifacts .*WHERE t.session_id = .*AND t.id").
					WithArgs("owner", "work").WillReturnError(sql.ErrConnDone)
			}
			got := sol30HTTP[sol30TaskResponse](t, u.Module, "GET", "/api/sessions/owner"+tc.path, "", tc.status)
			if got.OK || got.Code != tc.code || got.Error == "" {
				t.Fatalf("error = %+v", got)
			}
			u.quiet(t)
		})
	}
}

func TestUnitSessionDeliverablesHTTPReturnsGroupLimitAndOverallFileCount(t *testing.T) {
	u := taskUnitFixture(t)
	u.mock.ExpectQuery("LEFT JOIN task_artifacts .*WHERE t.session_id = ").WithArgs("owner").
		WillReturnRows(unitRows("id name mime size created task title status",
			[]driver.Value{"one", "月报.pdf", "application/pdf", 20, 1, "current", "月报", "done"},
			[]driver.Value{"two", "盘点.csv", "text/csv", 30, 2, "older", "盘点", "done"}))
	got := sol30HTTP[struct {
		OK bool
		DeliverablesResult
	}](t, u.Module, "GET", "/api/sessions/owner/deliverables?limit=1", "", 200)
	if !got.OK || got.Total != 2 || got.FileCount != 2 || !got.HasMore || len(got.Groups) != 1 ||
		got.Groups[0].TaskID != "current" || got.Groups[0].Count != 1 || len(got.Groups[0].Files) != 1 ||
		got.Groups[0].Files[0].DownloadURL != "/api/artifacts/one/content?download=1" {
		t.Fatalf("deliverables page = %+v", got)
	}
	u.quiet(t)
}

func TestUnitSessionTaskActionConflictsExposeCurrentStateBeforeApplyingChanges(t *testing.T) {
	for _, tc := range []struct {
		operation, waiting, body string
	}{
		{"retry", "", ""},
		{"confirmation", WaitingResource, `{"decision":"confirm"}`},
		{"resume", WaitingConfirmation, `{"reason":"继续"}`},
	} {
		t.Run(tc.operation, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("work", coretask.StatusRunning)
			task.WaitingReason = tc.waiting
			sol30ExpectConvActionDetail(u, task)
			if tc.operation == "resume" {
				u.mock.ExpectBegin()
			}
			u.readTask(task)
			if tc.operation == "resume" {
				u.mock.ExpectRollback()
			}
			got := sol30HTTP[sol30TaskResponse](t, u.Module, "POST", "/api/sessions/owner/tasks/work/"+tc.operation, tc.body, 409)
			if got.OK || got.Code != "task_state_conflict" || got.CurrentStatus != task.Status ||
				got.DisplayStatus != "running" || got.Task != nil {
				t.Fatalf("conflict = %+v", got)
			}
			u.quiet(t)
		})
	}
}

func TestUnitBlankTaskSessionIsRejectedBeforeCheckingTheSessionService(t *testing.T) {
	u := taskUnitFixture(t)
	sessions := &sol30ArtifactSessions{}
	u.SetSessions(sessions)
	got := sol30HTTP[sol30TaskResponse](t, u.Module, "GET", "/api/sessions/%20/tasks", "", 404)
	if got.OK || got.Code != "task_not_found" || got.Error != "会话不存在" || len(sessions.lookups) != 0 {
		t.Fatalf("blank session = %+v, lookups = %v", got, sessions.lookups)
	}
	u.quiet(t)
}
