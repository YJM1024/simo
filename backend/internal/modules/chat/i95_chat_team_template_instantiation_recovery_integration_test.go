package chat

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	coresession "simo/internal/core/session"
	sessionmod "simo/internal/modules/sessions"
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

	i95ChatExec(t, m, `CREATE TRIGGER reject_template_role_link BEFORE INSERT ON team_member_roles
		WHEN NEW.role_key='analyst' BEGIN SELECT RAISE(ABORT,'role link unavailable'); END`)
	roleLinkFailure := fiveHTTP(t, mux, "POST", "/api/actions/team.create", map[string]any{
		"sessionId": retryLead, "templateId": templateID,
	}, 500)
	sol30ErrorCode(t, roleLinkFailure, "ACTION_INTERNAL")
	assertFailedTemplateAttemptClean(t, m, retryLead)
	if i95ChatCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", "team.created") != createdEventsBefore ||
		i95ChatCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", "team.member.added") != memberEventsBefore {
		t.Fatal("failed role-link insert emitted team success events")
	}
	i95ChatExec(t, m, "DROP TRIGGER reject_template_role_link")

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

func TestIntegrationI95OrdinaryTeamMemberFailureRollsBackAndCanRetry(t *testing.T) {
	m, mux := generationSite(t)
	firstLead := i95ChatSession(t, mux, "main", "Existing team lead")
	existing := i95ChatObjectAction(t, mux, "team.create", map[string]any{
		"sessionId": firstLead, "name": "Existing review", "members": []any{
			map[string]any{"role": "reviewer", "name": "Existing reviewer", "agentId": "researcher"},
		},
	})
	existingID := stringArg(sol30Object(t, existing["team"]), "id")
	if existingID == "" || len(i95ChatItems(t, existing["members"], 1)) != 1 {
		t.Fatalf("existing team did not persist: %v", existing)
	}

	retryLead := i95ChatSession(t, mux, "main", "Retry ordinary team lead")
	createdBefore := i95ChatCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", "team.created")
	memberEventsBefore := i95ChatCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", "team.member.added")
	i95ChatExec(t, m, `CREATE TRIGGER reject_ordinary_spec BEFORE INSERT ON specs
		WHEN NEW.session_id <> 'main' BEGIN SELECT RAISE(ABORT,'child spec unavailable'); END`)
	specFailure := fiveHTTP(t, mux, "POST", "/api/actions/team.create", map[string]any{
		"sessionId": retryLead, "name": "Retry ordinary review", "members": []any{
			map[string]any{"role": "reviewer", "name": "Reviewer", "agentId": "researcher"},
			map[string]any{"role": "writer", "name": "Writer", "agentId": "builder"},
		},
	}, 500)
	sol30ErrorCode(t, specFailure, "ACTION_INTERNAL")
	assertFailedTemplateAttemptClean(t, m, retryLead)
	if i95ChatCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", "team.created") != createdBefore ||
		i95ChatCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", "team.member.added") != memberEventsBefore {
		t.Fatal("spec failure emitted ordinary team success events")
	}
	i95ChatExec(t, m, "DROP TRIGGER reject_ordinary_spec")

	i95ChatExec(t, m, `CREATE TRIGGER reject_ordinary_member BEFORE INSERT ON team_members
		WHEN NEW.role_key='writer' BEGIN SELECT RAISE(ABORT,'ordinary member unavailable'); END`)
	failed := fiveHTTP(t, mux, "POST", "/api/actions/team.create", map[string]any{
		"sessionId": retryLead, "name": "Retry ordinary review", "members": []any{
			map[string]any{"role": "reviewer", "name": "Reviewer", "agentId": "researcher"},
			map[string]any{"role": "writer", "name": "Writer", "agentId": "builder"},
		},
	}, 500)
	sol30ErrorCode(t, failed, "ACTION_INTERNAL")
	assertFailedTemplateAttemptClean(t, m, retryLead)
	if i95ChatCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", "team.created") != createdBefore ||
		i95ChatCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", "team.member.added") != memberEventsBefore {
		t.Fatal("failed ordinary team attempt emitted success events")
	}
	i95ChatExec(t, m, "DROP TRIGGER reject_ordinary_member")

	retried := i95ChatObjectAction(t, mux, "team.create", map[string]any{
		"sessionId": retryLead, "name": "Retry ordinary review", "members": []any{
			map[string]any{"role": "reviewer", "name": "Reviewer", "agentId": "researcher"},
			map[string]any{"role": "writer", "name": "Writer", "agentId": "builder"},
		},
	})
	teamID := stringArg(sol30Object(t, retried["team"]), "id")
	if teamID == "" || len(i95ChatItems(t, retried["members"], 2)) != 2 {
		t.Fatalf("retry did not create the complete ordinary team: %v", retried)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM teams WHERE id=? AND lead_session_id=?", 1, existingID, firstLead)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_members WHERE team_id=?", 2, teamID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", 2, retryLead)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.teamId')=?", 1, "team.created", teamID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.teamId')=?", 2, "team.member.added", teamID)
}

func TestIntegrationI95CorruptTemplateRoleReadRefusesInstantiationUntilRepair(t *testing.T) {
	m, mux := generationSite(t)
	lead := i95ChatSession(t, mux, "main", "Corrupt template lead")
	base := i95ChatObjectAction(t, mux, "team.template.upsert", map[string]any{
		"sessionId": lead, "name": "Repairable base", "roles": []any{
			map[string]any{"roleKey": "reviewer", "title": "Reviewer", "agentId": "researcher"},
			map[string]any{"roleKey": "writer", "title": "Writer", "agentId": "builder"},
		},
	})
	baseID := stringArg(base, "id")
	template := i95ChatObjectAction(t, mux, "team.template.upsert", map[string]any{
		"sessionId": lead, "name": "Repairable review", "inheritsFrom": baseID, "roles": []any{
			map[string]any{"roleKey": "reviewer", "title": "Local reviewer", "agentId": "researcher"},
			map[string]any{"roleKey": "analyst", "title": "Analyst", "agentId": "researcher"},
		},
	})
	templateID := stringArg(template, "id")
	if templateID == "" || baseID == "" {
		t.Fatalf("template hierarchy was not persisted: base=%v child=%v", base, template)
	}
	i95ChatExec(t, m, "UPDATE team_template_roles SET order_index='invalid' WHERE template_id=? AND role_key='writer'", baseID)
	read := fiveHTTP(t, mux, "POST", "/api/actions/team.template.get", map[string]any{"id": templateID}, 500)
	sol30ErrorCode(t, read, "ACTION_INTERNAL")
	failed := fiveHTTP(t, mux, "POST", "/api/actions/team.create", map[string]any{
		"sessionId": lead, "templateId": templateID,
	}, 500)
	sol30ErrorCode(t, failed, "ACTION_INTERNAL")
	assertFailedTemplateAttemptClean(t, m, lead)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_templates WHERE id=? AND name=?", 1, templateID, "Repairable review")

	i95ChatExec(t, m, "UPDATE team_template_roles SET order_index=1 WHERE template_id=? AND role_key='writer'", baseID)
	repaired := i95ChatObjectAction(t, mux, "team.template.get", map[string]any{"id": templateID})
	if repaired["name"] != "Repairable review" || repaired["inheritanceIncomplete"] != false || len(i95ChatItems(t, repaired["roles"], 3)) != 3 {
		t.Fatalf("repair did not restore the complete local role directory: %v", repaired)
	}

	i95ChatExec(t, m, "ALTER TABLE team_template_roles RENAME TO unavailable_template_roles")
	i95ChatExec(t, m, `CREATE VIEW team_template_roles AS SELECT role_key,title,role_type,agent_id,persona_override,
		tools_json,model,responsibilities,inputs_json,outputs_json,inherits_from FROM unavailable_template_roles`)
	queryFailure := fiveHTTP(t, mux, "POST", "/api/actions/team.template.get", map[string]any{"id": templateID}, 500)
	sol30ErrorCode(t, queryFailure, "ACTION_INTERNAL")
	i95ChatExec(t, m, "DROP VIEW team_template_roles")
	i95ChatExec(t, m, "ALTER TABLE unavailable_template_roles RENAME TO team_template_roles")

	created := i95ChatObjectAction(t, mux, "team.create", map[string]any{"sessionId": lead, "templateId": templateID})
	teamID := stringArg(sol30Object(t, created["team"]), "id")
	if teamID == "" || len(i95ChatItems(t, created["members"], 3)) != 3 {
		t.Fatalf("repaired template did not create both members: %v", created)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_members WHERE team_id=?", 3, teamID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_member_roles WHERE team_id=? AND template_id=?", 3, teamID, templateID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", 3, lead)
}

func TestIntegrationI95ArchivedTeamParentRejectsAtomicCreation(t *testing.T) {
	m, mux := generationSite(t)
	lead := i95ChatSession(t, mux, "main", "Archived team lead")
	i95ChatExec(t, m, "UPDATE sessions SET archived=1 WHERE id=?", lead)
	createdBefore := i95ChatCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", "team.created")
	response := fiveHTTP(t, mux, "POST", "/api/actions/team.create", map[string]any{
		"sessionId": lead, "name": "Must not start", "members": []any{
			map[string]any{"role": "reviewer", "name": "Reviewer", "agentId": "researcher"},
		},
	}, 500)
	sol30ErrorCode(t, response, "ACTION_INTERNAL")
	assertFailedTemplateAttemptClean(t, m, lead)
	if i95ChatCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", "team.created") != createdBefore {
		t.Fatal("archived parent produced a team.created success event")
	}
}

func TestIntegrationI95TemplateDepthLimitRejectsPublicWriteWithoutSavingBrokenRow(t *testing.T) {
	m, mux := generationSite(t)
	lead := i95ChatSession(t, mux, "main", "Template depth owner")
	root := i95ChatObjectAction(t, mux, "team.template.upsert", map[string]any{
		"sessionId": lead, "name": "Depth root", "roles": []any{
			map[string]any{"roleKey": "reviewer", "title": "Reviewer", "agentId": "researcher"},
		},
	})
	parentID := stringArg(root, "id")
	if parentID == "" {
		t.Fatalf("root template was not saved: %v", root)
	}
	var deepest map[string]any
	for level := 1; level <= 3; level++ {
		deepest = i95ChatObjectAction(t, mux, "team.template.upsert", map[string]any{
			"sessionId": lead, "name": fmt.Sprintf("Depth %d", level), "inheritsFrom": parentID,
		})
		parentID = stringArg(deepest, "id")
		if parentID == "" {
			t.Fatalf("valid depth %d template did not save: %v", level, deepest)
		}
	}
	if roles := i95ChatItems(t, deepest["roles"], 1); len(roles) != 1 || stringArg(sol30Object(t, roles[0]), "roleKey") != "reviewer" {
		t.Fatalf("maximum supported depth lost inherited role: %v", deepest)
	}
	stable := i95ChatObjectAction(t, mux, "team.template.upsert", map[string]any{
		"sessionId": lead, "name": "Stable template", "inheritsFrom": stringArg(root, "id"),
	})
	stableID := stringArg(stable, "id")
	if stableID == "" {
		t.Fatalf("stable update fixture did not save: %v", stable)
	}
	countBefore := i95ChatCount(t, m, "SELECT COUNT(*) FROM team_templates")
	applicationsBefore := i95ChatCount(t, m, "SELECT COUNT(*) FROM events WHERE type='team.template.applied'")
	tooDeep := fiveHTTP(t, mux, "POST", "/api/actions/team.template.upsert", map[string]any{
		"sessionId": lead, "name": "Depth 4", "inheritsFrom": parentID,
	}, 500)
	sol30ErrorCode(t, tooDeep, "ACTION_INTERNAL")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_templates", countBefore)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type='team.template.applied'", applicationsBefore)
	tooDeepUpdate := fiveHTTP(t, mux, "POST", "/api/actions/team.template.upsert", map[string]any{
		"sessionId": lead, "templateId": stableID, "name": "Must keep stable value", "inheritsFrom": parentID,
	}, 500)
	sol30ErrorCode(t, tooDeepUpdate, "ACTION_INTERNAL")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_templates", countBefore)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type='team.template.applied'", applicationsBefore)
	if got := i95ChatObjectAction(t, mux, "team.template.get", map[string]any{"id": parentID}); got["name"] != "Depth 3" || len(i95ChatItems(t, got["roles"], 1)) != 1 {
		t.Fatalf("rejected deep write damaged the last valid template: %v", got)
	}
	if got := i95ChatObjectAction(t, mux, "team.template.get", map[string]any{"id": stableID}); got["name"] != "Stable template" || got["inheritsFrom"] != root["id"] || got["version"] != float64(1) {
		t.Fatalf("rejected deep update changed the existing template: %v", got)
	}
	created := i95ChatObjectAction(t, mux, "team.create", map[string]any{"sessionId": lead, "templateId": parentID})
	if teamID := stringArg(sol30Object(t, created["team"]), "id"); teamID == "" || len(i95ChatItems(t, created["members"], 1)) != 1 {
		t.Fatalf("valid maximum-depth template could not be applied: %v", created)
	}
}

func TestIntegrationI95AtomicChildServiceRejectsBadParentsAndRetriesSpecFailure(t *testing.T) {
	m, mux := generationSite(t)
	creator, ok := m.sessions.(coresession.AtomicChildCreator)
	if !ok {
		t.Fatal("real session service does not expose its atomic child creation port")
	}
	children := []coresession.ChildCreation{{Title: "Reviewer", OwnerAgentID: "researcher"}}
	if created, err := creator.CreateChildrenWith(t.Context(), "missing-parent", children, nil); len(created) != 0 || !errors.Is(err, sessionmod.ErrNotFound) {
		t.Fatalf("missing parent result=%+v err=%v", created, err)
	}

	archived := i95ChatSession(t, mux, "main", "Archived atomic parent")
	i95ChatExec(t, m, "UPDATE sessions SET archived=1 WHERE id=?", archived)
	if created, err := creator.CreateChildrenWith(t.Context(), archived, children, nil); len(created) != 0 || !errors.Is(err, sessionmod.ErrArchived) {
		t.Fatalf("archived parent result=%+v err=%v", created, err)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", 0, archived)

	i95ChatExec(t, m, "UPDATE sessions SET archived=0 WHERE id=?", archived)
	i95ChatExec(t, m, `CREATE TRIGGER reject_atomic_child_spec BEFORE INSERT ON specs
		WHEN NEW.session_id <> 'main' BEGIN SELECT RAISE(ABORT,'child spec unavailable'); END`)
	if created, err := creator.CreateChildrenWith(t.Context(), archived, children, nil); err == nil || len(created) != 0 {
		t.Fatalf("spec failure returned child rows=%+v err=%v", created, err)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", 0, archived)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM specs p JOIN sessions s ON s.id=p.session_id WHERE s.parent_id=?`, 0, archived)
	i95ChatExec(t, m, "DROP TRIGGER reject_atomic_child_spec")

	created, err := creator.CreateChildrenWith(t.Context(), archived, children, func(tx *sql.Tx, rows []coresession.Session) error {
		if len(rows) != 1 || rows[0].OwnerAgentID != "researcher" {
			return errors.New("session service passed unexpected child owner")
		}
		now := time.Now().UnixMilli()
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO teams(id,name,lead_session_id,status,created_at,updated_at)
			VALUES ('atomic-retry','Atomic retry',?,'active',?,?)`, archived, now, now); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO team_members(id,team_id,session_id,role_key,role_type,agent_id,status,created_at)
			VALUES ('atomic-member','atomic-retry',?,'reviewer','generic','agent:researcher','active',?)`, rows[0].ID, now)
		return err
	})
	if err != nil || len(created) != 1 {
		t.Fatalf("atomic retry result=%+v err=%v", created, err)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE id=? AND parent_id=? AND owner_agent_id='researcher'", 1, created[0].ID, archived)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM specs WHERE session_id=?", 1, created[0].ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM teams WHERE id='atomic-retry' AND lead_session_id=?", 1, archived)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_members WHERE team_id='atomic-retry' AND session_id=?", 1, created[0].ID)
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
