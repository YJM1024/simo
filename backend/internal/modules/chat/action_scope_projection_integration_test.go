package chat

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"simo/internal/platform/llm"
)

func TestIntegrationScopedListsMatchOperatorSelectionAndRecoverAfterDataRepair(t *testing.T) {
	m, mux := generationSite(t)
	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已记录。"}})
	owner := i95ChatSession(t, mux, "main", "Calendar owner")
	other := i95ChatSession(t, mux, "main", "Independent calendar")
	for _, session := range []string{owner, other} {
		i95ChatObjectAction(t, mux, "chat.send", map[string]any{"sessionId": session, "text": "Review milestone " + session})
		m.wg.Wait()
		fiveHTTP(t, mux, "POST", "/api/schedules", map[string]any{"sessionId": session, "title": "Review " + session, "prompt": "Agenda " + session, "triggerType": "daily", "triggerExpr": "09:30", "timezone": "UTC"}, 201)
	}
	ownerArgs := map[string]any{"sessionId": owner}
	var turn string
	if err := m.store.QueryRow(t.Context(), "SELECT id FROM turns WHERE session_id=?", owner).Scan(&turn); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 23; i++ {
		i95ChatExec(t, m, `INSERT INTO decisions(id, turn_id, kind, payload, created_at) VALUES (?,?,?,?,?)`, fmt.Sprintf("manual-history-%02d", i), turn, "note", fmt.Sprintf("legacy-%d", i), int64(1900000000000))
	}
	validate := func() {
		t.Helper()
		history := fiveHTTP(t, mux, "GET", "/api/decisions?sessionId="+owner, nil, 200)["decisions"]
		selected := i95ChatAction(t, mux, "session.decisions", ownerArgs)
		if !reflect.DeepEqual(i95ChatItems(t, selected, 20), history) {
			t.Fatalf("scoped action and public diagnostic differ: %v / %v", selected, history)
		}
		schedules := i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/schedules", nil, 200)["schedules"], 2)
		all := i95ChatItems(t, i95ChatAction(t, mux, "schedule.list", nil), 2)
		for i, raw := range schedules {
			got := sol30Object(t, all[i])
			orig := sol30Object(t, raw)
			if got["id"] != orig["id"] || got["sessionId"] != orig["sessionId"] || got["prompt"] != orig["prompt"] {
				t.Fatalf("schedule order or projection differs: %v / %v", all, schedules)
			}
		}
		appointments := i95ChatItems(t, i95ChatAction(t, mux, "schedule.list", map[string]any{"session": owner}), 1)
		if sol30Object(t, appointments[0])["sessionId"] != owner {
			t.Fatal(appointments)
		}
		for _, name := range []string{"schedule.list", "session.decisions"} {
			model := fiveCall(t, m, owner, "actions_invoke", map[string]any{"name": name, "args": map[string]any{}})
			want := any(appointments)
			if name == "session.decisions" {
				want = history
			}
			var data any
			if err := json.Unmarshal([]byte(model), &data); err != nil || !reflect.DeepEqual(data, want) {
				t.Fatalf("tool %s differed from scoped operator read: %v / %v", name, model, want)
			}
		}
	}
	validate()
	for _, tc := range []struct{ name, query, fix string }{
		{"session.decisions", `UPDATE decisions SET created_at='corrupt' WHERE id='manual-history-21'`, `UPDATE decisions SET created_at=1900000000000 WHERE id='manual-history-21'`},
		{"schedule.list", `UPDATE schedules SET run_count='corrupt' WHERE session_id=?`, `UPDATE schedules SET run_count=0 WHERE session_id=?`},
	} {
		var args []any
		if tc.name == "schedule.list" {
			args = []any{owner}
		}
		i95ChatExec(t, m, tc.query, args...)
		denied := fiveHTTP(t, mux, "POST", "/api/actions/"+tc.name, ownerArgs, 500)
		if denied["data"] != nil {
			t.Fatalf("damaged data returned as valid: %v", denied)
		}
		sol30ErrorCode(t, denied, "ACTION_INTERNAL")
		i95ChatItems(t, i95ChatAction(t, mux, tc.name, map[string]any{"sessionId": other}), 1)
		i95ChatExec(t, m, tc.fix, args...)
		validate()
	}
}
