package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"simo/internal/platform/llm"
)

func TestIntegrationP9MCPRequestsKeepLastHealthyInventoryOnCancellationAndRejectStaleProbes(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	configPath := filepath.Join(site.chat.sandbox.Home, "mcp.local.json")
	writeConfig := func(endpoint string) {
		t.Helper()
		raw := fmt.Sprintf(`{"servers":[{"id":"inventory","transport":"http","url":"https://mcp.fixture.test/%s","allowTools":["echo"]}]}`, endpoint)
		if err := os.WriteFile(configPath, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig("original")
	site.chat.webResolver = webResolveFunc(func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	})
	type probeGate struct {
		entered chan struct{}
		resume  chan struct{}
	}
	var nextProbe atomic.Pointer[probeGate]
	sol30SetToolTransport(t, func(request *http.Request) (*http.Response, error) {
		var frame struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		if err := json.NewDecoder(request.Body).Decode(&frame); err != nil {
			return nil, err
		}
		if request.URL.Host != "mcp.fixture.test" {
			return nil, fmt.Errorf("unexpected MCP host %s", request.URL.Host)
		}
		switch frame.Method {
		case "initialize":
			if gate := nextProbe.Swap(nil); gate != nil {
				close(gate.entered)
				select {
				case <-request.Context().Done():
					return nil, request.Context().Err()
				case <-gate.resume:
				}
			}
			body := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"version":"1.3.0"}}}`, frame.ID)
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		case "notifications/initialized":
			return &http.Response{StatusCode: 202, Header: make(http.Header), Body: http.NoBody}, nil
		case "tools/list":
			body := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":{"tools":[{"name":"echo","inputSchema":{"type":"object"}}]}}`, frame.ID)
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		default:
			return nil, fmt.Errorf("unexpected MCP method %s", frame.Method)
		}
	})
	mux := http.NewServeMux()
	site.chat.Register(mux)
	const base = "/api/capabilities"
	const server = base + "/mcp/inventory"
	const tool = base + "/mcp.inventory.echo"
	enabled := p9Request(t, mux, "PUT", server, map[string]any{"enabled": true}, 200)["server"].(map[string]any)
	if enabled["enabled"] != true || enabled["available"] != true {
		t.Fatalf("expected the healthy inventory to be published: %v", enabled)
	}
	beginProbe := func(method, route string) (*probeGate, context.CancelFunc, <-chan *httptest.ResponseRecorder) {
		t.Helper()
		gate := &probeGate{entered: make(chan struct{}), resume: make(chan struct{})}
		nextProbe.Store(gate)
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		t.Cleanup(cancel)
		response := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			request := httptest.NewRequest(method, "http://127.0.0.1:8787"+route, strings.NewReader(`{"enabled":true}`)).WithContext(ctx)
			request.RemoteAddr = "127.0.0.1:3100"
			recorder := httptest.NewRecorder()
			mux.ServeHTTP(recorder, request)
			response <- recorder
		}()
		select {
		case <-gate.entered:
		case <-ctx.Done():
			t.Fatal("MCP request never entered its handshake")
		}
		return gate, cancel, response
	}
	await := func(response <-chan *httptest.ResponseRecorder, status int, marker string) {
		t.Helper()
		select {
		case recorder := <-response:
			if recorder.Code != status || !strings.Contains(recorder.Body.String(), marker) {
				t.Fatalf("unexpected probe result %d: %s", recorder.Code, recorder.Body.String())
			}
		case <-time.After(8 * time.Second):
			t.Fatal("MCP request did not terminate")
		}
	}
	for _, row := range []struct {
		method, route, code string
	}{
		{"POST", server + "/check", "mcp_check_canceled"},
		{"PUT", server, "mcp_toggle_canceled"},
	} {
		_, cancel, response := beginProbe(row.method, row.route)
		busy := p9Request(t, mux, "POST", server+"/check", nil, 200)["server"].(map[string]any)
		if busy["reason"] != errMCPProbeBusy.Error() || busy["available"] != true {
			t.Fatalf("competing check lost the last known server state: %v", busy)
		}
		cancel()
		await(response, 408, row.code)
		detail := p9Request(t, mux, "GET", tool, nil, 200)["capability"].(map[string]any)
		if detail["available"] != true || detail["enabled"] != true {
			t.Fatalf("cancellation removed the published tool: %v", detail)
		}
	}
	for _, row := range []struct {
		method, route, endpoint, marker string
		status                          int
	}{
		{"POST", server + "/check", "second", "MCP 配置已变化", 200},
		{"PUT", server, "third", "CATALOG_REVISION_CONFLICT", 409},
	} {
		gate, _, response := beginProbe(row.method, row.route)
		writeConfig(row.endpoint)
		p9Request(t, mux, "POST", base+"/refresh", nil, 200)
		close(gate.resume)
		await(response, row.status, row.marker)
		p9Request(t, mux, "GET", tool, nil, 404)
		if status := p9Request(t, mux, "POST", server+"/check", nil, 200)["server"].(map[string]any); status["available"] != true {
			t.Fatalf("new MCP configuration could not publish its own inventory: %v", status)
		}
		p9Request(t, mux, "GET", tool, nil, 200)
	}
}
