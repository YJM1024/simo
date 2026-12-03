package chat

import (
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
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationP9RegisteredCLIReportsMissingExecutableFailureAndBoundedOutput(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	localBinary := filepath.Join(t.TempDir(), "inspection-cli")
	if runtime.GOOS == "windows" {
		localBinary += ".exe"
	}
	source, err := os.Open(executable)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	copyFile, err := os.OpenFile(localBinary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(copyFile, source)
	closeErr := copyFile.Close()
	if copyErr != nil || closeErr != nil {
		t.Fatalf("could not provision the native CLI fixture: %v (%v)", copyErr, closeErr)
	}
	entry := localCLI{
		ID: "console_check", Name: "Inspect installed console", Command: localBinary,
		Args:       []string{"-test.run=^TestIntegrationP9NativeCLIConsoleFixture$", "--", "{mode}"},
		Parameters: map[string]cliParameter{"mode": {Type: "text", Enum: []string{"ready", "fail", "large"}}},
		Scope:      "session", ScopeID: site.work,
	}
	raw, err := json.Marshal(map[string]any{"tools": []localCLI{entry}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site.chat.sandbox.Home, "cli.local.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	const base = "/api/capabilities"
	const node = base + "/cli_local_console_check"
	mux := http.NewServeMux()
	site.chat.Register(mux)
	p9Request(t, mux, "POST", base+"/refresh", nil, 200)
	p9Request(t, mux, "PUT", node, map[string]bool{"enabled": true}, 200)
	p9Request(t, mux, "POST", "/api/permissions", map[string]any{
		"sessionId": site.work, "sandbox": "danger-full-access", "confirm": true,
	}, 200)
	pending := func(mode string) string {
		t.Helper()
		result := p9Request(t, mux, "POST", node+"/run", map[string]any{
			"sessionId": site.work, "arguments": map[string]string{"mode": mode},
		}, 202)
		return "/api/approvals/" + result["approvalId"].(string)
	}
	approve := func(route string) string {
		t.Helper()
		return fmt.Sprint(p9Request(t, mux, "POST", route, map[string]string{"decision": "allow_once"}, 200)["result"])
	}
	reserved := pending("ready")
	parked := localBinary + ".parked"
	if err := os.Rename(localBinary, parked); err != nil {
		t.Fatal(err)
	}
	if result := approve(reserved); !strings.Contains(result, "cli_unavailable") || strings.Contains(result, "console-ready") {
		t.Fatalf("approval substituted a missing native executable: %q", result)
	}
	if err := os.Rename(parked, localBinary); err != nil {
		t.Fatal(err)
	}
	if result := approve(pending("ready")); !strings.HasPrefix(result, "console-ready") {
		t.Fatalf("new approval could not use the restored local executable: %q", result)
	}
	if result := approve(pending("fail")); !strings.Contains(result, "cli_failed") ||
		!strings.Contains(result, "exit code: 7") || !strings.Contains(result, "console reported failure") {
		t.Fatalf("native failure receipt lost its exit status or output: %q", result)
	}
	if result := approve(pending("large")); len(result) > maxToolOutputBytes || !strings.Contains(result, "输出达到大小上限") {
		t.Fatalf("oversized native output did not return a visible bounded receipt: %d bytes", len(result))
	}
}

func TestIntegrationP9NativeCLIConsoleFixture(t *testing.T) {
	if len(os.Args) != 4 || os.Args[2] != "--" {
		return
	}
	switch os.Args[3] {
	case "ready":
		fmt.Print("console-ready")
		os.Exit(0)
	case "fail":
		fmt.Fprint(os.Stderr, "console reported failure")
		os.Exit(7)
	case "large":
		fmt.Print(strings.Repeat("approved fixture output\n", maxToolOutputBytes/4))
		os.Exit(0)
	default:
		t.Fatalf("fixture got undeclared mode %q", os.Args[3])
	}
}

func TestIntegrationP9CapabilityRetainsTheOriginalApprovalDuringStoreInterruption(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	site.chat.mockMode = true
	mux := http.NewServeMux()
	site.chat.Register(mux)
	const operation = "/api/capabilities/web_fetch/run"
	request := map[string]any{"sessionId": site.work, "arguments": map[string]any{"url": "https://example.test/public-reference"}}
	pending := p9Request(t, mux, "POST", operation, request, 202)
	id, ok := pending["approvalId"].(string)
	if !ok || id == "" {
		t.Fatalf("capability did not request approval: %v", pending)
	}
	changeTable := func(query string) {
		t.Helper()
		if err := site.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), query)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	changeTable(`ALTER TABLE approvals RENAME TO unavailable_approvals`)
	failure := p9Request(t, mux, "POST", operation, request, 503)
	if !strings.Contains(fmt.Sprint(failure["error"]), "无法读取审批记录") || failure["approvalId"] != nil || failure["result"] != nil {
		t.Fatalf("an unavailable approval store was treated as an empty or executed request: %v", failure)
	}
	changeTable(`ALTER TABLE unavailable_approvals RENAME TO approvals`)
	restored := p9Request(t, mux, "POST", operation, request, 202)
	if restored["approvalId"] != id {
		t.Fatalf("retry created a duplicate approval instead of using %s: %v", id, restored)
	}
	var pendingCount int
	if err := site.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM approvals WHERE session_id=? AND tool='web_fetch'`, site.work).
		Scan(&pendingCount); err != nil || pendingCount != 1 {
		t.Fatalf("recovered storage contains an invalid number of approvals: %d (%v)", pendingCount, err)
	}
	receipt := p9Request(t, mux, "POST", "/api/approvals/"+id, map[string]string{"decision": "allow_once"}, 200)
	if result := fmt.Sprint(receipt["result"]); !strings.Contains(result, `"ok":true`) ||
		!strings.Contains(result, "mock fixture page") || !strings.Contains(result, "public-reference") {
		t.Fatalf("approved request did not run the retained fetch: %v", receipt)
	}
	p9Request(t, mux, "POST", "/api/approvals/"+id, map[string]string{"decision": "allow_once"}, 409)
	var asked int
	if err := site.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.tool')='web_fetch'
		AND json_extract(payload,'$.decision')='ask' AND json_extract(payload,'$.sessionId')=?`,
		eventlog.TypeToolCall, site.work).Scan(&asked); err != nil || asked != 1 {
		t.Fatalf("temporary failure added an invented or duplicate approval audit: %d (%v)", asked, err)
	}
}

func TestIntegrationP9ModelDiscoversScopedDocumentationAndReassemblesBoundedDetailPages(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	mux := http.NewServeMux()
	site.chat.Register(mux)
	const base = "/api/capabilities"
	const id = "skill.monthly-review"
	procedure := strings.Repeat("核对本月分类账。再次核查已确认的事项。\n", 12)
	p9InstallSkill(t, site.chat.sandbox.Home, "monthly-review", "---\nname: Monthly review\ndescription: Check the submitted ledger\nversion: 1.3.2\n"+
		"scope: session\nscopeId: "+site.work+"\npermissions: [workspace-read]\n---\n"+procedure)
	p9Request(t, mux, "POST", base+"/refresh", nil, 200)
	p9Request(t, mux, "PUT", base+"/"+id, map[string]bool{"enabled": true}, 200)
	model := func(session, tool string, arguments map[string]any) string {
		t.Helper()
		raw, err := json.Marshal(arguments)
		if err != nil {
			t.Fatal(err)
		}
		return site.chat.executeTool(t.Context(), session, llm.ToolCall{Function: llm.FunctionCall{Name: tool, Arguments: string(raw)}})
	}
	var roots struct{ Nodes [][]string }
	raw := model(site.work, "catalog_list", nil)
	if err := json.Unmarshal([]byte(raw), &roots); err != nil || len(roots.Nodes) == 0 {
		t.Fatalf("model did not receive L1 catalog categories: %s (%v)", raw, err)
	}
	for _, subject := range []struct{ parent, child string }{{"external", "external.mcp"}, {"workspace", "workspace.skills"}} {
		raw := model(site.work, "catalog_list", map[string]any{"parentId": subject.parent})
		if !strings.Contains(raw, subject.child) {
			t.Fatalf("model could not traverse %s to %s: %s", subject.parent, subject.child, raw)
		}
	}
	if raw := model(site.work, "catalog_search", map[string]any{"query": "submitted ledger"}); !strings.Contains(raw, id) || strings.Contains(raw, "本月分类账") {
		t.Fatalf("model search omitted the description match or included private contents: %s", raw)
	}
	if raw := model("main", "catalog_search", map[string]any{"query": "submitted ledger"}); strings.Contains(raw, id) {
		t.Fatalf("cross-session search exposed a private entry: %s", raw)
	}
	expected := model(site.work, "catalog_load", map[string]any{"id": id, "version": "1.3.2"})
	if !strings.Contains(expected, "本月分类账") || !strings.Contains(expected, "workspace-read") {
		t.Fatalf("model could not read the full activated documentation: %s", expected)
	}
	metadata := model(site.work, "catalog_load", map[string]any{"id": id, "include": []string{"permissions"}})
	if !strings.Contains(metadata, "workspace-read") || strings.Contains(metadata, "本月分类账") {
		t.Fatalf("metadata-only load included unrequested content or omitted requested permissions: %s", metadata)
	}
	content := model(site.work, "catalog_load", map[string]any{"id": id, "include": []string{"content"}})
	if !strings.Contains(content, "本月分类账") || strings.Contains(content, "workspace-read") || strings.Contains(content, `"permissions"`) {
		t.Fatalf("content-only load returned unrelated permissions: %s", content)
	}
	if listing := model(site.work, "catalog_list", map[string]any{"budget": 1}); !strings.Contains(listing, "catalog_budget_exceeded") {
		t.Fatalf("root taxonomy exceeded an explicit model budget: %s", listing)
	}
	const budget = 300
	offset := 0
	assembled := strings.Builder{}
	for page := 0; page < 30; page++ {
		raw := model(site.work, "catalog_load", map[string]any{"id": id, "budget": budget, "offset": offset})
		var segment struct {
			TextPart   string
			NextOffset int
			TotalBytes int
			Truncated  bool
		}
		if err := json.Unmarshal([]byte(raw), &segment); err != nil || len(raw) > budget || !utf8.ValidString(segment.TextPart) ||
			segment.NextOffset <= offset || segment.TotalBytes != len(expected) {
			t.Fatalf("invalid UTF-8 detail page at offset %d: %s (%v)", offset, raw, err)
		}
		assembled.WriteString(segment.TextPart)
		offset = segment.NextOffset
		if !segment.Truncated {
			break
		}
	}
	if assembled.String() != expected {
		t.Fatal("bounded pages changed the contents of the complete capability document")
	}
	unicodeOffset := strings.Index(expected, "核") + 1
	if raw := model(site.work, "catalog_load", map[string]any{"id": id, "offset": unicodeOffset}); !strings.Contains(raw, "bad_arguments") {
		t.Fatalf("an offset inside a UTF-8 character was accepted: %q", raw)
	}
	if raw := model(site.work, "catalog_load", map[string]any{"id": id, "budget": 1}); !strings.Contains(raw, "catalog_budget_exceeded") {
		t.Fatalf("a one-byte budget yielded an unbounded result: %q", raw)
	}
	if raw := model(site.work, "catalog_load", map[string]any{"id": id, "offset": unicodeOffset - 1, "budget": 145}); !strings.Contains(raw, "catalog_budget_exceeded") {
		t.Fatalf("a page unable to fit the next complete UTF-8 rune returned %q", raw)
	}
	page := p9Request(t, mux, "GET", base+"?limit=1", nil, 200)
	cursor, _ := page["nextCursor"].(string)
	if cursor == "" {
		t.Fatalf("operator could not retain a resume position before catalog change: %v", page)
	}
	p9Request(t, mux, "PUT", base+"/"+id, map[string]bool{"enabled": false}, 200)
	if raw := model(site.work, "catalog_list", map[string]any{"cursor": cursor}); !strings.Contains(raw, "目录已变化") || !strings.Contains(raw, "catalog_failed") {
		t.Fatalf("stale model cursor did not report directory refresh required: %q", raw)
	}
	if raw := model(site.work, "catalog_load", map[string]any{"id": id}); !strings.Contains(raw, "catalog_not_found") {
		t.Fatalf("disabled capability remained model-visible: %q", raw)
	}
}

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

func TestIntegrationP9MCPStartupRestoresEnabledInventoryAndReportsMissingCredential(t *testing.T) {
	t.Setenv("MCP_ALLOWED_FIXTURE_MODE", "echo")
	t.Setenv("SENSITIVE_MCP_FIXTURE", "must-not-be-inherited")
	const missing = "MCP_UNAVAILABLE_FIXTURE_MODE"
	if _, exists := os.LookupEnv(missing); exists {
		t.Setenv(missing, "")
		if err := os.Unsetenv(missing); err != nil {
			t.Fatal(err)
		}
	}
	site := newFollowupSite(t, llm.NewMock())
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	local := func(id, reference string) mcpServerConfig {
		return mcpServerConfig{ID: id, Name: id, Transport: "stdio", Command: executable,
			Args: []string{"-test.run=^TestIntegrationP9MCPWireFixture$"}, AllowTools: []string{"echo"},
			EnvRefs: map[string]string{"MCP_FIXTURE_MODE": reference}}
	}
	writeConfig := func(name string, content any) {
		t.Helper()
		raw, err := json.Marshal(content)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(site.chat.sandbox.Home, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig("mcp.local.json", map[string]any{"servers": []mcpServerConfig{
		local("ready", "MCP_ALLOWED_FIXTURE_MODE"), local("missing", missing), local("disabled", "MCP_ALLOWED_FIXTURE_MODE"),
	}})
	writeConfig("capabilities.local.json", map[string]bool{"mcp-server.ready": true, "mcp-server.missing": true})
	if err := site.chat.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := site.chat.Stop(ctx); err != nil {
			t.Error(err)
		}
	})
	mux := http.NewServeMux()
	site.chat.Register(mux)
	const base = "/api/capabilities"
	deadline := time.NewTimer(20 * time.Second)
	defer deadline.Stop()
	next := time.NewTicker(20 * time.Millisecond)
	defer next.Stop()
	for {
		ordered := p9Request(t, mux, "GET", base+"/mcp", nil, 200)["servers"].([]any)
		if len(ordered) != 3 {
			t.Fatalf("startup lost configured MCP records: %v", ordered)
		}
		disabled := ordered[0].(map[string]any)
		unavailable := ordered[1].(map[string]any)
		available := ordered[2].(map[string]any)
		if disabled["id"] != "disabled" || unavailable["id"] != "missing" || available["id"] != "ready" ||
			disabled["enabled"] != false || disabled["lastCheckedAt"] != nil {
			t.Fatalf("startup reordered or probed disabled items: %v", ordered)
		}
		if available["available"] == true && unavailable["lastCheckedAt"] != nil {
			if unavailable["available"] != false || unavailable["enabled"] != true ||
				!strings.Contains(fmt.Sprint(unavailable["reason"]), "凭据不可用") || available["toolCount"] != float64(1) {
				t.Fatalf("startup policy did not isolate the missing credential: %v", ordered)
			}
			break
		}
		select {
		case <-deadline.C:
			t.Fatalf("startup did not establish MCP health: %v", ordered)
		case <-next.C:
		}
	}
	p9Request(t, mux, "GET", base+"/mcp.ready.echo", nil, 200)
	p9Request(t, mux, "GET", base+"/mcp.missing.echo", nil, 404)
	p9Request(t, mux, "GET", base+"/mcp.disabled.echo", nil, 404)
}
