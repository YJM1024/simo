//go:build windows

package system

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
	"simo/internal/platform/sqlite"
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
	closed := false
	closeHandle := func() {
		if !closed {
			_ = windows.CloseHandle(handle)
			closed = true
		}
	}
	t.Cleanup(closeHandle)
	return closeHandle
}

func TestIntegrationSystemRestoreRetriesAfterWindowsWorkspaceFileLockIsReleased(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, fixture, "confirmed archive on Windows")
	const route = "/api/system/backups"
	backup := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, http.StatusCreated)).Backup
	writeSystemData(t, fixture, "live Windows generation")
	fixture.call(t, http.MethodPost, route+"/"+backup.ID+"/restore", []byte(`{"confirm":true}`), http.StatusAccepted)
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}

	// Windows denies renaming a directory while a descendant handle omits
	// FILE_SHARE_DELETE. This models an antivirus/indexer briefly holding a file.
	release := holdWindowsFileWithoutDeleteShare(t, filepath.Join(fixture.cfg.WorkspaceDir, "value.txt"))
	recovery := NewRecovery(fixture.cfg)
	opened, err := sqlite.OpenWithMaintenance(fixture.cfg.DBPath,
		func(path string) error { return recovery.Prepare(t.Context(), path) }, recovery.RollbackUncommitted)
	if opened != nil {
		_ = opened.Close()
	}
	if err == nil {
		t.Fatal("restore unexpectedly succeeded while Windows denied delete sharing")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "rename") {
		t.Fatalf("restore failed before the locked recovery target was swapped: %v", err)
	}
	t.Logf("actual Windows staged workspace replacement error: %v", err)
	release()

	fixture = openSystemFixture(t, fixture.cfg.Home, false)
	assertSystemData(t, fixture, "live Windows generation")
	failed := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, http.StatusOK))
	if failed.Pending != nil || failed.LastResult == nil || failed.LastResult.Success || failed.LastResult.ID != backup.ID || failed.LastResult.Error == "" {
		t.Fatalf("failed restore was not recorded and cleared for retry: %+v", failed)
	}
	fixture.call(t, http.MethodPost, route+"/"+backup.ID+"/restore", []byte(`{"confirm":true}`), http.StatusAccepted)
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := openSystemFixture(t, fixture.cfg.Home, true)
	assertSystemData(t, restarted, "confirmed archive on Windows")
	completed := decodeSystem[systemBackupResponse](t, restarted.call(t, http.MethodGet, route, nil, http.StatusOK))
	t.Logf("retry after Win32 handle release recovered database and workspace: archive=%s result=%+v", backup.ID, completed.LastResult)
	if completed.Pending != nil || completed.LastResult == nil || !completed.LastResult.Success || completed.LastResult.ID != backup.ID {
		t.Fatalf("restored data did not survive retry after lock release: %+v", completed)
	}
}
