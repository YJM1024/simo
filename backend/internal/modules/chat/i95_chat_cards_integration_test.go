package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	coresession "simo/internal/core/session"
	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

func i95ChatExec(t *testing.T, m *Module, query string, args ...any) {
	t.Helper()
	ctx := t.Context()
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, query, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func i95ChatActionCard(t *testing.T, mux *http.ServeMux, session string, schema map[string]any) (string, string) {
	t.Helper()
	data := i95ChatObjectAction(t, mux, "chat.send_card", map[string]any{"sessionId": session, "fallbackText": "Review the current draft", "schema": schema})
	id, message := stringArg(data, "cardId"), stringArg(data, "messageId")
	if id == "" || message == "" {
		t.Fatal(data)
	}
	return id, message
}

func TestIntegrationI95CardApprovalStorageFailureRetryAndDenialReplay(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Card approvals")
	id, message := i95ChatActionCard(t, mux, session, fiveCardSchema("workflow.start"))
	path := "/api/cards/" + id + "/actions/inspect"
	body := map[string]any{"baseVersion": 1, "payload": map[string]any{"title": "Publish report"}}
	i95ChatExec(t, m, `CREATE TRIGGER block_card_approval BEFORE INSERT ON approvals
		BEGIN SELECT RAISE(ABORT, 'fixture blocked approval publication'); END`)
	failed := fiveHTTP(t, mux, "POST", path, body, 503)
	if reason := sol30ErrorCode(t, failed, "CARD_APPROVAL_UNAVAILABLE"); !strings.Contains(stringArg(reason, "message"), "重试") {
		t.Fatal(reason)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 0, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=?", 0, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM message_cards WHERE id=? AND message_id=? AND status='active' AND version=1", 1, id, message)
	i95ChatExec(t, m, "DROP TRIGGER block_card_approval")

	pending := fiveHTTP(t, mux, "POST", path, body, 409)
	approval := stringArg(pending, "approvalId")
	if approval == "" {
		t.Fatal(pending)
	}
	again := fiveHTTP(t, mux, "POST", path, body, 409)
	if again["approvalId"] != approval || again["idempotent"] != true {
		t.Fatal(again)
	}
	i95ChatExec(t, m, "ALTER TABLE approvals RENAME TO unavailable_approval_fixture")
	unavailable := fiveHTTP(t, mux, "POST", path, body, 503)
	if unavailable["approvalId"] != approval || unavailable["idempotent"] != true {
		t.Fatal(unavailable)
	}
	sol30ErrorCode(t, unavailable, "CARD_APPROVAL_UNAVAILABLE")
	i95ChatExec(t, m, "ALTER TABLE unavailable_approval_fixture RENAME TO approvals")
	fiveHTTP(t, mux, "POST", "/api/approvals/"+approval+"?sessionId="+session, map[string]any{"decision": "deny"}, 200)
	denied := fiveHTTP(t, mux, "POST", path, body, 403)
	if denied["approvalId"] != approval || denied["idempotent"] != true {
		t.Fatal(denied)
	}
	sol30ErrorCode(t, denied, "CARD_APPROVAL_CLOSED")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND session_id=? AND status='denied'", 1, approval, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=?", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.cardId')=?", 0, eventlog.TypeCardUpdated, id)
}

func TestIntegrationI95CardValidateBeforeClaimAndPersistDispatchFailure(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Card owner")
	id, _ := i95ChatActionCard(t, mux, owner, fiveCardSchema("session.rename"))
	path := "/api/cards/" + id + "/actions/inspect"
	for _, invalid := range []struct {
		body, errorCode string
		status          int
	}{
		{"{}", "CARD_ACTION_FAILED", 500},
		{`{"baseVersion":0}`, "CARD_BASE_CONFLICT", 409},
		{`{"baseVersion":"bad"}`, "CARD_BASE_CONFLICT", 409},
		{`{"payload":[1]}`, "invalid_argument", 400},
		{"[]", "invalid_argument", 400},
		{"{} {}", "invalid_argument", 400},
		{strings.Repeat(" ", 1<<20) + "{}", "body_too_large", 413},
	} {
		method := "POST"
		response := i95ChatRaw(t, mux, method, path, strings.NewReader(invalid.body), true, invalid.status)
		sol30ErrorCode(t, response, invalid.errorCode)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=? AND status='error'", 1, id)
	archived := fiveCardSchema("chat.send")
	action := sol30Object(t, archived["actions"].([]any)[0])
	action["route"] = "agent"
	archiveCard, _ := i95ChatActionCard(t, mux, owner, archived)
	i95ChatObjectAction(t, mux, "session.archive", map[string]any{"id": owner})
	resp := fiveHTTP(t, mux, "POST", "/api/cards/"+archiveCard+"/actions/inspect", nil, 500)
	if err := sol30ErrorCode(t, resp, "CARD_AGENT_FAILED"); !strings.Contains(stringArg(err, "message"), "会话已归档") {
		t.Fatal(resp)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM message_cards WHERE session_id=? AND status='active' AND version=1", 2, owner)
	i95ChatObjectAction(t, mux, "session.unarchive", map[string]any{"id": owner})

	disabled := fiveCardSchema("session.get")
	sol30Object(t, disabled["actions"].([]any)[0])["disabled"] = true
	disabledID, _ := i95ChatActionCard(t, mux, owner, disabled)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/cards/"+disabledID+"/actions/inspect", nil, 409), "CARD_ACTION_DISABLED")
	legacy := fiveCardSchema("session.get")
	delete(sol30Object(t, legacy["actions"].([]any)[0]), "route")
	legacyID, _ := i95ChatActionCard(t, mux, owner, legacy)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/cards/"+legacyID+"/actions/inspect", map[string]string{"route": "wrong"}, 400), "CARD_ROUTE_INVALID")
	humanID, _ := i95ChatActionCard(t, mux, owner, fiveCardSchema("permission.deny"))
	sol30ErrorCode(t, i95ChatRaw(t, mux, "POST", "/api/cards/"+humanID+"/actions/inspect", nil, false, 403), "HUMAN_DECISION_REQUIRED")
	workID, _ := i95ChatActionCard(t, mux, owner, fiveCardSchema("workflow.start"))
	fiveHTTP(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": owner, "approval": "never"}, 200)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/cards/"+workID+"/actions/inspect", nil, 403), "DENIED_NEVER")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id IN (?,?,?,?)", 0, disabledID, legacyID, humanID, workID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 0, owner)
}

func TestIntegrationI95CardApprovalCommitFailureRetainsClaimForReconciliation(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Card approval after storage interruption")
	card, message := i95ChatActionCard(t, mux, session, fiveCardSchema("workflow.start"))
	path := "/api/cards/" + card + "/actions/inspect"
	body := map[string]any{"baseVersion": 1, "payload": map[string]any{"title": "Review the publication"}}
	i95ChatExec(t, m, "CREATE TABLE fixture_card_parent(id TEXT PRIMARY KEY)")
	i95ChatExec(t, m, `CREATE TABLE fixture_card_child(parent_id TEXT
		REFERENCES fixture_card_parent(id) DEFERRABLE INITIALLY DEFERRED)`)
	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_card_approval_commit AFTER INSERT ON approvals
		BEGIN INSERT INTO fixture_card_child(parent_id) VALUES(NEW.id); END`)
	failed := fiveHTTP(t, mux, "POST", path, body, 503)
	reason := sol30ErrorCode(t, failed, "CARD_APPROVAL_UNAVAILABLE")
	if stringArg(failed, "approvalId") != "" || !strings.Contains(stringArg(reason, "message"), "审批列表核对") {
		t.Fatalf("uncertain receipt offered an unconfirmed approval or retry: %v", failed)
	}
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_card_approval_commit")
	replay := fiveHTTP(t, mux, "POST", path, body, 503)
	if replay["idempotent"] != true || !reflect.DeepEqual(sol30ErrorCode(t, replay, "CARD_APPROVAL_UNAVAILABLE"), reason) {
		t.Fatalf("same card request was not reconciled from its receipt: %v", replay)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=? AND status='error'", 1, card)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM message_cards WHERE id=? AND message_id=? AND status='active' AND version=1", 1, card, message)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 0, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.cardId')=?", 0, eventlog.TypeCardUpdated, card)
}

func TestIntegrationI95CardVersionWritesAreAtomicAndFallbackStaysReadable(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Card rendering history")
	const action = "/api/actions/chat.send_card"
	for _, bad := range []struct {
		schema         any
		fallback, code string
	}{
		{true, "Read draft", "CARD_SCHEMA_INVALID"},
		{map[string]any{}, "Read draft", "CARD_SCHEMA_INVALID"},
		{fiveCardSchema(""), strings.Repeat("甲", 4001), "CARD_LIMIT_EXCEEDED"},
		{fiveCardSchema(""), "", "CARD_FALLBACK_REQUIRED"},
	} {
		r := fiveHTTP(t, mux, "POST", action, map[string]any{"sessionId": owner, "schema": bad.schema, "fallbackText": bad.fallback}, 400)
		sol30ErrorCode(t, r, bad.code)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=?", 0, owner)
	for _, failure := range []struct{ table, condition string }{{"messages", "WHEN NEW.role='agent'"}, {"message_cards", ""}} {
		i95ChatExec(t, m, "CREATE TRIGGER temporary_card_insert BEFORE INSERT ON "+failure.table+" "+failure.condition+
			" BEGIN SELECT RAISE(ABORT, 'fixture refused card creation'); END")
		fiveHTTP(t, mux, "POST", action, map[string]any{"sessionId": owner, "schema": fiveCardSchema(""), "fallbackText": "Read draft"}, 500)
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=?", 0, owner)
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM message_cards WHERE session_id=?", 0, owner)
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeMessageCreated)
		i95ChatExec(t, m, "DROP TRIGGER temporary_card_insert")
	}
	i95ChatExec(t, m, `CREATE TRIGGER deny_card_version BEFORE INSERT ON card_versions
		BEGIN SELECT RAISE(ABORT, 'fixture refused version'); END`)
	blocks := fiveCardSchema("")["blocks"]
	legacy := map[string]any{"sessionId": owner, "card": blocks, "fallback_text": "Legacy draft summary"}
	fiveHTTP(t, mux, "POST", action, legacy, 500)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=?", 0, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM message_cards WHERE session_id=?", 0, owner)
	i95ChatExec(t, m, "DROP TRIGGER deny_card_version")

	created := i95ChatObjectAction(t, mux, "chat.send_card", legacy)
	id, message := stringArg(created, "cardId"), stringArg(created, "messageId")
	if id == "" || message == "" {
		t.Fatal(created)
	}
	base := "/api/cards/" + id
	i95ChatRaw(t, mux, http.MethodPatch, base, strings.NewReader("{"), true, 400)
	sol30ErrorCode(t, fiveHTTP(t, mux, "PATCH", base, map[string]any{"status": "archived"}, 400), "CARD_STATUS_INVALID")
	sol30ErrorCode(t, fiveHTTP(t, mux, "PATCH", base, map[string]any{"fallbackText": strings.Repeat("x", 4001)}, 400), "CARD_LIMIT_EXCEEDED")
	sol30ErrorCode(t, fiveHTTP(t, mux, "PATCH", base, map[string]any{"card": false}, 400), "CARD_SCHEMA_INVALID")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/ui.update_card", map[string]any{"cardId": id, "schema": false}, 400), "CARD_SCHEMA_INVALID")
	i95ChatExec(t, m, `CREATE TRIGGER deny_card_edit_version BEFORE INSERT ON card_versions
		BEGIN SELECT RAISE(ABORT, 'fixture rejected the appended card edit'); END`)
	fiveHTTP(t, mux, "PATCH", base, map[string]any{"baseVersion": 1, "fallbackText": "Attempted version"}, 500)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM message_cards WHERE id=? AND version=1 AND fallback_text='Legacy draft summary'", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeCardUpdated)
	i95ChatExec(t, m, "DROP TRIGGER deny_card_edit_version")
	i95ChatExec(t, m, `CREATE TRIGGER deny_card_pointer BEFORE UPDATE ON message_cards
		BEGIN SELECT RAISE(ABORT, 'fixture rejected current card pointer'); END`)
	fiveHTTP(t, mux, "PATCH", base, map[string]any{"baseVersion": 1, "fallbackText": "Attempted update"}, 500)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_versions WHERE card_id=?", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM message_cards WHERE id=? AND version=1 AND fallback_text='Legacy draft summary'", 1, id)
	i95ChatExec(t, m, "DROP TRIGGER deny_card_pointer")
	next := i95ChatObjectAction(t, mux, "ui.update_card", map[string]any{"cardId": id, "baseVersion": 1,
		"card": map[string]any{"blocks": blocks, "title": "Archived display"}, "status": "disabled", "reason": "operator disabled card"})
	if next["status"] != "disabled" || next["version"] != float64(2) {
		t.Fatal(next)
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "PATCH", base, map[string]any{"status": "active"}, 409), "CARD_NOT_ACTIONABLE")
	i95ChatExec(t, m, "ALTER TABLE card_versions RENAME TO unavailable_card_versions")
	fiveHTTP(t, mux, "GET", base+"/versions", nil, 500)
	fiveHTTP(t, mux, "GET", base, nil, 200)
	i95ChatExec(t, m, "ALTER TABLE unavailable_card_versions RENAME TO card_versions")
	versions := i95ChatItems(t, fiveHTTP(t, mux, "GET", base+"/versions", nil, 200)["versions"], 2)
	if sol30Object(t, versions[0])["reason"] != "operator disabled card" || sol30Object(t, versions[1])["fallbackText"] != "Legacy draft summary" {
		t.Fatal(versions)
	}
	history := "/api/sessions/" + owner + "/messages?scope=all"
	i95ChatExec(t, m, "ALTER TABLE message_cards RENAME TO temporarily_unreadable_message_cards")
	fiveHTTP(t, mux, "GET", base, nil, 500)
	fiveHTTP(t, mux, "POST", base+"/actions/inspect", nil, 500)
	plain := sol30Object(t, i95ChatItems(t, fiveHTTP(t, mux, "GET", history, nil, 200)["messages"], 1)[0])
	if plain["text"] != legacy["fallback_text"] || plain["id"] != message || plain["cards"] != nil {
		t.Fatal(plain)
	}
	i95ChatExec(t, m, "ALTER TABLE temporarily_unreadable_message_cards RENAME TO message_cards")
	thread := i95ChatItems(t, fiveHTTP(t, mux, "GET", history, nil, 200)["messages"], 1)
	first := sol30Object(t, thread[0])
	if first["id"] != message || first["text"] != legacy["fallback_text"] ||
		sol30Object(t, i95ChatItems(t, first["cards"], 1)[0])["status"] != "disabled" {
		t.Fatal(first)
	}
}

func TestIntegrationI95CardAddsLegacyFormConfirmationAndPreservesDeclaredAction(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Review intake form")
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n收到表单中的负责城市。"}})
	m.provider = model
	t.Cleanup(m.wg.Wait)
	field := []any{map[string]any{"id": "city", "label": "负责城市", "type": "select", "options": []any{"杭州", "台北"}}}
	form := func(id string, actions []any) map[string]any {
		block := i95ViewBlock(id, "form", map[string]any{"fields": field})
		if actions != nil {
			block["actions"] = actions
		}
		return map[string]any{"title": "负责区域", "blocks": []any{block}, "equivalence": map[string]any{"chatPrompt": "确认负责城市"}}
	}
	legacy, _ := i95ChatActionCard(t, mux, owner, form("legacy", nil))
	loadAction := func(id string) map[string]any {
		t.Helper()
		detail := sol30Object(t, fiveHTTP(t, mux, "GET", "/api/cards/"+id, nil, 200)["card"])
		schema := sol30Object(t, detail["schema"])
		block := sol30Object(t, i95ChatItems(t, schema["blocks"], 1)[0])
		return sol30Object(t, i95ChatItems(t, block["actions"], 1)[0])
	}
	if stored := loadAction(legacy); stored["id"] != "confirm" || stored["label"] != "确认" || stored["action"] != "chat.send" {
		t.Fatal(stored)
	}
	const selected = "杭州"
	path := "/api/cards/" + legacy + "/actions/confirm"
	payload := map[string]any{"payload": map[string]any{"city": selected}}
	confirmed := fiveHTTP(t, mux, "POST", path, payload, 202)
	if confirmed["ok"] != true || confirmed["route"] != "agent" || confirmed["cardId"] != legacy {
		t.Fatal(confirmed)
	}
	m.wg.Wait()
	if replay := fiveHTTP(t, mux, "POST", path, payload, 202); replay["idempotent"] != true || replay["messageId"] != confirmed["messageId"] {
		t.Fatal(replay)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND text LIKE ?", 0, owner, "%"+selected+"%")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='agent' AND status='done' AND text='收到表单中的负责城市。'", 1, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 1, owner)
	requests := model.Requests()
	if len(requests) != 1 {
		t.Fatalf("the form replay invoked the model again: %d requests", len(requests))
	}
	var received bool
	for _, msg := range requests[0].Messages {
		if strings.Contains(msg.Content, legacy) && strings.Contains(msg.Content, `"city":"`+selected+`"`) {
			received = true
		}
	}
	if !received {
		t.Fatal("form selection did not reach the assistant handling the card")
	}
	custom, _ := i95ChatActionCard(t, mux, owner, form("authored", []any{map[string]any{"id": "review", "label": "复查城市", "action": "chat.send", "route": "agent"}}))
	if authored := loadAction(custom); authored["id"] != "review" || authored["label"] != "复查城市" || authored["route"] != "agent" {
		t.Fatal(authored)
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/cards/"+custom+"/actions/confirm", payload, 400), "CARD_ACTION_UNKNOWN")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=?", 0, custom)
}

func TestIntegrationI95CardRejectsUnusableDesignsAndUsesDeclaredWorkflowArguments(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Review authored card")
	const send = "/api/actions/chat.send_card"
	for _, format := range []struct {
		name, code string
		update     func(map[string]any)
	}{
		{"too deeply nested blocks", "CARD_LIMIT_EXCEEDED", func(s map[string]any) {
			var block any = map[string]any{"id": "leaf", "type": "text"}
			for range 3 {
				block = map[string]any{"blocks": []any{block}}
			}
			s["blocks"] = []any{block}
		}},
		{"missing fallback prompt", "VIEW_EQUIVALENCE_MISSING", func(s map[string]any) { delete(s, "equivalence") }},
		{"incompatible shared schema", "VIEW_SCHEMA_VERSION_UNSUPPORTED", func(s map[string]any) { s["schemaVersion"] = 999 }},
		{"missing binding name", "CARD_ACTION_INVALID", func(s map[string]any) { s["actions"] = []any{map[string]any{"id": "review"}} }},
		{"unknown binding name", "CARD_ACTION_INVALID", func(s map[string]any) {
			s["actions"] = []any{map[string]any{"id": "review", "action": "retired.review"}}
		}},
		{"unavailable execution route", "CARD_ACTION_INVALID", func(s map[string]any) {
			s["actions"] = []any{map[string]any{"id": "review", "action": "workflow.start", "route": "local-template"}}
		}},
	} {
		t.Run(format.name, func(t *testing.T) {
			schema := fiveCardSchema("workflow.start")
			format.update(schema)
			rejected := fiveHTTP(t, mux, "POST", send, map[string]any{"sessionId": owner, "fallbackText": "Review the requested workflow", "schema": schema}, 400)
			sol30ErrorCode(t, rejected, format.code)
		})
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM message_cards WHERE session_id=?", 0, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=?", 0, owner)
	const title = "Review declared work deliverables"
	schema := fiveCardSchema("workflow.start")
	schema["actions"] = []any{map[string]any{"id": "start", "label": "Start review", "action": "workflow.start", "route": "action", "args": map[string]any{"title": title}},
		map[string]any{"id": "discard", "label": "Archive this workspace", "action": "session.delete", "route": "action"}}
	card, _ := i95ChatActionCard(t, mux, owner, schema)
	path := "/api/cards/" + card + "/actions/"
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", path+"discard", nil, 403), "DENIED_R4")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=?", 0, card)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE id=? AND archived=0", 1, owner)
	response := fiveHTTP(t, mux, "POST", path+"start", nil, 409)
	id := stringArg(sol30ErrorCode(t, response, "APPROVAL_REQUIRED"), "approvalId")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND session_id=? AND json_extract(args,'$.title')=?", 1, id, owner, title)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, owner)
	fiveHTTP(t, mux, "POST", "/api/approvals/"+id+"?sessionId="+owner, map[string]any{"decision": "allow_once"}, 200)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=? AND title=?", 1, owner, title)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=?", 1, card)
}

func TestIntegrationI95CardReplaysLegacyReceiptAndKeepsFallbackWhenSchemaIsUnreadable(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Retrocompatible card detail")
	schema := fiveCardSchema("session.get")
	card, message := i95ChatActionCard(t, mux, owner, schema)
	const lookup = "/actions/inspect"
	path := "/api/cards/" + card
	before := fiveHTTP(t, mux, "POST", path+lookup, nil, 200)
	if sol30Object(t, before["result"])["id"] != owner || before["idempotent"] == true {
		t.Fatal(before)
	}
	i95ChatExec(t, m, "UPDATE card_action_receipts SET result_json=json_remove(result_json,'$.status') WHERE card_id=? AND action_id='inspect'", card)
	if replay := fiveHTTP(t, mux, "POST", path+lookup, nil, 200); replay["idempotent"] != true || !reflect.DeepEqual(replay["result"], before["result"]) {
		t.Fatal(replay)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.cardId')=?", 1, eventlog.TypeCardAction, card)
	var fallback string
	if err := m.store.QueryRow(t.Context(), "SELECT fallback_text FROM message_cards WHERE id=?", card).Scan(&fallback); err != nil || fallback == "" {
		t.Fatalf("missing stored fallback: %q (%v)", fallback, err)
	}
	i95ChatExec(t, m, "UPDATE message_cards SET schema_json=json_set(schema_json,'$.actions[0].action','retired.session.read') WHERE id=?", card)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", path+lookup, nil, 400), "CARD_ACTION_UNKNOWN")
	i95ChatExec(t, m, "UPDATE message_cards SET schema_json='{' WHERE id=?", card)
	if damaged := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, 200)["card"]); damaged["fallbackText"] != fallback || damaged["messageId"] != message || len(sol30Object(t, damaged["schema"])) != 0 {
		t.Fatal(damaged)
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", path+lookup, nil, 409), "CARD_NOT_ACTIONABLE")
	i95ChatExec(t, m, "UPDATE message_cards SET fallback_text='' WHERE id=?", card)
	sol30ErrorCode(t, fiveHTTP(t, mux, "PATCH", path, map[string]any{"baseVersion": 1, "schema": schema}, 400), "CARD_FALLBACK_REQUIRED")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_versions WHERE card_id=?", 1, card)
	fixed := sol30Object(t, fiveHTTP(t, mux, "PATCH", path, map[string]any{"baseVersion": 1, "schema": schema, "fallbackText": fallback, "reason": "Restore readable card"}, 200)["card"])
	if fixed["version"] != float64(2) || fixed["fallbackText"] != fallback {
		t.Fatal(fixed)
	}
	if replay := fiveHTTP(t, mux, "POST", path+lookup, nil, 200); replay["idempotent"] != true || !reflect.DeepEqual(replay["result"], before["result"]) {
		t.Fatal(replay)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=?", 1, card)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.cardId')=?", 1, eventlog.TypeCardAction, card)
}

type i95WriteGate struct {
	chatStore
	claimed atomic.Bool
	before  chan struct{}
	allow   chan struct{}
}

func (g *i95WriteGate) Write(ctx context.Context, write func(*sql.Tx) error) error {
	if g.claimed.CompareAndSwap(false, true) {
		close(g.before)
		<-g.allow
	}
	return g.chatStore.Write(ctx, write)
}

func TestIntegrationI95CardConcurrentClaimLossReplaysPersistedWinner(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Card receipt writer")
	card, _ := i95ChatActionCard(t, mux, session, fiveCardSchema("session.get"))
	gate := &i95WriteGate{chatStore: m.store, before: make(chan struct{}), allow: make(chan struct{})}
	m.store = gate
	path := "/api/cards/" + card + "/actions/inspect"
	release := sync.OnceFunc(func() { close(gate.allow) })
	defer release()
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		response := httptest.NewRecorder()
		request := httptest.NewRequestWithContext(t.Context(), "POST", path, strings.NewReader("{}"))
		request.RemoteAddr = "127.0.0.1:50000"
		mux.ServeHTTP(response, request)
		first <- response
	}()
	awaitChatTest(t, gate.before, "first card request is after its initial receipt read and before SQL claim")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=?", 0, card)
	winner := fiveHTTP(t, mux, "POST", path, nil, 200)
	if winner["idempotent"] == true || sol30Object(t, winner["result"])["id"] != session {
		t.Fatal(winner)
	}
	release()
	res := awaitChatTest(t, first, "first card request replays the later committed receipt")
	var replay map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &replay); err != nil || res.Code != 200 || replay["idempotent"] != true || !reflect.DeepEqual(replay["result"], winner["result"]) {
		t.Fatalf("losing claim result %d %s (%v)", res.Code, res.Body, err)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=? AND status='done'", 1, card)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.cardId')=?", 1, eventlog.TypeCardAction, card)
}

func TestIntegrationI95CardWaitCancellationDoesNotReleaseTheActiveClaim(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Card over two tabs")
	card, _ := i95ChatActionCard(t, mux, owner, fiveCardSchema("session.get"))
	gate := &i95CardSessionGate{Service: m.sessions, owner: owner, enter: make(chan struct{}), goOn: make(chan struct{})}
	m.sessions = gate
	observer := &i95CardReceiptObserver{chatStore: m.store, want: card, polled: make(chan struct{})}
	m.store = observer
	release := sync.OnceFunc(func() { close(gate.goOn) })
	defer release()
	path := "/api/cards/" + card + "/actions/inspect"
	send := func(ctx context.Context) <-chan *httptest.ResponseRecorder {
		answer := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			response := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(ctx, "POST", path, strings.NewReader("{}"))
			request.RemoteAddr = "127.0.0.1:50000"
			mux.ServeHTTP(response, request)
			answer <- response
		}()
		return answer
	}
	first := send(t.Context())
	awaitChatTest(t, gate.enter, "first browser owns the card action")
	caller, cancel := context.WithCancel(t.Context())
	defer cancel()
	waiting := send(caller)
	awaitChatTest(t, observer.polled, "second browser waits on the processing card receipt")
	cancel()
	interrupted := awaitChatTest(t, waiting, "cancelled waiter drains without performing the card action")
	var payload map[string]any
	if err := json.Unmarshal(interrupted.Body.Bytes(), &payload); err != nil || interrupted.Code != 409 {
		t.Fatalf("waiting HTTP request returned %d: %s (%v)", interrupted.Code, interrupted.Body, err)
	}
	sol30ErrorCode(t, payload, "CARD_ACTION_IN_PROGRESS")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=? AND status='processing'", 1, card)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.cardId')=?", 0, eventlog.TypeCardAction, card)
	release()
	if done := awaitChatTest(t, first, "first browser saves its card result"); done.Code != 200 {
		t.Fatalf("primary receipt returned %d: %s", done.Code, done.Body)
	}
	if latest := fiveHTTP(t, mux, "POST", path, nil, 200); latest["idempotent"] != true || sol30Object(t, latest["result"])["id"] != owner {
		t.Fatal(latest)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.cardId')=?", 1, eventlog.TypeCardAction, card)
	if gate.reads.Load() != 1 {
		t.Fatalf("waiting and cancelled requests performed %d reads", gate.reads.Load())
	}
}

type i95CardWorkflowGate struct {
	coretask.Service
	coretask.WorkflowService
	enter chan struct{}
	goOn  chan struct{}
}

func (s i95CardWorkflowGate) CreateWorkflow(ctx context.Context, input coretask.NewWorkflow) (coretask.Workflow, error) {
	close(s.enter)
	<-s.goOn
	return s.WorkflowService.CreateWorkflow(ctx, input)
}

func TestIntegrationI95CardReplaysExecutingApprovalAndActualWorkflowResult(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Workflow preview")
	card, _ := i95ChatActionCard(t, mux, session, fiveCardSchema("workflow.start"))
	action := "/api/cards/" + card + "/actions/inspect"
	payload := map[string]any{"payload": map[string]string{"title": "Check plans"}}
	first := fiveHTTP(t, mux, "POST", action, payload, 409)
	id := stringArg(first, "approvalId")
	if id == "" {
		t.Fatal(first)
	}
	dispatch := i95CardWorkflowGate{Service: m.taskSvc, WorkflowService: m.workflowService(), enter: make(chan struct{}), goOn: make(chan struct{})}
	m.taskSvc = dispatch
	release := sync.OnceFunc(func() { close(dispatch.goOn) })
	defer release()
	returned := make(chan struct{})
	res := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/api/approvals/"+id+"?sessionId="+session,
		strings.NewReader(`{"decision":"allow_once"}`))
	req.RemoteAddr = "127.0.0.1:50000"
	go func() {
		defer close(returned)
		mux.ServeHTTP(res, req)
	}()
	awaitChatTest(t, dispatch.enter, "approval is durably claimed before calling the real workflow service")
	waiting := fiveHTTP(t, mux, "POST", action, payload, 409)
	if waiting["idempotent"] != true || waiting["approvalId"] != id {
		t.Fatal(waiting)
	}
	sol30ErrorCode(t, waiting, "CARD_ACTION_IN_PROGRESS")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND status='approved' AND dispatch_state='executing'", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, session)
	release()
	awaitChatTest(t, returned, "approved workflow is persisted")
	if res.Code != 200 {
		t.Fatalf("approval did not finish: %d %s", res.Code, res.Body)
	}
	receipt := fiveHTTP(t, mux, "POST", action, payload, 200)
	workflow := sol30Object(t, receipt["result"])
	if receipt["idempotent"] != true || receipt["approvalId"] != id || stringArg(workflow, "id") == "" {
		t.Fatal(receipt)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE id=? AND session_id=? AND title='Check plans'", 1, workflow["id"], session)
	const legacyResult = "以前的审批记录：工作流已创建"
	i95ChatExec(t, m, "UPDATE approvals SET result=? WHERE id=? AND dispatch_state='done'", legacyResult, id)
	if legacy := fiveHTTP(t, mux, "POST", action, payload, 200); legacy["idempotent"] != true || legacy["approvalId"] != id || legacy["result"] != legacyResult {
		t.Fatalf("legacy approval text failed to replay through the original card: %v", legacy)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 1, session)
}

func TestIntegrationI95CardReplaysFailureOfApprovedWorkflowWithoutRetryingIt(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Workflow storage recovery")
	card, _ := i95ChatActionCard(t, mux, session, fiveCardSchema("workflow.start"))
	action := "/api/cards/" + card + "/actions/inspect"
	body := map[string]any{"payload": map[string]any{"title": "Prepare quarterly notes"}}
	first := fiveHTTP(t, mux, "POST", action, body, 409)
	id := stringArg(first, "approvalId")
	if id == "" {
		t.Fatal(first)
	}
	i95ChatExec(t, m, `CREATE TRIGGER fail_workflow_insert BEFORE INSERT ON workflows
		BEGIN SELECT RAISE(ABORT, 'fixture workflow unavailable'); END`)
	fiveHTTP(t, mux, "POST", "/api/approvals/"+id+"?sessionId="+session, map[string]any{"decision": "allow_once"}, 200)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, session)
	i95ChatExec(t, m, "DROP TRIGGER fail_workflow_insert")
	for range 2 {
		result := fiveHTTP(t, mux, "POST", action, body, 409)
		sol30ErrorCode(t, result, "CARD_ACTION_FAILED")
		if result["idempotent"] != true || result["approvalId"] != id {
			t.Fatal(result)
		}
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND dispatch_state='done' AND result LIKE 'Error:%'", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, session)
}

type i95CardSessionGate struct {
	coresession.Service
	owner string
	enter chan struct{}
	goOn  chan struct{}
	reads atomic.Int32
}

func (g *i95CardSessionGate) Get(ctx context.Context, id string) (coresession.Session, error) {
	if id == g.owner && g.reads.Add(1) == 1 {
		close(g.enter)
		<-g.goOn
	}
	return g.Service.Get(ctx, id)
}

type i95CardReceiptObserver struct {
	chatStore
	want   string
	polled chan struct{}
	reads  atomic.Int32
}

func (o *i95CardReceiptObserver) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	row := o.chatStore.QueryRow(ctx, query, args...)
	if strings.Contains(query, "SELECT status,result_json FROM card_action_receipts") && len(args) > 0 &&
		args[0] == o.want && o.reads.Add(1) == 3 {
		close(o.polled)
	}
	return row
}

func TestIntegrationI95CardConcurrentActionsReplayOneCompletedReceipt(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Concurrent card reads")
	card, _ := i95ChatActionCard(t, mux, session, fiveCardSchema("session.get"))
	path := "/api/cards/" + card + "/actions/inspect"
	gate := &i95CardSessionGate{Service: m.sessions, owner: session, enter: make(chan struct{}), goOn: make(chan struct{})}
	m.sessions = gate
	observer := &i95CardReceiptObserver{chatStore: m.store, want: card, polled: make(chan struct{})}
	m.store = observer
	release := sync.OnceFunc(func() { close(gate.goOn) })
	defer release()
	results := make(chan *httptest.ResponseRecorder, 2)
	start := func() {
		go func() {
			res := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), "POST", path, strings.NewReader("{}"))
			req.RemoteAddr = "127.0.0.1:50000"
			mux.ServeHTTP(res, req)
			results <- res
		}()
	}
	start()
	awaitChatTest(t, gate.enter, "first card action has claimed its receipt")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=? AND status='processing'", 1, card)
	start()
	awaitChatTest(t, observer.polled, "second submission reads the first in-progress receipt")
	release()
	var replays int
	for range cap(results) {
		select {
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent browser did not receive its card receipt")
		case res := <-results:
			var payload map[string]any
			if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil || res.Code != 200 {
				t.Fatalf("card result %d %s (%v)", res.Code, res.Body, err)
			}
			if payload["idempotent"] == true {
				replays++
			}
			if payload["cardId"] != card || sol30Object(t, payload["result"])["id"] != session {
				t.Fatal(payload)
			}
		}
	}
	if replays != 1 || gate.reads.Load() != 1 {
		t.Fatalf("one card action should own the actual session read: reads=%d, replays=%d", gate.reads.Load(), replays)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=? AND status='done'", 1, card)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.cardId')=?", 1, eventlog.TypeCardUpdated, card)
}
