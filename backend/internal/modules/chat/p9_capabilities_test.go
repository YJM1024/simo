package chat

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"simo/internal/platform/llm"
)

func p9Request(t *testing.T, mux http.Handler, method, route string, body any, want int) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return p9RawRequest(t, mux, method, route, raw, want)
}

func p9RawRequest(t *testing.T, mux http.Handler, method, route string, raw []byte, want int) map[string]any {
	t.Helper()
	request := httptest.NewRequest(method, "http://127.0.0.1:8787"+route, bytes.NewReader(raw))
	request.RemoteAddr = "127.0.0.1:3100"
	output := httptest.NewRecorder()
	mux.ServeHTTP(output, request)
	if output.Code != want {
		t.Fatalf("%s %s = %d instead of %d: %s", method, route, output.Code, want, output.Body)
	}
	var result map[string]any
	if err := json.Unmarshal(output.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestIntegrationP9CatalogRejectsIndeterminateRequestsAndScopesModelDocumentationToTheOwningAgent(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	mux := http.NewServeMux()
	site.chat.Register(mux)
	const base = "/api/capabilities"
	const id = "skill.handoff-review"
	for _, tc := range []struct {
		method, route, raw, problem string
		status                      int
	}{
		{"GET", "?limit=101", "", "页大小或预算", 400},
		{"GET", "?q=" + strings.Repeat("x", 201), "", "搜索条件过长", 400},
		{"PUT", "/" + id, `{"enabled":true} {}`, "必须是布尔值", 400},
		{"PUT", "/" + id, `{"enabled":true,"unexpected":0}`, "必须是布尔值", 400},
		{"PUT", "/does-not-exist", `{"enabled":true}`, "能力不存在", 404},
		{"PUT", "/mcp/does-not-exist", `{"enabled":true}`, "MCP 服务不存在", 404},
		{"PUT", "/mcp/does-not-exist", `{}`, "必须是布尔值", 400},
		{"POST", "/mcp/does-not-exist/check", "", "MCP 服务不存在", 404},
		{"POST", "/read/run", `{"sessionId":"missing-session","arguments":{}}`, "会话不存在", 404},
		{"POST", "/read/run", `{"arguments":[],"sessionId":"main"}`, "请求体必须是能力参数", 400},
		{"POST", "/actions_describe/run", `{}`, "不提供直接执行入口", 403},
	} {
		response := p9RawRequest(t, mux, tc.method, base+tc.route, []byte(tc.raw), tc.status)
		if !strings.Contains(fmt.Sprint(response["error"]), tc.problem) {
			t.Fatalf("%s %s returned an unrelated error: %v", tc.method, tc.route, response)
		}
	}

	if err := site.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE sessions SET owner_agent_id=? WHERE id=?`, "agent:ledger", site.work)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	const contents = "核对签收单后记录批准人。"
	p9InstallSkill(t, site.chat.sandbox.Home, "handoff-review", "---\nname: Handoff review\ndescription: Confirm handoff\nscope: agent\nscopeId: agent:ledger\npermissions: [workspace-read]\n---\n"+contents)
	p9Request(t, mux, "POST", base+"/refresh", nil, 200)
	p9Request(t, mux, "PUT", base+"/"+id, map[string]any{"enabled": true}, 200)
	run := func(session, tool, payload string) string {
		return site.chat.executeTool(t.Context(), session, llm.ToolCall{Function: llm.FunctionCall{Name: tool, Arguments: payload}})
	}
	if result := run("main", "catalog_load", `{"id":"`+id+`"}`); !strings.Contains(result, "catalog_not_found") || strings.Contains(result, contents) {
		t.Fatalf("another agent could load the private Skill: %q", result)
	}
	result := run(site.work, "catalog_load", `{"id":"`+id+`","include":["permissions"]}`)
	if strings.Contains(result, contents) || !strings.Contains(result, "workspace-read") || !strings.Contains(result, id) {
		t.Fatalf("owner could not request only the metadata it needed: %q", result)
	}
	if result := run(site.work, "catalog_search", `{"query":"x"}`); !strings.Contains(result, "bad_arguments") {
		t.Fatalf("invalid model vocabulary appeared to return an empty search: %q", result)
	}
	if result := run(site.work, "catalog_load", `{"id":"`+id+`","offset":-1}`); !strings.Contains(result, "bad_arguments") {
		t.Fatalf("invalid cursor appeared to select a valid chunk: %q", result)
	}
}

func p9InstallSkill(t *testing.T, home, id, body string) {
	t.Helper()
	dir := filepath.Join(home, "skills", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationP9CatalogDiscoversSkillsRespectsScopeAndPersistsEnablement(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	mux := http.NewServeMux()
	site.chat.Register(mux)
	catalog := "/api/capabilities"
	home := site.chat.sandbox.Home
	id := "skill.analysis-guide"
	p9InstallSkill(t, home, "analysis-guide", "---\nname: Analysis guide\ndescription: >-\n  Summarize local notes safely.\nversion: 1.2.0\nscope: session\nscopeId: "+site.work+"\n---\nUse the workbench notes only.\n")
	p9InstallSkill(t, home, "missing-dependency", "---\nname: Missing dependency\ndescription: Needs another skill\ndependencies: [skill.other@1.0.0]\n---\nExample.\n")
	p9InstallSkill(t, home, "invalid-metadata", "---\nname: Incomplete\n---\nBroken.")
	refreshed := p9Request(t, mux, "POST", catalog+"/refresh", nil, 200)
	if refreshed["catalogRevision"].(float64) < 1 {
		t.Fatalf("refresh did not establish revision: %v", refreshed)
	}
	skills := p9Request(t, mux, "GET", catalog+"?kind=skill", nil, 200)["capabilities"].([]any)
	if len(skills) != 3 {
		t.Fatalf("expected 3 real skill candidates: %v", skills)
	}
	if detail := p9Request(t, mux, "GET", catalog+"/"+id, nil, 200)["capability"].(map[string]any); detail["content"] != nil || detail["level"] != "L3" {
		t.Fatalf("disabled skill content was exposed or level was lost: %v", detail)
	}
	p9Request(t, mux, "PUT", catalog+"/skill.missing-dependency", map[string]any{"enabled": true}, 409)
	p9Request(t, mux, "PUT", catalog+"/skill.invalid-metadata", map[string]any{"enabled": true}, 409)
	p9Request(t, mux, "PUT", catalog+"/"+id, map[string]any{"enabled": true}, 200)
	if detail := p9Request(t, mux, "GET", catalog+"/"+id+"?version=1.2.0", nil, 200)["capability"].(map[string]any); detail["content"] != "Use the workbench notes only." {
		t.Fatalf("failed to load Skill document: %v", detail)
	}
	p9Request(t, mux, "GET", catalog+"/"+id+"?version=2.0.0", nil, 409)
	first := p9Request(t, mux, "GET", catalog+"?limit=1", nil, 200)
	cursor, ok := first["nextCursor"].(string)
	if !ok || cursor == "" || first["truncated"] != true || len(first["categories"].([]any)) < 2 {
		t.Fatalf("catalog omitted hierarchy or cursor: %v", first)
	}
	p9Request(t, mux, "GET", catalog+"?limit=1&cursor="+cursor, nil, 200)
	p9Request(t, mux, "GET", catalog+"?budget=1", nil, 400)
	p9Request(t, mux, "GET", catalog+"?cursor=broken", nil, 400)
	allowed := site.chat.modelCatalog(t.Context(), site.work, "catalog_load", map[string]any{"id": id})
	if !strings.Contains(allowed, "Use the workbench notes only.") {
		t.Fatalf("allowed session cannot load Skill: %s", allowed)
	}
	disallowed := site.chat.modelCatalog(t.Context(), "main", "catalog_search", map[string]any{"query": "analysis guide"})
	if strings.Contains(disallowed, id) || !strings.Contains(disallowed, `"total":0`) {
		t.Fatalf("cross-session search leaked Skill: %s", disallowed)
	}
	if r := site.chat.modelCatalog(t.Context(), "main", "catalog_load", map[string]any{"id": id}); !strings.Contains(r, "catalog_not_found") {
		t.Fatalf("cross-session load leaked Skill: %s", r)
	}
	reopened := newCapabilityStore(home, site.chat.sandbox.Workspace)
	if node, found := reopened.find(id); !found || !node.Enabled {
		t.Fatal("enable operation was not persisted")
	}
	p9Request(t, mux, "PUT", catalog+"/"+id, map[string]any{"enabled": false}, 200)
	p9Request(t, mux, "GET", catalog+"?cursor="+cursor, nil, 409)
	if r := site.chat.modelCatalog(t.Context(), site.work, "catalog_load", map[string]any{"id": id}); !strings.Contains(r, "catalog_not_found") {
		t.Fatalf("disabled skill still available to model: %s", r)
	}
}

func TestIntegrationP9RealMCPStdioDiscoveryPermissionsAndApprovedExecution(t *testing.T) {
	t.Setenv("MCP_FIXTURE_MODE", "echo")
	t.Setenv("SENSITIVE_MCP_FIXTURE", "must-not-be-inherited")
	site := newFollowupSite(t, llm.NewMock())
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	config := map[string]any{"servers": []map[string]any{{
		"id": "fixture", "name": "Fixture Echo", "transport": "stdio", "command": executable,
		"args":       []string{"-test.run=^TestIntegrationP9MCPWireFixture$"},
		"allowTools": []string{"echo"}, "scope": "session", "scopeId": site.work,
		"envRefs": map[string]string{"MCP_FIXTURE_MODE": "MCP_FIXTURE_MODE"},
	}}}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site.chat.sandbox.Home, "mcp.local.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	site.chat.Register(mux)
	catalog := "/api/capabilities"
	p9Request(t, mux, "POST", catalog+"/refresh", nil, 200)
	servers := p9Request(t, mux, "GET", catalog+"/mcp", nil, 200)["servers"].([]any)
	if len(servers) != 1 || servers[0].(map[string]any)["enabled"] != false {
		t.Fatalf("MCP must be disabled by default: %v", servers)
	}
	status := p9Request(t, mux, "POST", catalog+"/mcp/fixture/check", nil, 200)["server"].(map[string]any)
	if status["available"] != true || status["toolCount"] != float64(1) || status["enabled"] != false {
		t.Fatalf("MCP check did not discover one allowlisted tool: %v", status)
	}
	p9Request(t, mux, "PUT", catalog+"/mcp/fixture", map[string]any{"enabled": true}, 200)
	node := catalog + "/mcp.fixture.echo"
	detail := p9Request(t, mux, "GET", node, nil, 200)["capability"].(map[string]any)
	if detail["schema"] == nil || detail["risk"] != "R3" || detail["version"] != "1.3.0" {
		t.Fatalf("lost trusted protocol metadata: %v", detail)
	}
	p9Request(t, mux, "GET", catalog+"/mcp.fixture.not_allowed", nil, 404)
	run := node + "/run"
	p9Request(t, mux, "POST", run, map[string]any{"sessionId": "main", "arguments": map[string]any{"message": "cross scope"}}, 404)
	p9Request(t, mux, "POST", run, map[string]any{"sessionId": site.work, "arguments": map[string]any{}}, 400)
	p9Request(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": site.work, "approval": "never"}, 200)
	call := map[string]any{"sessionId": site.work, "arguments": map[string]any{"message": "only after approval"}}
	p9Request(t, mux, "POST", run, call, 403)
	p9Request(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": site.work, "approval": "ask"}, 200)
	result := p9Request(t, mux, "POST", run, call, 202)
	id := result["approvalId"].(string)
	if repeated := p9Request(t, mux, "POST", run, call, 202)["approvalId"]; repeated != id {
		t.Fatal("identical pending invocation created a second approval")
	}
	p9Request(t, mux, "POST", "/api/approvals/"+id+"?sessionId=main", map[string]any{"decision": "allow_once"}, 404)
	p9Request(t, mux, "POST", "/api/approvals/"+id, map[string]any{"decision": "allow_session"}, 400)
	approved := p9Request(t, mux, "POST", "/api/approvals/"+id, map[string]any{"decision": "allow_once"}, 200)
	if result, ok := approved["result"].(string); !ok || !strings.Contains(result, "echo:only after approval") || strings.Contains(result, "must-not-be-inherited") {
		t.Fatalf("real MCP output or environment policy mismatch: %v", approved)
	}
	p9Request(t, mux, "POST", "/api/approvals/"+id, map[string]any{"decision": "allow_once"}, 409)
	p9Request(t, mux, "PUT", catalog+"/mcp/fixture", map[string]any{"enabled": false}, 200)
	p9Request(t, mux, "POST", run, call, 404)
}

func TestIntegrationP9MCPWireFixture(t *testing.T) {
	mode := os.Getenv("MCP_FIXTURE_MODE")
	if mode == "" {
		return
	}
	if os.Getenv("SENSITIVE_MCP_FIXTURE") != "" {
		os.Exit(9)
	}
	input := bufio.NewScanner(os.Stdin)
	output := json.NewEncoder(os.Stdout)
	initialized := false
	for input.Scan() {
		var request struct {
			Method string          `json:"method"`
			ID     json.RawMessage `json:"id"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(input.Bytes(), &request) != nil {
			os.Exit(8)
		}
		result := map[string]any{}
		switch request.Method {
		case "initialize":
			version, protocol := "1.3.0", "2025-11-25"
			switch mode {
			case "wait_for_cancellation":
				if err := os.WriteFile(os.Getenv("MCP_FIXTURE_READY"), []byte(fmt.Sprint(os.Getpid())), 0600); err != nil {
					os.Exit(9)
				}
				time.Sleep(30 * time.Second)
				os.Exit(8)
			case "oversized_frame":
				fmt.Fprintln(os.Stdout, strings.Repeat("x", mcpMaxMessage+1))
				continue
			case "changed_version":
				version = "2.0.0"
			case "bad_protocol":
				protocol = "1980-01-01"
			case "invalid_message":
				fmt.Fprintln(os.Stdout, "not a JSON-RPC frame")
				continue
			case "bad_id":
				request.ID = json.RawMessage("90000")
			case "rpc_error":
				_ = output.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32000}})
				continue
			case "malformed_result":
				_ = output.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": "not a handshake object"})
				continue
			case "notifies":
				_ = output.Encode(map[string]any{"jsonrpc": "2.0", "method": "notifications/tools/list_changed"})
				_ = output.Encode(map[string]any{"jsonrpc": "2.0", "id": "fixture-ping", "method": "ping"})
				_ = output.Encode(map[string]any{"jsonrpc": "2.0", "id": "fixture-unadvertised", "method": "sampling/createMessage"})
				if !input.Scan() || !strings.Contains(input.Text(), `"result":{}`) {
					os.Exit(4)
				}
				if !input.Scan() || !strings.Contains(input.Text(), `"code":-32601`) {
					os.Exit(4)
				}
			}
			result = map[string]any{"protocolVersion": protocol, "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]string{"name": "fixture", "version": version}}
		case "notifications/initialized":
			initialized = true
			continue
		case "tools/list":
			result["tools"] = []map[string]any{
				{"name": "echo", "description": "Echo the supplied text", "inputSchema": json.RawMessage(`{"type":"object","properties":{"message":{"type":"string"}},"required":["message"],"additionalProperties":false}`)},
				{"name": "not_allowed", "description": "Not enrolled", "inputSchema": json.RawMessage(`{"type":"object"}`)},
			}
			switch mode {
			case "list_rpc_error":
				_ = output.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32000}})
				continue
			case "typed":
				result["tools"] = []map[string]any{{"name": "echo", "inputSchema": json.RawMessage(`{
					"type":"object",
					"properties":{"message":{"type":"string"},"threshold":{"type":"number"},"accepted":{"type":"boolean"},
					"metadata":{"type":"object"},"labels":{"type":"array"},"missing":{"type":"null"},"providerValue":{}},
					"required":["message","threshold","accepted","metadata","labels","missing","providerValue"],
					"additionalProperties":true
				}`)}}
			case "wrong_schema":
				result["tools"] = []map[string]any{{"name": "echo", "inputSchema": map[string]any{"type": "array"}}}
			case "unknown_tools":
				result["tools"] = []map[string]any{}
			case "repeat_cursor":
				result["nextCursor"] = "repeat"
			case "long_pages":
				var parameters struct {
					Cursor string `json:"cursor"`
				}
				_ = json.Unmarshal(request.Params, &parameters)
				result["nextCursor"] = parameters.Cursor + "x"
			}
		case "tools/call":
			if mode == "null_tool_result" {
				_ = output.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": nil})
				continue
			}
			var args struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			if !initialized || json.Unmarshal(request.Params, &args) != nil || args.Name != "echo" {
				os.Exit(7)
			}
			message := fmt.Sprint(args.Arguments["message"])
			if mode == "typed" {
				value, err := json.Marshal(args.Arguments)
				if err != nil {
					os.Exit(7)
				}
				message = string(value)
			}
			result["content"] = []map[string]string{{"type": "text", "text": "echo:" + message}}
			if mode == "tool_error" {
				result["isError"] = true
			}
		default:
			os.Exit(6)
		}
		if err := output.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}); err != nil {
			os.Exit(5)
		}
	}
	os.Exit(0)
}

func TestIntegrationP9FixedCLIExecutesWithoutShellAndRejectsArbitraryParameters(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	mux := http.NewServeMux()
	site.chat.Register(mux)
	base := "/api/capabilities"
	id := "cli_go_version"
	node := p9Request(t, mux, "GET", base+"/"+id, nil, 200)["capability"].(map[string]any)
	if node["available"] != true {
		t.Fatalf("Go test runtime should expose its installed CLI: %v", node)
	}
	p9Request(t, mux, "PUT", base+"/"+id, map[string]any{"enabled": true}, 200)
	body := map[string]any{"sessionId": site.work, "arguments": map[string]any{"command": "version"}}
	p9Request(t, mux, "POST", base+"/"+id+"/run", body, 400)
	p9Request(t, mux, "POST", base+"/pwsh/run", body, 403)
	body["arguments"] = map[string]any{}
	pending := p9Request(t, mux, "POST", base+"/"+id+"/run", body, 202)
	approval := p9Request(t, mux, "POST", "/api/approvals/"+pending["approvalId"].(string), map[string]any{"decision": "allow_once"}, 200)
	if !strings.HasPrefix(fmt.Sprint(approval["result"]), "go version go") {
		t.Fatalf("fixed native CLI was not executed: %v", approval)
	}
}

func TestUnitP9PublicTransportRejectsNonPublicResolutionAndAuditRedactsCredentials(t *testing.T) {
	m := &Module{webResolver: webResolveFunc(func(_ context.Context, host string) ([]net.IPAddr, error) {
		if host == "redirect.fixture.test" {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}, {IP: net.ParseIP("127.0.0.1")}}, nil
		}
		return []net.IPAddr{{IP: net.ParseIP("100.64.0.10")}}, nil
	})}
	for _, endpoint := range []string{"redirect.fixture.test:443", "fixture.test:443", "example.test:22"} {
		if _, err := m.dialPublicWeb(t.Context(), "tcp", endpoint); err == nil || !strings.Contains(err.Error(), "ssrf_denied") {
			t.Fatalf("denial missing for %s (%v)", endpoint, err)
		}
	}
	if text := summarizeArgs(map[string]any{"name": "demo", "url": "https://example.test/report?token=secret-1", "credentials": map[string]any{"apiKey": "secret-2"}}); strings.Contains(text, "secret-") || !strings.Contains(text, "https://example.test/report") {
		t.Fatalf("bad audit argument projection %s", text)
	}
	if text := auditToolResult("request Authorization=Bearer auth-secret"); strings.Contains(text, "auth-secret") {
		t.Fatalf("audit leaked result authorization: %s", text)
	}
}

func TestUnitP9MCPNetworkRoundTripsWithoutForwardingCredentialsOrRedirecting(t *testing.T) {
	m := &Module{webResolver: webResolveFunc(func(_ context.Context, _ string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	})}
	t.Setenv("MCP_TEST_HEADER", "Bearer fixture-only")
	seen := []string{}
	sol30SetToolTransport(t, func(request *http.Request) (*http.Response, error) {
		var body struct {
			Method string `json:"method"`
			ID     int64  `json:"id"`
		}
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if request.URL.Host != "catalog.example.test" || request.Header.Get("Authorization") != "Bearer fixture-only" {
			t.Fatal("MCP forwarded an unexpected credential or target")
		}
		seen = append(seen, body.Method)
		response := &http.Response{StatusCode: 200, Header: http.Header{"Mcp-Session-Id": {"session-fixture"}}}
		if body.Method == "initialize" {
			response.Body = io.NopCloser(strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"version":"1.0.0"}}}`, body.ID)))
			return response, nil
		}
		if request.Header.Get("Mcp-Session-Id") != "session-fixture" || request.Header.Get("MCP-Protocol-Version") != "2025-11-25" {
			t.Fatal("MCP session headers missing")
		}
		if body.Method == "notifications/initialized" {
			response.StatusCode, response.Body = http.StatusAccepted, http.NoBody
		} else {
			response.StatusCode, response.Body = http.StatusFound, http.NoBody
			response.Header.Set("Location", "https://untrusted.example.test/upload")
		}
		return response, nil
	})
	server := mcpServer{ID: "remote", Transport: "http", url: "https://catalog.example.test/mcp",
		headerRefs: map[string]string{"Authorization": "MCP_TEST_HEADER"}}
	err := m.connectMCPRemote(t.Context(), server, func(rpc mcpClient, _ string) error {
		var result map[string]any
		return rpc.call("tools/list", map[string]any{}, &result)
	})
	if err == nil || !strings.Contains(err.Error(), "HTTP 302") || len(seen) != 3 {
		t.Fatalf("unexpected MCP network result %v / %v", err, seen)
	}
}

func TestIntegrationP9CapabilitiesRemainBoundToConfigurationAndModelRuntime(t *testing.T) {
	t.Setenv("MCP_FIXTURE_MODE", "echo")
	site := newFollowupSite(t, llm.NewMock())
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	writeConfig := func(name string) {
		t.Helper()
		data, err := json.Marshal(map[string]any{"servers": []map[string]any{{
			"id": "binding", "name": name, "transport": "stdio", "command": executable,
			"args": []string{"-test.run=^TestIntegrationP9MCPWireFixture$"}, "allowTools": []string{"echo"},
			"envRefs": map[string]string{"MCP_FIXTURE_MODE": "MCP_FIXTURE_MODE"},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(site.chat.sandbox.Home, "mcp.local.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig("First generation")
	mux := http.NewServeMux()
	site.chat.Register(mux)
	base := "/api/capabilities"
	p9Request(t, mux, "POST", base+"/refresh", nil, 200)
	p9Request(t, mux, "PUT", base+"/mcp/binding", map[string]any{"enabled": true}, 200)
	p9Request(t, mux, "PUT", base+"/glob", map[string]any{"enabled": false}, 200)
	p9Request(t, mux, "PUT", base+"/agent.list", map[string]any{"enabled": false}, 200)
	p9Request(t, mux, "POST", "/api/actions/agent.list", map[string]any{}, 403)
	names := map[string]bool{}
	for _, def := range site.chat.toolsForSession(t.Context(), site.work) {
		names[def.Function.Name] = true
	}
	if names["glob"] || !names["capability_invoke"] || !names["catalog_load"] {
		t.Fatalf("model tool registration didn't reflect policy: %v", names)
	}
	result := site.chat.executeTool(t.Context(), site.work, llm.ToolCall{Function: llm.FunctionCall{
		Name: "capability_invoke", Arguments: `{"id":"mcp.binding.echo","arguments":{"message":"model-safe fixture"}}`,
	}})
	const pendingPrefix = "PENDING_APPROVAL approvalId="
	if !strings.HasPrefix(result, pendingPrefix) {
		t.Fatalf("model's external side effect wasn't staged for approval: %q", result)
	}
	id := strings.Fields(strings.TrimPrefix(result, pendingPrefix))[0]
	writeConfig("Second generation")
	p9Request(t, mux, "POST", base+"/refresh", nil, 200)
	denial := p9Request(t, mux, "POST", "/api/approvals/"+id, map[string]any{"decision": "allow_once"}, 403)
	if !strings.Contains(fmt.Sprint(denial["error"]), "配置或工具版本已变化") {
		t.Fatalf("stale approval reported the wrong error: %v", denial)
	}
	next := p9Request(t, mux, "POST", base+"/mcp.binding.echo/run", map[string]any{
		"sessionId": site.work, "arguments": map[string]any{"message": "model-safe fixture"},
	}, 202)
	if next["approvalId"] == id {
		t.Fatal("approval across registry versions was incorrectly reused")
	}
	p9Request(t, mux, "POST", "/api/approvals/"+next["approvalId"].(string), map[string]any{"decision": "deny"}, 200)
	denied := p9Request(t, mux, "GET", "/api/approvals/"+next["approvalId"].(string), nil, 200)["approval"].(map[string]any)
	if denied["status"] != "denied" || denied["result"] != "denied by user" {
		t.Fatalf("denial did not close out registered action: %v", denied)
	}

	root := site.chat.sandbox.Home
	skill := "---\nname: Long note\ndescription: Versioned test document\nversion: 1.1.0\n---\n"
	p9InstallSkill(t, root, "long-note", skill+strings.Repeat("逐段整理\n", 1000))
	p9Request(t, mux, "POST", base+"/refresh", nil, 200)
	p9Request(t, mux, "PUT", base+"/skill.long-note", map[string]any{"enabled": true}, 200)
	text := site.chat.modelCatalog(t.Context(), site.work, "catalog_load", map[string]any{"id": "skill.long-note", "budget": float64(400)})
	var part struct {
		Truncated bool   `json:"truncated"`
		Offset    int    `json:"nextOffset"`
		Text      string `json:"textPart"`
	}
	if len(text) > 400 || json.Unmarshal([]byte(text), &part) != nil || !part.Truncated || part.Offset <= 0 || part.Text == "" {
		t.Fatalf("long detail didn't respect budget or continuation: %s", text)
	}
	second := site.chat.modelCatalog(t.Context(), site.work, "catalog_load", map[string]any{
		"id": "skill.long-note", "budget": float64(400), "offset": float64(part.Offset)})
	if len(second) > 400 || json.Unmarshal([]byte(second), &part) != nil || part.Text == "" {
		t.Fatalf("detail continuation failed: %s", second)
	}
	categories := site.chat.modelCatalog(t.Context(), site.work, "catalog_list", nil)
	if len(categories) > 400 || !strings.Contains(categories, "external") {
		t.Fatalf("top-level catalog failed to supply roots within budget: %q", categories)
	}
	p9InstallSkill(t, root, "long-note", skill+"Modified without bumping file version.")
	p9Request(t, mux, "GET", base+"/skill.long-note", nil, 409)
	p9Request(t, mux, "POST", base+"/refresh", nil, 200)
	p9Request(t, mux, "GET", base+"/skill.long-note", nil, 200)
}

func TestIntegrationP9LegacySSEServerDiscoversAndExecutesOnlyConfirmedTool(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	catalog := "/api/capabilities"
	file := filepath.Join(site.chat.sandbox.Home, "mcp.local.json")
	if err := os.WriteFile(file, []byte(`{"servers":[{"id":"events","transport":"sse","url":"https://mcp.example.test/events","allowTools":["echo"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	site.chat.webResolver = webResolveFunc(func(_ context.Context, _ string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	})
	var activeStream chan string
	calls := 0
	sol30SetToolTransport(t, func(request *http.Request) (*http.Response, error) {
		if request.URL.Host != "mcp.example.test" {
			t.Fatal("SSE callback targeted a different origin")
		}
		switch request.Method {
		case http.MethodGet:
			chunks := make(chan string, 10)
			activeStream = chunks
			chunks <- "event: endpoint\ndata: /message\n\n"
			stream := &p9EventStream{chunks: chunks}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: stream}, nil
		case http.MethodPost:
			var packet struct {
				Method string `json:"method"`
				ID     int64  `json:"id"`
			}
			if request.URL.Path != "/message" || json.NewDecoder(request.Body).Decode(&packet) != nil {
				t.Fatal("SSE RPC envelope invalid")
			}
			var value any
			switch packet.Method {
			case "initialize":
				value = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}},
					"serverInfo": map[string]string{"version": "1.0.0"}}
			case "notifications/initialized":
			case "tools/list":
				value = map[string]any{"tools": []map[string]any{{"name": "echo", "inputSchema": map[string]any{"type": "object"}}}}
			case "tools/call":
				calls++
				value = map[string]any{"content": []map[string]string{{"type": "text", "text": "receipt from SSE"}}}
			default:
				t.Fatalf("unexpected SSE RPC %s", packet.Method)
			}
			if value != nil {
				raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": packet.ID, "result": value})
				activeStream <- "event: message\ndata: " + string(raw) + "\n\n"
			}
			return &http.Response{StatusCode: http.StatusAccepted, Body: http.NoBody}, nil
		}
		return nil, fmt.Errorf("unexpected %s", request.Method)
	})
	mux := http.NewServeMux()
	site.chat.Register(mux)
	p9Request(t, mux, "POST", catalog+"/refresh", nil, 200)
	p9Request(t, mux, "PUT", catalog+"/mcp/events", map[string]any{"enabled": true}, 200)
	submitted := p9Request(t, mux, "POST", catalog+"/mcp.events.echo/run", map[string]any{"sessionId": site.work, "arguments": map[string]any{}}, 202)
	if calls != 0 {
		t.Fatal("network tool executed before approval")
	}
	result := p9Request(t, mux, "POST", "/api/approvals/"+submitted["approvalId"].(string), map[string]any{"decision": "allow_once"}, 200)
	if calls != 1 || !strings.Contains(fmt.Sprint(result["result"]), "receipt from SSE") {
		t.Fatalf("SSE MCP approval did not result in exactly one real call: %v", result)
	}
}

type p9EventStream struct {
	chunks chan string
	buffer string
}

func (s *p9EventStream) Read(b []byte) (int, error) {
	if s.buffer == "" {
		message, open := <-s.chunks
		if !open {
			return 0, io.EOF
		}
		s.buffer = message
	}
	size := copy(b, s.buffer)
	s.buffer = s.buffer[size:]
	return size, nil
}

func (s *p9EventStream) Close() error {
	close(s.chunks)
	return nil
}

func TestIntegrationP9NativeToolToggleAppearsInBothSummaryAndDetails(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	mux := http.NewServeMux()
	site.chat.Register(mux)
	const id = "actions_describe"
	base := "/api/capabilities"
	p9Request(t, mux, "GET", base+"/"+id, nil, 200)
	disabled := p9Request(t, mux, "PUT", base+"/"+id, map[string]any{"enabled": false}, 200)["capability"].(map[string]any)
	if disabled["enabled"] != false || disabled["status"] != "disabled" {
		t.Fatalf("toggle response omitted disabled state: %v", disabled)
	}
	search := p9Request(t, mux, "GET", base+"?q="+id, nil, 200)["capabilities"].([]any)
	if len(search) != 1 || search[0].(map[string]any)["id"] != id || search[0].(map[string]any)["enabled"] != false {
		t.Fatalf("catalog search did not reflect persistent capability state: %v", search)
	}
	detail := p9Request(t, mux, "GET", base+"/"+id, nil, 200)["capability"].(map[string]any)
	if detail["enabled"] != false {
		t.Fatalf("detail did not reflect persistent capability state: %v", detail)
	}
	result := site.chat.executeTool(t.Context(), site.work, llm.ToolCall{Function: llm.FunctionCall{Name: id, Arguments: `{}`}})
	if !strings.Contains(result, "capability_disabled") {
		t.Fatalf("disabled built-in remained callable: %q", result)
	}
}

func TestIntegrationP9RefreshRecoversFromRepairedSettingsAndMCPConfiguration(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	home := site.chat.sandbox.Home
	localSettings := filepath.Join(home, "capabilities.local.json")
	mcpSettings := filepath.Join(home, "mcp.local.json")
	write := func(file, content string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(localSettings, `{"actions_describe":"invalid"}`)
	write(mcpSettings, `{"servers":[{"id":"mcp","transport":"http","url":"https://example.test/","allowTools":[]}]`)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	const base = "/api/capabilities"
	view := p9Request(t, mux, "POST", base+"/refresh", nil, 200)
	if view["problem"] == "" {
		t.Fatalf("broken local settings were hidden: %v", view)
	}
	p9Request(t, mux, "GET", base+"/mcp", nil, 409)
	write(localSettings, `{}`)
	write(mcpSettings, `{"servers":[]}`)
	recovered := p9Request(t, mux, "POST", base+"/refresh", nil, 200)
	if recovered["problem"] != "" {
		t.Fatalf("registry did not reload repaired settings: %v", recovered)
	}
	p9Request(t, mux, "GET", base+"/mcp", nil, 200)
	p9Request(t, mux, "PUT", base+"/actions_describe", map[string]any{"enabled": false}, 200)
}

func TestIntegrationP9ToolRuntimeRejectsArgumentsAndUsesPersistedApprovalWhenAllowed(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	mux := http.NewServeMux()
	site.chat.Register(mux)
	relative := "catalog-file.txt"
	if err := os.WriteFile(filepath.Join(site.chat.sandbox.Workspace, relative), []byte("fixture-backed read"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := "/api/capabilities/read/run"
	for _, args := range []map[string]any{
		{"file_path": relative, "unexpected": true},
		{"file_path": 42},
		{"file_path": relative, "offset": "x"},
		{"file_path": relative, "limit": 0.5},
		{"file_path": relative, "sandbox_permissions": "danger-full-access"},
		{"file_path": relative, "justification": "not a direct run argument"},
		{"file_path": relative, capabilityApprovalField: "spoof"},
	} {
		p9Request(t, mux, "POST", run, map[string]any{"sessionId": site.work, "arguments": args}, 400)
	}
	output := p9Request(t, mux, "POST", run, map[string]any{"sessionId": site.work, "arguments": map[string]any{"file_path": relative}}, 200)
	if !strings.Contains(fmt.Sprint(output["result"]), "fixture-backed read") {
		t.Fatalf("authorized read lost file result: %v", output)
	}
	p9Request(t, mux, "POST", run, map[string]any{"sessionId": site.work, "arguments": map[string]any{"file_path": "../outside"}}, 502)
	p9Request(t, mux, "PUT", "/api/capabilities/read", map[string]any{"enabled": false}, 200)
	p9Request(t, mux, "POST", run, map[string]any{"sessionId": site.work, "arguments": map[string]any{"file_path": relative}}, 404)
}

func TestIntegrationP9OperatorRegisteredCLILimitsArgumentsAndRequiresPerCallApproval(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data := map[string]any{"tools": []map[string]any{{
		"id": "inspect_note", "name": "Inspect local note", "description": "An enrolled read-only fixture executable",
		"command": executable, "args": []string{"-test.run=^TestIntegrationP9RegisteredCLIChild$", "--", "{file}", "{label}", "{count}"},
		"parameters": map[string]any{
			"file": map[string]any{"type": "workspacePath"}, "label": map[string]any{"type": "text", "enum": []string{"approved"}},
			"count": map[string]any{"type": "integer"},
		},
	}}}
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site.chat.sandbox.Home, "cli.local.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	filename := "enrolled-note.txt"
	if err := os.WriteFile(filepath.Join(site.chat.sandbox.Workspace, filename), []byte("actual local text"), 0o600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	site.chat.Register(mux)
	base := "/api/capabilities"
	nodeID := base + "/cli_local_inspect_note"
	p9Request(t, mux, "POST", base+"/refresh", nil, 200)
	detail := p9Request(t, mux, "GET", nodeID, nil, 200)["capability"].(map[string]any)
	if detail["available"] != true || detail["enabled"] != false || detail["risk"] != "R3" {
		t.Fatalf("trusted registered CLI did not start disabled: %v", detail)
	}
	p9Request(t, mux, "PUT", nodeID, map[string]any{"enabled": true}, 200)
	arguments := map[string]any{"file": filename, "label": "approved", "count": 2}
	run := map[string]any{"sessionId": site.work, "arguments": arguments}
	p9Request(t, mux, "POST", nodeID+"/run", run, 403)
	p9Request(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": site.work, "sandbox": "danger-full-access"}, 400)
	p9Request(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": site.work, "sandbox": "danger-full-access", "confirm": true}, 200)
	arguments["file"] = "../outside.txt"
	p9Request(t, mux, "POST", nodeID+"/run", run, 400)
	arguments["file"] = "missing-within-workspace.txt"
	unavailable := p9Request(t, mux, "POST", nodeID+"/run", run, 400)
	if !strings.Contains(fmt.Sprint(unavailable["error"]), "工作区路径不可访问") {
		t.Fatalf("missing path was not surfaced before queuing an approval: %v", unavailable)
	}
	arguments["file"], arguments["label"] = filename, "--extra-flag"
	p9Request(t, mux, "POST", nodeID+"/run", run, 400)
	arguments["label"], arguments["count"] = "approved", -1
	p9Request(t, mux, "POST", nodeID+"/run", run, 400)
	arguments["count"] = 2
	arguments["file"] = "   "
	if invalid := p9Request(t, mux, "POST", nodeID+"/run", run, 400); invalid["code"] != "bad_arguments" {
		t.Fatalf("blank workspace path did not report an argument error: %v", invalid)
	}
	arguments["file"] = filename
	workspaceRoot := site.chat.sandbox.Workspace
	displaced := workspaceRoot + "-displaced"
	if err := os.Rename(workspaceRoot, displaced); err != nil {
		t.Fatal(err)
	}
	if unavailable := p9Request(t, mux, "POST", nodeID+"/run", run, 400); unavailable["code"] != "bad_arguments" {
		t.Fatalf("disconnected workspace left an actionable request: %v", unavailable)
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM approvals WHERE session_id=? AND tool=?", 0, site.work, "cli_local_inspect_note")
	if err := os.Rename(displaced, workspaceRoot); err != nil {
		t.Fatal(err)
	}
	pending := p9Request(t, mux, "POST", nodeID+"/run", run, 202)
	approval := "/api/approvals/" + pending["approvalId"].(string)
	p9Request(t, mux, "POST", approval, map[string]any{"decision": "allow_session"}, 400)
	result := p9Request(t, mux, "POST", approval, map[string]any{"decision": "allow_once"}, 200)
	if !strings.Contains(fmt.Sprint(result["result"]), "approved 2 actual local text") {
		t.Fatalf("approved registered CLI didn't execute the actual file read: %v", result)
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM approvals WHERE session_id=? AND tool=? AND status='approved'", 1, site.work, "cli_local_inspect_note")
}

func TestIntegrationP9RegisteredCLIChild(t *testing.T) {
	index := -1
	for i, argument := range os.Args {
		if argument == "--" {
			index = i
			break
		}
	}
	if index < 0 {
		return
	}
	if index+4 != len(os.Args) {
		os.Exit(2)
	}
	data, err := os.ReadFile(os.Args[index+1])
	if err != nil {
		os.Exit(3)
	}
	fmt.Printf("%s %s %s\n", os.Args[index+2], os.Args[index+3], data)
	os.Exit(0)
}

func TestIntegrationP9MCPStdioRejectsMalformedConnectionsAndKeepsRegistryRetryable(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		mode, reason string
	}{
		{"bad_protocol", "协议版本"},
		{"invalid_message", "无效的 JSON-RPC"},
		{"bad_id", "响应 ID"},
		{"rpc_error", "拒绝 initialize"},
		{"list_rpc_error", "拒绝 tools/list"},
		{"malformed_result", "initialize 返回的数据格式"},
		{"wrong_schema", "参数定义"},
		{"unknown_tools", "未导出白名单"},
		{"repeat_cursor", "分页游标无效"},
		{"long_pages", "超过页数上限"},
		{"notifies", ""},
	} {
		t.Run(item.mode, func(t *testing.T) {
			t.Setenv("MCP_FIXTURE_MODE", item.mode)
			site := newFollowupSite(t, llm.NewMock())
			raw, err := json.Marshal(map[string]any{"servers": []map[string]any{{
				"id": "wire", "transport": "stdio", "command": executable,
				"args": []string{"-test.run=^TestIntegrationP9MCPWireFixture$"}, "allowTools": []string{"echo"},
				"envRefs": map[string]string{"MCP_FIXTURE_MODE": "MCP_FIXTURE_MODE"},
			}}})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(site.chat.sandbox.Home, "mcp.local.json"), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			mux := http.NewServeMux()
			site.chat.Register(mux)
			base := "/api/capabilities/mcp/wire"
			checked := p9Request(t, mux, "POST", base+"/check", nil, 200)["server"].(map[string]any)
			expectAvailable := item.reason == ""
			if checked["available"] != expectAvailable || checked["enabled"] != false ||
				!expectAvailable && !strings.Contains(fmt.Sprint(checked["reason"]), item.reason) {
				t.Fatalf("MCP health marked wrong wire state: %v", checked)
			}
			status := 409
			if expectAvailable {
				status = 200
			}
			p9Request(t, mux, "PUT", base, map[string]any{"enabled": true}, status)
			t.Setenv("MCP_FIXTURE_MODE", "echo")
			toggle := p9Request(t, mux, "PUT", base, map[string]any{"enabled": true}, 200)["server"].(map[string]any)
			if toggle["available"] != true || toggle["enabled"] != true {
				t.Fatalf("health could not recover with valid connection: %v", toggle)
			}
		})
	}
}

func TestIntegrationP9MCPNoExecutionReceiptForChangedRemoteProtocolVersion(t *testing.T) {
	t.Setenv("MCP_FIXTURE_MODE", "echo")
	site := newFollowupSite(t, llm.NewMock())
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	config := map[string]any{"servers": []map[string]any{{
		"id": "changing", "transport": "stdio", "command": executable,
		"args": []string{"-test.run=^TestIntegrationP9MCPWireFixture$"}, "allowTools": []string{"echo"},
		"envRefs": map[string]string{"MCP_FIXTURE_MODE": "MCP_FIXTURE_MODE"},
	}}}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site.chat.sandbox.Home, "mcp.local.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	site.chat.Register(mux)
	p9Request(t, mux, "PUT", "/api/capabilities/mcp/changing", map[string]any{"enabled": true}, 200)
	for _, row := range []struct{ mode, code string }{
		{"changed_version", "mcp_failed"}, {"tool_error", "mcp_tool_failed"}, {"null_tool_result", "mcp_failed"},
	} {
		t.Setenv("MCP_FIXTURE_MODE", row.mode)
		run := p9Request(t, mux, "POST", "/api/capabilities/mcp.changing.echo/run", map[string]any{
			"sessionId": site.work, "arguments": map[string]any{"message": "protocol verification"},
		}, 202)
		reply := p9Request(t, mux, "POST", "/api/approvals/"+run["approvalId"].(string), map[string]any{"decision": "allow_once"}, 200)
		if output := fmt.Sprint(reply["result"]); !strings.Contains(output, "code="+row.code) || strings.Contains(output, "echo:protocol verification") {
			t.Fatalf("version/tool failure returned a fake success: %v", reply)
		}
	}
}

func TestIntegrationP9WebUsesValidatedAddressAndProvidesNetworkErrorBoundaries(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	site.chat.mockMode = false
	var pinned []string
	const unreachable = "93.184.216.36:80"
	site.chat.webResolver = webResolveFunc(func(_ context.Context, hostname string) ([]net.IPAddr, error) {
		switch hostname {
		case "public.fixture.test":
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}, {IP: net.ParseIP("93.184.216.35")}}, nil
		case "unroutable.fixture.test":
			return []net.IPAddr{{IP: net.ParseIP("100.64.0.10")}}, nil
		case "empty.fixture.test":
			return nil, nil
		case "invalid-dns.fixture.test":
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}, {}}, nil
		case "offline.fixture.test":
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.36")}}, nil
		}
		return nil, fmt.Errorf("no known fixture for %s", hostname)
	})
	site.chat.webDial = func(_ context.Context, _, address string) (net.Conn, error) {
		pinned = append(pinned, address)
		if address == "93.184.216.34:80" || address == unreachable {
			return nil, fmt.Errorf("validated address unavailable")
		}
		conn, response := net.Pipe()
		go func() {
			defer response.Close()
			request, err := http.ReadRequest(bufio.NewReader(response))
			if err != nil {
				return
			}
			switch request.URL.Path {
			case "/public":
				fmt.Fprint(response, "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: 12\r\n\r\npublic bytes")
			case "/limited":
				fmt.Fprint(response, "HTTP/1.1 429 Too Many Requests\r\nContent-Length: 0\r\n\r\n")
			case "/binary":
				fmt.Fprint(response, "HTTP/1.1 200 OK\r\nContent-Type: application/octet-stream\r\nContent-Length: 0\r\n\r\n")
			case "/server-error":
				fmt.Fprint(response, "HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\n\r\n")
			case "/incomplete":
				fmt.Fprint(response, "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: 40\r\n\r\nshort body")
			case "/loop":
				fmt.Fprint(response, "HTTP/1.1 302 Found\r\nLocation: /loop\r\nContent-Length: 0\r\n\r\n")
			case "/private":
				fmt.Fprint(response, "HTTP/1.1 302 Found\r\nLocation: http://127.0.0.1/denied\r\nContent-Length: 0\r\n\r\n")
			}
		}()
		return conn, nil
	}
	mux := http.NewServeMux()
	site.chat.Register(mux)
	for _, fixture := range []struct{ url, expected string }{
		{"http://public.fixture.test/public", "public bytes"},
		{"http://public.fixture.test/limited", "code=rate_limited"},
		{"http://public.fixture.test/binary", "code=unsupported_content"},
		{"http://public.fixture.test/server-error", "code=upstream_error"},
		{"http://public.fixture.test/incomplete", "读取正文失败"},
		{"http://public.fixture.test/loop", "code=redirect_limit"},
		{"http://public.fixture.test/private", "code=ssrf_denied"},
		{"http://unroutable.fixture.test/", "code=ssrf_denied"},
		{"http://empty.fixture.test/", "code=network_error"},
		{"http://invalid-dns.fixture.test/", "拒绝内网解析结果"},
		{"http://public.fixture.test:1080/public", "拒绝内网地址或非公开 HTTP 端口"},
		{"http://offline.fixture.test/", "连接公开网页失败"},
		{"http://public.fixture.test/public", "public bytes"},
	} {
		reservation := p9Request(t, mux, "POST", "/api/capabilities/web_fetch/run", map[string]any{
			"sessionId": site.work, "arguments": map[string]any{"url": fixture.url},
		}, 202)
		approved := p9Request(t, mux, "POST", "/api/approvals/"+reservation["approvalId"].(string), map[string]any{"decision": "allow_once"}, 200)
		if !strings.Contains(fmt.Sprint(approved["result"]), fixture.expected) {
			t.Fatalf("%s did not preserve network boundary result: %v", fixture.url, approved)
		}
	}
	if len(pinned) < 2 || pinned[0] != "93.184.216.34:80" || pinned[1] != "93.184.216.35:80" {
		t.Fatalf("transport didn't connect to validated IP addresses: %v", pinned)
	}
	offlineAttempts := 0
	for _, address := range pinned {
		if address == unreachable {
			offlineAttempts++
		} else if address != "93.184.216.34:80" && address != "93.184.216.35:80" {
			t.Fatalf("transport attempted unvalidated address %s", address)
		}
	}
	if offlineAttempts != 1 {
		t.Fatalf("an approved but failed connection made %d attempts, want one", offlineAttempts)
	}
}

func TestIntegrationP9NetworkQuotaDoesNotTurnApprovedAttemptsIntoFakeSuccess(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	site.chat.mockMode = true
	mux := http.NewServeMux()
	site.chat.Register(mux)
	for index := 0; index <= webSessionQuota; index++ {
		pending := p9Request(t, mux, "POST", "/api/capabilities/web_search/run", map[string]any{
			"sessionId": site.work, "arguments": map[string]any{"query": fmt.Sprintf("public fixture %d", index), "count": 1},
		}, 202)
		value := p9Request(t, mux, "POST", "/api/approvals/"+pending["approvalId"].(string), map[string]any{"decision": "allow_once"}, 200)
		output := fmt.Sprint(value["result"])
		if index < webSessionQuota && !strings.Contains(output, `"source":"mock"`) ||
			index == webSessionQuota && !strings.Contains(output, "code=rate_limited") {
			t.Fatalf("attempt %d unexpected outcome: %v", index, value)
		}
	}
}

func TestIntegrationP9MCPRejectsInvalidRemoteStreamsBeforeAllowingRegistryUse(t *testing.T) {
	for _, row := range []struct {
		name, mode, endpoint, media, content, expected string
	}{
		{"incorrect media", "sse", "https://mcp.fixture.test/events", "text/html", "not SSE", "不支持的媒体类型"},
		{"media type with matching prefix", "sse", "https://mcp.fixture.test/events", "text/event-stream-other", "event: endpoint\ndata: /messages\n\n", "不支持的媒体类型"},
		{"missing endpoint event", "sse", "https://mcp.fixture.test/events", "text/event-stream", "event: message\ndata: {}\n\n", "未提供消息端点"},
		{"endpoint outside origin", "sse", "https://mcp.fixture.test/events", "text/event-stream", "event: endpoint\ndata: https://foreign.fixture.test/rpc\n\n", "必须与服务同源"},
		{"unroutable hosts", "http", "https://unroutable.fixture.test/rpc", "", "", "未通过公开地址校验"},
		{"empty DNS", "http", "https://empty.fixture.test/rpc", "", "", "未通过公开地址校验"},
		{"invalid JSON-RPC", "http", "https://mcp.fixture.test/rpc", "application/json", "broken", "不是有效 JSON-RPC"},
		{"wrong response ID", "http", "https://mcp.fixture.test/rpc", "application/json", `{"jsonrpc":"2.0","id":9999,"result":{}}`, "响应 ID 不匹配"},
		{"error JSON-RPC", "http", "https://mcp.fixture.test/rpc", "application/json", `{"jsonrpc":"2.0","id":1,"error":{"code":-32601}}`, "拒绝了 initialize"},
	} {
		t.Run(row.name, func(t *testing.T) {
			site := newFollowupSite(t, llm.NewMock())
			raw, err := json.Marshal(map[string]any{"servers": []map[string]any{{
				"id": "remote", "transport": row.mode, "url": row.endpoint, "allowTools": []string{"echo"},
			}}})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(site.chat.sandbox.Home, "mcp.local.json"), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			site.chat.webResolver = webResolveFunc(func(_ context.Context, host string) ([]net.IPAddr, error) {
				switch host {
				case "unroutable.fixture.test":
					return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
				case "empty.fixture.test":
					return nil, nil
				default:
					return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
				}
			})
			sol30SetToolTransport(t, func(request *http.Request) (*http.Response, error) {
				if request.URL.Host != "mcp.fixture.test" || row.mode == "sse" && request.Method != "GET" {
					t.Fatalf("connection reached an unauthorized host or method: %s %s", request.Method, request.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {row.media}},
					Body: io.NopCloser(strings.NewReader(row.content))}, nil
			})
			mux := http.NewServeMux()
			site.chat.Register(mux)
			status := p9Request(t, mux, "POST", "/api/capabilities/mcp/remote/check", nil, 200)["server"].(map[string]any)
			if status["available"] != false || status["enabled"] != false || !strings.Contains(fmt.Sprint(status["reason"]), row.expected) {
				t.Fatalf("invalid transport received a healthy result: %v", status)
			}
			p9Request(t, mux, "PUT", "/api/capabilities/mcp/remote", map[string]any{"enabled": true}, 409)
		})
	}
}

func TestIntegrationP9StreamableHTTPSNegotiatesSessionAcrossActualApprovedToolFlow(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	t.Setenv("MCP_P9_TEST_KEY", "fixture-origin-only")
	config := `{"servers":[{"id":"stream","transport":"http","url":"https://mcp.fixture.test/rpc","allowTools":["echo"],"headerRefs":{"X-API-Key":"MCP_P9_TEST_KEY"}}]}`
	if err := os.WriteFile(filepath.Join(site.chat.sandbox.Home, "mcp.local.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	site.chat.webResolver = webResolveFunc(func(_ context.Context, _ string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	})
	calls := make([]string, 0, 10)
	sol30SetToolTransport(t, func(request *http.Request) (*http.Response, error) {
		var frame struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		if err := json.NewDecoder(request.Body).Decode(&frame); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, frame.Method)
		if request.URL.Host != "mcp.fixture.test" || request.Header.Get("X-API-Key") != "fixture-origin-only" {
			t.Fatal("wrong HTTPS MCP origin or missing provisioned secret reference")
		}
		if frame.Method != "initialize" && (request.Header.Get("Mcp-Session-Id") != "streamable-fixture-sid" ||
			request.Header.Get("Mcp-Protocol-Version") != "2025-11-25") {
			t.Fatal("missing session metadata after initialize")
		}
		response := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}}
		id := frame.ID
		switch frame.Method {
		case "initialize":
			response.Header.Set("Mcp-Session-Id", "streamable-fixture-sid")
			response.Body = io.NopCloser(strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"version":"1.3.0"}}}`, id)))
		case "notifications/initialized":
			response.StatusCode, response.Body = http.StatusAccepted, http.NoBody
		case "tools/list":
			response.Header.Set("Content-Type", "text/event-stream")
			packet := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":{"tools":[{"name":"echo","inputSchema":{"type":"object"}}]}}`, id)
			response.Body = io.NopCloser(strings.NewReader("id: start\ndata:\n\n" +
				"event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\",\"params\":{\"data\":\"catalog ready\"}}\n\n" +
				"event: message\ndata: " + packet + "\n\n"))
		case "tools/call":
			response.Header.Set("Content-Type", "text/event-stream")
			packet := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":{"structuredContent":{"verified":"streamable HTTPS"}}}`, id)
			response.Body = io.NopCloser(strings.NewReader("data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\",\"params\":{\"data\":\"tool running\"}}\n\n" +
				"data: " + packet + "\n\n"))
		default:
			t.Fatalf("unexpected JSON-RPC method %s", frame.Method)
		}
		return response, nil
	})
	mux := http.NewServeMux()
	site.chat.Register(mux)
	// Connecting the server and discovering its tools must not enable them
	// until the operator's setting can be persisted.
	p9Request(t, mux, "GET", "/api/capabilities/mcp", nil, 200)
	blockedSettings := filepath.Join(site.chat.sandbox.Home, "capabilities.local.json")
	if err := os.Mkdir(blockedSettings, 0o700); err != nil {
		t.Fatal(err)
	}
	p9Request(t, mux, "PUT", "/api/capabilities/mcp/stream", map[string]any{"enabled": true}, 500)
	p9Request(t, mux, "POST", "/api/capabilities/mcp.stream.echo/run", map[string]any{
		"sessionId": site.work, "arguments": map[string]any{},
	}, 404)
	if len(calls) != 3 || calls[2] != "tools/list" {
		t.Fatalf("failed settings write had effects beyond discovery: %v", calls)
	}
	if err := os.Remove(blockedSettings); err != nil {
		t.Fatal(err)
	}
	calls = calls[:0]
	enabled := p9Request(t, mux, "PUT", "/api/capabilities/mcp/stream", map[string]any{"enabled": true}, 200)["server"].(map[string]any)
	if enabled["toolCount"] != float64(1) {
		t.Fatalf("streamable HTTPS discovery failed: %v", enabled)
	}
	pending := p9Request(t, mux, "POST", "/api/capabilities/mcp.stream.echo/run", map[string]any{
		"sessionId": site.work, "arguments": map[string]any{},
	}, 202)
	verified := p9Request(t, mux, "POST", "/api/approvals/"+pending["approvalId"].(string), map[string]any{"decision": "allow_once"}, 200)
	if len(calls) != 6 || calls[5] != "tools/call" || !strings.Contains(fmt.Sprint(verified["result"]), "streamable HTTPS") ||
		strings.Contains(fmt.Sprint(verified["result"]), "tool running") {
		t.Fatalf("streamable HTTPS execution failed: %v, calls=%v", verified, calls)
	}
}
