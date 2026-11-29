package tasks

import (
	"database/sql/driver"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func TestUnitWorkflowRecoveryResumesOnlyPreviouslyQueuedAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := taskUnitFixture(t)
		const flow = "flow"
		queued := unitTaskRow("queued", coretask.StatusQueued)
		queued.WorkflowID, queued.Attempt = flow, 4
		done := unitTaskRow("done", coretask.StatusDone)
		done.WorkflowID, done.Attempt = flow, 2
		u.mock.ExpectQuery("SELECT id FROM workflows WHERE status = 'running'").WithoutArgs().
			WillReturnRows(unitRows("id", []driver.Value{nil}, []driver.Value{flow}))
		members := []coretask.Task{done, queued}
		u.mock.ExpectQuery("FROM tasks WHERE workflow_id").WithArgs(flow).WillReturnRows(taskRows(members...))
		for _, task := range members {
			u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(task.ID).
				WillReturnRows(unitRows("id task name mime size created kind scope path"))
		}
		a := sqlmock.AnyArg()
		u.mock.ExpectBegin()
		u.mock.ExpectExec("INSERT INTO recovery_actions").WithArgs(a, a, "workflow", flow, "resumed", `{"reason":"checkpoint resume"}`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectCommit()
		u.workflowRead(flow, "running", members...)
		u.workflowRead(flow, "running", members...)
		u.mock.ExpectQuery("SELECT COUNT.*FROM tasks WHERE status IN.*json_each").WithArgs("{}").
			WillReturnRows(unitRows("count", []driver.Value{0}))
		u.mock.ExpectBegin()
		u.mock.ExpectExec("UPDATE tasks SET status='queued'.*attempt=. AND status=..*EXISTS.*workflows").
			WithArgs(a, queued.ID, queued.Attempt, queued.Status, flow, flow).WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectCommit()
		u.workflowRead(flow, "running", members...)

		u.recoverWorkflows()
		synctest.Wait()
		u.mu.Lock()
		before := len(u.active)
		u.mu.Unlock()
		if before != 0 {
			t.Fatalf("%d attempt(s) started before recovery delay", before)
		}
		time.Sleep(600 * time.Millisecond)
		synctest.Wait()
		u.mu.Lock()
		count, worker := len(u.active), u.active[queued.ID]
		u.mu.Unlock()
		if count != 1 || worker == nil || worker.attempt != queued.Attempt {
			t.Fatalf("active attempts = %d, queued worker = %+v", count, worker)
		}
		events := u.recorded.items
		if len(events) != 1 || events[0].kind != eventlog.TypeTaskReport ||
			events[0].payload["workflowId"] != flow || events[0].payload["taskId"] != "" ||
			events[0].payload["text"] != "服务重启，已从中断点继续；已完成任务不会重跑。" {
			t.Fatalf("recovery notices = %+v", events)
		}
	})
}

func TestUnitWorkflowRecoveryPausesWithoutResumableWorkAndKeepsFinishedMembers(t *testing.T) {
	u := taskUnitFixture(t)
	const flow = "flow"
	done := unitTaskRow("completed", coretask.StatusDone)
	done.WorkflowID = flow
	interrupted := unitTaskRow("interrupted", coretask.StatusInterrupted)
	interrupted.WorkflowID = flow
	members := []coretask.Task{done, interrupted}
	u.mock.ExpectQuery("SELECT id FROM workflows WHERE status = 'running'").WithoutArgs().
		WillReturnRows(unitRows("id", []driver.Value{flow}))
	u.mock.ExpectQuery("FROM tasks WHERE workflow_id").WithArgs(flow).WillReturnRows(taskRows(members...))
	for _, task := range members {
		u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(task.ID).
			WillReturnRows(unitRows("id task name mime size created kind scope path"))
	}
	a := sqlmock.AnyArg()
	u.mock.ExpectBegin()
	u.mock.ExpectExec("UPDATE workflows SET status").WithArgs("paused", "服务重启，工作流已暂停", a, flow).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectQuery("UPDATE tasks SET status='pending'.*RETURNING id,attempt").WithArgs(a, flow).
		WillReturnRows(unitRows("id attempt"))
	u.mock.ExpectCommit()
	u.workflowRead(flow, "paused", members...)
	u.expectWorkflowEvent(flow, eventlog.TypeWorkflowUpdated)
	u.workflowRead(flow, "paused", members...)
	u.mock.ExpectBegin()
	u.mock.ExpectExec("INSERT INTO recovery_actions").WithArgs(a, a, "workflow", flow, "marked_interrupted", `{"reason":"no resumable task"}`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectCommit()

	u.recoverWorkflows()
	if len(u.active) != 0 {
		t.Fatalf("unexpected recovery workers = %+v", u.active)
	}
	events := u.recorded.items
	if len(events) != 2 || events[0].kind != eventlog.TypeWorkflowUpdated ||
		events[1].kind != eventlog.TypeTaskReport || events[1].payload["status"] != "paused" ||
		events[1].payload["text"] != "服务重启，工作流已暂停；已完成任务保留，可恢复继续。" {
		t.Fatalf("recovery events = %+v", events)
	}
	got, ok := events[0].payload["tasks"].([]coretask.Task)
	if !ok || len(got) != 2 || got[0].ID != done.ID || got[0].Status != coretask.StatusDone ||
		got[1].ID != interrupted.ID || got[1].Status != coretask.StatusInterrupted {
		t.Fatalf("recovered members = %+v", got)
	}
}
