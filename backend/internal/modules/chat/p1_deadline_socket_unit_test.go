package chat

import (
	"testing"

	"simo/internal/core/eventlog"
)

func TestUnitP1DeadlineReminderIsAnExplicitlyScopedWebSocketEvent(t *testing.T) {
	m := &Module{}
	if !isWSEventType(eventlog.TypeTaskReminder) {
		t.Fatal("committed task reminders must be published to their owning subscription")
	}
	for _, tc := range []struct {
		scope, payload string
		want           bool
	}{
		{"owner", `{"sessionId":"owner","taskId":"task"}`, true},
		{"other", `{"sessionId":"owner","taskId":"task"}`, false},
		{"", `{"sessionId":"owner","taskId":"task"}`, false},
		{"owner", `{"taskId":"legacy-without-owner"}`, false},
		{"owner", `{"sessionId":true}`, false},
	} {
		if got := m.inSubscription(t.Context(), eventlog.Event{Type: eventlog.TypeTaskReminder, Payload: []byte(tc.payload)}, tc.scope); got != tc.want {
			t.Errorf("scope %q for %s = %v, want %v", tc.scope, tc.payload, got, tc.want)
		}
	}
}
