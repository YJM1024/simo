package main

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestIntegrationCLIR4YesAuditsRefusalWithoutDeletingTarget(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	site := i95OpenSite(t, cfg)
	t.Setenv("SIMO_ACCESS_TOKEN", "")
	created := i95HTTP(t, site, http.MethodPost, "/api/sessions", map[string]any{
		"parentId": "main", "title": "Protected target", "draft": false,
	}, http.StatusCreated)
	var receipt struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	if err := json.Unmarshal(created, &receipt); err != nil || receipt.Session.ID == "" {
		t.Fatalf("created session receipt = %s (%v)", created, err)
	}
	id := receipt.Session.ID

	i95Command(t, "session", "delete", id, "--yes", "--json", "--base-url", site.URL).require(t, 4, "DENIED_R4")
	var persisted int
	if err := site.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM sessions WHERE id=?`, id).Scan(&persisted); err != nil || persisted != 1 {
		t.Fatalf("R4 --yes changed the target: count=%d err=%v", persisted, err)
	}
	var denials int
	if err := site.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM events WHERE type='action.executed'
		AND json_extract(payload,'$.action')='session.delete'
		AND json_extract(payload,'$.risk')='R4'
		AND json_extract(payload,'$.decision')='deny'
		AND json_extract(payload,'$.reason')='DENIED_R4'`).Scan(&denials); err != nil || denials != 1 {
		t.Fatalf("R4 --yes refusal audit count=%d err=%v", denials, err)
	}
	var lastPayload string
	if err := site.db.QueryRow(t.Context(), `SELECT payload FROM events WHERE type='action.executed'
		AND json_extract(payload,'$.action')='session.delete' ORDER BY id DESC LIMIT 1`).Scan(&lastPayload); err != nil {
		t.Fatal(err)
	}
	var audit map[string]any
	if err := json.Unmarshal([]byte(lastPayload), &audit); err != nil || audit["sessionId"] != "main" {
		t.Fatalf("CLI refusal audit = %s / %v", lastPayload, err)
	}
	if _, containsTarget := audit["id"]; containsTarget {
		t.Fatalf("CLI refusal audit contains target parameters: %s", lastPayload)
	}
}
