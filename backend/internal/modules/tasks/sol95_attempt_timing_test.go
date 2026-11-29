package tasks

import (
	"context"
	"database/sql/driver"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func TestUnitTaskCancellationSharesOneDeadlineAcrossAttempts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := taskUnitFixture(t)
		actors := make(map[string]context.Context)
		for _, id := range []string{"source", "dependent"} {
			ctx, cancel := context.WithCancel(u.ctx)
			actors[id] = ctx
			u.active[id] = &attemptHandle{attempt: 1, cancel: cancel, done: make(chan struct{})}
		}
		start := time.Now()
		deadline := start.Add(5 * time.Second)
		u.stopAttemptWithin("source", 1, deadline)
		if time.Now().Sub(start) != 5*time.Second || actors["source"].Err() != context.Canceled ||
			actors["dependent"].Err() != nil {
			t.Fatalf("first cancellation waited %v, source=%v, dependent=%v", time.Since(start),
				actors["source"].Err(), actors["dependent"].Err())
		}
		u.stopAttemptWithin("dependent", 1, deadline)
		if time.Now().Sub(start) != 5*time.Second || actors["dependent"].Err() != context.Canceled {
			t.Fatalf("shared deadline waited %v, dependent=%v", time.Since(start), actors["dependent"].Err())
		}
		u.quiet(t)
	})
}

func TestUnitNewerTaskAttemptCancelsOldWorkerWithoutRemovingItsReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := taskUnitFixture(t)
		u.startAttempt("same", 2)
		u.mu.Lock()
		first := u.active["same"]
		u.mu.Unlock()
		if first == nil || first.attempt != 2 {
			t.Fatalf("initial attempt = %+v", first)
		}
		synctest.Wait()
		u.startAttempt("same", 3)
		synctest.Wait()
		select {
		case <-first.done:
		default:
			t.Fatal("older attempt did not exit")
		}
		u.mu.Lock()
		next, count := u.active["same"], len(u.active)
		u.mu.Unlock()
		if count != 1 || next == nil || next.attempt != 3 {
			t.Fatalf("current attempt = %+v, active=%d", next, count)
		}
		if err := u.Stop(u.ctx); err != nil {
			t.Fatal(err)
		}
		if len(u.active) != 0 {
			t.Errorf("worker survived stop: %+v", u.active)
		}
		u.quiet(t)
	})
}

func TestUnitMockTaskCancellationDoesNotSaveCompletingStepAfterItWasInterrupted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := taskUnitFixture(t)
		u.StartDelay, u.RunDelay = 0, 2*time.Second
		task := unitTaskRow("interrupted", coretask.StatusRunning)
		task.Progress = 25
		task.Steps = []coretask.Step{{ID: "pending", PhaseID: "p", Title: "复核", Status: "pending"}}
		task.Phases = []coretask.Phase{{ID: "p", Title: "检查", Status: "pending"}}
		task.BudgetJSON = `{"maxSteps":4,"maxTokens":100,"usedSteps":0}`
		u.readTask(task)
		a := sqlmock.AnyArg()
		u.mock.ExpectBegin()
		u.mock.ExpectExec("INSERT OR IGNORE INTO runtime_checkpoints").WithArgs(a, task.ID, task.Attempt, a, a, "dispatch", a).
			WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectCommit()
		u.mock.ExpectBegin()
		u.expectScope(task, coretask.StatusRunning, task.Attempt, "")
		u.mock.ExpectExec("UPDATE task_steps SET status=.*WHERE task_id=. AND seq=. AND status<>").
			WithArgs("running", "running", a, "running", a, task.ID, 1, "running").WillReturnResult(sqlmock.NewResult(0, 1))
		u.expectTaskSave(map[string]driver.Value{"id": task.ID, "status": "running", "progress": task.Progress,
			"steps": `[{"id":"pending","phaseId":"p","title":"复核","status":"running"}]`}).WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectCommit()
		ctx, cancel := context.WithCancel(u.ctx)
		defer cancel()
		go func() {
			time.Sleep(time.Second)
			cancel()
		}()
		origin := time.Now()
		u.runAttempt(ctx, task.ID, task.Attempt)
		events := u.recorded.items
		if time.Since(origin) != time.Second || len(events) != 3 || events[1].kind != eventlog.TypeTaskProgress ||
			events[2].kind != eventlog.TypeTaskUpdated || events[2].payload["step"] != "pending" ||
			events[2].payload["status"] != coretask.StatusRunning {
			t.Fatalf("cancelled during step after %v, events %+v", time.Since(origin), events)
		}
	})
}
