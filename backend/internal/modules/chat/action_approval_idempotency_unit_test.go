package chat

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	coreaction "simo/internal/core/action"
	"simo/internal/core/eventlog"
)

func TestUnitM20R3ActionReadsTheDurableReceiptWithoutDispatchingAgain(t *testing.T) {
	for _, tc := range []struct {
		name                                string
		approvalID, state, dispatch, result any
		deadline                            any
		httpStatus, receiptStatus           int
		responseBody, errorCode, decision   string
		conflict                            bool
	}{
		{name: "pending", approvalID: "original", state: "pending", dispatch: "", result: "", deadline: int64(0), httpStatus: http.StatusConflict, errorCode: "APPROVAL_REQUIRED"},
		{name: "past pending deadline", approvalID: "original", state: "pending", dispatch: "", result: "", deadline: int64(1), httpStatus: http.StatusForbidden, errorCode: "APPROVAL_EXPIRED", decision: "deny"},
		{name: "denied", approvalID: "original", state: "denied", dispatch: "done", result: "denied", httpStatus: http.StatusForbidden, errorCode: "DENIED", decision: "deny"},
		{name: "unverified outstanding claim", approvalID: "original", state: "approved", dispatch: "executing", result: "", httpStatus: http.StatusServiceUnavailable, errorCode: "APPROVAL_OUTCOME_UNVERIFIED"},
		{name: "approved result", approvalID: "original", state: "approved", dispatch: "done", result: `{"id":"wf-persisted"}`, httpStatus: http.StatusOK, decision: "allow"},
		{name: "recorded failure", approvalID: "original", state: "approved", dispatch: "done", result: "Error: invisible physical path", httpStatus: http.StatusInternalServerError, errorCode: "ACTION_EXECUTION_FAILED"},
		{name: "missing legacy association", approvalID: "original", httpStatus: http.StatusServiceUnavailable, errorCode: "APPROVAL_OUTCOME_UNVERIFIED"},
		{name: "granted request awaiting result", httpStatus: http.StatusServiceUnavailable, errorCode: "APPROVAL_OUTCOME_UNVERIFIED"},
		{name: "completed granted request", receiptStatus: http.StatusOK, responseBody: `{"ok":true,"data":{"id":"wf-persisted"}}`, httpStatus: http.StatusOK, decision: "allow"},
		{name: "changed parameters", httpStatus: http.StatusConflict, errorCode: "ACTION_REQUEST_CONFLICT", conflict: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			port := &sol30WorkflowPort{}
			f.m.taskSvc = port
			def, _ := coreaction.Find("workflow.start")
			args := map[string]any{"sessionId": "owner", "title": "凭证", "idempotencyKey": "key"}
			key, hash, err := actionRequestIdentity("owner", def.Name, args, f.m.currentPermissions("owner"))
			if err != nil {
				t.Fatal(err)
			}
			if tc.conflict {
				hash = "different-parameters"
			}
			f.sql.ExpectQuery("FROM action_approval_receipts").WithArgs("owner", key).WillReturnRows(sqlmock.NewRows([]string{
				"request_hash", "approval_id", "response_status", "response_json", "status", "dispatch_state", "result", "expires_at",
			}).AddRow(hash, tc.approvalID, tc.receiptStatus, tc.responseBody, tc.state, tc.dispatch, tc.result, tc.deadline))
			payload := sol30Request(t, f.m, "POST", "/api/actions/workflow.start", sol30JSON(t, args), sol30Loopback, tc.httpStatus)
			if tc.errorCode != "" {
				sol30ErrorCode(t, payload, tc.errorCode)
				if payload["data"] != nil {
					t.Fatalf("failure exposed a result: %v", payload)
				}
			} else if item := sol30Object(t, payload["data"]); item["id"] != "wf-persisted" {
				t.Fatalf("result was not the stored receipt: %v", item)
			}
			if port.input.SessionID != "" {
				t.Fatalf("replay reached the workflow executor: %+v", port.input)
			}
			if tc.decision == "" {
				if len(f.events.entries) != 0 {
					t.Fatalf("unfinished or invalid operation emitted a success audit: %v", f.events.entries)
				}
				return
			}
			if len(f.events.entries) != 1 || f.events.entries[0].typ != eventlog.TypeActionExecuted {
				t.Fatalf("missing replay audit: %v", f.events.entries)
			}
		})
	}
}

func TestUnitM20R3ReceiptReadFailureDoesNotReopenApprovalOrDispatch(t *testing.T) {
	f := unitLoop(t)
	f.sql.ExpectQuery("FROM action_approval_receipts").WithArgs("owner", sqlmock.AnyArg()).WillReturnError(errors.New("receipt unavailable"))
	response := sol30Request(t, f.m, "POST", "/api/actions/workflow.start", `{"sessionId":"owner","title":"报告"}`, sol30Loopback, 503)
	if failure := sol30ErrorCode(t, response, "APPROVAL_UNAVAILABLE"); failure["approvalId"] != nil || response["data"] != nil {
		t.Fatalf("failed receipt claimed an approval or a workflow: %v", response)
	}
}

func TestUnitM20R3ViewReplayUsesPublicViewErrorsAfterAuthorization(t *testing.T) {
	def, _ := coreaction.Find("workflow.start")
	for _, tc := range []struct {
		name, state, dispatch, result, code string
		expiresAt                           int64
		conflict                            bool
		status                              int
	}{
		{"conflicted explicit key", "pending", "", "", "VIEW_REQUEST_CONFLICT", 0, true, http.StatusConflict},
		{"execution still unverified", "approved", "executing", "", "VIEW_ACTION_PENDING", 0, false, http.StatusConflict},
		{"overdue before sweep", "pending", "", "", "VIEW_APPROVAL_CLOSED", 1, false, http.StatusForbidden},
		{"refused", "denied", "done", "", "VIEW_APPROVAL_CLOSED", 0, false, http.StatusForbidden},
		{"effect failed", "approved", "done", "Error: private information", "VIEW_ACTION_FAILED", 0, false, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			args := map[string]any{"sessionId": "owner", "title": "复核交易", "idempotencyKey": "view-key"}
			key, hash, err := actionRequestIdentity("owner", def.Name, args, f.m.currentPermissions("owner"))
			if err != nil {
				t.Fatal(err)
			}
			if tc.conflict {
				hash = "different-args"
			}
			f.sql.ExpectQuery("FROM action_approval_receipts").WithArgs("owner", key).WillReturnRows(sqlmock.NewRows([]string{
				"request_hash", "approval_id", "response_status", "response_json", "status", "dispatch_state", "result", "expires_at",
			}).AddRow(hash, "approval", 0, "", tc.state, tc.dispatch, tc.result, tc.expiresAt))
			request := httptest.NewRequest(http.MethodPost, "/api/actions/workflow.start", nil).WithContext(t.Context())
			response := httptest.NewRecorder()
			if retry := f.m.executeKeyedApprovalAction(response, request, def, "owner", args, map[string]any{"kind": "view"}, true); retry || response.Code != tc.status {
				t.Fatalf("view error %d %s was classified as a new retry: %v", response.Code, response.Body, retry)
			}
			body := map[string]any{}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if reply := sol30ErrorCode(t, body, tc.code); reply["approvalId"] != nil || body["data"] != nil {
				t.Fatalf("view exposed an unapproved result: %v", body)
			}
		})
	}
}

func TestUnitM20R3GrantedContenderUsesTheClaimWinnersReceipt(t *testing.T) {
	f := unitLoop(t)
	port := &sol30WorkflowPort{}
	f.m.taskSvc = port
	const raw = `{"sessionId":"owner","title":"进度凭证"}`
	def, _ := coreaction.Find("workflow.start")
	key, hash, err := actionRequestIdentity("owner", def.Name, map[string]any{"sessionId": "owner", "title": "进度凭证"}, f.m.currentPermissions("owner"))
	if err != nil {
		t.Fatal(err)
	}
	f.sql.ExpectQuery("FROM action_approval_receipts").WithArgs("owner", key).WillReturnError(sql.ErrNoRows)
	f.sql.ExpectQuery("SELECT 1 FROM approval_grants").WithArgs("owner", coreaction.ToolName(def.Name), "args:"+raw, "args:"+raw, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"found"}).AddRow(1))
	f.sql.ExpectBegin()
	f.sql.ExpectExec("INSERT INTO action_approval_receipts").WithArgs(key, hash, nil, false, true, "Error: "+workflowUnavailableMessage).WillReturnResult(sqlmock.NewResult(0, 0))
	f.sql.ExpectRollback()
	f.sql.ExpectQuery("FROM action_approval_receipts").WithArgs("owner", key).WillReturnRows(sqlmock.NewRows([]string{
		"request_hash", "approval_id", "response_status", "response_json", "status", "dispatch_state", "result", "expires_at",
	}).AddRow(hash, nil, http.StatusOK, `{"ok":true,"data":{"id":"already-executed"}}`, nil, nil, nil, nil))
	response := sol30Request(t, f.m, "POST", "/api/actions/workflow.start", raw, sol30Loopback, http.StatusOK)
	if result := sol30Object(t, response["data"]); result["id"] != "already-executed" || port.input.SessionID != "" {
		t.Fatalf("approval receipt collision reran the action: %v / %+v", result, port.input)
	}
}

func TestUnitM20R3ActionIdentityDoesNotChangeTheOriginalApprovalPayload(t *testing.T) {
	const plan = `{"tasks":[{"title":"核查"}], "title":"计划"}`
	input := normalizeApprovalActionArgs("workflow.start", "child", map[string]any{
		"plan": plan, "id": "child", "sessionId": "child", "_positional": []string{"option"}, "idempotencyKey": "explicit",
	})
	canonical := keyedApprovalIdentity("workflow.start", input)
	if input["plan"] != plan || canonical["plan"].(map[string]any)["title"] != "计划" || input["id"] != nil || input["idempotencyKey"] != nil {
		t.Fatalf("identity normalization leaked into the original approved plan: %v / %v", input, canonical)
	}
	resume := normalizeApprovalActionArgs("task.resume", "child", map[string]any{"taskId": "task", "id": "ignored-default", "sessionId": "child"})
	if resume["id"] != "task" || resume["taskId"] != nil || resume["sessionId"] != "child" {
		t.Fatalf("task alias changed the action target: %v", resume)
	}
}

func TestUnitM20R3ViewReadErrorReleasesOnlyTheUnclaimedOuterReceipt(t *testing.T) {
	def, _ := coreaction.Find("workflow.start")
	args := map[string]any{"sessionId": "owner", "title": "核对原始流程", "idempotencyKey": "stored-operation"}
	for _, afterConflict := range []bool{false, true} {
		name := "initial read"
		if afterConflict {
			name = "read after another request claimed"
		}
		t.Run(name, func(t *testing.T) {
			f := unitLoop(t)
			f.sql.ExpectQuery("FROM action_approval_receipts").WithArgs("owner", sqlmock.AnyArg()).WillReturnError(errors.New("receipt index unavailable"))
			request := httptest.NewRequest(http.MethodPost, "/api/actions/workflow.start", nil).WithContext(t.Context())
			response := httptest.NewRecorder()
			source := map[string]any{"kind": "view"}
			var release bool
			if afterConflict {
				release = f.m.finishApprovalActionClaim(response, request.Context(), def, "owner", source,
					approvalActionKey{view: true}, errActionApprovalReceiptExists)
			} else {
				release = f.m.executeKeyedApprovalAction(response, request, def, "owner", args, source, true)
			}
			if !release || response.Code != http.StatusServiceUnavailable || len(f.events.entries) != 0 {
				t.Fatalf("unclaimed read failure must allow only a later lookup: %d / %v / %v", response.Code, release, f.events.entries)
			}
			var payload map[string]any
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
				t.Fatalf("error response was written more than once: %s / %v", response.Body, err)
			}
			if outcome := sol30ErrorCode(t, payload, "APPROVAL_UNAVAILABLE"); outcome["approvalId"] != nil || payload["data"] != nil {
				t.Fatalf("unavailable receipt returned unreconciled data: %v", payload)
			}
		})
	}
}
