package tasks

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coresession "simo/internal/core/session"
	coretask "simo/internal/core/task"
)

const unitPlanColumns = "id session level status card steps children tasks request count childrenCount attempt created decided expires reason"

func decisionPlan(status string) coretask.TaskPlan {
	return coretask.TaskPlan{
		ID: "plan-r", SessionID: "owner", Complexity: "C3", Status: status, PlanMessageID: "message-r",
		PlanSteps: []string{"核对", "归档"}, ChildSessionIDs: []string{}, TaskIDs: []string{},
		ChildSessionCount: 1, TaskCount: 1, RequestText: "处理月报", CreatedAt: 100, ExpiresAt: 200,
	}
}

func decisionPlanRows(plans ...coretask.TaskPlan) *sqlmock.Rows {
	rows := unitRows(unitPlanColumns)
	toJSON := func(v []string) string { b, _ := json.Marshal(v); return string(b) }
	for _, p := range plans {
		rows.AddRow(p.ID, p.SessionID, p.Complexity, p.Status, p.PlanMessageID, toJSON(p.PlanSteps),
			toJSON(p.ChildSessionIDs), toJSON(p.TaskIDs), p.RequestText, p.TaskCount, p.ChildSessionCount,
			p.Attempt, p.CreatedAt, p.DecidedAt, p.ExpiresAt, p.RejectedReason)
	}
	return rows
}

func readDecisionPlan(u *taskUnit, p coretask.TaskPlan) {
	u.mock.ExpectQuery("FROM task_plans WHERE session_id = . AND id = .").
		WithArgs(p.SessionID, p.ID).WillReturnRows(decisionPlanRows(p))
}

func noAssociatedFollowup(u *taskUnit, id string) {
	u.mock.ExpectQuery("FROM session_followups WHERE plan_id=").WithArgs(id).WillReturnRows(unitRows("id"))
}

func TestUnitPlanContractClassifiesBeforeCreatingWork(t *testing.T) {
	standard := []string{"准备", "核对", "归档"}
	for _, c := range []struct {
		level                 string
		steps                 []string
		multi, cross          bool
		taskCount, childCount int
	}{
		{"C0", nil, false, false, 0, 0},
		{"C1", standard[:2], false, false, 0, 0},
		{"C2", standard, false, false, 1, 0},
		{"C3", standard, true, false, 1, 1},
		{"C4", standard, true, true, 3, 3},
	} {
		t.Run(c.level, func(t *testing.T) {
			u := taskUnitFixture(t)
			in := coretask.PlanRequest{
				RequestText: " 处理月报 ", Steps: c.steps, MultiRound: c.multi, CrossDomain: c.cross,
				StepReason: coretask.StepReason{Source: coretask.StepSourceSequence, Markers: []string{"再"}},
			}
			card := &generatedTaskID{prefix: "msg-"}
			id := &generatedTaskID{prefix: "plan-"}
			if c.taskCount > 0 {
				u.mock.ExpectBegin()
				encoded, _ := json.Marshal(c.steps)
				u.mock.ExpectExec("INSERT INTO task_plans").WithArgs(id, "owner", c.level, "pending", card,
					string(encoded), "[]", "[]", "处理月报", c.taskCount, c.childCount, 0, sqlmock.AnyArg(), sqlmock.AnyArg()).
					WillReturnResult(sqlmock.NewResult(1, 1))
				u.mock.ExpectExec("INSERT INTO messages").WithArgs(card, "owner", sqlmock.AnyArg(), sqlmock.AnyArg()).
					WillReturnResult(sqlmock.NewResult(1, 1))
				u.mock.ExpectCommit()
			}
			result, err := u.PlanTask(u.ctx, "owner", in)
			if err != nil || result.Complexity != c.level || result.TaskCount != c.taskCount || result.ChildSessionCount != c.childCount || result.Reason == "" {
				t.Fatal(result, err)
			}
			events := u.recorded.items
			if len(events) == 0 || events[0].kind != eventlog.TypeComplexityClassified ||
				events[0].payload["session_id"] != "owner" || events[0].payload["complexity"] != c.level ||
				events[0].payload["reason"] != result.Reason || events[0].payload["step_source"] != coretask.StepSourceSequence {
				t.Fatal(events)
			}
			markers, ok := events[0].payload["step_markers"].([]string)
			if !ok || !slices.Equal(markers, []string{"再"}) {
				t.Fatal(events)
			}
			if c.taskCount == 0 {
				if result.RequiresConfirmation || result.PlanID != "" || result.PlanMessageID != "" || len(events) != 1 || events[0].payload["plan_id"] != nil {
					t.Fatal(result, events)
				}
				return
			}
			if !result.RequiresConfirmation || result.PlanID != id.value || result.PlanMessageID != card.value ||
				len(events) != 2 || events[0].payload["plan_id"] != result.PlanID || events[1].kind != eventlog.TypeMessageCreated ||
				events[1].payload["id"] != result.PlanMessageID || events[1].payload["category"] != "confirmation" {
				t.Fatal(result, events)
			}
		})
	}
}

func TestUnitPlanContractInvalidOwnerAndTransactionFailure(t *testing.T) {
	u := taskUnitFixture(t)
	result, err := u.PlanTask(u.ctx, "  ", coretask.PlanRequest{CrossDomain: true})
	var conv *ConvError
	if !errors.As(err, &conv) || conv.Code != "task_not_found" || result.PlanID != "" {
		t.Fatal(result, err)
	}
	u.quiet(t)
	for _, failed := range []string{"header", "card", "commit"} {
		t.Run(failed, func(t *testing.T) {
			u := taskUnitFixture(t)
			cause := errors.New("存储不可用")
			u.mock.ExpectBegin()
			q := u.mock.ExpectExec("INSERT INTO task_plans")
			if failed == "header" {
				q.WillReturnError(cause)
			} else {
				q.WillReturnResult(sqlmock.NewResult(1, 1))
				q = u.mock.ExpectExec("INSERT INTO messages")
				if failed == "card" {
					q.WillReturnError(cause)
				} else {
					q.WillReturnResult(sqlmock.NewResult(1, 1))
				}
			}
			if failed == "commit" {
				u.mock.ExpectCommit().WillReturnError(cause)
			} else {
				u.mock.ExpectRollback()
			}
			result, err := u.PlanTask(u.ctx, "owner", coretask.PlanRequest{CrossDomain: true})
			if !errors.Is(err, cause) || result.RequiresConfirmation || result.PlanID != "" {
				t.Fatal(result, err)
			}
			u.quiet(t)
		})
	}
}

func TestUnitPlanContractCardExplainsScopeAndPreservesStepPriority(t *testing.T) {
	for _, c := range []struct {
		name  string
		input coretask.TaskPlanInput
		steps []string
		scope string
	}{
		{"explicit", coretask.TaskPlanInput{RequestText: "当前会话", Steps: []string{"核对", " ", "整理", "归档"}, Tasks: []coretask.BatchTaskInput{{Steps: []string{"忽略"}}}}, []string{"核对", "整理", "归档"}, "当前会话"},
		{"nested", coretask.TaskPlanInput{RequestText: "合并清单", Tasks: []coretask.BatchTaskInput{{Steps: []string{"准备", ""}}, {Steps: []string{"复核", "整理"}}}}, []string{"准备", "复核", "整理"}, "1 个子会话"},
		{"default", coretask.TaskPlanInput{CrossDomain: true}, []string{"收集信息", "产出草稿", "整理结果"}, "3 个子会话"},
	} {
		t.Run(c.name, func(t *testing.T) {
			u := taskUnitFixture(t)
			u.mock.ExpectBegin()
			u.mock.ExpectExec("INSERT INTO task_plans").WillReturnResult(sqlmock.NewResult(1, 1))
			u.mock.ExpectExec("INSERT INTO messages").WillReturnResult(sqlmock.NewResult(1, 1))
			u.mock.ExpectCommit()
			out, err := u.CreateTaskPlan(u.ctx, "owner", c.input)
			if err != nil || out.Plan == nil || out.PlanMessage == nil {
				t.Fatal(out, err)
			}
			if !slices.Equal(out.Plan.PlanSteps, c.steps) || out.Plan.ExpiresAt-out.Plan.CreatedAt != int64(12*time.Hour/time.Millisecond) ||
				out.PlanMessage.ID != out.Plan.PlanMessageID || out.PlanMessage.At != out.Plan.CreatedAt ||
				!strings.Contains(out.PlanMessage.Text, c.scope) || !strings.Contains(out.PlanMessage.Text, out.Complexity.Reason) {
				t.Fatal(out.Plan, out.PlanMessage)
			}
		})
	}
}

func TestUnitPlanContractRejectIsScopedAndIdempotent(t *testing.T) {
	for _, scenario := range []string{"accept rejection", "previous rejection", "already confirmed", "write failed", "followup unavailable", "absent"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			p := decisionPlan("pending")
			failure := errors.New("decision unavailable")
			if scenario == "previous rejection" {
				p.Status = "rejected"
				p.DecidedAt = 123
				p.RejectedReason = "已经拒绝"
			}
			if scenario == "already confirmed" {
				p.Status = "confirmed"
			}
			u.mock.ExpectBegin()
			if scenario == "absent" {
				u.mock.ExpectQuery("FROM task_plans WHERE session_id").WithArgs(p.SessionID, p.ID).WillReturnRows(decisionPlanRows())
			} else {
				readDecisionPlan(u, p)
			}
			switch scenario {
			case "absent", "already confirmed":
				u.mock.ExpectRollback()
			case "previous rejection":
				u.mock.ExpectCommit()
			default:
				reject := u.mock.ExpectExec("UPDATE task_plans SET status").WithArgs("rejected", sqlmock.AnyArg(), "暂缓", p.ID)
				if scenario == "write failed" {
					reject.WillReturnError(failure)
					u.mock.ExpectRollback()
					break
				}
				reject.WillReturnResult(sqlmock.NewResult(0, 1))
				if scenario == "followup unavailable" {
					u.mock.ExpectQuery("FROM session_followups WHERE plan_id=").WithArgs(p.ID).WillReturnError(failure)
					u.mock.ExpectRollback()
					break
				}
				noAssociatedFollowup(u, p.ID)
				u.mock.ExpectCommit()
			}
			result, err := u.RejectTaskPlan(u.ctx, p.SessionID, p.ID, " 暂缓 ")
			switch scenario {
			case "accept rejection", "previous rejection":
				reason := "暂缓"
				if scenario == "previous rejection" {
					reason = p.RejectedReason
				}
				if err != nil || result.ID != p.ID || result.Status != "rejected" || result.Attempt != 0 || result.DecidedAt == 0 || result.RejectedReason != reason || len(result.TaskIDs) != 0 {
					t.Fatal(result, err)
				}
			case "write failed", "followup unavailable":
				if !errors.Is(err, failure) || result.ID != "" {
					t.Fatal(result, err)
				}
			default:
				var e *ConvError
				code := "task_plan_not_found"
				if scenario == "already confirmed" {
					code = "task_plan_confirmed"
				}
				if !errors.As(err, &e) || e.Code != code || result.ID != "" {
					t.Fatal(result, err)
				}
			}
			u.quiet(t)
		})
	}
}

// Use the actual HTTP handler with a fake session owner and a fake task store.
type planReadScope struct{ coresession.Service }

func (planReadScope) Get(_ context.Context, id string) (coresession.Session, error) {
	if id == "owner" {
		return coresession.Session{ID: id}, nil
	}
	return coresession.Session{}, errors.New("unknown session")
}

type planAPIResult struct {
	OK                                      bool
	Code, Complexity, PlanID, PlanMessageID string
	Plan                                    *coretask.TaskPlan
	Plans                                   []coretask.TaskPlan
	Tasks                                   []coretask.Task
	ChildSessionIDs                         []string
	TaskCount                               int
}

func callPlanAPI(t *testing.T, m *Module, method, path, body string, status int) planAPIResult {
	t.Helper()
	mux := http.NewServeMux()
	m.registerPlanHTTP(mux)
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	var out planAPIResult
	if rr.Code != status || json.Unmarshal(rr.Body.Bytes(), &out) != nil || out.OK != (status >= 200 && status < 300) {
		t.Fatalf("%s %s: %d %s", method, path, rr.Code, rr.Body.String())
	}
	return out
}

func TestUnitPlanContractHTTPBoundaries(t *testing.T) {
	for _, op := range []struct{ method, suffix string }{{"GET", ""}, {"POST", ""}, {"GET", "/p"}, {"POST", "/p/confirm"}, {"POST", "/p/reject"}} {
		t.Run("unknown "+op.method+op.suffix, func(t *testing.T) {
			u := taskUnitFixture(t)
			u.SetSessions(planReadScope{})
			out := callPlanAPI(t, u.Module, op.method, "/api/sessions/missing/task-plans"+op.suffix, "{}", 404)
			if out.Code != "task_not_found" || out.Plan != nil {
				t.Fatal(out)
			}
			u.quiet(t)
		})
	}
	const path = "/api/sessions/owner/task-plans"
	for _, scenario := range []string{"invalid input", "invalid rejection", "plan absent", "no complexity gate", "list unavailable", "list corrupt", "get corrupt", "create unavailable", "confirm rejected", "reject confirmed", "read plans", "get plan", "replay rejection", "replay confirmation", "create pending"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			u.SetSessions(planReadScope{})
			p := decisionPlan("pending")
			cause := errors.New("read unavailable")
			method, suffix, body, code := "GET", "", "", 200
			switch scenario {
			case "invalid input":
				method, body, code = "POST", "{", 400
			case "invalid rejection":
				method, suffix, body, code = "POST", "/p/reject", `{"reason":`, 400
			case "plan absent":
				suffix = "/p"
				code = 404
				u.mock.ExpectQuery("FROM task_plans WHERE session_id").WithArgs("owner", "p").WillReturnRows(decisionPlanRows())
			case "no complexity gate":
				method, body, code = "POST", `{"requestText":"你好"}`, 201
			case "list unavailable":
				code = 500
				u.mock.ExpectQuery("FROM task_plans WHERE session_id").WithArgs("owner").WillReturnError(cause)
			case "list corrupt":
				code = 500
				u.mock.ExpectQuery("FROM task_plans WHERE session_id").WithArgs("owner").WillReturnRows(unitRows("id", []driver.Value{"broken"}))
			case "get corrupt":
				suffix = "/" + p.ID
				code = 500
				u.mock.ExpectQuery("FROM task_plans WHERE session_id").WithArgs("owner", p.ID).WillReturnRows(unitRows("id", []driver.Value{"broken"}))
			case "create unavailable":
				method, code, body = "POST", 500, `{"crossDomain":true}`
				u.mock.ExpectBegin().WillReturnError(cause)
			case "confirm rejected":
				method, suffix, code = "POST", "/"+p.ID+"/confirm", 409
				p.Status = "rejected"
				u.mock.ExpectBegin()
				readDecisionPlan(u, p)
				u.mock.ExpectRollback()
			case "reject confirmed":
				method, suffix, code = "POST", "/"+p.ID+"/reject", 409
				p.Status = "confirmed"
				u.mock.ExpectBegin()
				readDecisionPlan(u, p)
				u.mock.ExpectRollback()
			case "read plans":
				p.PlanSteps = nil
				p.TaskIDs = nil
				p.ChildSessionIDs = nil
				u.mock.ExpectQuery("FROM task_plans WHERE session_id = . ORDER BY created_at DESC").WithArgs("owner").WillReturnRows(decisionPlanRows(p))
			case "get plan":
				suffix = "/" + p.ID
				readDecisionPlan(u, p)
			case "replay rejection":
				method, suffix = "POST", "/"+p.ID+"/reject"
				p.Status = "rejected"
				p.RejectedReason = "原决定"
				u.mock.ExpectBegin()
				readDecisionPlan(u, p)
				u.mock.ExpectCommit()
			case "replay confirmation":
				method, suffix = "POST", "/"+p.ID+"/confirm"
				p.Status = "confirmed"
				p.Attempt = 1
				p.TaskIDs = []string{"existing"}
				p.ChildSessionIDs = []string{"work"}
				u.mock.ExpectBegin()
				readDecisionPlan(u, p)
				u.mock.ExpectCommit()
				task := unitTaskRow("existing", "done")
				task.SessionID = "work"
				u.readTask(task)
				u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(task.ID).WillReturnRows(unitRows("id task name mime size at kind scope path"))
			case "create pending":
				method, body, code = "POST", `{"multiRound":true,"requestText":"编制预算"}`, 201
				u.mock.ExpectBegin()
				u.mock.ExpectExec("INSERT INTO task_plans").WillReturnResult(sqlmock.NewResult(1, 1))
				u.mock.ExpectExec("INSERT INTO messages").WillReturnResult(sqlmock.NewResult(1, 1))
				u.mock.ExpectCommit()
			}
			out := callPlanAPI(t, u.Module, method, path+suffix, body, code)
			if code >= 400 {
				if out.Code == "" || out.Plan != nil {
					t.Fatal(out)
				}
				u.quiet(t)
				return
			}
			switch scenario {
			case "no complexity gate":
				if out.Complexity != "C0" || out.Plan != nil || len(u.recorded.items) != 1 {
					t.Fatal(out)
				}
			case "create pending":
				if out.Plan == nil || out.Plan.ID != out.PlanID || out.Plan.PlanMessageID != out.PlanMessageID || out.Plan.Status != "pending" || out.TaskCount != 1 {
					t.Fatal(out)
				}
			case "read plans":
				if len(out.Plans) != 1 || out.Plans[0].ID != p.ID || out.Plans[0].PlanSteps == nil || out.Plans[0].TaskIDs == nil || out.Plans[0].ChildSessionIDs == nil {
					t.Fatal(out)
				}
			case "get plan", "replay rejection":
				if out.Plan == nil || out.Plan.ID != p.ID || out.Plan.Status != p.Status || out.Plan.RejectedReason != p.RejectedReason {
					t.Fatal(out)
				}
			case "replay confirmation":
				if out.TaskCount != 1 || len(out.Tasks) != 1 || out.Tasks[0].ID != "existing" || out.Tasks[0].SessionID != "work" || !slices.Equal(out.ChildSessionIDs, p.ChildSessionIDs) {
					t.Fatal(out)
				}
			}
		})
	}
}

func TestUnitPlanContractConfirmationDispatchesOwnedStepsAtomically(t *testing.T) {
	for _, scenario := range []string{"current session", "one child", "three children", "legacy steps", "child write fails", "spec write fails", "task write fails", "step write fails", "task card fails", "plan receipt fails", "commit fails"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			p := decisionPlan("pending")
			switch scenario {
			case "current session":
				p.Complexity = "C2"
				p.ChildSessionCount = 0
			case "three children":
				p.Complexity = "C4"
				p.ChildSessionCount = 3
				p.TaskCount = 3
			case "legacy steps":
				p.PlanSteps = nil
				p.RequestText = ""
				p.TaskCount = 0
			}
			cause := errors.New("dispatch failed")
			broken := false
			accept := func(q *sqlmock.ExpectedExec, stage string) bool {
				if scenario == stage {
					q.WillReturnError(cause)
					broken = true
					return false
				}
				q.WillReturnResult(sqlmock.NewResult(1, 1))
				return true
			}
			u.mock.ExpectBegin()
			readDecisionPlan(u, p)
			noAssociatedFollowup(u, p.ID)
			expectedSteps := p.PlanSteps
			if expectedSteps == nil {
				expectedSteps = []string{"收集信息", "产出草稿", "整理结果"}
			}
			children := make([]*generatedTaskID, 0, p.ChildSessionCount)
			taskIDs := make([]*generatedTaskID, 0)
			base := p.RequestText
			if base == "" {
				base = "任务"
			}
			any := sqlmock.AnyArg()
			for i := 0; i < p.ChildSessionCount; i++ {
				id := &generatedTaskID{prefix: "sess-"}
				children = append(children, id)
				title := base
				if p.ChildSessionCount > 1 {
					title = fmt.Sprintf("%s · 子会话 %d", base, i+1)
				}
				if !accept(u.mock.ExpectExec("INSERT INTO sessions").WithArgs(id, p.SessionID, title, any), "child write fails") {
					break
				}
				if !accept(u.mock.ExpectExec("INSERT OR IGNORE INTO specs").WithArgs(any, id, any, any), "spec write fails") {
					break
				}
			}
			count := p.TaskCount
			if count < 1 {
				count = 1
			}
			for i := 0; i < count && !broken; i++ {
				id := &generatedTaskID{prefix: "task-"}
				taskIDs = append(taskIDs, id)
				title := base
				var owner driver.Value = p.SessionID
				if len(children) > 0 {
					owner = children[i]
					if count > 1 {
						title = fmt.Sprintf("%s · 子任务 %d", base, i+1)
					}
				}
				save := u.expectTaskSave(map[string]driver.Value{"id": id, "session_id": owner, "title": title, "goal": title, "status": "queued", "attempt": 1, "order_index": i, "mode": "plan", "complexity": p.Complexity})
				if !accept(save, "task write fails") {
					break
				}
				u.mock.ExpectExec("DELETE FROM task_steps").WithArgs(id).WillReturnResult(sqlmock.NewResult(0, 0))
				for j, step := range expectedSteps {
					if !accept(u.mock.ExpectExec("INSERT INTO task_steps").WithArgs(&generatedTaskID{prefix: "step-"}, id, j+1, step, "pending", "", "", 0, 0), "step write fails") {
						break
					}
				}
				if broken {
					break
				}
				if !accept(u.mock.ExpectExec("INSERT INTO messages").WithArgs(&generatedTaskID{prefix: "msg-"}, owner, title, any, id), "task card fails") {
					break
				}
			}
			if !broken {
				accept(u.mock.ExpectExec("UPDATE task_plans SET status").WithArgs("confirmed", any, any, any, p.ID), "plan receipt fails")
			}
			if broken {
				u.mock.ExpectRollback()
			} else if scenario == "commit fails" {
				u.mock.ExpectCommit().WillReturnError(cause)
				broken = true
			} else {
				u.mock.ExpectCommit()
			}
			confirmed, work, err := u.ConfirmTaskPlan(u.ctx, p.SessionID, p.ID)
			if broken {
				if !errors.Is(err, cause) || confirmed.ID != "" || len(work) != 0 {
					t.Fatal(confirmed, work, err)
				}
				u.quiet(t)
				return
			}
			if err != nil || confirmed.Status != "confirmed" || confirmed.Attempt != 1 || confirmed.ID != p.ID || confirmed.DecidedAt <= p.CreatedAt || len(work) != count || len(confirmed.ChildSessionIDs) != len(children) || len(confirmed.TaskIDs) != count {
				t.Fatal(confirmed, work, err)
			}
			for i, child := range children {
				if confirmed.ChildSessionIDs[i] != child.value {
					t.Fatal(confirmed)
				}
			}
			for i, w := range work {
				owner := p.SessionID
				if len(children) > 0 {
					owner = children[i].value
				}
				if w.ID != taskIDs[i].value || confirmed.TaskIDs[i] != w.ID || w.SessionID != owner || w.Status != "queued" || w.Attempt != 1 || len(w.Steps) != len(expectedSteps) {
					t.Fatal(w, confirmed)
				}
				for j, step := range w.Steps {
					if step.Title != expectedSteps[j] || step.Status != "pending" || step.ID == "" {
						t.Fatal(w)
					}
				}
			}
			ev := u.recorded.items
			if len(ev) != 1+count || ev[0].kind != eventlog.TypeTaskConfirmed || ev[0].payload["session_id"] != p.SessionID || ev[0].payload["plan_id"] != p.ID || ev[0].payload["task_count"] != count {
				t.Fatal(ev)
			}
			for i := range work {
				if ev[i+1].kind != eventlog.TypeTaskCreated || ev[i+1].payload["id"] != work[i].ID || ev[i+1].payload["sessionId"] != work[i].SessionID {
					t.Fatal(ev)
				}
			}
		})
	}
}

func TestUnitPlanContractReplayNeverReturnsPartialWork(t *testing.T) {
	u := taskUnitFixture(t)
	p := decisionPlan("confirmed")
	p.Attempt = 1
	p.TaskIDs = []string{"first", "second"}
	u.mock.ExpectBegin()
	readDecisionPlan(u, p)
	u.mock.ExpectCommit()
	first := unitTaskRow("first", "done")
	u.readTask(first)
	u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(first.ID).WillReturnRows(unitRows("id task name mime size at kind scope path"))
	cause := errors.New("unavailable")
	u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs("second").WillReturnError(cause)
	got, work, err := u.ConfirmTaskPlan(u.ctx, p.SessionID, p.ID)
	if !errors.Is(err, cause) || got.ID != "" || len(work) != 0 {
		t.Fatal(got, work, err)
	}
	u.quiet(t)
}
