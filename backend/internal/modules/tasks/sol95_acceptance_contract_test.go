package tasks

import (
	"database/sql/driver"
	"maps"
	"slices"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func TestUnitOwnedTaskDetailsAndRetryKeepIdentityAndHistoricalDeliverables(t *testing.T) {
	u := taskUnitFixture(t)
	u.cancel()
	before := unitTaskRow("reconcile", coretask.StatusFailed)
	before.SessionID, before.Title, before.Progress, before.Summary = "branch", "核对会话", 68, "第一次未通过"
	before.Attempt = 1
	queued := before
	queued.Status, queued.Attempt, queued.Progress, queued.Summary = coretask.StatusQueued, 2, 0, ""
	expectDetails := func(row coretask.Task) {
		u.readTask(row)
		u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(row.ID).
			WillReturnRows(unitRows("id task name mime size created kind scope path",
				[]driver.Value{"receipt-a", row.ID, "第一次核对.txt", "text/plain", 12, 21, "user_delivery", "legacy_artifacts", ""},
				[]driver.Value{"receipt-b", row.ID, "对账汇总.csv", "text/csv", 18, 30, "user_delivery", "legacy_artifacts", ""}))
		u.mock.ExpectQuery("SELECT parent_id, id FROM sessions").WithArgs(row.SessionID).WillReturnRows(unitRows("parent child"))
		u.expectSteps(row.ID)
		u.mock.ExpectQuery("FROM task_traces WHERE task_id").WithArgs(row.ID, defaultTraceLimit+1).
			WillReturnRows(unitRows("id task step seq category tool text at"))
	}
	expectDetails(before)

	u.readTask(before)
	u.mock.ExpectBegin()
	u.readTask(before)
	u.mock.ExpectQuery("SELECT count.*FROM task_steps WHERE task_id").WithArgs(before.ID).
		WillReturnRows(unitRows("count", []driver.Value{1}))
	u.mock.ExpectExec("UPDATE task_steps SET status='pending'").WithArgs(before.ID).WillReturnResult(sqlmock.NewResult(0, 1))
	u.expectTaskSave(map[string]driver.Value{"id": before.ID, "session_id": "branch", "title": before.Title, "status": "queued",
		"attempt": 2, "progress": 0, "summary": ""}).WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectCommit()
	u.readTask(queued)
	expectDetails(queued)

	readPath := "/api/tasks/reconcile?sessionId=branch"
	got := sol30HTTP[sol30TaskResponse](t, u.Module, "GET", readPath, "", 200)
	if !got.OK || got.Task == nil || got.Task.ID != before.ID || got.Task.SessionID != before.SessionID ||
		got.Task.Title != before.Title || got.Task.Status != coretask.StatusFailed || got.Task.Progress != 68 || got.Task.Attempt != 1 {
		t.Fatalf("before retry, task projection = %+v", got.Task)
	}

	retry := sol30HTTP[sol30TaskResponse](t, u.Module, "POST", "/api/tasks/reconcile/retry", "", 200)
	if !retry.OK || retry.Task == nil || retry.Task.ID != before.ID || retry.Task.Title != before.Title ||
		retry.Task.Status != coretask.StatusQueued || retry.Task.Attempt != 2 || retry.Task.Progress != 0 || retry.Task.Summary != "" {
		t.Fatalf("retry response = %+v", retry.Task)
	}

	after := sol30HTTP[sol30TaskResponse](t, u.Module, "GET", readPath, "", 200)
	if !after.OK || after.Task == nil || after.Task.Attempt != 2 || after.Task.SessionID != before.SessionID {
		t.Fatalf("after retry, task projection = %+v", after.Task)
	}
	if len(got.Task.Artifacts) != 2 || !slices.Equal(got.Task.Artifacts, after.Task.Artifacts) ||
		after.Task.Artifacts[0].ID != "receipt-a" || after.Task.Artifacts[1].ID != "receipt-b" {
		t.Fatalf("retry lost history: before %+v, after %+v", got.Task.Artifacts, after.Task.Artifacts)
	}
}

func TestUnitTerminalTaskCancelReplayKeepsTimestampAndCompletionReceipt(t *testing.T) {
	for _, status := range []string{coretask.StatusDone, coretask.StatusCancelled} {
		t.Run(status, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("work", status)
			task.EndMessageID, task.UpdatedAt = "persisted-receipt", 9876
			for range 2 {
				u.readTask(task)
				result := sol30HTTP[sol30TaskResponse](t, u.Module, "POST", "/api/tasks/work/cancel", "", 200)
				if !result.OK || result.Task == nil || result.Task.ID != task.ID || result.Task.Status != status ||
					result.Task.UpdatedAt != task.UpdatedAt || result.Task.EndMessageID != task.EndMessageID {
					t.Fatalf("cancel replay = %+v", result.Task)
				}
			}
			u.quiet(t)
		})
	}
}

func TestUnitStandaloneAndWorkflowCompletionMessagesShareFieldsAndDeliveryNames(t *testing.T) {
	var defaultFields []string
	for _, wf := range []string{"", "flow"} {
		name := "standalone"
		if wf != "" {
			name = "workflow"
		}
		t.Run(name, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("reconcile", coretask.StatusDone)
			task.ReportMessageID, task.WorkflowID, task.Summary = "started", wf, "结论已归档"
			a := sqlmock.AnyArg()
			receipt := &generatedTaskID{prefix: "msg-"}
			u.mock.ExpectBegin()
			u.mock.ExpectQuery("FROM task_artifacts a WHERE task_id = . AND delivery_kind = 'user_delivery'").
				WithArgs(task.ID).WillReturnRows(unitRows("id task name mime size created",
				[]driver.Value{"file-a", task.ID, "结论.csv", "text/csv", 10, 30}))
			u.mock.ExpectExec("UPDATE tasks SET end_message_id").WithArgs(receipt, a, task.ID, task.Attempt, coretask.StatusDone).
				WillReturnResult(sqlmock.NewResult(0, 1))
			u.mock.ExpectExec("INSERT INTO messages.*'progress'").
				WithArgs(receipt, task.SessionID, "任务结束："+task.Title+"\n状态：已完成\n结论：结论已归档\n产物：结论.csv", a, task.ID, wf, a).
				WillReturnResult(sqlmock.NewResult(0, 1))
			u.mock.ExpectCommit()
			u.mock.ExpectQuery("SELECT id FROM workflows").WithArgs(wf).WillReturnRows(unitRows("id"))

			u.finalizeTask(u.ctx, &task)
			events := u.recorded.items
			if len(events) != 2 || events[0].kind != eventlog.TypeMessageCreated || events[1].kind != eventlog.TypeTaskUpdated ||
				receipt.value == "" || task.EndMessageID != receipt.value || task.ReportMessageID != "started" ||
				events[0].payload["taskId"] != task.ID || events[0].payload["workflowId"] != wf ||
				events[0].payload["category"] != "progress" || events[0].payload["id"] != task.EndMessageID ||
				events[1].payload["endMessageId"] != task.EndMessageID {
				t.Fatalf("completion = %+v, events = %+v", task, events)
			}
			fields := slices.Sorted(maps.Keys(events[0].payload))
			if wf == "" {
				defaultFields = fields
			} else if !slices.Equal(fields, defaultFields) {
				t.Errorf("workflow completion fields %v, standalone %v", fields, defaultFields)
			}
		})
	}
}
