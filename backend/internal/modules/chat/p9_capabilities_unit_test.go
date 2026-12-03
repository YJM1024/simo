package chat

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	coresession "simo/internal/core/session"
	"simo/internal/platform/llm"
	"simo/internal/platform/workspace"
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

func unitP9Executable(t *testing.T) string {
	t.Helper()
	filename, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(filename)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func unitP9Interpreter(t *testing.T) string {
	t.Helper()
	name := "sh"
	if runtime.GOOS == "windows" {
		name = "cmd.exe"
	}
	filename, err := exec.LookPath(name)
	if err != nil {
		t.Fatalf("expected system command interpreter %s: %v", name, err)
	}
	return filename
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

type unitP9Sessions struct {
	coresession.Service
	session coresession.Session
	err     error
}

type unitP9Resolver struct {
	ips []net.IPAddr
	err error
}

func (r unitP9Resolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	return r.ips, r.err
}

func (s unitP9Sessions) Get(context.Context, string) (coresession.Session, error) {
	return s.session, s.err
}

func TestUnitP9CatalogVisibilitySchemasAndCLIBindings(t *testing.T) {
	ctx := context.Background()
	executable := unitP9Executable(t)
	module := &Module{}
	if !module.catalogVisible(ctx, capability{Scope: "global"}, "") ||
		!module.catalogVisible(ctx, capability{Scope: "session", scopeID: "s1"}, "s1") ||
		module.catalogVisible(ctx, capability{Scope: "session", scopeID: "s1"}, "s2") ||
		module.catalogVisible(ctx, capability{Scope: "agent", scopeID: "a1"}, "s1") ||
		module.catalogVisible(ctx, capability{Scope: "unknown"}, "s1") {
		t.Fatal("capability visibility did not enforce scope")
	}
	agentNode := capability{Scope: "agent", scopeID: "agent-1"}
	for _, tc := range []struct {
		name string
		port coresession.Service
		want bool
	}{
		{"owner-match", unitP9Sessions{session: coresession.Session{OwnerAgentID: "agent-1"}}, true},
		{"owner-mismatch", unitP9Sessions{session: coresession.Session{OwnerAgentID: "agent-2"}}, false},
		{"lookup-failure", unitP9Sessions{err: errors.New("offline")}, false},
	} {
		if got := (&Module{sessions: tc.port}).catalogVisible(ctx, agentNode, "s1"); got != tc.want {
			t.Errorf("agent scope %s got %t, want %t", tc.name, got, tc.want)
		}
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
		{ID: "print", Command: executable, Args: []string{"%s", "{value}"}, Parameters: map[string]cliParameter{"value": {Type: "text", Enum: []string{"hello"}}}},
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
	if directCLIExecutable("cmd.exe") || directCLIExecutable("tool.py") || !directCLIExecutable("safe-tool") {
		t.Fatal("CLI interpreter filtering is incorrect")
	}
	if _, ok := cliPlaceholder("{value}"); !ok {
		t.Fatal("valid CLI placeholder rejected")
	}
	if _, ok := cliPlaceholder("{not valid}"); ok {
		t.Fatal("invalid CLI placeholder accepted")
	}
}

func TestUnitP9ExternalApprovalEncodingRejectsStaleBindings(t *testing.T) {
	ctx := context.Background()
	if _, err := (&Module{}).encodeApprovalArguments("mcp.sample.echo", map[string]any{"value": "hello"}); err == nil || !strings.Contains(err.Error(), "能力不可用") {
		t.Fatalf("MCP approval encoding without a catalog must fail closed: %v", err)
	}
	store := newCapabilityStore(t.TempDir(), t.TempDir())
	module := &Module{capabilities: store, sandbox: &workspace.Policy{Home: t.TempDir(), Workspace: t.TempDir()}}
	if _, err := module.encodeApprovalArguments("cli_local_missing", map[string]any{}); err == nil || !strings.Contains(err.Error(), "配置已变化") {
		t.Fatalf("approval encoding for a missing local tool must reject stale config: %v", err)
	}
	if _, _, err := module.approvedCapabilityArguments(ctx, "cli_local_missing", map[string]any{capabilityApprovalField: "old"}); err == nil {
		t.Fatal("stale local CLI approval binding was accepted")
	}
}

func TestUnitP9CatalogDetailsToolsAndBudgetHelpers(t *testing.T) {
	store := newCapabilityStore(t.TempDir(), t.TempDir())
	store.initialize()
	store.addNode(capability{ID: "read", Name: "Read", Kind: "ncp", Version: "1", Enabled: true, Available: true, Schema: json.RawMessage(`{"type":"object"}`)})
	store.addNode(capability{ID: "skill.hidden", Name: "Hidden", Kind: "skill", Version: "1", Enabled: false, Available: true})
	store.addNode(capability{ID: "cli_local_s1", Name: "Scoped CLI", Kind: "cli", Version: "1", Enabled: true, Available: true, Scope: "session", scopeID: "s1", Schema: json.RawMessage(`{"type":"object"}`)})
	m := &Module{capabilities: store, tools: []llm.Tool{
		{Type: "function", Function: llm.FunctionDef{Name: "read"}},
		{Type: "function", Function: llm.FunctionDef{Name: "skill.hidden"}},
		{Type: "function", Function: llm.FunctionDef{Name: "unregistered"}},
	}}
	if _, err := m.catalogDetails(context.Background(), "absent", "", "s1", false); err == nil {
		t.Fatal("unknown capability detail was exposed")
	}
	if _, err := m.catalogDetails(context.Background(), "read", "old-version", "s1", true); err == nil {
		t.Fatal("stale capability version accepted")
	}
	if _, err := m.catalogDetails(context.Background(), "skill.hidden", "", "s1", false); err == nil {
		t.Fatal("disabled skill visible in session catalog")
	}
	tools := m.toolsForSession(context.Background(), "s1")
	if hidden, ok := store.find("skill.hidden"); !ok || hidden.Enabled {
		t.Fatalf("disabled fixture was not stored correctly: %#v %t", hidden, ok)
	}
	seen := map[string]bool{}
	for _, tool := range tools {
		seen[tool.Function.Name] = true
	}
	if !seen["read"] || seen["skill.hidden"] || !seen["unregistered"] || !seen["cli_local_s1"] || !seen["catalog_list"] || !seen["capability_invoke"] {
		t.Fatalf("session tool filtering/extension incorrect: %#v", seen)
	}
	if got, ok := catalogCategoryChildren("workspace"); !ok || len(got) == 0 {
		t.Fatal("category child lookup returned no workspace categories")
	}
	if _, ok := catalogCategoryChildren("missing"); ok {
		t.Fatal("unknown category had children")
	}
	if got := catalogDetailResult(capability{ID: "read", Name: "可读"}, 9, 6000, 0); !strings.Contains(got, "可读") {
		t.Fatalf("full detail result missing content: %s", got)
	}
	if got := catalogDetailResult(capability{ID: "read", Name: "可读"}, 9, 5, 0); !strings.Contains(got, "catalog_budget_exceeded") {
		t.Fatalf("tiny detail budget was not rejected: %s", got)
	}
	detail := capability{ID: "read", Name: "可读"}
	detailJSON, _ := json.Marshal(map[string]any{"capability": detail, "catalogRevision": 9})
	invalidOffset := bytes.Index(detailJSON, []byte("可")) + 1
	if got := catalogDetailResult(detail, 9, 180, invalidOffset); !strings.Contains(got, "bad_arguments") {
		t.Fatalf("invalid UTF-8 offset was accepted: %s", got)
	}
	if got := catalogResult(map[string]any{"ok": true}, 20); !strings.Contains(got, `"ok":true`) {
		t.Fatalf("catalog result serialization failed: %s", got)
	}
	if got := catalogResult(map[string]any{"ok": true}, 1); !strings.Contains(got, "catalog_budget_exceeded") {
		t.Fatalf("catalog result over budget was not rejected: %s", got)
	}
}

func TestUnitP9MCPApprovalBindingsAndCatalogUpdates(t *testing.T) {
	ctx := context.Background()
	store := newCapabilityStore(t.TempDir(), t.TempDir())
	server := mcpServer{ID: "sample", Enabled: true, version: "server-v1", allowed: []string{"echo"}}
	node := capability{ID: "mcp.sample.echo", Name: "echo", Kind: "mcp", Version: "tool-v1", Schema: json.RawMessage(`{"type":"object"}`), Enabled: true, Available: true, serverID: "sample", toolName: "echo"}
	store.servers[server.ID] = server
	store.nodes[node.ID] = node
	m := &Module{capabilities: store}
	encoded, err := m.encodeApprovalArguments(node.ID, map[string]any{"value": "hello"})
	if err != nil {
		t.Fatal(err)
	}
	var approved map[string]any
	if err := json.Unmarshal(encoded, &approved); err != nil || approved[capabilityApprovalField] != mcpBinding(node, server) {
		t.Fatalf("approval binding not encoded: %#v %v", approved, err)
	}
	approvedCtx, clean, err := m.approvedCapabilityArguments(ctx, node.ID, approved)
	if err != nil || clean["value"] != "hello" || clean[capabilityApprovalField] != nil || approvedCtx.Value(capabilityApprovalKey{}) != mcpBinding(node, server) {
		t.Fatalf("valid approval binding did not round trip: %#v %v", clean, err)
	}
	if _, _, err := m.approvedCapabilityArguments(ctx, node.ID, map[string]any{}); err == nil {
		t.Fatal("missing approval binding was accepted")
	}
	cli := capability{ID: "cli_local_test", Enabled: true, Available: true, fingerprint: "fingerprint"}
	store.nodes[cli.ID] = cli
	if binding := store.currentApprovalBinding(cli.ID); binding != cli.fingerprint {
		t.Fatalf("local CLI binding mismatch: %q", binding)
	}
	store.nodes[cli.ID] = capability{ID: cli.ID, Enabled: false, Available: true}
	if binding := store.currentApprovalBinding(cli.ID); binding != "" {
		t.Fatalf("disabled CLI kept approval binding: %q", binding)
	}
	if _, err := m.encodeApprovalArguments("read", map[string]any{"x": true}); err != nil {
		t.Fatalf("native tool arguments should not need binding: %v", err)
	}
	store.nodes["mcp.sample.old"] = capability{ID: "mcp.sample.old", serverID: "sample"}
	updated := store.updateMCPLocked(server, []capability{node}, nil)
	if !updated.Available || updated.ToolCount != 1 || store.nodes["mcp.sample.old"].ID != "" || store.nodes[node.ID].Status != "enabled" {
		t.Fatalf("successful MCP refresh did not replace inventory: %#v %#v", updated, store.nodes)
	}
	failed := store.updateMCPLocked(server, nil, errors.New("offline"))
	if failed.Available || failed.Reason != "offline" || failed.ToolCount != 0 {
		t.Fatalf("failed MCP refresh status incorrect: %#v", failed)
	}
}

func TestUnitP9CatalogAuthorizationAndHTTPFailurePaths(t *testing.T) {
	if (&Module{}).capabilityActionEnabled("anything") != true {
		t.Fatal("missing catalog should preserve existing action behavior")
	}
	store := newCapabilityStore(t.TempDir(), t.TempDir())
	store.initialize()
	store.addNode(capability{ID: "tool.disabled", Kind: "ncp", Enabled: false, Available: true})
	store.addNode(capability{ID: "web_search", Kind: "web", Enabled: true, Available: true, Schema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)})
	store.addNode(capability{ID: "cli_local_ok", Kind: "cli", Enabled: true, Available: true, Schema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)})
	store.addNode(capability{ID: "native_hidden", Kind: "ncp", Enabled: true, Available: true, Schema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)})
	m := &Module{capabilities: store, tools: []llm.Tool{}}
	if m.capabilityActionEnabled("unregistered") != true || m.capabilityActionEnabled("tool.disabled") {
		t.Fatal("catalog action enablement lookup incorrect")
	}
	base := toolAuthorization{allowed: true, sandbox: sandboxWorkspaceWrite, risk: "R0"}
	if _, handled := m.authorizeRegisteredCapability("s1", "ordinary_tool", nil, base); handled {
		t.Fatal("ordinary built-in tool intercepted as external capability")
	}
	if auth, handled := m.authorizeRegisteredCapability("s1", "tool.disabled", nil, base); !handled || auth.code != "capability_disabled" {
		t.Fatalf("disabled catalog capability was not blocked: %#v %t", auth, handled)
	}
	if auth, handled := m.authorizeRegisteredCapability("s1", "web_search", nil, base); handled || auth.code != "" {
		t.Fatalf("non CLI/MCP capability was unexpectedly intercepted: %#v %t", auth, handled)
	}
	if auth, handled := m.authorizeRegisteredCapability("s1", "cli_local_ok", nil, toolAuthorization{allowed: true, sandbox: sandboxFullAccess, risk: "R0"}); !handled || !auth.allowed || !auth.needsApproval {
		t.Fatalf("valid global CLI authorization failed: %#v %t", auth, handled)
	}
	if auth, handled := m.authorizeRegisteredCapability("s1", "cli_local_ok", nil, toolAuthorization{allowed: true, sandbox: sandboxReadOnly}); !handled || auth.code != "capability_denied" {
		t.Fatalf("read-only CLI authorization was not denied: %#v %t", auth, handled)
	}
	store.addNode(capability{ID: "cli_local_bad", Kind: "cli", Enabled: true, Available: true, Schema: json.RawMessage(`{"type":"object","properties":{"value":{"type":"string"}},"required":["value"],"additionalProperties":false}`), cli: &localCLI{Parameters: map[string]cliParameter{"value": {Type: "text"}}, Args: []string{"{value}"}}})
	if auth, handled := m.authorizeRegisteredCapability("s1", "cli_local_bad", map[string]any{}, toolAuthorization{allowed: true, sandbox: sandboxFullAccess}); !handled || auth.code != "bad_arguments" {
		t.Fatalf("invalid CLI input was authorized: %#v %t", auth, handled)
	}
	never := newPermissionState()
	never.defaults.Approval = approvalNever
	m.perms = never
	if auth, handled := m.authorizeRegisteredCapability("s1", "cli_local_ok", nil, toolAuthorization{allowed: true, sandbox: sandboxFullAccess}); !handled || auth.code != "capability_denied" {
		t.Fatalf("never approval policy did not deny CLI: %#v %t", auth, handled)
	}
	m.perms = nil
	if result, handled := m.runRegisteredCapability(context.Background(), "ordinary_tool", nil); handled || result != "" {
		t.Fatalf("ordinary tool was intercepted by registered runner: %q %t", result, handled)
	}
	if result, handled := m.runRegisteredCapability(context.Background(), "mcp.missing.tool", nil); !handled || !strings.Contains(result, "capability_disabled") {
		t.Fatalf("missing MCP capability did not return disabled result: %q %t", result, handled)
	}
	if result, handled := m.runRegisteredCapability(context.Background(), "cli_local_bad", nil); !handled || !strings.Contains(result, "cli_unavailable") {
		t.Fatalf("untrusted local CLI path did not fail closed: %q %t", result, handled)
	}
	if result, handled := (&Module{}).runRegisteredCapability(context.Background(), "mcp.any.tool", nil); handled || result != "" {
		t.Fatal("runner executed with nil capability catalog")
	}
	if m.modelCatalog(context.Background(), "s1", "catalog_search", map[string]any{"query": "x"}) == "" ||
		!strings.Contains(m.modelCatalog(context.Background(), "s1", "catalog_search", map[string]any{"query": "x"}), "bad_arguments") {
		t.Fatal("short catalog search query was not rejected")
	}
	if got := m.modelCatalog(context.Background(), "s1", "catalog_load", map[string]any{"id": "missing"}); !strings.Contains(got, "catalog_not_found") {
		t.Fatalf("unknown catalog load was not rejected: %s", got)
	}
	if got := m.modelCatalog(context.Background(), "s1", "catalog_list", map[string]any{"parentId": "workspace"}); !strings.Contains(got, "workspace.native") {
		t.Fatalf("category fast path did not return children: %s", got)
	}
	if got := m.modelCatalog(context.Background(), "s1", "catalog_search", map[string]any{"query": "read", "budget": 2500}); !strings.Contains(got, "read") {
		t.Fatalf("catalog search did not return a matching tool: %s", got)
	}
	if got := m.modelCatalog(context.Background(), "s1", "catalog_list", map[string]any{"kind": "web", "budget": 2500}); !strings.Contains(got, "web_search") {
		t.Fatalf("catalog kind filter did not return web tools: %s", got)
	}
	if got := m.modelCatalog(context.Background(), "s1", "catalog_load", map[string]any{"id": "read", "include": []any{"schema", "permissions"}}); !strings.Contains(got, "catalogRevision") {
		t.Fatalf("catalog detail load failed: %s", got)
	}
	if got := m.modelCatalog(context.Background(), "s1", "catalog_load", map[string]any{"id": "read", "budget": 200, "offset": 0}); !strings.Contains(got, "textPart") {
		t.Fatalf("catalog detail pagination did not return a chunk: %s", got)
	}
	if got := m.modelCatalog(context.Background(), "s1", "catalog_load", map[string]any{"id": "read", "offset": -1}); !strings.Contains(got, "bad_arguments") {
		t.Fatalf("catalog detail invalid offset accepted: %s", got)
	}
	if got := (&Module{}).modelCatalog(context.Background(), "s1", "catalog_list", nil); !strings.Contains(got, "catalog_unavailable") {
		t.Fatalf("missing catalog was not reported: %s", got)
	}
	for _, tc := range []struct {
		name string
		run  func(http.ResponseWriter, *http.Request)
		body string
		want int
	}{
		{"refresh", m.handleCapabilityRefresh, "", http.StatusOK},
		{"mcp-list", m.handleMCPServers, "", http.StatusOK},
		{"mcp-check-missing", m.handleMCPCheck, "", http.StatusNotFound},
		{"mcp-toggle-bad-json", m.handleMCPServerToggle, "{bad", http.StatusBadRequest},
		{"run-bad-json", m.handleCapabilityRun, "{} trailing", http.StatusBadRequest},
		{"run-nonrunnable", m.handleCapabilityRun, `{"sessionId":"s1","arguments":{}}`, http.StatusForbidden},
		{"run-bad-arguments", m.handleCapabilityRun, `{"sessionId":"s1","arguments":{"unexpected":true}}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/capabilities", strings.NewReader(tc.body))
			if strings.HasPrefix(tc.name, "mcp-") {
				req.SetPathValue("id", "missing")
			} else if tc.name == "run-nonrunnable" {
				req.SetPathValue("id", "write")
			} else if tc.name == "run-bad-json" {
				req.SetPathValue("id", "write")
			} else if tc.name == "run-bad-arguments" {
				req.SetPathValue("id", "web_search")
			}
			tc.run(recorder, req)
			if recorder.Code != tc.want {
				t.Fatalf("status=%d body=%s, want %d", recorder.Code, recorder.Body.String(), tc.want)
			}
		})
	}
}

func TestUnitP9MCPCheckToggleAndConfigurationErrorPaths(t *testing.T) {
	store := newCapabilityStore(t.TempDir(), t.TempDir())
	store.initialize()
	store.servers["sample"] = mcpServer{ID: "sample", Name: "Sample", Enabled: true, Available: true, version: "v1"}
	store.nodes["mcp.sample.old"] = capability{ID: "mcp.sample.old", serverID: "sample", Enabled: true, Available: true}
	m := &Module{capabilities: store}
	_, _ = store.probes.LoadOrStore("sample", true)
	checked := m.checkMCPServer(context.Background(), store.servers["sample"])
	if checked.Reason != errMCPProbeBusy.Error() {
		t.Fatalf("busy MCP check did not preserve current configuration: %#v", checked)
	}
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.SetPathValue("id", "sample")
	m.handleMCPCheck(recorder, req)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), errMCPProbeBusy.Error()) {
		t.Fatalf("MCP check endpoint busy response mismatch: %d %s", recorder.Code, recorder.Body.String())
	}
	recorder = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"enabled":false}`))
	req.SetPathValue("id", "sample")
	m.handleMCPServerToggle(recorder, req)
	if recorder.Code != http.StatusOK || store.servers["sample"].Enabled || store.nodes["mcp.sample.old"].ID != "" {
		t.Fatalf("MCP disable did not persist and clear old tools: %d %#v", recorder.Code, store.servers["sample"])
	}
	store.servers["sample"] = mcpServer{ID: "sample", Name: "Sample", Enabled: false, version: "v2"}
	_, _ = store.probes.LoadOrStore("sample", true)
	recorder = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"enabled":true}`))
	req.SetPathValue("id", "sample")
	m.handleMCPServerToggle(recorder, req)
	if recorder.Code != http.StatusConflict || !strings.Contains(recorder.Body.String(), "mcp_unavailable") {
		t.Fatalf("busy MCP enable did not fail closed: %d %s", recorder.Code, recorder.Body.String())
	}
	store.mcpProblem = "invalid config"
	recorder = httptest.NewRecorder()
	m.handleMCPServers(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusConflict || !strings.Contains(recorder.Body.String(), "mcp_config_invalid") {
		t.Fatalf("invalid MCP config response mismatch: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestUnitP9MCPServerToggleRejectsInvalidAndChangingState(t *testing.T) {
	request := func(module *Module, id, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(body))
		r.SetPathValue("id", id)
		module.handleMCPServerToggle(w, r)
		return w
	}

	store := newCapabilityStore(t.TempDir(), t.TempDir())
	store.initialize()
	module := &Module{capabilities: store, sandbox: &workspace.Policy{Home: t.TempDir(), Workspace: t.TempDir()}}
	if got := request(module, "missing", "{}"); got.Code != http.StatusBadRequest {
		t.Fatalf("toggle without enabled field: status=%d body=%s", got.Code, got.Body.String())
	}
	if got := request(module, "missing", "not-json"); got.Code != http.StatusBadRequest {
		t.Fatalf("malformed toggle request: status=%d body=%s", got.Code, got.Body.String())
	}
	if got := request(module, "missing", `{"enabled":false}`); got.Code != http.StatusNotFound {
		t.Fatalf("unknown MCP server toggle: status=%d body=%s", got.Code, got.Body.String())
	}

	server := mcpServer{ID: "fixture", Transport: "stdio", Enabled: false, command: unitP9Executable(t), allowed: []string{"echo"}, version: "stable"}
	store.servers[server.ID] = server
	module.launchTool = func(_ context.Context, command toolCommand) toolProcess {
		store.mu.Lock()
		changed := store.servers[server.ID]
		changed.version = "updated-during-probe"
		store.servers[server.ID] = changed
		store.mu.Unlock()
		return &unitP9MCPProcess{command: command, mode: "ok"}
	}
	response := request(module, server.ID, `{"enabled":true}`)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "CATALOG_REVISION_CONFLICT") {
		t.Fatalf("toggle accepted a configuration changed during its probe: status=%d body=%s", response.Code, response.Body.String())
	}
	if store.servers[server.ID].Enabled {
		t.Fatal("stale MCP probe changed the new configuration")
	}

	store.servers[server.ID] = mcpServer{ID: server.ID, Enabled: true, version: "v2"}
	store.problem = "本地设置损坏"
	response = request(module, server.ID, `{"enabled":false}`)
	if response.Code != http.StatusConflict && response.Code != http.StatusInternalServerError {
		t.Fatalf("toggle persisted through invalid settings: status=%d body=%s", response.Code, response.Body.String())
	}
	if !store.servers[server.ID].Enabled {
		t.Fatal("failed persistence changed MCP enabled state")
	}
}

func TestUnitP9CapabilityRunReadsWorkspaceFile(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "report.txt"), []byte("unit workspace data"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := newCapabilityStore(home, root)
	store.initialize()
	m := &Module{capabilities: store, sandbox: &workspace.Policy{Home: home, Workspace: root}, webLimits: newWebQuota()}
	request := httptest.NewRequest(http.MethodPost, "/api/capabilities/read/run", strings.NewReader(`{"arguments":{"file_path":"report.txt"}}`))
	request.SetPathValue("id", "read")
	recorder := httptest.NewRecorder()
	m.handleCapabilityRun(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "unit workspace data") {
		t.Fatalf("safe local capability did not execute: %d %s", recorder.Code, recorder.Body.String())
	}
	m.perms = newPermissionState()
	m.perms.defaults.Approval = approvalNever
	request = httptest.NewRequest(http.MethodPost, "/api/capabilities/web_search/run", strings.NewReader(`{"arguments":{"query":"public docs"}}`))
	request.SetPathValue("id", "web_search")
	recorder = httptest.NewRecorder()
	m.handleCapabilityRun(recorder, request)
	if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "approval_required") {
		t.Fatalf("never-approval web run did not fail closed: %d %s", recorder.Code, recorder.Body.String())
	}
	m.perms = nil
	for _, sessions := range []unitP9Sessions{
		{session: coresession.Session{Archived: 1}},
		{err: errors.New("missing session")},
	} {
		m.sessions = sessions
		request = httptest.NewRequest(http.MethodPost, "/api/capabilities/read/run", strings.NewReader(`{"sessionId":"missing","arguments":{"file_path":"report.txt"}}`))
		request.SetPathValue("id", "read")
		recorder = httptest.NewRecorder()
		m.handleCapabilityRun(recorder, request)
		if recorder.Code != http.StatusNotFound {
			t.Fatalf("archived or missing session was accepted: %d %s", recorder.Code, recorder.Body.String())
		}
	}
}

func TestUnitP9CapabilityRunReusesPendingApprovalAndHandlesReadErrors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		queryErr error
		wantCode int
		wantID   string
	}{
		{"reuse-pending", nil, http.StatusAccepted, "approval-1"},
		{"create-pending", sql.ErrNoRows, http.StatusAccepted, ""},
		{"approval-read-failure", errors.New("database offline"), http.StatusServiceUnavailable, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			catalog := newCapabilityStore(t.TempDir(), t.TempDir())
			catalog.initialize()
			server := mcpServer{ID: "fixture", Enabled: true, Available: true, version: "server-v1"}
			node := capability{ID: "mcp.fixture.echo", Name: "Echo", Kind: "mcp", Scope: "global", Version: "1.0", Enabled: true, Available: true,
				Schema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`), serverID: server.ID, toolName: "echo"}
			catalog.servers[server.ID], catalog.nodes[node.ID] = server, node
			f.m.capabilities = catalog
			query := f.sql.ExpectQuery("SELECT id FROM approvals WHERE session_id")
			query.WithArgs("main", node.ID, sqlmock.AnyArg(), sqlmock.AnyArg())
			if tc.queryErr != nil {
				query.WillReturnError(tc.queryErr)
				if errors.Is(tc.queryErr, sql.ErrNoRows) {
					f.sql.ExpectBegin()
					f.sql.ExpectExec("INSERT INTO approvals").WillReturnResult(sqlmock.NewResult(1, 1))
					f.sql.ExpectCommit()
				}
			} else {
				query.WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(tc.wantID))
			}
			request := httptest.NewRequest(http.MethodPost, "/api/capabilities/mcp.fixture.echo/run", strings.NewReader(`{"arguments":{}}`))
			request.SetPathValue("id", node.ID)
			recorder := httptest.NewRecorder()
			f.m.handleCapabilityRun(recorder, request)
			if recorder.Code != tc.wantCode {
				t.Fatalf("approval lookup status=%d body=%s, want %d", recorder.Code, recorder.Body.String(), tc.wantCode)
			}
			if tc.wantID != "" && !strings.Contains(recorder.Body.String(), tc.wantID) {
				t.Fatalf("pending approval id not returned: %s", recorder.Body.String())
			}
		})
	}
}

func TestUnitP9CapabilityToggleAndCatalogErrorHandling(t *testing.T) {
	store := newCapabilityStore(t.TempDir(), t.TempDir())
	store.initialize()
	store.addNode(capability{ID: "tool.unavailable", Kind: "ncp", Enabled: false, Available: false, Reason: "missing"})
	m := &Module{capabilities: store}
	for _, tc := range []struct {
		id, body string
		want     int
	}{
		{"read", "{bad", http.StatusBadRequest},
		{"missing", `{"enabled":false}`, http.StatusNotFound},
		{"tool.unavailable", `{"enabled":true}`, http.StatusConflict},
	} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(tc.body))
		request.SetPathValue("id", tc.id)
		m.handleCapabilityToggle(recorder, request)
		if recorder.Code != tc.want {
			t.Fatalf("toggle %s got %d %s, want %d", tc.id, recorder.Code, recorder.Body.String(), tc.want)
		}
	}
	store.problem = "broken settings"
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"enabled":false}`))
	request.SetPathValue("id", "read")
	m.handleCapabilityToggle(recorder, request)
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("settings failure was hidden: %d %s", recorder.Code, recorder.Body.String())
	}
	recorder = httptest.NewRecorder()
	writeCatalogError(recorder, errors.New("unexpected"))
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("generic catalog error status mismatch: %d", recorder.Code)
	}
}

func TestUnitP9CapabilityRefreshHonorsCanceledMCPProbeContext(t *testing.T) {
	home, workspaceRoot := t.TempDir(), t.TempDir()
	executable := unitP9Executable(t)
	unitP9Write(t, filepath.Join(home, "capabilities.local.json"), map[string]bool{"mcp-server.fixture": true})
	unitP9Write(t, filepath.Join(home, "mcp.local.json"), map[string]any{"servers": []any{map[string]any{
		"id": "fixture", "transport": "stdio", "command": executable, "allowTools": []string{"echo"}, "scope": "global",
	}}})
	store := newCapabilityStore(home, workspaceRoot)
	module := &Module{capabilities: store}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request := httptest.NewRequest(http.MethodPost, "/api/capabilities/refresh", nil).WithContext(ctx)
	recorder := httptest.NewRecorder()
	module.handleCapabilityRefresh(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "capabilities") {
		t.Fatalf("canceled refresh did not return catalog: %d %s", recorder.Code, recorder.Body.String())
	}
}

type unitP9MCPClient struct {
	hello     string
	tools     bool
	callErr   error
	notifyErr error
	calls     []string
}

func (c *unitP9MCPClient) call(method string, _ any, output any) error {
	c.calls = append(c.calls, method)
	if c.callErr != nil {
		return c.callErr
	}
	if method == "initialize" {
		tools := `{"tools":{}}`
		if !c.tools {
			tools = `{}`
		}
		return json.Unmarshal([]byte(`{"protocolVersion":"`+c.hello+`","capabilities":`+tools+`,"serverInfo":{"version":"v1"}}`), output)
	}
	return nil
}

func (c *unitP9MCPClient) notify(method string) error {
	c.calls = append(c.calls, method)
	return c.notifyErr
}

func TestUnitP9MCPInitializationAndUnavailableExecutionBranches(t *testing.T) {
	for _, tc := range []struct {
		name    string
		client  *unitP9MCPClient
		wantErr string
	}{
		{"valid", &unitP9MCPClient{hello: "2025-11-25", tools: true}, ""},
		{"missing-tools", &unitP9MCPClient{hello: "2025-06-18"}, "不兼容"},
		{"unsupported-version", &unitP9MCPClient{hello: "2099-01-01"}, "不兼容"},
		{"call-error", &unitP9MCPClient{callErr: errors.New("offline")}, "offline"},
		{"notify-error", &unitP9MCPClient{hello: "2025-06-18", tools: true, notifyErr: errors.New("notify failed")}, "notify failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			used := false
			err := initializeMCPClient(tc.client, func(_ mcpClient, version string) error {
				used = true
				if version != "v1" {
					t.Fatalf("server version not propagated: %q", version)
				}
				return nil
			})
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("unexpected initialize result: %v", err)
			}
			if used != (tc.wantErr == "") {
				t.Fatalf("use callback invocation=%t, err=%v", used, err)
			}
		})
	}
	store := newCapabilityStore(t.TempDir(), t.TempDir())
	store.initialize()
	m := &Module{capabilities: store}
	if got := m.runMCP(context.Background(), capability{ID: "mcp.offline.x", serverID: "offline"}, nil); !strings.Contains(got, "capability_disabled") {
		t.Fatalf("disabled MCP ran: %s", got)
	}
	_, _ = store.probes.LoadOrStore("busy", true)
	if _, err := m.probeMCP(context.Background(), mcpServer{ID: "busy"}); !errors.Is(err, errMCPProbeBusy) {
		t.Fatalf("concurrent probe was not rejected: %v", err)
	}
	if m.connectMCP(context.Background(), mcpServer{Transport: "stdio", command: filepath.Join(t.TempDir(), "missing")}, func(mcpClient, string) error { return nil }) == nil {
		t.Fatal("untrusted missing MCP executable was accepted")
	}
	(&Module{}).initializeMCP(context.Background())
	store.servers["enabled"] = mcpServer{ID: "enabled", Enabled: true, Transport: "stdio", command: filepath.Join(t.TempDir(), "missing")}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	m.initializeMCP(canceled)
	old := mcpServer{ID: "versioned", version: "old", command: filepath.Join(t.TempDir(), "missing")}
	store.servers[old.ID] = mcpServer{ID: old.ID, version: "new"}
	if checked := m.checkMCPServer(context.Background(), old); checked.Available || checked.Reason != "MCP 配置已变化" {
		t.Fatalf("stale MCP config was not detected after probe: %#v", checked)
	}
}

type unitP9FakeToolProcess struct {
	command toolCommand
	output  string
	err     error
	exit    int
}

func (p *unitP9FakeToolProcess) Start() error { return p.err }
func (p *unitP9FakeToolProcess) Wait() error  { return p.err }
func (p *unitP9FakeToolProcess) Run() error {
	if p.command.stdout != nil {
		_, _ = io.WriteString(p.command.stdout, p.output)
	}
	if p.command.stderr != nil {
		_, _ = io.WriteString(p.command.stderr, " stderr")
	}
	return p.err
}
func (p *unitP9FakeToolProcess) ExitCode() int { return p.exit }
func (p *unitP9FakeToolProcess) StopTree()     {}

func TestUnitP9CLIExecutionApprovalAndBoundedOutput(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	executable := unitP9Executable(t)
	store := newCapabilityStore(home, root)
	store.initialize()
	workspacePolicy := &workspace.Policy{Home: home, Workspace: root}
	module := &Module{capabilities: store, sandbox: workspacePolicy}
	entry := localCLI{ID: "sample", Command: executable, Args: []string{"%s", "{value}"},
		Parameters: map[string]cliParameter{"value": {Type: "text", Enum: []string{"hello"}}}}
	node := store.localCLINode(entry)
	node.fingerprint = "fingerprint"
	module.launchTool = func(_ context.Context, command toolCommand) toolProcess {
		return &unitP9FakeToolProcess{command: command, output: "CLI output\n"}
	}
	if got := module.runRegisteredCLI(context.Background(), node, map[string]any{"value": "hello"}); !strings.Contains(got, "denied") {
		t.Fatalf("unapproved CLI executed: %s", got)
	}
	approved := context.WithValue(context.Background(), capabilityApprovalKey{}, node.fingerprint)
	if got := module.runRegisteredCLI(approved, node, map[string]any{"value": "bad"}); !strings.Contains(got, "bad_arguments") {
		t.Fatalf("invalid CLI arguments executed: %s", got)
	}
	got := module.runRegisteredCLI(approved, node, map[string]any{"value": "hello"})
	if got != "CLI output\n stderr" {
		t.Fatalf("approved CLI output mismatch: %q", got)
	}
	wrongPath := node
	wrongPath.executable = filepath.Join(root, "not-an-executable")
	if got := module.runRegisteredCLI(approved, wrongPath, map[string]any{}); !strings.Contains(got, "cli_unavailable") {
		t.Fatalf("changed CLI executable was accepted: %s", got)
	}
	limited := &boundedToolBuffer{limit: 4}
	if n, err := limited.Write([]byte("abcdef")); n != 6 || err != nil || limited.String() != "abcd\n[CLI 输出达到大小上限，后续内容已截断]" {
		t.Fatalf("bounded buffer failed: n=%d err=%v content=%q", n, err, limited.String())
	}
	failed := &Module{capabilities: store, sandbox: workspacePolicy}
	failed.launchTool = func(_ context.Context, command toolCommand) toolProcess {
		return &unitP9FakeToolProcess{command: command, err: errors.New("process failed"), exit: 17}
	}
	if got := failed.runRegisteredCLI(context.Background(), capability{ID: "cli_go_version", executable: node.executable}, nil); !strings.Contains(got, "exit code: 17") {
		t.Fatalf("CLI process failure not surfaced: %s", got)
	}
}

type unitP9MCPProcess struct {
	command  toolCommand
	mode     string
	startErr error
	done     chan struct{}
	started  sync.Once
}

func (p *unitP9MCPProcess) Start() error {
	if p.startErr != nil {
		return p.startErr
	}
	p.started.Do(func() {
		p.done = make(chan struct{})
		go func() {
			defer close(p.done)
			scanner := bufio.NewScanner(p.command.stdin)
			encoder := json.NewEncoder(p.command.stdout)
			for scanner.Scan() {
				var request struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Params map[string]any  `json:"params"`
				}
				if json.Unmarshal(scanner.Bytes(), &request) != nil || len(request.ID) == 0 {
					continue
				}
				var result any
				switch request.Method {
				case "initialize":
					protocol := "2025-11-25"
					if p.mode == "bad-protocol" {
						protocol = "1900-01-01"
					}
					result = map[string]any{"protocolVersion": protocol, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"version": "v1"}}
				case "tools/list":
					schema := json.RawMessage(`{"type":"object","properties":{"message":{"type":"string"}}}`)
					if p.mode == "bad-schema" {
						schema = json.RawMessage(`{"type":"array"}`)
					}
					tools := []any{map[string]any{"name": "echo", "description": "Echo text", "inputSchema": schema}}
					if p.mode == "no-tool" {
						tools = nil
					}
					result = map[string]any{"tools": tools}
					if p.mode == "repeat-cursor" {
						cursor, _ := request.Params["cursor"].(string)
						if cursor == "" {
							cursor = "same"
						}
						result.(map[string]any)["nextCursor"] = cursor
					}
				case "tools/call":
					if p.mode == "invalid-result" {
						result = "not an MCP tool result object"
					} else {
						result = map[string]any{"isError": p.mode == "tool-error", "content": []any{map[string]any{"type": "text", "text": "echo:ok"}}}
					}
				default:
					result = map[string]any{}
				}
				_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
			}
		}()
	})
	return nil
}
func (p *unitP9MCPProcess) Wait() error {
	if p.done != nil {
		<-p.done
	}
	return nil
}
func (p *unitP9MCPProcess) Run() error    { return p.Start() }
func (p *unitP9MCPProcess) ExitCode() int { return 0 }
func (p *unitP9MCPProcess) StopTree()     {}

func TestUnitP9MCPStdioDiscoveryAndApprovedExecution(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	executable := unitP9Executable(t)
	store := newCapabilityStore(home, root)
	store.initialize()
	server := mcpServer{ID: "fixture", Transport: "stdio", Enabled: false, Available: true, command: executable, allowed: []string{"echo"}, Scope: "global", version: "server-v1"}
	store.servers[server.ID] = server
	policy := &workspace.Policy{Home: home, Workspace: root}
	module := &Module{capabilities: store, sandbox: policy}
	mode := "ok"
	module.launchTool = func(_ context.Context, command toolCommand) toolProcess {
		startErr := error(nil)
		if mode == "start-error" {
			startErr = errors.New("cannot start")
		}
		return &unitP9MCPProcess{command: command, mode: mode, startErr: startErr}
	}
	const absentCredential = "MCP_P9_TEST_MISSING_CREDENTIAL"
	t.Setenv(absentCredential, "")
	_ = os.Unsetenv(absentCredential)
	missingCredentialServer := server
	missingCredentialServer.envRefs = map[string]string{absentCredential: absentCredential}
	if err := module.connectMCP(context.Background(), missingCredentialServer, func(mcpClient, string) error { return nil }); err == nil || !strings.Contains(err.Error(), "凭据不可用") {
		t.Fatalf("missing MCP environment reference was not rejected: %v", err)
	}
	var connectedVersion string
	if err := module.connectMCP(context.Background(), server, func(rpc mcpClient, version string) error {
		connectedVersion = version
		return nil
	}); err != nil || connectedVersion != "v1" {
		t.Fatalf("MCP stdio handshake failed: version=%q error=%v", connectedVersion, err)
	}
	nodes, err := module.probeMCP(context.Background(), server)
	if err != nil || len(nodes) != 1 || nodes[0].ID != "mcp.fixture.echo" || nodes[0].Version != "v1" {
		t.Fatalf("MCP allowlist discovery mismatch: %#v %v", nodes, err)
	}
	toggleRequest := httptest.NewRequest(http.MethodPut, "/api/capabilities/mcp/fixture", strings.NewReader(`{"enabled":true}`))
	toggleRequest.SetPathValue("id", "fixture")
	toggleResponse := httptest.NewRecorder()
	module.handleMCPServerToggle(toggleResponse, toggleRequest)
	if toggleResponse.Code != http.StatusOK || !store.servers[server.ID].Enabled {
		t.Fatalf("successful MCP enablement failed: %d %s", toggleResponse.Code, toggleResponse.Body.String())
	}
	server.Enabled = true
	node := nodes[0]
	node.Enabled, node.Available = true, true
	store.nodes[node.ID] = node
	binding := mcpBinding(node, server)
	ctx := context.WithValue(context.Background(), capabilityApprovalKey{}, binding)
	if got := module.runMCP(ctx, node, map[string]any{"message": "ok"}); !strings.Contains(got, "echo:ok") {
		t.Fatalf("approved MCP tool result mismatch: %s", got)
	}
	mode = "tool-error"
	if got := module.runMCP(ctx, node, map[string]any{"message": "ok"}); !strings.Contains(got, "mcp_tool_failed") {
		t.Fatalf("MCP tool error flag was not surfaced: %s", got)
	}
	mode = "invalid-result"
	if got := module.runMCP(ctx, node, map[string]any{"message": "ok"}); !strings.Contains(got, "MCP 返回无效结果") {
		t.Fatalf("invalid MCP tool result was accepted: %s", got)
	}
	if got := module.runMCP(context.Background(), node, map[string]any{"message": "ok"}); !strings.Contains(got, "capability_disabled") {
		t.Fatalf("MCP without approval binding was executed: %s", got)
	}
	stale := node
	stale.Version = "old-version"
	staleCtx := context.WithValue(context.Background(), capabilityApprovalKey{}, mcpBinding(stale, server))
	if got := module.runMCP(staleCtx, stale, map[string]any{"message": "ok"}); !strings.Contains(got, "mcp_failed") {
		t.Fatalf("stale MCP tool version was executed: %s", got)
	}
	for _, tc := range []struct{ mode, want string }{{"bad-protocol", "不兼容"}, {"bad-schema", "参数定义无效"}, {"no-tool", "未导出白名单"}, {"repeat-cursor", "分页游标无效"}} {
		mode = tc.mode
		if _, err := module.probeMCP(context.Background(), server); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("MCP %s probe failure mismatch: %v", tc.mode, err)
		}
	}
	mode = "start-error"
	if err := module.connectMCP(context.Background(), server, func(mcpClient, string) error { return nil }); err == nil || !strings.Contains(err.Error(), "无法启动") {
		t.Fatalf("MCP process start error was swallowed: %v", err)
	}
	mode = "ok"
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := module.connectMCP(canceled, server, func(mcpClient, string) error { return nil }); err == nil {
		t.Fatal("canceled MCP handshake unexpectedly succeeded")
	}
	if err := module.connectMCP(context.Background(), mcpServer{Transport: "http"}, func(mcpClient, string) error { return nil }); err == nil || !strings.Contains(err.Error(), "端点不可用") {
		t.Fatalf("missing MCP remote endpoint was accepted: %v", err)
	}
	if err := module.connectMCP(context.Background(), mcpServer{Transport: "http", url: "http://127.0.0.1/mcp"}, func(mcpClient, string) error { return nil }); err == nil || !strings.Contains(err.Error(), "公开地址校验") {
		t.Fatalf("private MCP remote endpoint was accepted: %v", err)
	}
}

func TestUnitP9CLIDiscoveryValidationAndWorkspaceArguments(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	executable := unitP9Executable(t)
	catalog := newCapabilityStore(home, root)
	if problem := catalog.discoverLocalCLI(); problem != "" {
		t.Fatalf("missing optional CLI manifest should be empty: %q", problem)
	}
	manifest := filepath.Join(home, "cli.local.json")
	for _, raw := range []string{`{bad}`, `{"unknown":true}`, `{"tools":[{"id":"duplicate"},{"id":"duplicate"}]}`} {
		if err := os.WriteFile(manifest, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if problem := catalog.discoverLocalCLI(); problem == "" {
			t.Errorf("invalid CLI manifest accepted: %s", raw)
		}
	}
	for _, entry := range []localCLI{
		{ID: "bad-schema", Command: executable, Args: []string{"{missing}"}},
		{ID: "unused", Command: executable, Args: []string{"%s"}, Parameters: map[string]cliParameter{"value": {Type: "text"}}},
		{ID: "enum-on-integer", Command: executable, Args: []string{"{value}"}, Parameters: map[string]cliParameter{"value": {Type: "integer", Enum: []string{"1"}}}},
	} {
		if _, err := cliArgumentSchema(entry); err == nil {
			t.Errorf("invalid CLI schema accepted: %#v", entry)
		}
	}
	if _, err := cliArgumentSchema(localCLI{ID: "many", Args: make([]string, 33)}); err == nil {
		t.Fatal("oversized CLI argument list accepted")
	}
	if _, err := cliArgumentSchema(localCLI{ID: "newline", Args: []string{"bad\narg"}}); err == nil {
		t.Fatal("CLI argument containing newline accepted")
	}
	unsafeNode := catalog.localCLINode(localCLI{ID: "shell", Command: unitP9Interpreter(t), Args: []string{}})
	if unsafeNode.Available || !strings.Contains(unsafeNode.Reason, "解释器") {
		t.Fatalf("shell interpreter was accepted as local CLI: %#v", unsafeNode)
	}
	badScope := catalog.localCLINode(localCLI{ID: "scope", Command: executable, Scope: "session"})
	if badScope.Available || !strings.Contains(badScope.Reason, "作用域") {
		t.Fatalf("invalid local CLI scope was accepted: %#v", badScope)
	}
	longName := catalog.localCLINode(localCLI{ID: "long", Name: strings.Repeat("n", 101), Command: executable})
	if longName.Available || !strings.Contains(longName.Reason, "作用域") {
		t.Fatalf("oversized local CLI metadata was accepted: %#v", longName)
	}
	valid := localCLI{ID: "read", Command: executable, Scope: "global", Args: []string{"{count}", "{path}"}, Parameters: map[string]cliParameter{
		"count": {Type: "integer"}, "path": {Type: "workspacePath"},
	}}
	raw, _ := json.Marshal(map[string]any{"tools": []localCLI{valid}})
	if err := os.WriteFile(manifest, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	catalog = newCapabilityStore(home, root)
	if problem := catalog.discoverLocalCLI(); problem != "" {
		t.Fatalf("valid CLI manifest rejected: %s", problem)
	}
	node, found := catalog.nodes["cli_local_read"]
	if !found || !node.Available {
		t.Fatalf("valid local CLI not registered: %#v %t", node, found)
	}
	if err := os.WriteFile(filepath.Join(root, "report.txt"), []byte("safe"), 0o600); err != nil {
		t.Fatal(err)
	}
	policy, err := workspace.New(home, root, filepath.Join(home, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	m := &Module{sandbox: policy}
	args, err := m.localCLIArguments(node, map[string]any{"count": float64(3), "path": "report.txt"})
	canonical, _ := filepath.EvalSymlinks(filepath.Join(root, "report.txt"))
	if err != nil || len(args) != 2 || args[0] != "3" || args[1] != canonical {
		t.Fatalf("valid CLI workspace args rejected: %#v %v", args, err)
	}
	for _, input := range []map[string]any{
		{"count": float64(-1), "path": "report.txt"},
		{"count": float64(1.5), "path": "report.txt"},
		{"count": float64(1), "path": "../outside"},
		{"count": float64(1), "path": "missing.txt"},
	} {
		if _, err := m.localCLIArguments(node, input); err == nil {
			t.Errorf("invalid CLI arguments accepted: %#v", input)
		}
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.localCLIArguments(node, map[string]any{"count": float64(1), "path": filepath.Join("escape", "outside.txt")}); err == nil {
		t.Fatal("workspace symlink escape was accepted")
	}
}

func TestUnitP9CapabilityStoreSettingsSkillsDependenciesAndFingerprint(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	unitP9Write(t, filepath.Join(home, "capabilities.local.json"), map[string]bool{"read": false})
	unitP9WriteSkill(t, home, "alpha", "---\nname: Alpha\ndescription: safe guide\nversion: 1.2.3\nscope: session\nscopeId: session-a\n---\nUse local notes only.\n")
	unitP9WriteSkill(t, home, "dependent", "---\nname: Dependent\ndescription: depends on Alpha\ndependencies: [skill.alpha@1.2.3]\n---\nDependent body.\n")
	unitP9WriteSkill(t, home, "missing", "---\nname: Missing\ndescription: unavailable\ndependencies: [skill.absent]\n---\nNo body.\n")
	unitP9WriteSkill(t, home, "bad-scope", "---\nname: Bad scope\ndescription: invalid scope\nscope: session\n---\nHidden.\n")
	if err := os.MkdirAll(filepath.Join(home, "skills", "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "skills", "invalid id"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "skills", "not-a-folder"), []byte("skip"), 0o600); err != nil {
		t.Fatal(err)
	}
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
	catalog.mu.Lock()
	alpha.Enabled, alpha.Status = true, "enabled"
	catalog.nodes[alpha.ID] = alpha
	catalog.mu.Unlock()
	if _, found := catalog.find("skill.dependent"); !found || catalog.nodes["skill.dependent"].Available != false {
		t.Fatalf("missing transitive dependency should disable dependent: %#v", catalog.nodes["skill.dependent"])
	}
	if missing := catalog.nodes["skill.missing"]; missing.Available || !strings.Contains(missing.Reason, "依赖") {
		t.Fatalf("missing dependency was not explained: %#v", missing)
	}
	if bad := catalog.nodes["skill.bad-scope"]; bad.Available || !strings.Contains(bad.Reason, "元数据") {
		t.Fatalf("invalid scope should fail closed: %#v", bad)
	}
	if empty := catalog.nodes["skill.empty"]; empty.Available || !strings.Contains(empty.Reason, "SKILL.md") {
		t.Fatalf("skill without a document was not reported: %#v", empty)
	}
	content, err := catalog.skillContent(alpha)
	if err != nil || content != "Use local notes only." {
		t.Fatalf("skill body mismatch: %q %v", content, err)
	}
	detail, err := (&Module{capabilities: catalog}).catalogDetails(context.Background(), "skill.alpha", "", "session-a", false)
	if err != nil || detail.Content != content {
		t.Fatalf("session-visible skill detail mismatch: %#v %v", detail, err)
	}
	if err := os.WriteFile(filepath.Join(home, "skills", "alpha", "SKILL.md"), []byte("---\nname: Alpha\ndescription: safe guide\nversion: 1.2.3\nscope: session\nscopeId: session-a\n---\nChanged after discovery.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.skillContent(alpha); err == nil || !strings.Contains(err.Error(), "版本已变化") {
		t.Fatalf("changed skill must invalidate previous fingerprint, got %v", err)
	}
	if _, err := (&Module{capabilities: catalog}).catalogDetails(context.Background(), "skill.alpha", "", "session-a", false); err == nil || !strings.Contains(err.Error(), "版本已变化") {
		t.Fatalf("changed skill document was served from catalog detail: %v", err)
	}
	if _, err := catalog.skillContent(capability{ID: "skill.../.."}); err == nil {
		t.Fatal("skill content path escape was accepted")
	}
	emptySkills := newCapabilityStore(t.TempDir(), t.TempDir())
	if _, err := emptySkills.skillContent(capability{ID: "skill.missing"}); err == nil {
		t.Fatal("missing skills directory was accepted")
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

func TestUnitP9CapabilityDiscoveryHonorsLocalScanBoundaries(t *testing.T) {
	home := t.TempDir()
	skillRoot := filepath.Join(home, "skills")
	if err := os.Mkdir(skillRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 300; i++ {
		if err := os.WriteFile(filepath.Join(skillRoot, fmt.Sprintf("a-%03d.md", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	unitP9WriteSkill(t, home, "z-last", "---\nname: Hidden\ndescription: Beyond scan budget\n---\nbody")
	store := newCapabilityStore(home, t.TempDir())
	store.discoverSkills()
	if _, found := store.nodes["skill.z-last"]; found {
		t.Fatal("skill after the 300-entry scan budget was unexpectedly loaded")
	}

	pathDir := t.TempDir()
	t.Setenv("PATH", pathDir)
	missingCLI := newCapabilityStore(t.TempDir(), t.TempDir())
	missingCLI.reloadLocalLocked()
	var unavailable int
	for _, node := range missingCLI.nodes {
		if node.Source == "builtin" && node.Kind == "cli" {
			if node.Available || !strings.Contains(node.Reason, "未找到") {
				t.Errorf("missing CLI was not marked unavailable: %#v", node)
			}
			unavailable++
		}
	}
	if unavailable == 0 {
		t.Fatal("empty PATH fixture did not exercise unavailable builtin CLI handling")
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
	unitP9Write(t, filepath.Join(home, "mcp.local.json"), map[string]any{"servers": []any{map[string]any{"id": "shell", "transport": "stdio", "command": unitP9Interpreter(t), "allowTools": []string{"echo"}}}})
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
	fileHome := filepath.Join(t.TempDir(), "home-file")
	if err := os.WriteFile(fileHome, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	failedWrite := newCapabilityStore(fileHome, t.TempDir())
	if err := failedWrite.saveEnabledLocked("read", false); err == nil {
		t.Fatal("settings write to a non-directory home succeeded")
	}
}

func TestUnitP9MCPConfigRejectsNonRegularAndInvalidCredentialReferences(t *testing.T) {
	for _, tc := range []struct {
		name  string
		write func(string) error
	}{
		{name: "directory", write: func(filename string) error { return os.Mkdir(filename, 0o700) }},
		{name: "oversized", write: func(filename string) error {
			return os.WriteFile(filename, bytes.Repeat([]byte("x"), (64<<10)+1), 0o600)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if err := tc.write(filepath.Join(home, "mcp.local.json")); err != nil {
				t.Fatal(err)
			}
			if _, err := newCapabilityStore(home, t.TempDir()).readMCPConfig(); err == nil || !strings.Contains(err.Error(), "普通文件") {
				t.Fatalf("invalid MCP config file was accepted: %v", err)
			}
		})
	}

	for _, tc := range []struct {
		name       string
		transport  string
		url        string
		headerRefs map[string]string
		envRefs    map[string]string
		want       string
	}{
		{name: "stdio-remote-options", transport: "stdio", url: "https://example.com/mcp", want: "可执行文件不可用"},
		{name: "invalid-header-reference", transport: "http", url: "https://example.com/mcp", headerRefs: map[string]string{"cookie": "MCP_SECRET"}, want: "凭据引用无效"},
		{name: "invalid-environment-reference", transport: "http", url: "https://example.com/mcp", envRefs: map[string]string{"BAD": "MCP_SECRET"}, want: "凭据引用无效"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			unitP9Write(t, filepath.Join(home, "mcp.local.json"), map[string]any{"servers": []any{map[string]any{
				"id": tc.name, "transport": tc.transport, "url": tc.url, "command": unitP9Executable(t), "allowTools": []string{"echo"},
				"headerRefs": tc.headerRefs, "envRefs": tc.envRefs,
			}}})
			servers, err := newCapabilityStore(home, t.TempDir()).readMCPConfig()
			if err != nil {
				t.Fatal(err)
			}
			server := servers[tc.name]
			if server.Available || !strings.Contains(server.Reason, tc.want) {
				t.Fatalf("invalid MCP configuration should be unavailable with reason %q: %#v", tc.want, server)
			}
		})
	}
}

func TestUnitP9RefreshRetainsUnchangedEnabledMCPInventory(t *testing.T) {
	home, workspaceRoot := t.TempDir(), t.TempDir()
	unitP9Write(t, filepath.Join(home, "capabilities.local.json"), map[string]bool{"mcp-server.fixture": true})
	unitP9Write(t, filepath.Join(home, "mcp.local.json"), map[string]any{"servers": []any{map[string]any{
		"id": "fixture", "transport": "http", "url": "https://example.com/mcp", "allowTools": []string{"echo"}, "scope": "global",
	}}})
	catalog := newCapabilityStore(home, workspaceRoot)
	catalog.settings = map[string]bool{"mcp-server.fixture": true}
	servers, err := catalog.readMCPConfig()
	if err != nil {
		t.Fatal(err)
	}
	server := servers["fixture"]
	server.Available, server.ToolCount, server.LastChecked = true, 1, 12345
	catalog.servers[server.ID] = server
	catalog.nodes["mcp.fixture.echo"] = capability{ID: "mcp.fixture.echo", Name: "Echo", Kind: "mcp", Enabled: true, Available: true, Version: "1.0", serverID: server.ID, toolName: "echo", Schema: json.RawMessage(`{"type":"object"}`)}
	catalog.reloadLocalLocked()
	retained := catalog.nodes["mcp.fixture.echo"]
	if !catalog.servers[server.ID].Available || catalog.servers[server.ID].ToolCount != 1 || !retained.Available || !retained.Enabled {
		t.Fatalf("unchanged enabled MCP inventory was not retained across refresh: server=%#v node=%#v", catalog.servers[server.ID], retained)
	}
}

func TestUnitP9SkillReaderRejectsMalformedAndOversizedFiles(t *testing.T) {
	home := t.TempDir()
	skillRoot := filepath.Join(home, "skills")
	if err := os.Mkdir(skillRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, content, want string
	}{
		{"plain", "plain text", "缺少 YAML"},
		{"bad-yaml", "---\n[broken\n---\nbody", "元数据无效"},
		{"no-delimiter", "---\nname: Name\ndescription: Description\n", "元数据无效"},
		{"wrong-scope", "---\nname: Name\ndescription: Description\nscope: agent\n---\nbody", "元数据无效"},
		{"oversized", "---\nname: Name\ndescription: Description\n---\n" + strings.Repeat("x", maxSkillBytes+1), "超过 96 KiB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(skillRoot, tc.name)
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(skillRoot)
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = readSkill(root, tc.name)
			_ = root.Close()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("invalid skill accepted or wrong error: %v", err)
			}
		})
	}
	root, err := os.OpenRoot(skillRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, _, err := readSkill(root, "missing"); err == nil {
		t.Fatal("missing skill file accepted")
	}
	if _, _, err := readSkill(root, "../outside"); err == nil {
		t.Fatal("skill path escape accepted")
	}
}

func TestUnitP9WebQuotaWindowsAndMockPublicTools(t *testing.T) {
	q := newWebQuota()
	for i := 0; i < webSessionQuota; i++ {
		release, ok := q.begin("session-a", 1000)
		if !ok {
			t.Fatalf("web quota rejected request %d early", i)
		}
		release()
	}
	if _, ok := q.begin("session-a", 1000); ok {
		t.Fatal("per-session quota accepted request 31")
	}
	if release, ok := q.begin("session-a", 1000+time.Minute.Milliseconds()); !ok {
		t.Fatal("expired session quota did not reset")
	} else {
		release()
	}
	for i := 0; i < webGlobalConcurrency; i++ {
		if _, ok := q.begin(fmt.Sprintf("active-%d", i), 2000); !ok {
			t.Fatalf("global concurrency rejected slot %d", i)
		}
	}
	if _, ok := q.begin("overflow", 2000); ok {
		t.Fatal("global concurrency limit accepted seventh active request")
	}
	for i := 0; i < webGlobalConcurrency; i++ {
		q.mu.Lock()
		q.active--
		q.mu.Unlock()
	}
	q.windows = make(map[string]webWindow, 1024)
	for i := 0; i < 1024; i++ {
		q.windows[fmt.Sprintf("s-%d", i)] = webWindow{started: 1000}
	}
	if _, ok := q.begin("new-window", 1000); ok {
		t.Fatal("web quota allocated window 1025")
	}
	if release, ok := q.begin("new-window", 1000+time.Minute.Milliseconds()); !ok {
		t.Fatal("expired windows were not pruned")
	} else {
		release()
	}
	module := &Module{mockMode: true, webLimits: newWebQuota()}
	search := module.runPublicWebTool(context.Background(), "mock-session", "web_search", map[string]any{"query": "local docs", "count": float64(2)})
	if !strings.Contains(search, "local docs 的搜索结果 2") {
		t.Fatalf("mock search result mismatch: %s", search)
	}
	fetch := module.runPublicWebTool(context.Background(), "mock-session", "web_fetch", map[string]any{"url": "https://example.com/page"})
	if !strings.Contains(fetch, "simo M12 mock fixture page") {
		t.Fatalf("mock fetch result mismatch: %s", fetch)
	}
	limited := &Module{webLimits: &webQuota{windows: map[string]webWindow{}, active: webGlobalConcurrency}}
	if got := limited.runPublicWebTool(context.Background(), "blocked", "web_search", map[string]any{"query": "x"}); !strings.Contains(got, "rate_limited") {
		t.Fatalf("quota exhaustion was not surfaced: %s", got)
	}
}

func TestUnitP9WebFetchHandlesPublicHTMLStatusAndTruncation(t *testing.T) {
	previous := http.DefaultTransport
	status, contentType, body := http.StatusOK, "text/html; charset=utf-8", `<html><script>secret()</script><p>Hello &amp; safe</p></html>`
	http.DefaultTransport = unitP9RoundTrip(func(request *http.Request) (*http.Response, error) {
		return unitP9Response(request, status, contentType, body), nil
	})
	t.Cleanup(func() { http.DefaultTransport = previous })
	module := &Module{webResolver: unitP9Resolver{ips: []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}}}
	got := module.toolWebFetch(context.Background(), map[string]any{"url": "https://example.com/page"})
	var htmlPayload map[string]any
	if json.Unmarshal([]byte(got), &htmlPayload) != nil || htmlPayload["text"] != "Hello & safe" || strings.Contains(got, "secret()") {
		t.Fatalf("safe HTML conversion mismatch: %s", got)
	}
	for _, tc := range []struct {
		status               int
		typeName, body, want string
	}{
		{http.StatusTooManyRequests, "text/plain", "slow", "rate_limited"},
		{http.StatusServiceUnavailable, "text/plain", "offline", "upstream_error"},
		{http.StatusOK, "application/octet-stream", "binary", "unsupported_content"},
	} {
		status, contentType, body = tc.status, tc.typeName, tc.body
		got := module.toolWebFetch(context.Background(), map[string]any{"url": "https://example.com/page"})
		if !strings.Contains(got, tc.want) {
			t.Errorf("fetch status/content type %d/%s mismatch: %s", tc.status, tc.typeName, got)
		}
	}
	status, contentType, body = http.StatusOK, "text/plain", "abcdefgh"
	got = module.toolWebFetch(context.Background(), map[string]any{"url": "https://example.com/page", "max_bytes": float64(5)})
	if !strings.Contains(got, `"truncated":true`) || !strings.Contains(got, `"text":"abcde"`) {
		t.Fatalf("fetch response truncation mismatch: %s", got)
	}
	module.webResolver = unitP9Resolver{err: errors.New("DNS unavailable")}
	if got := module.toolWebFetch(context.Background(), map[string]any{"url": "https://example.com/page"}); !strings.Contains(got, "域名解析失败") {
		t.Fatalf("unresolved fetch target was accepted: %s", got)
	}
}

func TestUnitP9MCPRemoteHTTPSHandshakeUsesValidatedPublicHost(t *testing.T) {
	previous := http.DefaultTransport
	seen := []string{}
	http.DefaultTransport = unitP9RoundTrip(func(request *http.Request) (*http.Response, error) {
		var rpcRequest map[string]any
		if err := json.NewDecoder(request.Body).Decode(&rpcRequest); err != nil {
			return nil, err
		}
		method, _ := rpcRequest["method"].(string)
		seen = append(seen, method)
		if method == "notifications/initialized" {
			return unitP9Response(request, http.StatusAccepted, "application/json", ""), nil
		}
		result := map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"version": "remote-v1"}}
		response, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": rpcRequest["id"], "result": result})
		if err != nil {
			return nil, err
		}
		return unitP9Response(request, http.StatusOK, "application/json", string(response)), nil
	})
	t.Cleanup(func() { http.DefaultTransport = previous })
	module := &Module{webResolver: unitP9Resolver{ips: []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}}}
	server := mcpServer{ID: "remote", Transport: "http", url: "https://example.com/mcp"}
	var version string
	err := module.connectMCPRemote(context.Background(), server, func(_ mcpClient, got string) error {
		version = got
		return nil
	})
	if err != nil || version != "remote-v1" || len(seen) != 2 || seen[0] != "initialize" || seen[1] != "notifications/initialized" {
		t.Fatalf("remote MCP handshake failed: version=%q methods=%v err=%v", version, seen, err)
	}
	server.headerRefs = map[string]string{"authorization": "MCP_P9_MISSING_CREDENTIAL"}
	if err := module.connectMCPRemote(context.Background(), server, func(mcpClient, string) error { return nil }); err == nil || !strings.Contains(err.Error(), "凭据不可用") {
		t.Fatalf("missing remote MCP credential did not fail closed: %v", err)
	}
}

func TestUnitP9PublicWebTransportDisablesInheritedProxyAndTLSBypass(t *testing.T) {
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	proxy := func(*http.Request) (*url.URL, error) { return url.Parse("http://proxy.fixture.test:8080") }
	customTLS := func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("inherited TLS dialer must not run")
	}
	base := &http.Transport{Proxy: proxy, DialTLSContext: customTLS}
	http.DefaultTransport = base
	var requested []string
	m := &Module{
		webResolver: unitP9Resolver{ips: []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}},
		webDial: func(_ context.Context, network, address string) (net.Conn, error) {
			requested = append(requested, network+" "+address)
			return nil, errors.New("local fixture rejects the pinned connection")
		},
	}
	client := m.publicWebClient()
	t.Cleanup(client.CloseIdleConnections)
	actual := client.Transport.(*http.Transport)
	if actual == base || actual.Proxy != nil || actual.DialTLSContext != nil ||
		actual.MaxResponseHeaderBytes != 64<<10 || !actual.DisableKeepAlives || client.Timeout != webTimeout {
		t.Fatal("tool transport reused a bypassing client or omitted HTTP resource bounds")
	}
	if base.Proxy == nil || base.DialTLSContext == nil {
		t.Fatal("building the restricted client changed the process default transport")
	}
	probe, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://report.fixture.test/public", nil)
	if err != nil {
		t.Fatal(err)
	}
	if response, err := client.Do(probe); err == nil || response != nil || !strings.Contains(err.Error(), "连接公开网页失败") {
		t.Fatalf("TLS did not use safe dial for a public target: %v (%v)", response, err)
	}
	if len(requested) != 1 || requested[0] != "tcp 93.184.216.34:443" {
		t.Fatalf("unrelated proxy, DNS or TLS dial was used: %v", requested)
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
	for _, body := range []string{"{bad}", `{"jsonrpc":"1.0","id":1,"result":{}}`, `{"jsonrpc":"2.0","id":1,"error":{"message":"no"}}`, `{"jsonrpc":"2.0","id":1,"result":"not-an-object"}`} {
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

func TestUnitP9MCPHTTPStreamSelectsOnlyTheBoundedReply(t *testing.T) {
	const notification = "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\",\"params\":{}}\n\n"
	const reply = "data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"ok\":true}}\n\n"
	target, _ := url.Parse("https://mcp.fixture.test/rpc")
	for _, test := range []struct{ name, stream, wantError string }{
		{"reply after initialization and notification", "id: begin\ndata:\n\nevent: custom\ndata: info\n\n" + notification + reply, ""},
		{"excessive notifications", strings.Repeat(notification, 64) + reply, "超过回复前允许的消息数"},
		{"truncated before reply", notification, "已中断或无法读取"},
		{"malformed event", "data: {invalid}\n\n" + reply, "不是有效 JSON-RPC"},
		{"server request is not a reply", "data: {\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"sampling/createMessage\",\"result\":{}}\n\n" + reply, "拒绝了 tools/list 请求"},
	} {
		t.Run(test.name, func(t *testing.T) {
			transport := unitP9RoundTrip(func(r *http.Request) (*http.Response, error) {
				return unitP9Response(r, 200, "text/event-stream", test.stream), nil
			})
			client := mcpHTTPClient{client: &http.Client{Transport: transport}, ctx: t.Context(), url: target}
			var result struct{ OK bool }
			err := client.call("tools/list", nil, &result)
			if test.wantError == "" {
				if err != nil || !result.OK {
					t.Fatalf("bounded stream did not return the matching reply: %+v (%v)", result, err)
				}
			} else if err == nil || result.OK || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("invalid stream did not report %q: %+v (%v)", test.wantError, result, err)
			}
		})
	}
}
