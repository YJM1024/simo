package chat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestUnitP9MCPTransportDistinguishesReadResponseAndOutputFailures(t *testing.T) {
	target, err := url.Parse("https://mcp.fixture.test/messages")
	if err != nil {
		t.Fatal(err)
	}
	offline := errors.New("fixture connection dropped")
	transports := []struct {
		name, want string
		media      string
		body       func() io.ReadCloser
	}{
		{"interrupted JSON response", offline.Error(), "application/json", func() io.ReadCloser { return p9BrokenBody{offline} }},
		{"incomplete event", "无法读取", "text/event-stream; charset=utf-8", func() io.ReadCloser { return io.NopCloser(strings.NewReader("event: message\n")) }},
		{"oversized multiline event", "超过大小上限", "text/event-stream", func() io.ReadCloser {
			line := "data: " + strings.Repeat("x", mcpMaxMessage/2) + "\n"
			return io.NopCloser(strings.NewReader(line + line + "\n"))
		}},
		{"similar media type", "不是有效 JSON-RPC", "text/event-stream-other", func() io.ReadCloser {
			return io.NopCloser(strings.NewReader("data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n\n"))
		}},
	}
	for _, tc := range transports {
		t.Run(tc.name, func(t *testing.T) {
			rpc := &mcpHTTPClient{ctx: t.Context(), url: target, client: &http.Client{Transport: unitP9RoundTrip(func(_ *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {tc.media}}, Body: tc.body()}, nil
			})}}
			if err := rpc.call("initialize", nil, &map[string]any{}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("transport reported an unrelated result: %v", err)
			}
		})
	}
	rpc := &mcpHTTPClient{ctx: context.Background(), url: target, client: &http.Client{Transport: unitP9RoundTrip(func(*http.Request) (*http.Response, error) {
		return nil, offline
	})}}
	if err := rpc.openLegacyStream(); err == nil || !strings.Contains(err.Error(), "连接 MCP 网络服务失败") {
		t.Fatalf("MCP stream opened without a connection: %v", err)
	}
	if err := rpc.call("initialize", map[string]any{"invalid": make(chan string)}, &map[string]any{}); err == nil ||
		!strings.Contains(err.Error(), "unsupported type") {
		t.Fatalf("unserializable input escaped the codec: %v", err)
	}
	wire := &p9FailAfterRequest{}
	process := &mcpRPC{
		encoder: json.NewEncoder(wire),
		scanner: bufio.NewScanner(strings.NewReader(`{"jsonrpc":"2.0","id":"ping-fixture","method":"ping"}` + "\n")),
	}
	if err := process.call("initialize", nil, &map[string]any{}); err == nil || !strings.Contains(err.Error(), "写入 MCP 响应失败") ||
		wire.writes != 2 {
		t.Fatalf("closed output did not stop a pending server ping: writes=%d error=%v", wire.writes, err)
	}
}

func TestUnitP9MCPEventWithoutDataDoesNotSetTheNextRecordType(t *testing.T) {
	raw := "event: endpoint\n\n: keepalive\ndata: {\"state\":\"healthy\"}\n\n"
	kind, data, err := readMCPEvent(mcpEventScanner(strings.NewReader(raw)))
	if err != nil || kind != "" || data != `{"state":"healthy"}` {
		t.Fatalf("an empty event polluted the next message: %q %q (%v)", kind, data, err)
	}
}

func TestUnitP9CanceledMaintenancePreservesHealthyMCPStateAndRealFailureDisablesIt(t *testing.T) {
	store := newCapabilityStore(t.TempDir(), t.TempDir())
	store.initialize()
	node := capability{ID: "mcp.sample.echo", Name: "Echo", Kind: "mcp", serverID: "sample", Enabled: true, Available: true}
	server := mcpServer{ID: "sample", Enabled: true, Available: true, ToolCount: 1, Transport: "http", version: "installed"}
	store.nodes[node.ID] = node
	store.servers[server.ID] = server
	store.servers["z-last"] = mcpServer{ID: "z-last"}
	store.servers["a-first"] = mcpServer{ID: "a-first"}
	m := &Module{capabilities: store}
	mux := http.NewServeMux()
	m.registerCapabilities(mux)
	const root = "/api/capabilities/mcp"
	cancelled, stop := context.WithCancel(t.Context())
	stop()
	for _, row := range []struct{ method, suffix, code string }{
		{"POST", "/sample/check", "mcp_check_canceled"},
		{"PUT", "/sample", "mcp_toggle_canceled"},
	} {
		request := httptest.NewRequestWithContext(cancelled, row.method, "http://127.0.0.1:8787"+root+row.suffix, strings.NewReader(`{"enabled":true}`))
		request.RemoteAddr = "127.0.0.1:3100"
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		if response.Code != http.StatusRequestTimeout || !strings.Contains(response.Body.String(), row.code) {
			t.Fatalf("canceled request was published or had an unrelated result: %d %s", response.Code, response.Body)
		}
		if current, ok := store.find(node.ID); !ok || !current.Available || !current.Enabled {
			t.Fatalf("canceled operator request unpublished healthy MCP capabilities: %+v", current)
		}
	}
	ordered := p9Request(t, mux, "GET", root, nil, 200)["servers"].([]any)
	if ordered[0].(map[string]any)["id"] != "a-first" || ordered[1].(map[string]any)["id"] != "sample" ||
		ordered[2].(map[string]any)["id"] != "z-last" {
		t.Fatalf("MCP inventory order was inconsistent: %v", ordered)
	}
	p9Request(t, mux, "PUT", root+"/sample", map[string]bool{"enabled": true}, 409)
	current, _ := m.findMCPServer(server.ID)
	if current.Available || !current.Enabled || current.ToolCount != 0 || current.Reason == "" {
		t.Fatalf("an actual production connection failure did not hide unhealthy tools: %+v", current)
	}
}

type p9BrokenBody struct{ err error }

func (r p9BrokenBody) Read([]byte) (int, error) { return 0, r.err }
func (r p9BrokenBody) Close() error             { return nil }

type p9FailAfterRequest struct{ writes int }

func (w *p9FailAfterRequest) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == 1 {
		return len(p), nil
	}
	return 0, io.ErrClosedPipe
}
