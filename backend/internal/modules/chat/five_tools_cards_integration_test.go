package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func fiveCall(t *testing.T, m *Module, session, name string, args any) string {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return m.executeTool(t.Context(), session, llm.ToolCall{Function: llm.FunctionCall{Name: name, Arguments: string(raw)}})
}

func fiveHTTP(t *testing.T, mux *http.ServeMux, method, path string, data any, want int) map[string]any {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.RemoteAddr = "127.0.0.1:9453"
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("%s %s=%d want %d: %s", method, path, w.Code, want, w.Body.String())
	}
	var result map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func fiveSendCard(t *testing.T, m *Module, schema map[string]any, extra map[string]any) (string, string) {
	t.Helper()
	args := map[string]any{"fallbackText": "报价原件", "schema": schema}
	for k, v := range extra {
		args[k] = v
	}
	raw := fiveCall(t, m, "main", "actions_invoke", map[string]any{"name": "chat.send_card", "args": args})
	var r struct{ CardID, MessageID string }
	if err := json.Unmarshal([]byte(raw), &r); err != nil || r.CardID == "" || r.MessageID == "" {
		t.Fatalf("card not created: %s", raw)
	}
	return r.CardID, r.MessageID
}

func TestIntegrationFiveCardsProgressVersionsActionsAndDurability(t *testing.T) {
	m, mux := generationSite(t)
	id, msg := fiveSendCard(t, m, fiveCardSchema("session.get"), nil)
	base := "/api/cards/" + id
	card := func(wantStatus string, wantVersion float64) {
		t.Helper()
		r := fiveHTTP(t, mux, "GET", base, nil, 200)
		c := r["card"].(map[string]any)
		if r["version"] != wantVersion || c["status"] != wantStatus || c["messageId"] != msg || c["sessionId"] != "main" {
			t.Fatal(r)
		}
	}
	card("active", 1)
	thread := fiveHTTP(t, mux, "GET", "/api/sessions/main/messages?scope=all", nil, 200)
	items := thread["messages"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["cards"].([]any)[0].(map[string]any)["id"] != id {
		t.Fatal(thread)
	}
	updated := fiveCardSchema("session.get")
	updated["title"] = "复核后的报价"
	patched := fiveHTTP(t, mux, "PATCH", base, map[string]any{"baseVersion": 1, "schema": updated, "fallbackText": "已核对", "reason": "调整金额"}, 200)
	if patched["card"].(map[string]any)["title"] != "复核后的报价" {
		t.Fatalf("PATCH returned old title: %+v", patched)
	}
	card("active", 2)
	conflict := fiveHTTP(t, mux, "PATCH", base, map[string]any{"baseVersion": 1, "fallbackText": "旧快照"}, 409)
	if conflict["error"].(map[string]any)["code"] != "CARD_BASE_CONFLICT" {
		t.Fatal(conflict)
	}
	versions := fiveHTTP(t, mux, "GET", base+"/versions", nil, 200)["versions"].([]any)
	if len(versions) != 2 || versions[0].(map[string]any)["reason"] != "调整金额" || versions[1].(map[string]any)["fallbackText"] != "报价原件" {
		t.Fatal(versions)
	}
	actionPath := base + "/actions/inspect"
	first := fiveHTTP(t, mux, "POST", actionPath, map[string]any{"payload": map[string]any{"id": "main"}}, 200)
	if first["route"] != "action" || first["result"].(map[string]any)["id"] != "main" {
		t.Fatal(first)
	}
	card("submitted", 2)
	second := fiveHTTP(t, mux, "POST", actionPath, map[string]any{"args": map[string]any{"id": "main"}}, 200)
	if second["idempotent"] != true || !reflect.DeepEqual(first["result"], second["result"]) {
		t.Fatal(second)
	}
	fiveHTTP(t, mux, "POST", actionPath, map[string]any{"payload": map[string]any{"id": "other"}}, 409)
	var receiptStatus string
	if err := m.store.QueryRow(t.Context(), "SELECT status FROM card_action_receipts WHERE card_id=? AND action_id='inspect'", id).Scan(&receiptStatus); err != nil || receiptStatus != "done" {
		t.Fatalf("action receipt %s err %v", receiptStatus, err)
	}
	events, err := m.events.Replay(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, e := range events {
		counts[e.Type]++
	}
	if counts[eventlog.TypeCardAction] != 1 || counts[eventlog.TypeCardUpdated] < 2 || counts[eventlog.TypeMessageCreated] != 1 {
		t.Fatalf("wrong audit occurrences: %v", counts)
	}
}

func TestIntegrationFiveCardsErrorsReplaysAndExpiry(t *testing.T) {
	m, mux := generationSite(t)
	fiveHTTP(t, mux, "GET", "/api/cards/missing", nil, 404)
	expired, _ := fiveSendCard(t, m, fiveCardSchema("session.get"), map[string]any{"expiresAt": 1})
	base := "/api/cards/" + expired
	if r := fiveHTTP(t, mux, "GET", base, nil, 200); r["status"] != "expired" {
		t.Fatal(r)
	}
	fiveHTTP(t, mux, "PATCH", base, map[string]any{"status": "active"}, 409)
	fiveHTTP(t, mux, "POST", base+"/actions/inspect", nil, 409)
	disabled, _ := fiveSendCard(t, m, fiveCardSchema(""), nil)
	base = "/api/cards/" + disabled
	for _, tc := range []struct {
		body map[string]any
		code string
	}{
		{map[string]any{"status": "completed"}, "CARD_STATUS_INVALID"},
		{map[string]any{"card": map[string]any{}}, "CARD_SCHEMA_INVALID"},
		{map[string]any{"fallbackText": strings.Repeat("字", 4001)}, "CARD_LIMIT_EXCEEDED"},
	} {
		r := fiveHTTP(t, mux, "PATCH", base, tc.body, 400)
		if r["error"].(map[string]any)["code"] != tc.code {
			t.Fatal(r)
		}
	}
	badAction := fiveHTTP(t, mux, "POST", base+"/actions/missing", nil, 400)
	repeated := fiveHTTP(t, mux, "POST", base+"/actions/missing", nil, 400)
	if repeated["idempotent"] != true || !reflect.DeepEqual(repeated["error"], badAction["error"]) {
		t.Fatal(repeated)
	}
	fiveHTTP(t, mux, "PATCH", base, map[string]any{"status": "disabled"}, 200)
	fiveHTTP(t, mux, "POST", base+"/actions/new", nil, 409)
	if out := fiveCall(t, m, "main", "actions_invoke", map[string]any{"name": "chat.send_card", "args": map[string]any{"schema": fiveCardSchema("")}}); !strings.Contains(out, "fallbackText") {
		t.Fatalf("missing fallback: %s", out)
	}
}

func TestIntegrationFiveToolsApprovedWorkspaceAndAudit(t *testing.T) {
	m, mux := generationSite(t)
	rel := "报价/清单.md"
	path := filepath.Join(m.sandbox.Workspace, filepath.FromSlash(rel))
	approve := func(name string, data map[string]any) string {
		t.Helper()
		pending := fiveCall(t, m, "main", name, data)
		if !strings.Contains(pending, "PENDING_APPROVAL") {
			t.Fatalf("missing approval: %s", pending)
		}
		list, err := m.listApprovalsForSession(t.Context(), "main")
		if err != nil {
			t.Fatal(err)
		}
		var id string
		for _, a := range list {
			if a.Status == "pending" && strings.Contains(pending, a.ID) {
				id = a.ID
				break
			}
		}
		if id == "" {
			t.Fatalf("pending receipt missing: %s", pending)
		}
		res := fiveHTTP(t, mux, "POST", "/api/approvals/"+id+"?sessionId=main", map[string]string{"decision": "allow_once"}, 200)
		return res["result"].(string)
	}
	if r := approve("write_file", map[string]any{"path": rel, "content": "采购报价\n含税 100"}); !strings.Contains(r, "OK:") {
		t.Fatal(r)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "采购报价\n含税 100" {
		t.Fatalf("file %q err %v", data, err)
	}
	if r := fiveCall(t, m, "main", "read_file", map[string]any{"path": rel, "offset": 2, "limit": 1}); r != "含税 100" {
		t.Fatal(r)
	}
	if r := approve("edit", map[string]any{"file_path": rel, "old_string": "100", "new_string": "120"}); !strings.Contains(r, "OK:") {
		t.Fatal(r)
	}
	if r := fiveCall(t, m, "main", "grep", map[string]any{"include": "*.md", "pattern": "含税"}); !strings.Contains(r, rel+":2: 含税 120") {
		t.Fatal(r)
	}
	if r := fiveCall(t, m, "main", "glob", map[string]any{"pattern": "*.md", "path": "报价"}); r != rel {
		t.Fatal(r)
	}
	manifest := fiveHTTP(t, mux, "GET", "/api/sessions/main/files", nil, 200)
	if !strings.Contains(mustFiveJSON(t, manifest), "清单.md") {
		t.Fatalf("approved output not available from session files: %v", manifest)
	}
	unknown := fiveCall(t, m, "main", "not-registered", map[string]any{})
	if !strings.Contains(unknown, "unknown_tool") {
		t.Fatal(unknown)
	}
	broken := m.executeTool(t.Context(), "main", llm.ToolCall{Function: llm.FunctionCall{Name: "read", Arguments: "{"}})
	if !strings.Contains(broken, "bad_arguments") {
		t.Fatal(broken)
	}
	events, err := m.events.Replay(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, e := range events {
		if e.Type == eventlog.TypeToolCall {
			var a struct{ Tool, Decision string }
			if json.Unmarshal(e.Payload, &a) == nil {
				seen[a.Tool] = a.Decision
			}
		}
	}
	for tool, decision := range map[string]string{"read": "allow", "write": "ask", "edit": "ask", "glob": "allow", "grep": "allow", "not-registered": "deny"} {
		if seen[tool] != decision {
			t.Fatalf("audit for %s: %v", tool, seen)
		}
	}
}

func mustFiveJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestIntegrationFiveToolsPythonReport(t *testing.T) {
	m, _ := generationSite(t)
	if m.pythonExecutable() == "" {
		t.Skip("Python not installed")
	}
	result := m.runApprovedTool(t.Context(), "run_python", map[string]any{"code": "print(12 + 10)", "timeout_ms": 3000}, sandboxWorkspaceWrite, "main")
	if !strings.Contains(result, "22") || !strings.HasSuffix(result, "[exit code: 0]") {
		t.Fatal(result)
	}
	script := "report.py"
	if err := os.WriteFile(filepath.Join(m.sandbox.Workspace, script), []byte("import sys\nprint(sys.argv[1])\nprint('缺项',file=sys.stderr)\nsys.exit(2)\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r := m.runApprovedTool(t.Context(), "run_python", map[string]any{"path": script, "args": []any{"报价"}}, sandboxWorkspaceWrite, "main")
	if !strings.Contains(r, "报价") || !strings.Contains(r, "[stderr]") || !strings.Contains(r, "缺项") || !strings.HasSuffix(r, "[exit code: 2]") {
		t.Fatal(r)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if r := m.toolRunPython(cancelled, "main", map[string]any{"path": script}, sandboxWorkspaceWrite); !strings.Contains(r, "spawn_failed") {
		t.Fatal(r)
	}
	if _, err := exec.LookPath("pwsh"); err == nil {
		r := m.runApprovedTool(t.Context(), "pwsh", map[string]any{"command": "Write-Output (12 + 10)"}, sandboxWorkspaceWrite, "main")
		if !strings.Contains(r, "22") || !strings.Contains(r, "[exit code: 0]") {
			t.Fatal(r)
		}
	}
}

func TestIntegrationFiveCardsAgentTurnAndPendingWorkflow(t *testing.T) {
	m, mux := generationSite(t)
	m.provider = llm.NewMock()
	schema := fiveCardSchema("chat.send")
	act := schema["actions"].([]any)[0].(map[string]any)
	act["route"] = "agent"
	id, _ := fiveSendCard(t, m, schema, nil)
	path := "/api/cards/" + id + "/actions/inspect"
	answer := map[string]any{"payload": map[string]string{"choice": "含税报价"}}
	r := fiveHTTP(t, mux, "POST", path, answer, 202)
	replayed := fiveHTTP(t, mux, "POST", path, answer, 202)
	if r["route"] != "agent" || r["messageId"] == nil || replayed["messageId"] != r["messageId"] || replayed["idempotent"] != true {
		t.Fatalf("agent receipt %+v / %+v", r, replayed)
	}
	m.wg.Wait()
	var role, status string
	if err := m.store.QueryRow(t.Context(), "SELECT role,status FROM messages WHERE id=? AND session_id='main'", r["messageId"]).Scan(&role, &status); err != nil || role != "agent" || status != "done" {
		t.Fatalf("agent did not deliver: %q %q error %v", role, status, err)
	}
	workflow := fiveCardSchema("workflow.start")
	id, _ = fiveSendCard(t, m, workflow, nil)
	path = "/api/cards/" + id + "/actions/inspect"
	pending := fiveHTTP(t, mux, "POST", path, answer, 409)
	again := fiveHTTP(t, mux, "POST", path, answer, 409)
	if pending["approvalId"] == nil || again["approvalId"] != pending["approvalId"] || again["idempotent"] != true {
		t.Fatalf("approval idempotency %+v / %+v", pending, again)
	}
	var state string
	if err := m.store.QueryRow(t.Context(), "SELECT status FROM approvals WHERE id=? AND session_id='main'", pending["approvalId"]).Scan(&state); err != nil || state != "pending" {
		t.Fatal(state, err)
	}
}

func TestIntegrationFiveToolsSessionActionCatalogue(t *testing.T) {
	m, _ := generationSite(t)
	var list struct {
		Actions []struct{ Name, Risk string }
		Count   int
	}
	raw := fiveCall(t, m, "main", "actions_describe", map[string]any{"namespace": "session"})
	if err := json.Unmarshal([]byte(raw), &list); err != nil || list.Count < 2 || len(list.Actions) != list.Count {
		t.Fatalf("session action catalogue %s", raw)
	}
	for _, a := range list.Actions {
		if !strings.HasPrefix(a.Name, "session.") || a.Risk == "" {
			t.Fatalf("incorrect namespace: %+v", a)
		}
	}
	var spec map[string]any
	if err := json.Unmarshal([]byte(fiveCall(t, m, "main", "actions_describe", map[string]any{"name": "session.get"})), &spec); err != nil || spec["name"] != "session.get" {
		t.Fatal(spec, err)
	}
	for _, tool := range []string{"actions_invoke", "simo_session_get"} {
		args := map[string]any{"name": "session.get", "id": "main"}
		out := fiveCall(t, m, "main", tool, args)
		var got struct{ ID, Title string }
		if err := json.Unmarshal([]byte(out), &got); err != nil || got.ID != "main" || got.Title == "" {
			t.Fatalf("%s: %s", tool, out)
		}
	}
	for _, req := range []struct {
		tool string
		args map[string]any
		code string
	}{
		{"actions_describe", map[string]any{"name": "missing.action"}, "unknown_action"},
		{"actions_invoke", map[string]any{"name": "missing.action"}, "unknown_action"},
		{"actions_invoke", map[string]any{"name": "chat.correct"}, "edit_disabled"},
	} {
		if got := fiveCall(t, m, "main", req.tool, req.args); !strings.Contains(got, req.code) {
			t.Fatalf("%s(%v): %s", req.tool, req.args, got)
		}
	}
}
