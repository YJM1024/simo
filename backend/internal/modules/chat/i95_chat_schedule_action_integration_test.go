package chat

import (
	"net/http"
	"testing"
)

func TestIntegrationI95ScheduleCreateActionPersistsValidShorthandAndRejectsInvalidInput(t *testing.T) {
	m, mux := generationSite(t)
	const action = "/api/actions/schedule.create"
	base := map[string]any{
		"sessionId": "main",
		"title":     "Hourly review",
		"prompt":    "Review new activity",
		"timezone":  "UTC",
	}

	created := fiveHTTP(t, mux, http.MethodPost, action, map[string]any{
		"sessionId": base["sessionId"],
		"title":     base["title"],
		"prompt":    base["prompt"],
		"timezone":  base["timezone"],
		"trigger":   " every 1h ",
	}, http.StatusOK)
	receipt := sol30Object(t, created["data"])
	id := stringArg(receipt, "id")
	if id == "" || receipt["sessionId"] != "main" || receipt["triggerType"] != scheduleInterval ||
		receipt["triggerExpr"] != "3600" || receipt["enabled"] != true {
		t.Fatalf("schedule.create returned an incomplete receipt: %v", receipt)
	}

	readback := sol30Object(t, fiveHTTP(t, mux, http.MethodGet, "/api/schedules/"+id, nil, http.StatusOK)["schedule"])
	if readback["id"] != id || readback["sessionId"] != "main" || readback["triggerType"] != scheduleInterval ||
		readback["triggerExpr"] != "3600" || readback["prompt"] != "Review new activity" || readback["enabled"] != true {
		t.Fatalf("schedule.create was not preserved by the HTTP reader: %v", readback)
	}
	var persisted int
	if err := m.store.QueryRow(t.Context(), `SELECT count(*) FROM schedules
		WHERE id=? AND session_id='main' AND trigger_type='interval' AND trigger_expr='3600' AND enabled=1`, id).Scan(&persisted); err != nil || persisted != 1 {
		t.Fatalf("SQLite schedule row count = %d, err %v", persisted, err)
	}

	for _, invalid := range []map[string]any{
		{"trigger": "every"},
		{"trigger": "every 500ms"},
	} {
		args := map[string]any{
			"sessionId": base["sessionId"], "title": base["title"], "prompt": base["prompt"],
			"timezone": base["timezone"], "trigger": invalid["trigger"],
		}
		result := fiveHTTP(t, mux, http.MethodPost, action, args, http.StatusBadRequest)
		if result["ok"] != false || stringArg(sol30Object(t, result["error"]), "code") != "INVALID_ACTION_ARGS" {
			t.Fatalf("invalid trigger %q did not produce a clean validation response: %v", invalid["trigger"], result)
		}
		var rows int
		if err := m.store.QueryRow(t.Context(), "SELECT count(*) FROM schedules").Scan(&rows); err != nil || rows != 1 {
			t.Fatalf("invalid trigger %q changed the persisted schedule set: rows=%d err=%v", invalid["trigger"], rows, err)
		}
	}
}
