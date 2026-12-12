package chat

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreAction "simo/internal/core/action"
	coreSession "simo/internal/core/session"
	coreTask "simo/internal/core/task"
)

const cardApprovalTestPayload = `{"title":"Review manifest"}`
const cardApprovalTestArgs = `{"sessionId":"owner","title":"Review manifest"}`

type cardWorkflowRecorder struct {
	sol30WorkflowPort
	calls int
}

func (p *cardWorkflowRecorder) CreateWorkflow(ctx context.Context, input coreTask.NewWorkflow) (coreTask.Workflow, error) {
	p.calls++
	return p.sol30WorkflowPort.CreateWorkflow(ctx, input)
}

func expectCardWorkflowApprovalClaim(t *testing.T, f loopFixture, tool, hash string) {
	t.Helper()
	sol30CardRow(t, f, "owner", "active", fiveCardSchema("workflow.start"))
	sol30LookupUnclaimedCardAction(f, "inspect", hash)
	f.sql.ExpectQuery("SELECT 1 FROM approval_grants").WithArgs("owner", tool, "args:"+cardApprovalTestArgs, "args:"+cardApprovalTestArgs, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnError(sql.ErrNoRows)
	sol30ClaimCardAction(f, "inspect", hash)
}

func expectCardApprovalInsert(f loopFixture, id, tool any) *sqlmock.ExpectedExec {
	f.sql.ExpectBegin()
	return f.sql.ExpectExec("INSERT INTO approvals").WithArgs(id, tool, cardApprovalTestArgs, "pending", "R3",
		sandboxWorkspaceWrite, "owner", sqlmock.AnyArg(), sqlmock.AnyArg(), "deny_and_pause", []byte(`{"taskId":""}`), "", 0)
}

func TestUnitFixCardApprovalFailureNeverDispatchesAndAllowsSafeRetry(t *testing.T) {
	f := unitLoop(t)
	workflow := &cardWorkflowRecorder{}
	f.m.taskSvc = workflow
	const path = "/api/cards/card/actions/inspect"
	body := `{"payload":` + cardApprovalTestPayload + `}`
	tool := coreAction.ToolName("workflow.start")
	hash := hashCardPayload([]byte(cardApprovalTestPayload))

	expectCardWorkflowApprovalClaim(t, f, tool, hash)
	expectCardApprovalInsert(f, sqlmock.AnyArg(), tool).WillReturnError(errors.New("approval storage unavailable"))
	f.sql.ExpectRollback()
	f.write("DELETE FROM card_action_receipts", "card", "inspect", hash)
	failed := sol30Request(t, f.m, "POST", path, body, "", http.StatusServiceUnavailable)
	reason := sol30ErrorCode(t, failed, "CARD_APPROVAL_UNAVAILABLE")
	if !strings.Contains(stringArg(reason, "message"), "重试") || failed["approvalId"] != nil ||
		workflow.calls != 0 || len(f.events.entries) != 0 {
		t.Fatalf("approval failure changed card or workflow: %v, calls=%d events=%v", failed, workflow.calls, f.events.kinds())
	}

	expectCardWorkflowApprovalClaim(t, f, tool, hash)
	approvalID := &sol30GeneratedID{prefix: "appr"}
	expectCardApprovalInsert(f, approvalID, tool).WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectCommit()
	receipt := sol30FinishCardAction(f, "approval_pending", "inspect", hash)
	pending := sol30Request(t, f.m, "POST", path, body, "", http.StatusConflict)
	sol30ErrorCode(t, pending, "APPROVAL_REQUIRED")
	if pending["approvalId"] != approvalID.id || receipt.result.ApprovalID != approvalID.id ||
		workflow.calls != 0 || len(f.events.entries) != 0 {
		t.Fatalf("storage recovery did not create exactly one pending approval: %v, receipt=%+v", pending, receipt.result)
	}

	lookup := func(status, result, dispatch string) {
		t.Helper()
		sol30CardRow(t, f, "owner", "active", fiveCardSchema("workflow.start"))
		f.sql.ExpectQuery("SELECT status,result_json FROM card_action_receipts").WithArgs("card", "inspect", hash).
			WillReturnRows(sqlmock.NewRows([]string{"status", "result_json"}).AddRow("approval_pending", sol30JSON(t, receipt.result)))
		f.sql.ExpectQuery("SELECT status,result,dispatch_state FROM approvals").WithArgs(approvalID.id, "owner").
			WillReturnRows(sqlmock.NewRows([]string{"status", "result", "dispatch_state"}).AddRow(status, result, dispatch))
	}
	lookup("pending", "", "")
	stillPending := sol30Request(t, f.m, "POST", path, body, "", http.StatusConflict)
	if stillPending["approvalId"] != approvalID.id || stillPending["idempotent"] != true {
		t.Fatalf("pending replay returned a new approval: %v", stillPending)
	}
	lookup("approved", "", "executing")
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", path, body, "", http.StatusConflict), "CARD_ACTION_IN_PROGRESS")
	lookup("approved", `{"id":"workflow-saved","sessionId":"owner"}`, "done")
	replayed := sol30Request(t, f.m, "POST", path, body, "", http.StatusOK)
	if replayed["ok"] != true || replayed["idempotent"] != true || replayed["error"] != nil ||
		sol30Object(t, replayed["result"])["id"] != "workflow-saved" || workflow.calls != 0 || len(f.events.entries) != 0 {
		t.Fatalf("approved replay did not reuse the durable outcome: %v, calls=%d events=%v", replayed, workflow.calls, f.events.kinds())
	}
}

func TestUnitFixCardUncertainApprovalCommitDoesNotStartSecondApproval(t *testing.T) {
	f := unitLoop(t)
	workflow := &cardWorkflowRecorder{}
	f.m.taskSvc = workflow
	const path = "/api/cards/card/actions/inspect"
	body := `{"payload":` + cardApprovalTestPayload + `}`
	tool := coreAction.ToolName("workflow.start")
	hash := hashCardPayload([]byte(cardApprovalTestPayload))
	expectCardWorkflowApprovalClaim(t, f, tool, hash)
	expectCardApprovalInsert(f, sqlmock.AnyArg(), tool).WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectCommit().WillReturnError(errors.New("approval commit outcome unavailable"))
	receipt := sol30FinishCardAction(f, "error", "inspect", hash)
	failed := sol30Request(t, f.m, "POST", path, body, "", http.StatusServiceUnavailable)
	detail := sol30ErrorCode(t, failed, "CARD_APPROVAL_UNAVAILABLE")
	if !strings.Contains(stringArg(detail, "message"), "核对") || failed["approvalId"] != nil {
		t.Fatalf("uncertain outcome presented as safe retry: %v", failed)
	}
	sol30CardRow(t, f, "owner", "active", fiveCardSchema("workflow.start"))
	f.sql.ExpectQuery("SELECT status,result_json FROM card_action_receipts").WithArgs("card", "inspect", hash).
		WillReturnRows(sqlmock.NewRows([]string{"status", "result_json"}).AddRow("error", sol30JSON(t, receipt.result)))
	again := sol30Request(t, f.m, "POST", path, body, "", http.StatusServiceUnavailable)
	if again["idempotent"] != true || workflow.calls != 0 || len(f.events.entries) != 0 {
		t.Fatalf("uncertain approval issued another dispatch: %v, calls=%d events=%v", again, workflow.calls, f.events.kinds())
	}
}

func TestUnitFixCardRejectsInvalidRequestBeforeClaim(t *testing.T) {
	const path = "/api/cards/card/actions/inspect"
	for _, tc := range []struct {
		name, body, code string
		status           int
	}{
		{"truncated", "{", "invalid_argument", 400},
		{"multiple documents", "{} {}", "invalid_argument", 400},
		{"array", "[]", "invalid_argument", 400},
		{"oversized", "{}" + strings.Repeat(" ", 1<<20), "body_too_large", 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			sol30ErrorCode(t, sol30Request(t, f.m, "POST", path, tc.body, "", tc.status), tc.code)
			if len(f.events.entries) != 0 {
				t.Fatalf("invalid request produced events: %v", f.events.kinds())
			}
		})
	}
	for _, tc := range []struct {
		name, actionID, route, body, code string
		status                            int
	}{
		{"only declared actions", "unlisted-entry", "action", "{}", "CARD_ACTION_UNKNOWN", 400},
		{"stored route invalid", "inspect", "unknown", "{}", "CARD_ROUTE_INVALID", 400},
		{"payload is an object", "inspect", "action", `{"payload":[]}`, "invalid_argument", 400},
		{"stale revision", "inspect", "action", `{"baseVersion":1}`, "CARD_BASE_CONFLICT", 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			schema := fiveCardSchema("session.get")
			sol30Object(t, schema["actions"].([]any)[0])["route"] = tc.route
			sol30CardRow(t, f, "owner", "active", schema)
			reply := sol30Request(t, f.m, "POST", "/api/cards/card/actions/"+tc.actionID, tc.body, "", tc.status)
			sol30ErrorCode(t, reply, tc.code)
			if len(f.events.entries) != 0 {
				t.Fatalf("card preflight led to a business event: %v", f.events.kinds())
			}
		})
	}
}

func TestUnitFixCardLowRiskConfirmationKeepsLegacyNoArgumentRequests(t *testing.T) {
	for _, body := range []string{"", "null"} {
		t.Run(fmt.Sprintf("body %q", body), func(t *testing.T) {
			f := unitLoop(t)
			port := &sol30SessionPort{rows: []coreSession.Session{{ID: "owner", Title: "Review"}}}
			f.m.sessions = port
			schema := fiveCardSchema("session.get")
			sol30Object(t, schema["actions"].([]any)[0])["confirm"] = "always"
			sol30CardRow(t, f, "owner", "active", schema)
			hash := hashCardPayload([]byte("{}"))
			sol30BeginCardAction(f, "inspect", hash)
			f.write("UPDATE message_cards SET status=", "submitted", sqlmock.AnyArg(), "card")
			sol30FinishCardAction(f, "done", "inspect", hash)
			out := sol30Request(t, f.m, "POST", "/api/cards/card/actions/inspect", body, "", 200)
			if out["approvalId"] != nil || sol30Object(t, out["result"])["id"] != "owner" ||
				len(port.calls) != 1 || port.calls[0] != "get:owner" {
				t.Fatalf("standard low-risk card no longer executes: %v, calls=%v", out, port.calls)
			}
		})
	}
}

func TestUnitFixArchivedDraftParentRejectsPublicChatAdmission(t *testing.T) {
	f := unitLoop(t)
	f.m.sessions = loopDraft{fail: fmt.Errorf("父级状态: %w", coreSession.ErrArchived)}
	out := sol30Request(t, f.m, "POST", "/api/chat", `{"sessionId":"draft","text":"核对报价"}`, "", http.StatusConflict)
	if out["code"] != codeSessionArchived || out["messageId"] != nil ||
		!strings.Contains(stringArg(out, "error"), "请先恢复") || len(f.events.entries) != 0 {
		t.Fatalf("archived draft parent admitted a message or hid recovery: %v, events=%v", out, f.events.kinds())
	}
}

func TestIntegrationFixCardReplayReturnsApprovedWorkflowWithoutExecutingAgain(t *testing.T) {
	m, mux := generationSite(t)
	workflow := &cardWorkflowRecorder{}
	m.taskSvc = workflow
	id, _ := fiveSendCard(t, m, fiveCardSchema("workflow.start"), nil)
	path := "/api/cards/" + id + "/actions/inspect"
	body := map[string]any{"payload": map[string]any{"title": "Review manifest"}}
	pending := fiveHTTP(t, mux, http.MethodPost, path, body, http.StatusConflict)
	approvalID := stringArg(pending, "approvalId")
	if approvalID == "" || workflow.calls != 0 {
		t.Fatalf("submission should wait for its stored approval: %v, calls=%d", pending, workflow.calls)
	}
	fiveHTTP(t, mux, http.MethodPost, "/api/approvals/"+approvalID+"?sessionId=main",
		map[string]string{"decision": "allow_once"}, http.StatusOK)
	replayed := fiveHTTP(t, mux, http.MethodPost, path, body, http.StatusOK)
	if replayed["idempotent"] != true || replayed["approvalId"] != approvalID ||
		stringArg(sol30Object(t, replayed["result"]), "id") != "wf-1" ||
		workflow.calls != 1 || workflow.input.SessionID != "main" || workflow.input.Title != "Review manifest" {
		t.Fatalf("approved outcome was not replayed with its original scope: %v, calls=%d, input=%+v", replayed, workflow.calls, workflow.input)
	}
}
