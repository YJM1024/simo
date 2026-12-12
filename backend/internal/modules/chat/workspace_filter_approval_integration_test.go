package chat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/platform/llm"
)

func TestIntegrationWorkspaceLegacyWildcardFindsSelectedReportsInReadOnlyTurn(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Review approved notes")
	fiveHTTP(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": owner, "sandbox": sandboxReadOnly}, 200)
	root := m.sandbox.Workspace
	if err := os.Mkdir(filepath.Join(root, "notes"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"release.md", "notes/plan.md", "notes/schedule.csv"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("Approved review material"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	model := i95ToolTurnScripts([]llm.ToolCall{
		i95ToolScriptCall(t, "legacy", "glob", map[string]any{"path": "*.md"}),
		i95ToolScriptCall(t, "canonical", "glob", map[string]any{"pattern": "*.md"}),
		i95ToolScriptCall(t, "nested", "glob", map[string]any{"path": "notes/*.md"}),
		i95ToolScriptCall(t, "selected", "glob", map[string]any{"path": "notes", "pattern": "*.md"}),
		i95ToolScriptCall(t, "folder", "list_dir", map[string]any{"path": "notes"}),
		i95ToolScriptCall(t, "grep", "search_text", map[string]any{"path": "notes", "query": "Approved", "include": "*.md"}),
		i95ToolScriptCall(t, "read", "read_file", map[string]any{"path": "notes/plan.md"}),
	})
	m.provider = model
	got := i95ReadModelToolTurn(t, m, mux, model, owner, "Which reports are ready for review?")
	// Session creation also materializes its own Markdown specification.
	expected := "notes/plan.md\nrelease.md\nspecs/main/conversations/" + owner + "/spec.md"
	if got["canonical"] != expected || got["selected"] != "notes/plan.md" || got["folder"] != "notes/plan.md\nnotes/schedule.csv" || !strings.Contains(got["grep"], "notes/plan.md:1: Approved") || strings.Contains(got["grep"], "schedule.csv") || got["read"] != "Approved review material" {
		t.Fatalf("current read-only selection failed: %v", got)
	}
	if got["legacy"] != got["canonical"] || got["nested"] != got["selected"] {
		t.Fatalf("older wildcard request did not match current selection: %v", got)
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM approvals WHERE session_id=?", 0, owner)
}

func TestIntegrationWorkspacePermissionChangePreservesOriginalApprovalAndRechecksEdit(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Final review")
	const name = "release.txt"
	file := filepath.Join(m.sandbox.Workspace, name)
	if err := os.WriteFile(file, []byte("Pending"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := fiveCall(t, m, owner, "read", map[string]any{"file_path": name}); got != "Pending" {
		t.Fatal(got)
	}
	held := fiveCall(t, m, owner, "edit", map[string]any{"file_path": name, "old_string": "Pending", "new_string": "Released"})
	var id string
	if err := m.store.QueryRow(t.Context(), "SELECT id FROM approvals WHERE session_id=? AND tool='edit' AND status='pending'", owner).Scan(&id); err != nil || !strings.Contains(held, id) {
		t.Fatal(held, err)
	}
	permission := func(level string) {
		t.Helper()
		fiveHTTP(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": owner, "sandbox": level, "confirm": true}, 200)
	}
	permit := func(status int) map[string]any {
		t.Helper()
		return fiveHTTP(t, mux, "POST", "/api/approvals/"+id+"?sessionId="+owner, map[string]string{"decision": "allow_once"}, status)
	}
	permission(sandboxReadOnly)
	permit(403)
	assertDeliveryCount(t, m, "SELECT count(*) FROM approvals WHERE id=? AND status='pending' AND decision=''", 1, id)
	if got, err := os.ReadFile(file); err != nil || string(got) != "Pending" {
		t.Fatal(string(got), err)
	}
	if err := os.WriteFile(file, []byte("Updated after review"), 0600); err != nil {
		t.Fatal(err)
	}
	permission(sandboxWorkspaceWrite)
	if result := permit(200); !strings.Contains(stringArg(result, "result"), "FS_STALE_VERSION") {
		t.Fatal(result)
	}
	permit(409)
	if got, err := os.ReadFile(file); err != nil || string(got) != "Updated after review" {
		t.Fatal(string(got), err)
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM approval_grants WHERE session_id=?", 0, owner)
}
