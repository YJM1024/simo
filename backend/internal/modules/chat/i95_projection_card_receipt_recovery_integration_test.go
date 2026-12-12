package chat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"simo/internal/core/eventlog"
)

func TestIntegrationI95ProjectionCardDamagedReceiptDoesNotRepeatAnApprovedWorkflow(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "已批准的历史卡片")
	card, _ := i95ChatActionCard(t, mux, owner, fiveCardSchema("workflow.start"))
	path := "/api/cards/" + card + "/actions/inspect"
	const title = "复核已批准的计划"
	input := map[string]any{"baseVersion": 1, "payload": map[string]string{"title": title}}
	first := fiveHTTP(t, mux, "POST", path, input, http.StatusConflict)
	approval := stringArg(first, "approvalId")
	if approval == "" {
		t.Fatalf("real workflow action did not wait for a user approval: %v", first)
	}
	approvalPath := "/api/approvals/" + approval
	granted := fiveHTTP(t, mux, "POST", approvalPath+"?sessionId="+owner, map[string]string{"decision": "allow_once"}, http.StatusOK)
	if granted["status"] != "approved" || !strings.Contains(stringArg(granted, "result"), title) {
		t.Fatalf("actual user approval did not create the intended workflow: %v", granted)
	}
	known := fiveHTTP(t, mux, "POST", path, input, http.StatusOK)
	workflow := sol30Object(t, known["result"])
	workflowID := stringArg(workflow, "id")
	if workflowID == "" || known["idempotent"] != true || workflow["title"] != title {
		t.Fatalf("card did not replay its authoritative approval result: %v", known)
	}
	var original string
	if err := m.store.QueryRow(t.Context(), "SELECT result_json FROM card_action_receipts WHERE card_id=? AND action_id='inspect'", card).Scan(&original); err != nil {
		t.Fatal(err)
	}
	i95ChatExec(t, m, "UPDATE card_action_receipts SET result_json='{old incomplete JSON' WHERE card_id=? AND action_id='inspect'", card)
	counter := &slotCountWrites{chatStore: m.store}
	m.store = counter
	failed := fiveHTTP(t, mux, "POST", path, input, http.StatusInternalServerError)
	sol30ErrorCode(t, failed, "CARD_INTERNAL")
	if failed["result"] != nil || failed["approvalId"] != nil || counter.total != 0 {
		t.Fatalf("damaged receipt retried a write or advertised a new approval or result: writes=%d response=%v", counter.total, failed)
	}
	m.store = counter.chatStore
	if kept := sol30Object(t, fiveHTTP(t, mux, "GET", approvalPath, nil, http.StatusOK)["approval"]); kept["status"] != "approved" || !strings.Contains(stringArg(kept, "result"), workflowID) {
		t.Fatalf("receipt failure changed the original approval: %v", kept)
	}
	i95ChatExec(t, m, "UPDATE card_action_receipts SET result_json=? WHERE card_id=? AND action_id='inspect'", original, card)
	if read := fiveHTTP(t, mux, "POST", path, input, http.StatusOK); read["idempotent"] != true || !reflect.DeepEqual(read["result"], workflow) {
		t.Fatalf("restored legacy receipt failed to recover the original committed workflow: %v", read)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=? AND title=?", 1, owner, title)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 1, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=? AND action_id='inspect'", 1, card)
}

func TestIntegrationI95ProjectionCardLosingSubmissionWaitsForItsActualClaimOwner(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "两个窗口的有效审批卡")
	card, _ := i95ChatActionCard(t, mux, owner, fiveCardSchema("session.get"))
	path := "/api/cards/" + card + "/actions/inspect"
	claim := &i95WriteGate{chatStore: m.store, before: make(chan struct{}), allow: make(chan struct{})}
	actualRead := &i95CardSessionGate{Service: m.sessions, owner: owner, enter: make(chan struct{}), goOn: make(chan struct{})}
	m.store, m.sessions = claim, actualRead
	releaseClaim := sync.OnceFunc(func() { close(claim.allow) })
	releaseOwner := sync.OnceFunc(func() { close(actualRead.goOn) })
	defer releaseClaim()
	defer releaseOwner()
	send := func() <-chan *httptest.ResponseRecorder {
		t.Helper()
		out := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			res := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader("{}"))
			req.RemoteAddr = "127.0.0.1:50000"
			mux.ServeHTTP(res, req)
			out <- res
		}()
		return out
	}
	first := send()
	awaitChatTest(t, claim.before, "initial request checked the saved receipt and now waits to claim")
	winner := send()
	awaitChatTest(t, actualRead.enter, "second browser claimed the operation and has not returned the real session yet")
	releaseClaim()
	select {
	case lost := <-first:
		var body map[string]any
		if err := json.Unmarshal(lost.Body.Bytes(), &body); err != nil || lost.Code != http.StatusConflict {
			t.Fatalf("expired wait returned the wrong actual response: status=%d body=%s (%v)", lost.Code, lost.Body, err)
		}
		sol30ErrorCode(t, body, "CARD_ACTION_IN_PROGRESS")
	case <-time.After(8 * time.Second):
		t.Fatal("losing client did not obtain an answer at the normal receipt wait deadline")
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=? AND status='processing'", 1, card)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.cardId')=?", 0, eventlog.TypeCardAction, card)
	releaseOwner()
	response := awaitChatTest(t, winner, "claim winner publishes its work")
	var actual map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &actual); err != nil || response.Code != http.StatusOK || sol30Object(t, actual["result"])["id"] != owner {
		t.Fatalf("real holder did not publish its result: status=%d body=%s (%v)", response.Code, response.Body, err)
	}
	if reloaded := fiveHTTP(t, mux, "POST", path, nil, http.StatusOK); reloaded["idempotent"] != true || !reflect.DeepEqual(reloaded["result"], actual["result"]) || actualRead.reads.Load() != 1 {
		t.Fatalf("retry could not reuse one authoritative session read: %+v reads=%d", reloaded, actualRead.reads.Load())
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.cardId')=?", 1, eventlog.TypeCardAction, card)
}
