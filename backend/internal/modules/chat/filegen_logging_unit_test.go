package chat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type filegenLoggingProcess struct {
	stderr *os.File
	err    error
}

func (p *filegenLoggingProcess) Start() error  { return nil }
func (p *filegenLoggingProcess) Wait() error   { return p.err }
func (p *filegenLoggingProcess) ExitCode() int { return 1 }
func (p *filegenLoggingProcess) StopTree()     {}
func (p *filegenLoggingProcess) Run() error {
	_, _ = p.stderr.WriteString("renderer diagnostic")
	return p.err
}

func TestUnitRenderGeneratedHTMLUsesDirectFileDiagnostics(t *testing.T) {
	dir := t.TempDir()
	htmlPath := filepath.Join(dir, "input.html")
	if err := os.WriteFile(htmlPath, []byte("<html>test</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	module := &Module{}
	module.launchTool = func(_ context.Context, command toolCommand) toolProcess {
		log, ok := command.stderr.(*os.File)
		if !ok {
			t.Fatalf("renderer stderr is %T, want a directly inherited file", command.stderr)
		}
		return &filegenLoggingProcess{stderr: log, err: errors.New("renderer exited")}
	}
	err := module.renderGeneratedHTML(t.Context(), "/fake/chrome", dir, htmlPath)
	if err == nil || !strings.Contains(err.Error(), "renderer diagnostic") || !strings.Contains(err.Error(), "renderer exited") {
		t.Fatalf("render error lost process diagnostics: %v", err)
	}
}

func TestUnitChromeCleanupErrorRedactsTemporaryRoot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "simo-chrome-private", "render.log")
	cleanupErr := &os.PathError{Op: "remove", Path: path, Err: errors.New("permission denied")}
	err := withTempCleanupError(nil, path, cleanupErr)
	if strings.Contains(err.Error(), filepath.Dir(path)) {
		t.Fatalf("cleanup error exposed temporary root: %v", err)
	}
	if !strings.Contains(err.Error(), filepath.Base(path)) || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("cleanup error lost useful local details: %v", err)
	}
}
