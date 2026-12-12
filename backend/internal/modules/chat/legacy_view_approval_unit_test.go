package chat

import (
	"context"
	"database/sql"
	"errors"
	"github.com/DATA-DOG/go-sqlmock"
	"net/http/httptest"
	coreaction "simo/internal/core/action"
	"simo/internal/core/eventlog"
	"strings"
	"testing"
)

func TestUnitLegacyViewApprovalHoldsTheClickAcrossUncertainWrites(t *testing.T) {
	const action = "workflow.start"
	const session = "owner"
	for _, tc := range []struct {
		mode           string
		granted, retry bool
		status         int
		code           string
	}{
		{"approved", true, false, 200, ""}, {"dispatcher stopped", true, false, 500, "ACTION_INTERNAL"},
		{"pending", false, false, 409, "APPROVAL_REQUIRED"}, {"insert rejected", false, true, 503, "APPROVAL_UNAVAILABLE"},
		{"commit uncertain", false, false, 503, "APPROVAL_UNAVAILABLE"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f := unitLoop(t)
			port := &sol30WorkflowPort{}
			if tc.mode == "dispatcher stopped" {
				port.err = errors.New("dispatch unavailable")
			}
			f.m.taskSvc = port
			schema := map[string]any{"blocks": []any{sol30ViewBlock(action)}}
			body := sol30ViewActionInput(t, session, "controls", "", map[string]any{"title": "Review board"})
			key, hash := sol30ViewReceiptKey(t, body, action, "")
			sol30ViewRow(t, f, sol30PageID, session, "active", 1, schema)
			sol30ViewClaim(f, key, hash, 1)
			f.sql.ExpectCommit()
			tool := coreaction.ToolName(action)
			grant := f.sql.ExpectQuery("SELECT 1 FROM approval_grants").WithArgs(session, tool, "args:"+body, "args:"+body, sqlmock.AnyArg(), sqlmock.AnyArg())
			id := &sol30GeneratedID{prefix: "appr-"}
			if tc.granted {
				grant.WillReturnRows(sqlmock.NewRows([]string{"found"}).AddRow(1))
			} else {
				grant.WillReturnError(sql.ErrNoRows)
				f.sql.ExpectBegin()
				insert := f.sql.ExpectExec("INSERT INTO approvals").WithArgs(id, tool, body, "pending", "R3", sandboxWorkspaceWrite, session, sqlmock.AnyArg(), sqlmock.AnyArg(), "deny_and_pause", []byte(`{"taskId":""}`), "", 0)
				if tc.retry {
					insert.WillReturnError(errors.New("storage unavailable"))
					f.sql.ExpectRollback()
				} else {
					insert.WillReturnResult(sqlmock.NewResult(1, 1))
					commit := f.sql.ExpectCommit()
					if tc.mode == "commit uncertain" {
						commit.WillReturnError(errors.New("commit failed"))
					}
				}
			}
			cache := &sol30CapturedString{}
			if tc.retry {
				f.write("DELETE FROM view_action_receipts", key)
			} else {
				f.write("UPDATE view_action_receipts", tc.status, cache, key)
			}
			reply := sol30Request(t, f.m, "POST", "/api/actions/"+action, body, "", tc.status)
			if tc.status == 200 {
				if sol30Object(t, reply["data"])["id"] != "wf-1" || len(f.events.entries) != 1 || f.events.entries[0].typ != eventlog.TypeActionExecuted {
					t.Fatal(reply, f.events.entries)
				}
			} else {
				reason := sol30ErrorCode(t, reply, tc.code)
				if tc.status == 409 && reason["approvalId"] != id.id {
					t.Fatal(reason)
				}
				if tc.status == 503 && (strings.Contains(stringArg(reason, "message"), "重试") != tc.retry || reason["approvalId"] != nil) {
					t.Fatal(reason)
				}
				if len(f.events.entries) != 0 {
					t.Fatal(f.events.entries)
				}
			}
			if (port.input.SessionID == session) != tc.granted {
				t.Fatal(port.input)
			}
			if !tc.retry && !strings.Contains(cache.data, tc.code) {
				t.Fatal(cache.data)
			}
		})
	}
}

func TestUnitLegacyViewReceiptUsesOperatorScopeAndCanonicalWorkflow(t *testing.T) {
	f := unitLoop(t)
	const name = "workflow.pause"
	const session = "owner"
	ctx := context.WithValue(t.Context(), localDecisionKey{}, true)
	ctx = context.WithValue(ctx, validatedViewAction{}, true)
	args := map[string]any{"id": "wf-7", "idempotencyKey": "pause-once"}
	key, hash, err := actionRequestIdentity(session, "operator:"+name, args, f.m.currentPermissions(session))
	if err != nil {
		t.Fatal(err)
	}
	args["source"] = map[string]any{"kind": "view"}
	args["workflowId"] = "wf-7"
	f.sql.ExpectBegin()
	f.sql.ExpectExec("INSERT INTO action_execution_receipts").WithArgs(key, hash, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
	f.sql.ExpectQuery("SELECT request_hash,response_json FROM action_execution_receipts").WithArgs(key).WillReturnRows(sqlmock.NewRows([]string{"hash", "result"}).AddRow(hash, `{"id":"wf-7","status":"paused"}`))
	f.sql.ExpectCommit()
	reply, err := f.m.executeAction(ctx, session, name, args)
	if err != nil {
		t.Fatal(err)
	}
	if string(reply.(actionReplay).RawMessage) != `{"id":"wf-7","status":"paused"}` || args["workflowId"] != "wf-7" || args["source"] == nil {
		t.Fatal(reply, args)
	}
}

func TestUnitLegacyViewRefusesMissingServicesBeforeAnyWrite(t *testing.T) {
	f := unitLoop(t)
	f.m.events = nil
	f.m.taskSvc = nil
	denial := sol30Request(t, f.m, "POST", "/api/actions/session.delete", `{"id":"main"}`, "", 503)
	if denial["ok"] != false || denial["code"] != "DENIED_R4_AUDIT_UNAVAILABLE" || !strings.Contains(stringArg(denial, "error"), "拒绝审计当前不可用") {
		t.Fatal(denial)
	}
	for _, row := range []struct {
		name, session string
		args          map[string]any
		status        int
	}{
		{"task.list", "", nil, 404}, {"session.children", "owner", map[string]any{"id": "other"}, 404},
		{"team.message.send", "owner", map[string]any{"fromSessionId": "other"}, 403},
		{"file.deliverables", "owner", nil, 501}, {"team.board", "", nil, 400},
	} {
		_, err := f.m.executeAction(t.Context(), row.session, row.name, row.args)
		var public *actionError
		if !errors.As(err, &public) || public.Status != row.status {
			t.Fatalf("%s returned %v", row.name, err)
		}
	}
	w := httptest.NewRecorder()
	f.m.writeActionError(w, &actionError{Code: "INVALID_ACTION_ARGS", Message: "缺少参数"})
	if w.Code != 400 || !strings.Contains(w.Body.String(), "INVALID_ACTION_ARGS") {
		t.Fatal(w.Code, w.Body)
	}
}

func TestUnitLegacyViewDoesNotReplayTransientNavigationOnDuplicateTheme(t *testing.T) {
	f := unitLoop(t)
	j := &uiUnitJournal{loopEvents: f.events}
	f.m.events = j
	f.sql.ExpectBegin()
	f.sql.ExpectQuery("SELECT EXISTS").WithArgs("main").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	f.sql.ExpectQuery("SELECT payload FROM events").WithArgs(eventlog.TypeUIStateChanged, "main").WillReturnRows(sqlmock.NewRows([]string{"payload"}).AddRow(`{"sessionId":"main","revision":7,"theme":"light","themeRevision":3,"changed":"page","page":"tools"}`))
	f.sql.ExpectCommit()
	reply := sol30Request(t, f.m, "POST", "/api/actions/ui.theme.set", `{"theme":"light-tech"}`, "", 200)
	if sol30Object(t, reply["data"])["revision"] != float64(7) || len(j.saved) != 0 {
		t.Fatal(reply, j.saved)
	}
}
