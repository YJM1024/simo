//go:build windows

package chat

import (
	"os"
	"path/filepath"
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
