package chat

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	coreaction "simo/internal/core/action"
	"simo/internal/platform/llm"
)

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
