package tasks

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

type dependencyWakeEventFailure struct{}

func (dependencyWakeEventFailure) Append(context.Context, string, any) (eventlog.Event, error) {
	return eventlog.Event{}, errors.New("event append failed")
}

func (dependencyWakeEventFailure) AppendWith(context.Context, []eventlog.Entry, func(*sql.Tx) error) ([]eventlog.Event, error) {
	return nil, errors.New("atomic event transaction failed")
}

func TestUnitDependencyWakeDoesNotDispatchWhenAtomicEventWriteFails(t *testing.T) {
	u := taskUnitFixture(t)
	u.events = dependencyWakeEventFailure{}
	task := unitTaskRow("dependent", "pending")
	task.WaitingReason, task.Attempt = WaitingDependency, 2
	u.triggerConvAttempt(u.ctx, task, false, 1, []string{"status", "waitingReason", "triggerCount"})

	u.mu.Lock()
	active := u.active[task.ID]
	u.mu.Unlock()
	if active != nil {
		t.Fatalf("dependency work started after its atomic state/event write failed: %+v", active)
	}
}

func TestUnitCompletedStepsUseOneOrderedDurableEventBatch(t *testing.T) {
	u := taskUnitFixture(t)
	u.events = &unitBatchTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded}
	task := unitTaskRow("task-1", "done")
	steps := []ConvStep{
		{ID: "step-1", Seq: 1, Title: "先一步", Status: "done", Summary: "one", FinishedAt: 101},
		{ID: "step-2", Seq: 2, Title: "后一步", Status: "done", Summary: "two", FinishedAt: 102},
		{ID: "step-3", Seq: 3, Title: "最后一步", Status: "done", Summary: "three", FinishedAt: 103},
	}
	u.mock.ExpectBegin()
	u.mock.ExpectCommit()
	u.emitStepEvents(u.ctx, task, steps)

	if len(u.recorded.items) != len(steps) {
		t.Fatalf("batched event count=%d, want %d: %+v", len(u.recorded.items), len(steps), u.recorded.items)
	}
	for i, step := range steps {
		event := u.recorded.items[i]
		if event.kind != eventlog.TypeTaskStep || event.payload["taskId"] != task.ID ||
			event.payload["attempt"] != task.Attempt ||
			event.payload["stepId"] != step.ID || event.payload["seq"] != step.Seq ||
			event.payload["title"] != step.Title || event.payload["status"] != "done" ||
			event.payload["summary"] != step.Summary || event.payload["finishedAt"] != step.FinishedAt {
			t.Fatalf("event %d lost step order or fields: %+v, step=%+v", i, event, step)
		}
	}
	if err := u.mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUnitCompletedStepBatchFailureFallsBackToCompleteOrderedEvents(t *testing.T) {
	u := taskUnitFixture(t)
	batchErr := errors.New("event transaction unavailable")
	u.events = &unitBatchTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded, failure: batchErr}
	task := unitTaskRow("task-1", "done")
	steps := []ConvStep{{ID: "step-1", Seq: 1, Status: "done"}, {ID: "step-2", Seq: 2, Status: "done"}}
	u.emitStepEvents(u.ctx, task, steps)
	if len(u.recorded.items) != len(steps) {
		t.Fatalf("transient atomic failure did not recover every step event: %+v", u.recorded.items)
	}
	for i, step := range steps {
		if u.recorded.items[i].kind != eventlog.TypeTaskStep || u.recorded.items[i].payload["stepId"] != step.ID {
			t.Fatalf("fallback changed event order or identity: %+v", u.recorded.items)
		}
	}
}

func TestUnitCompletedStepBatchAndFallbackFailureEmitsNoPartialEvents(t *testing.T) {
	u := taskUnitFixture(t)
	u.events = dependencyWakeEventFailure{}
	task := unitTaskRow("task-1", "done")
	steps := []ConvStep{{ID: "step-1", Seq: 1, Status: "done"}, {ID: "step-2", Seq: 2, Status: "done"}}
	u.emitStepEvents(u.ctx, task, steps)
	if len(u.recorded.items) != 0 {
		t.Fatalf("failed batch and individual writes published partial events: %+v", u.recorded.items)
	}
}

func TestUnitBatchedDependencyWakePersistsQueuedReleaseAndRejectsDuplicate(t *testing.T) {
	u := taskUnitFixture(t)
	u.events = &unitBatchTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded}
	u.cancel()
	observed := unitTaskRow("dependent", "pending")
	observed.Attempt, observed.WaitingReason = 2, WaitingDependency
	u.mock.ExpectBegin()
	u.readTask(observed)
	u.expectTaskSave(map[string]driver.Value{
		"id": observed.ID, "attempt": observed.Attempt, "status": "queued",
		"trigger_count": observed.TriggerCount + 1, "waiting_reason": "", "waiting_since": int64(0),
	}).WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectCommit()
	queued := observed
	queued.Status, queued.WaitingReason = "queued", ""
	queued.TriggerCount++
	queued.UpdatedAt++
	u.mock.ExpectBegin()
	u.readTask(queued)
	u.mock.ExpectRollback()

	changed := []string{"status", "waitingReason", "triggerCount"}
	u.triggerConvAttempt(u.ctx, observed, false, 1, changed)
	u.triggerConvAttempt(u.ctx, observed, false, 1, changed)
	u.wg.Wait()
	if len(u.recorded.items) != 1 || u.recorded.items[0].kind != eventlog.TypeTaskUpdated ||
		u.recorded.items[0].payload["status"] != "queued" || u.recorded.items[0].payload["triggerCount"] != 1 {
		t.Fatalf("atomic dependency release did not persist one queued transition: %+v", u.recorded.items)
	}
}

func TestUnitBatchedEachWakeResetsOnlyTheNextAttempt(t *testing.T) {
	u := taskUnitFixture(t)
	u.events = &unitBatchTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded}
	u.cancel()
	observed := unitTaskRow("each", "done")
	observed.Attempt, observed.TriggerCount, observed.EndMessageID = 2, 1, "receipt"
	observed.Progress = 100
	u.mock.ExpectBegin()
	u.readTask(observed)
	u.mock.ExpectExec("UPDATE task_steps SET status='pending'").WithArgs(observed.ID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.expectTaskSave(map[string]driver.Value{
		"id": observed.ID, "attempt": observed.Attempt + 1, "status": "queued",
		"trigger_count": observed.TriggerCount + 1, "waiting_reason": "", "progress": 0,
		"report_message_id": "", "end_message_id": "", "started_at": int64(0), "finished_at": int64(0),
	}).WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectCommit()

	u.triggerConvAttempt(u.ctx, observed, true, 1, []string{"status", "attempt", "triggerCount"})
	u.wg.Wait()
	if len(u.recorded.items) != 1 || u.recorded.items[0].kind != eventlog.TypeTaskUpdated ||
		u.recorded.items[0].payload["status"] != "queued" || u.recorded.items[0].payload["attempt"] != 3 ||
		u.recorded.items[0].payload["triggerCount"] != 2 {
		t.Fatalf("each wake did not reset exactly one queued attempt: %+v", u.recorded.items)
	}
}

func TestUnitTaskRetryOwnershipAndRollback(t *testing.T) {
	for _, scenario := range []string{"failed", "cancelled", "interrupted", "running", "done", "older attempt", "step reset fails", "write fails"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			old := unitTaskRow("source", "failed")
			switch scenario {
			case "running", "done", "cancelled", "interrupted":
				old.Status = scenario
			}
			old.Attempt = 3
			old.Progress = 46
			old.Summary = "最后进展"
			old.Outcome = "failed"
			old.FailReason = "停机"
			old.ReportMessageID = "old-start"
			old.EndMessageID = "old-end"
			old.WaitingReason = WaitingResource
			old.StartedAt = 21
			old.FinishedAt = 91
			old.Steps = []coretask.Step{{ID: "save", Status: "failed"}}
			old.Phases = []coretask.Phase{{ID: "report", Status: "running"}}
			old.BudgetJSON = `{"maxTokens":2500,"maxSteps":12,"usedTokens":1100,"usedSteps":5}`
			previous := old.Attempt
			if scenario == "older attempt" {
				previous--
			}
			u.mock.ExpectBegin()
			u.readTask(old)
			fixtureErr := errors.New("write interrupted")
			if scenario == "older attempt" || old.Status == "running" || old.Status == "done" {
				u.mock.ExpectRollback()
			} else {
				u.mock.ExpectQuery("SELECT count.*FROM task_steps").WithArgs(old.ID).WillReturnRows(unitRows("count", []driver.Value{2}))
				reset := u.mock.ExpectExec("UPDATE task_steps SET status='pending'").WithArgs(old.ID)
				if scenario == "step reset fails" {
					reset.WillReturnError(fixtureErr)
					u.mock.ExpectRollback()
				} else {
					reset.WillReturnResult(sqlmock.NewResult(0, 2))
					q := u.expectTaskSave(map[string]driver.Value{"id": old.ID, "session_id": old.SessionID, "attempt": 4, "status": "queued", "progress": 0, "end_message_id": "", "report_message_id": "", "outcome": "", "fail_reason": "", "waiting_reason": ""})
					if scenario == "write fails" {
						q.WillReturnError(fixtureErr)
						u.mock.ExpectRollback()
					} else {
						q.WillReturnResult(sqlmock.NewResult(0, 1))
						u.mock.ExpectCommit()
					}
				}
			}
			got, n, err := u.requeueAttempt(u.ctx, old.ID, previous)
			if scenario == "older attempt" || old.Status == "running" || old.Status == "done" {
				var ce *ConvError
				if !errors.As(err, &ce) || ce.Code != "task_state_conflict" || n != 0 {
					t.Fatal(got, n, err)
				}
				u.quiet(t)
				return
			}
			if scenario == "write fails" || scenario == "step reset fails" {
				if !errors.Is(err, fixtureErr) || got.ID != "" {
					t.Fatal(got, err)
				}
				u.quiet(t)
				return
			}
			if err != nil || got.Attempt != 4 || n != 2 || got.Status != "queued" || got.Steps[0].ID != "save" || got.Steps[0].Status != "pending" || got.Phases[0].Status != "pending" || got.StartedAt != 0 || got.FinishedAt != 0 || got.EndMessageID != "" || got.ReportMessageID != "" {
				t.Fatal(got, n, err)
			}
			budget := u.budgetFor(got)
			if budget["usedTokens"] != float64(0) || budgetInt(budget, "maxTokens", -1) != 2500 {
				t.Fatal(budget)
			}
			if len(u.recorded.items) != 2 || u.recorded.items[0].kind != eventlog.TypeTaskUpdated || u.recorded.items[0].payload["attempt"] != 4 || u.recorded.items[1].kind != eventlog.TypeTaskProgress {
				t.Fatal(u.recorded.items)
			}
		})
	}
}

func TestUnitTaskResumeSelectsUnfinishedStepAndExtendsOneWindow(t *testing.T) {
	for _, scenario := range []string{"with step", "older task without rows", "wrong wait", "terminal", "stale step", "write failure", "large note", "missing"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			old := unitTaskRow("budget", "running")
			old.WaitingReason = WaitingResource
			old.Outcome = "budget_exceeded"
			old.TriggerCount = 3
			old.Progress = 50
			old.BudgetJSON = `{"maxTokens":200,"maxSteps":3,"usedTokens":200,"usedSteps":1}`
			old.Steps = []coretask.Step{{ID: "complete", Status: "done"}, {ID: "continue", Status: "pending"}}
			failure := errors.New("step inaccessible")
			if scenario == "large note" {
				_, _, err := u.ResumeConv(u.ctx, old.ID, string(make([]rune, 201)))
				var ce *ConvError
				if !errors.As(err, &ce) || ce.Code != "invalid_argument" {
					t.Fatal(err)
				}
				u.quiet(t)
				return
			}
			if scenario == "wrong wait" {
				old.WaitingReason = WaitingConfirmation
			}
			if scenario == "terminal" {
				old.Status = "cancelled"
			}
			u.mock.ExpectBegin()
			if scenario == "missing" {
				u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs(old.ID).WillReturnRows(taskRows())
			} else {
				u.readTask(old)
			}
			switch scenario {
			case "missing", "wrong wait", "terminal":
				u.mock.ExpectRollback()
			default:
				next := u.mock.ExpectQuery("SELECT id FROM task_steps").WithArgs(old.ID)
				if scenario == "stale step" {
					next.WillReturnError(failure)
					u.mock.ExpectRollback()
					break
				}
				if scenario == "older task without rows" {
					next.WillReturnRows(unitRows("id"))
				} else {
					next.WillReturnRows(unitRows("id", []driver.Value{"continue"}))
					u.mock.ExpectExec("UPDATE task_steps SET status='running'").WithArgs(sqlmock.AnyArg(), old.ID, "continue").WillReturnResult(sqlmock.NewResult(0, 1))
				}
				q := u.expectTaskSave(map[string]driver.Value{"id": old.ID, "status": "running", "attempt": old.Attempt, "progress": 50, "trigger_count": 4, "waiting_reason": "", "outcome": ""})
				if scenario == "write failure" {
					q.WillReturnError(failure)
					u.mock.ExpectRollback()
				} else {
					q.WillReturnResult(sqlmock.NewResult(0, 1))
					u.mock.ExpectCommit()
				}
			}
			got, step, err := u.ResumeConv(u.ctx, old.ID, "补足额度")
			switch scenario {
			case "missing", "wrong wait", "terminal":
				var ce *ConvError
				if !errors.As(err, &ce) || (scenario == "missing" && ce.Code != "task_not_found") || (scenario != "missing" && ce.Code != "task_state_conflict") {
					t.Fatal(got, err)
				}
				u.quiet(t)
			case "stale step", "write failure":
				if !errors.Is(err, failure) || got.ID != "" {
					t.Fatal(got, err)
				}
				u.quiet(t)
			default:
				if err != nil || got.ID != old.ID || got.TriggerCount != 4 || got.Attempt != old.Attempt || got.Steps[0].Status != "done" || got.WaitingReason != "" || got.Outcome != "" {
					t.Fatal(got, err)
				}
				if scenario == "with step" && (step != "continue" || got.Steps[1].Status != "running") {
					t.Fatal(step, got.Steps)
				}
				if scenario == "older task without rows" && step != "" {
					t.Fatal(step)
				}
				if budget := u.budgetFor(got); budget["usedTokens"] != float64(0) || budgetInt(budget, "maxTokens", 0) <= 200 {
					t.Fatal(budget)
				}
				if len(u.recorded.items) != 1 || u.recorded.items[0].payload["triggerCount"] != 4 {
					t.Fatal(u.recorded.items)
				}
			}
		})
	}
}

func TestUnitTaskDependencyJoinsRespectEachReceiptAndWaitingReason(t *testing.T) {
	for _, c := range []struct {
		name, mode, status, waiting, end string
		count                            int
		upstream                         []string
		start, reset                     bool
	}{
		{"all incomplete", "all", "pending", WaitingDependency, "", 0, []string{"done", "failed"}, false, false},
		{"all ready", "", "pending", WaitingDependency, "", 0, []string{"done", "done"}, true, false},
		{"any ready", "any", "pending", WaitingDependency, "", 0, []string{"done", "queued"}, true, false},
		{"first none", "first", "pending", WaitingDependency, "", 0, []string{"queued", "running"}, false, false},
		{"first done", "first", "pending", WaitingDependency, "", 0, []string{"done"}, true, false},
		{"each stale", "each", "pending", WaitingDependency, "", 1, []string{"done", "pending"}, false, false},
		{"each newer", "each", "pending", WaitingDependency, "", 1, []string{"done", "done"}, true, true},
		{"each receipt absent", "", "done", "", "", 1, nil, false, false},
		{"each complete", "each", "done", "", "receipt", 1, []string{"done", "done"}, true, true},
		{"each consumed", "each", "done", "", "receipt", 2, []string{"done", "done"}, false, false},
		{"no replay all", "all", "done", "", "receipt", 0, []string{"done"}, false, false},
		{"confirmation", "", "running", WaitingConfirmation, "", 0, nil, false, false},
		{"cancelled", "", "cancelled", WaitingDependency, "", 0, nil, false, false},
		{"missing edges", "", "pending", WaitingDependency, "", 0, []string{}, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("dep", c.status)
			task.WaitingReason = c.waiting
			task.TriggerCount = c.count
			task.EndMessageID = c.end
			task.Attempt = 2
			task.Progress = 33
			u.readTask(task)
			if c.upstream != nil {
				rows := unitRows("id mode status")
				for _, state := range c.upstream {
					rows.AddRow("up", c.mode, state)
				}
				u.mock.ExpectQuery("SELECT d.dep_id").WithArgs(task.ID).WillReturnRows(rows)
			}
			if c.start {
				u.mock.ExpectBegin()
				u.readTask(task)
				fields := map[string]driver.Value{"id": task.ID, "attempt": task.Attempt, "status": "queued", "trigger_count": c.count + 1, "waiting_reason": "", "progress": 33}
				if c.reset {
					fields["attempt"] = task.Attempt + 1
					fields["status"] = "queued"
					fields["end_message_id"] = ""
					fields["progress"] = 0
					u.mock.ExpectExec("UPDATE task_steps SET status='pending'").WithArgs(task.ID).WillReturnResult(sqlmock.NewResult(0, 1))
				}
				u.expectTaskSave(fields).WillReturnResult(sqlmock.NewResult(0, 1))
				u.mock.ExpectCommit()
			}
			u.markDependencyReady(u.ctx, task.ID)
			if !c.start {
				u.quiet(t)
				return
			}
			if len(u.recorded.items) != 1 || u.recorded.items[0].kind != eventlog.TypeTaskUpdated || u.recorded.items[0].payload["triggerCount"] != c.count+1 {
				t.Fatal(u.recorded.items)
			}
			u.mu.Lock()
			active := u.active[task.ID]
			u.mu.Unlock()
			if active == nil || active.attempt != task.Attempt+btoi(c.reset) {
				t.Fatal(active)
			}
		})
	}
}
func btoi(y bool) int {
	if y {
		return 1
	}
	return 0
}

func TestUnitTaskCancellationPicksCurrentAttemptAndPreservesCompletedWork(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("stop", "running")
	task.Progress = 60
	task.WaitingReason = WaitingResource
	task.Steps = []coretask.Step{{ID: "first", Status: "done"}, {ID: "second", Status: "running"}}
	task.Phases = []coretask.Phase{{ID: "p", Status: "running"}}
	u.mock.ExpectBegin()
	u.readTask(task)
	u.mock.ExpectExec("UPDATE task_steps SET status='pending'").WithArgs(task.ID).WillReturnResult(sqlmock.NewResult(0, 1))
	u.expectTaskSave(map[string]driver.Value{"id": task.ID, "status": "cancelled", "outcome": "cancelled", "summary": "用户停止", "progress": 0, "waiting_reason": "", "attempt": 1}).WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectQuery("FROM task_artifacts").WithArgs(task.ID).WillReturnRows(unitRows("id task name mime size created"))
	u.mock.ExpectExec("UPDATE tasks SET end_message_id").WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, 1, "cancelled").WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectExec("INSERT INTO messages").WithArgs(sqlmock.AnyArg(), task.SessionID, sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, "", sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	u.mock.ExpectCommit()
	u.mock.ExpectQuery("SELECT id FROM workflows").WithArgs("").WillReturnRows(unitRows("id"))
	got, changed, err := u.stopTaskState(u.ctx, task.ID, 1, "cancelled", "用户停止")
	if err != nil || !changed || got.EndMessageID == "" || got.Steps[0].Status != "done" || got.Steps[1].Status != "pending" || got.Phases[0].Status != "pending" || got.FinishedAt <= 0 {
		t.Fatal(got, changed, err)
	}
	kinds := make([]string, 0)
	for _, ev := range u.recorded.items {
		kinds = append(kinds, ev.kind)
	}
	if !slices.Contains(kinds, eventlog.TypeMessageCreated) || !slices.Contains(kinds, eventlog.TypeTaskReport) {
		t.Fatal(kinds)
	}
	other := taskUnitFixture(t)
	for _, c := range []struct {
		status, requested string
		wantAttempt       int
	}{{"running", "cancelled", 2}, {"cancelled", "cancelled", 1}, {"queued", "interrupted", 1}} {
		task.Status = c.status
		other.mock.ExpectBegin()
		other.readTask(task)
		other.mock.ExpectCommit()
		_, changed, err := other.stopTaskState(other.ctx, task.ID, c.wantAttempt, c.requested, "stale")
		if err != nil || changed {
			t.Fatal(c, changed, err)
		}
	}
	other.quiet(t)
	// An already elapsed deadline still cancels the right active handle, without waiting.
	oldCalled, currentCalled := false, false
	other.active["old"] = &attemptHandle{attempt: 2, cancel: func() { oldCalled = true }}
	other.active["now"] = &attemptHandle{attempt: 1, cancel: func() { currentCalled = true }}
	other.stopAttemptWithin("old", 1, time.Time{})
	other.stopAttemptWithin("now", 1, time.Time{})
	if oldCalled || !currentCalled {
		t.Fatal(oldCalled, currentCalled)
	}
}
