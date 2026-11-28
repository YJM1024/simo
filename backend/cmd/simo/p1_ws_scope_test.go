package main

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"simo/internal/platform/llm"
)

func p1SubscribeTo(t *testing.T, s *p1SessionServer, scope string, inQuery bool) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	address := "ws" + strings.TrimPrefix(s.server.URL, "http") + "/api/ws"
	if inQuery {
		address += "?since=0&sessionId=" + url.QueryEscape(scope)
	}
	conn, _, err := websocket.Dial(ctx, address, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	var hello p1WireFrame
	if err := wsjson.Read(ctx, conn, &hello); err != nil || hello.Type != "hello" {
		t.Fatalf("hello=%+v err=%v", hello, err)
	}
	if !inQuery {
		if err := wsjson.Write(ctx, conn, map[string]any{"type": "subscribe", "data": map[string]any{"sessionId": scope, "since": 0}}); err != nil {
			t.Fatal(err)
		}
	}
	return conn
}

func TestIntegrationP1ScopedSocketLiveAndReplay(t *testing.T) {
	t.Setenv("SIMO_HOME", t.TempDir())
	p := &p1ControlledProvider{started: make(chan p1ControlledTurn, 4)}
	s := startP1SessionServer(t, p)
	child := s.draft(t, "main", "子会话")
	local := p1SubscribeTo(t, s, child, true)
	root := p1SubscribeTo(t, s, "main", false)
	s.send(t, child, "需要核对的数据", "ws-child")
	getTurn := func() p1ControlledTurn {
		t.Helper()
		select {
		case turn := <-p.started:
			return turn
		case <-time.After(5 * time.Second):
			t.Fatal("worker did not open model stream")
			return p1ControlledTurn{}
		}
	}
	first := getTurn()
	first.next <- llm.Event{Kind: llm.KindDelta, Delta: "@@CATEGORY: consultation\n子会话流式第一段"}
	p1Until(t, local, func(f p1WireFrame) bool {
		return f.Type == "reply.delta" && f.Data.SessionID == child && strings.Contains(f.Data.Delta, "第一段")
	})
	// The client opens the root while the child model still owns a live reply.
	secondRoot := p1SubscribeTo(t, s, "main", true)
	first.next <- llm.Event{Kind: llm.KindDelta, Delta: "子会话流式末段"}
	first.next <- llm.Event{Kind: llm.KindDone, Done: true}
	p1Until(t, local, func(f p1WireFrame) bool { return f.Type == "reply.done" && f.Data.SessionID == child })
	empty, _ := s.request(t, "GET", "/api/messages?sessionId=main", nil, 200, "")
	if len(empty.Messages) != 0 {
		t.Fatal("root persisted child messages", empty.Messages)
	}
	// A subsequent real action is a deterministic barrier, so absence assertions
	// cover the whole earlier stream without sleeping or relying on a timeout.
	s.send(t, "main", "主会话自己的消息", "ws-root")
	second := getTurn()
	second.next <- llm.Event{Kind: llm.KindDelta, Delta: "@@CATEGORY: consultation\n主会话自己的回复"}
	second.next <- llm.Event{Kind: llm.KindDone, Done: true}
	replay := p1SubscribeTo(t, s, "main", true)
	for _, socket := range []*websocket.Conn{root, secondRoot, replay} {
		frames := p1Until(t, socket, func(f p1WireFrame) bool { return f.Type == "reply.done" && f.Data.SessionID == "main" })
		for _, f := range frames {
			switch f.Type {
			case "message.created", "message.delta", "message.done", "reply.created", "reply.delta", "reply.done", "reply.retracted", "trace.reasoning":
				if f.Data.SessionID != "main" || strings.Contains(f.Data.Delta, "子会话流式") {
					t.Fatalf("cross-session body: %+v", f)
				}
			}
		}
	}
}
