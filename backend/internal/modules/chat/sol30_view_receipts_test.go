package chat

import (
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreaction "simo/internal/core/action"
	"simo/internal/core/eventlog"
	coreTask "simo/internal/core/task"
)

const sol30PageID = "view-action-checklist"

func sol30ViewRow(t *testing.T, f loopFixture, page, owner, state string, version int, schema map[string]any) {
	t.Helper()
	f.sql.ExpectQuery("SELECT schema_json,session_id,status,title,current_version,updated_at").
		WithArgs(page).WillReturnRows(sqlmock.NewRows([]string{"schema_json", "session_id", "status", "title", "current_version", "updated_at"}).
		AddRow(sol30JSON(t, schema), owner, state, "Checklist", version, 303))
}

func sol30ViewBlock(action string) map[string]any {
	return map[string]any{"id": "controls", "type": "action", "actions": []any{
		map[string]any{"id": "run", "action": action},
	}}
}

func sol30ViewActionInput(t *testing.T, session, block, operation string, fields map[string]any) string {
	t.Helper()
	args := map[string]any{"sessionId": session, "source": map[string]any{
		"kind": "view", "pageId": sol30PageID, "blockId": block, "actionId": "run",
	}}
	if operation != "" {
		args["idempotencyKey"] = operation
	}
	for key, value := range fields {
		args[key] = value
	}
	return sol30JSON(t, args)
}

func sol30ViewReceiptKey(t *testing.T, raw, action, operation string) (string, string) {
	t.Helper()
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
	if operation == "" {
		operation = hash
	}
	address := sol30JSON(t, []string{sol30PageID, "controls", "run", action, operation})
	return fmt.Sprintf("%x", sha256.Sum256([]byte(address))), hash
}

func sol30ViewClaim(f loopFixture, key, hash string, count int64) {
	f.sql.ExpectBegin()
	f.sql.ExpectExec("INSERT INTO view_action_receipts").WithArgs(key, sol30PageID, hash, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, count))
}

func sol30ScopedViewApprovalHash(t *testing.T, f loopFixture, owner, name, argsHash string) string {
	t.Helper()
	_, scope, err := actionRequestIdentity(owner, name, nil, f.m.currentPermissions(owner))
	if err != nil {
		t.Fatal(err)
	}
	return argsHash + "." + scope
}

func sol30ViewReplay(f loopFixture, key, hash, cachedHash string, cachedStatus int, cachedBody string) {
	sol30ViewClaim(f, key, hash, 0)
	f.sql.ExpectQuery("SELECT request_hash,response_status,response_json FROM view_action_receipts").
		WithArgs(key).WillReturnRows(sqlmock.NewRows([]string{"request_hash", "response_status", "response_json"}).
		AddRow(cachedHash, cachedStatus, cachedBody))
	f.sql.ExpectCommit()
}

type sol30CapturedString struct{ data string }

func (s *sol30CapturedString) Match(value driver.Value) bool {
	raw, ok := value.(string)
	s.data = raw
	return ok
}

func TestUnitSol30ViewWriteClaimsOnceAndRejectsConflictingParameters(t *testing.T) {
	f := unitLoop(t)
	port := &sol30TaskAdmin{sol30Tasks: &sol30Tasks{rows: []coreTask.Task{
		{ID: "task-1", SessionID: "owner", Status: "running"}, {ID: "task-2", SessionID: "owner", Status: "running"},
	}}}
	f.m.taskSvc = port
	const action = "task.cancel"
	schema := map[string]any{"blocks": []any{sol30ViewBlock(action)}}
	// checkViewAction normalizes a taskId alias before the durable request is hashed.
	raw := sol30ViewActionInput(t, "owner", "controls", "cancel-op", map[string]any{"taskId": "task-1"})
	normalized := sol30ViewActionInput(t, "owner", "controls", "cancel-op", map[string]any{"taskId": "task-1", "id": "task-1"})
	key, hash := sol30ViewReceiptKey(t, normalized, action, "cancel-op")
	sol30ViewRow(t, f, sol30PageID, "owner", "active", 8, schema)
	sol30ViewClaim(f, key, hash, 1)
	f.sql.ExpectCommit()
	cache := &sol30CapturedString{}
	f.write("UPDATE view_action_receipts SET response_status=", 200, cache, key)

	first := sol30Request(t, f.m, "POST", "/api/actions/"+action, raw, "", 200)
	data := sol30Object(t, first["data"])
	if data["id"] != "task-1" || data["status"] != "cancelled" ||
		!reflect.DeepEqual(port.cancelled, []string{"task-1"}) {
		t.Fatalf("wrong task was mutated: response=%v, dispatch=%v", first, port.cancelled)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(cache.data), &decoded); err != nil || !reflect.DeepEqual(decoded, first) {
		t.Fatalf("durable response differs from HTTP payload: %s, %v", cache.data, err)
	}
	if len(f.events.entries) != 1 || f.events.entries[0].typ != eventlog.TypeActionExecuted {
		t.Fatalf("expected only one action execution audit: %v", f.events.entries)
	}
	source := sol30Object(t, sol30Object(t, f.events.entries[0].data)["source"])
	if source["pageId"] != sol30PageID || source["blockId"] != "controls" || source["actionId"] != "run" {
		t.Fatalf("audit lost view origin: %v", source)
	}

	sol30ViewRow(t, f, sol30PageID, "owner", "active", 8, schema)
	sol30ViewReplay(f, key, hash, hash, 200, cache.data)
	replay := sol30Request(t, f.m, "POST", "/api/actions/"+action, raw, "", 200)
	if !reflect.DeepEqual(replay, first) || len(port.cancelled) != 1 || len(f.events.entries) != 1 {
		t.Fatalf("action was re-executed on replay: %v, port=%v, audit=%v", replay, port.cancelled, f.events.entries)
	}

	conflictRaw := sol30ViewActionInput(t, "owner", "controls", "cancel-op", map[string]any{"id": "task-2"})
	_, conflictHash := sol30ViewReceiptKey(t, conflictRaw, action, "cancel-op")
	sol30ViewRow(t, f, sol30PageID, "owner", "active", 8, schema)
	sol30ViewReplay(f, key, conflictHash, hash, 200, cache.data)
	conflict := sol30Request(t, f.m, "POST", "/api/actions/"+action, conflictRaw, "", 409)
	sol30ErrorCode(t, conflict, "VIEW_REQUEST_CONFLICT")
	if !reflect.DeepEqual(port.cancelled, []string{"task-1"}) {
		t.Fatalf("conflicting request changed a task: %v", port.cancelled)
	}
}

func TestUnitSol30ViewSourceScopeAndBindingBeforeExecution(t *testing.T) {
	for _, tc := range []struct {
		name, caller, blockID, storedAction, taskOwner, code string
	}{
		{"different page owner", "outsider", "controls", "task.get", "owner", "VIEW_CROSS_SESSION_DENIED"},
		{"undeclared block", "owner", "missing", "task.get", "owner", "VIEW_ACTION_NOT_ALLOWED"},
		{"action differs from binding", "owner", "controls", "task.cancel", "owner", "VIEW_ACTION_NOT_ALLOWED"},
		{"foreign task", "owner", "controls", "task.get", "outsider", "VIEW_CROSS_SESSION_DENIED"},
		{"authorized task projection", "owner", "controls", "task.get", "owner", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			tasks := &sol30Tasks{rows: []coreTask.Task{{ID: "owned-task", SessionID: tc.taskOwner, Title: "Check quote"}}}
			f.m.taskSvc = tasks
			sol30ViewRow(t, f, sol30PageID, "owner", "active", 3, map[string]any{"blocks": []any{sol30ViewBlock(tc.storedAction)}})
			raw := sol30ViewActionInput(t, tc.caller, tc.blockID, "", map[string]any{"taskId": "owned-task"})
			if tc.code != "" {
				errorData := sol30Request(t, f.m, "POST", "/api/actions/task.get", raw, "", 403)
				sol30ErrorCode(t, errorData, tc.code)
				if len(f.events.entries) != 0 || len(tasks.getIDs) > 1 {
					t.Fatalf("rejected action was executed: lookups=%v, events=%v", tasks.getIDs, f.events.entries)
				}
				return
			}
			res := sol30Request(t, f.m, "POST", "/api/actions/task.get", raw, "", 200)
			data := sol30Object(t, res["data"])
			if data["id"] != "owned-task" || data["sessionId"] != "owner" || data["title"] != "Check quote" {
				t.Fatalf("bound task projection = %v", data)
			}
			if len(f.events.entries) != 1 || f.events.entries[0].typ != eventlog.TypeActionExecuted {
				t.Fatalf("bound read audit = %v", f.events.entries)
			}
		})
	}
}

func TestUnitSol30ViewReceiptFailureAndRetrySemantics(t *testing.T) {
	for _, tc := range []struct {
		name, action, code string
		wantStatus         int
	}{
		{"rejected actions release the claim", "chat.send_card", "CARD_FALLBACK_REQUIRED", 400},
		{"initial claim failure prevents any side effects", "permission.set", "internal", 500},
		{"result write failure preserves accepted action", "permission.set", "internal", 500},
		{"incomplete result never repeats action", "permission.set", "VIEW_ACTION_PENDING", 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			sol30ViewRow(t, f, sol30PageID, "owner", "active", 3, map[string]any{"blocks": []any{sol30ViewBlock(tc.action)}})
			raw := sol30ViewActionInput(t, "owner", "controls", "", map[string]any{"sandbox": "read-only"})
			key, hash := sol30ViewReceiptKey(t, raw, tc.action, "")
			switch tc.name {
			case "rejected actions release the claim":
				sol30ViewClaim(f, key, hash, 1)
				f.sql.ExpectCommit()
				f.write("DELETE FROM view_action_receipts", key)
			case "initial claim failure prevents any side effects":
				f.sql.ExpectBegin()
				f.sql.ExpectExec("INSERT INTO view_action_receipts").WithArgs(key, sol30PageID, hash, sqlmock.AnyArg()).
					WillReturnError(errors.New("claim storage unavailable"))
				f.sql.ExpectRollback()
			case "result write failure preserves accepted action":
				sol30ViewClaim(f, key, hash, 1)
				f.sql.ExpectCommit()
				f.sql.ExpectBegin()
				f.sql.ExpectExec("UPDATE view_action_receipts").WithArgs(200, sqlmock.AnyArg(), key).
					WillReturnError(errors.New("result storage unavailable"))
				f.sql.ExpectRollback()
			case "incomplete result never repeats action":
				sol30ViewReplay(f, key, hash, hash, 0, "")
			}
			res := sol30Request(t, f.m, "POST", "/api/actions/"+tc.action, raw, "", tc.wantStatus)
			if tc.code == "internal" {
				if res["ok"] != false || res["code"] != tc.code {
					t.Fatalf("unexpected storage failure response: %v", res)
				}
			} else {
				sol30ErrorCode(t, res, tc.code)
			}
			outcome := f.m.currentPermissions("owner").Sandbox
			if tc.name == "result write failure preserves accepted action" {
				if outcome != sandboxReadOnly || len(f.events.entries) != 1 {
					t.Fatalf("accepted operation was lost: sandbox=%s, events=%v", outcome, f.events.entries)
				}
			} else if outcome != sandboxWorkspaceWrite || len(f.events.entries) != 0 {
				t.Fatalf("failed or incomplete claim produced an action: sandbox=%s, events=%v", outcome, f.events.entries)
			}
		})
	}
}

func TestUnitSol30ViewReplayReflectsCurrentApprovalOutcome(t *testing.T) {
	const action = "workflow.start"
	const cached = `{"ok":false,"error":{"code":"APPROVAL_REQUIRED","approvalId":"appr-test"}}`
	for _, tc := range []struct {
		label, state, dispatch, result, code string
		status                               int
		want                                 any
	}{
		{"pending retains original approval", "pending", "", "", "APPROVAL_REQUIRED", 409, nil},
		{"approval recorded, dispatch still running", "approved", "executing", "", "VIEW_ACTION_PENDING", 409, nil},
		{"failed execution", "approved", "done", " Error: unavailable", "VIEW_ACTION_FAILED", 409, nil},
		{"structured execution result", "approved", "done", `{"workflowId":"wf-42"}`, "", 200, map[string]any{"workflowId": "wf-42"}},
		{"text execution result", "approved", "done", "Queued", "", 200, "Queued"},
		{"denied approval is closed", "denied", "done", "", "VIEW_APPROVAL_CLOSED", 403, nil},
		{"removed approval", "", "", "", "VIEW_APPROVAL_UNAVAILABLE", 409, nil},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := unitLoop(t)
			port := &sol30WorkflowPort{}
			f.m.taskSvc = port
			sol30ViewRow(t, f, sol30PageID, "owner", "active", 4, map[string]any{"blocks": []any{sol30ViewBlock(action)}})
			args := sol30ViewActionInput(t, "owner", "controls", "approve-once", map[string]any{"title": "Review"})
			key, hash := sol30ViewReceiptKey(t, args, action, "approve-once")
			sol30ViewReplay(f, key, sol30ScopedViewApprovalHash(t, f, "owner", action, hash), hash, 409, cached)
			query := f.sql.ExpectQuery("SELECT status,result,dispatch_state,sandbox,expires_at,tool FROM approvals").WithArgs("appr-test", "owner")
			if tc.state == "" {
				query.WillReturnError(sql.ErrNoRows)
			} else {
				query.WillReturnRows(sqlmock.NewRows([]string{"status", "result", "dispatch_state", "sandbox", "expires_at", "tool"}).
					AddRow(tc.state, tc.result, tc.dispatch, sandboxWorkspaceWrite, int64(0), coreaction.ToolName(action)))
			}
			resp := sol30Request(t, f.m, "POST", "/api/actions/"+action, args, "", tc.status)
			if tc.code == "" {
				if resp["ok"] != true || resp["action"] != action || !reflect.DeepEqual(resp["data"], tc.want) {
					t.Fatalf("approved response = %v", resp)
				}
			} else {
				errData := sol30ErrorCode(t, resp, tc.code)
				if tc.state == "pending" && errData["approvalId"] != "appr-test" {
					t.Fatalf("pending replay changed approval ID: %v", errData)
				}
			}
			if port.input.SessionID != "" || len(f.events.entries) != 0 {
				t.Fatalf("view retry executed workflow again: %+v, %v", port.input, f.events.entries)
			}
		})
	}
}

func TestUnitSol30BoundReadFailureDoesNotExposePortDetails(t *testing.T) {
	f := unitLoop(t)
	tasks := &sol30Tasks{err: errors.New("private backend path")}
	f.m.taskSvc = tasks
	const action = "task.list"
	sol30ViewRow(t, f, sol30PageID, "owner", "active", 4, map[string]any{"blocks": []any{sol30ViewBlock(action)}})
	body := sol30ViewActionInput(t, "owner", "controls", "", nil)
	reply := sol30Request(t, f.m, "POST", "/api/actions/"+action, body, "", 500)
	if reply["ok"] != false || reply["code"] != "internal" || reply["data"] != nil ||
		!reflect.DeepEqual(tasks.listScopes, []string{"owner"}) || len(f.events.entries) != 0 ||
		reply["error"] == tasks.err.Error() {
		t.Fatalf("failed bound read response=%v, scopes=%v, audit=%v", reply, tasks.listScopes, f.events.entries)
	}
}

func TestUnitSol30NewViewApprovalIsStoredInReceiptForRetry(t *testing.T) {
	f := unitLoop(t)
	workflow := &sol30WorkflowPort{}
	f.m.taskSvc = workflow
	const action, owner = "workflow.start", "owner"
	schema := map[string]any{"blocks": []any{sol30ViewBlock(action)}}
	raw := sol30ViewActionInput(t, owner, "controls", "start-review", map[string]any{"title": "Review"})
	key, hash := sol30ViewReceiptKey(t, raw, action, "start-review")
	hash = sol30ScopedViewApprovalHash(t, f, owner, action, hash)
	sol30ViewRow(t, f, sol30PageID, owner, "active", 3, schema)
	sol30ViewClaim(f, key, hash, 1)
	f.sql.ExpectCommit()
	tool := coreaction.ToolName(action)
	f.sql.ExpectQuery("FROM action_approval_receipts").WithArgs(owner, sqlmock.AnyArg()).WillReturnError(sql.ErrNoRows)
	const normalized = `{"sessionId":"owner","title":"Review"}`
	f.sql.ExpectQuery("SELECT 1 FROM approval_grants").WithArgs(owner, tool, "args:"+normalized, "args:"+normalized, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnError(sql.ErrNoRows)
	f.sql.ExpectQuery("SELECT 1 FROM approval_grants").WithArgs(owner, tool, "args:"+raw, "args:"+raw, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnError(sql.ErrNoRows)
	approvalID := &sol30GeneratedID{prefix: "appr-"}
	f.sql.ExpectBegin()
	f.sql.ExpectExec("INSERT INTO approvals").WithArgs(approvalID, tool, normalized, "pending", "R3", sandboxWorkspaceWrite, owner,
		sqlmock.AnyArg(), sqlmock.AnyArg(), "deny_and_pause", []byte(`{"taskId":""}`), "", 0).
		WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectExec("INSERT INTO action_approval_receipts").WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), approvalID, false, false, "Error: "+workflowUnavailableMessage).
		WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectCommit()
	cache := &sol30CapturedString{}
	f.write("UPDATE view_action_receipts", 409, cache, key)

	first := sol30Request(t, f.m, "POST", "/api/actions/"+action, raw, "", 409)
	if data := sol30ErrorCode(t, first, "APPROVAL_REQUIRED"); data["approvalId"] != approvalID.id {
		t.Fatalf("first request lost approval: %v", first)
	}
	sol30ViewRow(t, f, sol30PageID, owner, "active", 3, schema)
	sol30ViewReplay(f, key, hash, hash, 409, cache.data)
	f.sql.ExpectQuery("SELECT status,result,dispatch_state,sandbox,expires_at,tool FROM approvals").WithArgs(approvalID.id, owner).
		WillReturnRows(sqlmock.NewRows([]string{"status", "result", "dispatch_state", "sandbox", "expires_at", "tool"}).
			AddRow("pending", "", "", sandboxWorkspaceWrite, int64(0), coreaction.ToolName(action)))
	replay := sol30Request(t, f.m, "POST", "/api/actions/"+action, raw, "", 409)
	if !reflect.DeepEqual(replay, first) || len(f.events.entries) != 0 || workflow.input.SessionID != "" {
		t.Fatalf("view replay did not retain pending approval: %v, workflow=%+v, audit=%v", replay, workflow.input, f.events.entries)
	}
}

func TestUnitM20R3LegacyViewReadRequiresTheSameApprovalIdentity(t *testing.T) {
	const action, owner = "workflow.start", "owner"
	for _, tc := range []struct {
		name, body, state, sandbox, tool, code string
		cachedStatus, status                   int
		deadline                               int64
	}{
		{"unbound historical success", `{"ok":true,"data":{"id":"historical-workflow"}}`, "", "", "", "VIEW_APPROVAL_UNAVAILABLE", 200, 409, 0},
		{"matching expired approval before sweep", `{"ok":false,"error":{"approvalId":"older"}}`, "pending", sandboxWorkspaceWrite, coreaction.ToolName(action), "VIEW_APPROVAL_CLOSED", 409, 403, 1},
		{"wrong approved sandbox", `{"ok":false,"error":{"approvalId":"older"}}`, "approved", sandboxFullAccess, coreaction.ToolName(action), "VIEW_APPROVAL_CLOSED", 409, 403, 0},
		{"wrong approved tool", `{"ok":false,"error":{"approvalId":"older"}}`, "approved", sandboxWorkspaceWrite, coreaction.ToolName("task.create"), "VIEW_APPROVAL_CLOSED", 409, 403, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			args := sol30ViewActionInput(t, owner, "controls", "previous-view", map[string]any{"title": "核对旧凭证"})
			key, rawHash := sol30ViewReceiptKey(t, args, action, "previous-view")
			sol30ViewRow(t, f, sol30PageID, owner, "active", 3, map[string]any{"blocks": []any{sol30ViewBlock(action)}})
			sol30ViewReplay(f, key, sol30ScopedViewApprovalHash(t, f, owner, action, rawHash), rawHash, tc.cachedStatus, tc.body)
			if tc.state != "" {
				f.sql.ExpectQuery("SELECT status,result,dispatch_state,sandbox,expires_at,tool FROM approvals").WithArgs("older", owner).
					WillReturnRows(sqlmock.NewRows([]string{"status", "result", "dispatch_state", "sandbox", "expires_at", "tool"}).
						AddRow(tc.state, `{"id":"historical-workflow"}`, "done", tc.sandbox, tc.deadline, tc.tool))
			}
			reply := sol30Request(t, f.m, "POST", "/api/actions/"+action, args, sol30Loopback, tc.status)
			if details := sol30ErrorCode(t, reply, tc.code); details["approvalId"] != nil || reply["data"] != nil {
				t.Fatalf("view disclosed a historical result without a current approval binding: %v", reply)
			}
		})
	}
}
