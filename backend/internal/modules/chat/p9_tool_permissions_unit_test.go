package chat

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	coreaction "simo/internal/core/action"
	"simo/internal/platform/llm"
)

func TestUnitP9TypedCapabilityDistinguishesExplicitNullFromAnAbsentParameter(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{
		"check":{"type":"null"},
		"count":{"type":"integer"},
		"fraction":{"type":"number"},
		"verified":{"type":"boolean"},
		"section":{"type":"object"},
		"entries":{"type":"array"}
	},"required":["check"],"additionalProperties":false}`)
	node := capability{Kind: "mcp", Schema: schema}
	args := map[string]any{
		"check": nil, "count": float64(42), "fraction": 2.5, "verified": true,
		"section": map[string]any{"name": "fixture section"}, "entries": []any{"entry"},
	}
	if err := checkCapabilityArgs(node, args); err != nil {
		t.Fatalf("declared argument types were rejected: %v", err)
	}
	delete(args, "check")
	if err := checkCapabilityArgs(node, args); err == nil || !strings.Contains(err.Error(), "缺少能力参数 check") {
		t.Fatalf("missing required argument gave an unrelated outcome: %v", err)
	}
	args["check"] = "not null"
	if err := checkCapabilityArgs(node, args); err == nil || !strings.Contains(err.Error(), "check 类型不符") {
		t.Fatalf("non-null value passed a null parameter: %v", err)
	}
	args["check"] = nil
	for i := range 64 {
		args[fmt.Sprintf("extra-%d", i)] = i
	}
	if err := checkCapabilityArgs(node, args); err == nil || !strings.Contains(err.Error(), "参数过多") {
		t.Fatalf("argument count ceiling was ignored: %v", err)
	}
}

func TestUnitP9FileToolFailuresPreserveDiskDataAndReadOwnership(t *testing.T) {
	m := unitToolModule(t)
	const session = "main"
	filename := writeToolFixture(t, m.sandbox.Workspace, "drafts/note.txt", "reviewed")
	folder := filepath.Dir(filename)
	outside := writeToolFixture(t, m.sandbox.Home, "private/note.txt", "private text")
	missing := filepath.Join(folder, "not-created.txt")
	for _, denied := range []string{
		m.toolWrite(t.Context(), session, map[string]any{"file_path": outside, "content": "unexpected"}, sandboxWorkspaceWrite),
		m.toolEdit(t.Context(), session, map[string]any{"file_path": outside, "old_string": "private", "new_string": "unexpected"}, sandboxWorkspaceWrite),
		m.toolGrep(map[string]any{"path": outside, "pattern": "private"}, sandboxWorkspaceWrite),
	} {
		if !strings.Contains(denied, "path_denied") || strings.Contains(denied, "private text") {
			t.Fatalf("a workspace capability failed to enforce its configured root: %q", denied)
		}
	}
	if result := m.toolWrite(t.Context(), session, map[string]any{"file_path": folder, "content": "unexpected"}, sandboxWorkspaceWrite); !strings.Contains(result, "写入失败") || !strings.Contains(result, "write_failed") {
		t.Fatalf("directory write claimed success or returned an unrelated error: %q", result)
	}
	canonicalFolder, err := m.resolveToolPath(folder, sandboxWorkspaceWrite)
	if err != nil {
		t.Fatal(err)
	}
	m.reads.record(session, canonicalFolder)
	if result := m.toolEdit(t.Context(), session, map[string]any{"file_path": folder, "old_string": "x", "new_string": "y"}, sandboxWorkspaceWrite); !strings.Contains(result, "read_failed") {
		t.Fatalf("attempt to edit a directory returned an unrelated result: %q", result)
	}
	m.reads.record(session, missing)
	if stale, observed := m.reads.check(session, missing); stale || observed {
		t.Fatal("a failed read granted permission on a missing file")
	}
	if m.toolRead(t.Context(), session, map[string]any{"file_path": filename}, sandboxWorkspaceWrite) != "reviewed" {
		t.Fatal("ordinary read from the authorised workspace failed")
	}
	if stale, observed := m.reads.check("different-session", filename); stale || observed {
		t.Fatal("the read receipt was shared with a different session")
	}
	if result := m.toolGrep(map[string]any{"path": missing, "pattern": "reviewed"}, sandboxWorkspaceWrite); result != "（无匹配）" {
		t.Fatalf("unavailable folder returned invented search results: %q", result)
	}
	var absent *readGuard
	absent.record(session, filename)
	if stale, observed := absent.check(session, filename); stale || observed {
		t.Fatal("unconfigured workspace guard approved a read receipt")
	}
	if raw, err := os.ReadFile(outside); err != nil || string(raw) != "private text" {
		t.Fatalf("refused file operations changed the protected sibling: %q (%v)", raw, err)
	}
}

func TestUnitP9ToolCatalogEnforcesActionPermissionsAcrossBothModelEntryPoints(t *testing.T) {
	m := unitToolModule(t)
	m.capabilities = newCapabilityStore(m.sandbox.Home, m.sandbox.Workspace)
	authorize := func(session, action string, generic bool) toolAuthorization {
		if generic {
			return m.authorizeTool(session, "actions_invoke", map[string]any{"name": action})
		}
		return m.authorizeTool(session, coreaction.ToolName(action), nil)
	}
	for _, generic := range []bool{true, false} {
		for _, action := range []string{"permission.set", "permission.approve", "permission.deny"} {
			auth := authorize("main", action, generic)
			if auth.allowed || auth.code != "human_decision_required" {
				t.Fatalf("model entry generic=%t can mutate human permissions: %s %+v", generic, action, auth)
			}
		}
		auth := authorize("main", "workflow.start", generic)
		if !auth.allowed || !auth.needsApproval || auth.risk != "R3" {
			t.Fatalf("model entry generic=%t skipped the workflow approval: %+v", generic, auth)
		}
	}
	m.perms.set("restricted", permissionSettings{Sandbox: sandboxWorkspaceWrite, Approval: approvalNever})
	for _, generic := range []bool{true, false} {
		if auth := authorize("restricted", "workflow.start", generic); auth.allowed || auth.code != "denied" {
			t.Fatalf("model entry generic=%t bypassed the session's never policy: %+v", generic, auth)
		}
	}
	m.capabilities.mu.Lock()
	if err := m.capabilities.saveEnabledLocked("workflow.start", false); err != nil {
		m.capabilities.mu.Unlock()
		t.Fatal(err)
	}
	m.capabilities.reloadLocalLocked()
	m.capabilities.mu.Unlock()
	for _, generic := range []bool{true, false} {
		if auth := authorize("main", "workflow.start", generic); auth.allowed || auth.code != "capability_disabled" {
			t.Fatalf("model entry generic=%t bypassed the disabled capability: %+v", generic, auth)
		}
	}
	if result := m.executeTool(t.Context(), "main", llm.ToolCall{Function: llm.FunctionCall{
		Name: "capability_invoke", Arguments: `{"id":"permission.set","arguments":{}}`,
	}}); !strings.Contains(result, "bad_arguments") {
		t.Fatalf("the registered capability path accepted a permissions action: %q", result)
	}
	if result := m.executeTool(t.Context(), "main", llm.ToolCall{Function: llm.FunctionCall{
		Name: "capability_invoke", Arguments: `{"id":"cli_missing","arguments":{}}`,
	}}); !strings.Contains(result, "capability_disabled") {
		t.Fatalf("an undeclared CLI command was treated as a valid capability: %q", result)
	}
}

func TestUnitP9ToolAuditHidesStructuredSecretsAndKeepsValidPaths(t *testing.T) {
	input := `{"ok":true,"result":{"authorization":"Bearer fixture-token","entries":[{"apiKey":"fixture-key","report":"reviewed"}]}}`
	result := auditToolResult(input)
	var parsed map[string]any
	if err := json.Unmarshal([]byte(result), &parsed); err != nil || strings.Contains(result, "fixture-") || !strings.Contains(result, "reviewed") {
		t.Fatalf("redacted JSON lost its output or exposed credentials: %q (%v)", result, err)
	}
	for _, tc := range []struct{ raw, safe string }{
		{"https://ledger.example.test/customer-secret/filename?token=fixture", "https://ledger.example.test"},
		{"https://ledger.example.test/" + strings.Repeat("x", 130), "https://ledger.example.test"},
		{"file:///local/fixture", ""},
		{"https://someone:password@ledger.example.test/report?token=fixture#fragment", "https://ledger.example.test/report"},
	} {
		if got := auditWebURL(tc.raw); got != tc.safe {
			t.Fatalf("wrong URL projection for %q: %q", tc.raw, got)
		}
	}
	for _, tc := range []struct {
		pattern, name string
		want          bool
	}{
		{"ledger/*.csv", "ledger/totals.csv", true},
		{"ledger/*.csv", "ledger/archive/totals.csv", false},
		{"ledger/**/*.csv", "ledger/archive/totals.csv", true},
		{"ledger/**/*.csv", "office/archive/totals.csv", false},
		{"ledger/**/*.xlsx", "ledger/archive/totals.csv", false},
	} {
		if globMatch(tc.pattern, filepath.FromSlash(tc.name)) != tc.want {
			t.Fatalf("workspace pattern %q matched wrong depth or root for %s", tc.pattern, tc.name)
		}
	}
}
