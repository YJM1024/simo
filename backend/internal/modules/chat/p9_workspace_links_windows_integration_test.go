//go:build windows

package chat

import (
	"context"
	"errors"
	"io"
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

type windowsGeneratorFixtureProcess struct {
	command toolCommand
	sawList *bool
}

func (p *windowsGeneratorFixtureProcess) Start() error  { return nil }
func (p *windowsGeneratorFixtureProcess) Wait() error   { return nil }
func (p *windowsGeneratorFixtureProcess) ExitCode() int { return 0 }
func (p *windowsGeneratorFixtureProcess) StopTree()     {}

func (p *windowsGeneratorFixtureProcess) Run() error {
	if p.command.stdin != nil {
		_, err := io.WriteString(p.command.stdout, "unparseable helper reply")
		return err
	}
	var profile string
	for _, arg := range p.command.args {
		if strings.HasPrefix(arg, "--user-data-dir=") {
			profile = strings.TrimPrefix(arg, "--user-data-dir=")
		}
	}
	if profile == "" {
		return os.ErrInvalid
	}
	html, err := os.ReadFile(filepath.Join(filepath.Dir(profile), "input.html"))
	if err != nil {
		return err
	}
	*p.sawList = strings.Contains(string(html), "<ul>") && strings.Contains(string(html), "<li>approved item</li>")
	if !*p.sawList {
		return os.ErrInvalid
	}
	return errors.New("fixture renderer failure")
}

func TestIntegrationWindowsDocumentToolContainsRendererAndHelperFailures(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Generate a report")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m.chromePath = executable
	m.pythonPath = executable
	sawList := false
	m.launchTool = func(_ context.Context, command toolCommand) toolProcess {
		return &windowsGeneratorFixtureProcess{command: command, sawList: &sawList}
	}
	pdf := m.runTool(t.Context(), owner, "make_pdf", map[string]any{
		"filename": "收入核对.pdf", "markdown": "# Summary\n\n- approved item\n",
	}, sandboxFullAccess)
	if !strings.Contains(pdf, "code=pdf_failed") || !strings.Contains(pdf, "fixture renderer failure") || !sawList {
		t.Fatalf("PDF renderer failure did not preserve the visible list rendering/error path: %q (list=%t)", pdf, sawList)
	}
	listed := fiveHTTP(t, mux, "GET", "/api/deliverables", nil, 200)
	if items, ok := listed["deliverables"].([]any); !ok || len(items) != 0 {
		t.Fatalf("failed renderer published a phantom delivery: %v", listed["deliverables"])
	}
	badReply := m.runTool(t.Context(), owner, "make_docx", map[string]any{"filename": "review.docx"}, sandboxFullAccess)
	if !strings.Contains(badReply, "Python helper 输出非法") || !strings.Contains(badReply, "code=helper_failed") {
		t.Fatalf("invalid helper output did not fail safely: %q", badReply)
	}
	if remaining, err := os.ReadDir(filepath.Join(m.sandbox.Home, "tmp")); err != nil || len(remaining) != 0 {
		t.Fatalf("generator left temporary inputs behind after success/error: %v (%v)", remaining, err)
	}
}
