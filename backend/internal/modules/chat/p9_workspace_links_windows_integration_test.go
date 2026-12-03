//go:build windows

package chat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationP9ReadOnlySearchRebasesOnlyInRootWindowsLinks(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Review files under docs")
	fiveHTTP(t, mux, "POST", "/api/permissions", map[string]string{
		"sessionId": owner, "sandbox": "read-only", "approval": "never",
	}, 200)

	docs := filepath.Join(m.sandbox.Workspace, "docs")
	if err := os.MkdirAll(docs, 0o700); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(docs, "current.txt")
	outside := filepath.Join(t.TempDir(), "owner-only.txt")
	if err := os.WriteFile(inside, []byte("CHECK approved in-root file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("CHECK private outside file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		"inside-absolute.txt":  inside,
		"missing-absolute.txt": filepath.Join(docs, "not-created.txt"),
		"outside-absolute.txt": outside,
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(docs, name)); err != nil {
			t.Skipf("file symlink creation is unavailable: %v", err)
		}
	}

	got := fiveCall(t, m, owner, "grep", map[string]any{
		"path": "docs", "pattern": "^CHECK", "include": "*.txt",
	})
	if !strings.Contains(got, "docs/current.txt:1: CHECK approved in-root file") ||
		!strings.Contains(got, "docs/inside-absolute.txt:1: CHECK approved in-root file") ||
		strings.Contains(got, "private outside file") || strings.Contains(got, "missing-absolute.txt:") {
		t.Fatalf("search did not rebase in-root links while containing missing/outside targets: %q", got)
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "CHECK private outside file\n" {
		t.Fatalf("read-only search changed the outside file: %q (%v)", data, err)
	}
}
