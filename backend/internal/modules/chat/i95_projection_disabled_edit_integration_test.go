package chat

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionDisabledEditPreservesTwoLiveConversationsAndUserHistory(t *testing.T) {
	const firstText = "北面样品的编号是什么？"
	const secondText = "南面样品的编号是什么？"
	const opening = "正在核对原始标签。"
	const final = "两侧各有独立凭证。"
	entered := make(chan string, 2)
	releaseBoth := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseBoth) })
	defer release()
	model := i95DecisionModel(t, func(w http.ResponseWriter, request llm.ChatRequest) {
		if strings.Contains(request.Messages[0].Content, "判断用户消息是否已引出") {
			i95DecisionText(w, "{}")
			return
		}
		var source string
		for _, item := range request.Messages {
			if item.Role == "user" && (item.Content == firstText || item.Content == secondText) {
				source = item.Content
			}
		}
		if source == "" {
			t.Errorf("edit attempt unexpectedly started another model turn: %+v", request.Messages)
			i95DecisionText(w, "@@CATEGORY: consultation\n独立回复")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		frame, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"delta": map[string]string{"content": "@@CATEGORY: consultation\n" + opening}}}})
		fmt.Fprintf(w, "data: %s\n\n", frame)
		w.(http.Flusher).Flush()
		entered <- source
		<-releaseBoth
		i95TurnChunk(w, map[string]any{"content": final})
	})
	site := newFollowupSite(t, model)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.sessions.Register(mux)
	other := i95RouteCreateChild(t, mux, "南面独立样品")
	post := func(scope, text string) string {
		t.Helper()
		accepted := fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": scope, "text": text}, http.StatusAccepted)
		return stringArg(accepted, "messageId")
	}
	original := post(site.work, firstText)
	second := post(other, secondText)
	seen := map[string]bool{}
	for range 2 {
		select {
		case message := <-entered:
			seen[message] = true
		case <-time.After(3 * time.Second):
			t.Fatal("two independently scoped live turns were not established")
		}
	}
	if !seen[firstText] || !seen[secondText] {
		t.Fatalf("provider did not see two independent active requests: %v", seen)
	}
	edit := map[string]string{"sessionId": site.work, "targetMessageId": original, "messageId": original, "text": "请替换历史原文"}
	for _, action := range []struct{ method, path string }{
		{"POST", "/api/actions/chat.correct"}, {"PATCH", "/api/messages/" + original},
	} {
		failed := fiveHTTP(t, mux, action.method, action.path, edit, http.StatusBadRequest)
		sol30ErrorCode(t, failed, "edit_disabled")
		if failed["data"] != nil || failed["messageId"] != nil {
			t.Fatalf("disabled edit gave a mutation identity: %v", failed)
		}
	}
	release()
	site.chat.wg.Wait()
	for _, item := range []struct{ session, message, text string }{{site.work, original, firstText}, {other, second, secondText}} {
		stored := i95RouteMessage(t, mux, item.session, item.message)
		end := loopLast(t, site, item.session)
		if stored["text"] != item.text || end.Status != StatusDone || end.Text != opening+final || end.SessionID != item.session {
			t.Fatalf("disabled edit changed original history or interrupted a different response: user=%v reply=%+v", stored, end)
		}
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM turns WHERE session_id IN (?,?)", 2, site.work, other)
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeReplyRetracted)
}
