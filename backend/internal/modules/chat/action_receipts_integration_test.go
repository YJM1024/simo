package chat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
)

func TestIntegrationActionReceiptPreservesOneEffectAcrossConcurrentRetries(t *testing.T) {
	m, mux := generationSite(t)
	const key = "operator-private-command-key"
	const create = "/api/actions/session.create"
	const title = "Explicit retry"
	const body = `{"title":"Explicit retry","sessionId":"main","idempotencyKey":"operator-private-command-key"}`
	done := make(chan *httptest.ResponseRecorder, 8)
	for range cap(done) {
		go func() {
			req := httptest.NewRequest("POST", create, strings.NewReader(body))
			req.RemoteAddr = "127.0.0.1:9000"
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			done <- w
		}()
	}
	var id string
	for range cap(done) {
		w := <-done
		var got struct{ Data struct{ ID, Title string } }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Data.ID == "" || got.Data.Title != title || id != "" && got.Data.ID != id {
			t.Fatalf("inconsistent receipt %d: %s", w.Code, w.Body)
		}
		id = got.Data.ID
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM sessions WHERE title=?", 1, title)
	assertDeliveryCount(t, m, "SELECT count(*) FROM events WHERE type='action.executed' AND json_extract(payload,'$.action')='session.create'", 8)
	assertDeliveryCount(t, m, "SELECT count(*) FROM events WHERE type='action.executed' AND json_extract(payload,'$.replay')", 7)
	assertDeliveryCount(t, m, "SELECT count(*) FROM action_execution_receipts WHERE request_key=? OR response_json LIKE ?", 0, key, "%"+key+"%")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", create, map[string]string{"title": "Some other title", "idempotencyKey": key}, 409), "ACTION_KEY_CONFLICT")
	assertDeliveryCount(t, m, "SELECT count(*) FROM sessions WHERE title='Some other title'", 0)
	// A real agent cannot consume a previously issued operator receipt.
	if _, err := m.executeAction(t.Context(), "main", "session.create", map[string]any{"title": title, "idempotencyKey": key}); err != nil {
		t.Fatal(err)
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM sessions WHERE title=?", 2, title)
	for range 2 {
		fiveHTTP(t, mux, "POST", create, map[string]string{"title": "Intentional repeat"}, 200)
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM sessions WHERE title='Intentional repeat'", 2)
}
func TestIntegrationActionReceiptRestoresResultsAndNeverRepeatsUnknownOutcomes(t *testing.T) {
	db, m, journal := preparedPlatformMetricsDB(t, len(migrations()))
	var mux http.ServeMux
	m.Register(&mux)
	const route = "/api/actions/ui.panel.toggle"
	args := map[string]any{"panel": "tasks", "idempotencyKey": "display-once"}
	first := fiveHTTP(t, &mux, "POST", route, args, 200)
	m, server := i95ReopenUpgradedChat(t, db, journal)
	if after := fiveHTTP(t, server, "POST", route, args, 200); !reflect.DeepEqual(first, after) {
		t.Fatal(first, after)
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM events WHERE type='ui.state.changed'", 1)
	args["idempotencyKey"] = "bad-panel"
	args["panel"] = "missing"
	sol30ErrorCode(t, fiveHTTP(t, server, "POST", route, args, 400), "INVALID_ACTION_ARGS")
	args["panel"] = "tasks"
	fiveHTTP(t, server, "POST", route, args, 200)
	i95ChatExec(t, m, `CREATE TRIGGER hold_receipt BEFORE UPDATE ON action_execution_receipts BEGIN SELECT RAISE(ABORT,'cannot record result'); END`)
	args["idempotencyKey"] = "uncertain"
	sol30ErrorCode(t, fiveHTTP(t, server, "POST", route, args, 409), "ACTION_OUTCOME_UNKNOWN")
	i95ChatExec(t, m, "DROP TRIGGER hold_receipt")
	sol30ErrorCode(t, fiveHTTP(t, server, "POST", route, args, 409), "ACTION_OUTCOME_UNKNOWN")
	assertDeliveryCount(t, m, "SELECT count(*) FROM events WHERE type='ui.state.changed'", 3)
	i95ChatExec(t, m, "DROP TABLE action_execution_receipts")
	sol30ErrorCode(t, fiveHTTP(t, server, "POST", route, args, 503), "ACTION_RECEIPT_UNAVAILABLE")
	assertDeliveryCount(t, m, "SELECT count(*) FROM events WHERE type='ui.state.changed'", 3)
}
func TestIntegrationActionPreferenceRepeatDoesNotReapplySupersededSettings(t *testing.T) {
	m, mux := generationSite(t)
	for i, theme := range []string{"light", "light", "dark", "light"} {
		res := fiveHTTP(t, mux, "POST", "/api/actions/ui.theme.set", map[string]string{"theme": theme}, 200)
		if got := sol30Object(t, res["data"])["revision"]; got != float64([]int{1, 1, 2, 3}[i]) {
			t.Fatal(got, theme)
		}
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM events WHERE type='ui.state.changed'", 3)
	for _, key := range []any{123, "", strings.Repeat("a", 257)} {
		res := fiveHTTP(t, mux, "POST", "/api/actions/ui.theme.set", map[string]any{"theme": "dark", "idempotencyKey": key}, 400)
		sol30ErrorCode(t, res, "INVALID_ACTION_ARGS")
	}
	state := fiveHTTP(t, mux, "GET", "/api/ui/state", nil, 200)
	if state["theme"] != "light" || state["revision"] != float64(3) {
		t.Fatal(state)
	}
}

func TestIntegrationActionReceiptMatchesValidatedViewAndOperatorOnly(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Operator scope")
	workflow, err := m.workflowService().CreateWorkflow(t.Context(), coretask.NewWorkflow{SessionID: session, Title: "Review", Tasks: []coretask.NewWorkflowTask{{Key: "review", Title: "Review input"}}})
	if err != nil {
		t.Fatal(err)
	}
	const page = "view-operation-receipts"
	block := i95ViewBlock("row", "action", nil)
	block["actions"] = []any{map[string]any{"id": "pause", "action": "workflow.pause"}}
	schema := i95ViewSchema(block)
	schema["equivalence"] = map[string]any{"chatPrompt": "Pause the workflow"}
	i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": session, "pageId": page, "reason": "Publish controls", "schema": schema})
	operator := map[string]any{"sessionId": session, "id": workflow.ID, "idempotencyKey": "shared-operator-key"}
	view := map[string]any{"sessionId": session, "workflowId": workflow.ID, "idempotencyKey": "shared-operator-key", "source": map[string]any{"kind": "view", "pageId": page, "blockId": "row", "actionId": "pause"}}
	first := i95ChatObjectAction(t, mux, "workflow.pause", view)
	if first["status"] != "paused" {
		t.Fatal(first)
	}
	i95ChatObjectAction(t, mux, "workflow.resume", map[string]any{"sessionId": session, "id": workflow.ID})
	again := i95ChatObjectAction(t, mux, "workflow.pause", operator)
	if !reflect.DeepEqual(first, again) {
		t.Fatal(first, again)
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM workflows WHERE id=? AND status='running'", 1, workflow.ID)
	assertDeliveryCount(t, m, "SELECT count(*) FROM action_execution_receipts", 1)
	if _, err := m.executeAction(t.Context(), "", "task.list", nil); err == nil {
		t.Fatal("agent without scope accepted")
	}
	view["source"].(map[string]any)["actionId"] = "undeclared"
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/workflow.pause", view, 403), "VIEW_ACTION_NOT_ALLOWED")
	assertDeliveryCount(t, m, "SELECT count(*) FROM workflows WHERE id=? AND status='running'", 1, workflow.ID)
}

func TestIntegrationActionReceiptRequiresSameTeamMemberForAnAgentRetry(t *testing.T) {
	m, mux := generationSite(t)
	lead := i95ChatSession(t, mux, "main", "Team receipt scope")
	created := i95ChatObjectAction(t, mux, "team.create", map[string]any{
		"sessionId": lead, "name": "Approval Review", "members": []any{
			map[string]any{"name": "Reviewer", "roleKey": "reviewer", "agentId": "reviewer"},
			map[string]any{"name": "Researcher", "roleKey": "researcher", "agentId": "researcher"},
		},
	})
	members := i95ChatTeamMembersByRole(t, created["members"], 2)
	first := stringArg(members["reviewer"], "sessionId")
	second := stringArg(members["researcher"], "sessionId")
	team := stringArg(sol30Object(t, created["team"]), "id")
	if first == "" || second == "" || first == second || team == "" {
		t.Fatal(created)
	}
	args := map[string]any{"teamId": team, "sessionId": first, "agentId": "builder", "idempotencyKey": "same-assignment"}
	run := func() error { _, err := m.executeAction(t.Context(), lead, "team.owner.set", args); return err }
	for range 2 {
		if err := run(); err != nil {
			t.Fatal(err)
		}
	}
	args["sessionId"] = second
	if err := run(); err == nil || err.(*actionError).Code != "ACTION_KEY_CONFLICT" {
		t.Fatalf("different target reused the same receipt: %v", err)
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM sessions WHERE id=? AND owner_agent_id='builder'", 1, first)
	assertDeliveryCount(t, m, "SELECT count(*) FROM sessions WHERE id=? AND owner_agent_id='researcher'", 1, second)
	assertDeliveryCount(t, m, "SELECT count(*) FROM team_members WHERE team_id=? AND agent_id='agent:builder'", 1, team)
	args["idempotencyKey"] = "new-assignment"
	if err := run(); err != nil {
		t.Fatal(err)
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM team_members WHERE team_id=? AND agent_id='agent:builder'", 2, team)
}

func TestIntegrationActionReceiptRetainsUncertainUIChangesAfterInterruptions(t *testing.T) {
	m, mux := generationSite(t)
	const route = "/api/actions/ui.theme.set"
	args := map[string]any{"theme": "dark", "idempotencyKey": "first-request"}
	i95ChatExec(t, m, `CREATE TRIGGER state_unavailable BEFORE INSERT ON events WHEN NEW.type='ui.state.changed' BEGIN SELECT RAISE(ABORT,'offline'); END`)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", route, args, 503), "UI_UNAVAILABLE")
	i95ChatExec(t, m, "DROP TRIGGER state_unavailable")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", route, args, 409), "ACTION_OUTCOME_UNKNOWN")
	assertDeliveryCount(t, m, "SELECT count(*) FROM events WHERE type='ui.state.changed'", 0)
	args["idempotencyKey"] = "confirmed-new-request"
	i95ChatExec(t, m, `CREATE TRIGGER receipt_unconfirmed BEFORE UPDATE ON action_execution_receipts BEGIN SELECT RAISE(IGNORE); END`)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", route, args, 409), "ACTION_OUTCOME_UNKNOWN")
	i95ChatExec(t, m, "DROP TRIGGER receipt_unconfirmed")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", route, args, 409), "ACTION_OUTCOME_UNKNOWN")
	state := fiveHTTP(t, mux, "GET", "/api/ui/state", nil, 200)
	if state["theme"] != "dark" || state["revision"] != float64(1) {
		t.Fatal(state)
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM events WHERE type='ui.state.changed'", 1)
}

func TestIntegrationActionReceiptReleasesInvalidScheduleInputForCorrection(t *testing.T) {
	m, mux := generationSite(t)
	input := map[string]any{"trigger": false, "prompt": "Collect updates", "sessionId": "main", "idempotencyKey": "schedule-request"}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/schedule.create", input, 400), "INVALID_ACTION_ARGS")
	assertDeliveryCount(t, m, "SELECT count(*) FROM action_execution_receipts", 0)
	assertDeliveryCount(t, m, "SELECT count(*) FROM schedules", 0)
	input["trigger"] = "every 30m"
	saved := i95ChatObjectAction(t, mux, "schedule.create", input)
	if next := i95ChatObjectAction(t, mux, "schedule.create", input); stringArg(saved, "id") == "" || !reflect.DeepEqual(saved, next) {
		t.Fatal(saved, next)
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM schedules WHERE session_id=? AND id=? AND trigger_expr='1800'", 1, "main", saved["id"])
}
