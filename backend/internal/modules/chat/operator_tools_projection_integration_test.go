package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationOperatorToolsPersistFailedNetworkOutcomeAndSuccessfulNewRequest(t *testing.T) {
	m, mux := generationSite(t)
	m.mockMode = false
	m.webResolver = webResolveFunc(func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	})
	const private = "temporary-query-value"
	const target = "https://public.fixture.test/reference?ref=" + private
	var requests int
	sol30SetToolTransport(t, func(r *http.Request) (*http.Response, error) {
		requests++
		if r.URL.String() != target {
			return nil, fmt.Errorf("unexpected target")
		}
		if requests == 1 {
			return nil, context.DeadlineExceeded
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/plain"}}, Body: io.NopCloser(strings.NewReader("Reference restored"))}, nil
	})
	owner := i95ChatSession(t, mux, "main", "Reference inventory")
	run := func() string {
		t.Helper()
		created := p9Request(t, mux, "POST", "/api/capabilities/web_fetch/run", map[string]any{"sessionId": owner, "arguments": map[string]string{"url": target}}, 202)
		return stringArg(created, "approvalId")
	}
	grant := func(id string, want int) string {
		t.Helper()
		return stringArg(p9Request(t, mux, "POST", "/api/approvals/"+id+"?sessionId="+owner, map[string]string{"decision": "allow_once"}, want), "result")
	}
	report := func(id string) string {
		t.Helper()
		var message string
		if err := m.store.QueryRow(t.Context(), "SELECT text FROM messages WHERE session_id=? AND approval_id=?", owner, id).Scan(&message); err != nil {
			t.Fatal(err)
		}
		assertDeliveryCount(t, m, `SELECT count(*) FROM events WHERE type='message.created' AND json_extract(payload,'$.approvalId')=? AND json_extract(payload,'$.text')=?`, 1, id, message)
		return message
	}
	first := run()
	if first == "" || requests != 0 {
		t.Fatal(first, requests)
	}
	p9Request(t, mux, "POST", "/api/approvals/"+first+"?sessionId="+owner, map[string]string{"decision": "pending"}, 400)
	assertDeliveryCount(t, m, "SELECT count(*) FROM approvals WHERE id=? AND status='pending'", 1, first)
	if requests != 0 {
		t.Fatal("unapproved network call")
	}
	failure := grant(first, 200)
	if !strings.Contains(failure, "network_error") || strings.Contains(failure, private) || !strings.Contains(failure, "超时") {
		t.Fatalf("tool timeout disclosure or missing failure state: %s", failure)
	}
	notice := report(first)
	if !strings.Contains(notice, "审批已通过，但工具执行失败") || !strings.Contains(notice, failure) || strings.Contains(notice, private) {
		t.Fatal(notice)
	}
	assertDeliveryCount(t, m, `SELECT count(*) FROM approvals WHERE id=? AND status='approved' AND decision='allow_once' AND dispatch_state='done' AND result=?`, 1, first, failure)
	grant(first, 409)
	second := run()
	if first == second || requests != 1 {
		t.Fatalf("duplicate request dispatched without a new decision: %s → %s (#%d)", first, second, requests)
	}
	success := grant(second, 200)
	if value := sol30ToolResult(t, success); value["ok"] != true || value["status"] != float64(200) || value["text"] != "Reference restored" || requests != 2 {
		t.Fatal(success, requests)
	}
	if !strings.Contains(report(second), "Reference restored") || report(first) != notice {
		t.Fatal("retry replaced the failed result")
	}
}

func TestIntegrationOperatorToolsKeepAvailabilityConsistentThroughAStorageFailure(t *testing.T) {
	m, mux := generationSite(t)
	const url = "/api/capabilities/read"
	enabled := func(want bool) {
		t.Helper()
		result := p9Request(t, mux, "GET", url, nil, 200)
		if item := sol30Object(t, result["capability"]); item["enabled"] != want {
			t.Fatal(item)
		}
	}
	enabled(true)
	settings := filepath.Join(m.sandbox.Home, "capabilities.local.json")
	if err := os.Mkdir(settings, 0700); err != nil {
		t.Fatal(err)
	}
	off := map[string]bool{"enabled": false}
	failed := p9Request(t, mux, "PUT", url, off, 500)
	if failed["ok"] != false || strings.Contains(sol30JSON(t, failed), m.sandbox.Home) {
		t.Fatal(failed)
	}
	enabled(true)
	assertDeliveryCount(t, m, `SELECT count(*) FROM events WHERE type=? AND json_extract(payload,'$.action')='capability.read'`, 0, eventlog.TypeCapabilityChanged)
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	p9Request(t, mux, "PUT", url, off, 200)
	p9Request(t, mux, "POST", "/api/capabilities/refresh", nil, 200)
	enabled(false)
	args := map[string]any{"sessionId": "main", "arguments": map[string]string{"file_path": "summary.txt"}}
	p9Request(t, mux, "POST", url+"/run", args, 404)
	p9Request(t, mux, "PUT", url, map[string]bool{"enabled": true}, 200)
	enabled(true)
	if err := os.WriteFile(filepath.Join(m.sandbox.Workspace, "summary.txt"), []byte("Approved read"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := p9Request(t, mux, "POST", url+"/run", args, 200); got["result"] != "Approved read" {
		t.Fatal(got)
	}
	assertDeliveryCount(t, m, `SELECT count(*) FROM events WHERE type=? AND json_extract(payload,'$.action')='capability.read'`, 2, eventlog.TypeCapabilityChanged)
}

func TestIntegrationOperatorToolsLegacyDirectoryUsesCurrentWorkspaceAndPreservesFilters(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Directory report")
	m.taskSvc = nil
	base := filepath.Join(m.sandbox.Workspace, "minutes")
	if err := os.Mkdir(base, 0700); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"review.md", "ledger.csv"} {
		if err := os.WriteFile(filepath.Join(base, n), []byte("Minutes"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(m.sandbox.Workspace, "sibling.txt"), []byte("separate"), 0600); err != nil {
		t.Fatal(err)
	}
	model := i95ToolTurnScripts([]llm.ToolCall{
		i95ToolScriptCall(t, "legacy", "list_dir", map[string]any{"path": "minutes"}),
		i95ToolScriptCall(t, "current", "glob", map[string]any{"path": "minutes", "pattern": "*"}),
		i95ToolScriptCall(t, "filtered", "list_dir", map[string]any{"path": "minutes", "pattern": "*.csv"}),
		i95ToolScriptCall(t, "empty", "list_dir", map[string]any{}),
		i95ToolScriptCall(t, "foreign", "list_dir", map[string]any{"path": t.TempDir()}),
	})
	m.provider = model
	got := i95ReadModelToolTurn(t, m, mux, model, owner, "Which meeting minutes are available?")
	if got["current"] != "minutes/ledger.csv\nminutes/review.md" || got["current"] != got["legacy"] || got["filtered"] != "minutes/ledger.csv" || !strings.Contains(got["empty"], "code=bad_arguments") || !strings.Contains(got["foreign"], "code=path_denied") {
		t.Fatal(got)
	}
}

func TestIntegrationOperatorToolsRespectScopeWhenRecoveringMalformedInput(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Calendar review")
	bad := map[string]any{"trigger": "every", "sessionId": owner, "prompt": "Review the release"}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/schedule.create", bad, 400), "INVALID_ACTION_ARGS")
	assertDeliveryCount(t, m, "SELECT count(*) FROM schedules WHERE session_id=?", 0, owner)
	bad["trigger"] = "every 1h"
	record := i95ChatObjectAction(t, mux, "schedule.create", bad)
	if record["sessionId"] != owner {
		t.Fatal(record)
	}
	bad["session"] = "main"
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/schedule.list", bad, 404), "NOT_FOUND")
	payload := fiveCall(t, m, owner, "actions_invoke", map[string]any{"name": "schedule.list", "args": map[string]any{}})
	var rows []Schedule
	if err := json.Unmarshal([]byte(payload), &rows); err != nil || len(rows) != 1 || rows[0].ID != record["id"] {
		t.Fatal(payload, err)
	}
}

func TestIntegrationOperatorToolsSearchDistinguishesCapacityFromProviderTimeout(t *testing.T) {
	m, mux := generationSite(t)
	m.mockMode = false
	owner := i95ChatSession(t, mux, "main", "Quarterly reports")
	// Seed a busy process without starting one thousand concurrent HTTP requests.
	started := time.Now().UnixMilli()
	for i := range 1024 {
		release, ok := m.webLimits.begin(fmt.Sprintf("other-%d", i), started)
		if !ok {
			t.Fatal(i)
		}
		release()
	}
	var hosts []string
	const query = "temporary-search-text"
	sol30SetToolTransport(t, func(r *http.Request) (*http.Response, error) {
		hosts = append(hosts, r.URL.Hostname())
		if r.URL.Query().Get("q") != query {
			t.Error("provider did not receive the requested text")
		}
		return nil, context.DeadlineExceeded
	})
	search := func() (string, string) {
		t.Helper()
		out := p9Request(t, mux, "POST", "/api/capabilities/web_search/run", map[string]any{"sessionId": owner, "arguments": map[string]any{"query": query, "count": 1}}, 202)
		id := stringArg(out, "approvalId")
		approval := p9Request(t, mux, "POST", "/api/approvals/"+id+"?sessionId="+owner, map[string]string{"decision": "allow_once"}, 200)
		result := stringArg(approval, "result")
		assertDeliveryCount(t, m, `SELECT count(*) FROM approvals WHERE id=? AND status='approved' AND result=? AND dispatch_state='done'`, 1, id, result)
		assertDeliveryCount(t, m, `SELECT count(*) FROM messages WHERE approval_id=? AND instr(text,?)>0 AND instr(text,?)=0`, 1, id, result, query)
		return id, result
	}
	limited, first := search()
	if !strings.Contains(first, "code=rate_limited") || len(hosts) != 0 {
		t.Fatal(first, hosts)
	}
	// Simulate expiry of one old window, then retry with a new operator decision.
	m.webLimits.windows["other-0"] = webWindow{started: started - time.Minute.Milliseconds(), count: 1}
	retried, second := search()
	if limited == retried || !strings.Contains(second, "code=network_error") || !strings.Contains(second, "请求超时") || strings.Contains(second, query) || len(hosts) != 2 || !strings.Contains(hosts[0], "duckduckgo") || !strings.Contains(hosts[1], "bing") {
		t.Fatal(limited, retried, second, hosts)
	}
	if m.webLimits.active != 0 {
		t.Fatal("request capacity not released")
	}
}
