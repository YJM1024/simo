package tasks

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"github.com/DATA-DOG/go-sqlmock"
	"net/http"
	"net/http/httptest"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"strings"
	"testing"
)

func TestUnitTaskAPIRejectsInvalidPagingAndOtherOwnersWithoutApplyingActions(t *testing.T) {
	for _, tc := range []struct {
		method, path, body string
		code               int
		key                string
	}{
		{"GET", "/api/sessions/owner/tasks?limit=0", "", 400, "invalid_task_limit"},
		{"GET", "/api/sessions/owner/tasks?limit=a", "", 400, "invalid_task_limit"},
		{"GET", "/api/sessions/owner/tasks?status=bad", "", 400, "invalid_task_status"},
		{"GET", "/api/sessions/owner/tasks/team?traceLimit=501", "", 400, "invalid_task_limit"},
		{"GET", "/api/sessions/owner/tasks/team?traceBefore=-3", "", 400, "invalid_task_limit"},
		{"GET", "/api/sessions/owner/deliverables?limit=abc", "", 400, "invalid_task_limit"},
		{"POST", "/api/sessions/owner/tasks", "{", 400, "invalid_task_mode"},
		{"POST", "/api/sessions/owner/tasks", `{"title":"我","mode":"any"}`, 400, "invalid_task_mode"},
		{"GET", "/api/sessions/other/tasks/team", "", 404, "task_not_found"},
		{"POST", "/api/sessions/other/tasks/team/cancel", "", 404, "task_not_found"},
		{"POST", "/api/sessions/other/tasks/team/retry", "", 404, "task_not_found"},
		{"POST", "/api/sessions/other/tasks/team/confirmation", `{"decision":"confirm"}`, 404, "task_not_found"},
		{"POST", "/api/sessions/other/tasks/team/resume", "", 404, "task_not_found"},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			u := taskUnitFixture(t)
			mux := http.NewServeMux()
			u.registerConvHTTP(mux)
			if strings.Contains(tc.path, "/other/") {
				u.readTask(unitTaskRow("team", "running"))
			}
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
			var result struct {
				OK   bool
				Code string
				Task *coretask.Task
			}
			if err := json.Unmarshal(rr.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if rr.Code != tc.code || result.Code != tc.key || result.OK || result.Task != nil {
				t.Fatal(rr.Code, rr.Body.String())
			}
			u.quiet(t)
		})
	}
}

func TestUnitTaskActionsRequireValidBodyBeforeUnpausing(t *testing.T) {
	for _, op := range []string{"resume", "confirmation"} {
		t.Run(op, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("held", "running")
			task.WaitingReason = WaitingResource
			u.readTask(task)
			u.mock.ExpectQuery("SELECT parent_id, id FROM sessions").WithArgs(task.SessionID).WillReturnRows(unitRows("parent child"))
			u.expectSteps(task.ID)
			u.mock.ExpectQuery("FROM task_traces WHERE task_id").WithArgs(task.ID, 2).WillReturnRows(unitRows("id task step seq category tool text at"))
			u.mock.ExpectQuery("FROM task_artifacts").WithArgs(task.ID).WillReturnRows(unitRows("id task name mime size created"))
			mux := http.NewServeMux()
			u.registerConvHTTP(mux)
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, httptest.NewRequest("POST", "/api/sessions/owner/tasks/held/"+op, strings.NewReader(`{"reason":`)))
			if rr.Code != 400 || !strings.Contains(rr.Body.String(), "请求体不是合法 JSON") {
				t.Fatal(rr.Code, rr.Body.String())
			}
			u.quiet(t)
		})
	}
}

func TestUnitDeadlineRemindersRequireACommittedClaimForTheSameAttempt(t *testing.T) {
	for _, scenario := range []string{"due", "already announced", "finished meanwhile", "claim failure", "commit failure", "read failure"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("deadline", "running")
			task.DeadlineAt = 15
			task.Attempt = 2
			fail := errors.New("write unavailable")
			read := u.mock.ExpectQuery("deadline_at > 0 AND deadline_reminded_at = 0 AND deadline_at <= . AND status NOT IN").WithArgs(sqlmock.AnyArg())
			if scenario == "read failure" {
				read.WillReturnError(fail)
			} else {
				read.WillReturnRows(taskRows(task))
				u.mock.ExpectBegin()
				claim := u.mock.ExpectExec("UPDATE tasks SET deadline_reminded_at.*attempt = . AND status = . AND deadline_at = . AND deadline_reminded_at = 0").WithArgs(sqlmock.AnyArg(), task.ID, 2, "running", task.DeadlineAt)
				if scenario == "claim failure" {
					claim.WillReturnError(fail)
					u.mock.ExpectRollback()
				} else {
					var count int64 = 1
					if scenario == "already announced" || scenario == "finished meanwhile" {
						count = 0
					}
					claim.WillReturnResult(sqlmock.NewResult(0, count))
					c := u.mock.ExpectCommit()
					if scenario == "commit failure" {
						c.WillReturnError(fail)
					}
				}
			}
			n := u.scanDeadlines(u.ctx)
			if scenario != "due" {
				if n != 0 {
					t.Fatal(n)
				}
				u.quiet(t)
				return
			}
			if n != 1 || len(u.recorded.items) != 1 || u.recorded.items[0].kind != eventlog.TypeTaskReminder || u.recorded.items[0].payload["taskId"] != task.ID || u.recorded.items[0].payload["deadlineAt"] != task.DeadlineAt {
				t.Fatal(n, u.recorded.items)
			}
		})
	}
}

func TestUnitCancelChainSkipsCompletedOrUnstartedDescendantsAndStaleSource(t *testing.T) {
	u := taskUnitFixture(t)
	source := unitTaskRow("source", "running")
	source.Attempt = 2
	u.readTask(source)
	for _, tc := range []struct {
		id       string
		children []string
	}{{"source", []string{"done", "pending"}}, {"done", []string{"pending"}}, {"pending", nil}} {
		r := unitRows("id")
		for _, id := range tc.children {
			r.AddRow(id)
		}
		u.mock.ExpectQuery("SELECT task_id FROM task_deps WHERE dep_id").WithArgs(tc.id).WillReturnRows(r)
	}
	u.mock.ExpectQuery("SELECT id FROM tasks WHERE id IN").WithArgs("source", "done", "pending").WillReturnRows(unitRows("id", []driver.Value{"source"}, []driver.Value{"pending"}, []driver.Value{"done"}))
	current := source
	current.Attempt++
	u.readTask(current)
	pending := unitTaskRow("pending", "pending")
	pending.WaitingReason = WaitingDependency
	u.readTask(pending)
	u.readTask(unitTaskRow("done", "done"))
	u.readTask(current)
	got, ids, changed, err := u.CancelScope(u.ctx, source.ID, "chain")
	if err != nil || got.Attempt != 3 || got.Status != "running" || changed || len(ids) != 0 {
		t.Fatal(got, ids, changed, err)
	}
	u.quiet(t)
}

func TestUnitTaskAPIStaleCursorReturnsEmptyPageWithSessionTotals(t *testing.T) {
	u := taskUnitFixture(t)
	u.mock.ExpectQuery("SELECT status, COUNT").WithArgs("owner").WillReturnRows(unitRows("status count", []driver.Value{"cancelled", 2}))
	u.mock.ExpectQuery("SELECT COUNT.*FROM tasks WHERE session_id").WithArgs("owner").WillReturnRows(unitRows("total", []driver.Value{2}))
	mux := http.NewServeMux()
	u.registerConvHTTP(mux)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest("GET", "/api/sessions/owner/tasks?before=broken", nil))
	var res struct {
		OK, HasMore bool
		NextBefore  string
		Tasks       []coretask.Task
		Total       int
		Counts      map[string]int
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if rr.Code != 200 || !res.OK || res.Tasks == nil || len(res.Tasks) != 0 || res.HasMore || res.NextBefore != "" || res.Total != 2 || res.Counts["failed"] != 2 {
		t.Fatal(rr.Code, res, rr.Body.String())
	}
	u.quiet(t)
}
