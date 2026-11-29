package tasks

import (
	"context"
	"database/sql/driver"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func sol95WorkflowMembers(u *taskUnit, flow string, members ...coretask.Task) {
	u.mock.ExpectQuery("FROM tasks WHERE workflow_id").WithArgs(flow).WillReturnRows(taskRows(members...))
	for _, member := range members {
		u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(member.ID).
			WillReturnRows(unitRows("id task name mime size created kind scope path"))
	}
}

func TestUnitRealTaskBudgetWaitPausesWorkflowAndParksItsQueuedChildren(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := taskUnitFixture(t)
		u.StartDelay = 0
		worker := unitTaskRow("review", coretask.StatusRunning)
		worker.WorkflowID = "flow"
		worker.Attempt, worker.Progress = 3, 40
		worker.BudgetJSON = `{"maxSteps":8,"maxTokens":100,"usedSteps":3,"usedTokens":30}`
		queued := unitTaskRow("queued", coretask.StatusQueued)
		queued.WorkflowID, queued.Attempt = worker.WorkflowID, 4
		queuedCtx := sol30FinishedWorker(u, queued)
		p := &taskExecutorProbe{result: coretask.ExecutionResult{Budget: true, Summary: "等待追加核算预算", Steps: 1, Tokens: 5}}
		u.SetExecutor(p)
		u.readTask(worker)
		any := sqlmock.AnyArg()
		u.mock.ExpectBegin()
		u.mock.ExpectExec("INSERT OR IGNORE INTO runtime_checkpoints").WithArgs(any, worker.ID, worker.Attempt, any, any, "dispatch", any).
			WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectCommit()
		u.expectSteps(worker.ID, []driver.Value{"active", worker.ID, 1, "核对", "running", "", "", 12, 0})
		sol95WorkflowMembers(u, worker.WorkflowID, worker, queued)
		u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(worker.ID).
			WillReturnRows(unitRows("id task name mime size created kind scope path"))
		u.mock.ExpectBegin()
		u.expectScope(worker, worker.Status, worker.Attempt, "")
		u.expectTaskSave(map[string]driver.Value{"id": worker.ID, "attempt": worker.Attempt, "status": "running", "waiting_reason": WaitingResource,
			"outcome": "budget_exceeded", "summary": p.result.Summary, "progress": 40,
			"budget_json": `{"maxSteps":8,"maxTokens":100,"usedSteps":4,"usedTokens":35}`}).WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectCommit()
		waiting := worker
		waiting.WaitingReason = WaitingResource
		u.workflowRead(worker.WorkflowID, "running", waiting, queued)
		u.mock.ExpectQuery("FROM task_artifacts a WHERE task_id").WithArgs(worker.ID).
			WillReturnRows(unitRows("id task name mime size created"))
		u.mock.ExpectQuery("SELECT EXISTS.*FROM tasks WHERE id=. AND attempt=. AND status=. AND waiting_reason=.").
			WithArgs(worker.ID, worker.Attempt, worker.Status, WaitingResource).WillReturnRows(unitRows("current", []driver.Value{true}))
		u.workflowRead(worker.WorkflowID, "running", waiting, queued)
		u.mock.ExpectBegin()
		u.mock.ExpectExec("UPDATE workflows SET status").WithArgs("paused", "", any, worker.WorkflowID).
			WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectQuery("UPDATE tasks SET status='pending'.*RETURNING id,attempt").WithArgs(any, worker.WorkflowID).
			WillReturnRows(unitRows("id attempt", []driver.Value{queued.ID, queued.Attempt}))
		u.mock.ExpectCommit()
		parked := queued
		parked.Status = coretask.StatusPending
		u.workflowRead(worker.WorkflowID, "paused", waiting, parked)
		u.expectWorkflowEvent(worker.WorkflowID, eventlog.TypeWorkflowUpdated)
		u.workflowRead(worker.WorkflowID, "paused", waiting, parked)
		u.mock.ExpectQuery("SELECT id FROM workflows w WHERE status='running' AND id<>").WithArgs(worker.WorkflowID).
			WillReturnRows(unitRows("id"))
		u.workflowRead(worker.WorkflowID, "paused", waiting, parked)

		u.runAttempt(u.ctx, worker.ID, worker.Attempt)
		if len(p.observed) != 1 || p.observed[0].MaxSteps != 5 || p.observed[0].MaxTokens != 70 || queuedCtx.Err() != context.Canceled {
			t.Fatalf("execution requests = %+v, queued worker = %v", p.observed, queuedCtx.Err())
		}
		var reports []string
		for _, event := range u.recorded.items {
			switch event.kind {
			case eventlog.TypeTaskReport:
				reports = append(reports, event.payload["status"].(string))
				if event.payload["taskId"] == worker.ID && !strings.Contains(event.payload["text"].(string), p.result.Summary) {
					t.Errorf("budget report omitted provider outcome: %+v", event.payload)
				}
			case eventlog.TypeMessageCreated:
				t.Errorf("budget wait produced a terminal message: %+v", event.payload)
			}
		}
		if !slices.Equal(reports, []string{coretask.StatusBlocked, "paused"}) {
			t.Fatalf("budget reports = %v", reports)
		}
	})
}

func TestUnitLegacyCancellationReportsTaskAndBlocksOnlyItsUnstartedWorkflowDependents(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("work", coretask.StatusRunning)
	task.WorkflowID = "flow"
	child := unitTaskRow("dependent", coretask.StatusPending)
	child.WorkflowID, child.DependsOn = task.WorkflowID, []string{task.ID}
	unrelated := unitTaskRow("independent", coretask.StatusPending)
	unrelated.WorkflowID = task.WorkflowID
	worker := sol30FinishedWorker(u, task)
	u.readTask(task)
	reason := "已取消，保留已完成阶段"
	sol30ExpectCancellation(u, task, coretask.StatusCancelled, reason, 0, "")
	u.workflowRead(task.WorkflowID, "paused", child, unrelated)
	u.mock.ExpectQuery("FROM task_artifacts a WHERE task_id").WithArgs(task.ID).
		WillReturnRows(unitRows("id task name mime size created"))
	u.mock.ExpectQuery("SELECT EXISTS.*FROM tasks WHERE id=. AND attempt=. AND status=. AND waiting_reason=.").
		WithArgs(task.ID, task.Attempt, coretask.StatusCancelled, "").WillReturnRows(unitRows("current", []driver.Value{true}))
	sol95WorkflowMembers(u, task.WorkflowID, child, unrelated)
	u.mock.ExpectBegin()
	u.mock.ExpectQuery("SELECT EXISTS.*FROM tasks WHERE id=. AND workflow_id=. AND attempt=. AND status=.").
		WithArgs(task.ID, task.WorkflowID, task.Attempt, coretask.StatusCancelled).
		WillReturnRows(unitRows("current", []driver.Value{true}))
	u.mock.ExpectExec("UPDATE tasks SET status=.* AND status='pending'").
		WithArgs(coretask.StatusBlocked, "blocked", "前置任务失败/取消，任务被阻塞", sqlmock.AnyArg(), child.ID, task.WorkflowID, child.Attempt).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectCommit()
	u.workflowRead(task.WorkflowID, "paused")

	result := sol30HTTP[sol30TaskResponse](t, u.Module, "POST", "/api/tasks/work/cancel", "", 200)
	if !result.OK || result.Task == nil || result.Task.EndMessageID == "" || result.Task.Status != coretask.StatusCancelled ||
		result.Task.Summary != reason || worker.Err() != context.Canceled {
		t.Fatalf("cancelled task = %+v, worker = %v", result.Task, worker.Err())
	}
	var blocked []string
	seenWorkReport := false
	for _, event := range u.recorded.items {
		if event.kind == eventlog.TypeTaskUpdated && event.payload["status"] == coretask.StatusBlocked {
			blocked = append(blocked, event.payload["id"].(string))
		}
		if event.kind == eventlog.TypeTaskReport && event.payload["reportId"] == result.Task.EndMessageID {
			seenWorkReport = event.payload["workflowId"] == task.WorkflowID
		}
	}
	if !seenWorkReport || !slices.Equal(blocked, []string{child.ID}) {
		t.Fatalf("blocked members %v, report for cancelled workflow task %v", blocked, seenWorkReport)
	}
}
