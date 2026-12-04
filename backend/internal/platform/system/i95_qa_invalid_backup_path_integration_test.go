package system

import (
	"archive/zip"
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationSystemBackupRejectsDatabasePathUnderFileAndRecovers(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, fixture, "database path recovery source")
	const route = "/api/system/backups"
	originalDB := fixture.service.cfg.DBPath
	blocker := filepath.Join(t.TempDir(), "regular-file")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixture.service.cfg.DBPath = filepath.Join(blocker, "nested", "simo.sqlite")
	failed := fixture.call(t, http.MethodPost, route, nil, http.StatusInternalServerError)
	if !strings.Contains(failed.Body.String(), "无法检查备份数据目录") {
		t.Fatalf("invalid database storage path had no safe operator explanation: %s", failed.Body)
	}
	if entries, err := os.ReadDir(backupDir(fixture.cfg)); err != nil || len(entries) != 0 {
		t.Fatalf("invalid database path created backup state: %v (%v)", entries, err)
	}
	t.Logf("invalid backup native response: status=%d body=%s", failed.Code, failed.Body.String())
	fixture.service.cfg.DBPath = originalDB
	backup := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, http.StatusCreated)).Backup
	if _, err := zip.NewReader(bytes.NewReader(fixture.call(t, http.MethodGet, route+"/"+backup.ID+"/download", nil, http.StatusOK).Body.Bytes()), int64(backup.Size)); err != nil {
		t.Fatalf("restored path did not produce a valid backup: %v", err)
	}
	assertSystemData(t, fixture, "database path recovery source")
	t.Logf("backup retry recovered actual data: id=%s archiveBytes=%d", backup.ID, backup.Size)
}
