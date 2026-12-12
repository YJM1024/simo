package chat

import (
	"testing"

	"simo/internal/core/eventlog"
)

func TestIntegrationUIStateAndRestrictedActionsUseRealCatalog(t *testing.T) {
	m, mux := generationSite(t)
	for _, name := range []string{"file.delete", "session.delete", "session.move", "chat.search"} {
		description := fiveHTTP(t, mux, "GET", "/api/actions/"+name, nil, 200)["action"].(map[string]any)
		node, ok := m.capabilities.find(name)
		if !ok || node.Available || node.Status != "unavailable" || node.Reason == "" || description["reason"] != node.Reason || description["available"] != false {
			t.Fatal(name, node, description)
		}
		code, status := "ACTION_UNSUPPORTED", 501
		if node.Risk == "R4" {
			code, status = "DENIED_R4", 403
		}
		sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/"+name, map[string]string{"id": "main"}, status), code)
	}
	ctx := t.Context()
	if _, err := m.sessions.Get(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	stream, cancel := m.events.Subscribe(ctx)
	defer cancel()
	toggle := func(value string, status int) {
		fiveHTTP(t, mux, "POST", "/api/actions/ui.panel.toggle", map[string]string{"panel": value}, status)
	}
	toggle("task", 200)
	select {
	case got := <-stream:
		if got.Type != eventlog.TypeUIStateChanged || !m.inSubscription(ctx, got, "main") || m.inSubscription(ctx, got, "other") || replayUIState(got.Payload) {
			t.Fatal(got)
		}
	default:
		t.Fatal("lost scoped panel event")
	}
	i95ChatExec(t, m, `INSERT INTO events(at,type,payload) VALUES(1,'ui.state.changed','{"sessionId":"main","revision":"unreadable"}')`)
	fiveHTTP(t, mux, "GET", "/api/ui/state", nil, 503)
	toggle("tasks", 503)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type='ui.state.changed'", 2)
	i95ChatExec(t, m, "DELETE FROM events WHERE at=1")
	if got := fiveHTTP(t, mux, "GET", "/api/ui/state", nil, 200); got["revision"] != float64(1) || got["panel"] != nil {
		t.Fatal(got)
	}
	i95ChatExec(t, m, "ALTER TABLE sessions RENAME TO unavailable_sessions")
	toggle("tasks", 503)
	i95ChatExec(t, m, "ALTER TABLE unavailable_sessions RENAME TO sessions")
	toggle("tasks", 200)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type='ui.state.changed'", 2)
}

func TestIntegrationUIActionCatalogMatchesCurrentAvailabilityAndRestoresAfterEnable(t *testing.T) {
	m, mux := generationSite(t)
	const action = "ui.theme.set"
	const route = "/api/actions/" + action
	verify := func(enabled bool) {
		t.Helper()
		detail := fiveHTTP(t, mux, "GET", route, nil, 200)["action"].(map[string]any)
		list := fiveHTTP(t, mux, "GET", "/api/actions", nil, 200)["actions"].([]any)
		count := 0
		for _, raw := range list {
			entry := raw.(map[string]any)
			if entry["name"] == action {
				count++
				if detail["available"] != enabled || entry["available"] != enabled || detail["reason"] != entry["reason"] || (detail["reason"] == "") != enabled {
					t.Fatal(detail, entry)
				}
			}
			if entry["risk"] == "R4" && (entry["available"] != false || entry["reason"] == "" || entry["refusalReceipt"] != true) {
				t.Fatal(entry)
			}
		}
		if count != 1 {
			t.Fatal(count)
		}
	}
	verify(true)
	args := map[string]string{"theme": "dark", "idempotencyKey": "operator-theme"}
	fiveHTTP(t, mux, "POST", route, args, 200)
	p9Request(t, mux, "PUT", "/api/capabilities/"+action, map[string]bool{"enabled": false}, 200)
	verify(false)
	fiveHTTP(t, mux, "POST", route, args, 403)
	fiveHTTP(t, mux, "POST", route, map[string]string{"theme": "light"}, 403)
	assertDeliveryCount(t, m, "SELECT count(*) FROM events WHERE type='ui.state.changed'", 1)
	p9Request(t, mux, "PUT", "/api/capabilities/"+action, map[string]bool{"enabled": true}, 200)
	verify(true)
	fiveHTTP(t, mux, "POST", route, map[string]string{"theme": "light"}, 200)
	if snapshot := fiveHTTP(t, mux, "GET", "/api/ui/state", nil, 200); snapshot["theme"] != "light" {
		t.Fatal(snapshot)
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM events WHERE type='ui.state.changed'", 2)
}

func TestIntegrationUIStateRetainsTheLastCommittedAppearanceThroughJournalRecovery(t *testing.T) {
	m, mux := generationSite(t)
	s := i95ChatSession(t, mux, "main", "Visitor")
	const read = "/api/ui/state?sessionId="
	stored := i95ChatObjectAction(t, mux, "ui.theme.set", map[string]any{"sessionId": s, "theme": "light-tech"})
	if stored["ok"] != true || stored["revision"] != float64(1) {
		t.Fatal(stored)
	}
	i95ChatExec(t, m, "ALTER TABLE events RENAME TO offline_journal")
	if failed := fiveHTTP(t, mux, "GET", read+s, nil, 503); failed["theme"] != nil || failed["revision"] != nil {
		t.Fatal(failed)
	}
	if failed := fiveHTTP(t, mux, "POST", "/api/actions/ui.layout.set", map[string]any{"sessionId": s, "layout": "compact"}, 503); failed["data"] != nil {
		t.Fatal(failed)
	}
	i95ChatExec(t, m, "ALTER TABLE offline_journal RENAME TO events")
	old := fiveHTTP(t, mux, "GET", read+s, nil, 200)
	if old["revision"] != float64(1) || old["theme"] != "light" || old["layout"] != nil {
		t.Fatal(old)
	}
	i95ChatObjectAction(t, mux, "ui.layout.set", map[string]any{"sessionId": s, "layout": "compact"})
	got := fiveHTTP(t, mux, "GET", read+s, nil, 200)
	if got["revision"] != float64(2) || got["themeRevision"] != float64(1) || got["theme"] != "light" || got["layout"] != "compact" {
		t.Fatal(got)
	}
	if other := fiveHTTP(t, mux, "GET", read+"main", nil, 200); other["revision"] != float64(0) || other["theme"] != nil || other["layout"] != nil {
		t.Fatal(other)
	}
}
