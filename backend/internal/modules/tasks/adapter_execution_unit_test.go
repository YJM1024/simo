package tasks

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

type taskExecutorProbe struct {
	result   coretask.ExecutionResult
	failure  error
	observed []coretask.ExecutionRequest
}

type failingUnitTaskEvents struct{}

func (failingUnitTaskEvents) Append(context.Context, string, any) (eventlog.Event, error) {
	return eventlog.Event{}, errors.New("event store unavailable")
}

func (failingUnitTaskEvents) AppendWith(context.Context, []eventlog.Entry, func(*sql.Tx) error) ([]eventlog.Event, error) {
	return nil, errors.New("event store unavailable")
}

func (p *taskExecutorProbe) ExecuteTask(_ context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
	p.observed = append(p.observed, req)
	return p.result, p.failure
}

func (u *taskUnit) expectTerminalNotice(task coretask.Task, status string) {
	a := sqlmock.AnyArg()
	u.mock.ExpectQuery("FROM task_artifacts a WHERE task_id").WithArgs(task.ID).WillReturnRows(unitRows("id task name mime size created"))
	u.mock.ExpectExec("UPDATE tasks SET end_message_id").WithArgs(a, a, task.ID, task.Attempt, status).WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectExec("INSERT INTO messages").WithArgs(a, task.SessionID, a, a, task.ID, task.WorkflowID, a).WillReturnResult(sqlmock.NewResult(1, 1))
}
func (u *taskUnit) expectScope(task coretask.Task, status string, attempt int, wait string) {
	u.mock.ExpectQuery("SELECT status, attempt, waiting_reason FROM tasks").WithArgs(task.ID).WillReturnRows(unitRows("status attempt wait", []driver.Value{status, attempt, wait}))
}
func TestUnitRealExecutorUsesRemainingBudgetAndCommitsOnlyOwningAttempt(t *testing.T) {
	for _, scenario := range []string{"report", "empty report", "model exhausted", "token exhausted before call", "confirmation", "provider failure", "late provider result", "already waiting", "already terminal", "caller attempt stale", "queued claim lost"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			u.StartDelay = 0
			p := &taskExecutorProbe{}
			u.SetExecutor(p)
			task := unitTaskRow("model", "running")
			task.Attempt = 2
			task.ExecutorAgentID = "agent:paid"
			task.Progress = 40
			task.Payload = "汇总这个月"
			task.ReportMessageID = "started"
			task.BudgetJSON = `{"maxSteps":7,"usedSteps":3,"maxTokens":123,"usedTokens":23}`
			task.Steps = []coretask.Step{{ID: "read", PhaseID: "p", Title: "读取", Status: "running"}}
			task.Phases = []coretask.Phase{{ID: "p", Status: "running"}}
			p.result = coretask.ExecutionResult{Steps: 2, Tokens: 10}
			state, outcome, reason, summary := "done", "success", "", "任务完成："+task.Title
			switch scenario {
			case "model exhausted":
				p.result.Budget = true
				state, outcome, reason, summary = "running", "budget_exceeded", WaitingResource, "任务超出 token/步数预算，已暂停"
			case "token exhausted before call":
				task.BudgetJSON = `{"maxSteps":7,"usedSteps":3,"maxTokens":123,"usedTokens":123}`
				state, outcome, reason, summary = "running", "budget_exceeded", WaitingResource, "任务预算已用完，等待追加预算"
			case "confirmation":
				p.result.Paused = true
				state, outcome, reason, summary = "running", "paused", WaitingConfirmation, "任务等待审批/用户输入，已暂停"
			case "provider failure":
				p.failure = errors.New("服务中断")
				state, outcome, summary = "failed", "failed", "任务执行失败：服务中断"
			case "report":
				p.result.Report = " 月度结论 "
				summary = "月度结论"
			case "already waiting":
				task.WaitingReason = WaitingResource
			case "already terminal":
				task.Status = "done"
			case "queued claim lost":
				task.Status = "queued"
				task.ReportMessageID = ""
			}
			u.readTask(task)
			if scenario == "already waiting" || scenario == "already terminal" || scenario == "caller attempt stale" || scenario == "queued claim lost" {
				attempt := 2
				if scenario == "caller attempt stale" {
					attempt = 1
				}
				if scenario == "queued claim lost" {
					u.mock.ExpectBegin()
					u.mock.ExpectExec("UPDATE tasks SET status=.*report_message_id").WithArgs("running", 5, sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, 2).WillReturnResult(sqlmock.NewResult(0, 0))
					u.mock.ExpectCommit()
				}
				u.runAttempt(u.ctx, task.ID, attempt)
				if len(p.observed) != 0 {
					t.Fatal(p.observed)
				}
				u.quiet(t)
				return
			}
			a := sqlmock.AnyArg()
			u.mock.ExpectBegin()
			u.mock.ExpectExec("INSERT OR IGNORE INTO runtime_checkpoints").WithArgs(a, task.ID, 2, a, a, "dispatch", a).WillReturnResult(sqlmock.NewResult(0, 1))
			u.mock.ExpectCommit()
			u.expectSteps(task.ID, []driver.Value{"read", task.ID, 1, "读取", "running", "", "", 12, 0})
			u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(task.ID).WillReturnRows(unitRows("id task name mime size created kind scope rel", []driver.Value{"history", task.ID, "明细.txt", "text/plain", 10, 1, "user_delivery", "legacy_artifacts", ""}))
			u.mock.ExpectBegin()
			if scenario == "late provider result" {
				u.expectScope(task, "queued", 3, "")
				u.mock.ExpectCommit()
			} else {
				u.expectScope(task, "running", 2, "")
				if state == "done" {
					u.mock.ExpectExec("UPDATE task_steps SET status='done'").WithArgs(a, task.ID).WillReturnResult(sqlmock.NewResult(0, 1))
				}
				if state == "failed" {
					u.mock.ExpectExec("UPDATE task_steps SET status='failed'").WithArgs(a, a, task.ID).WillReturnResult(sqlmock.NewResult(0, 1))
				}
				u.expectTaskSave(map[string]driver.Value{"id": task.ID, "attempt": 2, "report_message_id": "started", "status": state, "summary": summary, "outcome": outcome, "waiting_reason": reason}).WillReturnResult(sqlmock.NewResult(0, 1))
				if state == "done" || state == "failed" {
					u.expectTerminalNotice(task, state)
				}
				u.mock.ExpectCommit()
				if state == "done" {
					u.mock.ExpectQuery("SELECT task_id FROM task_deps").WithArgs(task.ID).WillReturnRows(unitRows("id"))
					u.mock.ExpectQuery("SELECT id FROM workflows").WithArgs("").WillReturnRows(unitRows("id"))
					u.expectSteps(task.ID, []driver.Value{"read", task.ID, 1, "读取", "done", "", "", 12, 33})
					u.mock.ExpectQuery("FROM task_deps d JOIN tasks").WithArgs(task.ID).WillReturnRows(unitRows("id mode state"))
				} else if state == "failed" {
					u.mock.ExpectQuery("SELECT id FROM workflows").WithArgs("").WillReturnRows(unitRows("id"))
				}
			}
			u.runAttempt(u.ctx, task.ID, 2)
			if scenario == "token exhausted before call" {
				if len(p.observed) != 0 {
					t.Fatal(p.observed)
				}
			} else {
				if len(p.observed) != 1 {
					t.Fatal(p.observed)
				}
				req := p.observed[0]
				if req.MaxSteps != 4 || req.MaxTokens != 100 || req.Task.Attempt != 2 || req.Task.ExecutorAgentID != "agent:paid" || req.Description != task.Payload || len(req.Artifacts) != 1 || req.Artifacts[0].ID != "history" {
					t.Fatal(req)
				}
			}
			if scenario == "late provider result" {
				if len(u.recorded.items) != 2 || u.recorded.items[1].kind != eventlog.TypeTaskProgress {
					t.Fatal(u.recorded.items)
				}
				return
			}
			var last map[string]any
			var messages int
			for _, e := range u.recorded.items {
				if e.kind == eventlog.TypeTaskUpdated {
					last = e.payload
				}
				if e.kind == eventlog.TypeMessageCreated {
					messages++
				}
			}
			if last == nil || last["status"] != state || last["outcome"] != outcome || last["summary"] != summary || messages != btoi(state == "failed" || state == "done") {
				t.Fatal(u.recorded.items)
			}
		})
	}
}

func TestUnitRealExecutorDoesNotDispatchWhenStartEventsCannotPersist(t *testing.T) {
	u := taskUnitFixture(t)
	u.StartDelay = 0
	u.events = failingUnitTaskEvents{}
	p := &taskExecutorProbe{}
	u.SetExecutor(p)
	task := unitTaskRow("no-dispatch", coretask.StatusRunning)
	task.Progress, task.StartedAt, task.ReportMessageID = 5, 10, "started"
	task.BudgetJSON = `{"maxSteps":3,"usedSteps":0,"maxTokens":100,"usedTokens":0}`
	u.readTask(task)
	a := sqlmock.AnyArg()
	u.mock.ExpectBegin()
	u.mock.ExpectExec("INSERT OR IGNORE INTO runtime_checkpoints").WithArgs(a, task.ID, task.Attempt, a, a, "dispatch", a).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectCommit()
	u.mock.ExpectQuery("SELECT id, task_id, seq, title, status, summary, fail_reason, started_at, finished_at FROM task_steps").
		WithArgs(task.ID).WillReturnRows(unitRows("id task seq title status summary reason started finished"))
	u.mock.ExpectQuery("SELECT step_id, COUNT\\(\\*\\) FROM task_traces").
		WithArgs(task.ID).WillReturnRows(unitRows("step_id count"))
	u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(task.ID).
		WillReturnRows(unitRows("id task name mime size created kind scope rel"))
	u.mock.ExpectBegin()
	u.expectScope(task, coretask.StatusRunning, task.Attempt, "")
	u.mock.ExpectExec("UPDATE task_steps SET status='failed'").WithArgs(a, a, task.ID).
		WillReturnResult(sqlmock.NewResult(0, 0))
	u.expectTaskSave(map[string]driver.Value{
		"id": task.ID, "status": coretask.StatusFailed, "attempt": task.Attempt,
		"fail_reason": "任务启动状态未能持久化，执行未开始", "outcome": "failed",
	}).WillReturnResult(sqlmock.NewResult(0, 1))
	u.expectTerminalNotice(task, coretask.StatusFailed)
	u.mock.ExpectCommit()
	u.mock.ExpectQuery("SELECT id FROM workflows").WithArgs("").WillReturnRows(unitRows("id"))

	u.runRealAttemptWithDelay(u.ctx, task.ID, task.Attempt, 0)
	if len(p.observed) != 0 {
		t.Fatalf("executor ran despite failed durable start events: %+v", p.observed)
	}
}

func TestUnitBatchedTaskDispatchCommitsReceiptCheckpointAndFirstStepTogether(t *testing.T) {
	u := taskUnitFixture(t)
	u.events = &unitBatchTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded}
	task := unitTaskRow("dispatch", coretask.StatusQueued)
	task.SessionID = "session"
	task.Phases = []coretask.Phase{{ID: "phase", Status: "pending"}}
	task.Steps = []coretask.Step{{ID: "first", PhaseID: "phase", Title: "读取", Status: "pending"}}
	u.mock.ExpectQuery("SELECT id, task_id, seq, title, status, summary, fail_reason, started_at, finished_at FROM task_steps").
		WithArgs(task.ID).WillReturnRows(unitRows("id task seq title status summary reason started finished",
		[]driver.Value{"first", task.ID, 1, "读取", "pending", "", "", int64(0), int64(0)}))
	u.mock.ExpectQuery("SELECT step_id, COUNT\\(\\*\\) FROM task_traces").WithArgs(task.ID).
		WillReturnRows(unitRows("step_id count"))
	u.mock.ExpectBegin()
	u.readTask(task)
	u.mock.ExpectExec("UPDATE tasks SET status=\\?,progress=\\?,report_message_id=\\?").
		WithArgs("running", 5, sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, task.Attempt).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectExec("INSERT INTO messages").
		WithArgs(sqlmock.AnyArg(), task.SessionID, sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, task.WorkflowID, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	u.mock.ExpectExec("INSERT OR IGNORE INTO runtime_checkpoints").
		WithArgs(sqlmock.AnyArg(), task.ID, task.Attempt, sqlmock.AnyArg(), sqlmock.AnyArg(), "dispatch", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectExec("DELETE FROM task_steps WHERE task_id = ?").WithArgs(task.ID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectExec("INSERT INTO task_steps").
		WithArgs("first", task.ID, 1, "读取", "running", "", "", sqlmock.AnyArg(), int64(0)).
		WillReturnResult(sqlmock.NewResult(1, 1))
	u.mock.ExpectQuery("SELECT steps FROM tasks WHERE id=\\? AND attempt=\\?").
		WithArgs(task.ID, task.Attempt).WillReturnRows(unitRows("steps", []driver.Value{`[]`}))
	u.mock.ExpectExec("UPDATE tasks SET steps=\\?,phases=\\? WHERE id=\\? AND attempt=\\? AND status='running'").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, task.Attempt).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectQuery("SELECT steps,phases FROM tasks WHERE id=\\? AND attempt=\\?").
		WithArgs(task.ID, task.Attempt).WillReturnRows(unitRows("steps phases",
		[]driver.Value{`[{"id":"first","phaseId":"phase","title":"读取","status":"running"}]`,
			`[{"id":"phase","title":"","status":"running"}]`}))
	u.mock.ExpectCommit()

	step, ready, eventsWritten, err := u.beginTaskDispatch(u.ctx, &task, 5)
	if err != nil || !ready || !eventsWritten || task.Status != coretask.StatusRunning || task.StartedAt == 0 || task.ReportMessageID == "" {
		t.Fatalf("atomic dispatch result: task=%+v step=%+v ready=%t events=%t err=%v", task, step, ready, eventsWritten, err)
	}
	if step == nil || step.Status != "running" || len(u.recorded.items) != 4 {
		t.Fatalf("atomic dispatch did not include first running step: step=%+v events=%+v", step, u.recorded.items)
	}
	want := []string{eventlog.TypeMessageCreated, eventlog.TypeTaskUpdated, eventlog.TypeTaskProgress, eventlog.TypeTaskStep}
	for i, kind := range want {
		if u.recorded.items[i].kind != kind {
			t.Fatalf("atomic dispatch event order = %+v", u.recorded.items)
		}
	}
}

func TestUnitBatchedTaskDispatchReusesReceiptAndSkipsAbsentStep(t *testing.T) {
	u := taskUnitFixture(t)
	u.events = &unitBatchTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded}
	task := unitTaskRow("resumed", coretask.StatusQueued)
	task.Progress, task.StartedAt, task.ReportMessageID = 8, 10, "existing-start"
	u.mock.ExpectQuery("SELECT id, task_id, seq, title, status, summary, fail_reason, started_at, finished_at FROM task_steps").
		WithArgs(task.ID).WillReturnRows(unitRows("id task seq title status summary reason started finished"))
	u.mock.ExpectQuery("SELECT step_id, COUNT\\(\\*\\) FROM task_traces").WithArgs(task.ID).
		WillReturnRows(unitRows("step_id count"))
	u.mock.ExpectBegin()
	u.readTask(task)
	u.mock.ExpectExec("UPDATE tasks SET status=\\?,progress=\\?,report_message_id=\\?").
		WithArgs("running", task.Progress, task.ReportMessageID, sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, task.Attempt).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectExec("INSERT OR IGNORE INTO runtime_checkpoints").
		WithArgs(sqlmock.AnyArg(), task.ID, task.Attempt, sqlmock.AnyArg(), sqlmock.AnyArg(), "dispatch", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectExec("DELETE FROM task_steps WHERE task_id = ?").WithArgs(task.ID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectQuery("SELECT steps FROM tasks WHERE id=\\? AND attempt=\\?").
		WithArgs(task.ID, task.Attempt).WillReturnRows(unitRows("steps", []driver.Value{`null`}))
	u.mock.ExpectExec("UPDATE tasks SET steps=\\?,phases=\\? WHERE id=\\? AND attempt=\\? AND status='running'").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, task.Attempt).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectQuery("SELECT steps,phases FROM tasks WHERE id=\\? AND attempt=\\?").
		WithArgs(task.ID, task.Attempt).WillReturnRows(unitRows("steps phases", []driver.Value{"null", "null"}))
	u.mock.ExpectCommit()

	step, ready, eventsWritten, err := u.beginTaskDispatch(u.ctx, &task, 5)
	if err != nil || !ready || !eventsWritten || task.ReportMessageID != "existing-start" || task.StartedAt != 10 || task.Progress != 8 || step != nil {
		t.Fatalf("existing start receipt was duplicated or changed: task=%+v step=%+v ready=%t events=%t err=%v", task, step, ready, eventsWritten, err)
	}
	if len(u.recorded.items) != 2 || u.recorded.items[0].kind != eventlog.TypeTaskUpdated ||
		u.recorded.items[1].kind != eventlog.TypeTaskProgress {
		t.Fatalf("resume event batch should omit duplicate receipt/empty step: %+v", u.recorded.items)
	}
}

func TestUnitBatchedTaskDispatchRejectsStaleClaimAndRollsBackStepFailure(t *testing.T) {
	for _, scenario := range []string{"cancelled before claim", "step update rejected"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			u.events = &unitBatchTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded}
			observed := unitTaskRow("dispatch", coretask.StatusQueued)
			observed.Steps = []coretask.Step{{ID: "first", Title: "读取", Status: "pending"}}
			u.mock.ExpectQuery("SELECT id, task_id, seq, title, status, summary, fail_reason, started_at, finished_at FROM task_steps").
				WithArgs(observed.ID).WillReturnRows(unitRows("id task seq title status summary reason started finished",
				[]driver.Value{"first", observed.ID, 1, "读取", "pending", "", "", int64(0), int64(0)}))
			u.mock.ExpectQuery("SELECT step_id, COUNT\\(\\*\\) FROM task_traces").WithArgs(observed.ID).
				WillReturnRows(unitRows("step_id count"))
			u.mock.ExpectBegin()
			current := observed
			if scenario == "cancelled before claim" {
				current.Status = string(coretask.StatusCancelled)
				current.UpdatedAt++
			}
			u.readTask(current)
			if scenario == "cancelled before claim" {
				u.mock.ExpectRollback()
			} else {
				u.mock.ExpectExec("UPDATE tasks SET status=\\?,progress=\\?,report_message_id=\\?").
					WithArgs("running", 5, sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), observed.ID, observed.Attempt).
					WillReturnResult(sqlmock.NewResult(0, 1))
				u.mock.ExpectExec("INSERT INTO messages").
					WithArgs(sqlmock.AnyArg(), observed.SessionID, sqlmock.AnyArg(), sqlmock.AnyArg(), observed.ID, observed.WorkflowID, sqlmock.AnyArg()).
					WillReturnResult(sqlmock.NewResult(1, 1))
				u.mock.ExpectExec("INSERT OR IGNORE INTO runtime_checkpoints").
					WithArgs(sqlmock.AnyArg(), observed.ID, observed.Attempt, sqlmock.AnyArg(), sqlmock.AnyArg(), "dispatch", sqlmock.AnyArg()).
					WillReturnResult(sqlmock.NewResult(0, 1))
				u.mock.ExpectExec("DELETE FROM task_steps WHERE task_id = ?").WithArgs(observed.ID).
					WillReturnResult(sqlmock.NewResult(0, 1))
				u.mock.ExpectExec("INSERT INTO task_steps").
					WithArgs("first", observed.ID, 1, "读取", "running", "", "", sqlmock.AnyArg(), int64(0)).
					WillReturnError(errors.New("step insert unavailable"))
				u.mock.ExpectRollback()
				// A projection failure retries only the required attempt/receipt/checkpoint
				// writes and leaves the normalized step pending without publishing task.step.
				u.mock.ExpectQuery("SELECT id, task_id, seq, title, status, summary, fail_reason, started_at, finished_at FROM task_steps").
					WithArgs(observed.ID).WillReturnRows(unitRows("id task seq title status summary reason started finished",
					[]driver.Value{"first", observed.ID, 1, "读取", "pending", "", "", int64(0), int64(0)}))
				u.mock.ExpectQuery("SELECT step_id, COUNT\\(\\*\\) FROM task_traces").WithArgs(observed.ID).
					WillReturnRows(unitRows("step_id count"))
				u.mock.ExpectBegin()
				u.readTask(observed)
				u.mock.ExpectExec("UPDATE tasks SET status=\\?,progress=\\?,report_message_id=\\?").
					WithArgs("running", 5, sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), observed.ID, observed.Attempt).
					WillReturnResult(sqlmock.NewResult(0, 1))
				u.mock.ExpectExec("INSERT INTO messages").
					WithArgs(sqlmock.AnyArg(), observed.SessionID, sqlmock.AnyArg(), sqlmock.AnyArg(), observed.ID, observed.WorkflowID, sqlmock.AnyArg()).
					WillReturnResult(sqlmock.NewResult(1, 1))
				u.mock.ExpectExec("INSERT OR IGNORE INTO runtime_checkpoints").
					WithArgs(sqlmock.AnyArg(), observed.ID, observed.Attempt, sqlmock.AnyArg(), sqlmock.AnyArg(), "dispatch", sqlmock.AnyArg()).
					WillReturnResult(sqlmock.NewResult(0, 1))
				u.mock.ExpectCommit()
			}

			step, ready, eventsWritten, err := u.beginTaskDispatch(u.ctx, &observed, 5)
			if scenario == "cancelled before claim" && (err != nil || ready || eventsWritten || step != nil || observed.Status != coretask.StatusQueued ||
				observed.StartedAt != 0 || observed.ReportMessageID != "" || len(u.recorded.items) != 0) {
				t.Fatalf("stale/failed dispatch must leave no start side effects: task=%+v step=%+v ready=%t events=%t err=%v entries=%+v",
					observed, step, ready, eventsWritten, err, u.recorded.items)
			}
			if scenario == "step update rejected" && (err != nil || !ready || !eventsWritten || step != nil ||
				observed.Status != coretask.StatusRunning || observed.StartedAt == 0 || observed.ReportMessageID == "" || len(u.recorded.items) != 2 ||
				observed.Steps[0].Status != "pending") {
				t.Fatalf("optional step storage failure must use quiet one-time fallback: task=%+v step=%+v ready=%t events=%t err=%v entries=%+v",
					observed, step, ready, eventsWritten, err, u.recorded.items)
			}
			if scenario == "step update rejected" {
				for _, entry := range u.recorded.items {
					if entry.kind == eventlog.TypeTaskStep {
						t.Fatalf("fallback must not claim a failed step projection started: %+v", entry)
					}
				}
			}
		})
	}
}

func TestUnitBatchedTaskDispatchLoadFailureDoesNotClaimTask(t *testing.T) {
	u := taskUnitFixture(t)
	u.events = &unitBatchTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded}
	task := unitTaskRow("dispatch", coretask.StatusQueued)
	u.mock.ExpectQuery("SELECT id, task_id, seq, title, status, summary, fail_reason, started_at, finished_at FROM task_steps").
		WithArgs(task.ID).WillReturnError(errors.New("step storage unavailable"))
	step, ready, eventsWritten, err := u.beginTaskDispatch(u.ctx, &task, 5)
	if err == nil || ready || eventsWritten || step != nil || task.Status != coretask.StatusQueued || task.StartedAt != 0 || len(u.recorded.items) != 0 {
		t.Fatalf("step read failure must leave queued task untouched: task=%+v step=%+v ready=%t events=%t err=%v", task, step, ready, eventsWritten, err)
	}
}

func TestUnitBatchedDispatchRunningResumeKeepsExistingAttempt(t *testing.T) {
	u := taskUnitFixture(t)
	u.events = &unitBatchTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded}
	task := unitTaskRow("resume", coretask.StatusRunning)
	task.Attempt, task.ReportMessageID, task.StartedAt = 3, "existing-start", 10
	u.mock.ExpectBegin()
	u.mock.ExpectExec("INSERT OR IGNORE INTO runtime_checkpoints").
		WithArgs(sqlmock.AnyArg(), task.ID, task.Attempt, sqlmock.AnyArg(), sqlmock.AnyArg(), "dispatch", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectCommit()
	u.mock.ExpectQuery("SELECT id, task_id, seq, title, status, summary, fail_reason, started_at, finished_at FROM task_steps").
		WithArgs(task.ID).WillReturnRows(unitRows("id task seq title status summary reason started finished"))
	u.mock.ExpectQuery("SELECT step_id, COUNT\\(\\*\\) FROM task_traces").WithArgs(task.ID).
		WillReturnRows(unitRows("step_id count"))

	step, ready, eventsWritten, err := u.beginTaskDispatch(u.ctx, &task, 5)
	if err != nil || !ready || eventsWritten || step != nil || task.Status != coretask.StatusRunning ||
		task.Attempt != 3 || task.ReportMessageID != "existing-start" || task.StartedAt != 10 || len(u.recorded.items) != 0 {
		t.Fatalf("running resume must retain attempt/receipt and avoid duplicate start events: task=%+v step=%+v ready=%t events=%t err=%v entries=%+v",
			task, step, ready, eventsWritten, err, u.recorded.items)
	}
}

func TestUnitPrepareInitialStepKeepsExistingRunningStep(t *testing.T) {
	task := unitTaskRow("resume", coretask.StatusRunning)
	task.Steps = []coretask.Step{{ID: "running", PhaseID: "phase", Status: "running"}}
	task.Phases = []coretask.Phase{{ID: "phase", Status: "running"}}
	steps := []ConvStep{{ID: "running", Status: "running", StartedAt: 10}}
	if got := prepareInitialStep(&task, steps, 20); got != nil {
		t.Fatalf("existing running step must not emit a duplicate start: %+v", got)
	}
	if task.Steps[0].Status != "running" || task.Phases[0].Status != "running" || steps[0].StartedAt != 10 {
		t.Fatalf("resume changed persisted running step: task=%+v steps=%+v", task, steps)
	}
}

func TestUnitLoadDispatchStepsTreatsTraceCountsAsOptional(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("trace-unavailable", coretask.StatusQueued)
	u.mock.ExpectQuery("SELECT id, task_id, seq, title, status, summary, fail_reason, started_at, finished_at FROM task_steps").
		WithArgs(task.ID).WillReturnRows(unitRows("id task seq title status summary reason started finished",
		[]driver.Value{"step-1", task.ID, 1, "读取", "pending", "", "", int64(0), int64(0)}))
	u.mock.ExpectQuery("SELECT step_id, COUNT\\(\\*\\) FROM task_traces").WithArgs(task.ID).
		WillReturnError(errors.New("trace metadata table unavailable"))

	steps, traceMetadataAvailable, err := u.loadDispatchSteps(u.ctx, task.ID)
	if err != nil || traceMetadataAvailable || len(steps) != 1 || steps[0].ID != "step-1" || steps[0].Status != "pending" {
		t.Fatalf("optional trace metadata failure must retain normalized step identity: steps=%+v available=%t err=%v",
			steps, traceMetadataAvailable, err)
	}
}

func TestUnitLoadDispatchStepsPropagatesNormalizedStorageFailures(t *testing.T) {
	for _, scenario := range []string{"query failed", "scan failed", "row iteration failed"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("steps-unavailable", coretask.StatusQueued)
			query := u.mock.ExpectQuery("SELECT id, task_id, seq, title, status, summary, fail_reason, started_at, finished_at FROM task_steps").
				WithArgs(task.ID)
			switch scenario {
			case "query failed":
				query.WillReturnError(errors.New("normalized steps unavailable"))
			case "scan failed":
				query.WillReturnRows(unitRows("id task seq title status summary reason started finished",
					[]driver.Value{"step-1", task.ID, "invalid sequence", "读取", "pending", "", "", int64(0), int64(0)}))
			case "row iteration failed":
				rows := unitRows("id task seq title status summary reason started finished",
					[]driver.Value{"step-1", task.ID, 1, "读取", "pending", "", "", int64(0), int64(0)})
				rows.RowError(0, errors.New("normalized row iteration failed"))
				query.WillReturnRows(rows)
			}
			steps, traceMetadataAvailable, err := u.loadDispatchSteps(u.ctx, task.ID)
			if err == nil || traceMetadataAvailable || steps != nil {
				t.Fatalf("required normalized step read failure was hidden: steps=%+v metadata=%t err=%v",
					steps, traceMetadataAvailable, err)
			}
		})
	}
}

func TestUnitLoadDispatchStepsFallsBackWhenTraceRowsAreMalformed(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("trace-unavailable", coretask.StatusQueued)
	u.mock.ExpectQuery("SELECT id, task_id, seq, title, status, summary, fail_reason, started_at, finished_at FROM task_steps").
		WithArgs(task.ID).WillReturnRows(unitRows("id task seq title status summary reason started finished",
		[]driver.Value{"step-1", task.ID, 1, "读取", "pending", "", "", int64(0), int64(0)}))
	u.mock.ExpectQuery("SELECT step_id, COUNT\\(\\*\\) FROM task_traces").WithArgs(task.ID).
		WillReturnRows(unitRows("step count", []driver.Value{"step-1", "invalid count"}))
	steps, traceMetadataAvailable, err := u.loadDispatchSteps(u.ctx, task.ID)
	if err != nil || traceMetadataAvailable || len(steps) != 1 || steps[0].ID != "step-1" || steps[0].TraceCount != 0 {
		t.Fatalf("malformed trace enrichment should preserve normalized steps: steps=%+v available=%t err=%v",
			steps, traceMetadataAvailable, err)
	}
}

func TestUnitFailedQueuedDispatchWritesTerminalReceiptAndRejectsStaleOwner(t *testing.T) {
	for _, scenario := range []string{"checkpoint unavailable", "claim already changed", "failure receipt unavailable"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			receiptErr := errors.New("failure receipt storage unavailable")
			task := unitTaskRow("failed-start", coretask.StatusFailed)
			task.FailReason, task.Summary, task.Outcome = "读取任务续跑记录失败，任务未执行", "读取任务续跑记录失败，任务未执行", "failed"
			task.FinishedAt, task.UpdatedAt = 20, 20
			u.mock.ExpectBegin()
			currentStatus := string(coretask.StatusQueued)
			if scenario == "claim already changed" {
				currentStatus = string(coretask.StatusCancelled)
			}
			u.mock.ExpectQuery("SELECT status,attempt,waiting_reason,updated_at,report_message_id FROM tasks WHERE id=\\?").
				WithArgs(task.ID).WillReturnRows(unitRows("status attempt wait updated receipt",
				[]driver.Value{currentStatus, task.Attempt, "", int64(10), ""}))
			if scenario == "claim already changed" {
				u.mock.ExpectRollback()
			} else {
				u.expectTaskSave(map[string]driver.Value{
					"id": task.ID, "status": coretask.StatusFailed, "attempt": task.Attempt,
					"fail_reason": task.FailReason, "outcome": "failed", "finished_at": int64(20),
				}).WillReturnResult(sqlmock.NewResult(0, 1))
				u.mock.ExpectQuery("FROM task_artifacts a WHERE task_id").WithArgs(task.ID).
					WillReturnRows(unitRows("id task name mime size created"))
				u.mock.ExpectExec("UPDATE tasks SET end_message_id").
					WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, task.Attempt, coretask.StatusFailed).
					WillReturnResult(sqlmock.NewResult(0, 1))
				receipt := u.mock.ExpectExec("INSERT INTO messages").
					WithArgs(sqlmock.AnyArg(), task.SessionID, sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, task.WorkflowID, sqlmock.AnyArg())
				if scenario == "failure receipt unavailable" {
					receipt.WillReturnError(receiptErr)
					u.mock.ExpectRollback()
				} else {
					receipt.WillReturnResult(sqlmock.NewResult(1, 1))
					u.mock.ExpectCommit()
					u.mock.ExpectQuery("SELECT id FROM workflows").WithArgs("").WillReturnRows(unitRows("id"))
				}
			}

			err := u.failQueuedTaskStartDispatch(u.ctx, &task, 10)
			if scenario == "claim already changed" {
				if !errors.Is(err, errTaskStartClaimLost) || task.EndMessageID != "" || len(u.recorded.items) != 0 {
					t.Fatalf("cancel/retry owner must win without stale failure receipt: task=%+v err=%v entries=%+v", task, err, u.recorded.items)
				}
				return
			}
			if scenario == "failure receipt unavailable" {
				if !errors.Is(err, receiptErr) || task.EndMessageID != "" || len(u.recorded.items) != 0 {
					t.Fatalf("failure receipt error must roll back without publishing a terminal result: task=%+v err=%v entries=%+v",
						task, err, u.recorded.items)
				}
				return
			}
			if err != nil || task.EndMessageID == "" || task.Status != coretask.StatusFailed || len(u.recorded.items) < 2 ||
				u.recorded.items[0].kind != eventlog.TypeMessageCreated || u.recorded.items[1].kind != eventlog.TypeTaskUpdated {
				t.Fatalf("required checkpoint failure must surface one durable failed receipt: task=%+v err=%v entries=%+v", task, err, u.recorded.items)
			}
		})
	}
}

func TestUnitBatchedTaskDispatchReceiptAndCheckpointFailuresRollback(t *testing.T) {
	for _, failurePoint := range []string{"start receipt", "dispatch checkpoint"} {
		t.Run(failurePoint, func(t *testing.T) {
			u := taskUnitFixture(t)
			u.events = &unitBatchTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded}
			task := unitTaskRow("dispatch", coretask.StatusQueued)
			task.SessionID = "session"
			task.Steps = []coretask.Step{{ID: "first", Title: "读取", Status: "pending"}}
			u.mock.ExpectQuery("SELECT id, task_id, seq, title, status, summary, fail_reason, started_at, finished_at FROM task_steps").
				WithArgs(task.ID).WillReturnRows(unitRows("id task seq title status summary reason started finished",
				[]driver.Value{"first", task.ID, 1, "读取", "pending", "", "", int64(0), int64(0)}))
			u.mock.ExpectQuery("SELECT step_id, COUNT\\(\\*\\) FROM task_traces").WithArgs(task.ID).
				WillReturnRows(unitRows("step_id count"))
			u.mock.ExpectBegin()
			u.readTask(task)
			u.mock.ExpectExec("UPDATE tasks SET status=\\?,progress=\\?,report_message_id=\\?").
				WithArgs("running", 5, sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, task.Attempt).
				WillReturnResult(sqlmock.NewResult(0, 1))
			if failurePoint == "start receipt" {
				u.mock.ExpectExec("INSERT INTO messages").
					WithArgs(sqlmock.AnyArg(), task.SessionID, sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, task.WorkflowID, sqlmock.AnyArg()).
					WillReturnError(errors.New("receipt write failed"))
			} else {
				u.mock.ExpectExec("INSERT INTO messages").
					WithArgs(sqlmock.AnyArg(), task.SessionID, sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, task.WorkflowID, sqlmock.AnyArg()).
					WillReturnResult(sqlmock.NewResult(1, 1))
				u.mock.ExpectExec("INSERT OR IGNORE INTO runtime_checkpoints").
					WithArgs(sqlmock.AnyArg(), task.ID, task.Attempt, sqlmock.AnyArg(), sqlmock.AnyArg(), "dispatch", sqlmock.AnyArg()).
					WillReturnError(errors.New("checkpoint write failed"))
			}
			u.mock.ExpectRollback()

			step, ready, eventsWritten, err := u.beginTaskDispatch(u.ctx, &task, 5)
			if err == nil || ready || eventsWritten || step != nil || task.Status != coretask.StatusQueued ||
				task.StartedAt != 0 || task.ReportMessageID != "" || len(u.recorded.items) != 0 {
				t.Fatalf("%s failure must roll back all dispatch state: task=%+v step=%+v ready=%t events=%t err=%v entries=%+v",
					failurePoint, task, step, ready, eventsWritten, err, u.recorded.items)
			}
		})
	}
}
