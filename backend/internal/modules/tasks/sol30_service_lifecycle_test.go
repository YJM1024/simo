package tasks

import (
	"context"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"simo/internal/platform/clock"
)

func TestUnitTaskModuleStartSchedulesStandaloneQueueAndStopsDeadlineWorker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := taskUnitFixture(t)
		u.cancel()
		standalone := unitTaskRow("queued", coretask.StatusQueued)
		standalone.Attempt = 3
		workflowMember := unitTaskRow("member", coretask.StatusQueued)
		workflowMember.WorkflowID = "workflow"
		u.mock.ExpectQuery("FROM tasks WHERE status IN").WithoutArgs().WillReturnRows(taskRows())
		u.mock.ExpectQuery("SELECT id FROM workflows WHERE status = 'running'").WithoutArgs().WillReturnRows(unitRows("id"))
		u.mock.ExpectQuery("FROM tasks WHERE .*waiting_reason='' AND .*status='queued'").WithoutArgs().
			WillReturnRows(taskRows(standalone, workflowMember))
		due := unitTaskRow("deadline", coretask.StatusRunning)
		due.DeadlineAt = 15
		const interval = 30 * time.Second
		reminderAt := clock.NowUnixMilli() + interval.Milliseconds()
		u.mock.ExpectQuery("deadline_at > 0 AND deadline_reminded_at = 0 AND deadline_at <=").WithArgs(reminderAt).
			WillReturnRows(taskRows(due))
		u.mock.ExpectBegin()
		u.mock.ExpectExec("UPDATE tasks SET deadline_reminded_at").WithArgs(reminderAt, due.ID, due.Attempt, due.Status, due.DeadlineAt).
			WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectCommit()

		if err := u.Start(nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		u.mu.Lock()
		scheduled := u.active[standalone.ID]
		activeCount := len(u.active)
		u.mu.Unlock()
		if scheduled == nil || scheduled.attempt != standalone.Attempt || activeCount != 1 {
			t.Fatalf("active workers = %d, standalone = %+v", activeCount, scheduled)
		}

		time.Sleep(interval)
		synctest.Wait()
		if len(u.recorded.items) != 1 || u.recorded.items[0].kind != eventlog.TypeTaskReminder ||
			u.recorded.items[0].payload["taskId"] != due.ID || u.recorded.items[0].payload["displayStatus"] != "running" {
			t.Fatalf("reminders = %+v", u.recorded.items)
		}

		if err := u.Stop(u.ctx); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if u.active[standalone.ID] != nil || u.Module.ctx.Err() != context.Canceled {
			t.Fatalf("stopped worker = %+v, context = %v", u.active[standalone.ID], u.Module.ctx.Err())
		}
		time.Sleep(31 * time.Second)
		synctest.Wait()
		if len(u.recorded.items) != 1 {
			t.Fatalf("events after stop = %+v", u.recorded.items)
		}
	})
}

func TestUnitTaskModuleStopCancelsWorkersBeforeReturningCallerCancellation(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("work", coretask.StatusRunning)
	workerCtx := sol30FinishedWorker(u, task)
	u.wg.Add(1)
	defer u.wg.Done()
	stopCtx, cancel := context.WithCancel(u.ctx)
	cancel()
	if err := u.Stop(stopCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("stop returned %v", err)
	}
	if workerCtx.Err() != context.Canceled || u.Module.ctx.Err() != context.Canceled {
		t.Fatalf("worker context %v, module context %v", workerCtx.Err(), u.Module.ctx.Err())
	}
	u.quiet(t)
}

func TestUnitTaskModuleKeepsNewerActiveAttemptWhenStaleDispatchArrives(t *testing.T) {
	u := taskUnitFixture(t)
	u.cancel()
	u.Module.ctx = nil
	task := unitTaskRow("work", coretask.StatusRunning)
	task.Attempt = 4
	workerCtx := sol30FinishedWorker(u, task)
	current := u.active[task.ID]
	u.startAttempt(task.ID, 3)
	if workerCtx.Err() != nil || u.active[task.ID] != current || current.attempt != 4 {
		t.Fatalf("stale dispatch changed active attempt: %+v, context %v", u.active[task.ID], workerCtx.Err())
	}
	u.quiet(t)
}

func TestUnitQueuedRecoveryDoesNotDispatchWhenPersistedRowsCannotBeRead(t *testing.T) {
	for _, tc := range []string{"query failed", "bad row after valid task"} {
		t.Run(tc, func(t *testing.T) {
			u := taskUnitFixture(t)
			queued := u.mock.ExpectQuery("FROM tasks WHERE .*waiting_reason='' AND .*status='queued'").WithoutArgs()
			if tc == "query failed" {
				queued.WillReturnError(errors.New("queue unavailable"))
			} else {
				first := unitTaskRow("must-not-start", coretask.StatusQueued)
				rows := taskRows(first).AddRow(make([]driver.Value, len(strings.Fields(unitTaskCols)))...)
				queued.WillReturnRows(rows)
			}
			u.scheduleQueued()
			if len(u.active) != 0 {
				t.Fatalf("unexpected workers = %+v", u.active)
			}
			u.quiet(t)
		})
	}
}

func TestUnitTaskModuleUsesIndependentBudgetDefaults(t *testing.T) {
	for _, tc := range []struct {
		name, steps, tokens   string
		wantSteps, wantTokens int
	}{
		{"configured", " 20 ", "45000", 20, 45000},
		{"invalid step count", "ten", "15000", defaultBudgetSteps, 15000},
		{"nonpositive token count", "2", "0", 2, defaultBudgetTokens},
		{"blank", "", " ", defaultBudgetSteps, defaultBudgetTokens},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SIMO_TASK_MAX_STEPS", tc.steps)
			t.Setenv("SIMO_TASK_MAX_TOKENS", tc.tokens)
			u := taskUnitFixture(t)
			if u.MaxSteps != tc.wantSteps || u.MaxTokens != tc.wantTokens {
				t.Fatalf("budget = %d steps, %d tokens", u.MaxSteps, u.MaxTokens)
			}
			u.quiet(t)
		})
	}
}
