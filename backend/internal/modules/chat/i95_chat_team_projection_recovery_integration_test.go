package chat

import (
	"strings"
	"testing"

	"simo/internal/platform/llm"
)

func TestIntegrationI95TeamRosterDeliverableAndTriggerProjectionRecoverDurableRows(t *testing.T) {
	m, mux := generationSite(t)
	lead := i95ChatSession(t, mux, "main", "Read the team's saved work")
	created := i95ChatObjectAction(t, mux, "team.create", map[string]any{
		"sessionId": lead, "name": "Receipt review", "members": []any{
			map[string]any{"role": "producer", "name": "Producer"},
			map[string]any{"role": "reviewer", "name": "Reviewer"},
		},
	})
	teamID := stringArg(sol30Object(t, created["team"]), "id")
	members := i95ChatTeamMembersByRole(t, created["members"], 2)
	if teamID == "" {
		t.Fatalf("team was not persisted: %v", created)
	}

	artifact, err := m.publishDelivery(t.Context(), lead, "review-note.txt", "text/plain",
		strings.NewReader("Verified receipt"), int64(len("Verified receipt")))
	if err != nil {
		t.Fatal(err)
	}
	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\nThe receipt is ready for review."}})
	t.Cleanup(m.wg.Wait)
	trigger := i95ChatObjectAction(t, mux, "team.trigger.create", map[string]any{
		"sessionId": lead, "teamId": teamID, "fromMemberId": members["producer"]["id"],
		"toSessionId": members["reviewer"]["sessionId"], "content": "Review the saved receipt",
		"idempotencyKey": "projection-recovery-receipt",
	})
	triggerID := stringArg(trigger, "id")
	if triggerID == "" {
		t.Fatalf("trigger creation did not return its durable ID: %v", trigger)
	}
	fired := i95ChatObjectAction(t, mux, "team.trigger.fire", map[string]any{
		"sessionId": lead, "id": triggerID, "artifactId": artifact.ID, "summary": "Review the verified receipt",
	})
	if fired["status"] != "fired" || fired["deliverableId"] == nil {
		t.Fatalf("team handoff did not persist its result: %v", fired)
	}
	m.wg.Wait()

	// The team lookup can still find its lead through a legacy-compatible view,
	// while the view lacks columns required for the roster projection. The
	// endpoint must report that second read failure without returning a team.
	i95ChatExec(t, m, "ALTER TABLE team_members RENAME TO retained_team_members")
	i95ChatExec(t, m, "CREATE VIEW team_members AS SELECT id,team_id,session_id FROM retained_team_members")
	failedRoster := fiveHTTP(t, mux, "GET", "/api/sessions/"+lead+"/team", nil, 500)
	if failedRoster["members"] != nil || failedRoster["team"] != nil {
		t.Fatalf("unreadable roster returned a partial team projection: %v", failedRoster)
	}
	i95ChatExec(t, m, "DROP VIEW team_members")
	i95ChatExec(t, m, "ALTER TABLE retained_team_members RENAME TO team_members")
	teamView := fiveHTTP(t, mux, "GET", "/api/sessions/"+lead+"/team", nil, 200)
	if len(i95ChatItems(t, teamView["members"], 2)) != 2 || stringArg(sol30Object(t, teamView["team"]), "id") != teamID {
		t.Fatalf("restored team projection lost its persisted members: %v", teamView)
	}

	deliverableURL := "/api/teams/" + teamID + "/deliverables"
	i95ChatExec(t, m, "ALTER TABLE team_deliverables RENAME TO unavailable_team_deliverables")
	failedDeliverableRead := fiveHTTP(t, mux, "GET", deliverableURL, nil, 500)
	if failedDeliverableRead["deliverables"] != nil {
		t.Fatalf("failed deliverable query returned a partial projection: %v", failedDeliverableRead)
	}
	i95ChatExec(t, m, "ALTER TABLE unavailable_team_deliverables RENAME TO team_deliverables")
	deliverables := i95ChatItems(t, fiveHTTP(t, mux, "GET", deliverableURL, nil, 200)["deliverables"], 1)
	deliverable := sol30Object(t, deliverables[0])
	createdAt, ok := deliverable["createdAt"].(float64)
	if !ok || deliverable["artifactId"] != artifact.ID || deliverable["summary"] != "Review the verified receipt" {
		t.Fatalf("handoff projection differs from its committed delivery: %v", deliverable)
	}
	i95ChatExec(t, m, "UPDATE team_deliverables SET created_at='unreadable' WHERE id=?", deliverable["id"])
	failedDeliverables := fiveHTTP(t, mux, "GET", deliverableURL, nil, 500)
	if failedDeliverables["deliverables"] != nil {
		t.Fatalf("undecodable deliverable row returned partial content: %v", failedDeliverables)
	}
	i95ChatExec(t, m, "UPDATE team_deliverables SET created_at=? WHERE id=?", int64(createdAt), deliverable["id"])
	restoredDeliverables := i95ChatItems(t, fiveHTTP(t, mux, "GET", deliverableURL, nil, 200)["deliverables"], 1)
	if stringArg(sol30Object(t, restoredDeliverables[0]), "artifactId") != artifact.ID {
		t.Fatalf("deliverable projection did not recover its committed artifact: %v", restoredDeliverables[0])
	}

	triggerURL := "/api/teams/" + teamID + "/triggers"
	i95ChatExec(t, m, "ALTER TABLE team_triggers RENAME TO unavailable_team_triggers")
	failedTriggerRead := fiveHTTP(t, mux, "GET", triggerURL, nil, 500)
	if failedTriggerRead["triggers"] != nil {
		t.Fatalf("failed trigger query returned a partial projection: %v", failedTriggerRead)
	}
	i95ChatExec(t, m, "ALTER TABLE unavailable_team_triggers RENAME TO team_triggers")
	triggers := i95ChatItems(t, fiveHTTP(t, mux, "GET", triggerURL, nil, 200)["triggers"], 1)
	triggerRow := sol30Object(t, triggers[0])
	triggerCreatedAt, ok := triggerRow["createdAt"].(float64)
	if !ok || triggerRow["id"] != triggerID || triggerRow["status"] != "fired" {
		t.Fatalf("trigger projection differs from its committed state: %v", triggerRow)
	}
	i95ChatExec(t, m, "UPDATE team_triggers SET created_at='unreadable' WHERE id=?", triggerID)
	failedTriggers := fiveHTTP(t, mux, "GET", triggerURL, nil, 500)
	if failedTriggers["triggers"] != nil {
		t.Fatalf("undecodable trigger row returned partial content: %v", failedTriggers)
	}
	i95ChatExec(t, m, "UPDATE team_triggers SET created_at=? WHERE id=?", int64(triggerCreatedAt), triggerID)
	restoredTriggers := i95ChatItems(t, fiveHTTP(t, mux, "GET", triggerURL, nil, 200)["triggers"], 1)
	if stringArg(sol30Object(t, restoredTriggers[0]), "id") != triggerID || stringArg(sol30Object(t, restoredTriggers[0]), "status") != "fired" {
		t.Fatalf("trigger projection did not recover its committed status: %v", restoredTriggers[0])
	}
}
