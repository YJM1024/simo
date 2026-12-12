package chat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationP1DeadlineReminderReachesOnlyTheOwningLiveAndResumedSocket(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	mux := http.NewServeMux()
	for _, register := range []func(*http.ServeMux){site.chat.Register, site.sessions.Register, site.tasks.Register} {
		register(mux)
	}
	owner := site.work
	other := i95ChatSession(t, mux, "main", "另一个公开会话")
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	type frame struct {
		Type string
		ID   int64
		Data map[string]any
	}
	subscribe := func(session string, since *int64) *websocket.Conn {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		socket, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/ws?sessionId="+session, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = socket.CloseNow() })
		var first frame
		if err := wsjson.Read(ctx, socket, &first); err != nil || first.Type != "hello" {
			t.Fatalf("WS hello: %+v (%v)", first, err)
		}
		if err := wsjson.Write(ctx, socket, map[string]any{"type": "subscribe", "data": subscribePayload{SessionID: session, Since: since, Ack: true}}); err != nil {
			t.Fatal(err)
		}
		var ack frame
		if err := wsjson.Read(ctx, socket, &ack); err != nil || ack.Type != "subscribed" || ack.Data["sessionId"] != session {
			t.Fatalf("WS subscription for %s: %+v (%v)", session, ack, err)
		}
		return socket
	}
	status := func(session string) int64 {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		event, err := site.events.Append(ctx, eventlog.TypeStatus, statusPayload{State: "thinking", SessionID: session})
		if err != nil {
			t.Fatal(err)
		}
		return event.ID
	}
	readUntil := func(socket *websocket.Conn, timeout time.Duration, stop func(frame) bool) []frame {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), timeout)
		defer cancel()
		var reminders []frame
		for {
			var value frame
			if err := wsjson.Read(ctx, socket, &value); err != nil {
				t.Fatalf("WS did not deliver the expected event: %v, previous reminders %+v", err, reminders)
			}
			if value.Type == eventlog.TypeTaskReminder {
				reminders = append(reminders, value)
			}
			if stop(value) {
				return reminders
			}
		}
	}
	ownerLive, otherLive := subscribe(owner, nil), subscribe(other, nil)
	cursor := status(owner)
	deadline := time.Now().Add(time.Second).UnixMilli()
	response := fiveHTTP(t, mux, "POST", "/api/sessions/"+owner+"/tasks", map[string]any{
		"mode": "react", "tasks": []map[string]any{{"title": "查看提醒时限", "payload": "核查普通文档", "deadlineAt": deadline}},
	}, http.StatusCreated)
	task := stringArg(sol30Object(t, i95ChatItems(t, response["tasks"], 1)[0]), "id")
	live := readUntil(ownerLive, 11*time.Second, func(value frame) bool { return value.Type == eventlog.TypeTaskReminder })
	remindedAt, hasTime := live[0].Data["at"].(float64)
	if len(live) != 1 || live[0].ID <= cursor || live[0].Data["taskId"] != task || live[0].Data["sessionId"] != owner ||
		live[0].Data["deadlineAt"] != float64(deadline) || !hasTime || remindedAt < float64(deadline) || remindedAt-float64(deadline) > 10_000 {
		t.Fatalf("wrong or late task reminder: %+v", live)
	}
	ownerMarker, otherMarker := status(owner), status(other)
	assertStream := func(socket *websocket.Conn, marker int64, want int) {
		t.Helper()
		found := readUntil(socket, 5*time.Second, func(value frame) bool { return value.ID == marker })
		if len(found) != want || (want == 1 && found[0].ID != live[0].ID) {
			t.Fatalf("socket delivered %d reminders, want %d with original ID %d: %+v", len(found), want, live[0].ID, found)
		}
	}
	assertStream(otherLive, otherMarker, 0)
	assertStream(ownerLive, ownerMarker, 0)
	assertStream(subscribe(owner, &cursor), ownerMarker, 1)
	assertStream(subscribe(other, &cursor), otherMarker, 0)
	assertStream(subscribe(owner, &live[0].ID), ownerMarker, 0)
	detail := fiveHTTP(t, mux, "GET", "/api/sessions/"+owner+"/tasks/"+task, nil, http.StatusOK)
	persisted := sol30Object(t, detail["task"])
	if persisted["deadlineRemindedAt"] != live[0].Data["at"] || persisted["status"] == "cancelled" {
		t.Fatalf("published reminder did not match the committed task: %v", persisted)
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.taskId')=?", 1, eventlog.TypeTaskReminder, task)
	t.Logf("owner=%s task=%s deadline=%d reminderEvent=%d elapsedFromDeadline=%.0fms", owner, task, deadline, live[0].ID, remindedAt-float64(deadline))
}
