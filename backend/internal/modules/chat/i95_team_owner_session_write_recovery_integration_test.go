package chat

import (
	"database/sql"
	"net/http"
	"testing"

	"simo/internal/core/eventlog"
)

func TestIntegrationI95TeamOwnerSessionWriteFailureLeavesBothViewsUntouchedAndCanRetry(t *testing.T) {
	st, _, mux := memoryActionsSite(t)
	lead := i95ChatSession(t, mux, "main", "Session owner write lead")
	created := fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.create", map[string]any{
		"sessionId": lead, "name": "Session owner write team",
		"members": []any{map[string]any{"name": "Reviewer", "roleKey": "reviewer", "agentId": "reviewer"}},
	}, http.StatusOK)
	data := sol30Object(t, created["data"])
	team := sol30Object(t, data["team"])
	member := sol30Object(t, data["members"].([]any)[0])
	teamID, memberSession := stringArg(team, "id"), stringArg(member, "sessionId")
	if teamID == "" || memberSession == "" {
		t.Fatalf("team creation did not return durable identifiers: %v", created)
	}

	if err := st.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `CREATE TRIGGER deny_session_owner BEFORE UPDATE OF owner_agent_id ON sessions
			WHEN OLD.owner_agent_id='reviewer' AND NEW.owner_agent_id='builder'
			BEGIN SELECT RAISE(ABORT,'injected session owner failure'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	args := map[string]any{"teamId": teamID, "sessionId": memberSession, "agentId": "builder"}
	failed := fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.owner.set", args, http.StatusInternalServerError)
	if stringArg(sol30Object(t, failed["error"]), "code") != "ACTION_INTERNAL" {
		t.Fatalf("session owner write failure response = %v", failed)
	}
	owner := fiveHTTP(t, mux, http.MethodGet, "/api/sessions/"+memberSession+"/owner", nil, http.StatusOK)
	members := fiveHTTP(t, mux, http.MethodGet, "/api/teams/"+teamID+"/members", nil, http.StatusOK)
	byRole := i95ChatTeamMembersByRole(t, members["members"], 1)
	if owner["ownerAgentId"] != "reviewer" || byRole["reviewer"]["agentId"] != "agent:reviewer" {
		t.Fatalf("failed session write changed owner projections: session=%v members=%v", owner, members)
	}
	assertDeliveryCount(t, &Module{store: st}, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?",
		0, eventlog.TypeTeamOwnerChanged, memberSession)

	if err := st.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `DROP TRIGGER deny_session_owner`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.owner.set", args, http.StatusOK)
	owner = fiveHTTP(t, mux, http.MethodGet, "/api/sessions/"+memberSession+"/owner", nil, http.StatusOK)
	members = fiveHTTP(t, mux, http.MethodGet, "/api/teams/"+teamID+"/members", nil, http.StatusOK)
	byRole = i95ChatTeamMembersByRole(t, members["members"], 1)
	if owner["ownerAgentId"] != "builder" || byRole["reviewer"]["agentId"] != "agent:builder" {
		t.Fatalf("owner retry did not restore matching projections: session=%v members=%v", owner, members)
	}
	assertDeliveryCount(t, &Module{store: st}, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?",
		1, eventlog.TypeTeamOwnerChanged, memberSession)
}
