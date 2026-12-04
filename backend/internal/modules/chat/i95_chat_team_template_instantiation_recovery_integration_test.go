package chat

import (
	"testing"
)

func TestIntegrationI95TeamTemplateInstanceRollsBackFailedMemberBatchAndCanRetry(t *testing.T) {
	m, mux := generationSite(t)
	lead := i95ChatSession(t, mux, "main", "Template owner")
	template := i95ChatObjectAction(t, mux, "team.template.upsert", map[string]any{
		"sessionId": lead, "name": "Review squad", "roles": []any{
			map[string]any{"roleKey": "reviewer", "title": "Reviewer", "agentId": "researcher"},
			map[string]any{"roleKey": "writer", "title": "Writer", "agentId": "builder"},
			map[string]any{"roleKey": "analyst", "title": "Analyst", "roleType": "template"},
		},
	})
	templateID := stringArg(template, "id")
	if templateID == "" {
		t.Fatalf("template did not persist: %v", template)
	}
	existing := i95ChatObjectAction(t, mux, "team.create", map[string]any{"sessionId": lead, "templateId": templateID})
	existingID := stringArg(sol30Object(t, existing["team"]), "id")
	if existingID == "" || len(i95ChatItems(t, existing["members"], 3)) != 3 {
		t.Fatalf("initial template instance was incomplete: %v", existing)
	}

	retryLead := i95ChatSession(t, mux, "main", "Retry template owner")
	createdEventsBefore := i95ChatCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", "team.created")
	memberEventsBefore := i95ChatCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", "team.member.added")
	i95ChatExec(t, m, `CREATE TRIGGER reject_template_owner BEFORE INSERT ON sessions
		WHEN NEW.owner_agent_id='builder' BEGIN SELECT RAISE(ABORT,'writer owner unavailable'); END`)
	ownerFailure := fiveHTTP(t, mux, "POST", "/api/actions/team.create", map[string]any{
		"sessionId": retryLead, "templateId": templateID,
	}, 500)
	sol30ErrorCode(t, ownerFailure, "ACTION_INTERNAL")
	assertFailedTemplateAttemptClean(t, m, retryLead)
	if i95ChatCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", "team.created") != createdEventsBefore ||
		i95ChatCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", "team.member.added") != memberEventsBefore {
		t.Fatal("owner failure emitted team success events")
	}
	i95ChatExec(t, m, "DROP TRIGGER reject_template_owner")

	i95ChatExec(t, m, `CREATE TRIGGER reject_template_member_batch BEFORE INSERT ON team_members
		WHEN NEW.role_key='writer' BEGIN SELECT RAISE(ABORT,'writer membership store unavailable'); END`)
	failed := fiveHTTP(t, mux, "POST", "/api/actions/team.create", map[string]any{
		"sessionId": retryLead, "templateId": templateID,
	}, 500)
	sol30ErrorCode(t, failed, "ACTION_INTERNAL")
	assertFailedTemplateAttemptClean(t, m, retryLead)
	if i95ChatCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", "team.created") != createdEventsBefore ||
		i95ChatCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", "team.member.added") != memberEventsBefore {
		t.Fatal("failed template instantiation emitted team success events")
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM teams WHERE id=? AND lead_session_id=?", 1, existingID, lead)
	i95ChatExec(t, m, "DROP TRIGGER reject_template_member_batch")

	retried := i95ChatObjectAction(t, mux, "team.create", map[string]any{"sessionId": retryLead, "templateId": templateID})
	team := sol30Object(t, retried["team"])
	members := i95ChatTeamMembersByRole(t, retried["members"], 3)
	teamID := stringArg(team, "id")
	if teamID == "" || team["leadSessionId"] != retryLead || team["templateId"] != templateID ||
		members["reviewer"]["agentId"] != "agent:researcher" || members["writer"]["agentId"] != "agent:builder" ||
		members["analyst"]["roleType"] != "template" || members["analyst"]["agentId"] == "" {
		t.Fatalf("retry did not create the full template instance: %v", retried)
	}
	for role, owner := range map[string]string{"reviewer": "researcher", "writer": "builder"} {
		sessionID := stringArg(members[role], "sessionId")
		if got := i95ChatOwnerAgent(t, m, sessionID); got != owner || members[role]["agentId"] != "agent:"+got {
			t.Fatalf("role %s owner=%q, want %q", role, got, owner)
		}
	}
	analystSession := stringArg(members["analyst"], "sessionId")
	if got := i95ChatOwnerAgent(t, m, analystSession); got != members["analyst"]["agentId"] {
		t.Fatalf("dynamic template role owner=%q differs from team member identity %v", got, members["analyst"])
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_members WHERE team_id=?", 3, teamID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_member_roles WHERE team_id=? AND template_id=?", 3, teamID, templateID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.teamId')=?", 1, "team.created", teamID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.teamId')=?", 3, "team.member.added", teamID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM teams WHERE id=? AND lead_session_id=?", 1, existingID, lead)
}

func assertFailedTemplateAttemptClean(t *testing.T, m *Module, lead string) {
	t.Helper()
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM teams WHERE lead_session_id=?", 0, lead)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_members WHERE team_id IN (SELECT id FROM teams WHERE lead_session_id=?)", 0, lead)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_member_roles WHERE team_id IN (SELECT id FROM teams WHERE lead_session_id=?)", 0, lead)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", 0, lead)
}

func i95ChatOwnerAgent(t *testing.T, m *Module, sessionID string) string {
	t.Helper()
	var owner string
	if err := m.store.QueryRow(t.Context(), "SELECT owner_agent_id FROM sessions WHERE id=?", sessionID).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	return owner
}

func i95ChatCount(t *testing.T, m *Module, query string, args ...any) int {
	t.Helper()
	var count int
	if err := m.store.QueryRow(t.Context(), query, args...).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}
