package chat

import (
	"database/sql"
	"errors"
	"net/http"
	"testing"

	"simo/internal/core/eventlog"
)

func TestIntegrationI95TeamOwnerChangeCommitsTogetherAndNoOpsAreSilent(t *testing.T) {
	st, _, mux := memoryActionsSite(t)
	ctx := t.Context()
	lead := i95ChatSession(t, mux, "main", "Owner transaction lead")
	created := fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.create", map[string]any{
		"sessionId": lead, "name": "Owner transaction team",
		"members": []any{map[string]any{"name": "Reviewer", "roleKey": "reviewer", "agentId": "reviewer"}},
	}, http.StatusOK)
	data := sol30Object(t, created["data"])
	team := sol30Object(t, data["team"])
	member := sol30Object(t, data["members"].([]any)[0])
	teamID, memberSession := stringArg(team, "id"), stringArg(member, "sessionId")
	if teamID == "" || memberSession == "" {
		t.Fatalf("team creation did not return durable member identifiers: %v", created)
	}

	if err := st.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE owner_write_probe(kind TEXT NOT NULL)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `CREATE TRIGGER audit_session_owner AFTER UPDATE OF owner_agent_id ON sessions
			BEGIN INSERT INTO owner_write_probe(kind) VALUES('session'); END`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `CREATE TRIGGER audit_member_owner AFTER UPDATE OF agent_id ON team_members
			BEGIN INSERT INTO owner_write_probe(kind) VALUES('member'); END`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER deny_member_owner BEFORE UPDATE OF agent_id ON team_members
			BEGIN SELECT RAISE(ABORT,'injected team member update failure'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// The first write updates sessions, then the second write is rejected by a
	// real SQLite trigger. Both state and the first write's audit row must roll
	// back with the failed transaction, and no owner event may be emitted.
	failed := fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.owner.set", map[string]any{
		"teamId": teamID, "sessionId": memberSession, "agentId": "builder",
	}, http.StatusInternalServerError)
	if stringArg(sol30Object(t, failed["error"]), "code") != "ACTION_INTERNAL" {
		t.Fatalf("partial owner write did not return the normal action failure: %v", failed)
	}
	owner := fiveHTTP(t, mux, http.MethodGet, "/api/sessions/"+memberSession+"/owner", nil, http.StatusOK)
	if owner["ownerAgentId"] != "reviewer" {
		t.Fatalf("failed team owner write changed session owner: %v", owner)
	}
	members := fiveHTTP(t, mux, http.MethodGet, "/api/teams/"+teamID+"/members", nil, http.StatusOK)
	memberRows := i95ChatTeamMembersByRole(t, members["members"], 1)
	if memberRows["reviewer"]["agentId"] != "agent:reviewer" {
		t.Fatalf("failed team owner write changed member projection: %v", members)
	}
	assertDeliveryCount(t, &Module{store: st}, "SELECT COUNT(*) FROM owner_write_probe", 0)
	assertDeliveryCount(t, &Module{store: st}, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?", 0, eventlog.TypeTeamOwnerChanged, memberSession)

	if err := st.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DROP TRIGGER deny_member_owner`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	set := map[string]any{"teamId": teamID, "sessionId": memberSession, "agentId": "agent:builder"}
	fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.owner.set", set, http.StatusOK)
	owner = fiveHTTP(t, mux, http.MethodGet, "/api/sessions/"+memberSession+"/owner", nil, http.StatusOK)
	members = fiveHTTP(t, mux, http.MethodGet, "/api/teams/"+teamID+"/members", nil, http.StatusOK)
	memberRows = i95ChatTeamMembersByRole(t, members["members"], 1)
	if owner["ownerAgentId"] != "builder" || memberRows["reviewer"]["agentId"] != "agent:builder" {
		t.Fatalf("owner retry did not update both projections: owner=%v members=%v", owner, members)
	}
	assertDeliveryCount(t, &Module{store: st}, "SELECT COUNT(*) FROM owner_write_probe WHERE kind='session'", 1)
	assertDeliveryCount(t, &Module{store: st}, "SELECT COUNT(*) FROM owner_write_probe WHERE kind='member'", 1)
	assertDeliveryCount(t, &Module{store: st}, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?", 1, eventlog.TypeTeamOwnerChanged, memberSession)

	// Repeating the same update is a durable no-op: no UPDATE and no event.
	fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.owner.set", set, http.StatusOK)
	assertDeliveryCount(t, &Module{store: st}, "SELECT COUNT(*) FROM owner_write_probe", 2)
	assertDeliveryCount(t, &Module{store: st}, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?", 1, eventlog.TypeTeamOwnerChanged, memberSession)

	// Archiving is still respected by the owner action.
	fiveHTTP(t, mux, http.MethodPost, "/api/sessions/"+memberSession+"/archive", map[string]any{}, http.StatusOK)
	archived := fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.owner.set", map[string]any{
		"teamId": teamID, "sessionId": memberSession, "agentId": "reviewer",
	}, http.StatusInternalServerError)
	if stringArg(sol30Object(t, archived["error"]), "code") != "ACTION_INTERNAL" {
		t.Fatalf("archived session owner update did not fail: %v", archived)
	}
	owner = fiveHTTP(t, mux, http.MethodGet, "/api/sessions/"+memberSession+"/owner", nil, http.StatusOK)
	members = fiveHTTP(t, mux, http.MethodGet, "/api/teams/"+teamID+"/members", nil, http.StatusOK)
	memberRows = i95ChatTeamMembersByRole(t, members["members"], 1)
	if owner["ownerAgentId"] != "builder" || memberRows["reviewer"]["agentId"] != "agent:builder" {
		t.Fatalf("archived rejection changed owner state: owner=%v members=%v", owner, members)
	}
	assertDeliveryCount(t, &Module{store: st}, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?", 1, eventlog.TypeTeamOwnerChanged, memberSession)
}

func TestIntegrationI95TeamOwnerToolUsesCallerIdentityAndPreservesBothProjections(t *testing.T) {
	st, chatModule, mux := memoryActionsSite(t)
	ctx := t.Context()
	lead := i95ChatSession(t, mux, "main", "Owner ACL lead")
	outsider := i95ChatSession(t, mux, "main", "Owner ACL outsider")
	created := fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.create", map[string]any{
		"sessionId": lead, "name": "Owner ACL team",
		"members": []any{map[string]any{"name": "Reviewer", "roleKey": "reviewer", "agentId": "reviewer"}},
	}, http.StatusOK)
	data := sol30Object(t, created["data"])
	teamID := stringArg(sol30Object(t, data["team"]), "id")
	member := sol30Object(t, data["members"].([]any)[0])
	memberSession := stringArg(member, "sessionId")
	args := map[string]any{"teamId": teamID, "sessionId": memberSession, "agentId": "builder"}

	if _, err := chatModule.executeAction(ctx, outsider, "team.owner.set", args); err == nil {
		t.Fatal("non-member session changed a team member's owner")
	} else {
		var actionErr *actionError
		if !errors.As(err, &actionErr) || actionErr.Status != http.StatusForbidden || actionErr.Code != "TEAM_ACCESS_DENIED" {
			t.Fatalf("foreign caller denial = %v", err)
		}
	}
	assertDeliveryCount(t, &Module{store: st}, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?", 0, eventlog.TypeTeamOwnerChanged, memberSession)
	if _, err := chatModule.executeAction(ctx, memberSession, "team.owner.set", args); err == nil {
		t.Fatal("ordinary member session changed a team owner's member")
	} else {
		var actionErr *actionError
		if !errors.As(err, &actionErr) || actionErr.Status != http.StatusForbidden || actionErr.Code != "TEAM_ACCESS_DENIED" {
			t.Fatalf("non-lead member denial = %v", err)
		}
	}
	assertDeliveryCount(t, &Module{store: st}, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?", 0, eventlog.TypeTeamOwnerChanged, memberSession)

	if _, err := chatModule.executeAction(ctx, lead, "team.owner.set", args); err != nil {
		t.Fatalf("team lead could not update member owner: %v", err)
	}
	owner := fiveHTTP(t, mux, http.MethodGet, "/api/sessions/"+memberSession+"/owner", nil, http.StatusOK)
	members := fiveHTTP(t, mux, http.MethodGet, "/api/teams/"+teamID+"/members", nil, http.StatusOK)
	memberRows := i95ChatTeamMembersByRole(t, members["members"], 1)
	if owner["ownerAgentId"] != "builder" || memberRows["reviewer"]["agentId"] != "agent:builder" {
		t.Fatalf("session owner and team member projection diverged: owner=%v members=%v", owner, members)
	}
	assertDeliveryCount(t, &Module{store: st}, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?", 1, eventlog.TypeTeamOwnerChanged, memberSession)
}
