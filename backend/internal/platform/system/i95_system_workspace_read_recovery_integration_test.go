package system

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestIntegrationSystemBackupRetriesAfterWorkspaceFileReadIsRestored(t *testing.T) {
	if runtime.GOOS != "windows" && os.Geteuid() == 0 {
		t.Skip("workspace file read denial requires a non-root Unix account")
	}
	fixture := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, fixture, "workspace read recovery")
	const route = "/api/system/backups"
	workspaceFile := filepath.Join(fixture.cfg.WorkspaceDir, "value.txt")
	restoreRead := denyI95BackupAccess(t, workspaceFile, "(RD)", 0)
	failed := fixture.call(t, http.MethodPost, route, nil, http.StatusInternalServerError)
	if !strings.Contains(failed.Body.String(), "backup_failed") || !strings.Contains(failed.Body.String(), "生成备份失败") {
		t.Fatalf("unreadable workspace file did not produce a safe backup error: %s", failed.Body)
	}
	listing := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, http.StatusOK))
	if len(listing.Backups) != 0 {
		t.Fatalf("failed snapshot published partial backup metadata: %+v", listing.Backups)
	}
	entries, err := os.ReadDir(backupDir(fixture.cfg))
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed snapshot left temporary archives or work directories: %v (%v)", entries, err)
	}
	t.Logf("actual workspace read denial and clean backup inventory: status=%d body=%s", failed.Code, failed.Body.String())
	restoreRead()

	backup := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, http.StatusCreated)).Backup
	if !backup.Available {
		t.Fatalf("retry after restoring file access did not publish a usable backup: %+v", backup)
	}
	download := fixture.call(t, http.MethodGet, route+"/"+backup.ID+"/download", nil, http.StatusOK)
	archive, err := zip.NewReader(bytes.NewReader(download.Body.Bytes()), int64(download.Body.Len()))
	if err != nil {
		t.Fatalf("repaired backup is not a ZIP archive: %v", err)
	}
	for _, file := range archive.File {
		if file.Name != "workspace/value.txt" {
			continue
		}
		body, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		contents, readErr := io.ReadAll(body)
		closeErr := body.Close()
		if readErr != nil || closeErr != nil || string(contents) != "workspace read recovery" {
			t.Fatalf("archive did not retain the recovered workspace file: %q (%v; %v)", contents, readErr, closeErr)
		}
		assertSystemData(t, fixture, "workspace read recovery")
		t.Logf("read access repaired: backup=%s archiveUserFileBytes=%d", backup.ID, len(contents))
		return
	}
	t.Fatal("repaired archive omitted the previously unreadable user file")
}
