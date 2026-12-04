package tasks

import (
	"context"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func unitPrepareCancelTask(t *testing.T, u *taskUnit, task coretask.Task) context.Context {
	t.Helper()
	u.events = &unitPreparedTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded}
	u.mock.ExpectBegin()
	u.readTask(task)
	u.mock.ExpectExec("UPDATE task_steps SET status='pending'").WithArgs(task.ID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.expectTaskSave(map[string]driver.Value{
		"id": task.ID, "attempt": task.Attempt, "status": "cancelled", "outcome": "cancelled",
		"summary": "用户停止", "progress": 0, "waiting_reason": "",
	}).WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectQuery("FROM task_artifacts").WithArgs(task.ID).WillReturnRows(sqlmock.NewRows([]string{"id", "task", "name", "mime", "size", "created"}))
	u.mock.ExpectExec("UPDATE tasks SET end_message_id").WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, task.Attempt, "cancelled").
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectExec("INSERT INTO messages").WithArgs(sqlmock.AnyArg(), task.SessionID, sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, "", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	u.mock.ExpectCommit()
	return context.WithValue(u.ctx, taskExecutorSelectionKey{}, taskExecutorSelection{taskID: task.ID, executor: "agent:simo"})
}

func TestUnitSelfCancelPreparedStateAndEventsShareOneOrderedCommit(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("prepared-cancel", coretask.StatusRunning)
	task.ExecutorAgentID = ""
	task.Progress = 60
	task.Steps = []coretask.Step{{ID: "done", Status: "done"}, {ID: "active", Status: "running"}}
	task.Phases = []coretask.Phase{{ID: "phase", Status: "running"}}
	ctx := unitPrepareCancelTask(t, u, task)
	got, changed, err := u.stopTaskState(ctx, task.ID, task.Attempt, coretask.StatusCancelled, "用户停止")
	if err != nil || !changed || got.Status != coretask.StatusCancelled || got.Outcome != "cancelled" || got.EndMessageID == "" ||
		got.Steps[0].Status != "done" || got.Steps[1].Status != "pending" || got.Phases[0].Status != "pending" {
		t.Fatalf("prepared terminal task = %+v changed=%v err=%v", got, changed, err)
	}
	probe := u.events.(*unitPreparedTaskEvents)
	want := []string{eventlog.TypeTaskUpdated, eventlog.TypeTaskReport, eventlog.TypeTaskProgress, eventlog.TypeMessageCreated, eventlog.TypeTaskUpdated}
	if len(probe.recorded.items) != len(want) {
		t.Fatalf("atomic cancel entries = %+v", probe.recorded.items)
	}
	for i, kind := range want {
		if probe.recorded.items[i].kind != kind {
			t.Fatalf("cancel entry order[%d]=%s, want %s", i, probe.recorded.items[i].kind, kind)
		}
	}
	status := probe.recorded.items[0].payload
	report := probe.recorded.items[1].payload
	receipt := probe.recorded.items[3].payload
	terminal := probe.recorded.items[4].payload
	if status["status"] != "cancelled" || report["status"] != "cancelled" || report["executorAgentId"] != "agent:simo" ||
		receipt["messageId"] != got.EndMessageID || terminal["endMessageId"] != got.EndMessageID || terminal["executorAgentId"] != "agent:simo" {
		t.Fatalf("ordered cancel batch lost status/executor/receipt fields: %+v", probe.recorded.items)
	}
}

func TestUnitSelfCancelPreparedIgnoresStaleAndTerminalAttempts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status string
		stored int
		asked  int
	}{
		{name: "newer attempt owns task", status: coretask.StatusRunning, stored: 2, asked: 1},
		{name: "terminal task already has receipt", status: coretask.StatusCancelled, stored: 1, asked: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("prepared-stale", tc.status)
			task.Attempt = tc.stored
			u.events = &unitPreparedTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded}
			u.mock.ExpectBegin()
			u.readTask(task)
			u.mock.ExpectCommit()
			ctx := context.WithValue(u.ctx, taskExecutorSelectionKey{}, taskExecutorSelection{taskID: task.ID, executor: "agent:simo"})
			got, changed, err := u.stopTaskState(ctx, task.ID, tc.asked, coretask.StatusCancelled, "用户停止")
			if err != nil || changed || got.Attempt != tc.stored {
				t.Fatalf("stale or terminal cancel changed task: %+v changed=%v err=%v", got, changed, err)
			}
			if entries := u.recorded.items; len(entries) != 0 {
				t.Fatalf("stale or terminal request emitted duplicate events: %+v", entries)
			}
		})
	}
}

func TestUnitSelfCancelPreparedRollbackAndPostCommitFlushSemantics(t *testing.T) {
	t.Run("state write rollback", func(t *testing.T) {
		u := taskUnitFixture(t)
		task := unitTaskRow("prepared-rollback", coretask.StatusRunning)
		u.events = &unitPreparedTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded}
		u.mock.ExpectBegin()
		u.readTask(task)
		u.mock.ExpectExec("UPDATE task_steps SET status='pending'").WithArgs(task.ID).WillReturnError(errors.New("step fence write failed"))
		u.mock.ExpectRollback()
		ctx := context.WithValue(u.ctx, taskExecutorSelectionKey{}, taskExecutorSelection{taskID: task.ID, executor: "agent:simo"})
		_, changed, err := u.stopTaskState(ctx, task.ID, task.Attempt, coretask.StatusCancelled, "用户停止")
		if err == nil || changed || len(u.recorded.items) != 0 {
			t.Fatalf("failed state transaction was reported as cancelled: changed=%v events=%+v err=%v", changed, u.recorded.items, err)
		}
	})
	t.Run("durable commit with flush error", func(t *testing.T) {
		u := taskUnitFixture(t)
		task := unitTaskRow("prepared-flush", coretask.StatusRunning)
		ctx := unitPrepareCancelTask(t, u, task)
		probe := u.events.(*unitPreparedTaskEvents)
		probe.flushErr = errors.New("post-commit checkpoint unavailable")
		got, changed, err := u.stopTaskState(ctx, task.ID, task.Attempt, coretask.StatusCancelled, "用户停止")
		if err != nil || !changed || got.EndMessageID == "" || len(probe.recorded.items) != 5 {
			t.Fatalf("post-commit flush error lost its durable cancel result: task=%+v changed=%v entries=%d err=%v", got, changed, len(probe.recorded.items), err)
		}
	})
}

func TestUnitWaitAttemptUntilHonorsReadyAndExpiredDeadlines(t *testing.T) {
	done := make(chan struct{})
	close(done)
	if !waitAttemptUntil(done, time.Now().Add(time.Second)) {
		t.Fatal("already stopped attempt was not observed")
	}
	blocked := make(chan struct{})
	if waitAttemptUntil(blocked, time.Now().Add(-time.Millisecond)) {
		t.Fatal("unfinished attempt was treated as stopped after its deadline")
	}
}
