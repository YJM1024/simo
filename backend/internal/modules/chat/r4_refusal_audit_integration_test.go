package chat

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestIntegrationR4RefusalReturnsForbiddenAndAuditsWithoutDeleting(t *testing.T) {
	m, mux := generationSite(t)
	sessionID := i95ChatSession(t, mux, "main", "Keep this session")

	described := i95ChatRaw(t, mux, http.MethodGet, "/api/actions/session.delete", nil, true, http.StatusOK)
	var action struct {
		Action struct {
			Available         bool   `json:"available"`
			RefusalReceipt    bool   `json:"refusalReceipt"`
			Risk              string `json:"risk"`
			DirectRestriction string `json:"reason"`
		} `json:"action"`
	}
	describedJSON, marshalErr := json.Marshal(described)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	if err := json.Unmarshal(describedJSON, &action); err != nil || action.Action.Available ||
		!action.Action.RefusalReceipt || action.Action.Risk != "R4" || action.Action.DirectRestriction == "" {
		t.Fatalf("R4 refusal capability = %+v / %v", action.Action, err)
	}

	response := i95ChatRaw(t, mux, http.MethodPost, "/api/actions/session.delete",
		strings.NewReader(`{"sessionId":"main","id":"`+sessionID+`"}`), true, http.StatusForbidden)
	sol30ErrorCode(t, response, "DENIED_R4")
	var stillExists int
	if err := m.store.QueryRow(t.Context(), "SELECT COUNT(*) FROM sessions WHERE id=?", sessionID).Scan(&stillExists); err != nil || stillExists != 1 {
		t.Fatalf("session was removed by a refusal: count=%d err=%v", stillExists, err)
	}
	var payload string
	if err := m.store.QueryRow(t.Context(), `SELECT payload FROM events WHERE type='action.executed' ORDER BY id DESC LIMIT 1`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var audit map[string]any
	if err := json.Unmarshal([]byte(payload), &audit); err != nil {
		t.Fatal(err)
	}
	if audit["action"] != "session.delete" || audit["risk"] != "R4" || audit["sessionId"] != "main" ||
		audit["decision"] != "deny" || audit["reason"] != "DENIED_R4" {
		t.Fatalf("refusal audit = %s", payload)
	}
	if _, includedTarget := audit["id"]; includedTarget {
		t.Fatalf("refusal audit recorded a dangerous target: %s", payload)
	}
}

func TestIntegrationR4RefusalFailsClosedWhenAuditCannotBeWritten(t *testing.T) {
	m, mux := generationSite(t)
	sessionID := i95ChatSession(t, mux, "main", "Audit required target")
	m.events = nil
	response := i95ChatRaw(t, mux, http.MethodPost, "/api/actions/session.delete",
		strings.NewReader(`{"sessionId":"main","id":"`+sessionID+`"}`), true, http.StatusServiceUnavailable)
	if response["code"] != "DENIED_R4_AUDIT_UNAVAILABLE" {
		t.Fatalf("audit unavailable response = %v", response)
	}
	var persisted, denials int
	if err := m.store.QueryRow(t.Context(), "SELECT COUNT(*) FROM sessions WHERE id=?", sessionID).Scan(&persisted); err != nil || persisted != 1 {
		t.Fatalf("audit failure changed the target: count=%d err=%v", persisted, err)
	}
	if err := m.store.QueryRow(t.Context(), `SELECT COUNT(*) FROM events WHERE type='action.executed'
		AND json_extract(payload,'$.action')='session.delete'`).Scan(&denials); err != nil || denials != 0 {
		t.Fatalf("audit-unavailable request unexpectedly confirmed/recorded: count=%d err=%v", denials, err)
	}
}
