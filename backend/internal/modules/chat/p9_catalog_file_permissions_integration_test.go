//go:build unix || windows

package chat

import (
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"simo/internal/platform/llm"
)

func TestUnitP9SkillDistinguishesUnreadableDocumentFromMissingDocument(t *testing.T) {
	if runtime.GOOS != "windows" && os.Geteuid() == 0 {
		t.Skip("Skill permission denial requires a non-root Unix account")
	}
	home := t.TempDir()
	unitP9WriteSkill(t, home, "review", "---\nname: Review\ndescription: Read an approved document\n---\nAuthorized notes.\n")
	root, err := os.OpenRoot(filepath.Join(home, "skills"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	if _, text, err := readSkill(root, "missing"); err == nil || err.Error() != "找不到普通的 SKILL.md" || text != "" {
		t.Fatalf("missing document returned %q (%v)", text, err)
	}
	skillDir := filepath.Join(home, "skills", "review")
	if runtime.GOOS == "windows" {
		denyP9CatalogueRead(t, filepath.Join(skillDir, "SKILL.md"))
	} else {
		// Without search permission on the child directory, Lstat itself fails.
		if err := os.Chmod(skillDir, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(skillDir, 0o700); err != nil {
				t.Error(err)
			}
		})
	}
	if _, text, err := readSkill(root, "review"); err == nil || err.Error() != "无法打开 SKILL.md" || text != "" {
		t.Fatalf("unreadable document returned %q (%v)", text, err)
	}
}

func TestIntegrationP9CatalogueRecoversAfterOperatorFilesLoseReadPermission(t *testing.T) {
	if runtime.GOOS != "windows" && os.Geteuid() == 0 {
		t.Skip("catalogue permission denial requires a non-root Unix account")
	}
	site := newFollowupSite(t, llm.NewMock())
	home := site.chat.sandbox.Home
	settings := filepath.Join(home, "capabilities.local.json")
	manifest := filepath.Join(home, "cli.local.json")
	const tool, skill = "cli_local_notes-fixture", "skill.review-notes"
	const instructions = "Compare the published notes against the local copy."
	unitP9Write(t, settings, map[string]bool{tool: true, skill: true})
	unitP9Write(t, manifest, map[string][]localCLI{"tools": {{
		ID: "notes-fixture", Command: unitP9Executable(t),
		Args:       []string{"-test.run=^TestIntegrationP9RegisteredCLIChild$", "--", "{file}", "approved", "1"},
		Parameters: map[string]cliParameter{"file": {Type: "workspacePath"}},
	}}})
	unitP9WriteSkill(t, home, "review-notes", "---\nname: Review notes\ndescription: Review an approved local copy\n---\n"+instructions+"\n")
	if err := os.WriteFile(filepath.Join(site.chat.sandbox.Workspace, "notes.txt"), []byte("actual approved note"), 0o600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	site.chat.Register(mux)
	const path = "/api/capabilities/"
	refresh := func(problem string) {
		t.Helper()
		if got := p9Request(t, mux, "POST", path+"refresh", nil, http.StatusOK)["problem"]; got != problem {
			t.Fatalf("capability diagnostic: got %v, want %q", got, problem)
		}
	}
	input := map[string]any{"sessionId": site.work, "arguments": map[string]any{"file": "notes.txt"}}
	refresh("")
	initial := p9Request(t, mux, "GET", path+tool, nil, http.StatusOK)["capability"].(map[string]any)
	if initial["status"] != "enabled" || initial["version"] == "" {
		t.Fatalf("configured capability was not enabled: %v", initial)
	}
	p9Request(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": site.work, "sandbox": "danger-full-access", "confirm": true}, http.StatusOK)

	allowSettings := denyP9CatalogueRead(t, settings)
	refresh("无法读取本地能力设置")
	if got := p9Request(t, mux, "GET", path+tool, nil, http.StatusOK)["capability"].(map[string]any); got["status"] != "disabled" {
		t.Fatalf("capability kept its previous enablement while settings were unreadable: %v", got)
	}
	p9Request(t, mux, "POST", path+tool+"/run", input, http.StatusNotFound)
	allowSettings()

	allowManifest := denyP9CatalogueRead(t, manifest)
	refresh("无法读取 CLI 白名单")
	p9Request(t, mux, "GET", path+tool, nil, http.StatusNotFound)
	p9Request(t, mux, "POST", path+tool+"/run", input, http.StatusNotFound)
	allowManifest()
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM approvals WHERE session_id=? AND tool=?", 0, site.work, tool)

	allowInstructions := denyP9CatalogueRead(t, filepath.Join(home, "skills", "review-notes", "SKILL.md"))
	refresh("")
	if got := p9Request(t, mux, "GET", path+skill, nil, http.StatusOK)["capability"].(map[string]any); got["status"] != "unavailable" ||
		got["reason"] != "无法打开 SKILL.md" || got["content"] != nil {
		t.Fatalf("catalogue should mark unreadable instructions unavailable and clear their content: %v", got)
	}
	allowInstructions()
	refresh("")
	repaired := p9Request(t, mux, "GET", path+tool, nil, http.StatusOK)["capability"].(map[string]any)
	if repaired["status"] != "enabled" || repaired["version"] != initial["version"] {
		t.Fatalf("repair changed the original CLI configuration: %v", repaired)
	}
	if got := p9Request(t, mux, "GET", path+skill, nil, http.StatusOK)["capability"].(map[string]any); got["status"] != "enabled" || got["content"] != instructions {
		t.Fatalf("repair did not recover the original Skill instructions: %v", got)
	}
	pending := p9Request(t, mux, "POST", path+tool+"/run", input, http.StatusAccepted)
	approval, _ := pending["approvalId"].(string)
	if approval == "" {
		t.Fatalf("repaired CLI did not retain per-call approval: %v", pending)
	}
	decision := p9Request(t, mux, "POST", "/api/approvals/"+approval, map[string]string{"decision": "allow_once"}, http.StatusOK)
	if result, _ := decision["result"].(string); !strings.Contains(result, "approved 1 actual approved note") {
		t.Fatalf("repaired CLI did not read the actual file after authority was granted: %v", decision)
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM approvals WHERE session_id=? AND tool=? AND status='approved'", 1, site.work, tool)

	const probeMode = "MCP_CATALOG_FILE_FIXTURE_MODE"
	t.Setenv(probeMode, "echo")
	mcpManifest := filepath.Join(home, "mcp.local.json")
	unitP9Write(t, mcpManifest, map[string][]mcpServerConfig{"servers": {{
		ID: "file-fixture", Transport: "stdio", Command: unitP9Executable(t), AllowTools: []string{"echo"},
		Args: []string{"-test.run=^TestIntegrationP9MCPWireFixture$"}, EnvRefs: map[string]string{"MCP_FIXTURE_MODE": probeMode},
	}}})
	allowMCP := denyP9CatalogueRead(t, mcpManifest)
	refresh("")
	if problem := p9Request(t, mux, "GET", path+"mcp", nil, http.StatusConflict); problem["error"] != "无法读取 MCP 配置" {
		t.Fatalf("unreadable MCP manifest appeared usable: %v", problem)
	}
	allowMCP()
	refresh("")
	if active := p9Request(t, mux, "PUT", path+"mcp/file-fixture", map[string]bool{"enabled": true}, http.StatusOK)["server"].(map[string]any); active["enabled"] != true || active["available"] != true || active["toolCount"] != float64(1) {
		t.Fatalf("repaired MCP manifest did not restore the intended tool: %v", active)
	}
}

func denyP9CatalogueRead(t *testing.T, path string) func() {
	t.Helper()
	var undo func()
	if runtime.GOOS == "windows" {
		user := os.Getenv("USERNAME")
		if user == "" {
			t.Fatal("Windows runner has no USERNAME for its isolated operator files")
		}
		if output, err := exec.CommandContext(t.Context(), "icacls.exe", path, "/deny", user+":(RD)").CombinedOutput(); err != nil {
			t.Fatalf("deny only the isolated file's data access: %v (%s)", err, output)
		}
		undo = func() {
			if output, err := exec.Command("icacls.exe", path, "/remove:d", user).CombinedOutput(); err != nil {
				t.Errorf("restore isolated operator file access: %v (%s)", err, output)
			}
		}
	} else {
		if err := os.Chmod(path, 0o200); err != nil {
			t.Fatal(err)
		}
		undo = func() {
			if err := os.Chmod(path, 0o600); err != nil {
				t.Error(err)
			}
		}
	}
	restore := sync.OnceFunc(undo)
	t.Cleanup(restore)
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("permission fixture should allow inspecting file metadata: %v", err)
	}
	if _, err := os.ReadFile(path); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("operator file data remained accessible: %v", err)
	}
	return restore
}
