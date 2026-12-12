package chat

import (
	"errors"
	"net/http"
	"testing"

	"simo/internal/core/eventlog"
)

func TestIntegrationI95TeamOwnerRejectsArchivedLeadCallerWithoutChangingMember(t *testing.T) {
	st, chatModule, mux := memoryActionsSite(t)
	lead := i95ChatSession(t, mux, "main", "Archived owner lead")
	created := fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.create", map[string]any{
		"sessionId": lead, "name": "Archived caller team",
		"members": []any{map[string]any{"name": "Reviewer", "roleKey": "reviewer", "agentId": "reviewer"}},
	}, http.StatusOK)
	data := sol30Object(t, created["data"])
	team := sol30Object(t, data["team"])
	member := sol30Object(t, data["members"].([]any)[0])
	teamID, memberSession := stringArg(team, "id"), stringArg(member, "sessionId")
	if teamID == "" || memberSession == "" {
		t.Fatalf("team creation did not return durable identifiers: %v", created)
	}

	fiveHTTP(t, mux, http.MethodPost, "/api/sessions/"+lead+"/archive", map[string]any{}, http.StatusOK)
	_, err := chatModule.executeAction(t.Context(), lead, "team.owner.set", map[string]any{
		"teamId": teamID, "sessionId": memberSession, "agentId": "builder",
	})
	var actionErr *actionError
	if err == nil || !errors.As(err, &actionErr) || actionErr.Status != http.StatusForbidden || actionErr.Code != "TEAM_ACCESS_DENIED" {
		t.Fatalf("archived team lead action error = %v, want TEAM_ACCESS_DENIED", err)
	}

	owner := fiveHTTP(t, mux, http.MethodGet, "/api/sessions/"+memberSession+"/owner", nil, http.StatusOK)
	members := fiveHTTP(t, mux, http.MethodGet, "/api/teams/"+teamID+"/members", nil, http.StatusOK)
	byRole := i95ChatTeamMembersByRole(t, members["members"], 1)
	if owner["ownerAgentId"] != "reviewer" || byRole["reviewer"]["agentId"] != "agent:reviewer" {
		t.Fatalf("archived caller changed member ownership: owner=%v members=%v", owner, members)
	}
	assertDeliveryCount(t, &Module{store: st}, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?",
		0, eventlog.TypeTeamOwnerChanged, memberSession)
}
