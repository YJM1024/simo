package chat

import (
	"errors"
	"net/http"
	"reflect"
	"testing"
)

func TestIntegrationI95TeamGetMatchesCurrentSessionRouteAndRejectsForeignTargets(t *testing.T) {
	_, chatModule, mux := memoryActionsSite(t)
	lead := i95ChatSession(t, mux, "main", "Team reader")
	other := i95ChatSession(t, mux, "main", "Other team context")
	created := fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.create", map[string]any{
		"sessionId": lead, "name": "Scoped team", "members": []any{map[string]any{"name": "Reviewer", "roleKey": "reviewer", "agentId": "reviewer"}},
	}, http.StatusOK)
	teamID := stringArg(sol30Object(t, created["data"])["team"].(map[string]any), "id")
	if teamID == "" {
		t.Fatalf("team creation response omitted team id: %v", created)
	}

	route := fiveHTTP(t, mux, http.MethodGet, "/api/sessions/"+lead+"/team", nil, http.StatusOK)
	viaAction := fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.get", map[string]any{
		"sessionId": lead, "id": lead,
	}, http.StatusOK)
	if !reflect.DeepEqual(viaAction["data"], route) {
		t.Fatalf("team.get differs from its session route: action=%v route=%v", viaAction["data"], route)
	}
	fullRoute := fiveHTTP(t, mux, http.MethodGet, "/api/teams/"+teamID, nil, http.StatusOK)
	fullAction := fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.get", map[string]any{
		"sessionId": lead, "id": lead, "teamId": teamID,
	}, http.StatusOK)
	if !reflect.DeepEqual(fullAction["data"], fullRoute) {
		t.Fatalf("team.get full projection differs from /api/teams/{id}: action=%v route=%v", fullAction["data"], fullRoute)
	}
	memberRoute := fiveHTTP(t, mux, http.MethodGet, "/api/teams/"+teamID+"/members", nil, http.StatusOK)
	fullData := sol30Object(t, fullAction["data"])
	if !reflect.DeepEqual(fullData["members"], memberRoute["members"]) || fullData["team"].(map[string]any)["templateVersion"] != fullRoute["team"].(map[string]any)["templateVersion"] {
		t.Fatalf("team.get member rows differ from /api/teams/{id}/members: action=%v route=%v", fullData, memberRoute)
	}

	denied, err := chatModule.executeTeamReadAction(t.Context(), other, map[string]any{"teamId": teamID})
	var actionErr *actionError
	if denied != nil || !errors.As(err, &actionErr) || actionErr.Status != http.StatusForbidden {
		t.Fatalf("foreign session read returned a team: value=%v err=%v", denied, err)
	}
	denied, err = chatModule.executeTeamReadAction(t.Context(), lead, map[string]any{"id": other})
	if denied != nil || !errors.As(err, &actionErr) || actionErr.Status != http.StatusForbidden {
		t.Fatalf("sessionId selector was treated as authority: value=%v err=%v", denied, err)
	}
	denied, err = chatModule.executeTeamReadAction(t.Context(), lead, map[string]any{"teamId": "team-from-another-session"})
	if denied != nil || !errors.As(err, &actionErr) || actionErr.Status != http.StatusForbidden {
		t.Fatalf("foreign team constraint was not refused: value=%v err=%v", denied, err)
	}
}
