package chat

import (
	"net/http"
	"strings"
	"testing"

	"simo/internal/platform/llm"
)

func TestIntegrationP1FollowupCandidateReadFailureKeepsParentChatAndRecoversHandoff(t *testing.T) {
	provider := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n我会先在当前会话继续处理。"}})
	site := newFollowupSite(t, provider)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)

	// A catalogue read failure must not drop the user's normal chat turn or
	// create an unscoped child. The same explicitly authorized request can be
	// retried after storage recovers.
	i95ChatExec(t, site.chat, "ALTER TABLE session_followups RENAME TO held_session_followups")
	firstText := "发现独立事项：核对供应商发票。我授权你在子会话跟进。"
	first := fiveHTTP(t, mux, http.MethodPost, "/api/chat", map[string]string{"sessionId": site.work, "text": firstText}, http.StatusAccepted)
	site.chat.wg.Wait()
	if reply := loopLast(t, site, site.work); reply.Status != StatusDone || !strings.Contains(reply.Text, "当前会话继续处理") {
		t.Fatalf("catalogue failure interrupted the user's parent conversation: %+v", reply)
	}
	if children := site.scalar(t, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", site.work); children != 0 {
		t.Fatalf("catalogue failure created %d child sessions without validated candidates", children)
	}
	if tasks := site.scalar(t, "SELECT COUNT(*) FROM tasks WHERE session_id=?", site.work); tasks != 0 {
		t.Fatalf("catalogue failure created %d parent tasks", tasks)
	}
	if count := site.scalar(t, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='user' AND text=?", site.work, firstText); count != 1 {
		t.Fatalf("catalogue failure persisted %d user turns, want exactly one", count)
	}

	i95ChatExec(t, site.chat, "ALTER TABLE held_session_followups RENAME TO session_followups")
	secondText := "发现独立事项：复核供应商发票。我授权你在子会话跟进。"
	second := fiveHTTP(t, mux, http.MethodPost, "/api/chat", map[string]string{"sessionId": site.work, "text": secondText}, http.StatusAccepted)
	site.chat.wg.Wait()
	if second["messageId"] == first["messageId"] {
		t.Fatalf("recovered request reused the failed-catalogue turn: %v", second)
	}
	if reply := loopLast(t, site, site.work); reply.Status != StatusDone || !strings.Contains(reply.Text, "已交给子会话跟进") {
		t.Fatalf("authorized follow-up did not recover after catalogue storage returned: %+v", reply)
	}
	rows := i95ChatItems(t, fiveHTTP(t, mux, http.MethodGet, "/api/sessions/"+site.work+"/followups", nil, http.StatusOK)["followups"], 1)
	followup := sol30Object(t, rows[0])
	child, task := stringArg(followup, "childSessionId"), stringArg(followup, "taskId")
	if followup["status"] != "active" || followup["sourceMessageId"] != second["messageId"] || child == "" || task == "" {
		t.Fatalf("recovered handoff lost source attribution or child ownership: %v", followup)
	}
	if count := site.scalar(t, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", site.work); count != 1 {
		t.Fatalf("recovered handoff created %d children, want exactly one", count)
	}
	if count := site.scalar(t, "SELECT COUNT(*) FROM tasks WHERE session_id=? AND kind='followup'", child); count != 1 {
		t.Fatalf("recovered handoff created %d child tasks, want exactly one", count)
	}
	if parentTasks := site.scalar(t, "SELECT COUNT(*) FROM tasks WHERE session_id=?", site.work); parentTasks != 0 {
		t.Fatalf("follow-up task escaped its child session into the parent: %d", parentTasks)
	}
}
