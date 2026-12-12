package chat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnitCatalogLocalRefreshTracksVersionAndScopeForUnversionedSkills(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	local := newCapabilityStore(home, workspace)
	local.initialize()
	dir, err := os.OpenRoot(home)
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := fsEntries(dir); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	if err := dir.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := fsEntries(dir); err == nil {
		t.Fatal("closed directory reported a usable catalog")
	}
	const header = "---\nname: Summary\ndescription: Summarize a report\n---\n"
	const text = "Record user-approved changes"
	unitP9WriteSkill(t, home, "summary", header+text)
	if _, ok := local.trustedExecutable(filepath.Join(home, "skills", "summary", "SKILL.md")); ok {
		t.Fatal("home file incorrectly accepted as a registered executable")
	}
	if err := os.WriteFile(filepath.Join(home, "mcp.local.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	local.reloadLocalLocked()
	if local.mcpProblem == "" || len(local.servers) != 0 {
		t.Fatalf("misconfigured servers retained: %+v", local.servers)
	}
	node, ok := local.find("skill.summary")
	if !ok || node.Scope != "global" || !strings.HasPrefix(node.Version, "local-") {
		t.Fatal(node)
	}
	if content, err := local.skillContent(node); err != nil || content != text {
		t.Fatal(content, err)
	}
	unitP9WriteSkill(t, home, "summary", "no metadata")
	if content, err := local.skillContent(node); err == nil || content != "" {
		t.Fatal(content, err)
	}
	unitP9WriteSkill(t, home, "summary", header+"Revised contents")
	if _, err := local.skillContent(node); err == nil {
		t.Fatal("cached revision accepted changed contents")
	}
	if err := os.Remove(filepath.Join(home, "mcp.local.json")); err != nil {
		t.Fatal(err)
	}
	local.reloadLocalLocked()
	current, ok := local.find(node.ID)
	if !ok || current.Version == node.Version || local.mcpProblem != "" {
		t.Fatal(current, local.mcpProblem)
	}
	if content, err := local.skillContent(current); err != nil || content != "Revised contents" {
		t.Fatal(content, err)
	}

	// Persisting an enable switch can fail independently of discovery.
	settings := filepath.Join(home, "capabilities.local.json")
	if err := os.Mkdir(settings, 0700); err != nil {
		t.Fatal(err)
	}
	if err := local.saveEnabledLocked(node.ID, true); err == nil || local.settings[node.ID] {
		t.Fatal(err, local.settings)
	}
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	if err := local.saveEnabledLocked(node.ID, true); err != nil {
		t.Fatal(err)
	}
	reopened := newCapabilityStore(home, workspace)
	actual, ok := reopened.find(node.ID)
	if !ok || !actual.Enabled || actual.Version != current.Version {
		t.Fatal(actual)
	}
	reopened.addNode(capability{ID: "private-server.action", Kind: "mcp", serverID: "offline", Available: true, Enabled: true})
	if reopened.nodes["private-server.action"].Enabled {
		t.Fatal("disabled server enabled its child action")
	}
}

func TestUnitCatalogDetailPreservesTextWhenEscapingChangesItsSize(t *testing.T) {
	node := capability{ID: "skill.example", Description: strings.Repeat("\"\\", 500) + "完成", Kind: "skill", Scope: "global"}
	const budget = 500
	offset := 0
	var combined strings.Builder
	for {
		response := catalogDetailResult(node, 7, budget, offset)
		var page struct {
			NextOffset, TotalBytes int
			TextPart               string
			Truncated              bool
		}
		if err := json.Unmarshal([]byte(response), &page); err != nil || len(response) > budget || page.NextOffset <= offset || page.NextOffset > page.TotalBytes {
			t.Fatalf("invalid page: %s %v", response, err)
		}
		combined.WriteString(page.TextPart)
		offset = page.NextOffset
		if !page.Truncated {
			break
		}
	}
	var loaded struct {
		Capability      capability
		CatalogRevision int
	}
	if err := json.Unmarshal([]byte(combined.String()), &loaded); err != nil || loaded.CatalogRevision != 7 || loaded.Capability.Description != node.Description {
		t.Fatal("description did not survive paging", err)
	}
	node.Schema = json.RawMessage("[")
	if err := checkCapabilityArgs(node, nil); err == nil || !strings.Contains(err.Error(), "参数定义") {
		t.Fatal(err)
	}
}

func TestUnitCatalogWorkspaceListingDistinguishesMissingAndUnreadableDirectories(t *testing.T) {
	f := unitLoop(t)
	f.m.sandbox = unitToolModule(t).sandbox
	name := filepath.Join(t.TempDir(), "private-storage")
	f.m.sandbox.Workspace = name
	if list, err := f.m.listWorkspaceFiles(t.Context()); err != nil || list == nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	if err := os.WriteFile(name, []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	result := sol30Request(t, f.m, "POST", "/api/actions/file.list", "{}", "", 500)
	reason := sol30ErrorCode(t, result, "WORKSPACE_UNAVAILABLE")
	if result["data"] != nil || strings.Contains(stringArg(reason, "message"), name) {
		t.Fatal(result)
	}
}

func TestUnitAuthorityRecoveryPreservesWorkspaceBoundariesWhenConfigurationChanges(t *testing.T) {
	m := unitToolModule(t)
	if result := m.checkApprovalPolicy("main", "cli_local_review", map[string]any{}, sandboxWorkspaceWrite); result == nil || !strings.Contains(result.Error(), "重新申请") {
		t.Fatal(result)
	}
	args := map[string]any{"path": "*.md"}
	normalizeToolArgs("glob", args)
	if args["pattern"] != "*.md" {
		t.Fatal(args)
	}
	if list := stringArgs([]string{"draft one", "draft two"}); len(list) != 2 || list[0] != "draft one" {
		t.Fatal(list)
	}
	if list := stringArgs(" "); len(list) != 0 {
		t.Fatal(list)
	}
	if truncateRunes("notes", 0) != "" {
		t.Fatal("zero byte budget must not return content")
	}
	if _, _, err := m.grepRoot(t.TempDir(), m.sandbox.Workspace, sandboxReadOnly); err == nil {
		t.Fatal("foreign directory cannot be used as a workspace root")
	}
	for _, tool := range []string{"grep", "glob"} {
		result := m.runTool(t.Context(), "main", tool, map[string]any{"pattern": "summary", "path": "unavailable"}, sandboxReadOnly)
		if result == "" || strings.Contains(result, "summary.md") {
			t.Fatal(result)
		}
	}
	original := m.sandbox.Workspace
	if err := os.Rename(original, original+".offline"); err != nil {
		t.Fatal(err)
	}
	if result := m.toolGrep(map[string]any{"pattern": "summary"}, sandboxReadOnly); result != "（无匹配）" {
		t.Fatal(result)
	}
	m.sandbox = nil
	if m.sandboxHome() != "" {
		t.Fatal("missing workspace must not select another home")
	}
	if _, err := m.resolveToolPath("draft", sandboxReadOnly); err == nil {
		t.Fatal("unconfigured workspace accepted a relative file")
	}
}
