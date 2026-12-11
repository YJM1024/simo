//go:build unix

package chat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationP9ReadOnlySearchDoesNotFollowLinksOutsideTheWorkspace(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Review allowed local files")
	fiveHTTP(t, mux, "POST", "/api/permissions", map[string]string{"sessionId": owner, "sandbox": "read-only", "approval": "never"}, 200)
	workspace := m.sandbox.Workspace
	docs := filepath.Join(workspace, "docs")
	if err := os.Mkdir(docs, 0o700); err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(t.TempDir(), "owner-only.txt")
	const secretFixture = "CHECK unshared private copy"
	for path, content := range map[string]string{
		private:                            secretFixture,
		filepath.Join(docs, "current.txt"): "CHECK approved budget",
		filepath.Join(workspace, "unrelated-root.txt"): "CHECK outside requested directory",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for alias, target := range map[string]string{
		"inside.txt":    filepath.Join(docs, "current.txt"),
		"outside.txt":   private,
		"missing.txt":   filepath.Join(docs, "not-created.txt"),
		"directory.txt": workspace,
	} {
		if err := os.Symlink(target, filepath.Join(docs, alias)); err != nil {
			t.Fatal(err)
		}
	}
	outsideFile := map[string]any{"path": private, "pattern": "^CHECK", "include": "*.txt"}
	provider := i95ToolTurnScripts([]llm.ToolCall{
		i95ToolScriptCall(t, "budget-lines", "grep", map[string]any{"path": "docs", "pattern": "^CHECK", "include": "*.txt"}),
		i95ToolScriptCall(t, "missing-folder", "grep", map[string]any{"path": "docs/missing-folder", "pattern": "^CHECK"}),
		i95ToolScriptCall(t, "restricted-external-file", "grep", outsideFile),
	}, []llm.ToolCall{
		i95ToolScriptCall(t, "authorized-external-file", "grep", outsideFile),
	})
	m.provider = provider
	t.Cleanup(m.wg.Wait)
	result := i95ReadModelToolTurn(t, m, mux, provider, owner, "Read the approved budget entries inside docs.")
	const matching = "docs/current.txt:1: CHECK approved budget\ndocs/inside.txt:1: CHECK approved budget\n"
	if result["budget-lines"] != matching || result["missing-folder"] != "（无匹配）" ||
		!strings.Contains(result["restricted-external-file"], "code=path_denied") {
		t.Fatalf("agent read crossed the requested storage boundary or dropped owned data: %v", result)
	}
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?
		AND json_extract(payload,'$.decision')='allow' AND json_extract(payload,'$.tool')='grep'`, 3, eventlog.TypeToolCall, owner)
	fiveHTTP(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": owner, "sandbox": "danger-full-access", "confirm": true}, 200)
	approved := i95ReadModelToolTurn(t, m, mux, provider, owner, "Read this external file that I explicitly authorized.")
	if got := approved["authorized-external-file"]; !strings.HasSuffix(got, "owner-only.txt:1: "+secretFixture+"\n") {
		t.Fatalf("the explicit operator policy did not authorize the requested single file: %q", got)
	}
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM approvals WHERE session_id=?`, 0, owner)
	if unchanged, err := os.ReadFile(private); err != nil || strings.TrimSpace(string(unchanged)) != secretFixture {
		t.Fatalf("a read-only agent touched the private source: %q (%v)", unchanged, err)
	}
}
