package chat

import (
	"net/http"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionTeamBlueprintRestoresInheritedRolesForItsRealMembers(t *testing.T) {
	m, mux := generationSite(t)
	lead := i95ChatSession(t, mux, "main", "新区域的团队蓝本")
	createVersion := func(name, parent, role, title string) string {
		t.Helper()
		template := i95ChatObjectAction(t, mux, "team.template.upsert", map[string]any{"sessionId": lead, "name": name, "inheritsFrom": parent,
			"roles": []any{map[string]any{"roleKey": role, "title": title, "roleType": "generic", "agentId": "researcher"}},
		})
		id := stringArg(template, "id")
		if id == "" || template["version"] != float64(1) {
			t.Fatalf("missing initial template identity: %v", template)
		}
		return id
	}
	contract := createVersion("集团工作范围", "", "author", "集团经办人")
	division := createVersion("事业部工作范围", contract, "reviewer", "事业部审核人")
	region := createVersion("区域工作范围", division, "dispatcher", "区域联系人")
	local := createVersion("本地团队蓝本", region, "specialist", "本地执行人")
	get := func(id string) map[string]any {
		t.Helper()
		return i95ChatObjectAction(t, mux, "team.template.get", map[string]any{"id": id})
	}
	if inherited := i95ChatTeamMembersByRole(t, get(local)["roles"], 4); inherited["author"]["title"] != "集团经办人" || inherited["specialist"]["title"] != "本地执行人" {
		t.Fatalf("published multi-level template lost role data: %v", inherited)
	}
	// One record is missing from the imported catalogue. Its separately owned
	// descendant descriptor and authored role should still be readable.
	i95ChatExec(t, m, "ALTER TABLE team_templates RENAME TO archived_team_templates")
	i95ChatExec(t, m, `CREATE VIEW team_templates AS SELECT * FROM archived_team_templates WHERE id <> '`+contract+`'`)
	fiveHTTP(t, mux, "POST", "/api/actions/team.template.get", map[string]any{"id": contract}, http.StatusInternalServerError)
	retained := get(local)
	if retained["id"] != local || retained["version"] != float64(1) || retained["name"] != "本地团队蓝本" || retained["inheritanceIncomplete"] != true {
		t.Fatalf("missing ancestor corrupted the original authored descriptor: %v", retained)
	}
	var hasOwn bool
	for _, raw := range retained["roles"].([]any) {
		role := sol30Object(t, raw)
		hasOwn = hasOwn || (role["roleKey"] == "specialist" && role["title"] == "本地执行人")
	}
	if !hasOwn {
		t.Fatalf("valid local role disappeared when a different descriptor was missing: %v", retained)
	}
	blockedLead := i95ChatSession(t, mux, "main", "Retry after recovering parent")
	blocked := fiveHTTP(t, mux, "POST", "/api/actions/team.create", map[string]any{"sessionId": blockedLead, "templateId": local}, http.StatusConflict)
	sol30ErrorCode(t, blocked, "TEAM_TEMPLATE_INCOMPLETE")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM teams WHERE lead_session_id=?", 0, blockedLead)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", 0, blockedLead)
	i95ChatExec(t, m, "DROP VIEW team_templates")
	i95ChatExec(t, m, "ALTER TABLE archived_team_templates RENAME TO team_templates")
	if refreshed := get(local); refreshed["version"] != float64(1) || len(refreshed["roles"].([]any)) != 4 || refreshed["inheritanceIncomplete"] != false {
		t.Fatalf("recovering the real ancestor failed to restore the same published roles: %v", refreshed)
	}
	created := i95ChatObjectAction(t, mux, "team.create", map[string]any{"sessionId": lead, "templateId": local})
	teamID := stringArg(sol30Object(t, created["team"]), "id")
	members := i95ChatTeamMembersByRole(t, created["members"], 4)
	if teamID == "" || members["author"]["name"] != "集团经办人" || members["reviewer"]["name"] != "事业部审核人" ||
		members["dispatcher"]["name"] != "区域联系人" || members["specialist"]["name"] != "本地执行人" {
		t.Fatalf("actual team did not realize all recovered role responsibilities: %v", created)
	}
	for _, member := range members {
		view := fiveHTTP(t, mux, "GET", "/api/sessions/"+stringArg(member, "sessionId")+"/team", nil, http.StatusOK)
		if sol30Object(t, view["team"])["id"] != teamID {
			t.Fatalf("member cannot reload the same saved team: %v", view)
		}
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_member_roles WHERE team_id=? AND template_id=?", 4, teamID, local)
}

func TestIntegrationI95ProjectionOfflineTeamCreationReportsStorageFailureAndRecovers(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	site.chat.mockMode = true
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.sessions.Register(mux)
	submit := func() Message {
		t.Helper()
		fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": site.work, "text": "mock:team"}, http.StatusAccepted)
		return loopLast(t, site, site.work)
	}
	i95ChatExec(t, site.chat, `CREATE TRIGGER cannot_create_offline_team BEFORE INSERT ON teams
		BEGIN SELECT RAISE(ABORT,'team store unavailable'); END`)
	if reply := submit(); reply.Status != StatusDone || !strings.Contains(reply.Text, "团队创建失败") {
		t.Fatalf("the conversation did not explain why the offline team is unavailable: %+v", reply)
	}
	view := "/api/sessions/" + site.work + "/team"
	if empty := fiveHTTP(t, mux, "GET", view, nil, http.StatusOK); empty["team"] != nil || len(empty["members"].([]any)) != 0 {
		t.Fatalf("failed team creation published a partial team: %v", empty)
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", 0, site.work)
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeTeamCreated)
	i95ChatExec(t, site.chat, "DROP TRIGGER cannot_create_offline_team")
	if reply := submit(); reply.Status != StatusDone || !strings.Contains(reply.Text, "已创建演示团队并路由内部消息") {
		t.Fatalf("the repaired offline team creation did not report its actual delivery: %+v", reply)
	}
	ready := fiveHTTP(t, mux, "GET", view, nil, http.StatusOK)
	team := sol30Object(t, ready["team"])
	teamID := stringArg(team, "id")
	members := i95ChatTeamMembersByRole(t, ready["members"], 2)
	if teamID == "" || team["leadSessionId"] != site.work || members["researcher"]["name"] != "研究员" || members["builder"]["name"] != "工程师" {
		t.Fatalf("recovery advertised team members without their actual stored identities: %v", ready)
	}
	thread := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/messages?sessionId="+site.work, nil, http.StatusOK)
	receipt := sol30Object(t, i95ChatItems(t, thread["messages"], 1)[0])
	if receipt["status"] != "delivered" || sol30Object(t, receipt["payload"])["content"] != "请确认交付物标准。" {
		t.Fatalf("the repaired team did not deliver its official member message: %v", receipt)
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM teams WHERE lead_session_id=?", 1, site.work)
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.teamId')=?", 1, eventlog.TypeTeamMessageDelivered, teamID)
}
