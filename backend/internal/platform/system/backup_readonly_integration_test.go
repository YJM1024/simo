//go:build unix || windows

package system

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/platform/sqlite"
)

func TestIntegrationP8ReadsTheOriginalArchiveAndRetriesRestoreAfterBackupStorageBecomesReadOnly(t *testing.T) {
	if runtime.GOOS != "windows" && os.Geteuid() == 0 {
		t.Skip("backup storage permission denial requires a non-root Unix account")
	}
	home := t.TempDir()
	fixture := openSystemFixture(t, home, false)
	const route, confirm = "/api/system/backups", `{"confirm":true}`
	writeSystemData(t, fixture, "approved archival data")
	archive := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, http.StatusCreated)).Backup
	download, restore := route+"/"+archive.ID+"/download", route+"/"+archive.ID+"/restore"
	bytesBefore := fixture.call(t, http.MethodGet, download, nil, http.StatusOK).Body.Bytes()
	writeSystemData(t, fixture, "more recent working data")
	backupStorage := backupDir(fixture.cfg)
	assertDownload := func(f systemFixture) {
		t.Helper()
		if body := f.call(t, http.MethodGet, download, nil, http.StatusOK).Body.Bytes(); !bytes.Equal(body, bytesBefore) {
			t.Fatal("the original archive was changed by read-only storage or recovery")
		}
	}
	if runtime.GOOS == "windows" {
		// A generic write denial also denies synchronization. An ordinary
		// directory handle can fail to open even though the ZIP remains readable.
		restoreAccess := denyI95BackupAccess(t, backupStorage, "(W)", 0o500)
		assertDownload(fixture)
		if _, err := resolvedBackupPath(backupStorage); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("broader denial did not prevent layout resolution: %v", err)
		}
		blocked := fixture.call(t, http.MethodPost, restore, []byte(confirm), http.StatusConflict)
		detail := decodeSystem[struct{ Code, Error string }](t, blocked)
		if detail.Code != "backup_layout_incompatible" || detail.Error != "无法检查备份数据目录，请检查目录设置和访问权限" {
			t.Fatalf("unreadable layout did not return the public diagnostic: %+v", detail)
		}
		restoreAccess()
	}
	makeWritable := makeI95BackupStorageReadOnly(t, backupStorage)
	for _, blocked := range []struct {
		path   string
		body   []byte
		detail string
	}{
		{route, nil, "无法准备备份暂存目录"},
		{route + "/import", bytesBefore, "无法准备备份导入目录"},
		{restore, []byte(confirm), "无法准备校验目录"},
	} {
		result := fixture.call(t, http.MethodPost, blocked.path, blocked.body, http.StatusInternalServerError)
		detail := decodeSystem[struct{ Error string }](t, result).Error
		if !strings.Contains(detail, blocked.detail) || strings.Contains(strings.ToLower(detail), strings.ToLower(home)) {
			t.Fatalf("read-only storage did not explain the failed %s request: %s", blocked.path, result.Body)
		}
	}
	state := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, http.StatusOK))
	if len(state.Backups) != 1 || state.Backups[0].ID != archive.ID || !state.Backups[0].Available || state.Pending != nil || state.LastResult != nil {
		t.Fatalf("read-only storage changed advertised archives or recovery status: %+v", state)
	}
	assertDownload(fixture)
	assertSystemData(t, fixture, "more recent working data")
	makeWritable()

	fixture.call(t, http.MethodPost, restore, []byte(confirm), http.StatusAccepted)
	pendingPath := filepath.Join(backupStorage, "pending.json")
	confirmed, err := os.ReadFile(pendingPath)
	if err != nil {
		t.Fatal(err)
	}
	makeWritable = makeI95BackupStorageReadOnly(t, backupStorage)
	fixture.call(t, http.MethodPost, restore, []byte(confirm), http.StatusAccepted)
	var confirmations int
	if err := fixture.db.QueryRow(t.Context(), "SELECT COUNT(*) FROM events WHERE type=?", eventlog.TypeBackupStaged).Scan(&confirmations); err != nil || confirmations != 1 {
		t.Fatalf("the same approved archive must record only one confirmation: %d (%v)", confirmations, err)
	}
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	opened, err := sqlite.OpenAfterLock(fixture.cfg.DBPath, func(dbPath string) error {
		return NewRecovery(fixture.cfg).Apply(t.Context(), dbPath)
	})
	if opened != nil {
		_ = opened.Close()
	}
	if opened != nil || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("startup claimed to complete recovery with unavailable staging and receipt storage: %v", err)
	}
	if raw, err := os.ReadFile(pendingPath); err != nil || !bytes.Equal(raw, confirmed) {
		t.Fatalf("failed startup changed the exact approved operation: %q (%v)", raw, err)
	}
	current := openSystemFixture(t, home, false)
	assertSystemData(t, current, "more recent working data")
	assertDownload(current)
	if err := current.db.Close(); err != nil {
		t.Fatal(err)
	}
	makeWritable()
	restarted := openSystemFixture(t, home, true)
	assertSystemData(t, restarted, "approved archival data")
	assertDownload(restarted)
	state = decodeSystem[systemBackupResponse](t, restarted.call(t, http.MethodGet, route, nil, http.StatusOK))
	if state.Pending != nil || state.LastResult == nil || !state.LastResult.Success || state.LastResult.ID != archive.ID {
		t.Fatalf("repair did not complete the originally approved archive: %+v", state)
	}
}

func TestIntegrationP8BackupCatalogueAndDownloadRecoverIndependentlyAfterReadDenial(t *testing.T) {
	if runtime.GOOS != "windows" && os.Geteuid() == 0 {
		t.Skip("backup read permission denial requires a non-root Unix account")
	}
	f := openSystemFixture(t, t.TempDir(), false)
	const route = "/api/system/backups"
	writeSystemData(t, f, "saved first generation")
	first := decodeSystem[systemBackupResponse](t, f.call(t, http.MethodPost, route, nil, http.StatusCreated)).Backup
	firstDownload := route + "/" + first.ID + "/download"
	original := f.call(t, http.MethodGet, firstDownload, nil, http.StatusOK).Body.Bytes()
	writeSystemData(t, f, "saved second generation")
	second := decodeSystem[systemBackupResponse](t, f.call(t, http.MethodPost, route, nil, http.StatusCreated)).Backup
	assertDownload := func() {
		t.Helper()
		if body := f.call(t, http.MethodGet, firstDownload, nil, http.StatusOK).Body.Bytes(); !bytes.Equal(body, original) {
			t.Fatal("the original backup changed during permission repair")
		}
	}

	storage := backupDir(f.cfg)
	allowListing := denyI95BackupAccess(t, storage, "(RD)", 0o300)
	if _, err := os.ReadDir(storage); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("backup volume still allowed directory listing: %v", err)
	}
	listFailure := f.call(t, http.MethodGet, route, nil, http.StatusInternalServerError)
	if decodeSystem[struct{ Error string }](t, listFailure).Error != "读取备份清单失败" {
		t.Fatalf("backup catalog did not report the denied listing: %s", listFailure.Body)
	}
	assertDownload()
	allowListing()

	archivePath := filepath.Join(storage, first.ID+".zip")
	allowRead := denyI95BackupAccess(t, archivePath, "(RD)", 0o200)
	if info, err := os.Lstat(archivePath); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("test must keep the original archive visible to metadata inspection: %v", err)
	}
	if file, err := os.Open(archivePath); !errors.Is(err, os.ErrPermission) {
		if file != nil {
			_ = file.Close()
		}
		t.Fatalf("archive data remained readable: %v", err)
	}
	openFailure := f.call(t, http.MethodGet, firstDownload, nil, http.StatusInternalServerError)
	if decodeSystem[struct{ Error string }](t, openFailure).Error != "打开备份失败" || openFailure.Header().Get("Content-Disposition") != "" {
		t.Fatalf("backup download did not report the denied file without a download attachment: %s", openFailure.Body)
	}
	visible := decodeSystem[systemBackupResponse](t, f.call(t, http.MethodGet, route, nil, http.StatusOK))
	if len(visible.Backups) != 2 || visible.Backups[0].ID != second.ID || !visible.Backups[0].Available ||
		visible.Backups[1].ID != first.ID || visible.Backups[1].Available || visible.Backups[1].Reason != "备份损坏或不可读取" ||
		visible.Pending != nil || visible.LastResult != nil {
		t.Fatalf("catalog did not distinguish the readable and unreadable archives: %+v", visible)
	}
	assertSystemData(t, f, "saved second generation")
	allowRead()
	repaired := decodeSystem[systemBackupResponse](t, f.call(t, http.MethodGet, route, nil, http.StatusOK))
	if len(repaired.Backups) != 2 || !repaired.Backups[0].Available || !repaired.Backups[1].Available || repaired.Pending != nil {
		t.Fatalf("repaired archive did not reappear in its original inventory: %+v", repaired)
	}
	assertDownload()
}

func makeI95BackupStorageReadOnly(t *testing.T, dir string) func() {
	t.Helper()
	// WD and AD deny adding files and directories without interfering with
	// the read and synchronization access used to identify the storage root.
	restore := denyI95BackupAccess(t, dir, "(WD,AD)", 0o500)
	if _, err := resolvedBackupPath(dir); err != nil {
		t.Fatalf("read-only backup storage did not allow layout verification: %v", err)
	}
	if probe, err := os.MkdirTemp(dir, ".write-probe-"); !errors.Is(err, os.ErrPermission) {
		if err == nil {
			_ = os.Remove(probe)
		}
		t.Fatalf("test backup directory did not actually reject new entries: %v", err)
	}
	return restore
}

func denyI95BackupAccess(t *testing.T, path, windowsMask string, unixMode os.FileMode) func() {
	t.Helper()
	var undo func()
	if runtime.GOOS == "windows" {
		user := os.Getenv("USERNAME")
		if user == "" {
			t.Fatal("Windows runner has no USERNAME for its isolated backup directory")
		}
		change := func(args ...string) {
			t.Helper()
			if output, err := exec.CommandContext(t.Context(), "icacls.exe", append([]string{path}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("change isolated backup storage ACL: %v (%s)", err, output)
			}
		}
		change("/deny", user+":"+windowsMask)
		undo = func() {
			// Cleanup can run after the test context has been cancelled.
			if output, err := exec.Command("icacls.exe", path, "/remove:d", user).CombinedOutput(); err != nil {
				t.Errorf("restore isolated backup storage ACL: %v (%s)", err, output)
			}
		}
	} else {
		original, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, unixMode); err != nil {
			t.Fatal(err)
		}
		undo = func() {
			if err := os.Chmod(path, original.Mode().Perm()); err != nil {
				t.Error(err)
			}
		}
	}
	restore := sync.OnceFunc(undo)
	t.Cleanup(restore)
	return restore
}
