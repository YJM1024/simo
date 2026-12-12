package chat

import (
	"net/http"
	"reflect"
	"testing"
	"time"

	"simo/internal/core/eventlog"
)

func TestIntegrationP1PublicCardRecoveryRejectsEscalationAndRetriesAnUnacceptedAction(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "选中报价")
	other := i95ChatSession(t, mux, "main", "其他报价")
	card, message := i95ChatActionCard(t, mux, owner, fiveCardSchema("session.rename"))
	path := "/api/cards/" + card + "/actions/inspect"
	const title = "已核对本组报价"
	for _, field := range []string{"sandbox_permissions", "justification"} {
		refused := fiveHTTP(t, mux, http.MethodPost, path, map[string]any{"baseVersion": 1, "payload": map[string]any{
			"id": owner, "title": title, field: "不受信任的提权尝试",
		}}, http.StatusForbidden)
		sol30ErrorCode(t, refused, "CARD_FORBIDDEN")
	}
	body := map[string]any{"baseVersion": 1, "payload": map[string]any{"id": owner, "title": title}}
	i95ChatExec(t, m, "ALTER TABLE card_action_receipts RENAME TO unavailable_card_receipts")
	sol30ErrorCode(t, fiveHTTP(t, mux, http.MethodPost, path, body, http.StatusServiceUnavailable), "CARD_ACTION_OUTCOME_UNVERIFIED")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM unavailable_card_receipts WHERE card_id=?", 0, card)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE id=? AND title='选中报价'", 1, owner)
	i95ChatExec(t, m, "ALTER TABLE unavailable_card_receipts RENAME TO card_action_receipts")

	i95ChatExec(t, m, "CREATE TRIGGER refuse_card_claim BEFORE INSERT ON card_action_receipts BEGIN SELECT RAISE(ABORT,'card claim unavailable'); END")
	start := time.Now()
	sol30ErrorCode(t, fiveHTTP(t, mux, http.MethodPost, path, body, http.StatusServiceUnavailable), "CARD_ACTION_UNAVAILABLE")
	t.Logf("confirmed no accepted card claim after %s", time.Since(start))
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE id=? AND title='选中报价'", 1, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=?", 0, card)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.cardId')=?`, 0, eventlog.TypeCardUpdated, card)
	i95ChatExec(t, m, "DROP TRIGGER refuse_card_claim")

	succeeded := fiveHTTP(t, mux, http.MethodPost, path, body, http.StatusOK)
	replayed := fiveHTTP(t, mux, http.MethodPost, path, body, http.StatusOK)
	if succeeded["ok"] != true || replayed["idempotent"] != true || !reflect.DeepEqual(succeeded["result"], replayed["result"]) {
		t.Fatalf("one accepted action did not return the same card result on replay: %v / %v", succeeded, replayed)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE id=? AND title=?", 1, owner, title)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE id=? AND title='其他报价'", 1, other)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=? AND status='done'", 1, card)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM message_cards WHERE id=? AND message_id=? AND status='submitted'", 1, card, message)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.cardId')=?`, 1, eventlog.TypeCardUpdated, card)
	sol30ErrorCode(t, fiveHTTP(t, mux, http.MethodPost, "/api/cards/"+card+"/actions/removed", nil, http.StatusConflict), "CARD_NOT_ACTIONABLE")
}

func TestIntegrationP1PublicCardRecoveryKeepsACompleteVersionHistoryOnReadRepair(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "发布前历史")
	card, message := i95ChatActionCard(t, mux, owner, fiveCardSchema(""))
	path := "/api/cards/" + card
	revised := fiveCardSchema("")
	revised["title"] = "正式第二版报价"
	fiveHTTP(t, mux, http.MethodPatch, path, map[string]any{"card": revised, "baseVersion": 1,
		"fallbackText": "修订中的正式回单", "reason": "保留第一版与新的卡片结构"}, http.StatusOK)
	original := fiveHTTP(t, mux, http.MethodGet, path+"/versions", nil, http.StatusOK)
	versions := i95ChatItems(t, original["versions"], 2)
	if latest := sol30Object(t, versions[0]); sol30Object(t, latest["schema"])["title"] != revised["title"] || latest["version"] != float64(2) {
		t.Fatalf("legacy PATCH request did not publish the revised schema: %v", latest)
	}

	// An unreadable older imported row follows the most recent valid version.
	// A failed projection should never send a partial list of retained versions.
	i95ChatExec(t, m, "UPDATE card_versions SET created_at='invalid legacy date' WHERE card_id=? AND version=1", card)
	failed := fiveHTTP(t, mux, http.MethodGet, path+"/versions", nil, http.StatusInternalServerError)
	if failed["ok"] != false || failed["versions"] != nil {
		t.Fatalf("failed legacy row was rendered as a partial history: %v", failed)
	}
	latest := sol30Object(t, fiveHTTP(t, mux, http.MethodGet, path, nil, http.StatusOK)["card"])
	if latest["messageId"] != message || latest["fallbackText"] != "修订中的正式回单" {
		t.Fatalf("history read failure erased the real card fallback: %v", latest)
	}
	history := i95ChatObjectAction(t, mux, "chat.history", map[string]any{"id": owner, "sessionId": owner, "scope": "all"})
	row := sol30Object(t, i95ChatItems(t, history["messages"], 1)[0])
	attached := sol30Object(t, i95ChatItems(t, row["cards"], 1)[0])
	if row["id"] != message || row["text"] != "Review the current draft" || attached["id"] != card || attached["version"] != float64(2) {
		t.Fatalf("the original conversation lost its message or current card while a version was unreadable: %v", row)
	}
	first := sol30Object(t, versions[1])
	i95ChatExec(t, m, "UPDATE card_versions SET created_at=? WHERE card_id=? AND version=1", int64(first["createdAt"].(float64)), card)
	if recovered := fiveHTTP(t, mux, http.MethodGet, path+"/versions", nil, http.StatusOK); !reflect.DeepEqual(recovered, original) {
		t.Fatalf("repair lost a version or its content: %v / %v", recovered, original)
	}
}
