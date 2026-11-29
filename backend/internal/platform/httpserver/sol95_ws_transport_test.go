package httpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

type sol95WSTransport struct {
	ctx         context.Context
	readMode    websocket.MessageType
	readData    []byte
	readErr     error
	writeMode   websocket.MessageType
	writeData   []byte
	writeErr    error
	writes      int
	pingErr     error
	closeCode   websocket.StatusCode
	closeReason string
	closeErr    error
	limit       int64
}

func (s *sol95WSTransport) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	s.ctx = ctx
	return s.readMode, s.readData, s.readErr
}
func (s *sol95WSTransport) Write(ctx context.Context, mode websocket.MessageType, data []byte) error {
	s.ctx, s.writeMode, s.writeData = ctx, mode, data
	s.writes++
	return s.writeErr
}
func (s *sol95WSTransport) Ping(ctx context.Context) error {
	s.ctx = ctx
	return s.pingErr
}
func (s *sol95WSTransport) Close(code websocket.StatusCode, reason string) error {
	s.closeCode, s.closeReason = code, reason
	return s.closeErr
}
func (s *sol95WSTransport) SetReadLimit(value int64) { s.limit = value }

func TestUnitWebSocketReadsTextOnlyAndKeepsTransportErrors(t *testing.T) {
	failure := errors.New("peer disconnected")
	for _, tc := range []struct {
		name    string
		mode    websocket.MessageType
		failure error
	}{
		{"text", websocket.MessageText, nil},
		{"binary", websocket.MessageBinary, nil},
		{"read failed", websocket.MessageText, failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := &sol95WSTransport{readMode: tc.mode, readData: []byte(`{"type":"task.updated"}`), readErr: tc.failure}
			c := boundedWSConn(wire)
			if wire.limit != 1<<20 {
				t.Fatalf("read limit = %d", wire.limit)
			}
			got, err := c.Read(t.Context())
			if wire.ctx != t.Context() {
				t.Error("read did not keep request context")
			}
			switch tc.name {
			case "text":
				if err != nil || string(got) != string(wire.readData) {
					t.Fatalf("text frame = %q, %v", got, err)
				}
			case "binary":
				if got != nil || err == nil || !strings.Contains(err.Error(), "只接受文本帧") {
					t.Fatalf("binary frame = %q, %v", got, err)
				}
			default:
				if got != nil || !errors.Is(err, failure) {
					t.Fatalf("failed read = %q, %v", got, err)
				}
			}
		})
	}
}

func TestUnitWebSocketFramesUseTextAndForwardCloseAndPing(t *testing.T) {
	ctx := t.Context()
	wire := &sol95WSTransport{}
	c := boundedWSConn(wire)
	if err := c.WriteJSON(ctx, map[string]string{"type": "event"}); err != nil || wire.writes != 1 ||
		wire.writeMode != websocket.MessageText || string(wire.writeData) != `{"type":"event"}` || wire.ctx != ctx {
		t.Fatalf("send = %v, transport = %+v", err, wire)
	}
	var typeErr *json.UnsupportedTypeError
	if err := c.WriteJSON(ctx, make(chan bool)); !errors.As(err, &typeErr) || wire.writes != 1 {
		t.Fatalf("unserializable frame = %v, writes=%d", err, wire.writes)
	}
	failure := errors.New("peer disconnected")
	wire.writeErr = failure
	if err := c.WriteJSON(ctx, "hello"); !errors.Is(err, failure) || wire.writes != 2 {
		t.Fatalf("send error = %v, writes=%d", err, wire.writes)
	}
	wire.pingErr = failure
	if err := c.Ping(ctx); !errors.Is(err, failure) || wire.ctx != ctx {
		t.Fatalf("ping = %v, context = %v", err, wire.ctx)
	}
	wire.closeErr = failure
	if err := c.Close(CloseGoingAway, "restart"); !errors.Is(err, failure) ||
		wire.closeCode != websocket.StatusGoingAway || wire.closeReason != "restart" {
		t.Fatalf("close = %v, code=%d, reason=%q", err, wire.closeCode, wire.closeReason)
	}
}

type sol95WebSocketHijacker struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (w sol95WebSocketHijacker) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.conn, bufio.NewReadWriter(bufio.NewReader(w.conn), bufio.NewWriter(w.conn)), nil
}

func TestUnitWebSocketHandshakeUpgradesAnInMemoryPeer(t *testing.T) {
	server, peer := net.Pipe()
	defer server.Close()
	defer peer.Close()
	response := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "http://local.test/api/ws", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	socket, err := AcceptWS(sol95WebSocketHijacker{response, server}, req)
	if err != nil || socket == nil || response.Code != http.StatusSwitchingProtocols ||
		response.Header().Get("Sec-WebSocket-Accept") == "" || !strings.EqualFold(response.Header().Get("Upgrade"), "websocket") {
		t.Fatalf("upgrade = %v, status=%d, headers=%v, error=%v", socket, response.Code, response.Header(), err)
	}
}
