package chat

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
)

func TestUnitApprovalReportPublishesOnlyAfterBothWritesCommit(t *testing.T) {
	for _, kind := range []string{"duplicate", "journal", "commit", "database", "rowcount", "stored without live journal", "published"} {
		t.Run(kind, func(t *testing.T) {
			f := unitLoop(t)
			row := Approval{ID: "receipt", Tool: "read", Status: "approved", Result: "Discarded legacy result"}
			failure := errors.New("interrupted storage")
			if kind == "journal" {
				f.events.fail = eventlog.TypeMessageCreated
			}
			if kind == "stored without live journal" {
				f.m.events = nil
			}
			f.sql.ExpectBegin()
			ex := f.sql.ExpectExec("INSERT OR IGNORE INTO messages").WithArgs("msg-report-receipt", "main", RoleAgent, "审批已通过，但工具执行失败：\nError: 无法读取文件", sqlmock.AnyArg(), StatusDone, "read", "receipt", CategoryProgress)
			switch kind {
			case "duplicate":
				ex.WillReturnResult(sqlmock.NewResult(1, 0))
				f.sql.ExpectRollback()
			case "rowcount":
				ex.WillReturnResult(sqlmock.NewErrorResult(failure))
				f.sql.ExpectRollback()
			case "database":
				ex.WillReturnError(failure)
				f.sql.ExpectRollback()
			case "journal":
				ex.WillReturnResult(sqlmock.NewResult(1, 1))
				f.sql.ExpectRollback()
			case "commit":
				ex.WillReturnResult(sqlmock.NewResult(1, 1))
				f.sql.ExpectCommit().WillReturnError(failure)
			default:
				ex.WillReturnResult(sqlmock.NewResult(1, 1))
				f.sql.ExpectCommit()
			}
			f.m.appendApprovalReport(t.Context(), row, row.Status, "Error: 无法读取文件")
			if kind == "published" {
				if len(f.events.entries) != 1 || f.events.entries[0].typ != eventlog.TypeMessageCreated {
					t.Fatal(f.events.entries)
				}
			} else if len(f.events.entries) != 0 {
				t.Fatal(f.events.entries)
			}
		})
	}
}

func TestUnitApprovalReportRepairKeepsOriginalDecisionAndNeedsDurableOutcome(t *testing.T) {
	for _, state := range []string{"done", "executing", "storage unavailable"} {
		t.Run(state, func(t *testing.T) {
			f := unitLoop(t)
			rows := sqlmock.NewRows([]string{"id", "tool", "args", "status", "result", "risk", "sandbox", "session_id", "decision", "created_at", "decided_at", "expires_at", "timeout_action", "notified_at", "decided_by", "task_id", "task_attempt", "delivery_task_id"}).
				AddRow("receipt", "read", "{}", "approved", "", "R0", sandboxReadOnly, "owner", "allow_once", 10, 20, 0, "deny_and_pause", 0, "user", "", 0, "")
			f.sql.ExpectQuery("FROM approvals WHERE id =").WithArgs("receipt").WillReturnRows(rows)
			check := f.sql.ExpectQuery("SELECT result FROM approvals WHERE id=").WithArgs("receipt", "owner", "msg-report-receipt")
			switch state {
			case "done":
				check.WillReturnRows(sqlmock.NewRows([]string{"result"}).AddRow("Published"))
				f.write("INSERT OR IGNORE INTO messages", "msg-report-receipt", "owner", RoleAgent, "审批已通过，工具已执行（read）。\n结果：Published", sqlmock.AnyArg(), StatusDone, "read", "receipt", CategoryProgress)
			case "executing":
				check.WillReturnRows(sqlmock.NewRows([]string{"result"}))
			default:
				check.WillReturnError(errors.New("read interrupted"))
			}
			_, err := f.m.resolveApproval(t.Context(), "receipt", "allow_once", "user", "owner")
			var action *actionError
			if !errors.As(err, &action) || action.Code != "APPROVAL_NOT_PENDING" || action.Status != 409 {
				t.Fatal(err)
			}
			if (state == "done") != (len(f.events.entries) == 1) {
				t.Fatal(f.events.entries)
			}
		})
	}
}
