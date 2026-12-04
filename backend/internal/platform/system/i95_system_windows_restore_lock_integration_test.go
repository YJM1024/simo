//go:build windows

package system

import (
	"net/http"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
	"simo/internal/platform/sqlite"
)

func holdWindowsDirectoryWithoutDeleteShare(t *testing.T, path string) func() {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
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

	// Windows denies renaming a directory while its own handle omits
	// FILE_SHARE_DELETE. This models an antivirus/indexer holding the workspace.
	release := holdWindowsDirectoryWithoutDeleteShare(t, fixture.cfg.WorkspaceDir)
	recovery := NewRecovery(fixture.cfg)
	opened, err := sqlite.OpenWithMaintenance(fixture.cfg.DBPath,
		func(path string) error { return recovery.Prepare(t.Context(), path) }, recovery.RollbackUncommitted)
	if err != nil || opened == nil {
		t.Fatalf("startup did not recover to the original live store after the locked target rename failed: %v", err)
	}
	assertSystemData(t, systemFixture{cfg: fixture.cfg, db: opened}, "live Windows generation")
	if err := opened.Close(); err != nil {
		t.Fatal(err)
	}

	fixture = openSystemFixture(t, fixture.cfg.Home, false)
	assertSystemData(t, fixture, "live Windows generation")
	failed := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, http.StatusOK))
	if failed.Pending != nil || failed.LastResult == nil || failed.LastResult.Success || failed.LastResult.ID != backup.ID ||
		failed.LastResult.Error == "" || !strings.Contains(strings.ToLower(failed.LastResult.Error), "rename") {
		t.Fatalf("failed restore was not recorded and cleared for retry: %+v", failed)
	}
	t.Logf("confirmed rollback receipt with actual Win32 failure while handle held: %s", failed.LastResult.Error)
	release()
	fixture.call(t, http.MethodPost, route+"/"+backup.ID+"/restore", []byte(`{"confirm":true}`), http.StatusAccepted)
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := openSystemFixture(t, fixture.cfg.Home, true)
	assertSystemData(t, restarted, "confirmed archive on Windows")
	completed := decodeSystem[systemBackupResponse](t, restarted.call(t, http.MethodGet, route, nil, http.StatusOK))
	t.Logf("released Win32 directory handle; same archive restored actual database and workspace: %s", backup.ID)
	if completed.Pending != nil || completed.LastResult == nil || !completed.LastResult.Success || completed.LastResult.ID != backup.ID {
		t.Fatalf("restored data did not survive retry after lock release: %+v", completed)
	}
}
