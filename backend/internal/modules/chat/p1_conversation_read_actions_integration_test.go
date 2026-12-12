package chat

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"simo/internal/platform/llm"
)

func TestIntegrationP1CardReadActionsReturnPublishedVersionsOnlyWithinTheirSession(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "公开报价卡片")
	other := i95ChatSession(t, mux, "main", "其他会话")
	cardID, messageID := i95ChatActionCard(t, mux, owner, fiveCardSchema("session.rename"))
	path := "/api/cards/" + cardID
	edit := map[string]any{"baseVersion": 1, "fallbackText": "第二版报价", "reason": "修订正式报价"}
	fiveHTTP(t, mux, "PATCH", path, edit, http.StatusOK)

	for _, tc := range []struct{ action, suffix string }{{"ui.card.get", ""}, {"ui.card.versions", "/versions"}} {
		t.Run(tc.action, func(t *testing.T) {
			direct := fiveHTTP(t, mux, "GET", path+tc.suffix, nil, http.StatusOK)
			read := func(session, id string, status int) map[string]any {
				return fiveHTTP(t, mux, "POST", "/api/actions/"+tc.action, map[string]any{"sessionId": session, "id": id}, status)
			}
			own := sol30Object(t, read(owner, cardID, http.StatusOK)["data"])
			if !reflect.DeepEqual(own, direct) {
				t.Fatalf("different data from the published card: action=%v HTTP=%v", own, direct)
			}
			foreign := read(other, cardID, http.StatusNotFound)
			missing := read(owner, "missing-card", http.StatusNotFound)
			if !reflect.DeepEqual(foreign, missing) || foreign["data"] != nil {
				t.Fatalf("out-of-scope card disclosed data: %v / %v", foreign, missing)
			}
			if tc.suffix == "" {
				card := sol30Object(t, own["card"])
				if card["messageId"] != messageID || card["version"] != float64(2) || card["fallbackText"] != edit["fallbackText"] {
					t.Fatalf("latest card did not contain its persisted edit: %v", card)
				}
				return
			}
			versions := i95ChatItems(t, own["versions"], 2)
			if sol30Object(t, versions[0])["reason"] != edit["reason"] || sol30Object(t, versions[1])["version"] != float64(1) {
				t.Fatalf("published card versions were not returned in order: %v", versions)
			}
		})
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_versions WHERE card_id=?", 2, cardID)
}

func TestIntegrationP1FollowupReadActionReflectsPendingAndRejectedHumanDecision(t *testing.T) {
	proposal, err := json.Marshal(followupDecision{IssueKey: "付款期限", Title: "复核付款期限", Summary: "认证本季度付款期限。"})
	if err != nil {
		t.Fatal(err)
	}
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{string(proposal)}})
	site := newFollowupSite(t, struct{ llm.Provider }{model})
	mux := http.NewServeMux()
	for _, register := range []func(*http.ServeMux){site.chat.Register, site.tasks.Register, site.sessions.Register} {
		register(mux)
	}
	ownerPath := "/api/sessions/" + site.work
	request := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{
		"sessionId": site.work, "text": "付款日期需要进一步核对。",
	}, http.StatusAccepted)
	site.chat.wg.Wait()
	read := func(session string) []any {
		t.Helper()
		result := i95ChatObjectAction(t, mux, "session.followups", map[string]any{"sessionId": session, "id": session})
		direct := fiveHTTP(t, mux, "GET", "/api/sessions/"+session+"/followups", nil, http.StatusOK)
		if !reflect.DeepEqual(result, direct) {
			t.Fatalf("followup action and original session differ: %v / %v", result, direct)
		}
		return result["followups"].([]any)
	}
	states := read(site.work)
	if len(states) != 1 || len(read("main")) != 0 {
		t.Fatalf("pending followup was missing or disclosed to a nonparticipant: %v", states)
	}
	pending := sol30Object(t, states[0])
	plan := stringArg(pending, "planId")
	if plan == "" || pending["status"] != "pending" || pending["sourceMessageId"] != request["messageId"] || stringArg(pending, "taskId") != "" {
		t.Fatalf("reading pending work changed its approval or lost its source: %v", pending)
	}
	fiveHTTP(t, mux, "POST", ownerPath+"/task-plans/"+plan+"/reject", map[string]any{"reason": "先保留在线索会话"}, http.StatusOK)
	states = read(site.work)
	if len(states) != 1 || len(read("main")) != 0 {
		t.Fatalf("decision changed followup ownership or duplicated the record: %v", states)
	}
	rejected := sol30Object(t, states[0])
	if rejected["id"] != pending["id"] || rejected["status"] != "rejected" || rejected["sourceMessageId"] != request["messageId"] || stringArg(rejected, "childSessionId") != "" {
		t.Fatalf("human rejection was not visible on the same followup: %v", rejected)
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM tasks", 0)
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", 0, site.work)
}

func TestIntegrationP1ConversationReadActionsKeepCountsAndHistory(t *testing.T) {
	site := newFollowupSite(t, llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"凭证已核对。"}}))
	m, parent := site.chat, site.work
	mux := http.NewServeMux()
	for _, register := range []func(*http.ServeMux){m.Register, site.sessions.Register, site.tasks.Register} {
		register(mux)
	}
	child := i95ChatSession(t, mux, parent, "子级取数")
	grandchild := i95ChatSession(t, mux, child, "孙级工作")
	read := func(name, session, target string, extra map[string]any, status int) map[string]any {
		args := map[string]any{"sessionId": session, "id": target}
		for key, value := range extra {
			args[key] = value
		}
		return fiveHTTP(t, mux, "POST", "/api/actions/"+name, args, status)
	}
	for _, id := range []string{child, grandchild} {
		fiveHTTP(t, mux, "POST", "/api/sessions/"+id+"/tasks", map[string]any{
			"mode": "react", "title": "核查本级文件", "payload": "整理当前会话的文本摘要",
		}, http.StatusCreated)
	}
	children := sol30Object(t, read("session.children", parent, parent, nil, http.StatusOK)["data"])
	directChildren := fiveHTTP(t, mux, "GET", "/api/sessions/"+parent+"/children", nil, http.StatusOK)
	visible := sol30Object(t, i95ChatItems(t, children["children"], 1)[0])
	if !reflect.DeepEqual(children, directChildren) || visible["id"] != child || visible["taskCount"] != float64(1) {
		t.Fatalf("direct child query counted different records or included grandchildren: %v / %v", children, directChildren)
	}
	leaf := sol30Object(t, read("session.children", grandchild, grandchild, nil, http.StatusOK)["data"])
	i95ChatItems(t, leaf["children"], 0)
	read("session.children", child, parent, nil, http.StatusNotFound)
	read("session.children", "missing-session", "missing-session", nil, http.StatusNotFound)

	const text = "当前会话的原始凭证"
	fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": parent, "text": text}, http.StatusAccepted)
	m.wg.Wait()
	fiveHTTP(t, mux, "POST", "/api/sessions/"+parent+"/archive", nil, http.StatusOK)
	path := "/api/sessions/" + parent + "/messages"
	archived := fiveHTTP(t, mux, "GET", path+"?scope=all", nil, http.StatusOK)
	alias := fiveHTTP(t, mux, "GET", path+"/all", nil, http.StatusOK)
	history := sol30Object(t, read("chat.history", parent, parent, map[string]any{"scope": "all"}, http.StatusOK)["data"])
	if !reflect.DeepEqual(history, archived) || !reflect.DeepEqual(history, alias) || history["archived"] != true || history["pagination"] != false {
		t.Fatalf("full-history action diverged from the owning session's archive: %v / %v / %v", history, archived, alias)
	}
	messages := i95ChatItems(t, history["messages"], 2)
	if item := sol30Object(t, messages[0]); item["text"] != text || item["sessionId"] != parent || item["role"] != "user" {
		t.Fatalf("action did not return the authentic archived user message: %v", item)
	}
	read("chat.history", child, parent, nil, http.StatusNotFound)
	read("chat.history", parent, parent, map[string]any{"scope": "ancestors"}, http.StatusBadRequest)
	i95ChatExec(t, m, `WITH RECURSIVE archived_rows(n) AS (
		SELECT 1 UNION ALL SELECT n+1 FROM archived_rows WHERE n < ?
	)
	INSERT INTO messages(id,session_id,role,text,at,status,sequence)
	SELECT 'older-note-' || n, ?, 'agent', '已导入的公开历史', n, 'done', 1000000+n FROM archived_rows`, maxAllSessionMessages, parent)
	limit := read("chat.history", parent, parent, nil, http.StatusRequestEntityTooLarge)
	if limit["data"] != nil || sol30Object(t, limit["error"])["code"] != "messages_too_many" {
		t.Fatalf("history action returned a partial archive or changed the size error: %v", limit)
	}
}

func TestIntegrationP1CardVersionActionReportsStorageFailureAndRecoversTheOriginalVersions(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "有效期报价卡片")
	id, message := i95ChatActionCard(t, mux, owner, fiveCardSchema("session.rename"))
	path := "/api/cards/" + id
	fiveHTTP(t, mux, "PATCH", path, map[string]any{
		"baseVersion": 1, "fallbackText": "复核后的正式报价", "reason": "保留原始版本",
	}, http.StatusOK)
	read := func(action, card string, status int) map[string]any {
		t.Helper()
		return fiveHTTP(t, mux, "POST", "/api/actions/"+action, map[string]any{"sessionId": owner, "id": card}, status)
	}
	emptyID := read("ui.card.get", "", http.StatusNotFound)
	missingID := read("ui.card.get", "nonexistent-card", http.StatusNotFound)
	if !reflect.DeepEqual(emptyID, missingID) || emptyID["data"] != nil {
		t.Fatalf("missing card identifiers returned different or partial data: %v / %v", emptyID, missingID)
	}
	original := read("ui.card.versions", id, http.StatusOK)["data"]
	i95ChatExec(t, m, "ALTER TABLE card_versions RENAME TO retained_card_versions")
	failed := read("ui.card.versions", id, http.StatusInternalServerError)
	if failed["ok"] != false || failed["data"] != nil {
		t.Fatalf("damaged card index returned a misleading empty or partial history: %v", failed)
	}
	i95ChatExec(t, m, "ALTER TABLE retained_card_versions RENAME TO card_versions")
	repaired := read("ui.card.versions", id, http.StatusOK)["data"]
	if !reflect.DeepEqual(repaired, original) {
		t.Fatalf("repaired index returned different published versions: %v / %v", original, repaired)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_versions WHERE card_id=?", 2, id)

	i95ChatExec(t, m, "UPDATE message_cards SET expires_at=1 WHERE id=?", id)
	got := sol30Object(t, read("ui.card.get", id, http.StatusOK)["data"])
	card := sol30Object(t, got["card"])
	if got["status"] != "expired" || card["messageId"] != message || card["version"] != float64(2) ||
		card["fallbackText"] != "复核后的正式报价" || !reflect.DeepEqual(read("ui.card.versions", id, http.StatusOK)["data"], original) {
		t.Fatalf("expiration lost or overwrote published card content: %v", got)
	}
}

func TestIntegrationP1FollowupActionRecoversItsOriginalSourceAfterAStorageReadFailure(t *testing.T) {
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{
		`{"issueKey":"schedule-check","title":"复核发货窗口","summary":"确认货物预留时段。"}`,
	}})
	site := newFollowupSite(t, struct{ llm.Provider }{model})
	mux := http.NewServeMux()
	for _, register := range []func(*http.ServeMux){site.chat.Register, site.tasks.Register, site.sessions.Register} {
		register(mux)
	}
	read := func(id string, status int) map[string]any {
		t.Helper()
		return fiveHTTP(t, mux, "POST", "/api/actions/session.followups", map[string]any{"sessionId": id, "id": id}, status)
	}
	request := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{
		"sessionId": site.work, "text": "请核实发货窗口。",
	}, http.StatusAccepted)
	site.chat.wg.Wait()
	original := read(site.work, http.StatusOK)
	record := sol30Object(t, i95ChatItems(t, sol30Object(t, original["data"])["followups"], 1)[0])
	if record["sourceMessageId"] != request["messageId"] || record["status"] != "pending" {
		t.Fatalf("submitted conversation did not produce its pending source: %v", record)
	}
	unknown := read("unknown-followup-owner", http.StatusNotFound)
	if unknown["data"] != nil || sol30Object(t, unknown["error"])["code"] != "task_not_found" {
		t.Fatalf("unknown owner disclosed followup data: %v", unknown)
	}
	site.chat.taskSvc = nil
	unattached := read(site.work, http.StatusNotImplemented)
	if unattached["data"] != nil || sol30Object(t, unattached["error"])["code"] != "ACTION_UNSUPPORTED" {
		t.Fatalf("disconnected task service was projected as empty followups: %v", unattached)
	}
	site.chat.taskSvc = site.tasks
	i95ChatExec(t, site.chat, "ALTER TABLE session_followups RENAME TO retained_followup_sources")
	failed := read(site.work, http.StatusInternalServerError)
	if failed["ok"] != false || failed["data"] != nil {
		t.Fatalf("temporarily unavailable followups were projected as valid: %v", failed)
	}
	i95ChatExec(t, site.chat, "ALTER TABLE retained_followup_sources RENAME TO session_followups")
	if recovered := read(site.work, http.StatusOK); !reflect.DeepEqual(recovered, original) {
		t.Fatalf("followup recovery changed the original source: %v / %v", recovered, original)
	}
	if other := read("main", http.StatusOK); len(i95ChatItems(t, sol30Object(t, other["data"])["followups"], 0)) != 0 {
		t.Fatalf("followup became visible outside its scope: %v", other)
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM session_followups WHERE source_session_id=?", 1, site.work)
}
