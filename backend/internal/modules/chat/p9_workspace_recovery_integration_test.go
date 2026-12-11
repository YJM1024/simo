package chat

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationP9FileToolsRecoverWhenTheConfiguredWorkspaceAliasIsReconnected(t *testing.T) {
	m, mux := generationSite(t)
	const content = "P9 verified workspace receipt"
	workspace := m.sandbox.Workspace
	file := filepath.Join(workspace, "review.txt")
	if err := os.WriteFile(file, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(tool string, args map[string]string, status int) map[string]any {
		t.Helper()
		return p9Request(t, mux, http.MethodPost, "/api/capabilities/"+tool+"/run", map[string]any{
			"sessionId": "main", "arguments": args,
		}, status)
	}
	read := func(path string) string {
		t.Helper()
		return stringArg(run("read", map[string]string{"file_path": path}, http.StatusOK), "result")
	}
	permissions := func(sandbox string) {
		t.Helper()
		p9Request(t, mux, http.MethodPost, "/api/permissions", map[string]any{
			"sessionId": "main", "sandbox": sandbox, "confirm": true,
		}, http.StatusOK)
	}
	if original := read("review.txt"); original != content {
		t.Fatalf("workspace setup returned %q", original)
	}
	if err := os.MkdirAll(m.sandbox.Artifacts, 0700); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(m.sandbox.Artifacts, "archive-note.txt")
	if err := os.WriteFile(artifact, []byte("available artifact volume"), 0600); err != nil {
		t.Fatal(err)
	}
	volume := filepath.Join(t.TempDir(), "workspace-volume")
	if err := os.Mkdir(volume, 0700); err != nil {
		t.Fatal(err)
	}
	parked := workspace + "-parked"
	if err := os.Rename(workspace, parked); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(volume, workspace); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Remove(workspace); err != nil && !os.IsNotExist(err) {
			t.Error(err)
		}
	})
	if err := os.Remove(volume); err != nil {
		t.Fatal(err)
	}
	denied := func(tool string, args map[string]string, expectedDetail string) {
		t.Helper()
		result := run(tool, args, http.StatusBadGateway)
		if result["code"] != "path_denied" || !strings.Contains(stringArg(result, "error"), expectedDetail) {
			t.Fatalf("%s did not report unavailable configured storage: %v", tool, result)
		}
	}
	denied("read", map[string]string{"file_path": artifact}, "规范化 workspace 失败")
	permissions(sandboxFullAccess)
	denied("glob", map[string]string{"path": m.sandbox.Artifacts, "pattern": "*.txt"}, "规范化路径失败")
	denied("grep", map[string]string{"path": artifact, "pattern": "available"}, "规范化路径失败")
	if body, err := os.ReadFile(filepath.Join(parked, "review.txt")); err != nil || string(body) != content {
		t.Fatalf("a failed tool changed the disconnected workspace: %q (%v)", body, err)
	}
	if err := os.Rename(parked, volume); err != nil {
		t.Fatal(err)
	}
	permissions(sandboxWorkspaceWrite)
	if original := read("review.txt"); original != content {
		t.Fatalf("reconnected workspace did not expose the original file: %q", original)
	}
	if note := read(artifact); note != "available artifact volume" {
		t.Fatalf("reconnected workspace changed access to the authorized artifacts root: %q", note)
	}
	if got := run("grep", map[string]string{"path": "review.txt", "pattern": "verified"}, http.StatusOK); !strings.Contains(stringArg(got, "result"), "review.txt:1: "+content) {
		t.Fatalf("reattaching the workspace did not recover scoped search: %v", got)
	}
}
