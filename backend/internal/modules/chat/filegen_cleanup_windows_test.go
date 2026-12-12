//go:build windows

package chat

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func holdWindowsFileWithoutDeleteShare(t *testing.T, path string) func() {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			_ = windows.CloseHandle(handle)
		})
	}
	t.Cleanup(release)
	return release
}

func TestIntegrationChromeScratchCleanupRetriesAfterWindowsHandleRelease(t *testing.T) {
	scratch := filepath.Join(t.TempDir(), "simo-chrome-held")
	if err := os.Mkdir(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	held := filepath.Join(scratch, "chrome-render.log")
	if err := os.WriteFile(held, []byte("diagnostic"), 0o600); err != nil {
		t.Fatal(err)
	}
	release := holdWindowsFileWithoutDeleteShare(t, held)
	time.AfterFunc(120*time.Millisecond, release)
	if err := removeTempPathWithRetry(scratch, time.Second); err != nil {
		t.Fatalf("cleanup did not retry after Chrome descendant released its log handle: %v", err)
	}
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Fatalf("scratch root remained after released handle: %v", err)
	}
}

func TestIntegrationChromeScratchCleanupReportsPersistentWindowsHandle(t *testing.T) {
	scratch := filepath.Join(t.TempDir(), "simo-chrome-still-held")
	if err := os.Mkdir(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	held := filepath.Join(scratch, "chrome-render.log")
	if err := os.WriteFile(held, []byte("diagnostic"), 0o600); err != nil {
		t.Fatal(err)
	}
	release := holdWindowsFileWithoutDeleteShare(t, held)
	if err := removeTempPathWithRetry(scratch, 100*time.Millisecond); err == nil {
		t.Fatal("cleanup claimed success while a non-delete-shared file remained open")
	}
	if _, err := os.Stat(scratch); err != nil {
		t.Fatalf("cleanup failure did not retain the still-locked directory for diagnosis: %v", err)
	}
	release()
	if err := removeTempPathWithRetry(scratch, time.Second); err != nil {
		t.Fatalf("scratch directory did not clean after release: %v", err)
	}
}

type windowsLateChromeHandleProcess struct {
	t        *testing.T
	logPath  string
	scratch  string
	logHeld  func()
	fileHeld func()
}

func (p *windowsLateChromeHandleProcess) Start() error  { return nil }
func (p *windowsLateChromeHandleProcess) Wait() error   { return nil }
func (p *windowsLateChromeHandleProcess) ExitCode() int { return 0 }
func (p *windowsLateChromeHandleProcess) StopTree()     {}
func (p *windowsLateChromeHandleProcess) Run() error {
	lockFile := filepath.Join(p.scratch, "late-chrome-child.lock")
	if err := os.WriteFile(lockFile, []byte("still closing"), 0o600); err != nil {
		return err
	}
	p.logHeld = holdWindowsFileWithoutDeleteShare(p.t, p.logPath)
	p.fileHeld = holdWindowsFileWithoutDeleteShare(p.t, lockFile)
	time.AfterFunc(120*time.Millisecond, p.logHeld)
	time.AfterFunc(350*time.Millisecond, p.fileHeld)
	return nil
}

func TestIntegrationRendererWaitsForLateWindowsChromeHandlesThenCleansScratch(t *testing.T) {
	html := filepath.Join(t.TempDir(), "input.html")
	if err := os.WriteFile(html, []byte("<!doctype html><p>cleanup receipt</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	var scratchPath, logPath string
	var process *windowsLateChromeHandleProcess
	m := &Module{}
	m.launchTool = func(_ context.Context, command toolCommand) toolProcess {
		log, ok := command.stderr.(*os.File)
		if !ok {
			t.Fatalf("renderer stderr is %T, want direct file handle", command.stderr)
		}
		// os/exec uses the last value for duplicate environment keys. The
		// renderer appends its private TMP after the inherited host environment;
		// inspecting the first value can mistake the runner's shared Temp folder
		// for leaked renderer scratch data.
		for _, entry := range command.env {
			key, value, found := strings.Cut(entry, "=")
			if found && strings.EqualFold(key, "TMP") {
				scratchPath = value
			}
		}
		if scratchPath == "" {
			t.Fatal("renderer did not provide its private scratch root")
		}
		logPath = log.Name()
		process = &windowsLateChromeHandleProcess{t: t, logPath: logPath, scratch: scratchPath}
		return process
	}
	if err := m.renderGeneratedHTML(t.Context(), "fake-chrome", t.TempDir(), html); err != nil {
		t.Fatalf("renderer did not finish after the child released both held handles: %v", err)
	}
	for _, retained := range []string{logPath, scratchPath} {
		if _, err := os.Stat(retained); !os.IsNotExist(err) {
			t.Fatalf("renderer left a temporary path after retrying cleanup %q: %v", filepath.Base(retained), err)
		}
	}
	if process == nil || process.logHeld == nil || process.fileHeld == nil {
		t.Fatal("native handle fixture did not hold both the log and scratch paths")
	}
}
