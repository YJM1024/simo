package chat

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestUnitCatalogActionGlobalAvailabilityAndModelVisibility(t *testing.T) {
	f := unitLoop(t)
	catalog := newCapabilityStore(t.TempDir(), t.TempDir())
	catalog.initialize()
	f.m.capabilities = catalog
	catalog.addNode(capability{ID: "ui.theme.set", Name: "Theme", Kind: "ncp", Available: true, Enabled: false})
	for _, method := range []string{"GET", "POST"} {
		r := httptest.NewRequest(method, "/api/actions/ui.theme.set", strings.NewReader(`{"theme":"light"}`))
		w := httptest.NewRecorder()
		if method == "GET" {
			f.m.handleActionDescribe(w, r)
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"available":false`) || !strings.Contains(w.Body.String(), "已禁用") {
				t.Fatal(w.Code, w.Body)
			}
		} else {
			f.m.handleActionExecute(w, r)
			if w.Code != 403 || !strings.Contains(w.Body.String(), "capability_disabled") {
				t.Fatal(w.Code, w.Body)
			}
		}
	}
	if len(f.events.entries) != 0 {
		t.Fatal("disabled action executed")
	}
	for _, tc := range []struct{ tool, name, code string }{
		{"actions_describe", "ui.theme.set", "unknown_action"}, {"actions_invoke", "unknown", "unknown_action"},
		{"actions_invoke", "chat.correct", "edit_disabled"}, {"cli_missing", "", "capability_disabled"}, {"other_tool", "", "unknown_tool"},
	} {
		if out := f.m.runTool(t.Context(), "main", tc.tool, map[string]any{"name": tc.name}, sandboxReadOnly); !strings.Contains(out, "code="+tc.code) {
			t.Fatal(tc, out)
		}
	}
}

func TestUnitCatalogActionPagesRespectRevisionsVisibilityAndBudget(t *testing.T) {
	f := unitLoop(t)
	c := newCapabilityStore(t.TempDir(), t.TempDir())
	c.initialize()
	c.addNode(capability{ID: "content.manual", Name: "说明", Kind: "ncp", Enabled: true, Available: true, Schema: json.RawMessage(`{"type":"object"}`), Description: "readable", Permissions: []string{"read"}})
	f.m.capabilities = c
	call := func(tool string, args map[string]any) string {
		auth := f.m.authorizeTool("main", tool, args)
		if !auth.allowed || auth.needsApproval || auth.risk != "R0" {
			t.Fatal(tool, auth)
		}
		return f.m.runTool(t.Context(), "main", tool, args, sandboxReadOnly)
	}
	if out := call("catalog_list", nil); !json.Valid([]byte(out)) || len(out) > 400 {
		t.Fatal(out)
	}
	if out := call("catalog_load", map[string]any{"id": "content.manual", "include": []any{"content"}}); !strings.Contains(out, "readable") || strings.Contains(out, "permissions") || strings.Contains(out, "schema") {
		t.Fatal(out)
	}
	for _, args := range []map[string]any{{"cursor": "1:0"}, {"query": "content.manual", "budget": 200}} {
		if out := call("catalog_list", args); !strings.Contains(out, "catalog_failed") {
			t.Fatal(args, out)
		}
	}
	node := capability{ID: "manual", Content: strings.Repeat("报告：\"材料\"", 120)}
	whole := catalogDetailResult(node, 2, 6000, 0)
	start := strings.Index(whole, "报告")
	if start < 0 || !strings.Contains(catalogDetailResult(node, 2, 145, start), "budget_exceeded") {
		t.Fatal("allowed split rune")
	}
	var complete strings.Builder
	for at := 0; at < len(whole); {
		out := catalogDetailResult(node, 2, 305, at)
		var part struct {
			NextOffset int
			TextPart   string
		}
		if err := json.Unmarshal([]byte(out), &part); err != nil || len(out) > 305 || !utf8.ValidString(out) || part.NextOffset <= at {
			t.Fatal(at, out, err)
		}
		complete.WriteString(part.TextPart)
		at = part.NextOffset
	}
	if complete.String() != whole {
		t.Fatal("chunked UTF-8 result diverged from the capability")
	}
}

func TestUnitCatalogActionCLIRequiresFullAccessAndExactDeclaredValues(t *testing.T) {
	f := unitLoop(t)
	c := newCapabilityStore(t.TempDir(), t.TempDir())
	c.initialize()
	f.m.capabilities = c
	c.addNode(capability{ID: "cli_local_summary", Kind: "cli", Available: true, Enabled: true, Schema: json.RawMessage(`{"type":"object","properties":{"mode":{"type":"string"}}}`), cli: &localCLI{Parameters: map[string]cliParameter{"mode": {Type: "text", Enum: []string{"short"}}}, Args: []string{"{mode}"}}})
	for _, tc := range []struct{ sandbox, value, code string }{
		{sandboxWorkspaceWrite, "short", "capability_denied"}, {sandboxFullAccess, "long", "bad_arguments"}, {sandboxFullAccess, "short", ""},
	} {
		got, handled := f.m.authorizeRegisteredCapability("main", "cli_local_summary", map[string]any{"mode": tc.value}, toolAuthorization{allowed: true, sandbox: tc.sandbox})
		if !handled || got.code != tc.code || (got.allowed && got.needsApproval) != (tc.code == "") {
			t.Fatal(tc, got)
		}
	}
}
