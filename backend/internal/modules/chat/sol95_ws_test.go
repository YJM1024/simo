package chat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	coreSession "simo/internal/core/session"
	"simo/internal/platform/httpserver"
)

type closeNotice struct {
	code   int
	reason string
}

type chatSocketScript struct {
	input    chan []byte
	output   chan wsEnvelope
	closed   chan closeNotice
	writeErr error
	ping     func() error
}

func (s *chatSocketScript) Read(ctx context.Context) ([]byte, error) {
	select {
	case p, ok := <-s.input:
		if !ok {
			return nil, io.EOF
		}
		return p, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *chatSocketScript) WriteJSON(ctx context.Context, payload any) error {
	if s.writeErr != nil {
		return s.writeErr
	}
	select {
	case s.output <- payload.(wsEnvelope):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *chatSocketScript) Ping(context.Context) error { return s.ping() }

func (s *chatSocketScript) Close(code int, reason string) error {
	s.closed <- closeNotice{code, reason}
	return nil
}

type wsEventScript struct {
	chatEvents
	subscriptions chan struct{}
	unsubscribed  chan struct{}
	replayFrom    chan int64
	events        []eventlog.Event
}

func newWSEventScript() *wsEventScript {
	return &wsEventScript{
		subscriptions: make(chan struct{}, 8),
		unsubscribed:  make(chan struct{}, 8),
		replayFrom:    make(chan int64, 8),
	}
}

func (e *wsEventScript) Subscribe(ctx context.Context) (<-chan eventlog.Event, func()) {
	e.subscriptions <- struct{}{}
	return nil, func() { e.unsubscribed <- struct{}{} }
}

func (e *wsEventScript) Replay(_ context.Context, seq int64) ([]eventlog.Event, error) {
	e.replayFrom <- seq
	return e.events, nil
}

func awaitChatTest[T any](t *testing.T, ch <-chan T, label string) T {
	t.Helper()
	select {
	case msg := <-ch:
		return msg
	case <-time.After(2 * time.Second):
		t.Fatalf("did not observe %s before test deadline", label)
		var zero T
		return zero
	}
}

func startUnitSocket(t *testing.T, m *Module, route string) (*chatSocketScript, <-chan struct{}) {
	t.Helper()
	s := &chatSocketScript{input: make(chan []byte, 20), output: make(chan wsEnvelope, 20), closed: make(chan closeNotice, 4)}
	done := make(chan struct{})
	r := httptest.NewRequest("GET", route, nil).WithContext(t.Context())
	go func() {
		m.serveWS(r, s)
		close(done)
	}()
	t.Cleanup(func() {
		close(s.input)
		awaitChatTest(t, done, "socket handler shutdown")
	})
	hello := awaitChatTest(t, s.output, "hello frame")
	if hello.Type != "hello" || hello.Data.(helloPayload).At <= 0 {
		t.Fatalf("first frame = %+v", hello)
	}
	return s, done
}

func assertSocketError(t *testing.T, ch <-chan wsEnvelope, code, text, message string) {
	t.Helper()
	got := awaitChatTest(t, ch, "protocol error")
	data, ok := got.Data.(errorPayload)
	if !ok || got.Type != "error" || data.Code != code || data.Text != text || !strings.Contains(data.Message, message) {
		t.Fatalf("error = %+v, want %s/%s/%s", got, code, text, message)
	}
}

func TestUnitSol95WebSocketRejectsInvalidFramesAndRetainsTypedUserErrors(t *testing.T) {
	f := unitLoop(t)
	journal := newWSEventScript()
	f.m.events = journal
	f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{
		{ID: "workspace", Archived: 1},
	}}
	s, _ := startUnitSocket(t, f.m, "/api/ws?sessionId=workspace")

	for _, tc := range []struct{ frame, code, echo, message string }{
		{"banana", "bad_request", "", "帧不是合法 JSON"},
		{`{"type":"subscribe","data":[]}`, "bad_request", "", "subscribe.data 非法"},
		{`{"type":"chat","data":[]}`, "bad_request", "", "chat.data 非法"},
		{`{"type":"correct","data":[]}`, "bad_request", "", "correct.data 非法"},
		{`{"type":"correct","data":{"targetMessageId":"prior","text":"my correction"}}`, "edit_disabled", "my correction", "已禁用"},
		{`{"type":"other"}`, "bad_request", "", "未知帧类型"},
		{`{"type":"chat","data":{"text":"submit quote"}}`, "session_archived", "submit quote", "会话已归档"},
		{`{"type":"chat","data":{"sessionId":"unknown","text":"second quote"}}`, "session_not_found", "second quote", "会话不存在"},
		{`{"type":"correct","data":{"text":"new correction"}}`, "internal", "", "修正失败"},
	} {
		s.input <- []byte(tc.frame)
		assertSocketError(t, s.output, tc.code, tc.echo, tc.message)
	}
	s.input <- []byte(`{"type":"ping"}`)
	s.input <- []byte(`{"type":"other"}`)
	assertSocketError(t, s.output, "bad_request", "", "未知帧类型")
	if len(journal.subscriptions) != 1 || len(journal.replayFrom) != 0 {
		t.Fatalf("invalid/duplicate frames created wrong subscriptions: live=%d replay=%d", len(journal.subscriptions), len(journal.replayFrom))
	}
}

func TestUnitWebSocketAcknowledgesOnlyExplicitSubscriptionsAfterRegistration(t *testing.T) {
	f := unitLoop(t)
	journal := newWSEventScript()
	f.m.events = journal
	s, _ := startUnitSocket(t, f.m, "/api/ws?sessionId=owner")
	s.input <- []byte(`{"type":"subscribe","data":{"sessionId":"owner"}}`)
	s.input <- []byte(`{"type":"other"}`)
	assertSocketError(t, s.output, "bad_request", "", "未知帧类型")

	s.input <- []byte(`{"type":"subscribe","data":{"sessionId":"ignored","ack":true}}`)
	ack := awaitChatTest(t, s.output, "subscription acknowledgement")
	data, _ := json.Marshal(ack.Data)
	if ack.Type != "subscribed" || ack.ID != 0 || string(data) != `{"sessionId":"owner"}` {
		t.Fatalf("subscription acknowledgement = %+v (%s)", ack, data)
	}
	if len(journal.subscriptions) != 1 || len(journal.replayFrom) != 0 {
		t.Fatalf("acknowledgement created the wrong subscriptions: live=%d replay=%d", len(journal.subscriptions), len(journal.replayFrom))
	}
}

func TestUnitSol95WebSocketReplaysFromQueryOrExplicitSubscription(t *testing.T) {
	for _, tc := range []struct {
		name, route, frame string
		since              int64
	}{
		{"query binding is fixed before client frames", "/api/ws?since=14&sessionId=owner", `{"type":"subscribe","data":{"sessionId":"other","since":2}}`, 14},
		{"client subscription adopts scope and normalizes negative offset", "/api/ws?since=invalid", `{"type":"subscribe","data":{"sessionId":"owner","since":-2}}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			journal := newWSEventScript()
			f.m.events = journal
			f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "owner", Archived: 1}, {ID: "other"}}}
			journal.events = []eventlog.Event{
				{ID: 15, Type: eventlog.TypeMessageDelta, Payload: []byte(`{"id":"private","sessionId":"other","delta":"context for another session"}`)},
				{ID: 16, Type: eventlog.TypeMessageDelta, Payload: []byte(`{"id":"visible","sessionId":"owner","delta":"new material"}`)},
			}
			socket, _ := startUnitSocket(t, f.m, tc.route)
			socket.input <- []byte(tc.frame)
			if from := awaitChatTest(t, journal.replayFrom, "subscription replay"); from != tc.since {
				t.Fatalf("replay watermark = %d, want %d", from, tc.since)
			}
			frame := awaitChatTest(t, socket.output, "owned replay event")
			if frame.ID != 16 || frame.Type != eventlog.TypeMessageDelta {
				t.Fatalf("subscription delivered wrong scoped event: %+v", frame)
			}
			socket.input <- []byte(`{"type":"chat","data":{"text":"still owner scope"}}`)
			assertSocketError(t, socket.output, "session_archived", "still owner scope", "会话已归档")
			if len(journal.subscriptions) != 1 {
				t.Fatalf("later subscription changed owner scope")
			}
		})
	}
}

func TestUnitSol95WebSocketStopTargetsNamedReplyInTheSession(t *testing.T) {
	f := unitLoop(t)
	journal := newWSEventScript()
	f.m.events = journal
	oldCtx, oldCancel := context.WithCancel(t.Context())
	defer oldCancel()
	recentCtx, recentCancel := context.WithCancel(t.Context())
	defer recentCancel()
	otherCtx, otherCancel := context.WithCancel(t.Context())
	defer otherCancel()
	retracted := make(chan struct{})
	close(retracted)
	f.m.active["named"] = &activeTurn{ReplyID: "named", SessionID: "owner", StartedAt: 10, cancel: oldCancel, done: retracted}
	f.m.active["recent"] = &activeTurn{ReplyID: "recent", SessionID: "owner", StartedAt: 15, cancel: recentCancel, done: retracted}
	f.m.active["other"] = &activeTurn{ReplyID: "other", SessionID: "foreign", StartedAt: 20, cancel: otherCancel, done: retracted}
	socket, _ := startUnitSocket(t, f.m, "/api/ws?sessionId=owner")
	socket.input <- []byte(`{"type":"correct","data":{"messageId":"foreign"}}`)
	socket.input <- []byte(`{"type":"correct","data":{"messageId":"named"}}`)
	socket.input <- []byte(`{"type":"other"}`)
	assertSocketError(t, socket.output, "bad_request", "", "未知帧类型")
	if !errors.Is(oldCtx.Err(), context.Canceled) || recentCtx.Err() != nil || otherCtx.Err() != nil {
		t.Fatalf("targeted stop crossed scope or selected latest: named=%v latest=%v foreign=%v", oldCtx.Err(), recentCtx.Err(), otherCtx.Err())
	}
}

func TestUnitSol95WebSocketWriterHandlesTransportFailureAndHeartbeat(t *testing.T) {
	t.Run("write failure closes connection", func(t *testing.T) {
		f := unitLoop(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		socket := &chatSocketScript{closed: make(chan closeNotice, 2), writeErr: errors.New("closed")}
		out := make(chan wsEnvelope, 4)
		out <- wsEnvelope{Type: "hello"}
		f.m.writeWSFrames(ctx, cancel, socket, out, nil)
		notice := awaitChatTest(t, socket.closed, "write failure close")
		if notice.code != httpserver.CloseGoingAway || notice.reason != "write failed" || !errors.Is(ctx.Err(), context.Canceled) {
			t.Fatalf("write failure = %+v canceled=%v", notice, ctx.Err())
		}
	})
	t.Run("ping failure cancels writer", func(t *testing.T) {
		f := unitLoop(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		pings := 0
		socket := &chatSocketScript{ping: func() error {
			pings++
			return errors.New("peer lost")
		}}
		heartbeat := make(chan time.Time, 1)
		heartbeat <- time.Time{}
		f.m.writeWSFrames(ctx, cancel, socket, nil, heartbeat)
		if pings != 1 || !errors.Is(ctx.Err(), context.Canceled) {
			t.Fatalf("missing heartbeat did not cancel writer: pings=%d err=%v", pings, ctx.Err())
		}
	})
	t.Run("closed queue exits with no writes", func(t *testing.T) {
		f := unitLoop(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		socket := &chatSocketScript{output: make(chan wsEnvelope, 1)}
		out := make(chan wsEnvelope)
		close(out)
		f.m.writeWSFrames(ctx, cancel, socket, out, nil)
		if ctx.Err() != nil || len(socket.output) != 0 {
			t.Fatal("closed queue emitted unexpected frames")
		}
	})
}

func TestUnitSol95WebSocketHandshakeAndCursorContract(t *testing.T) {
	f := unitLoop(t)
	response := httptest.NewRecorder()
	mux := http.NewServeMux()
	f.m.Register(mux)
	mux.ServeHTTP(response, httptest.NewRequest("GET", "/api/ws", nil))
	if response.Code != 426 || !strings.Contains(strings.ToLower(response.Body.String()), "websocket") {
		t.Fatalf("invalid upgrade was accepted: %d %s", response.Code, response.Body)
	}
	type result struct {
		at int64
		ok bool
	}
	want := []result{{0, false}, {0, false}, {0, false}, {0, true}, {12, true}}
	var got []result
	for _, raw := range []string{"", "-5", "overflow9999999999", "0", " 12 "} {
		at, ok := parseSince(raw)
		got = append(got, result{at, ok})
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cursor handling = %v, want %v", got, want)
	}
}
