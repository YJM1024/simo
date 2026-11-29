package chat

import (
	"net/http"
	"testing"

	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionTurnHistoryActionRestoresAllSourcesWithoutPartialPayloads(t *testing.T) {
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已保留来源。"}})
	site := newFollowupSite(t, model)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	filenames := i95ChatUpload(t, mux, site.work, map[string]string{"memo.txt": "原始余额 41"}, 200)["attachments"].([]any)
	id := filenames[0].(map[string]any)["id"].(string)
	thread := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{
		"sessionId": site.work, "text": "这条备注可以保留吗？", "attachments": []string{id},
	}, 202)
	site.chat.wg.Wait()
	owner := "/api/sessions/" + site.work
	batch := fiveHTTP(t, mux, "POST", owner+"/tasks", map[string]any{
		"tasks": []map[string]string{{"title": "价格核对"}, {"title": "数量核对"}},
	}, 201)
	plan := fiveHTTP(t, mux, "POST", owner+"/task-plans", map[string]any{
		"requestText": "计划下一阶段复核", "steps": []string{"补电子凭证", "协调有关人员", "整理结论"},
	}, 201)
	expected := map[string]string{
		"user": thread["messageId"].(string), "batch": batch["messageId"].(string), "plan": plan["planMessageId"].(string),
	}
	route := "/api/actions/chat.list"
	input := map[string]string{"sessionId": site.work}
	assertHistory := func() {
		t.Helper()
		data := fiveHTTP(t, mux, "POST", route, input, 200)["data"].([]any)
		stored := map[string]map[string]any{}
		for _, raw := range data {
			entry := raw.(map[string]any)
			stored[entry["id"].(string)] = entry
		}
		if stored[expected["batch"]]["taskCount"] != float64(2) ||
			stored[expected["plan"]]["taskPlan"].(map[string]any)["id"] != plan["planId"] {
			t.Fatalf("recovered history lost a task card or plan: %v", data)
		}
		uploads := stored[expected["user"]]["attachments"].([]any)
		if len(uploads) != 1 || uploads[0].(map[string]any)["id"] != id {
			t.Fatalf("recovered history lost the original input attachment: %v", uploads)
		}
	}
	assertHistory()
	for _, table := range []string{"message_attachments", "task_batches", "task_plans"} {
		t.Run(table, func(t *testing.T) {
			i95ChatExec(t, site.chat, "ALTER TABLE "+table+" RENAME TO broken_message_source")
			errorReply := fiveHTTP(t, mux, "POST", route, input, 500)
			if errorReply["error"] == nil || errorReply["data"] != nil {
				t.Fatalf("action returned a partial response for the failed %s lookup: %v", table, errorReply)
			}
			i95ChatExec(t, site.chat, "ALTER TABLE broken_message_source RENAME TO "+table)
			assertHistory()
		})
	}
	var originalTimestamp int64
	if err := site.store.QueryRow(t.Context(), "SELECT at FROM messages WHERE id=?", expected["user"]).Scan(&originalTimestamp); err != nil {
		t.Fatal(err)
	}
	i95ChatExec(t, site.chat, "UPDATE messages SET at='unreadable historical timestamp' WHERE id=?", expected["user"])
	if response := fiveHTTP(t, mux, "POST", route, input, 500); response["error"] == nil || response["data"] != nil {
		t.Fatalf("history scan returned partial messages: %+v", response)
	}
	i95ChatExec(t, site.chat, "UPDATE messages SET at=? WHERE id=?", originalTimestamp, expected["user"])
	assertHistory()
}

func TestIntegrationI95ProjectionTurnHistoryKeepsReadableContentWhenOnlySessionLabelsAreUnavailable(t *testing.T) {
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已读原始简报。"}})
	site := newFollowupSite(t, model)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	accepted := fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{
		"sessionId": site.work, "text": "这份原始简报可以查看吗？",
	}, 202)
	reply := loopLast(t, site, site.work)
	route := "/api/messages?sessionId=" + site.work
	read := func() []any {
		t.Helper()
		return fiveHTTP(t, mux, "GET", route, nil, 200)["messages"].([]any)
	}
	healthy := read()
	if len(healthy) != 2 || healthy[0].(map[string]any)["sessionTitle"] != "项目执行" {
		t.Fatalf("original history did not contain the resolved label: %v", healthy)
	}
	i95ChatExec(t, site.chat, "ALTER TABLE sessions RENAME TO temporarily_unresolved_labels")
	partial := read()
	if len(partial) != 2 {
		t.Fatalf("unavailable labels hid readable history: %v", partial)
	}
	user, agent := partial[0].(map[string]any), partial[1].(map[string]any)
	if user["id"] != accepted["messageId"] || agent["id"] != reply.ID || agent["text"] != "已读原始简报。" ||
		user["sessionTitle"] != nil {
		t.Fatalf("label outage misattributed messages or changed content: %v", partial)
	}
	if failed := fiveHTTP(t, mux, "GET", route+"&includeChildren=true", nil, 500); failed["messages"] != nil {
		t.Fatalf("an unavailable session tree returned a partial conversation aggregation: %v", failed)
	}
	i95ChatExec(t, site.chat, "ALTER TABLE temporarily_unresolved_labels RENAME TO sessions")
	restored := read()
	if len(restored) != 2 || restored[1].(map[string]any)["id"] != reply.ID ||
		restored[1].(map[string]any)["sessionTitle"] != "项目执行" {
		t.Fatalf("label recovery did not restore the original reply attribution: %v", restored)
	}
}
