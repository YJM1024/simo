package chat

import (
	"encoding/json"
	"testing"
	"time"

	"simo/internal/core/eventlog"
)

func TestUnitP1ChatRenderedCategoryAndEventVisibility(t *testing.T) {
	for _, category := range []string{CategoryRequirement, CategoryClarification, CategoryProgress, CategoryConsultation, "task", "bogus"} {
		got, body, found := categoryFromFirstLine("@@CATEGORY: " + category + "\r\n\n正文")
		want := category
		if category == "task" || category == "bogus" {
			want = CategoryConsultation
		}
		if !found || got != want || body != "正文" {
			t.Errorf("category %q -> %q,%q,%t", category, got, body, found)
		}
	}
	original := "正文\n@@CATEGORY: progress"
	if _, body, found := categoryFromFirstLine(original); found || body != original {
		t.Fatalf("markers inside body changed text: %q", body)
	}
	for _, tc := range []struct {
		role, text           string
		internal, suppressed bool
	}{
		{"user", "查看报价", false, false}, {"agent", "[系统] 是文字示例", false, false},
		{"user", " [卡片操作] 确认", false, true}, {"system", "[工具] 已执行", false, true},
		{"agent", "内部输入", true, true}, {"user", "普通输入", true, true},
	} {
		data, _ := json.Marshal(Message{Role: tc.role, Text: tc.text, Internal: tc.internal})
		ev := eventlog.Event{ID: 7, Type: eventlog.TypeMessageCreated, Payload: data}
		if suppressWSEvent(ev) != tc.suppressed {
			t.Fatalf("wrong message visibility for %+v", tc)
		}
		if !tc.suppressed {
			env := eventEnvelope(ev)
			if env.ID != ev.ID || env.Type != ev.Type || string(env.Data.(json.RawMessage)) != string(data) {
				t.Fatalf("event envelope lost identity: %+v", env)
			}
		}
	}
	for _, typ := range []string{"reply.created", "reply.delta", "reply.done", "reply.retracted", "status", "session_read"} {
		if !isWSEventType(typ) {
			t.Fatalf("required live/replay event hidden: %s", typ)
		}
	}
	if isWSEventType("loop.internal") {
		t.Fatal("internal loop event exposed")
	}
}

func TestUnitP1UnreadHubCoalescesPerSessionAndSlowTab(t *testing.T) {
	h := newUnreadHub()
	now := time.Unix(1, 0)
	h.now = func() time.Time { return now }
	normal := make(chan wsEnvelope, 5)
	slow := make(chan wsEnvelope, 1)
	h.register(normal)
	id := h.register(slow)
	position := messagePosition{At: 42, Order: 1}
	if h.broadcast("", position) || !h.broadcast("a", position) || h.broadcast("a", position) || !h.broadcast("b", position) {
		t.Fatal("duplicate, empty or unrelated session debounce incorrect")
	}
	now = now.Add(h.window)
	if !h.broadcast("a", position) {
		t.Fatal("did not notify at debounce deadline")
	}
	for _, want := range []string{"a", "b", "a"} {
		select {
		case env := <-normal:
			if env.Type != "session_unread" || env.Data.(sessionUnreadEvent).SessionID != want || env.ID != 0 {
				t.Fatalf("wrong transient notification: %+v", env)
			}
		default:
			t.Fatal("slow tab prevented delivery to healthy tab")
		}
	}
	h.unregister(id)
	<-slow
	h.broadcast("c", position)
	if len(slow) != 0 {
		t.Fatal("closed tab still received broadcast")
	}
}
