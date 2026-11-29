package tasks

import (
	"context"
	"database/sql/driver"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func sol30FinishedWorker(u *taskUnit, task coretask.Task) context.Context {
	ctx, cancel := context.WithCancel(u.ctx)
	done := make(chan struct{})
	close(done)
	u.active[task.ID] = &attemptHandle{attempt: task.Attempt, cancel: cancel, done: done}
	return ctx
}

func sol30ExpectCancellation(u *taskUnit, task coretask.Task, status, reason string, progress int, activeStep string) {
	u.mock.ExpectBegin()
	u.readTask(task)
	if activeStep != "" {
		u.mock.ExpectQuery("SELECT id FROM task_steps WHERE task_id=.*status='running'").WithArgs(task.ID).
			WillReturnRows(unitRows("id", []driver.Value{activeStep}))
	}
	u.mock.ExpectExec("UPDATE task_steps SET status='pending'.*WHERE task_id=.*status='running'").WithArgs(task.ID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.expectTaskSave(map[string]driver.Value{
		"id": task.ID, "status": status, "outcome": status, "attempt": task.Attempt, "progress": progress,
		"summary": reason, "waiting_reason": "", "waiting_since": 0,
	}).WillReturnResult(sqlmock.NewResult(0, 1))
	u.expectTerminalNotice(task, status)
	u.mock.ExpectCommit()
	if activeStep != "" {
		sol30ExpectTrace(u, task.ID, activeStep, "interrupt", "", reason, 4)
	}
	u.mock.ExpectQuery("SELECT id FROM workflows").WithArgs(task.WorkflowID).WillReturnRows(unitRows("id"))
}

func TestUnitLegacyCancelChainReturnsSourceAndInterruptsOnlyTheRunningDescendant(t *testing.T) {
	u := taskUnitFixture(t)
	source := unitTaskRow("source", coretask.StatusRunning)
	source.Attempt, source.Progress = 2, 40
	child := unitTaskRow("child", coretask.StatusRunning)
	child.Progress = 32
	queued := unitTaskRow("wait", coretask.StatusPending)
	queued.WaitingReason = WaitingDependency
	upstream := unitTaskRow("upstream", coretask.StatusDone)
	source.DependsOn = []string{upstream.ID}
	sourceCtx := sol30FinishedWorker(u, source)
	childCtx := sol30FinishedWorker(u, child)
	queuedCtx := sol30FinishedWorker(u, queued)
	upstreamCtx := sol30FinishedWorker(u, upstream)

	sol30ExpectTaskDetail(u, source)
	u.readTask(source)
	u.mock.ExpectQuery("SELECT task_id FROM task_deps WHERE dep_id").WithArgs(source.ID).
		WillReturnRows(unitRows("id", []driver.Value{child.ID}, []driver.Value{queued.ID}))
	u.mock.ExpectQuery("SELECT task_id FROM task_deps WHERE dep_id").WithArgs(child.ID).
		WillReturnRows(unitRows("id", []driver.Value{queued.ID}))
	u.mock.ExpectQuery("SELECT task_id FROM task_deps WHERE dep_id").WithArgs(queued.ID).
		WillReturnRows(unitRows("id"))
	u.mock.ExpectQuery("SELECT id FROM tasks WHERE id IN").WithArgs(source.ID, child.ID, queued.ID).
		WillReturnRows(unitRows("id", []driver.Value{source.ID}, []driver.Value{child.ID}, []driver.Value{queued.ID}))
	u.readTask(source)
	sol30ExpectCancellation(u, source, "cancelled", "已取消", 0, "")
	u.readTask(child)
	sol30ExpectCancellation(u, child, "interrupted", "上游任务取消，执行中断", 32, "current")
	u.readTask(queued)
	cancelled := source
	cancelled.Status, cancelled.Outcome, cancelled.Progress, cancelled.EndMessageID = "cancelled", "cancelled", 0, "receipt"
	u.readTask(cancelled)

	got := sol30HTTP[sol30TaskResponse](t, u.Module, "POST", "/api/tasks/source/cancel?sessionId=owner&scope=chain", "", 200)
	if !got.OK || !got.Changed || !reflect.DeepEqual(got.Cancelled, []string{source.ID}) || got.Task == nil ||
		got.Task.ID != source.ID || got.Task.Status != coretask.StatusCancelled || got.Task.DisplayStatus != "failed" ||
		got.Task.EndMessageID != "receipt" {
		t.Fatalf("chain result = %+v, task = %+v", got, got.Task)
	}
	if sourceCtx.Err() != context.Canceled || childCtx.Err() != context.Canceled ||
		queuedCtx.Err() != nil || upstreamCtx.Err() != nil {
		t.Fatalf("executor contexts source=%v, child=%v, queued=%v, upstream=%v",
			sourceCtx.Err(), childCtx.Err(), queuedCtx.Err(), upstreamCtx.Err())
	}
	var traces, notices []unitTaskEvent
	for _, event := range u.recorded.items {
		switch event.kind {
		case eventlog.TypeTaskTrace:
			traces = append(traces, event)
		case eventlog.TypeMessageCreated:
			notices = append(notices, event)
		}
	}
	if len(traces) != 1 || traces[0].payload["taskId"] != child.ID || traces[0].payload["stepId"] != "current" ||
		traces[0].payload["category"] != "interrupt" {
		t.Errorf("interruption traces = %+v", traces)
	}
	if len(notices) != 2 || notices[0].payload["taskId"] != source.ID || notices[1].payload["taskId"] != child.ID {
		t.Errorf("terminal notices = %+v", notices)
	}
}

func TestUnitLegacyCancelClearsResourceWaitAndPreservesCompletedSteps(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("work", coretask.StatusRunning)
	task.Progress, task.WaitingReason, task.WaitingSince = 48, WaitingResource, 13
	task.Steps = []coretask.Step{{ID: "past", Title: "已完成", Status: "done"}, {ID: "current", Title: "正在执行", Status: "running"}}
	worker := sol30FinishedWorker(u, task)
	u.readTask(task)
	sol30ExpectCancellation(u, task, "cancelled", "已取消，保留已完成阶段", 0, "")

	got := sol30HTTP[sol30TaskResponse](t, u.Module, "POST", "/api/tasks/work/cancel", "", 200)
	if !got.OK || got.Task == nil || got.Task.Status != coretask.StatusCancelled || got.Task.WaitingReason != "" ||
		got.Task.WaitingSince != 0 || got.Task.EndMessageID == "" || len(got.Task.Steps) != 2 ||
		got.Task.Steps[0].Status != "done" || got.Task.Steps[1].Status != "pending" || worker.Err() != context.Canceled {
		t.Fatalf("cancelled result = %+v, task = %+v, worker = %v", got, got.Task, worker.Err())
	}
}
