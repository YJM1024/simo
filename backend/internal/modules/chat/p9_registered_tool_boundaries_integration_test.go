package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"simo/internal/platform/llm"
)

func TestIntegrationP9MCPRequiresTypedArgumentsBeforeQueueingTheNativeTool(t *testing.T) {
	mux, site := p9NativeFormsFixture(t, "typed", nil)
	const route = "/api/capabilities/mcp.forms.echo/run"
	values := map[string]any{
		"message": "p9-reviewed", "threshold": 0.75, "accepted": true, "metadata": map[string]any{"case": "sample"},
		"labels": []string{"one", "two"}, "missing": nil, "providerValue": 44, "extension": "pass through",
	}
	bad := map[string]any{"threshold": "0.75", "accepted": "true", "metadata": []string{}, "labels": "one", "missing": true}
	for key, badValue := range bad {
		args := maps.Clone(values)
		args[key] = badValue
		out := p9Request(t, mux, "POST", route, map[string]any{"sessionId": site.work, "arguments": args}, 400)
		if !strings.Contains(fmt.Sprint(out["error"]), key) {
			t.Fatalf("wrong type for %s returned: %v", key, out)
		}
	}
	tooMany := maps.Clone(values)
	for i := range 65 {
		tooMany[fmt.Sprintf("arg%d", i)] = i
	}
	p9Request(t, mux, "POST", route, map[string]any{"sessionId": site.work, "arguments": tooMany}, 400)
	approvals := p9Request(t, mux, "GET", "/api/approvals?sessionId="+site.work, nil, 200)["approvals"].([]any)
	if len(approvals) != 0 {
		t.Fatalf("invalid input created an approval: %v", approvals)
	}
	pending := p9Request(t, mux, "POST", route, map[string]any{"sessionId": site.work, "arguments": values}, 202)
	approval := p9Request(t, mux, "POST", "/api/approvals/"+pending["approvalId"].(string), map[string]string{"decision": "allow_once"}, 200)
	encoded, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	result, ok := approval["result"].(string)
	var response struct{ Content []struct{ Type, Text string } }
	if !ok || json.Unmarshal([]byte(result), &response) != nil || len(response.Content) != 1 ||
		response.Content[0].Type != "text" || response.Content[0].Text != "echo:"+string(encoded) {
		t.Fatalf("native tool did not receive the exact approved typed arguments: %q (%v)", result, approval)
	}
}

func p9NativeFormsFixture(t *testing.T, mode string, env map[string]string) (*http.ServeMux, *followupSite) {
	t.Helper()
	t.Setenv("MCP_FIXTURE_MODE", mode)
	refs := map[string]string{"MCP_FIXTURE_MODE": "MCP_FIXTURE_MODE"}
	for key, value := range env {
		t.Setenv(key, value)
		refs[key] = key
	}
	site := newFollowupSite(t, llm.NewMock())
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{"servers": []map[string]any{{
		"id": "forms", "transport": "stdio", "command": executable, "allowTools": []string{"echo"},
		"args": []string{"-test.run=^TestIntegrationP9MCPWireFixture$"}, "envRefs": refs,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site.chat.sandbox.Home, "mcp.local.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	site.chat.Register(mux)
	p9Request(t, mux, "PUT", "/api/capabilities/mcp/forms", map[string]bool{"enabled": true}, 200)
	return mux, site
}

func TestIntegrationP9MCPStdioCancelsAndReapsTheNativeProbe(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "native-probe.pid")
	mux, _ := p9NativeFormsFixture(t, "echo", map[string]string{"MCP_FIXTURE_READY": marker})
	const route = "/api/capabilities/mcp/forms/check"
	t.Setenv("MCP_FIXTURE_MODE", "wait_for_cancellation")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:8787"+route, nil)
	req.RemoteAddr = "127.0.0.1:3100"
	finished := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		finished <- w
	}()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	waiting := true
	for waiting {
		select {
		case <-tick.C:
			if body, err := os.ReadFile(marker); err == nil && len(body) != 0 {
				waiting = false
			}
		case <-ctx.Done():
			t.Fatal("native process did not reach its initialization barrier")
		case response := <-finished:
			t.Fatalf("probe ended before its native process reached the barrier: %s", response.Body.String())
		}
	}
	cancel()
	select {
	case response := <-finished:
		if response.Code != http.StatusRequestTimeout || !strings.Contains(response.Body.String(), "mcp_check_canceled") {
			t.Fatalf("canceled native probe returned %d: %s", response.Code, response.Body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("native MCP process did not release its pipes on cancellation")
	}
	path := "/api/capabilities/mcp.forms.echo"
	node := p9Request(t, mux, "GET", path, nil, 200)["capability"].(map[string]any)
	if node["available"] != true || node["enabled"] != true {
		t.Fatalf("cancellation discarded healthy discovery: %v", node)
	}
	t.Setenv("MCP_FIXTURE_MODE", "oversized_frame")
	malformed := p9Request(t, mux, "POST", route, nil, 200)["server"].(map[string]any)
	if malformed["available"] != false || !strings.Contains(fmt.Sprint(malformed["reason"]), "超过大小限制") {
		t.Fatalf("oversized native protocol frame did not produce a visible failure: %v", malformed)
	}
	t.Setenv("MCP_FIXTURE_MODE", "echo")
	repaired := p9Request(t, mux, "POST", route, nil, 200)["server"].(map[string]any)
	if repaired["available"] != true || repaired["toolCount"] != float64(1) {
		t.Fatalf("clean native process did not restore discovery: %v", repaired)
	}
}

func TestIntegrationP9MCPCheckRecoversWhenARegisteredExecutableIsReinstalled(t *testing.T) {
	t.Setenv("MCP_FIXTURE_MODE", "echo")
	site := newFollowupSite(t, llm.NewMock())
	runner, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	registered := filepath.Join(t.TempDir(), "registered-mcp")
	if runtime.GOOS == "windows" {
		registered += ".exe"
	}
	if err := os.WriteFile(registered, []byte("incomplete native installation"), 0700); err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(map[string]any{"servers": []map[string]any{{
		"id": "reinstalled", "transport": "stdio", "command": registered, "allowTools": []string{"echo"},
		"args": []string{"-test.run=^TestIntegrationP9MCPWireFixture$"}, "envRefs": map[string]string{"MCP_FIXTURE_MODE": "MCP_FIXTURE_MODE"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site.chat.sandbox.Home, "mcp.local.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	site.chat.Register(mux)
	const path = "/api/capabilities/mcp/reinstalled"
	check := func(reason string) {
		t.Helper()
		status := p9Request(t, mux, "POST", path+"/check", nil, 200)["server"].(map[string]any)
		if status["available"] != (reason == "") || reason != "" && !strings.Contains(fmt.Sprint(status["reason"]), reason) {
			t.Fatalf("native MCP diagnosis did not match the installed executable: %v", status)
		}
	}
	check("本地进程无法启动")
	binary, err := os.Open(runner)
	if err != nil {
		t.Fatal(err)
	}
	defer binary.Close()
	replacement, err := os.OpenFile(registered, os.O_WRONLY|os.O_TRUNC, 0700)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(replacement, binary)
	closeErr := replacement.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("copy actual MCP executable: %v (%v)", err, closeErr)
	}
	check("")
	p9Request(t, mux, "PUT", path, map[string]bool{"enabled": true}, 200)
	parked := registered + ".uninstalled"
	if err := os.Rename(registered, parked); err != nil {
		t.Fatal(err)
	}
	check("可执行文件已变化")
	if err := os.Rename(parked, registered); err != nil {
		t.Fatal(err)
	}
	check("")
}
