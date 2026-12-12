package tasks

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

type sol30TaskResponse struct {
	OK            bool
	Code          string
	Error         string
	Task          *coretask.Task
	Tasks         []coretask.Task
	Cancelled     []string
	Changed       bool
	DisplayStatus string
	CurrentStatus string
	Steps         []ConvStep
	Traces        []ConvTrace
	TracesHasMore *bool
	Context       *struct {
		Goal         string
		Inputs       []string
		Constraints  []string
		HistoryCount int
	}
	Budget map[string]int
}

func sol30HTTP[T any](t *testing.T, m *Module, method, path, body string, status int) T {
	t.Helper()
	mux := http.NewServeMux()
	m.Register(mux)
	return sol30Response[T](t, mux, httptest.NewRequest(method, path, strings.NewReader(body)), status)
}

func sol30Response[T any](t *testing.T, handler http.Handler, request *http.Request, status int) T {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, request)
	if rec.Code != status {
		t.Fatalf("%s %s = %d, want %d: %s", request.Method, request.URL, rec.Code, status, rec.Body)
	}
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %s %s: %v, body %s", request.Method, request.URL, err, rec.Body)
	}
	return out
}

func TestUnitLegacyTaskListFiltersStatusAndBatchBeforeProjectingChildren(t *testing.T) {
	t.Setenv("SIMO_TASK_EXECUTOR", "worker")
	u := taskUnitFixture(t)
	failed := unitTaskRow("failed-task", coretask.StatusFailed)
	failed.BatchID = "release"
	stopped := unitTaskRow("stopped", coretask.StatusCancelled)
	stopped.BatchID = failed.BatchID
	stopped.ExecutorAgentID = "agent:assigned"
	otherBatch := unitTaskRow("other-batch", coretask.StatusFailed)
	otherBatch.BatchID = "later"
	otherBatch.SessionID = "other"
	done := unitTaskRow("done", coretask.StatusDone)
	done.BatchID = failed.BatchID
	done.SessionID = otherBatch.SessionID
	u.mock.ExpectQuery("FROM tasks ORDER BY created_at ASC, id ASC").WithoutArgs().
		WillReturnRows(taskRows(failed, stopped, otherBatch, done))
	u.mock.ExpectQuery("SELECT parent_id, id FROM sessions").WithArgs(failed.SessionID).
		WillReturnRows(unitRows("parent child",
			[]driver.Value{"owner", "child-a"}, []driver.Value{"owner", "child-b"}))

	got := sol30HTTP[sol30TaskResponse](t, u.Module, "GET", "/api/tasks?status=%20failed&batchId=release%20", "", 200)
	if len(got.Tasks) != 2 || got.Tasks[0].ID != failed.ID || got.Tasks[1].ID != stopped.ID {
		t.Fatalf("filtered tasks = %+v", got.Tasks)
	}
	for _, task := range got.Tasks {
		if task.DisplayStatus != "failed" || task.ChildSessionCount != 2 ||
			!reflect.DeepEqual(task.ChildSessionIDs, []string{"child-a", "child-b"}) {
			t.Errorf("task projection = %+v", task)
		}
	}
	if got.Tasks[0].ExecutorAgentID != "agent:worker" || got.Tasks[1].ExecutorAgentID != stopped.ExecutorAgentID ||
		got.Tasks[1].Status != coretask.StatusCancelled {
		t.Errorf("task identities = %+v", got.Tasks)
	}
	u.quiet(t)
}

func TestUnitLegacyTaskListDistinguishesEmptyAndUnavailable(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		u := taskUnitFixture(t)
		u.mock.ExpectQuery("FROM tasks ORDER BY created_at ASC, id ASC").WithoutArgs().WillReturnRows(taskRows())
		got := sol30HTTP[sol30TaskResponse](t, u.Module, "GET", "/api/tasks", "", 200)
		if got.Tasks == nil || len(got.Tasks) != 0 {
			t.Fatalf("empty list = %+v", got)
		}
		u.quiet(t)
	})
	t.Run("unavailable", func(t *testing.T) {
		u := taskUnitFixture(t)
		u.mock.ExpectQuery("FROM tasks ORDER BY created_at ASC, id ASC").WithoutArgs().WillReturnError(errors.New("backend disconnected"))
		got := sol30HTTP[sol30TaskResponse](t, u.Module, "GET", "/api/tasks", "", 500)
		if got.OK || got.Code != "internal" || got.Error != "读取任务失败" || got.Tasks != nil {
			t.Fatalf("unavailable list = %+v", got)
		}
		u.quiet(t)
	})
}

func sol30ExpectTaskDetail(u *taskUnit, task coretask.Task) {
	u.readTask(task)
	u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(task.ID).
		WillReturnRows(unitRows("id task name mime size created kind scope path"))
}

func TestUnitLegacyTaskDetailReturnsOwnedContextAndOptionalPages(t *testing.T) {
	for _, optionalFailure := range []bool{false, true} {
		name := "with steps and traces"
		if optionalFailure {
			name = "optional data unavailable"
		}
		t.Run(name, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("inspect", coretask.StatusInterrupted)
			task.Goal = "核对库存"
			task.Inputs = []string{"盘点.csv"}
			task.Constraints = []string{"只读"}
			task.BudgetJSON = `{"maxSteps":12,"maxTokens":50,"usedSteps":2,"usedTokens":8}`
			sol30ExpectTaskDetail(u, task)
			u.mock.ExpectQuery("SELECT parent_id, id FROM sessions").WithArgs(task.SessionID).
				WillReturnRows(unitRows("parent child", []driver.Value{"owner", "child"}))
			if optionalFailure {
				u.mock.ExpectQuery("FROM task_steps WHERE task_id").WithArgs(task.ID).
					WillReturnError(errors.New("steps unavailable"))
				u.mock.ExpectQuery("FROM task_traces WHERE task_id").WithArgs(task.ID, defaultTraceLimit+1).
					WillReturnError(errors.New("traces unavailable"))
			} else {
				u.expectSteps(task.ID, []driver.Value{"check", task.ID, 1, "核对", "failed", "已读原始盘点", "中断", 11, 20})
				u.mock.ExpectQuery("FROM task_traces WHERE task_id").WithArgs(task.ID, defaultTraceLimit+1).
					WillReturnRows(unitRows("id task step seq category tool text at",
						[]driver.Value{"last", task.ID, "check", 2, "tool", "read_file", "已读盘点", 15},
						[]driver.Value{"first", task.ID, "check", 1, "tool", "read_file", "开始读取", 12}))
			}

			got := sol30HTTP[sol30TaskResponse](t, u.Module, "GET", "/api/tasks/inspect?sessionId=%20owner%20", "", 200)
			if !got.OK || got.Task == nil || got.Task.ID != task.ID || got.Task.Status != task.Status ||
				got.DisplayStatus != "failed" || got.Task.DisplayStatus != "failed" ||
				!reflect.DeepEqual(got.Task.ChildSessionIDs, []string{"child"}) {
				t.Fatalf("detail = %+v, task = %+v", got, got.Task)
			}
			if got.Context == nil || got.Context.Goal != task.Goal || got.Context.HistoryCount != 0 ||
				!reflect.DeepEqual(got.Context.Inputs, task.Inputs) || !reflect.DeepEqual(got.Context.Constraints, task.Constraints) ||
				!reflect.DeepEqual(got.Budget, map[string]int{"maxSteps": 12, "maxTokens": 50, "usedSteps": 2, "usedTokens": 8}) {
				t.Fatalf("context = %+v, budget = %+v", got.Context, got.Budget)
			}
			if optionalFailure {
				if got.Steps != nil || got.Traces != nil || got.TracesHasMore != nil {
					t.Fatalf("optional pages = %+v", got)
				}
			} else if len(got.Steps) != 1 || got.Steps[0].ID != "check" || got.Steps[0].FailReason != "中断" ||
				len(got.Traces) != 2 || got.Traces[0].ID != "first" || got.Traces[1].ID != "last" ||
				got.TracesHasMore == nil || *got.TracesHasMore {
				t.Fatalf("steps = %+v, traces = %+v, page = %v", got.Steps, got.Traces, got.TracesHasMore)
			}
			u.quiet(t)
		})
	}
}

func TestUnitLegacyTaskScopeRejectsMissingAndForeignOwnersBeforeChanges(t *testing.T) {
	for _, tc := range []struct {
		name, method, suffix, owner string
		wantStatus                  int
		wantCode                    string
	}{
		{"detail requires an owner", "GET", "", "", 400, "task_session_required"},
		{"foreign detail", "GET", "", "elsewhere", 404, "task_not_found"},
		{"foreign cancellation", "POST", "/cancel", "elsewhere", 404, "task_not_found"},
		{"foreign retry", "POST", "/retry", "elsewhere", 404, "task_not_found"},
		{"missing detail", "GET", "", "owner", 404, "task_not_found"},
		{"missing scoped cancellation", "POST", "/cancel", "owner", 404, "task_not_found"},
		{"missing scoped retry", "POST", "/retry", "owner", 404, "task_not_found"},
		{"unavailable scoped retry", "POST", "/retry", "offline", 500, "internal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := taskUnitFixture(t)
			switch tc.owner {
			case "elsewhere":
				if tc.method == http.MethodGet {
					u.readTask(unitTaskRow("target", coretask.StatusRunning))
				} else {
					sol30ExpectTaskDetail(u, unitTaskRow("target", coretask.StatusRunning))
				}
			case "owner":
				u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs("target").WillReturnError(sql.ErrNoRows)
			case "offline":
				u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs("target").WillReturnError(errors.New("offline"))
			}
			path := "/api/tasks/target" + tc.suffix + "?sessionId=" + tc.owner
			got := sol30HTTP[sol30TaskResponse](t, u.Module, tc.method, path, "", tc.wantStatus)
			if got.OK || got.Code != tc.wantCode || got.Task != nil || got.Changed {
				t.Fatalf("rejected request = %+v", got)
			}
			u.quiet(t)
		})
	}
}

func TestUnitLegacyTaskActionsPreserveTerminalTasksAndReportRetryConflict(t *testing.T) {
	t.Run("legacy cancellation of completed task", func(t *testing.T) {
		u := taskUnitFixture(t)
		task := unitTaskRow("work", coretask.StatusDone)
		task.Summary = "保留结果"
		u.readTask(task)
		got := sol30HTTP[sol30TaskResponse](t, u.Module, "POST", "/api/tasks/work/cancel", "", 200)
		if !got.OK || got.Task == nil || got.Task.Status != coretask.StatusDone || got.Task.Summary != task.Summary {
			t.Fatalf("terminal task = %+v", got.Task)
		}
		u.quiet(t)
	})
	for _, scope := range []string{"self", "chain"} {
		t.Run("scoped terminal cancellation "+scope, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("work", coretask.StatusDone)
			task.Summary = "保留结果"
			sol30ExpectTaskDetail(u, task)
			u.readTask(task)
			got := sol30HTTP[sol30TaskResponse](t, u.Module, "POST", "/api/tasks/work/cancel?sessionId=owner&scope="+scope, "", 200)
			if !got.OK || got.Task == nil || got.Task.ID != task.ID || got.Task.DisplayStatus != "done" ||
				got.Changed || len(got.Cancelled) != 0 || got.Task.Summary != task.Summary {
				t.Fatalf("cancellation = %+v, task = %+v", got, got.Task)
			}
			u.quiet(t)
		})
	}
	t.Run("retry of active task", func(t *testing.T) {
		u := taskUnitFixture(t)
		task := unitTaskRow("work", coretask.StatusRunning)
		task.Attempt = 3
		sol30ExpectTaskDetail(u, task)
		u.readTask(task)
		got := sol30HTTP[sol30TaskResponse](t, u.Module, "POST", "/api/tasks/work/retry?sessionId=owner", "", 409)
		if got.OK || got.Code != "task_state_conflict" || got.Task != nil || got.CurrentStatus != coretask.StatusRunning || got.DisplayStatus != "running" {
			t.Fatalf("retry conflict = %+v", got)
		}
		u.quiet(t)
	})
	for _, tc := range []struct {
		path, key string
	}{
		{"/api/tasks/missing/cancel", "not_found"},
		{"/api/tasks/missing/cancel?scope=chain", "task_not_found"},
		{"/api/tasks/missing/retry", "not_found"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			u := taskUnitFixture(t)
			u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs("missing").WillReturnError(sql.ErrNoRows)
			got := sol30HTTP[sol30TaskResponse](t, u.Module, "POST", tc.path, "", 404)
			if got.OK || got.Code != tc.key || got.Task != nil {
				t.Fatalf("missing task = %+v", got)
			}
			u.quiet(t)
		})
	}
}

func TestUnitLegacyTaskRetryReturnsTheNewAttemptAfterTheResetCommits(t *testing.T) {
	u := taskUnitFixture(t)
	u.cancel()
	failed := unitTaskRow("work", coretask.StatusFailed)
	failed.Attempt = 2
	failed.Progress = 70
	failed.FailReason = "旧错误"
	u.readTask(failed)
	u.mock.ExpectBegin()
	u.readTask(failed)
	u.mock.ExpectQuery("SELECT count.*FROM task_steps WHERE task_id=.*status!='pending'").WithArgs(failed.ID).
		WillReturnRows(unitRows("count", []driver.Value{1}))
	u.mock.ExpectExec("UPDATE task_steps SET status='pending'").WithArgs(failed.ID).WillReturnResult(sqlmock.NewResult(0, 1))
	u.expectTaskSave(map[string]driver.Value{
		"id": failed.ID, "status": coretask.StatusQueued, "attempt": 3, "progress": 0, "fail_reason": "",
	}).WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectCommit()
	queued := failed
	queued.Attempt++
	queued.Status, queued.FailReason, queued.Progress = coretask.StatusQueued, "", 0
	u.readTask(queued)

	got := sol30HTTP[sol30TaskResponse](t, u.Module, "POST", "/api/tasks/work/retry", "", 200)
	if !got.OK || got.Task == nil || got.Task.ID != failed.ID || got.Task.Status != coretask.StatusQueued ||
		got.Task.Attempt != 3 || got.Task.Progress != 0 || got.Task.FailReason != "" {
		t.Fatalf("retry = %+v, task = %+v", got, got.Task)
	}
	events := u.recorded.items
	if len(events) != 2 || events[0].kind != eventlog.TypeTaskUpdated || events[0].payload["attempt"] != 3 ||
		events[1].kind != eventlog.TypeTaskProgress || events[1].payload["taskId"] != failed.ID || events[1].payload["progress"] != 0 {
		t.Fatalf("retry events = %+v", events)
	}
}

func TestUnitTaskDetailDoesNotDistinguishForeignAndMissingTasks(t *testing.T) {
	for _, path := range []string{"/api/tasks/target?sessionId=elsewhere", "/api/sessions/elsewhere/tasks/target"} {
		for _, tc := range []struct {
			name, accept string
			structured   bool
		}{
			{"legacy default", "", false},
			{"preferred structured", taskDetailMediaType + "; charset=utf-8, application/json;q=0.5", true},
			{"unacceptable structured", taskDetailMediaType + ";q=0, application/json", false},
			{"preferred legacy", taskDetailMediaType + ";q=0.4, application/json", false},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				var missingBody string
				for _, state := range []string{"missing", "other owner", "database unavailable"} {
					u := taskUnitFixture(t)
					switch state {
					case "missing":
						u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs("target").WillReturnError(sql.ErrNoRows)
					case "other owner":
						task := unitTaskRow("target", coretask.StatusRunning)
						task.Title = "外部会话秘密标题"
						u.readTask(task)
					case "database unavailable":
						u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs("target").WillReturnError(errors.New("private database detail"))
					}
					mux := http.NewServeMux()
					u.Module.Register(mux)
					req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
					req.Header.Set("Accept", tc.accept)
					got := httptest.NewRecorder()
					mux.ServeHTTP(got, req)
					body := got.Body.String()
					if got.Header().Get("Vary") != "Accept" || strings.Contains(body, "秘密标题") || strings.Contains(body, "private database detail") {
						t.Fatalf("scope or negotiation leaked: %d %v %s", got.Code, got.Header(), body)
					}
					if state == "database unavailable" {
						if got.Code != 500 || strings.Contains(body, "task_not_found") {
							t.Fatalf("failure disguised as missing task: %d %s", got.Code, body)
						}
						continue
					}
					if got.Code != 404 || !strings.Contains(body, `"code":"task_not_found"`) {
						t.Fatalf("unexpected unavailable task receipt: %d %s", got.Code, body)
					}
					if tc.structured {
						if !strings.HasPrefix(got.Header().Get("Content-Type"), taskDetailMediaType) || !strings.Contains(body, `"message":"任务不存在"`) {
							t.Fatalf("structured receipt missing: %v %s", got.Header(), body)
						}
					} else if !strings.Contains(body, `"error":"任务不存在"`) {
						t.Fatalf("legacy string changed: %s", body)
					}
					if state == "missing" {
						missingBody = body
					} else if body != missingBody {
						t.Fatalf("different receipts disclosed existence: %q versus %q", missingBody, body)
					}
				}
			})
		}
	}
}
