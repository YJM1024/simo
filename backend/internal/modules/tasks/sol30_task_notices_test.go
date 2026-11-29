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

func TestUnitTerminalNoticePublishesOwnedDeliveryNamesExactlyOnce(t *testing.T) {
	for _, tc := range []string{"new receipt", "already announced", "claimed by another writer", "receipt count unreadable"} {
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
