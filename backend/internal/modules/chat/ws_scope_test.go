package chat

import (
	"context"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestUnitConversationEventSubscription(t *testing.T) {
	m := &Module{}
	for _, tc := range []struct {
		typ, payload, scope string
		want                bool
	}{
		{eventlog.TypeStatus, `{"state":"idle"}`, "main", true}, {eventlog.TypeStatus, `{"sessionId":"A"}`, "B", false}, {eventlog.TypeStatus, `{"sessionId":"A","sessionOnly":true}`, "", false}, {eventlog.TypeStatus, `{`, "main", false},
		{eventlog.TypeFollowupUpdated, `{"sourceSessionId":"A","childSessionId":"B"}`, "B", true}, {eventlog.TypeFollowupUpdated, `{"sourceSessionId":"A","childSessionId":"B"}`, "main", false}, {eventlog.TypeFollowupUpdated, `{"sourceSessionId":"A","childSessionId":"B"}`, "", false},
		{eventlog.TypeMessageDelta, `{"id":"m","sessionId":"A","delta":"ok"}`, "A", true}, {eventlog.TypeReplyDone, `{"id":"m","sessionId":"B","status":"done"}`, "A", false}, {eventlog.TypeReplyDone, `{"id":"m","sessionId":"A"}`, "", true}, {eventlog.TypeReplyDone, `{`, "main", false}, {eventlog.TypeReplyDone, `{}`, "main", false}, {eventlog.TypeSessionRead, `{"sessionId":"A"}`, "main", true},
	} {
		if got := m.inSubscription(context.Background(), eventlog.Event{Type: tc.typ, Payload: []byte(tc.payload)}, tc.scope); got != tc.want {
			t.Errorf("%s %s %q got %v want %v", tc.typ, tc.payload, tc.scope, got, tc.want)
		}
	}
}
func TestIntegrationConversationLegacyEventOwnership(t *testing.T) {
	s := newFollowupSite(t, llm.NewMock())
	ctx := context.Background()
	msg := Message{ID: "old-message", SessionID: s.work, Role: RoleAgent, Text: "旧有消息", At: 1, Status: StatusDone}
	if err := s.chat.createMessage(ctx, msg); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"id":"old-message","delta":"旧"}`, `{"messageId":"old-message","delta":"旧"}`} {
		ev := eventlog.Event{Type: eventlog.TypeReplyDelta, Payload: []byte(body)}
		if !s.chat.inSubscription(ctx, ev, s.work) || s.chat.inSubscription(ctx, ev, "main") {
			t.Fatal("legacy replay lost its owner")
		}
	}
}
