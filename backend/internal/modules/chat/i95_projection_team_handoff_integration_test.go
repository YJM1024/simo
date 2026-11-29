package chat

import (
	"net/http"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionTeamHandoffRecoversAfterRecipientCannotAcceptItsSummary(t *testing.T) {
	m, mux := generationSite(t)
	lead := i95ChatSession(t, mux, "main", "核对交付团队")
	team := i95ChatObjectAction(t, mux, "team.create", map[string]any{"sessionId": lead, "name": "交付复核", "members": []any{
		map[string]any{"role": "producer", "name": "提交人"}, map[string]any{"role": "reviewer", "name": "复核人"},
		map[string]any{"role": "observer", "name": "观察人"},
	}})
	teamID := stringArg(sol30Object(t, team["team"]), "id")
	members := i95ChatTeamMembersByRole(t, team["members"], 3)
	receiver := stringArg(members["reviewer"], "sessionId")
	observer := stringArg(members["observer"], "sessionId")
	if teamID == "" || receiver == "" || observer == "" || receiver == observer {
		t.Fatalf("real team creation did not produce distinct members: %v", team)
	}
	const content = "原始交付资料已完成。"
	const reply = "收到移交资料，可以开始复核。"
	artifact, err := m.publishDelivery(t.Context(), lead, "review-note.txt", "text/plain", strings.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n" + reply}})
	m.provider = model
	t.Cleanup(m.wg.Wait)
	const triggerPath = "/api/actions/team.trigger.fire"
	trigger := i95ChatObjectAction(t, mux, "team.trigger.create", map[string]any{
		"teamId": teamID, "fromMemberId": members["producer"]["id"], "toSessionId": receiver, "content": "准备好后进行复核", "idempotencyKey": "approved-review-note",
	})
	id := stringArg(trigger, "id")
	if id == "" {
		t.Fatalf("notification trigger has no persistent identity: %v", trigger)
	}
	request := map[string]any{"id": id, "artifactId": artifact.ID, "summary": strings.Repeat("复", maxMessageRunes)}
	// An older client may be operating with a stale claim. A zero-row update
	// must leave the real trigger available for a new request.
	i95ChatExec(t, m, `CREATE TRIGGER stale_refusal_claim BEFORE UPDATE OF status ON team_triggers
		WHEN NEW.status='failed' BEGIN SELECT RAISE(IGNORE); END`)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", triggerPath, request, http.StatusConflict), "TEAM_TRIGGER_STATE_CHANGED")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_triggers WHERE id=? AND status='active' AND retry_count=0", 1, id)
	i95ChatExec(t, m, "DROP TRIGGER stale_refusal_claim")
	failure := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", triggerPath, request, http.StatusConflict), "TEAM_TRIGGER_FAILED")
	if !strings.Contains(stringArg(failure, "message"), "消息过长") {
		t.Fatalf("recipient refusal hid the correction needed to retry: %v", failure)
	}
	triggers := "/api/teams/" + teamID + "/triggers"
	failed := sol30Object(t, i95ChatItems(t, fiveHTTP(t, mux, "GET", triggers, nil, http.StatusOK)["triggers"], 1)[0])
	if failed["id"] != id || failed["status"] != "failed" || failed["retryCount"] != float64(1) || len(model.Requests()) != 0 {
		t.Fatalf("invalid summary consumed a turn or lost its retry state: %v", failed)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM team_deliverables WHERE team_id=?", 0, teamID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id IN (?,?)", 0, receiver, observer)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.triggerId')=?", 1, eventlog.TypeTeamTriggerFailed, id)

	request["summary"] = "请复核这个已保存的记录。"
	fired := i95ChatObjectAction(t, mux, "team.trigger.fire", request)
	m.wg.Wait()
	deliverable := sol30Object(t, i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/deliverables", nil, http.StatusOK)["deliverables"], 1)[0])
	if fired["status"] != "fired" || fired["started"] != true || deliverable["id"] != fired["deliverableId"] ||
		deliverable["artifactId"] != artifact.ID || deliverable["summary"] != request["summary"] || len(model.Requests()) != 1 {
		t.Fatalf("shortened retry did not deliver the existing file exactly once: %v %v", fired, deliverable)
	}
	seen := i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+receiver, nil, http.StatusOK)["messages"], 1)
	if message := sol30Object(t, seen[0]); message["role"] != RoleAgent || message["text"] != reply || message["status"] != StatusDone {
		t.Fatalf("reviewer's conversation did not receive the committed handoff: %v", message)
	}
	if repeat := i95ChatObjectAction(t, mux, "team.trigger.fire", request); repeat["id"] != id || repeat["idempotent"] != true {
		t.Fatalf("replayed handoff did not preserve its original identity: %v", repeat)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 1, receiver)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, observer)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.triggerId')=?", 1, eventlog.TypeTeamTriggerFired, id)
	if download := generationHTTP(t, mux, "/api/artifacts/"+artifact.ID+"/content?download=1"); download.Body.String() != content {
		t.Fatalf("republishing the handoff changed the original file: %q", download.Body.String())
	}
}
