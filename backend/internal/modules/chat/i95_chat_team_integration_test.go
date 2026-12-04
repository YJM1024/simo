package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	coreagent "simo/internal/core/agent"
	"simo/internal/core/eventlog"
	coresession "simo/internal/core/session"
	"simo/internal/platform/llm"
)

func i95ChatTeamMembersByRole(t *testing.T, items any, count int) map[string]map[string]any {
	t.Helper()
	members := make(map[string]map[string]any, count)
	for _, item := range i95ChatItems(t, items, count) {
		role := sol30Object(t, item)
		key := stringArg(role, "roleKey")
		if key == "" || members[key] != nil {
			t.Fatalf("team role is missing or repeated: %v", role)
		}
		members[key] = role
	}
	return members
}

type i95TeamAdmissionGate struct {
	coresession.Service
	target   string
	entered  chan struct{}
	released chan struct{}
	paused   atomic.Bool
}

func (g *i95TeamAdmissionGate) Get(ctx context.Context, id string) (coresession.Session, error) {
	snapshot, err := g.Service.Get(ctx, id)
	if err == nil && id == g.target && g.paused.CompareAndSwap(false, true) {
		close(g.entered)
		<-g.released
	}
	return snapshot, err
}

func TestIntegrationI95TeamDeliveryRechecksTargetAndClaimAtAdmission(t *testing.T) {
	m, mux := generationSite(t)
	lead := i95ChatSession(t, mux, "main", "Operations lead")
	team := i95ChatObjectAction(t, mux, "team.create", map[string]any{"sessionId": lead, "name": "Operations",
		"members": []any{map[string]any{"role": "owner", "name": "Owner"}, map[string]any{"role": "receiver", "name": "Receiver"}}})
	teamID := stringArg(sol30Object(t, team["team"]), "id")
	members := i95ChatTeamMembersByRole(t, team["members"], 2)
	target := stringArg(members["receiver"], "sessionId")
	admissionPort := m.sessions
	admin := admissionPort.(sessionActionAdmin)
	artifact, err := m.publishDelivery(t.Context(), lead, "summary.txt", "text/plain", strings.NewReader("Ready"), 5)
	if err != nil {
		t.Fatal(err)
	}
	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n接收已提交的报告。"}})
	t.Cleanup(m.wg.Wait)
	const action = "/api/actions/team.trigger.fire"
	register := func(key string) string {
		t.Helper()
		input := i95ChatObjectAction(t, mux, "team.trigger.create", map[string]any{"teamId": teamID, "fromMemberId": members["owner"]["id"],
			"toSessionId": target, "content": "Review the operations brief", "idempotencyKey": key})
		id := stringArg(input, "id")
		if id == "" {
			t.Fatal(input)
		}
		return id
	}
	handoff := func(id string) map[string]any {
		return map[string]any{"id": id, "artifactId": artifact.ID, "summary": "Read the recorded brief"}
	}
	start := func(args map[string]any) (<-chan *httptest.ResponseRecorder, func()) {
		t.Helper()
		gate := &i95TeamAdmissionGate{Service: admissionPort, target: target, entered: make(chan struct{}), released: make(chan struct{})}
		m.sessions = gate
		release := sync.OnceFunc(func() { close(gate.released) })
		t.Cleanup(release)
		payload := sol30JSON(t, args)
		ready := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			response := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), "POST", action, strings.NewReader(payload))
			req.RemoteAddr = "127.0.0.1:50000"
			mux.ServeHTTP(response, req)
			ready <- response
		}()
		awaitChatTest(t, gate.entered, "first request has read an eligible session and can be paused before admission")
		return ready, release
	}
	read := func(result <-chan *httptest.ResponseRecorder, status int) map[string]any {
		t.Helper()
		select {
		case response := <-result:
			if response.Code != status {
				t.Fatalf("first request status %d, expected %d: %s", response.Code, status, response.Body)
			}
			var data map[string]any
			if err := json.Unmarshal(response.Body.Bytes(), &data); err != nil {
				t.Fatal(err)
			}
			return data
		case <-time.After(3 * time.Second):
			t.Fatal("team delivery did not return after admission resumed")
			return nil
		}
	}
	id := register("target-updated-during-admission")
	args := handoff(id)
	first, proceed := start(args)
	if _, err := admin.Archive(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	proceed()
	sol30ErrorCode(t, read(first, 409), "TEAM_TRIGGER_TARGET_CHANGED")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, target)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_triggers WHERE id=? AND retry_count=0", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_deliverables WHERE team_id=?", 0, teamID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeTeamTriggerFired)
	if _, err := admin.Unarchive(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	departing, releaseDeparting := start(args)
	source := stringArg(members["owner"], "sessionId")
	if _, err := admin.Archive(t.Context(), source); err != nil {
		t.Fatal(err)
	}
	releaseDeparting()
	sol30ErrorCode(t, read(departing, 403), "TEAM_TRIGGER_MEMBER_DENIED")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_triggers WHERE id=? AND status='active' AND retry_count=0", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, target)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_deliverables WHERE team_id=?", 0, teamID)
	if _, err := admin.Unarchive(t.Context(), source); err != nil {
		t.Fatal(err)
	}
	// A different browser can record a valid refusal while admission is still
	// working from the earlier trigger state. The earlier request must refresh.
	stale, continueStale := start(args)
	if _, err := admin.Archive(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	i95ChatExec(t, m, `CREATE TRIGGER fixture_blocks_failed_team_attempt BEFORE UPDATE OF status ON team_triggers
		WHEN NEW.status='failed' BEGIN SELECT RAISE(ABORT, 'team refusal was not persisted'); END`)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", action, args, 500), "ACTION_INTERNAL")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_triggers WHERE id=? AND retry_count=0", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeTeamTriggerFailed)
	i95ChatExec(t, m, "DROP TRIGGER fixture_blocks_failed_team_attempt")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", action, args, 409), "TEAM_TRIGGER_FAILED")
	if _, err := admin.Unarchive(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	continueStale()
	sol30ErrorCode(t, read(stale, 409), "TEAM_TRIGGER_STATE_CHANGED")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_triggers WHERE id=? AND status='failed' AND retry_count=1", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_deliverables WHERE team_id=?", 0, teamID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 1, eventlog.TypeTeamTriggerFailed)
	// A second legitimate browser wins while the first request is before the writer.
	second, continueSecond := start(args)
	winner := i95ChatObjectAction(t, mux, "team.trigger.fire", args)
	if winner["id"] != id || winner["started"] != true || stringArg(winner, "deliverableId") == "" {
		t.Fatal(winner)
	}
	continueSecond()
	if replay := sol30Object(t, read(second, 200)["data"]); replay["id"] != id || replay["idempotent"] != true || replay["status"] != "fired" {
		t.Fatal(replay)
	}
	m.wg.Wait()
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 1, target)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_deliverables WHERE id=? AND team_id=? AND artifact_id=?", 1, winner["deliverableId"], teamID, artifact.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_triggers WHERE id=? AND status='fired' AND retry_count=2", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 1, eventlog.TypeTeamTriggerFired)
	if replay := i95ChatObjectAction(t, mux, "team.trigger.fire", args); replay["id"] != id || replay["idempotent"] != true {
		t.Fatal(replay)
	}
	exhausted := register("requires-operator-after-retry-limit")
	if _, err := admin.Archive(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		sol30ErrorCode(t, fiveHTTP(t, mux, "POST", action, handoff(exhausted), 409), "TEAM_TRIGGER_FAILED")
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_triggers WHERE id=? AND status='failed' AND retry_count=?", 1, exhausted, attempt)
	}
	if _, err := admin.Unarchive(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", action, handoff(exhausted), 409), "TEAM_TRIGGER_RETRIES_EXHAUSTED")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.triggerId')=?", 2, eventlog.TypeTeamTriggerFailed, exhausted)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_deliverables WHERE team_id=?", 1, teamID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 1, target)
}

func TestIntegrationI95TeamRosterReadFailsClosedAndRecoversAfterSQLiteRepair(t *testing.T) {
	m, mux := generationSite(t)
	lead := i95ChatSession(t, mux, "main", "Review team status")
	created := i95ChatObjectAction(t, mux, "team.create", map[string]any{
		"sessionId": lead, "name": "Quarterly review",
		"members": []any{map[string]any{"role": "reviewer", "name": "Evidence reviewer"}},
	})
	teamID := stringArg(sol30Object(t, created["team"]), "id")
	member := sol30Object(t, i95ChatItems(t, created["members"], 1)[0])
	memberID := stringArg(member, "id")
	if teamID == "" || memberID == "" {
		t.Fatalf("team create did not persist its roster: %v", created)
	}

	// The roster endpoint must not expose a cached/partial member list while its
	// SQLite source is unavailable, and should recover after storage is restored.
	i95ChatExec(t, m, "ALTER TABLE team_members RENAME TO unavailable_team_members")
	failed := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/members", nil, 500)
	if failed["ok"] != false || failed["code"] != "internal" {
		t.Fatalf("unavailable roster returned the wrong error: %v", failed)
	}
	if _, leaked := failed["members"]; leaked {
		t.Fatalf("unreadable roster returned partial members: %v", failed)
	}
	i95ChatExec(t, m, "ALTER TABLE unavailable_team_members RENAME TO team_members")
	read := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/members", nil, 200)
	if read["total"] != float64(1) || stringArg(sol30Object(t, i95ChatItems(t, read["members"], 1)[0]), "id") != memberID {
		t.Fatalf("restored roster did not return its committed member: %v", read)
	}

	// A row that cannot be decoded as its stored timestamp is also rejected as
	// one failed projection; repairing the value restores the same member.
	createdAt, ok := member["createdAt"].(float64)
	if !ok {
		t.Fatalf("fixture member has no durable creation time: %v", member)
	}
	i95ChatExec(t, m, "UPDATE team_members SET created_at='unreadable' WHERE id=?", memberID)
	failed = fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/members", nil, 500)
	if failed["ok"] != false || failed["code"] != "internal" {
		t.Fatalf("undecodable roster returned the wrong error: %v", failed)
	}
	if _, leaked := failed["members"]; leaked {
		t.Fatalf("undecodable roster row returned partial members: %v", failed)
	}
	i95ChatExec(t, m, "UPDATE team_members SET created_at=? WHERE id=?", int64(createdAt), memberID)
	read = fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/members", nil, 200)
	if read["total"] != float64(1) || stringArg(sol30Object(t, i95ChatItems(t, read["members"], 1)[0]), "id") != memberID {
		t.Fatalf("repaired roster did not return its committed member: %v", read)
	}
}

func TestIntegrationI95TeamTemplateInheritanceAndOwnerRoundTrip(t *testing.T) {
	m, mux := generationSite(t)
	lead := i95ChatSession(t, mux, "main", "Quality review lead")
	baseArgs := map[string]any{"sessionId": lead, "name": "Quality review", "roles": []any{
		map[string]any{"roleKey": "reviewer", "title": "Primary reviewer", "agentId": "researcher", "tools": []string{"read"},
			"inputs": []string{"statement"}, "outputs": []string{"review"}, "responsibilities": "Check references"},
		map[string]any{"roleKey": "writer", "title": "Evidence writer", "agentId": "builder"},
	}}
	base := i95ChatObjectAction(t, mux, "team.template.upsert", baseArgs)
	baseID := stringArg(base, "id")
	baseRoles := i95ChatTeamMembersByRole(t, base["roles"], 2)
	if baseID == "" || base["version"] != float64(1) || baseRoles["reviewer"]["responsibilities"] != "Check references" ||
		!reflect.DeepEqual(baseRoles["reviewer"]["tools"], []any{"read"}) || !reflect.DeepEqual(baseRoles["reviewer"]["outputs"], []any{"review"}) {
		t.Fatal(base)
	}

	childArgs := map[string]any{"sessionId": lead, "name": "North region quality review", "inheritsFrom": baseID, "roles": []any{
		map[string]any{"roleKey": "reviewer", "title": "North reviewer", "agentId": "researcher"},
		map[string]any{"roleKey": "analyst", "title": "Independent analyst", "roleType": "template", "personaOverride": "Compare figures"},
	}}
	child := i95ChatObjectAction(t, mux, "team.template.upsert", childArgs)
	childID := stringArg(child, "id")
	childRoles := i95ChatTeamMembersByRole(t, child["roles"], 3)
	if childID == "" || childRoles["reviewer"]["title"] != "North reviewer" || childRoles["writer"]["inheritedFrom"] != baseID ||
		childRoles["analyst"]["personaOverride"] != "Compare figures" {
		t.Fatal(child)
	}

	reused := i95ChatObjectAction(t, mux, "team.create", map[string]any{"sessionId": lead, "templateId": childID})
	team := sol30Object(t, reused["team"])
	teamID := stringArg(team, "id")
	members := i95ChatTeamMembersByRole(t, reused["members"], 3)
	if teamID == "" || team["leadSessionId"] != lead || team["name"] != childArgs["name"] ||
		members["writer"]["name"] != "Evidence writer" || !strings.HasPrefix(stringArg(members["analyst"], "agentId"), "agent:analyst-") {
		t.Fatal(reused)
	}
	reviewer := stringArg(members["reviewer"], "sessionId")

	// Historical template instances could persist a scoped team role while the
	// child session kept the user's explicit default owner. Reading/reloading
	// that row must preserve both values until the user changes the owner.
	analyst := stringArg(members["analyst"], "sessionId")
	analystRole := stringArg(members["analyst"], "agentId")
	if analyst == "" || !strings.HasPrefix(analystRole, "agent:analyst-") {
		t.Fatalf("dynamic template member fixture is incomplete: %+v", members["analyst"])
	}
	otherLead := i95ChatSession(t, mux, "main", "Unrelated template team")
	otherTeam := i95ChatObjectAction(t, mux, "team.create", map[string]any{"sessionId": otherLead, "templateId": childID})
	otherMembers := i95ChatTeamMembersByRole(t, otherTeam["members"], 3)
	otherAnalyst := stringArg(otherMembers["analyst"], "sessionId")
	otherRole := stringArg(otherMembers["analyst"], "agentId")
	i95ChatExec(t, m, "UPDATE sessions SET owner_agent_id='simo' WHERE id=?", analyst)
	legacyOwner := fiveHTTP(t, mux, "GET", "/api/sessions/"+analyst+"/owner", nil, 200)
	legacyMembers := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/members", nil, 200)
	if legacyOwner["ownerAgentId"] != "simo" ||
		i95ChatTeamMembersByRole(t, legacyMembers["members"], 3)["analyst"]["agentId"] != analystRole {
		t.Fatalf("legacy owner/member mismatch was rewritten during read: owner=%v members=%v", legacyOwner, legacyMembers)
	}
	fiveHTTP(t, mux, "PUT", "/api/sessions/"+analyst+"/owner", map[string]any{"agentId": analystRole}, 200)
	repairedOwner := fiveHTTP(t, mux, "GET", "/api/sessions/"+analyst+"/owner", nil, 200)
	repairedMembers := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/members", nil, 200)
	if repairedOwner["ownerAgentId"] != analystRole ||
		i95ChatTeamMembersByRole(t, repairedMembers["members"], 3)["analyst"]["agentId"] != analystRole {
		t.Fatalf("explicit owner repair did not restore agreement: owner=%v members=%v", repairedOwner, repairedMembers)
	}
	otherOwner := fiveHTTP(t, mux, "GET", "/api/sessions/"+otherAnalyst+"/owner", nil, 200)
	if otherOwner["ownerAgentId"] != otherRole || otherRole == analystRole {
		t.Fatalf("repair changed the unrelated team owner: first=%s other=%v want=%s", analystRole, otherOwner, otherRole)
	}
	var stored string
	if err := m.store.QueryRow(t.Context(), "SELECT owner_agent_id FROM sessions WHERE id=?", otherAnalyst).Scan(&stored); err != nil || stored != otherRole {
		t.Fatalf("unrelated team's durable owner changed: owner=%q err=%v", stored, err)
	}
	direct := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID, nil, 200)
	meta := sol30Object(t, direct["team"])
	if meta["templateId"] != childID || meta["templateVersion"] != float64(1) ||
		sol30Object(t, direct["template"])["inheritsFrom"] != baseID {
		t.Fatal(direct)
	}
	view := fiveHTTP(t, mux, "GET", "/api/sessions/"+reviewer+"/team", nil, 200)
	if sol30Object(t, view["team"])["id"] != teamID || len(i95ChatItems(t, view["members"], 3)) != 3 {
		t.Fatal(view)
	}
	viaAction := i95ChatObjectAction(t, mux, "team.get", map[string]any{"sessionId": lead})
	if sol30Object(t, viaAction["team"])["id"] != teamID {
		t.Fatal(viaAction)
	}
	fiveHTTP(t, mux, "GET", "/api/teams/nonexistent-team", nil, 404)
	if absent := fiveHTTP(t, mux, "GET", "/api/sessions/main/team", nil, 200); absent["team"] != nil {
		t.Fatal(absent)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_member_roles WHERE team_id=? AND template_id=?", 3, teamID, childID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", 3, lead)
	// Some imported member sessions have no editable title. Their configured agent still has a display name.
	i95ChatExec(t, m, "UPDATE sessions SET title='' WHERE id=?", reviewer)
	agent, found := coreagent.Find("researcher")
	if !found || agent.Name == "" {
		t.Fatal("catalog has no researcher display name")
	}
	legacy := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/members", nil, 200)
	if shown := i95ChatTeamMembersByRole(t, legacy["members"], 3)["reviewer"]; shown["name"] != agent.Name || shown["sessionId"] != reviewer {
		t.Fatal(shown)
	}
	i95ChatObjectAction(t, mux, "session.rename", map[string]any{"id": reviewer, "title": "North reviewer"})

	i95ChatObjectAction(t, mux, "team.owner.set", map[string]any{"teamId": teamID, "sessionId": reviewer, "agentId": "agent:builder"})
	owner := i95ChatObjectAction(t, mux, "session.owner.get", map[string]any{"id": reviewer})
	currentMembers := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/members", nil, 200)
	if owner["ownerAgentId"] != "builder" || i95ChatTeamMembersByRole(t, currentMembers["members"], 3)["reviewer"]["agentId"] != "agent:builder" {
		t.Fatalf("owner update did not agree with session and team projections: %v %v", owner, currentMembers)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?", 1, eventlog.TypeTeamOwnerChanged, reviewer)
	for _, tc := range []struct {
		args   map[string]any
		reason string
	}{
		{map[string]any{"teamId": teamID, "sessionId": lead, "agentId": "builder"}, "成员不存在"},
		{map[string]any{"teamId": teamID, "sessionId": reviewer, "agentId": "retired-agent"}, "未知 agentId"},
	} {
		res := fiveHTTP(t, mux, "POST", "/api/actions/team.owner.set", tc.args, 500)
		if !strings.Contains(stringArg(sol30ErrorCode(t, res, "ACTION_INTERNAL"), "message"), tc.reason) {
			t.Fatal(res)
		}
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_members WHERE session_id=? AND agent_id='agent:builder'", 1, reviewer)

	baseArgs["templateId"] = baseID
	baseArgs["name"] = "Invalid rewrite"
	baseArgs["roles"] = []any{map[string]any{"roleKey": "reviewer"}, map[string]any{"roleKey": "reviewer"}}
	fiveHTTP(t, mux, "POST", "/api/actions/team.template.upsert", baseArgs, 500)
	after := i95ChatObjectAction(t, mux, "team.template.get", map[string]any{"id": baseID})
	if after["name"] != "Quality review" || after["version"] != float64(1) ||
		i95ChatTeamMembersByRole(t, after["roles"], 2)["writer"]["title"] != "Evidence writer" {
		t.Fatalf("failed template rewrite partially committed: %v", after)
	}
	for _, invalid := range []struct{ parent, reason string }{{"retired-template", "父模板不存在"}, {childID, "模板继承环"}} {
		res := fiveHTTP(t, mux, "POST", "/api/actions/team.template.upsert", map[string]any{"templateId": childID, "inheritsFrom": invalid.parent}, 500)
		if !strings.Contains(stringArg(sol30ErrorCode(t, res, "ACTION_INTERNAL"), "message"), invalid.reason) {
			t.Fatal(res)
		}
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_templates WHERE id=? AND inherits_from=? AND version=1", 1, childID, baseID)
	baseArgs["name"] = "Quality review, second edition"
	baseArgs["roles"] = []any{
		map[string]any{"roleKey": "reviewer", "title": "Primary reviewer", "agentId": "researcher"},
		map[string]any{"roleKey": "writer", "title": "Senior evidence writer", "agentId": "builder"},
	}
	current := i95ChatObjectAction(t, mux, "team.template.upsert", baseArgs)
	if current["id"] != baseID || current["version"] != float64(2) || i95ChatTeamMembersByRole(t, current["roles"], 2)["writer"]["title"] != "Senior evidence writer" {
		t.Fatal(current)
	}
	old := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/members", nil, 200)
	if i95ChatTeamMembersByRole(t, old["members"], 3)["writer"]["name"] != "Evidence writer" {
		t.Fatal(old)
	}
	newLead := i95ChatSession(t, mux, "main", "Second release lead")
	latest := i95ChatObjectAction(t, mux, "team.create", map[string]any{"sessionId": newLead, "templateId": childID})
	newRoles := i95ChatTeamMembersByRole(t, latest["members"], 3)
	if newRoles["writer"]["name"] != "Senior evidence writer" || newRoles["reviewer"]["name"] != "North reviewer" ||
		newRoles["writer"]["sessionId"] == members["writer"]["sessionId"] {
		t.Fatal(latest)
	}
	thirdLead := i95ChatSession(t, mux, "main", "Review template unavailable")
	i95ChatExec(t, m, "ALTER TABLE team_templates RENAME TO temporarily_unavailable_templates")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/team.create", map[string]any{"sessionId": thirdLead, "templateId": childID}, 500), "ACTION_INTERNAL")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/team.template.upsert", baseArgs, 500), "ACTION_INTERNAL")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM teams WHERE lead_session_id=?", 0, thirdLead)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", 0, thirdLead)
	i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_templates RENAME TO team_templates")
	if restored := i95ChatObjectAction(t, mux, "team.template.get", map[string]any{"id": baseID}); restored["version"] != float64(2) || restored["id"] != baseID {
		t.Fatal(restored)
	}
	i95ChatExec(t, m, `CREATE TRIGGER fixture_rejects_instance_save BEFORE INSERT ON teams
		BEGIN SELECT RAISE(ABORT, 'team blueprint instance cannot commit'); END`)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/team.create", map[string]any{"sessionId": thirdLead, "templateId": childID}, 500), "ACTION_INTERNAL")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", 0, thirdLead)
	i95ChatExec(t, m, "DROP TRIGGER fixture_rejects_instance_save")
	recovered := i95ChatObjectAction(t, mux, "team.create", map[string]any{"sessionId": thirdLead, "templateId": childID})
	if sol30Object(t, recovered["team"])["leadSessionId"] != thirdLead || i95ChatTeamMembersByRole(t, recovered["members"], 3)["writer"]["name"] != "Senior evidence writer" {
		t.Fatal(recovered)
	}
}

func TestIntegrationI95TeamReadAndCreationFailuresPreserveTeamAndMessageState(t *testing.T) {
	m, mux := generationSite(t)
	lead := i95ChatSession(t, mux, "main", "Working group lead")
	const create = "/api/actions/team.create"
	input := map[string]any{"sessionId": lead, "members": []any{
		map[string]any{"role": "reviewer", "agentId": "reviewer"},
		map[string]any{"role": "writer", "name": "Writer", "agentId": "builder"},
	}}
	i95ChatExec(t, m, `CREATE TRIGGER fixture_rejects_team_create BEFORE INSERT ON teams
		BEGIN SELECT RAISE(ABORT, 'team cannot commit'); END`)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", create, input, 500), "ACTION_INTERNAL")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM teams WHERE lead_session_id=?", 0, lead)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", 0, lead)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeTeamCreated)
	i95ChatExec(t, m, "DROP TRIGGER fixture_rejects_team_create")
	created := i95ChatObjectAction(t, mux, "team.create", input)
	team := sol30Object(t, created["team"])
	id := stringArg(team, "id")
	members := i95ChatTeamMembersByRole(t, created["members"], 2)
	if id == "" || team["name"] != "团队" || members["reviewer"]["name"] != "成员" {
		t.Fatal(created)
	}
	for role, owner := range map[string]string{"reviewer": "reviewer", "writer": "builder"} {
		if got := i95ChatOwnerAgent(t, m, stringArg(members[role], "sessionId")); got != owner || members[role]["agentId"] != "agent:"+owner {
			t.Fatalf("ordinary team role %s owner=%q does not match projected identity %v", role, got, members[role])
		}
	}
	leadView := "/api/sessions/" + lead + "/team"
	i95ChatExec(t, m, "ALTER TABLE teams RENAME TO temporarily_unavailable_team_table")
	fiveHTTP(t, mux, "GET", leadView, nil, 500)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/team.get", map[string]any{"sessionId": lead}, 500), "ACTION_INTERNAL")
	i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_team_table RENAME TO teams")
	readback := fiveHTTP(t, mux, "GET", leadView, nil, 200)
	if sol30Object(t, readback["team"])["id"] != id || !reflect.DeepEqual(readback["members"], created["members"]) {
		t.Fatal(readback)
	}
	source, target := stringArg(members["writer"], "sessionId"), stringArg(members["reviewer"], "sessionId")
	const deliveryAction = "/api/actions/team.message.send"
	args := map[string]any{"teamId": id, "fromSessionId": source, "toSessionId": target, "content": "Complete review records", "idempotencyKey": "review-ended"}
	for _, invalid := range []map[string]any{
		{"teamId": id, "fromSessionId": source, "toSessionId": target, "content": " "},
		{"teamId": id, "fromSessionId": source, "toSessionId": lead, "content": "Outside team roles"},
	} {
		res := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), "POST", deliveryAction, strings.NewReader(sol30JSON(t, invalid)))
		req.RemoteAddr = "127.0.0.1:50000"
		mux.ServeHTTP(res, req)
		if res.Code < 400 {
			t.Fatalf("team message validation unexpectedly accepted %v: %s", invalid, res.Body)
		}
	}
	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_team_delivery BEFORE INSERT ON team_messages
		BEGIN SELECT RAISE(ABORT, 'team message cannot commit'); END`)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", deliveryAction, args, 500), "ACTION_INTERNAL")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_messages WHERE team_id=?", 0, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeTeamMessageDelivered)
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_team_delivery")
	sent := i95ChatObjectAction(t, mux, "team.message.send", args)
	list := "/api/teams/" + id + "/messages?sessionId=" + lead
	i95ChatExec(t, m, "ALTER TABLE team_messages RENAME TO temporarily_unavailable_team_messages")
	if response := fiveHTTP(t, mux, "GET", list, nil, 500); response["messages"] != nil {
		t.Fatal(response)
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/team.messages", map[string]any{"id": id, "sessionId": lead}, 500), "ACTION_INTERNAL")
	i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_team_messages RENAME TO team_messages")
	items := i95ChatItems(t, fiveHTTP(t, mux, "GET", list, nil, 200)["messages"], 1)
	if msg := sol30Object(t, items[0]); msg["id"] != sent["id"] || msg["toSessionId"] != target || sol30Object(t, msg["payload"])["content"] != args["content"] {
		t.Fatal(msg)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 1, eventlog.TypeTeamMessageDelivered)
}

func TestIntegrationI95TeamDeliveryArchiveRefusalRecoveryAndPublicReadbacks(t *testing.T) {
	m, mux := generationSite(t)
	lead := i95ChatSession(t, mux, "main", "Evidence lead")
	other := i95ChatSession(t, mux, "main", "Separate team lead")
	create := func(session, name string) (string, map[string]map[string]any) {
		t.Helper()
		value := i95ChatObjectAction(t, mux, "team.create", map[string]any{"sessionId": session, "name": name, "members": []any{
			map[string]any{"name": "Writer", "role": "writer", "agentId": "builder"},
			map[string]any{"name": "Reviewer", "role": "reviewer", "agentId": "researcher"},
		}})
		return stringArg(sol30Object(t, value["team"]), "id"), i95ChatTeamMembersByRole(t, value["members"], 2)
	}
	teamID, members := create(lead, "Evidence reviewers")
	_, unrelated := create(other, "Independent review")
	source, target := stringArg(members["writer"], "sessionId"), stringArg(members["reviewer"], "sessionId")
	external := stringArg(unrelated["reviewer"], "sessionId")
	const register = "/api/actions/team.trigger.create"
	const fire = "/api/actions/team.trigger.fire"
	args := map[string]any{"teamId": teamID, "fromMemberId": members["writer"]["id"], "toSessionId": target,
		"content": "Review the supplied evidence", "idempotencyKey": "evidence-once"}
	bad := deepCopyMap(args)
	bad["toSessionId"] = external
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", register, bad, 403), "TEAM_TRIGGER_MEMBER_DENIED")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_triggers WHERE team_id=?", 0, teamID)
	setArchive := func(name, session string) {
		t.Helper()
		i95ChatObjectAction(t, mux, "session."+name, map[string]any{"id": session})
	}
	setArchive("archive", target)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", register, args, 409), "TEAM_TRIGGER_TARGET_ARCHIVED")
	setArchive("unarchive", target)
	i95ChatExec(t, m, `CREATE TRIGGER fixture_rejects_trigger_registration BEFORE INSERT ON team_triggers
		BEGIN SELECT RAISE(ABORT, 'trigger registration could not commit'); END`)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", register, args, 500), "ACTION_INTERNAL")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_triggers WHERE team_id=?", 0, teamID)
	i95ChatExec(t, m, "DROP TRIGGER fixture_rejects_trigger_registration")
	registered := i95ChatObjectAction(t, mux, "team.trigger.create", args)
	id := stringArg(registered, "id")
	if again := i95ChatObjectAction(t, mux, "team.trigger.create", args); again["id"] != id || id == "" {
		t.Fatal(again)
	}
	conflict := deepCopyMap(args)
	conflict["content"] = "Different work with the same registration key"
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", register, conflict, 409), "TEAM_TRIGGER_REQUEST_CONFLICT")

	artifact, err := m.publishDelivery(t.Context(), lead, "review.txt", "text/plain", strings.NewReader("Review evidence"), 15)
	if err != nil {
		t.Fatal(err)
	}
	request := map[string]any{"id": id, "artifactId": artifact.ID, "summary": "Sign-off on release evidence"}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", fire, map[string]any{"id": "retired-trigger", "artifactId": artifact.ID}, 404), "TEAM_TRIGGER_NOT_FOUND")
	i95ChatExec(t, m, "ALTER TABLE team_triggers RENAME TO temporarily_unavailable_trigger_settings")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", fire, request, 500), "ACTION_INTERNAL")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, target)
	i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_trigger_settings RENAME TO team_triggers")
	setArchive("archive", source)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", fire, request, 403), "TEAM_TRIGGER_MEMBER_DENIED")
	setArchive("unarchive", source)
	setArchive("archive", target)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", fire, request, 409), "TEAM_TRIGGER_FAILED")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_deliverables WHERE team_id=?", 0, teamID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, target)
	triggers := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/triggers", nil, 200)
	trigger := sol30Object(t, i95ChatItems(t, triggers["triggers"], 1)[0])
	if trigger["id"] != id || trigger["status"] != "failed" || trigger["retryCount"] != float64(1) {
		t.Fatal(trigger)
	}

	// A storage refusal after claim must retain the retry slot for recovery.
	setArchive("unarchive", target)
	if err := m.store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `CREATE TRIGGER refuse_reference BEFORE INSERT ON team_deliverables
			BEGIN SELECT RAISE(ABORT, 'fixture refused reference'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", fire, request, 500), "ACTION_INTERNAL")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_triggers WHERE id=? AND status='failed' AND retry_count=1", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeTeamDeliverableReady)
	if err := m.store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), "DROP TRIGGER refuse_reference")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	m.provider = loopProvider{func(_ context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
		last := req.Messages[len(req.Messages)-1].Content
		if last != "团队触发：Sign-off on release evidence" {
			t.Errorf("target turn was routed the wrong evidence: %q", last)
		}
		return loopStream(loopDelta("已签核证据。")), nil
	}}
	receipt := i95ChatObjectAction(t, mux, "team.trigger.fire", request)
	m.wg.Wait()
	receiptID := stringArg(receipt, "deliverableId")
	if receiptID == "" || receipt["started"] != true {
		t.Fatal(receipt)
	}
	deliverables := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/deliverables", nil, 200)
	item := sol30Object(t, i95ChatItems(t, deliverables["deliverables"], 1)[0])
	if item["id"] != receiptID || item["artifactId"] != artifact.ID || item["summary"] != request["summary"] {
		t.Fatal(item)
	}
	i95ChatItems(t, i95ChatAction(t, mux, "team.triggers", map[string]any{"id": teamID}), 1)
	i95ChatItems(t, i95ChatAction(t, mux, "team.deliverables", map[string]any{"id": teamID}), 1)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='agent' AND text='已签核证据。'", 1, target)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='user'", 0, target)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND text='已签核证据。'", 0, external)

	msgArgs := map[string]any{"teamId": teamID, "fromSessionId": source, "toSessionId": target, "content": "Complete", "idempotencyKey": "status-update"}
	i95ChatExec(t, m, `CREATE TRIGGER refuse_team_journal_fixture BEFORE INSERT ON events
		WHEN NEW.type='team.message.delivered' BEGIN SELECT RAISE(ABORT, 'delivery event could not commit'); END`)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/team.message.send", msgArgs, 500), "ACTION_INTERNAL")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_messages WHERE team_id=?", 0, teamID)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.teamId')=?`, 0, eventlog.TypeTeamMessageDelivered, teamID)
	i95ChatExec(t, m, "DROP TRIGGER refuse_team_journal_fixture")
	msg := i95ChatObjectAction(t, mux, "team.message.send", msgArgs)
	if retry := i95ChatObjectAction(t, mux, "team.message.send", msgArgs); retry["id"] != msg["id"] || retry["createdAt"] != msg["createdAt"] {
		t.Fatal(msg, retry)
	}
	view := i95ChatItems(t, i95ChatAction(t, mux, "team.messages", map[string]any{"id": teamID, "sessionId": lead}), 1)
	row := sol30Object(t, view[0])
	if row["id"] != msg["id"] || sol30Object(t, row["payload"])["content"] != "Complete" || row["toSessionId"] != target {
		t.Fatal(row)
	}
	msgArgs["content"] = "Another statement"
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/team.message.send", msgArgs, 409), "TEAM_MESSAGE_REQUEST_CONFLICT")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_messages WHERE team_id=?", 1, teamID)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.messageId')=?`, 1, eventlog.TypeTeamMessageDelivered, msg["id"])
}
