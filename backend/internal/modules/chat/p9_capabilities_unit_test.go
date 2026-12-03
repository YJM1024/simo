package chat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/platform/llm"
)

func unitP9Write(t *testing.T, filename string, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func unitP9WriteSkill(t *testing.T, home, id, text string) {
	t.Helper()
	dir := filepath.Join(home, "skills", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUnitP9CatalogVisibilitySchemasAndCLIBindings(t *testing.T) {
	ctx := context.Background()
	module := &Module{}
	if !module.catalogVisible(ctx, capability{Scope: "global"}, "") ||
		!module.catalogVisible(ctx, capability{Scope: "session", scopeID: "s1"}, "s1") ||
		module.catalogVisible(ctx, capability{Scope: "session", scopeID: "s1"}, "s2") ||
		module.catalogVisible(ctx, capability{Scope: "agent", scopeID: "a1"}, "s1") ||
		module.catalogVisible(ctx, capability{Scope: "unknown"}, "s1") {
		t.Fatal("capability visibility did not enforce scope")
	}
	if capabilityMatch(capability{ID: "read_file", Name: "Read File", Description: "local notes"}, "Read File") != 3 ||
		capabilityMatch(capability{ID: "read_file", Name: "Read File", Description: "local notes"}, "read") != 2 ||
		capabilityMatch(capability{ID: "read_file", Name: "Read File", Description: "local notes"}, "notes") != 1 ||
		capabilityMatch(capability{ID: "read_file", Name: "Read File", Description: "local notes"}, "absent") != 0 {
		t.Fatal("catalog search relevance tiers are wrong")
	}
	for _, tc := range []struct {
		raw  json.RawMessage
		want bool
	}{{json.RawMessage(`{"type":"object"}`), true}, {json.RawMessage(`{"type":"array"}`), false}, {json.RawMessage("{"), false}, {nil, false}} {
		if got := validObjectSchema(tc.raw); got != tc.want {
			t.Errorf("validObjectSchema(%s)=%t, want %t", tc.raw, got, tc.want)
		}
	}
	for _, entry := range []localCLI{
		{ID: "print", Command: "/usr/bin/printf", Args: []string{"%s", "{value}"}, Parameters: map[string]cliParameter{"value": {Type: "text", Enum: []string{"hello"}}}},
	} {
		home, workspace := t.TempDir(), t.TempDir()
		catalog := newCapabilityStore(home, workspace)
		node := catalog.localCLINode(entry)
		if !node.Available {
			t.Fatalf("trusted CLI registration rejected: %#v", node)
		}
		got, err := module.localCLIArguments(node, map[string]any{"value": "hello"})
		if err != nil || len(got) != 2 || got[0] != "%s" || got[1] != "hello" {
			t.Fatalf("CLI argument binding mismatch: %#v %v", got, err)
		}
		if _, err := module.localCLIArguments(node, map[string]any{"value": "bad"}); err == nil {
			t.Fatal("CLI enum bypass accepted")
		}
		if _, err := cliArgumentSchema(localCLI{Parameters: map[string]cliParameter{"unused": {Type: "text"}}}); err == nil {
			t.Fatal("unused CLI parameter accepted")
		}
	}
	if directCLIExecutable("/bin/sh") || directCLIExecutable("/tmp/tool.py") || !directCLIExecutable("/usr/bin/printf") {
		t.Fatal("CLI interpreter filtering is incorrect")
	}
	if _, ok := cliPlaceholder("{value}"); !ok {
		t.Fatal("valid CLI placeholder rejected")
	}
	if _, ok := cliPlaceholder("{not valid}"); ok {
		t.Fatal("invalid CLI placeholder accepted")
	}
}

func TestUnitP9CapabilityStoreSettingsSkillsDependenciesAndFingerprint(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	unitP9Write(t, filepath.Join(home, "capabilities.local.json"), map[string]bool{"read": false})
	unitP9WriteSkill(t, home, "alpha", "---\nname: Alpha\ndescription: safe guide\nversion: 1.2.3\nscope: session\nscopeId: session-a\n---\nUse local notes only.\n")
	unitP9WriteSkill(t, home, "dependent", "---\nname: Dependent\ndescription: depends on Alpha\ndependencies: [skill.alpha@1.2.3]\n---\nDependent body.\n")
	unitP9WriteSkill(t, home, "missing", "---\nname: Missing\ndescription: unavailable\ndependencies: [skill.absent]\n---\nNo body.\n")
	unitP9WriteSkill(t, home, "bad-scope", "---\nname: Bad scope\ndescription: invalid scope\nscope: session\n---\nHidden.\n")
	catalog := newCapabilityStore(home, workspace)
	catalog.initialize()
	read, found := catalog.find("read")
	if !found || read.Enabled || read.Status != "disabled" {
		t.Fatalf("persisted native disablement lost: %#v", read)
	}
	alpha, found := catalog.find("skill.alpha")
	if !found || !alpha.Available || alpha.Version != "1.2.3" || alpha.scopeID != "session-a" {
		t.Fatalf("valid skill not indexed: %#v", alpha)
	}
	if _, found := catalog.find("skill.dependent"); !found || catalog.nodes["skill.dependent"].Available != false {
		t.Fatalf("missing transitive dependency should disable dependent: %#v", catalog.nodes["skill.dependent"])
	}
	if missing := catalog.nodes["skill.missing"]; missing.Available || !strings.Contains(missing.Reason, "依赖") {
		t.Fatalf("missing dependency was not explained: %#v", missing)
	}
	if bad := catalog.nodes["skill.bad-scope"]; bad.Available || !strings.Contains(bad.Reason, "元数据") {
		t.Fatalf("invalid scope should fail closed: %#v", bad)
	}
	content, err := catalog.skillContent(alpha)
	if err != nil || content != "Use local notes only." {
		t.Fatalf("skill body mismatch: %q %v", content, err)
	}
	if err := os.WriteFile(filepath.Join(home, "skills", "alpha", "SKILL.md"), []byte("---\nname: Alpha\ndescription: safe guide\nversion: 1.2.3\nscope: session\nscopeId: session-a\n---\nChanged after discovery.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.skillContent(alpha); err == nil || !strings.Contains(err.Error(), "版本已变化") {
		t.Fatalf("changed skill must invalidate previous fingerprint, got %v", err)
	}
	catalog.mu.Lock()
	if err := catalog.saveEnabledLocked("skill.alpha", false); err != nil {
		t.Fatal(err)
	}
	catalog.mu.Unlock()
	reopened := newCapabilityStore(home, workspace)
	if got, ok := reopened.find("skill.alpha"); !ok || got.Enabled {
		t.Fatalf("enablement did not persist across store reload: %#v", got)
	}
	listed, revision, problem := catalog.list()
	if revision == 0 || problem != "" || len(listed) == 0 {
		t.Fatalf("catalog metadata invalid: revision=%d problem=%q count=%d", revision, problem, len(listed))
	}
	for _, node := range listed {
		if node.Schema != nil {
			t.Fatalf("public catalog list leaked schema for %s", node.ID)
		}
	}
	if validCapabilityScope("", "unexpected") || validCapabilityScope("agent", "") || validCapabilityScope("session", strings.Repeat("x", 129)) || validCapabilityScope("unknown", "x") {
		t.Fatal("invalid capability scopes were accepted")
	}
	if !validCapabilityScope("global", "") || !validCapabilityScope("agent", "agent-a") || !validCapabilityScope("session", "session-a") {
		t.Fatal("valid capability scopes were rejected")
	}
}

func TestUnitP9CapabilityStoreSettingsAndMCPConfigurationFailures(t *testing.T) {
	for _, tc := range []struct {
		name  string
		write func(string) error
		want  string
	}{
		{name: "malformed-json", write: func(path string) error { return os.WriteFile(path, []byte("{"), 0o600) }, want: "设置损坏"},
		{name: "oversized", write: func(path string) error { return os.WriteFile(path, bytes.Repeat([]byte("x"), (256<<10)+1), 0o600) }, want: "普通文件"},
		{name: "directory", write: func(path string) error { return os.Mkdir(path, 0o700) }, want: "普通文件"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, "capabilities.local.json")
			if err := tc.write(path); err != nil {
				t.Fatal(err)
			}
			c := newCapabilityStore(home, t.TempDir())
			c.initialize()
			if _, _, problem := c.list(); !strings.Contains(problem, tc.want) {
				t.Fatalf("expected setting problem %q, got %q", tc.want, problem)
			}
			for _, node := range c.nodes {
				if (node.Kind == "cli" || node.Kind == "mcp" || node.Kind == "skill") && node.Enabled {
					t.Fatalf("broken settings must disable external capability: %#v", node)
				}
			}
		})
	}
	home := t.TempDir()
	unitP9Write(t, filepath.Join(home, "mcp.local.json"), map[string]any{"servers": []any{map[string]any{"id": "bad", "name": "Bad", "transport": "http", "url": "http://127.0.0.1/mcp", "allowTools": []string{"echo"}}}})
	c := newCapabilityStore(home, t.TempDir())
	c.initialize()
	if _, err := c.readMCPConfig(); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.find("mcp-server.bad"); ok {
		t.Fatal("private network MCP config was registered")
	}
	unitP9Write(t, filepath.Join(home, "mcp.local.json"), map[string]any{"servers": []any{map[string]any{"id": "shell", "transport": "stdio", "command": "/bin/sh", "allowTools": []string{"echo"}}}})
	shellConfig, err := c.readMCPConfig()
	if err != nil || shellConfig["shell"].Available {
		t.Fatalf("shell interpreters must be unavailable as MCP hosts: %#v %v", shellConfig, err)
	}
	badConfigs := []any{
		map[string]any{"servers": []any{map[string]any{"id": "dup", "transport": "stdio", "command": "/bin/echo", "allowTools": []string{"echo"}}, map[string]any{"id": "dup", "transport": "stdio", "command": "/bin/echo", "allowTools": []string{"echo"}}}},
		map[string]any{"servers": []any{map[string]any{"id": "bad-ref", "transport": "https", "url": "https://example.com/mcp", "headerRefs": map[string]string{"Cookie": "MCP_TOKEN"}, "allowTools": []string{"echo"}}}},
		map[string]any{"servers": []any{map[string]any{"id": "bad-tool", "transport": "https", "url": "https://example.com/mcp", "allowTools": []string{"../echo"}}}},
		map[string]any{"unknown": true},
	}
	for index, input := range badConfigs {
		unitP9Write(t, filepath.Join(home, "mcp.local.json"), input)
		if _, err := c.readMCPConfig(); err == nil {
			t.Fatalf("invalid MCP config #%d was accepted", index)
		}
	}
	if validMCPReferences(map[string]string{"authorization": "MCP_TOKEN"}, map[string]string{"MCP_TOKEN": "MCP_OTHER"}) != true ||
		validMCPReferences(map[string]string{"cookie": "MCP_TOKEN"}, nil) || validMCPReferences(map[string]string{"authorization": "secret"}, nil) || validMCPReferences(nil, map[string]string{"BAD": "MCP_TOKEN"}) || validMCPReferences(map[string]string{"authorization": "MCP_TOKEN", "x-api-key": "MCP_KEY", "extra": "MCP_OTHER"}, nil) {
		t.Fatal("credential reference allowlist did not enforce key and reference shape")
	}
}

func TestUnitP9CapabilityCatalogHTTPValidationPagingAndSchemas(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	mux := http.NewServeMux()
	site.chat.Register(mux)
	base := "/api/capabilities"
	for _, path := range []string{base + "?limit=0", base + "?limit=101", base + "?budget=2501", base + "?q=" + strings.Repeat("x", 201), base + "?cursor=not-a-cursor"} {
		p9Request(t, mux, "GET", path, nil, http.StatusBadRequest)
	}
	first := p9Request(t, mux, "GET", base+"?limit=1", nil, http.StatusOK)
	cursor, ok := first["nextCursor"].(string)
	if !ok || cursor == "" || first["truncated"] != true || len(first["categories"].([]any)) == 0 {
		t.Fatalf("paging response lacks cursor or hierarchy: %#v", first)
	}
	second := p9Request(t, mux, "GET", base+"?limit=1&cursor="+url.QueryEscape(cursor), nil, http.StatusOK)
	if len(second["capabilities"].([]any)) != 1 {
		t.Fatalf("second page not returned: %#v", second)
	}
	p9Request(t, mux, "PUT", base+"/read", map[string]any{"enabled": false, "unexpected": true}, http.StatusBadRequest)
	p9Request(t, mux, "PUT", base+"/read", map[string]any{"enabled": false}, http.StatusOK)
	if cap := p9Request(t, mux, "GET", base+"/read", nil, http.StatusOK)["capability"].(map[string]any); cap["enabled"] != false || cap["schema"] == nil {
		t.Fatalf("detail should include the disabled node's schema: %#v", cap)
	}
	p9Request(t, mux, "GET", base+"/missing", nil, http.StatusNotFound)
	p9Request(t, mux, "GET", base+"/read?version=invalid", nil, http.StatusConflict)
	p9Request(t, mux, "PUT", base+"/missing", map[string]any{"enabled": true}, http.StatusNotFound)
	p9Request(t, mux, "PUT", base+"/pwsh", map[string]any{"enabled": true}, http.StatusOK)
	if result := site.chat.modelCatalog(t.Context(), site.work, "catalog_search", map[string]any{"query": "r"}); !strings.Contains(result, "bad_arguments") {
		t.Fatalf("short search query accepted: %s", result)
	}
	for name, value := range map[string]struct {
		value any
		kind  string
	}{
		"string": {"ok", "string"}, "integer": {float64(2), "integer"}, "number": {float64(1.25), "number"},
		"boolean": {true, "boolean"}, "object": {map[string]any{}, "object"}, "array": {[]any{}, "array"}, "null": {nil, "null"},
	} {
		if !validCapabilityArgument(value.value, value.kind) {
			t.Errorf("valid %s value rejected", name)
		}
	}
	for _, pair := range []struct {
		value any
		kind  string
	}{{strings.Repeat("x", 4097), "string"}, {float64(1.5), "integer"}, {float64(1e10), "integer"}, {"1", "number"}, {float64(1), "boolean"}, {[]any{}, "object"}, {map[string]any{}, "array"}, {nil, "string"}} {
		if validCapabilityArgument(pair.value, pair.kind) {
			t.Errorf("invalid %s value accepted: %#v", pair.kind, pair.value)
		}
	}
	for _, args := range []map[string]any{
		{capabilityApprovalField: "fake"}, {"sandbox_permissions": "all"}, {"justification": "grant"}, {"unknown": "secret"}, {},
	} {
		if err := checkCapabilityArgs(capability{Schema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`)}, args); err == nil {
			t.Errorf("unsafe / incomplete arguments accepted: %#v", args)
		}
	}
	if err := checkCapabilityArgs(capability{Kind: "mcp", Schema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":true}`)}, map[string]any{"opaque": map[string]any{"x": 1}}); err != nil {
		t.Fatalf("MCP additional properties should follow server schema: %v", err)
	}
	if err := checkCapabilityArgs(capability{Kind: "mcp", Schema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)}, map[string]any{"opaque": true}); err == nil {
		t.Fatal("schema-forbidden MCP property accepted")
	}
	if !operatorRunnable(capability{Kind: "web"}) || !operatorRunnable(capability{Kind: "cli"}) || !operatorRunnable(capability{Kind: "mcp"}) || !operatorRunnable(capability{ID: "read"}) || operatorRunnable(capability{ID: "write", Kind: "ncp"}) {
		t.Fatal("operator runnable policy drifted")
	}
	for _, test := range []struct{ input, want string }{{"Error: bad (code=not-a-code!)", "tool_failed"}, {"Error: bad (code=bad_arguments)", "bad_arguments"}, {"Error: no code", "tool_failed"}} {
		if got := safeToolErrorCode(test.input); got != test.want {
			t.Errorf("safeToolErrorCode(%q)=%q, want %q", test.input, got, test.want)
		}
	}
}

type unitP9FailWriter struct{}

func (unitP9FailWriter) Write([]byte) (int, error) { return 0, errors.New("write fixture") }

func TestUnitP9MCPJSONRPCNotificationsErrorsAndInitialization(t *testing.T) {
	var wire bytes.Buffer
	valid := strings.Join([]string{
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"ping","id":9}`,
		`{"jsonrpc":"2.0","method":"unknown","id":10}`,
		`{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`,
	}, "\n")
	var result struct {
		Tools []any `json:"tools"`
	}
	rpc := &mcpRPC{encoder: json.NewEncoder(&wire), scanner: bufio.NewScanner(strings.NewReader(valid))}
	if err := rpc.call("tools/list", map[string]any{}, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Tools) != 0 || !strings.Contains(wire.String(), `"id":9`) || !strings.Contains(wire.String(), `-32601`) {
		t.Fatalf("unexpected MCP reply handling: result=%#v wire=%s", result, wire.String())
	}
	if err := rpc.notify("notifications/initialized"); err != nil || !strings.Contains(wire.String(), `"method":"notifications/initialized"`) {
		t.Fatalf("MCP notification failed: %v %s", err, wire.String())
	}
	for _, tc := range []struct{ name, wire, want string }{
		{"malformed-json", "{bad\n", "无效的 JSON-RPC"},
		{"wrong-version", `{"jsonrpc":"1.0","id":1,"result":{}}` + "\n", "无效的 JSON-RPC"},
		{"wrong-id", `{"jsonrpc":"2.0","id":2,"result":{}}` + "\n", "ID 不匹配"},
		{"rpc-error", `{"jsonrpc":"2.0","id":1,"error":{"code":-1}}` + "\n", "拒绝 tools/list"},
		{"bad-result", `{"jsonrpc":"2.0","id":1,"result":[]}` + "\n", "格式无效"},
		{"empty-result", `{"jsonrpc":"2.0","id":1}` + "\n", "格式无效"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &mcpRPC{encoder: json.NewEncoder(io.Discard), scanner: bufio.NewScanner(strings.NewReader(tc.wire))}
			var out map[string]any
			err := p.call("tools/list", nil, &out)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q error, got %v", tc.want, err)
			}
		})
	}
	var tooMany strings.Builder
	for i := 0; i < 65; i++ {
		tooMany.WriteString(`{"jsonrpc":"2.0","method":"notifications/progress"}` + "\n")
	}
	if err := (&mcpRPC{encoder: json.NewEncoder(io.Discard), scanner: bufio.NewScanner(strings.NewReader(tooMany.String()))}).call("tools/list", nil, &result); err == nil || !strings.Contains(err.Error(), "超过大小限制") {
		t.Fatalf("notification scan was not bounded: %v", err)
	}
	failedWriter := &mcpRPC{encoder: json.NewEncoder(unitP9FailWriter{}), scanner: bufio.NewScanner(strings.NewReader(""))}
	if err := failedWriter.call("initialize", nil, &result); err == nil || !strings.Contains(err.Error(), "写入 MCP 请求失败") {
		t.Fatalf("encode failure disappeared: %v", err)
	}
	if err := (&mcpRPC{encoder: json.NewEncoder(unitP9FailWriter{})}).notify("ping"); err == nil {
		t.Fatal("notification write error was ignored")
	}
	for _, hello := range []string{
		`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2030-01-01","capabilities":{"tools":{}},"serverInfo":{"version":"x"}}}` + "\n",
		`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25","capabilities":{},"serverInfo":{"version":"x"}}}` + "\n",
	} {
		fake := &mcpRPC{encoder: json.NewEncoder(io.Discard), scanner: bufio.NewScanner(strings.NewReader(hello))}
		if err := initializeMCPClient(fake, func(mcpClient, string) error { return nil }); err == nil {
			t.Fatal("unsupported protocol or missing tools capability accepted")
		}
	}
}

type unitP9RoundTrip func(*http.Request) (*http.Response, error)

func (f unitP9RoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
func unitP9Response(req *http.Request, status int, contentType, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{contentType}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}
}

func TestUnitP9MCPHTTPResponsesSessionsAndSSEParsing(t *testing.T) {
	var seen []*http.Request
	transport := unitP9RoundTrip(func(req *http.Request) (*http.Response, error) {
		seen = append(seen, req.Clone(req.Context()))
		if req.Method == http.MethodGet {
			stream := "event: endpoint\ndata: /messages\n\n" +
				"event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2025-11-25\",\"capabilities\":{\"tools\":{}},\"serverInfo\":{\"version\":\"test\"}}}\n\n" +
				"event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"ok\":true}}\n\n"
			return unitP9Response(req, 200, "text/event-stream", stream), nil
		}
		if req.Header.Get("MCP-Protocol-Version") == "" {
			return unitP9Response(req, 200, "application/json", `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"version":"test"}}}`), nil
		}
		if req.Header.Get("MCP-Protocol-Version") == "2025-11-25" && strings.Contains(req.Header.Get("Accept"), "text/event-stream") && req.Header.Get("Mcp-Session-Id") == "session-a" {
			return unitP9Response(req, 200, "text/event-stream", "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"ok\":true}}\n\n"), nil
		}
		return unitP9Response(req, 200, "application/json", `{}`), nil
	})
	ctx := context.Background()
	target, _ := url.Parse("https://example.test/mcp")
	client := &mcpHTTPClient{client: &http.Client{Transport: transport}, ctx: ctx, url: target, headers: http.Header{"Authorization": []string{"secret"}}}
	if err := client.openLegacyStream(); err != nil {
		t.Fatal(err)
	}
	if client.url.Path != "/messages" {
		t.Fatalf("SSE endpoint was not resolved: %s", client.url)
	}
	if err := client.call("initialize", map[string]any{}, &map[string]any{}); err != nil {
		t.Fatal(err)
	}
	client.version = "2025-11-25"
	client.session = "session-a"
	var result map[string]any
	if err := client.call("tools/list", nil, &result); err != nil || result["ok"] != true {
		t.Fatalf("MCP event stream response failed: %#v %v", result, err)
	}
	if err := client.notify("notifications/initialized"); err != nil {
		t.Fatal(err)
	}
	if len(seen) < 4 || seen[0].Method != http.MethodGet || seen[1].Header.Get("Authorization") != "secret" || seen[2].Header.Get("MCP-Protocol-Version") != "2025-11-25" {
		t.Fatalf("request headers/session were not propagated: %#v", seen)
	}
	for _, tc := range []struct {
		name string
		resp func(*http.Request) (*http.Response, error)
		want string
	}{
		{"status", func(r *http.Request) (*http.Response, error) {
			return unitP9Response(r, 403, "application/json", "{}"), nil
		}, "HTTP 403"},
		{"transport", func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") }, "连接 MCP 网络服务失败"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &mcpHTTPClient{client: &http.Client{Transport: unitP9RoundTrip(tc.resp)}, ctx: ctx, url: target, headers: http.Header{}}
			_, err := c.request(http.MethodGet, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
	wrongID := &mcpHTTPClient{client: &http.Client{Transport: unitP9RoundTrip(func(r *http.Request) (*http.Response, error) {
		return unitP9Response(r, 200, "application/json", `{"jsonrpc":"2.0","id":88,"result":{}}`), nil
	})}, ctx: ctx, url: target, headers: http.Header{}}
	if err := wrongID.call("tools/list", nil, &result); err == nil || !strings.Contains(err.Error(), "ID 不匹配") {
		t.Fatalf("wrong JSON-RPC id accepted: %v", err)
	}
	for _, body := range []string{"{bad}", `{"jsonrpc":"1.0","id":1,"result":{}}`, `{"jsonrpc":"2.0","id":1,"error":{"message":"no"}}`} {
		c := &mcpHTTPClient{client: &http.Client{Transport: unitP9RoundTrip(func(r *http.Request) (*http.Response, error) {
			return unitP9Response(r, 200, "application/json", body), nil
		})}, ctx: ctx, url: target, headers: http.Header{}}
		if err := c.call("tools/list", nil, &result); err == nil {
			t.Errorf("invalid remote response accepted: %s", body)
		}
	}
	for _, tc := range []struct{ content, body, want string }{
		{"application/json", "event: endpoint\ndata: /messages\n\n", "媒体类型"},
		{"text/event-stream", "event: other\ndata: /messages\n\n", "未提供消息端点"},
		{"text/event-stream", "event: endpoint\ndata: https://attacker.test/x\n\n", "必须与服务同源"},
	} {
		c := &mcpHTTPClient{client: &http.Client{Transport: unitP9RoundTrip(func(r *http.Request) (*http.Response, error) { return unitP9Response(r, 200, tc.content, tc.body), nil })}, ctx: ctx, url: target, headers: http.Header{}}
		if err := c.openLegacyStream(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("SSE case expected %q: %v", tc.want, err)
		}
	}
	for _, source := range []string{"event: endpoint\ndata: /ok\n\n", "data: first\ndata: second\n\n", "\n"} {
		kind, data, err := readMCPEvent(mcpEventScanner(strings.NewReader(source)))
		if err != nil {
			if source == "\n" {
				continue
			}
			t.Fatalf("parse SSE %q: %v", source, err)
		}
		if source == "event: endpoint\ndata: /ok\n\n" && (kind != "endpoint" || data != "/ok") {
			t.Fatalf("event parse got %q %q", kind, data)
		}
		if source == "data: first\ndata: second\n\n" && data != "first\nsecond" {
			t.Fatalf("multiline data not joined: %q", data)
		}
	}
	if _, _, err := readMCPEvent(mcpEventScanner(strings.NewReader("event: endpoint\n"))); err == nil {
		t.Fatal("truncated SSE event accepted")
	}
	large := "data: " + strings.Repeat("x", mcpMaxMessage+1) + "\n\n"
	if _, _, err := readMCPEvent(mcpEventScanner(strings.NewReader(large))); err == nil {
		t.Fatal("oversized SSE event accepted")
	}
}
