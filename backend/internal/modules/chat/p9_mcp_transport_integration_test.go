package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"simo/internal/platform/llm"
)

func TestIntegrationP9InterruptedTLSMCPResultDoesNotRepeatAnApprovedCall(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	const host = "example.com"
	const pinned = "93.184.216.34:443"
	const secret = "fixture-origin-token"
	t.Setenv("MCP_P9_TLS_KEY", secret)
	manifest := `{"servers":[{"id":"secure","transport":"http","url":"https://` + host + `/mcp",` +
		`"allowTools":["echo"],"headerRefs":{"X-API-Key":"MCP_P9_TLS_KEY"}},` +
		`{"id":"legacy","transport":"sse","url":"https://` + host + `/legacy",` +
		`"allowTools":["echo"],"headerRefs":{"X-API-Key":"MCP_P9_TLS_KEY"}}]}`
	if err := os.WriteFile(filepath.Join(site.chat.sandbox.Home, "mcp.local.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	var calls, sessions, unrelatedLookups atomic.Int64
	var relocated atomic.Bool
	var probeInput atomic.Int32
	const (
		normalProbe = iota
		invalidReply
		incompleteEvent
		oversizedEvent
		excessiveNotifications
		rejectedNotification
	)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host || r.TLS == nil || r.Header.Get("X-API-Key") != secret {
			http.Error(w, "incorrect fixture origin", http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/legacy" && r.Method == http.MethodGet {
			http.Error(w, "the legacy SSE replica is unavailable", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path != "/mcp" || r.Method != http.MethodPost {
			http.Error(w, "incorrect fixture route", http.StatusBadRequest)
			return
		}
		if relocated.Load() {
			w.Header().Set("Location", "https://unregistered.example.com/mcp")
			w.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		var request struct {
			ID     int64  `json:"id"`
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid fixture envelope", http.StatusBadRequest)
			return
		}
		if request.Method != "initialize" && (r.Header.Get("Mcp-Session-Id") == "" || r.Header.Get("MCP-Protocol-Version") != "2025-11-25") {
			http.Error(w, "missing fixture session", http.StatusBadRequest)
			return
		}
		var result any
		w.Header().Set("Content-Type", "application/json")
		switch request.Method {
		case "initialize":
			switch probeInput.Load() {
			case invalidReply:
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "event: ping\n\nevent: message\ndata: not valid JSON-RPC\n\n")
				return
			case incompleteEvent:
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "event: message\ndata: {")
				return
			case oversizedEvent:
				w.Header().Set("Content-Type", "text/event-stream")
				for range 2 {
					_, _ = fmt.Fprintf(w, "data: %s\n", strings.Repeat("x", mcpMaxMessage/2))
				}
				_, _ = fmt.Fprint(w, "\n")
				return
			case excessiveNotifications:
				w.Header().Set("Content-Type", "text/event-stream")
				for range 64 {
					_, _ = fmt.Fprint(w, "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\"}\n\n")
				}
				return
			}
			w.Header().Set("Mcp-Session-Id", fmt.Sprintf("fixture-%d", sessions.Add(1)))
			result = map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]any{"version": "1.0.0"}}
		case "notifications/initialized":
			if probeInput.Load() == rejectedNotification {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			return
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "echo", "inputSchema": map[string]string{"type": "object"}}}}
		case "tools/call":
			attempt := calls.Add(1)
			if attempt == 1 {
				w.Header().Set("Content-Length", "256")
				_, _ = w.Write([]byte(`{"jsonrpc":`))
				return
			}
			result = map[string]any{"structuredContent": map[string]string{"receipt": fmt.Sprintf("confirmed call %d", attempt)}}
		default:
			http.Error(w, "unexpected fixture method", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
	}))
	t.Cleanup(server.Close)
	base := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = base })
	http.DefaultTransport = server.Client().Transport.(*http.Transport).Clone()
	site.chat.webResolver = webResolveFunc(func(_ context.Context, name string) ([]net.IPAddr, error) {
		if name != host {
			unrelatedLookups.Add(1)
			return nil, errors.New("unmapped fixture host")
		}
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	})
	site.chat.webDial = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != pinned {
			return nil, errors.New("unexpected route")
		}
		// Connect only to the fixture after the production client validates its
		// advertised address. TLS still validates the certificate and host name.
		return new(net.Dialer).DialContext(ctx, network, server.Listener.Addr().String())
	}
	mux := http.NewServeMux()
	site.chat.Register(mux)
	const catalog = "/api/capabilities"
	p9Request(t, mux, "PUT", catalog+"/mcp/secure", map[string]bool{"enabled": true}, 200)
	request := func() string {
		t.Helper()
		return p9Request(t, mux, "POST", catalog+"/mcp.secure.echo/run",
			map[string]any{"sessionId": site.work}, 202)["approvalId"].(string)
	}
	decision := map[string]string{"decision": "allow_once"}
	first := request()
	if calls.Load() != 0 {
		t.Fatal("catalog browsing called the tool before approval")
	}
	failed := p9Request(t, mux, "POST", "/api/approvals/"+first, decision, 200)
	if result := fmt.Sprint(failed["result"]); !strings.Contains(result, "unexpected EOF") || strings.Contains(result, secret) || calls.Load() != 1 {
		t.Fatalf("lost result was fabricated or retried: %v; tool calls %d", failed, calls.Load())
	}
	p9Request(t, mux, "POST", "/api/approvals/"+first, decision, 409)
	if calls.Load() != 1 {
		t.Fatal("replayed approval executed the external tool twice")
	}
	second := request()
	if second == first {
		t.Fatal("a new run reused a consumed authorization")
	}
	completed := p9Request(t, mux, "POST", "/api/approvals/"+second, decision, 200)
	if !strings.Contains(fmt.Sprint(completed["result"]), "confirmed call 2") || calls.Load() != 2 || sessions.Load() != 3 {
		t.Fatalf("resubmission did not complete once in a new TLS session: %v; %d calls / %d sessions", completed, calls.Load(), sessions.Load())
	}
	relocated.Store(true)
	check := func() map[string]any {
		t.Helper()
		return p9Request(t, mux, "POST", catalog+"/mcp/secure/check", nil, 200)["server"].(map[string]any)
	}
	blocked := check()
	if blocked["available"] != false || !strings.Contains(fmt.Sprint(blocked["reason"]), "HTTP 307") ||
		strings.Contains(fmt.Sprint(blocked), secret) || unrelatedLookups.Load() != 0 {
		t.Fatalf("MCP connection followed the credentialed redirect or returned the wrong state: %+v", blocked)
	}
	relocated.Store(false)
	if repaired := check(); repaired["available"] != true || repaired["toolCount"] != float64(1) || calls.Load() != 2 {
		t.Fatalf("operator retries did not recover metadata without repeating the tool: %+v", repaired)
	}
	assertProbeUnavailable := func(want string) {
		t.Helper()
		failed := check()
		if reason := fmt.Sprint(failed["reason"]); failed["available"] != false || !strings.Contains(reason, want) ||
			strings.Contains(reason, secret) {
			t.Fatalf("MCP diagnostics did not report %q safely: %+v", want, failed)
		}
	}
	t.Setenv("MCP_P9_TLS_KEY", "")
	assertProbeUnavailable("凭据不可用")
	t.Setenv("MCP_P9_TLS_KEY", secret)
	for _, scenario := range []struct {
		mode   int32
		reason string
	}{
		{invalidReply, "不是有效 JSON-RPC"},
		{incompleteEvent, "消息已中断"},
		{oversizedEvent, "消息超过大小上限"},
		{excessiveNotifications, "超过回复前允许的消息数"},
		{rejectedNotification, "HTTP 503"},
	} {
		probeInput.Store(scenario.mode)
		assertProbeUnavailable(scenario.reason)
	}
	probeInput.Store(normalProbe)
	if repaired := check(); repaired["available"] != true || repaired["toolCount"] != float64(1) || calls.Load() != 2 {
		t.Fatalf("credential and stream repairs did not recover catalog without repeating tools: %+v", repaired)
	}
	legacy := p9Request(t, mux, "POST", catalog+"/mcp/legacy/check", nil, 200)["server"].(map[string]any)
	if legacy["available"] != false || !strings.Contains(fmt.Sprint(legacy["reason"]), "HTTP 503") ||
		strings.Contains(fmt.Sprint(legacy), secret) || calls.Load() != 2 {
		t.Fatalf("legacy SSE outage was not isolated from the already confirmed tool: %+v", legacy)
	}
}
