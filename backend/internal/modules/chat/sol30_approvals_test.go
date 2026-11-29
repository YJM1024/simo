package chat

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreaction "simo/internal/core/action"
	"simo/internal/core/eventlog"
	coreSession "simo/internal/core/session"
)

const sol30Loopback = "127.0.0.1:4050"

func sol30ApprovalRows(tool, raw, session, task string, attempt int) *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id", "tool", "args", "status", "result", "risk", "sandbox", "session_id", "decision", "created_at",
		"decided_at", "expires_at", "timeout_action", "notified_at", "decided_by", "task_id", "task_attempt", "delivery_task_id",
	}).AddRow("appr-unit", tool, raw, "pending", "", "R3", sandboxWorkspaceWrite, session, "", 17, 0, 0,
		"deny_and_pause", 0, "", task, attempt, "")
}

func TestUnitSol30LocalApprovalActionDispatchAndDenial(t *testing.T) {
	const raw = `{"id":"owner"}`
	tool := coreaction.ToolName("session.get")
	row := coreSession.Session{ID: "owner", Title: "Quote review"}
	for _, tc := range []struct {
		name, action, arg, decision, state, dispatch string
	}{
		{"approve once by default", "permission.approve", "", "allow_once", "approved", "executing"},
		{"allow same arguments in this session", "permission.approve", "allow_session", "allow_session", "approved", "executing"},
		{"deny a legacy malformed request without executing", "permission.deny", "", "deny", "denied", "done"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			sessions := &sol30SessionPort{rows: []coreSession.Session{row}}
			f.m.sessions = sessions
			args := raw
			resultOnClaim, result := "", sol30JSON(t, row)
			report := "审批已通过，工具已执行（" + tool + "）。\n结果：" + result
			if tc.decision == "deny" {
				args = "{old malformed"
				resultOnClaim, result = "denied by user", "denied by user"
				report = "已拒绝该工具调用，未执行：" + tool
			}
			f.sql.ExpectQuery("FROM approvals WHERE id =").WithArgs("appr-unit").
				WillReturnRows(sol30ApprovalRows(tool, args, "owner", "", 0))
			f.sql.ExpectBegin()
			f.sql.ExpectExec("UPDATE approvals SET status=").WithArgs(tc.state, resultOnClaim, tc.decision,
				sqlmock.AnyArg(), "action", tc.dispatch, "appr-unit", sqlmock.AnyArg()).
				WillReturnResult(sqlmock.NewResult(1, 1))
			if tc.decision == "allow_session" {
				f.sql.ExpectExec("INSERT OR IGNORE INTO approval_grants").WithArgs(sqlmock.AnyArg(), "owner", tool,
					"args:"+raw, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
			}
			f.sql.ExpectCommit()
			if tc.decision != "deny" {
				f.write("UPDATE approvals SET result=", result, "appr-unit")
			}
			f.write("INSERT OR IGNORE INTO messages", "msg-report-appr-unit", "owner", RoleAgent,
				report, sqlmock.AnyArg(), StatusDone, tool, "appr-unit", CategoryProgress)

			body := sol30JSON(t, map[string]any{"id": "appr-unit", "sessionId": "owner", "decision": tc.arg})
			response := sol30Request(t, f.m, "POST", "/api/actions/"+tc.action, body, sol30Loopback, 200)
			data := sol30Object(t, response["data"])
			if data["approvalId"] != "appr-unit" || data["status"] != tc.state ||
				data["decision"] != tc.decision || data["result"] != result {
				t.Fatalf("approval response = %v", data)
			}
			want := []string{"approval.resolved", eventlog.TypeMessageCreated, eventlog.TypeActionExecuted}
			if got := f.events.kinds(); !reflect.DeepEqual(got, want) {
				t.Fatalf("approval breadcrumbs = %v, want %v", got, want)
			}
			audit := sol30Object(t, f.events.entries[0].data)
			if audit["decision"] != tc.decision || audit["id"] != "appr-unit" || audit["effectiveSandbox"] != sandboxWorkspaceWrite {
				t.Fatalf("resolution audit lost approved scope: %v", audit)
			}
			notice, ok := f.events.entries[1].data.(Message)
			if !ok || notice.Text != report || notice.SessionID != "owner" || notice.ApprovalID != "appr-unit" {
				t.Fatalf("approval report was not posted to originating session: %+v", f.events.entries[1].data)
			}
			// Reporting resolves path and agent ownership, so the successful
			// read action adds one extra lookup ahead of those two projections.
			wantLookups := 3
			if tc.decision == "deny" {
				wantLookups = 2
			}
			if len(sessions.calls) != wantLookups {
				t.Fatalf("unexpected tool dispatch: %v", sessions.calls)
			}
		})
	}
}

func TestUnitSol30ApprovalActionRejectsStaleOrForeignRequest(t *testing.T) {
	for _, tc := range []struct {
		name, owner, task, code string
		status                  int
	}{
		{"unknown approval", "", "", "APPROVAL_NOT_FOUND", 404},
		{"different session", "another", "", "APPROVAL_NOT_FOUND", 404},
		{"sandbox narrowed", "owner", "", "POLICY_CHANGED", 403},
		{"task moved to another attempt", "owner", "task-1", "APPROVAL_NOT_PENDING", 409},
		{"stale claim", "owner", "", "APPROVAL_NOT_PENDING", 409},
		{"storage read failure", "", "", "ACTION_INTERNAL", 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			query := f.sql.ExpectQuery("FROM approvals WHERE id =").WithArgs("appr-unit")
			switch tc.name {
			case "unknown approval":
				query.WillReturnError(sql.ErrNoRows)
			case "storage read failure":
				query.WillReturnError(errors.New("approvals offline"))
			default:
				query.WillReturnRows(sol30ApprovalRows(coreaction.ToolName("session.get"), `{"id":"owner"}`, tc.owner, tc.task, 3))
			}
			switch tc.name {
			case "sandbox narrowed":
				f.m.perms.set("owner", permissionSettings{Sandbox: sandboxReadOnly, Approval: approvalAsk})
			case "task moved to another attempt":
				f.sql.ExpectBegin()
				f.sql.ExpectQuery("SELECT EXISTS").WithArgs("task-1", "owner", 3).
					WillReturnRows(sqlmock.NewRows([]string{"task_current"}).AddRow(0))
				f.sql.ExpectRollback()
			case "stale claim":
				f.sql.ExpectBegin()
				f.sql.ExpectExec("UPDATE approvals SET status=").WithArgs("approved", "", "allow_once",
					sqlmock.AnyArg(), "action", "executing", "appr-unit", sqlmock.AnyArg()).
					WillReturnResult(sqlmock.NewResult(1, 0))
				f.sql.ExpectRollback()
			}
			payload := sol30Request(t, f.m, "POST", "/api/actions/permission.approve",
				`{"id":"appr-unit","sessionId":"owner"}`, sol30Loopback, tc.status)
			sol30ErrorCode(t, payload, tc.code)
			if len(f.events.entries) != 0 {
				t.Fatalf("rejected approval emitted events: %v", f.events.entries)
			}
		})
	}
}

func TestUnitSol30ApprovalHTTPValidationAndScopedProjection(t *testing.T) {
	f := unitLoop(t)
	for _, tc := range []struct {
		method, path, body, remote, code string
		status                           int
	}{
		{"GET", "/api/approvals?sessionId=owner", "", "", "forbidden", 403},
		{"GET", "/api/approvals/appr-unit", "", "", "forbidden", 403},
		{"POST", "/api/approvals/appr-unit", `{"decision":"allow"}`, "", "forbidden", 403},
		{"POST", "/api/approvals/appr-unit", "{", sol30Loopback, "bad_request", 400},
		{"POST", "/api/approvals/appr-unit", `{"decision":"later"}`, sol30Loopback, "bad_decision", 400},
		{"POST", "/api/approvals/appr-unit", `{"decision":"` + strings.Repeat("x", 16<<10) + `"}`, sol30Loopback, "body_too_large", 413},
	} {
		res := sol30Request(t, f.m, tc.method, tc.path, tc.body, tc.remote, tc.status)
		if res["ok"] != false || res["code"] != tc.code {
			t.Fatalf("%s %s unhandled request: %v", tc.method, tc.path, res)
		}
	}

	tool := coreaction.ToolName("workflow.start")
	f.sql.ExpectQuery(`FROM approvals WHERE session_id = \? ORDER BY`).WithArgs("owner").
		WillReturnRows(sol30ApprovalRows(tool, "{}", "owner", "", 0)).
		RowsWillBeClosed()
	resp := sol30Request(t, f.m, "GET", "/api/approvals?sessionId=%20owner%20", "", sol30Loopback, 200)
	list, ok := resp["approvals"].([]any)
	if !ok || len(list) != 1 {
		t.Fatalf("expected one scoped approval: %v", resp)
	}
	data := sol30Object(t, list[0])
	if data["id"] != "appr-unit" || data["tool"] != tool || data["status"] != "pending" ||
		data["sessionId"] != nil || data["sandbox"] != sandboxWorkspaceWrite {
		t.Fatalf("scoped list projection = %v", data)
	}
	f.sql.ExpectQuery("FROM approvals WHERE id =").WithArgs("appr-unit").
		WillReturnRows(sol30ApprovalRows(tool, "{}", "owner", "", 0))
	get := sol30Request(t, f.m, "GET", "/api/approvals/appr-unit", "", sol30Loopback, 200)
	if !reflect.DeepEqual(get["approval"], data) {
		t.Fatalf("approval GET and list project different records: %v, %v", get, data)
	}
	f.sql.ExpectQuery("FROM approvals WHERE").WillReturnError(errors.New("approval list offline"))
	errResponse := sol30Request(t, f.m, "GET", "/api/approvals", "", sol30Loopback, 500)
	if errResponse["ok"] != false || errResponse["code"] != "internal" {
		t.Fatalf("approval list storage error = %v", errResponse)
	}
	f.sql.ExpectQuery("FROM approvals WHERE id =").WithArgs("absent").WillReturnError(sql.ErrNoRows)
	absent := sol30Request(t, f.m, "GET", "/api/approvals/absent", "", sol30Loopback, 404)
	if absent["code"] != "not_found" {
		t.Fatalf("missing approval = %v", absent)
	}
}

func TestUnitSol30PermissionHTTPRejectsInvalidUpdatesAndConfirmsEscalation(t *testing.T) {
	f := unitLoop(t)
	for _, tc := range []struct{ raw, code string }{
		{"{}", "bad_request"},
		{"{", "bad_request"},
		{`{"sessionId":"owner","mode":"admin"}`, "invalid_sandbox"},
		{`{"sessionId":"owner","policy":"sometimes"}`, "invalid_approval"},
		{`{"sessionId":"owner","mode":"danger-full-access"}`, "confirmation_required"},
		{`{"sessionId":"owner","mode":"danger-full-access","confirm":"later","ack":false}`, "confirmation_required"},
	} {
		result := sol30Request(t, f.m, "POST", "/api/permissions", tc.raw, "", 400)
		if result["ok"] != false || result["code"] != tc.code {
			t.Fatalf("permission update %s = %v", tc.raw, result)
		}
	}
	if len(f.events.entries) != 0 || f.m.currentPermissions("owner").Sandbox != sandboxWorkspaceWrite {
		t.Fatalf("rejected changes affected settings: %v, %v", f.m.currentPermissions("owner"), f.events.entries)
	}
	got := sol30Request(t, f.m, "POST", "/api/permissions",
		`{"sessionId":"owner","mode":" DANGER-FULL-ACCESS ","policy":" Ask ","ack":"yes"}`, "", 200)
	permissions := sol30Object(t, got["permissions"])
	if permissions["mode"] != sandboxFullAccess || permissions["sandbox"] != sandboxFullAccess ||
		permissions["policy"] != approvalAsk || permissions["approval"] != approvalAsk {
		t.Fatalf("legacy input did not normalize settings: %v", got)
	}
	updated := sol30Request(t, f.m, "POST", "/api/permissions", `{"sessionId":"owner","approval":"never"}`, "", 200)
	if updated["mode"] != sandboxFullAccess || updated["policy"] != approvalNever {
		t.Fatalf("partial update lost confirmed sandbox: %v", updated)
	}
	owner := sol30Request(t, f.m, "GET", "/api/permissions?sessionId=owner", "", "", 200)
	other := sol30Request(t, f.m, "GET", "/api/permissions?sessionId=another", "", "", 200)
	if owner["mode"] != sandboxFullAccess || owner["policy"] != approvalNever ||
		other["mode"] != sandboxWorkspaceWrite || other["policy"] != approvalAuto {
		t.Fatalf("permission state escaped session scope: owner=%v other=%v", owner, other)
	}
	if got := f.events.kinds(); !reflect.DeepEqual(got, []string{"permission.changed", "permission.changed"}) {
		t.Fatalf("permission audit = %v", got)
	}
}

func TestUnitSol30ApprovalHTTPNormalizesLegacyDenialAndLocksClaim(t *testing.T) {
	f := unitLoop(t)
	tool := coreaction.ToolName("workflow.start")
	f.sql.ExpectQuery("FROM approvals WHERE id =").WithArgs("appr-unit").
		WillReturnRows(sol30ApprovalRows(tool, "{}", "owner", "", 0))
	f.write("UPDATE approvals SET status=", "denied", "denied by user", "deny", sqlmock.AnyArg(),
		"user", "done", "appr-unit", sqlmock.AnyArg())
	f.write("INSERT OR IGNORE INTO messages", "msg-report-appr-unit", "owner", RoleAgent,
		"已拒绝该工具调用，未执行："+tool, sqlmock.AnyArg(), StatusDone, tool, "appr-unit", CategoryProgress)
	response := sol30Request(t, f.m, "POST", "/api/approvals/appr-unit?sessionId=owner",
		`{"decision":" DENIED "}`, sol30Loopback, 200)
	approval := sol30Object(t, response["approval"])
	if response["status"] != "denied" || response["result"] != "denied by user" ||
		approval["decision"] != "deny" || approval["decidedBy"] != "user" ||
		!reflect.DeepEqual(f.events.kinds(), []string{"approval.resolved", eventlog.TypeMessageCreated}) {
		t.Fatalf("legacy denial was not normalized or audited: %v, events=%v", response, f.events.kinds())
	}
	f.sql.ExpectQuery("FROM approvals WHERE id =").WithArgs("appr-unit").
		WillReturnRows(sol30ApprovalRows(tool, "{}", "owner", "", 0))
	f.sql.ExpectBegin()
	f.sql.ExpectExec("UPDATE approvals SET status=").WithArgs("approved", "", "allow_once", sqlmock.AnyArg(),
		"user", "executing", "appr-unit", sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
	f.sql.ExpectRollback()
	retry := sol30Request(t, f.m, "POST", "/api/approvals/appr-unit?sessionId=owner",
		`{"decision":"approved"}`, sol30Loopback, 409)
	if retry["ok"] != false || retry["code"] != "conflict" || len(f.events.entries) != 2 {
		t.Fatalf("duplicate decision changed prior resolution: %v, events=%v", retry, f.events.entries)
	}
}
