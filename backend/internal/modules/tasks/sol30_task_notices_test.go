package tasks

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func TestUnitRecoveredTaskStartReusesOriginalReceiptAndPreservesProgress(t *testing.T) {
	for _, current := range []bool{true, false} {
		name := "attempt changed"
		if current {
			name = "same attempt"
		}
		t.Run(name, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("work", coretask.StatusQueued)
			task.Attempt, task.ReportMessageID, task.Progress = 4, "original-start", 38
			u.mock.ExpectBegin()
			claim := u.mock.ExpectQuery("UPDATE tasks SET status=., progress=MAX.*AND report_message_id=..*RETURNING progress, started_at").
				WithArgs("running", 5, sqlmock.AnyArg(), task.ID, task.Attempt, task.ReportMessageID)
			if current {
				claim.WillReturnRows(unitRows("progress started", []driver.Value{38, 11}))
				u.mock.ExpectCommit()
			} else {
				claim.WillReturnError(sql.ErrNoRows)
				u.mock.ExpectRollback()
			}

			if got := u.beginTaskNotice(u.ctx, &task, 5); got != current {
				t.Fatalf("owning attempt claimed = %v", got)
			}
			if task.Progress != 38 || task.Attempt != 4 || task.ReportMessageID != "original-start" {
				t.Fatalf("previous execution identity = %+v", task)
			}
			if current && (task.Status != coretask.StatusRunning || task.StartedAt != 11) ||
				!current && (task.Status != coretask.StatusQueued || task.StartedAt != 0) {
				t.Fatalf("recovered state = %+v", task)
			}
			u.quiet(t)
		})
	}
}

func TestUnitBeginTaskNoticeFailsClosedWhenClaimOrReceiptCannotCommit(t *testing.T) {
	for _, tc := range []string{"invalid state", "stale claim", "claim count unreadable", "claim write failure", "notice insert failure"} {
		t.Run(tc, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("work", coretask.StatusQueued)
			switch tc {
			case "invalid state":
				task.Status = coretask.StatusDone
			case "stale claim", "claim count unreadable", "claim write failure", "notice insert failure":
				u.mock.ExpectBegin()
				update := u.mock.ExpectExec("UPDATE tasks SET status=.*report_message_id=.*WHERE id=.*attempt=.*status IN").
					WithArgs(coretask.StatusRunning, 5, sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, task.Attempt)
				if tc == "stale claim" {
					update.WillReturnResult(sqlmock.NewResult(0, 0))
					u.mock.ExpectCommit()
				} else if tc == "claim count unreadable" {
					update.WillReturnResult(sqlmock.NewErrorResult(errors.New("claim count unavailable")))
					u.mock.ExpectRollback()
				} else if tc == "claim write failure" {
					update.WillReturnError(errors.New("start state unavailable"))
					u.mock.ExpectRollback()
				} else {
					update.WillReturnResult(sqlmock.NewResult(0, 1))
					u.mock.ExpectExec("INSERT INTO messages").WithArgs(sqlmock.AnyArg(), task.SessionID,
						"任务开始："+task.Title, sqlmock.AnyArg(), task.ID, "", sqlmock.AnyArg()).
						WillReturnError(errors.New("start receipt unavailable"))
					u.mock.ExpectRollback()
				}
			}
			if u.beginTaskNotice(u.ctx, &task, 5) {
				t.Fatal("task was allowed to start without its durable start receipt")
			}
			if task.Status != coretask.StatusQueued && task.Status != coretask.StatusDone || task.ReportMessageID != "" || len(u.recorded.items) != 0 {
				t.Fatalf("failed start changed task or published a receipt: %+v / %+v", task, u.recorded.items)
			}
			u.quiet(t)
		})
	}
}

func TestUnitTerminalNoticePublishesOwnedDeliveryNamesExactlyOnce(t *testing.T) {
	for _, tc := range []string{"new receipt", "already announced", "claimed by another writer", "receipt count unreadable", "receipt write failure", "notice insert failure"} {
		t.Run(tc, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("work", coretask.StatusInterrupted)
			task.Attempt, task.Title, task.Summary = 2, "月结", "结果已保存"
			notice := &generatedTaskID{prefix: "msg-"}
			text := "任务结束：月结\n状态：已中断\n结论：结果已保存\n产物：盘点.pdf"
			a := sqlmock.AnyArg()
			if tc == "already announced" {
				task.EndMessageID = "old-receipt"
			} else {
				u.mock.ExpectBegin()
				u.mock.ExpectQuery("FROM task_artifacts a WHERE task_id = . AND delivery_kind = 'user_delivery'").WithArgs(task.ID).
					WillReturnRows(unitRows("id task name mime size created", []driver.Value{"file", task.ID, "盘点.pdf", "application/pdf", 84, 10}))
				update := u.mock.ExpectExec("UPDATE tasks SET end_message_id=.*AND end_message_id=''").
					WithArgs(notice, a, task.ID, task.Attempt, task.Status)
				switch tc {
				case "claimed by another writer":
					update.WillReturnResult(sqlmock.NewResult(0, 0))
					u.mock.ExpectCommit()
				case "receipt count unreadable":
					update.WillReturnResult(sqlmock.NewErrorResult(errors.New("no claim count")))
					u.mock.ExpectRollback()
				case "receipt write failure":
					update.WillReturnError(errors.New("receipt row unavailable"))
					u.mock.ExpectRollback()
				case "notice insert failure":
					update.WillReturnResult(sqlmock.NewResult(0, 1))
					u.mock.ExpectExec("INSERT INTO messages").WithArgs(notice, task.SessionID, text, a, task.ID, "", a).
						WillReturnError(errors.New("terminal notice unavailable"))
					u.mock.ExpectRollback()
				case "new receipt":
					update.WillReturnResult(sqlmock.NewResult(0, 1))
					u.mock.ExpectExec("INSERT INTO messages").WithArgs(notice, task.SessionID, text, a, task.ID, "", a).
						WillReturnResult(sqlmock.NewResult(0, 1))
					u.mock.ExpectCommit()
					u.mock.ExpectQuery("SELECT id FROM workflows").WithArgs("").WillReturnRows(unitRows("id"))
				}
			}

			u.finalizeTask(u.ctx, &task)
			if tc == "new receipt" {
				events := u.recorded.items
				if task.EndMessageID == "" || task.EndMessageID != notice.value || len(events) != 2 ||
					events[0].kind != eventlog.TypeMessageCreated || events[0].payload["messageId"] != task.EndMessageID ||
					events[0].payload["text"] != text || events[1].kind != eventlog.TypeTaskUpdated {
					t.Fatalf("terminal receipt = %+v, events = %+v", task, events)
				}
			} else {
				wantID := ""
				if tc == "already announced" {
					wantID = "old-receipt"
				}
				if task.EndMessageID != wantID {
					t.Fatalf("duplicate receipt ID = %q, want %q", task.EndMessageID, wantID)
				}
				u.quiet(t)
			}
		})
	}
}
