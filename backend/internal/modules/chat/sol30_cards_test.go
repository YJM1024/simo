package chat

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreaction "simo/internal/core/action"
	"simo/internal/core/eventlog"
	coreSession "simo/internal/core/session"
	"simo/internal/platform/llm"
)

func sol30JSON(t *testing.T, data any) string {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

type sol30GeneratedID struct {
	prefix string
	id     string
}

func (v *sol30GeneratedID) Match(value driver.Value) bool {
	s, ok := value.(string)
	if !ok || !strings.HasPrefix(s, v.prefix) || len(s) == len(v.prefix) {
		return false
	}
	if v.id == "" {
		v.id = s
	}
	return v.id == s
}

func sol30CardRow(t *testing.T, f loopFixture, scope, status string, schema map[string]any) {
	t.Helper()
	rows := sqlmock.NewRows([]string{"id", "session_id", "message_id", "schema_json", "fallback_text",
		"version", "status", "expires_at", "created_at", "updated_at"}).
		AddRow("card", scope, "msg", sol30JSON(t, schema), "旧文本", 2, status, 0, 1, 2)
	f.sql.ExpectQuery("SELECT id,session_id,message_id,schema_json").WithArgs("card").WillReturnRows(rows)
}

func TestUnitSol30CardSendPersistsVersionAndPublishesFallback(t *testing.T) {
	f := unitLoop(t)
	f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{
		{ID: "owner", ParentID: "main", Title: "报价资料", OwnerAgentID: "reviewer"},
		{ID: "main", Title: "主会话"},
	}}
	schema := fiveCardSchema("")
	cardID := &sol30GeneratedID{prefix: "card"}
	messageID := &sol30GeneratedID{prefix: "msg"}
	const fallback = "请核对报价"
	const expires = int64(2410000000000)
	f.sql.ExpectBegin()
	f.sql.ExpectExec("INSERT INTO messages").WithArgs(messageID, "owner", RoleAgent, fallback,
		sqlmock.AnyArg(), StatusDone, CategoryProgress).WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectExec("INSERT INTO message_cards").WithArgs(cardID, "owner", messageID,
		sol30JSON(t, schema), fallback, 1, "active", expires, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectExec("INSERT INTO card_versions").WithArgs(cardID, sol30JSON(t, schema),
		fallback, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectCommit()

	payload := sol30Request(t, f.m, "POST", "/api/actions/chat.send_card", sol30JSON(t, map[string]any{
		"sessionId": "owner", "expiresAt": expires, "schema": schema, "fallbackText": fallback,
	}), "", 200)
	data := sol30Object(t, payload["data"])
	card := sol30Object(t, data["card"])
	if payload["action"] != "chat.send_card" || data["cardId"] != cardID.id || data["messageId"] != messageID.id ||
		card["messageId"] != messageID.id || card["sessionId"] != "owner" || card["version"] != float64(1) ||
		card["status"] != "active" || card["expiresAt"] != float64(expires) || card["fallbackText"] != fallback {
		t.Fatalf("unexpected send result: %v", payload)
	}
	if got := f.events.kinds(); !reflect.DeepEqual(got, []string{eventlog.TypeMessageCreated, eventlog.TypeActionExecuted}) {
		t.Fatalf("published events = %v", got)
	}
	message, ok := f.events.entries[0].data.(Message)
	if !ok || message.ID != messageID.id || message.SessionID != "owner" || message.Text != fallback ||
		message.Role != RoleAgent || message.AgentID != "reviewer" || message.SessionTitle != "报价资料" ||
		len(message.SessionPath) != 2 || message.SessionPath[0].ID != "main" ||
		len(message.Cards) != 1 || message.Cards[0].ID != cardID.id {
		t.Fatalf("published fallback message = %+v", f.events.entries[0].data)
	}
}

func TestUnitSol30CardPatchAndVersionHistory(t *testing.T) {
	f := unitLoop(t)
	schema := fiveCardSchema("")
	rawSchema := sol30JSON(t, schema)
	sol30CardRow(t, f, "owner", "active", schema)
	f.sql.ExpectBegin()
	f.sql.ExpectExec("INSERT INTO card_versions").WithArgs("card", 3, rawSchema, "新文本", "user corrected fallback",
		sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectExec("UPDATE message_cards SET schema_json=").WithArgs(rawSchema, "新文本", 3, "disabled",
		sqlmock.AnyArg(), "card").WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectCommit()
	patched := sol30Request(t, f.m, "PATCH", "/api/cards/card",
		`{"baseVersion":2,"fallbackText":"新文本","status":"disabled","reason":" user corrected fallback  "}`, "", 200)
	data := sol30Object(t, patched["card"])
	if data["status"] != "disabled" || data["version"] != float64(3) || data["title"] != "报价回单" ||
		data["fallbackText"] != "新文本" || data["id"] != "card" {
		t.Fatalf("bad card patch projection: %v", data)
	}
	if len(f.events.entries) != 1 || f.events.entries[0].typ != eventlog.TypeCardUpdated {
		t.Fatalf("patch events = %v", f.events.entries)
	}
	update := sol30Object(t, f.events.entries[0].data)
	if update["cardId"] != "card" || update["messageId"] != "msg" || update["sessionId"] != "owner" ||
		update["status"] != "disabled" || update["version"] != 3 {
		t.Fatalf("patch event = %v", update)
	}

	f.sql.ExpectQuery("SELECT version,schema_json").WithArgs("card").
		WillReturnRows(sqlmock.NewRows([]string{"version", "schema_json", "fallback_text", "reason", "created_at"}).
			AddRow(3, rawSchema, "新文本", "user corrected fallback", 3).
			AddRow(2, rawSchema, "旧文本", "snapshot", 2)).
		RowsWillBeClosed()
	history := sol30Request(t, f.m, "GET", "/api/cards/card/versions", "", "", 200)
	rows, ok := history["versions"].([]any)
	if !ok || len(rows) != 2 || history["total"] != float64(2) {
		t.Fatalf("version history = %v", history)
	}
	current, previous := sol30Object(t, rows[0]), sol30Object(t, rows[1])
	if current["version"] != float64(3) || current["fallbackText"] != "新文本" ||
		current["reason"] != "user corrected fallback" || previous["version"] != float64(2) ||
		previous["fallbackText"] != "旧文本" {
		t.Fatalf("current or previous snapshot lost: %v", rows)
	}

	sol30CardRow(t, f, "owner", "disabled", schema)
	sol30ErrorCode(t, sol30Request(t, f.m, "PATCH", "/api/cards/card", `{"status":"active"}`, "", 409), "CARD_NOT_ACTIONABLE")
	if len(f.events.entries) != 1 {
		t.Fatalf("rejected patch emitted card update: %v", f.events.entries)
	}
}

func TestUnitSol30CardHTTPReadAndPatchErrors(t *testing.T) {
	f := unitLoop(t)
	sol30CardRow(t, f, "owner", "active", fiveCardSchema(""))
	read := sol30Request(t, f.m, "GET", "/api/cards/card", "", "", 200)
	card := sol30Object(t, read["card"])
	if read["id"] != "card" || read["status"] != "active" || read["version"] != float64(2) ||
		card["sessionId"] != "owner" || card["fallbackText"] != "旧文本" {
		t.Fatalf("card identity or fallback was lost: %v", read)
	}
	f.sql.ExpectQuery("SELECT id,session_id,message_id,schema_json").WithArgs("missing").WillReturnError(sql.ErrNoRows)
	sol30ErrorCode(t, sol30Request(t, f.m, "GET", "/api/cards/missing", "", "", 404), "CARD_NOT_FOUND")
	f.sql.ExpectQuery("SELECT id,session_id,message_id,schema_json").WithArgs("card").
		WillReturnError(errors.New("card read failed"))
	err := sol30ErrorCode(t, sol30Request(t, f.m, "GET", "/api/cards/card", "", "", 500), "CARD_INTERNAL")
	if err["message"] != "card read failed" {
		t.Fatalf("storage error mapped to %v", err)
	}
	f.sql.ExpectQuery("SELECT version,schema_json").WithArgs("card").
		WillReturnError(errors.New("version lookup failed"))
	history := sol30Request(t, f.m, "GET", "/api/cards/card/versions", "", "", 500)
	if history["ok"] != false || history["code"] != "internal" || history["versions"] != nil {
		t.Fatalf("version query error mapped to %v", history)
	}
	sol30ErrorCode(t, sol30Request(t, f.m, "PATCH", "/api/cards/card", "[", "", 400), "invalid_argument")
	sol30CardRow(t, f, "owner", "active", fiveCardSchema(""))
	tooLong := sol30JSON(t, map[string]any{"fallbackText": strings.Repeat("字", 4001)})
	sol30ErrorCode(t, sol30Request(t, f.m, "PATCH", "/api/cards/card", tooLong, "", 400), "CARD_LIMIT_EXCEEDED")
	if len(f.events.entries) != 0 {
		t.Fatalf("read or rejected patch produced update events: %v", f.events.entries)
	}
}

type sol30CapturedReceipt struct {
	result cardActionResult
}

func (r *sol30CapturedReceipt) Match(value driver.Value) bool {
	raw, ok := value.(string)
	return ok && json.Unmarshal([]byte(raw), &r.result) == nil
}

func sol30BeginCardAction(f loopFixture, actionID, hash string) {
	sol30LookupUnclaimedCardAction(f, actionID, hash)
	sol30ClaimCardAction(f, actionID, hash)
}

func sol30LookupUnclaimedCardAction(f loopFixture, actionID, hash string) {
	f.sql.ExpectQuery("SELECT status,result_json FROM card_action_receipts").WithArgs("card", actionID, hash).
		WillReturnError(sql.ErrNoRows)
}

func sol30ClaimCardAction(f loopFixture, actionID, hash string) {
	f.write("INSERT INTO card_action_receipts", "card", actionID, hash,
		"card:"+actionID+":"+hash, sqlmock.AnyArg(), sqlmock.AnyArg())
}

func sol30FinishCardAction(f loopFixture, receiptStatus, actionID, hash string) *sol30CapturedReceipt {
	receipt := &sol30CapturedReceipt{}
	f.write("UPDATE card_action_receipts", receiptStatus, receipt, sqlmock.AnyArg(), "card", actionID, hash)
	return receipt
}

func TestUnitSol30CardBoundActionUsesCardScopeAndReplaysReceipt(t *testing.T) {
	f := unitLoop(t)
	schema := fiveCardSchema("permission.set")
	binding := sol30Object(t, schema["actions"].([]any)[0])
	binding["args"] = map[string]any{"approval": "auto", "sandbox": "read-only"}
	const raw = `{"approval":"ask","sessionId":"other"}`
	hash := hashCardPayload([]byte(raw))
	sol30CardRow(t, f, "owner", "active", schema)
	sol30BeginCardAction(f, "inspect", hash)
	f.write("UPDATE message_cards SET status=", "submitted", sqlmock.AnyArg(), "card")
	receipt := sol30FinishCardAction(f, "done", "inspect", hash)

	result := sol30Request(t, f.m, "POST", "/api/cards/card/actions/inspect",
		`{"route":"agent","args":`+raw+`}`, "", 200)
	data := sol30Object(t, result["result"])
	if result["ok"] != true || result["route"] != "action" || data["sessionId"] != "owner" ||
		data["sandbox"] != "read-only" || data["approval"] != "ask" ||
		f.m.currentPermissions("other") != (permissionSettings{Sandbox: sandboxWorkspaceWrite, Approval: approvalAuto}) {
		t.Fatalf("card scope, payload precedence, or declared route was lost: %v", result)
	}
	if receipt.result.CardID != "card" || receipt.result.ActionID != "inspect" ||
		receipt.result.Status != 200 || !receipt.result.OK || !reflect.DeepEqual(data, receipt.result.Result) {
		t.Fatalf("stored receipt does not match response: %+v", receipt.result)
	}
	if got := f.events.kinds(); !reflect.DeepEqual(got, []string{eventlog.TypeCardUpdated, "card.action"}) {
		t.Fatalf("submission events = %v", got)
	}
	update := sol30Object(t, f.events.entries[0].data)
	audit := sol30Object(t, f.events.entries[1].data)
	if update["status"] != "submitted" || audit["sessionId"] != "owner" ||
		audit["action"] != "permission.set" || audit["source"] != "card" {
		t.Fatalf("update = %v, audit = %v", update, audit)
	}

	sol30CardRow(t, f, "owner", "submitted", schema)
	f.sql.ExpectQuery("SELECT status,result_json FROM card_action_receipts").WithArgs("card", "inspect", hash).
		WillReturnRows(sqlmock.NewRows([]string{"status", "result"}).AddRow("done", sol30JSON(t, receipt.result)))
	replay := sol30Request(t, f.m, "POST", "/api/cards/card/actions/inspect",
		`{"payload":{"sessionId":"other","approval":"ask"}}`, "", 200)
	if replay["idempotent"] != true || !reflect.DeepEqual(replay["result"], data) || len(f.events.entries) != 2 {
		t.Fatalf("retry produced a different receipt or reran the action: %v, events=%v", replay, f.events.entries)
	}
}

func TestUnitSol30CardActionFailureReceiptsDoNotSubmitCard(t *testing.T) {
	for _, tc := range []struct {
		name, action, actionID, route, code string
		status                              int
		lookup, claim                       bool
	}{
		{"unknown agent binding", "chat.send", "absent", "", "CARD_ACTION_UNKNOWN", 400, false, false},
		{"closed session rejects agent dispatch", "chat.send", "inspect", "agent", "CARD_AGENT_FAILED", 500, true, true},
		{"removed action", "removed.action", "inspect", "action", "CARD_ACTION_UNKNOWN", 400, false, false},
		{"destructive action", "session.delete", "inspect", "action", "DENIED_R4", 403, true, false},
		{"never policy", "workflow.start", "inspect", "action", "DENIED_NEVER", 403, true, false},
		{"unsafe decision origin", "permission.approve", "inspect", "action", "HUMAN_DECISION_REQUIRED", 403, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			f.m.perms.set("owner", permissionSettings{Sandbox: sandboxReadOnly, Approval: approvalNever})
			f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "owner", Archived: 1}}}
			schema := fiveCardSchema(tc.action)
			sol30Object(t, schema["actions"].([]any)[0])["route"] = tc.route
			sol30CardRow(t, f, "owner", "active", schema)
			hash := hashCardPayload([]byte("{}"))
			if tc.lookup {
				sol30LookupUnclaimedCardAction(f, tc.actionID, hash)
			}
			var receipt *sol30CapturedReceipt
			if tc.claim {
				sol30ClaimCardAction(f, tc.actionID, hash)
				receipt = sol30FinishCardAction(f, "error", tc.actionID, hash)
			}
			result := sol30Request(t, f.m, "POST", "/api/cards/card/actions/"+tc.actionID, "{}", "", tc.status)
			data := sol30ErrorCode(t, result, tc.code)
			if len(f.events.entries) != 0 {
				t.Fatalf("failure request unexpectedly submitted card: %v", f.events.entries)
			}
			if receipt != nil && (receipt.result.OK || receipt.result.Status != tc.status || receipt.result.CardID != "card" ||
				receipt.result.ActionID != tc.actionID || !reflect.DeepEqual(receipt.result.Error, data)) {
				t.Fatalf("failed dispatch lost its result: %+v", receipt.result)
			}
			if tc.route == "agent" && !strings.Contains(data["message"].(string), "会话已归档") {
				t.Fatalf("agent turn refusal omitted archive reason: %v", data)
			}
		})
	}
}

func TestUnitSol30CardActionRequiresApproval(t *testing.T) {
	f := unitLoop(t)
	workflow := &sol30WorkflowPort{}
	f.m.taskSvc = workflow
	sol30CardRow(t, f, "owner", "active", fiveCardSchema("workflow.start"))
	const raw = `{"title":"Review manifest"}`
	const signedArgs = `{"sessionId":"owner","title":"Review manifest"}`
	hash := hashCardPayload([]byte(raw))
	sol30LookupUnclaimedCardAction(f, "inspect", hash)
	tool := coreaction.ToolName("workflow.start")
	f.sql.ExpectQuery("SELECT 1 FROM approval_grants").WithArgs("owner", tool,
		"args:"+signedArgs, "args:"+signedArgs, sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnError(sql.ErrNoRows)
	sol30ClaimCardAction(f, "inspect", hash)
	approvalID := &sol30GeneratedID{prefix: "appr"}
	f.write("INSERT INTO approvals", approvalID, tool, signedArgs, "pending", "R3", sandboxWorkspaceWrite, "owner",
		sqlmock.AnyArg(), sqlmock.AnyArg(), "deny_and_pause", []byte(`{"taskId":""}`), "", 0)
	receipt := sol30FinishCardAction(f, "approval_pending", "inspect", hash)

	result := sol30Request(t, f.m, "POST", "/api/cards/card/actions/inspect", `{"payload":`+raw+`}`, "", 409)
	data := sol30ErrorCode(t, result, "APPROVAL_REQUIRED")
	if data["risk"] != "R3" || data["approvalId"] != approvalID.id || result["approvalId"] != approvalID.id ||
		receipt.result.ApprovalID != approvalID.id || receipt.result.Status != 409 ||
		workflow.input.SessionID != "" || len(f.events.entries) != 0 {
		t.Fatalf("approval pending should leave workflow and card untouched: result=%v, receipt=%+v, events=%v", result, receipt.result, f.events.entries)
	}
}

func TestUnitSol30CardActionConcurrentReceiptReplay(t *testing.T) {
	for _, pending := range []bool{true, false} {
		name := "concurrent insert loses unique constraint"
		if pending {
			name = "processing receipt completes before first poll"
		}
		t.Run(name, func(t *testing.T) {
			f := unitLoop(t)
			sol30CardRow(t, f, "owner", "active", fiveCardSchema("session.get"))
			hash := hashCardPayload([]byte("{}"))
			initial := f.sql.ExpectQuery("SELECT status,result_json FROM card_action_receipts").WithArgs("card", "inspect", hash)
			if pending {
				initial.WillReturnRows(sqlmock.NewRows([]string{"status", "result"}).AddRow("processing", "{}"))
			} else {
				initial.WillReturnError(sql.ErrNoRows)
				f.sql.ExpectBegin()
				f.sql.ExpectExec("INSERT INTO card_action_receipts").WithArgs("card", "inspect", hash,
					"card:inspect:"+hash, sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnError(errors.New("duplicate receipt"))
				f.sql.ExpectRollback()
			}
			f.sql.ExpectQuery("SELECT status,result_json FROM card_action_receipts").WithArgs("card", "inspect", hash).
				WillReturnRows(sqlmock.NewRows([]string{"status", "result"}).
					AddRow("done", `{"ok":true,"route":"agent","status":202,"messageId":"first-reply"}`))
			result := sol30Request(t, f.m, "POST", "/api/cards/card/actions/inspect", "", "", 202)
			if result["idempotent"] != true || result["messageId"] != "first-reply" ||
				result["actionId"] != "inspect" || result["cardId"] != "card" || len(f.events.entries) != 0 {
				t.Fatalf("concurrent retry lost receipt or re-executed: %v", result)
			}
		})
	}
}

type sol30CardTurnGate struct {
	chatStore
	ready <-chan struct{}
}

func (s sol30CardTurnGate) Query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "reasoning_content, sequence") {
		select {
		case <-s.ready:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return s.chatStore.Query(ctx, query, args...)
}

func TestUnitSol30CardAgentRouteReturnsReplyWithoutAddingUserMessage(t *testing.T) {
	f := unitLoop(t)
	ready := make(chan struct{})
	release := sync.OnceFunc(func() { close(ready) })
	defer func() {
		release()
		f.m.wg.Wait()
	}()
	f.m.store = sol30CardTurnGate{chatStore: f.m.store, ready: ready}
	schema := fiveCardSchema("chat.send")
	delete(sol30Object(t, schema["actions"].([]any)[0]), "route")
	sol30CardRow(t, f, "owner", "active", schema)
	const raw = `{"choice":"Review"}`
	hash := hashCardPayload([]byte(raw))
	sol30BeginCardAction(f, "inspect", hash)
	replyID := &sol30GeneratedID{prefix: "msg-"}
	turnID := &sol30GeneratedID{prefix: "turn-"}
	f.sql.ExpectBegin()
	f.record("INSERT INTO turns", turnID, "owner", "running", sqlmock.AnyArg(), 0)
	f.record("INSERT INTO messages", replyID, "owner", RoleAgent, "", sqlmock.AnyArg(), StatusStreaming, "", "", "", "", "", "")
	f.sql.ExpectCommit()
	f.write("INSERT INTO decisions")
	f.write("UPDATE message_cards SET status=", "submitted", sqlmock.AnyArg(), "card")
	receipt := sol30FinishCardAction(f, "done", "inspect", hash)
	f.emptyHistory("owner")
	const answer = "复核已登记"
	f.write("UPDATE messages SET category", CategoryConsultation, replyID)
	f.write("UPDATE messages SET text = text", answer, replyID)
	f.write("UPDATE messages SET reasoning_content", "", replyID)
	f.terminalWrites(replyID, turnID, StatusDone, "ended", true)
	f.m.provider = loopProvider{func(_ context.Context, request llm.ChatRequest) (<-chan llm.Event, error) {
		last := request.Messages[len(request.Messages)-1]
		if last.Role != "user" || !strings.Contains(last.Content, "cardId=card, actionId=inspect, action=chat.send") ||
			!strings.Contains(last.Content, "payload="+raw) {
			t.Errorf("agent invocation lost the submitted card context: %s", last.Content)
		}
		return loopStream(loopDelta(answer)), nil
	}}

	response := sol30Request(t, f.m, "POST", "/api/cards/card/actions/inspect",
		`{"payload":`+raw+`}`, "", 202)
	release()
	f.m.wg.Wait()
	if response["route"] != "agent" || response["messageId"] != replyID.id ||
		receipt.result.MessageID != replyID.id || receipt.result.Status != 202 {
		t.Fatalf("card response and receipt did not reference the reply: %v, %+v", response, receipt.result)
	}
	var created []Message
	for _, ev := range f.events.entries {
		if ev.typ == eventlog.TypeMessageCreated {
			created = append(created, ev.data.(Message))
		}
	}
	if len(created) != 1 || created[0].Role != RoleAgent || created[0].ID != replyID.id || created[0].SessionID != "owner" {
		t.Fatalf("submission exposed internal controls as a user message: %v", created)
	}
}

type sol30CancelOnReceiptPoll struct {
	chatStore
	cancel  context.CancelFunc
	lookups int
}

func (s *sol30CancelOnReceiptPoll) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.Contains(query, "SELECT status,result_json FROM card_action_receipts") {
		s.lookups++
		if s.lookups == 2 {
			s.cancel()
		}
	}
	return s.chatStore.QueryRow(ctx, query, args...)
}

func TestUnitSol30CardReceiptPendingWhenClientLeaves(t *testing.T) {
	f := unitLoop(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	poll := &sol30CancelOnReceiptPoll{chatStore: f.m.store, cancel: cancel}
	f.m.store = poll
	sol30CardRow(t, f, "owner", "active", fiveCardSchema("session.get"))
	hash := hashCardPayload([]byte("{}"))
	f.sql.ExpectQuery("SELECT status,result_json FROM card_action_receipts").WithArgs("card", "inspect", hash).
		WillReturnRows(sqlmock.NewRows([]string{"status", "result"}).AddRow("processing", "{}"))
	result, err := f.m.runCardAction(ctx, "card", "inspect", nil)
	var ce *cardError
	if !errors.As(err, &ce) || ce.Code != "CARD_ACTION_IN_PROGRESS" || ce.Status != 409 ||
		result.OK || poll.lookups != 2 || len(f.events.entries) != 0 {
		t.Fatalf("interrupted retry was re-executed: result=%+v, error=%v, lookups=%d", result, err, poll.lookups)
	}
}

func TestUnitSol30CardAttachmentUsesBatchIdentity(t *testing.T) {
	f := unitLoop(t)
	var messages []Message
	var firstBatch []driver.Value
	const count = 81
	for number := 0; number < count; number++ {
		id := fmt.Sprintf("msg-%02d", number)
		messages = append(messages, Message{ID: id, SessionID: "owner"})
		if number < 80 {
			firstBatch = append(firstBatch, id)
		}
	}
	messages = append(messages, Message{ID: "msg-00"}, Message{})
	schema := sol30JSON(t, fiveCardSchema(""))
	query := "FROM message_cards WHERE message_id IN"
	f.sql.ExpectQuery(query).WithArgs(firstBatch...).
		WillReturnRows(sqlmock.NewRows([]string{"id", "message_id", "session_id", "schema_json", "fallback_text",
			"version", "status", "expires_at", "created_at", "updated_at"}).
			AddRow("card-1", "msg-00", "owner", schema, "第一项", 1, "active", 0, 10, 10).
			AddRow("card-2", "msg-00", "owner", schema, "第二项", 1, "disabled", 0, 11, 11).
			AddRow("legacy", "msg-79", "owner", "{broken", "旧卡片可显示原文", 1, "active", 0, 12, 12)).
		RowsWillBeClosed()
	f.sql.ExpectQuery(query).WithArgs("msg-80").WillReturnError(errors.New("page unavailable"))
	f.m.attachCards(t.Context(), messages)
	for _, idx := range []int{0, count} {
		cards := messages[idx].Cards
		if len(cards) != 2 || cards[0].ID != "card-1" || cards[1].ID != "card-2" || cards[1].Status != "disabled" {
			t.Fatalf("card-to-message projection changed for %d: %v", idx, cards)
		}
	}
	if cards := messages[79].Cards; len(cards) != 1 || cards[0].FallbackText != "旧卡片可显示原文" {
		t.Fatalf("legacy card fallback = %v", cards)
	}
	if len(messages[80].Cards) != 0 || len(messages[len(messages)-1].Cards) != 0 {
		t.Fatal("unknown messages picked up unrelated cards")
	}
}

func TestUnitSol30CardSchemaRejectsUnsafeBindingsAndExcessNesting(t *testing.T) {
	m := &Module{}
	deep := fiveCardSchema("")
	for range 3 {
		deep = map[string]any{"blocks": []any{deep}}
	}
	invalidRoute := fiveCardSchema("session.get")
	sol30Object(t, invalidRoute["actions"].([]any)[0])["route"] = "invalid"
	missingAction := fiveCardSchema("session.get")
	delete(sol30Object(t, missingAction["actions"].([]any)[0]), "action")
	for _, tc := range []struct {
		label, code string
		schema      map[string]any
	}{
		{"nesting depth", "CARD_LIMIT_EXCEEDED", deep},
		{"invalid route", "CARD_ACTION_INVALID", invalidRoute},
		{"missing action name", "CARD_ACTION_INVALID", missingAction},
	} {
		t.Run(tc.label, func(t *testing.T) {
			result, _, err := m.validateCardSchema(t.Context(), "owner", tc.schema, "fallback")
			var cardErr *cardError
			if !errors.As(err, &cardErr) || cardErr.Code != tc.code || result != nil {
				t.Fatalf("invalid card accepted: result=%v, err=%v", result, err)
			}
		})
	}
	blocks := fiveCardSchema("")["blocks"]
	result, _, err := m.validateCardSchema(t.Context(), "owner", blocks, "fallback")
	if err != nil || !reflect.DeepEqual(result["blocks"], blocks) || cardHasActions(result) {
		t.Fatalf("legacy block array lost its static card: %v (%v)", result, err)
	}
}

func TestUnitSol30CardActionGrantIsScopedToCardOwner(t *testing.T) {
	f := unitLoop(t)
	workflow := &sol30WorkflowPort{}
	f.m.taskSvc = workflow
	schema := fiveCardSchema("workflow.start")
	sol30Object(t, schema["actions"].([]any)[0])["route"] = " ACTION "
	sol30CardRow(t, f, "owner", "active", schema)
	const raw = `{"sessionId":"foreign","title":"Review quotes"}`
	const signedArgs = `{"sessionId":"owner","title":"Review quotes"}`
	hash := hashCardPayload([]byte(raw))
	sol30LookupUnclaimedCardAction(f, "inspect", hash)
	f.sql.ExpectQuery("SELECT 1 FROM approval_grants").WithArgs("owner", coreaction.ToolName("workflow.start"),
		"args:"+signedArgs, "args:"+signedArgs, sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"ok"}).AddRow(1))
	sol30ClaimCardAction(f, "inspect", hash)
	f.write("UPDATE message_cards SET status=", "submitted", sqlmock.AnyArg(), "card")
	receipt := sol30FinishCardAction(f, "done", "inspect", hash)

	res := sol30Request(t, f.m, "POST", "/api/cards/card/actions/inspect", `{"payload":`+raw+`}`, "", 200)
	result := sol30Object(t, res["result"])
	if res["route"] != "action" || result["id"] != "wf-1" || result["sessionId"] != "owner" ||
		receipt.result.Status != 200 || receipt.result.ApprovalID != "" ||
		workflow.input.SessionID != "owner" || workflow.input.Title != "Review quotes" {
		t.Fatalf("granted action used wrong session or workflow: response=%v, receipt=%+v, dispatch=%+v", res, receipt.result, workflow.input)
	}
}
