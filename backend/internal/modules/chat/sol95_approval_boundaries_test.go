package chat

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreAction "simo/internal/core/action"
	coreSession "simo/internal/core/session"
	coretask "simo/internal/core/task"
)

func TestUnitSol95ApprovalCannotExecuteBeforeDurableClaimOrGrant(t *testing.T) {
	for _, failure := range []string{"stored parameters malformed", "task authority unavailable", "claim write failed", "claim count unavailable", "grant write failed", "claim commit failed"} {
		t.Run(failure, func(t *testing.T) {
			f := unitLoop(t)
			port := &sol30SessionPort{rows: []coreSession.Session{{ID: "owner", Title: "Review"}}}
			f.m.sessions = port
			tool := coreAction.ToolName("session.get")
			args, task, attempt := `{"id":"owner"}`, "", 0
			if failure == "stored parameters malformed" {
				args = `{"id":`
			}
			if failure == "task authority unavailable" {
				task, attempt = "task-review", 2
			}
			f.sql.ExpectQuery("FROM approvals WHERE id =").WithArgs("appr-unit").
				WillReturnRows(sol30ApprovalRows(tool, args, "owner", task, attempt))
			decision := "allow_once"
			switch failure {
			case "task authority unavailable":
				f.m.taskSvc = unitTaskConfirmationPort{resolve: func(context.Context, coretask.ToolConfirmation) error {
					return errors.New("task authority storage unavailable")
				}}
			case "stored parameters malformed":
			default:
				f.sql.ExpectBegin()
				fault := errors.New("approval storage unavailable")
				if failure == "grant write failed" {
					decision = "allow_session"
				}
				claim := f.sql.ExpectExec("UPDATE approvals SET status=").WithArgs("approved", "", decision,
					sqlmock.AnyArg(), "action", "executing", "appr-unit", sqlmock.AnyArg())
				switch failure {
				case "claim write failed":
					claim.WillReturnError(fault)
				case "claim count unavailable":
					claim.WillReturnResult(sqlmock.NewErrorResult(fault))
				default:
					claim.WillReturnResult(sqlmock.NewResult(1, 1))
				}
				if failure == "grant write failed" {
					f.sql.ExpectExec("INSERT OR IGNORE INTO approval_grants").
						WithArgs(sqlmock.AnyArg(), "owner", tool, "args:"+args, sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnError(fault)
				}
				if failure == "claim commit failed" {
					f.sql.ExpectCommit().WillReturnError(fault)
				} else {
					f.sql.ExpectRollback()
				}
			}
			body := sol30JSON(t, map[string]any{"id": "appr-unit", "sessionId": "owner", "decision": decision})
			resp := sol30Request(t, f.m, "POST", "/api/actions/permission.approve", body, sol30Loopback, 500)
			sol30ErrorCode(t, resp, "ACTION_INTERNAL")
			if len(port.calls) != 0 || len(f.events.entries) != 0 || resp["data"] != nil {
				t.Fatalf("approval failure dispatched a tool or published success: %v, calls=%v events=%v", resp, port.calls, f.events.kinds())
			}
		})
	}
}

func TestUnitSol95ApprovalOperatorReceivesInternalErrorWhenClaimFails(t *testing.T) {
	f := unitLoop(t)
	tool := coreAction.ToolName("session.get")
	f.sql.ExpectQuery("FROM approvals WHERE id =").WithArgs("appr-unit").
		WillReturnRows(sol30ApprovalRows(tool, `{"id":"owner"}`, "owner", "", 0))
	f.sql.ExpectBegin()
	f.sql.ExpectExec("UPDATE approvals SET status=").WithArgs("approved", "", "allow_session",
		sqlmock.AnyArg(), "user", "executing", "appr-unit", sqlmock.AnyArg()).
		WillReturnError(errors.New("claim unavailable"))
	f.sql.ExpectRollback()
	response := sol30Request(t, f.m, "POST", "/api/approvals/appr-unit?sessionId=owner", `{"decision":"session"}`, sol30Loopback, 500)
	if response["code"] != "internal" || response["error"] != "更新审批失败" ||
		response["approval"] != nil || len(f.events.entries) != 0 {
		t.Fatalf("local operator unexpectedly received approval receipt: %v, %v", response, f.events.kinds())
	}
}

func TestUnitSol95CannotSupersedeOldTaskApprovalsWithoutTransaction(t *testing.T) {
	f := unitLoop(t)
	const owner, taskID = "owner", "task-4"
	ctx := context.WithValue(t.Context(), taskApprovalKey{}, taskApprovalOwner{ID: taskID, Attempt: 2})
	f.sql.ExpectBegin()
	f.sql.ExpectExec("UPDATE approvals SET status='superseded'").WithArgs(owner, taskID, 2).
		WillReturnError(errors.New("approval storage unavailable"))
	f.sql.ExpectRollback()
	out, err := f.m.createApproval(ctx, owner, "pwsh", map[string]any{"command": "Get-Date"}, "R3", sandboxWorkspaceWrite)
	if err == nil || out.ID != "" || len(f.events.entries) != 0 {
		t.Fatalf("failed supersession created approval or notification: %+v (%v) events=%v", out, err, f.events.kinds())
	}
}

func TestUnitSol95ApprovalListDoesNotReturnPartialRowsOnCorruptAudit(t *testing.T) {
	f := unitLoop(t)
	rows := sol30ApprovalRows(coreAction.ToolName("session.get"), `{"id":"owner"}`, "owner", "", 0)
	rows.AddRow("bad-approval", "tool", "{}", "pending", "", "R3", sandboxWorkspaceWrite, "owner", "", 17, 0, 0,
		"deny_and_pause", 0, "", "task", nil, "")
	f.sql.ExpectQuery("FROM approvals WHERE").WithArgs("owner").WillReturnRows(rows).RowsWillBeClosed()
	out := sol30Request(t, f.m, "GET", "/api/approvals?sessionId=owner", "", sol30Loopback, 500)
	if out["code"] != "internal" || out["error"] != "读取审批失败" || out["approvals"] != nil {
		t.Fatalf("invalid record exposed a partial approval list: %v", out)
	}
	f.sql.ExpectQuery("FROM approvals WHERE id =").WithArgs("missing").WillReturnError(sql.ErrNoRows)
	missing := sol30Request(t, f.m, "GET", "/api/approvals/missing", "", sol30Loopback, 404)
	if missing["error"] != "审批不存在" || missing["approval"] != nil {
		t.Fatalf("missing approval returned unexpected response: %v", missing)
	}
}

func TestUnitSol95ApprovalFinalizationFailureDoesNotPublishSuccessfulRead(t *testing.T) {
	f := unitLoop(t)
	port := &sol30SessionPort{rows: []coreSession.Session{{ID: "owner", Title: "Review"}}}
	f.m.sessions = port
	tool := coreAction.ToolName("session.get")
	const args = `{"id":"owner"}`
	f.sql.ExpectQuery("FROM approvals WHERE id =").WithArgs("appr-unit").
		WillReturnRows(sol30ApprovalRows(tool, args, "owner", "", 0))
	f.write("UPDATE approvals SET status=", "approved", "", "allow_once", sqlmock.AnyArg(),
		"action", "executing", "appr-unit", sqlmock.AnyArg())
	f.sql.ExpectBegin()
	f.sql.ExpectExec("UPDATE approvals SET result=").WithArgs(sol30JSON(t, port.rows[0]), "appr-unit").
		WillReturnError(errors.New("outcome storage unavailable"))
	f.sql.ExpectRollback()
	body := `{"id":"appr-unit","sessionId":"owner"}`
	out := sol30Request(t, f.m, "POST", "/api/actions/permission.approve", body, sol30Loopback, 500)
	sol30ErrorCode(t, out, "ACTION_INTERNAL")
	if len(port.calls) != 1 || port.calls[0] != "get:owner" || out["data"] != nil || len(f.events.entries) != 0 {
		t.Fatalf("uncommitted approval outcome was reported as resolved: %v, tool calls=%v events=%v", out, port.calls, f.events.kinds())
	}
}
