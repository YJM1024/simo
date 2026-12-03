package chat

import (
	"errors"
	"net/http"
	"testing"
)

func TestIntegrationP6TeamRosterMembersIsolationTriggersAndBoardReload(t *testing.T) {
	m, mux := generationSite(t)
	draft := fiveHTTP(t, mux, "POST", "/api/sessions", map[string]any{"parentId": "main", "title": "P6 team lead"}, http.StatusCreated)
	lead := stringArg(sol30Object(t, draft["session"]), "id")
	if lead == "" || draft["draft"] != true {
		t.Fatalf("test setup should create a lazy session draft: %v", draft)
	}
	roster := fiveHTTP(t, mux, "GET", "/api/agents", nil, http.StatusOK)
	agents, ok := roster["agents"].([]any)
	if !ok || len(agents) == 0 {
		t.Fatal("agent roster was empty")
	}
	template := i95ChatObjectAction(t, mux, "team.template.upsert", map[string]any{
		"sessionId": lead, "name": "P6 Review", "roles": []any{
			map[string]any{"title": "Researcher", "roleKey": "researcher", "agentId": "researcher"},
			map[string]any{"title": "Builder", "roleKey": "builder", "agentId": "builder"},
		},
	})
	templateID := stringArg(template, "id")
	if templateID == "" {
		t.Fatalf("saved template has no ID: %v", template)
	}
	created := i95ChatObjectAction(t, mux, "team.create", map[string]any{"sessionId": lead, "templateId": templateID})
	team := sol30Object(t, created["team"])
	teamID := stringArg(team, "id")
	members := i95ChatTeamMembersByRole(t, created["members"], 2)
	if teamID == "" || stringArg(members["researcher"], "sessionId") == stringArg(members["builder"], "sessionId") {
		t.Fatalf("team did not create distinct member sessions: %v", created)
	}
	projection := fiveHTTP(t, mux, "GET", "/api/sessions/"+lead+"/team", nil, http.StatusOK)
	if stringArg(sol30Object(t, projection["team"]), "id") != teamID || len(i95ChatItems(t, projection["members"], 2)) != 2 {
		t.Fatalf("persisted team projection does not match creation: %v", projection)
	}
	from := stringArg(members["researcher"], "sessionId")
	to := stringArg(members["builder"], "sessionId")
	sent := i95ChatObjectAction(t, mux, "team.message.send", map[string]any{
		"sessionId": lead, "teamId": teamID, "fromSessionId": from, "toSessionId": to,
		"content": "P6 private review", "idempotencyKey": "p6-private-review",
	})
	if stringArg(sent, "status") != "delivered" {
		t.Fatalf("internal member message was not delivered: %v", sent)
	}
	fiveHTTP(t, mux, "POST", "/api/actions/team.message.send", map[string]any{
		"sessionId": lead, "teamId": teamID, "fromSessionId": lead, "toSessionId": to,
		"content": "outsider must be denied", "idempotencyKey": "p6-outsider-denied",
	}, http.StatusForbidden)
	// Tool calls get their identity from the server-established session context;
	// setting fromSessionId to another member cannot impersonate that member.
	if _, err := m.executeAction(t.Context(), lead, "team.message.send", map[string]any{
		"teamId": teamID, "fromSessionId": from, "toSessionId": to,
		"content": "tool must not impersonate a member", "idempotencyKey": "p6-tool-impersonation-denied",
	}); err == nil {
		t.Fatal("lead session tool impersonated a member session")
	} else {
		var actionErr *actionError
		if !errors.As(err, &actionErr) || actionErr.Status != http.StatusForbidden {
			t.Fatalf("tool impersonation denial was not an explicit permission refusal: %v", err)
		}
	}
	trigger := i95ChatObjectAction(t, mux, "team.trigger.create", map[string]any{
		"sessionId": lead, "teamId": teamID, "fromMemberId": members["researcher"]["id"],
		"toSessionId": to, "content": "Review a deliverable", "idempotencyKey": "p6-trigger",
	})
	if stringArg(trigger, "status") != "active" {
		t.Fatalf("trigger was not saved active: %v", trigger)
	}
	thread := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/messages?sessionId="+lead, nil, http.StatusOK)
	if len(i95ChatItems(t, thread["messages"], 1)) != 1 {
		t.Fatalf("team lead could not read internal messages: %v", thread)
	}
	fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/messages?sessionId=main", nil, http.StatusForbidden)
	fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/messages?sessionId=missing-session", nil, http.StatusForbidden)
	fiveHTTP(t, mux, "GET", "/api/teams/missing-team/messages?sessionId="+lead, nil, http.StatusForbidden)
	fiveHTTP(t, mux, "POST", "/api/actions/team.messages", map[string]any{"id": teamID, "sessionId": "main"}, http.StatusForbidden)
	i95ChatExec(t, m, "UPDATE team_members SET status='inactive' WHERE team_id=? AND session_id=?", teamID, from)
	fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/messages?sessionId="+from, nil, http.StatusForbidden)
	i95ChatExec(t, m, "UPDATE team_members SET status='active' WHERE team_id=? AND session_id=?", teamID, from)
	triggers := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/triggers", nil, http.StatusOK)
	if len(i95ChatItems(t, triggers["triggers"], 1)) != 1 {
		t.Fatalf("trigger read projection diverged from saved action: %v", triggers)
	}
	board := fiveHTTP(t, mux, "GET", "/api/team?sessionId="+lead, nil, http.StatusOK)
	if len(i95ChatItems(t, board["members"], 2)) != 2 {
		t.Fatalf("team board did not expose the two persisted child sessions: %v", board)
	}
}
