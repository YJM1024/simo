package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"simo/internal/modules/chat"
)

func TestIntegrationP1ScopedOverviewActionsShareThePublicSessionProjection(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	session := i95Decode[struct{ Session struct{ ID string } }](t,
		i95HTTP(t, site, "POST", "/api/sessions", map[string]any{"title": "月末凭证", "draft": false}, 201)).Session.ID
	type overviewResponse struct {
		Overview struct {
			Version   int
			UpdatedAt int64
			Goal      string
		}
	}
	overview := func(name, id, scope string, status int) overviewResponse {
		raw := i95HTTP(t, site, "POST", "/api/actions/session.overview."+name, map[string]string{"id": id, "sessionId": scope}, status)
		return i95Decode[struct{ Data overviewResponse }](t, raw).Data
	}
	direct := func() overviewResponse {
		return i95Decode[overviewResponse](t, i95HTTP(t, site, "GET", "/api/sessions/"+session+"/overview", nil, 200))
	}
	before := direct()
	overview("refresh", session, "main", http.StatusNotFound)
	overview("get", "main", session, http.StatusNotFound)
	if again := direct(); again != before {
		t.Fatalf("cross-session action changed the target session: %+v / %+v", before, again)
	}
	first := overview("refresh", session, session, http.StatusOK)
	second := overview("refresh", session, session, http.StatusOK)
	if first.Overview.Version < 1 || second.Overview.Version != first.Overview.Version+1 ||
		second.Overview.UpdatedAt == 0 || second != direct() || second != overview("get", session, session, http.StatusOK) {
		t.Fatalf("actions did not refresh and return the exact session projection: %+v / %+v", first, second)
	}
	overview("get", "missing", "missing", http.StatusNotFound)
}

func TestIntegrationP1RetractActionStopsOnlyTheSpecifiedActiveReply(t *testing.T) {
	releaseSecond := make(chan struct{})
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(input.Messages) == 0 {
			http.Error(w, "invalid input", http.StatusBadRequest)
			return
		}
		if strings.Contains(input.Messages[0].Content, "判断用户消息是否已引出") {
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"{}"}}]}`, "[DONE]")
			return
		}
		latest := input.Messages[len(input.Messages)-1].Content
		first := strings.Contains(latest, "concurrent-reply-one")
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"回复已开始"}}]}`)
		if first {
			<-r.Context().Done()
			return
		}
		select {
		case <-releaseSecond:
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"另一回复独立完成"}}]}`, "[DONE]")
		case <-r.Context().Done():
		}
	}))
	other := i95Decode[struct{ Session struct{ ID string } }](t,
		i95HTTP(t, site, "POST", "/api/sessions", map[string]any{"title": "另一个会话", "draft": false}, 201)).Session.ID
	readReply := func(session string) chat.Message {
		t.Helper()
		messages := i95Decode[struct{ Messages []chat.Message }](t,
			i95HTTP(t, site, "GET", "/api/messages?sessionId="+session, nil, 200)).Messages
		for _, message := range messages {
			if message.Role == chat.RoleAgent {
				return message
			}
		}
		return chat.Message{}
	}
	send := func(session, marker string) {
		i95HTTP(t, site, "POST", "/api/chat", map[string]string{"sessionId": session,
			"text": fmt.Sprintf("请在当前会话回答。回复编号 %s", marker)}, 202)
	}
	send("main", "concurrent-reply-one")
	send(other, "concurrent-reply-two")
	var first, second chat.Message
	i95Await(t, "both real upstream streams to be durably visible", func() bool {
		first, second = readReply("main"), readReply(other)
		return first.Status == chat.StatusStreaming && second.Status == chat.StatusStreaming
	})
	retract := func(session, id string, code int) []byte {
		t.Helper()
		return i95HTTP(t, site, "POST", "/api/actions/chat.retract", map[string]string{"sessionId": session, "id": id}, code)
	}
	retract("main", second.ID, http.StatusNotFound)
	if readReply("main").Status != chat.StatusStreaming || readReply(other).Status != chat.StatusStreaming {
		t.Fatal("retracting a foreign reply affected an active stream")
	}
	retracted := i95Decode[struct {
		Data struct{ ID, SessionID, Status string }
	}](t, retract("main", first.ID, http.StatusOK)).Data
	if retracted.ID != first.ID || retracted.SessionID != "main" || retracted.Status != chat.StatusRetracted ||
		readReply("main").Status != chat.StatusRetracted || readReply(other).Status != chat.StatusStreaming {
		t.Fatalf("the action did not stop only its real target: %+v", retracted)
	}
	close(releaseSecond)
	i95Await(t, "the unaffected reply completes under its own session", func() bool {
		item := readReply(other)
		return item.ID == second.ID && item.Status == chat.StatusDone && strings.Contains(item.Text, "另一回复独立完成")
	})
	retract("main", first.ID, http.StatusNotFound)
	retract(other, second.ID, http.StatusNotFound)
	if item := readReply(other); item.ID != second.ID || item.Status != chat.StatusDone || !strings.Contains(item.Text, "另一回复独立完成") {
		t.Fatalf("the explicit retract action rewrote message history: %+v", item)
	}
}

func TestIntegrationP1OverviewActionRecoversWithoutLosingThePublicProjection(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	owner := r3Child(t, site, "复核批准凭证的概要")
	read := func(action string, status int) r3ApprovalReply {
		t.Helper()
		return i95Decode[r3ApprovalReply](t, i95HTTP(t, site, "POST", "/api/actions/session.overview."+action,
			map[string]any{"sessionId": owner, "id": owner}, status))
	}
	before := read("refresh", http.StatusOK)
	if !before.OK || before.Data == nil {
		t.Fatal(before)
	}

	i95ExecSQL(t, site.db, "ALTER TABLE session_overviews RENAME TO retained_session_overviews")
	for _, action := range []string{"get", "refresh"} {
		failed := read(action, http.StatusInternalServerError)
		if failed.OK || failed.Data != nil {
			t.Fatalf("overview %s hid the missing durable state with a partial projection: %+v", action, failed)
		}
	}
	i95ExecSQL(t, site.db, "ALTER TABLE retained_session_overviews RENAME TO session_overviews")
	repaired := read("get", http.StatusOK)
	if string(repaired.Data) != string(before.Data) {
		t.Fatalf("repair lost the previously published overview: %s / %s", repaired.Data, before.Data)
	}
	type overview struct {
		Overview struct{ Version int }
	}
	if next := i95Decode[overview](t, read("refresh", http.StatusOK).Data).Overview.Version; next != i95Decode[overview](t, before.Data).Overview.Version+1 {
		t.Fatalf("repair did not permit precisely one new overview version: %d", next)
	}
	leaf := i95Decode[struct {
		Data struct {
			Messages []chat.Message
			Total    int
		}
	}](t, i95HTTP(t, site, "POST", "/api/actions/chat.history", map[string]any{"sessionId": owner, "id": owner, "scope": "all"}, http.StatusOK))
	if leaf.Data.Total != 0 || leaf.Data.Messages == nil || len(leaf.Data.Messages) != 0 {
		t.Fatalf("an empty session did not have a valid empty history: %+v", leaf)
	}
}

func TestIntegrationP1RetractActionKeepsTheOriginalMessageWhenItsStopCannotCommit(t *testing.T) {
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(input.Messages) == 0 {
			http.Error(w, "invalid input", http.StatusBadRequest)
			return
		}
		if strings.Contains(input.Messages[0].Content, "判断用户消息是否已引出") {
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"{}"}}]}`, "[DONE]")
			return
		}
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"@@CATEGORY: consultation\n核对正在进行。"}}]}`)
		<-r.Context().Done()
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	socket, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(site.URL, "http")+"/api/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.CloseNow()
	type frame struct {
		Type string
		Data struct{ ID, Status, SessionID string }
	}
	waitFrame := func(kind, id string) frame {
		t.Helper()
		for {
			var current frame
			if err := wsjson.Read(ctx, socket, &current); err != nil {
				t.Fatalf("wait for %s %s: %v", kind, id, err)
			}
			if current.Type == kind && (id == "" || current.Data.ID == id) {
				return current
			}
		}
	}
	waitFrame("hello", "")
	if err := wsjson.Write(ctx, socket, map[string]any{
		"type": "subscribe", "data": map[string]any{"sessionId": "main", "ack": true},
	}); err != nil {
		t.Fatal(err)
	}
	waitFrame("subscribed", "")
	post := func(text string) (string, string) {
		t.Helper()
		admission := i95Decode[struct{ MessageID string }](t,
			i95HTTP(t, site, "POST", "/api/chat", map[string]string{"sessionId": "main", "text": text}, http.StatusAccepted))
		created := waitFrame("reply.created", "")
		if admission.MessageID == "" || created.Data.ID == "" || created.Data.SessionID != "main" {
			t.Fatalf("conversation did not produce a durable reply: %+v / %+v", admission, created)
		}
		waitFrame("reply.delta", created.Data.ID)
		return admission.MessageID, created.Data.ID
	}
	const originalText = "请回答这条不能丢失的原始留言。"
	user, reply := post(originalText)
	i95ExecSQL(t, site.db, `CREATE TRIGGER block_retract BEFORE UPDATE OF status ON messages WHEN NEW.status='retracted'
		BEGIN SELECT RAISE(ABORT,'retraction cannot be stored'); END`)
	retract := func(id string, status int) r3ApprovalReply {
		t.Helper()
		return i95Decode[r3ApprovalReply](t, i95HTTP(t, site, "POST", "/api/actions/chat.retract",
			map[string]string{"id": id, "sessionId": "main"}, status))
	}
	rejected := retract(reply, http.StatusConflict)
	if rejected.Error.Code != "ACTION_TARGET_CHANGED" || rejected.Data != nil {
		t.Fatalf("failed persistence was reported as a successful stop: %+v", rejected)
	}
	if failed := waitFrame("reply.done", reply); failed.Data.Status != chat.StatusError {
		t.Fatalf("client saw the wrong final status after the failed stop: %+v", failed)
	}
	r3Count(t, site, "SELECT COUNT(*) FROM messages WHERE id=? AND session_id=? AND text=?", 1, user, "main", originalText)
	r3Count(t, site, `SELECT COUNT(*) FROM events WHERE type='reply.retracted' AND json_extract(payload,'$.id')=?`, 0, reply)
	i95ExecSQL(t, site.db, "DROP TRIGGER block_retract")
	_, next := post("请独立回答新留言。")
	if stop := retract(next, http.StatusOK); !stop.OK || stop.Data == nil {
		t.Fatal(stop)
	}
	waitFrame("reply.retracted", next)
	r3Count(t, site, "SELECT COUNT(*) FROM messages WHERE id=? AND status='error'", 1, reply)
	r3Count(t, site, "SELECT COUNT(*) FROM messages WHERE id=? AND status='retracted'", 1, next)
	r3Count(t, site, `SELECT COUNT(*) FROM events WHERE type='reply.retracted' AND json_extract(payload,'$.id')=?`, 1, next)
}
