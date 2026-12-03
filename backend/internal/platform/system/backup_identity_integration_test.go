package system

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationP8RecoveryRejectsADifferentValidArchiveReusingTheConfirmedName(t *testing.T) {
	home := t.TempDir()
	fixture := openSystemFixture(t, home, false)
	const base, consent = "/api/system/backups", `{"confirm":true}`
	publish := func(value string) backupSummary {
		t.Helper()
		writeSystemData(t, fixture, value)
		return decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, base, nil, http.StatusCreated)).Backup
	}
	confirmed := publish("用户批准的备份内容")
	replacement := publish("另外一份完整有效的备份")
	replacementBytes := fixture.call(t, http.MethodGet, base+"/"+replacement.ID+"/download", nil, http.StatusOK).Body.Bytes()
	writeSystemData(t, fixture, "确认后仍在使用的当前数据")
	selected := base + "/" + confirmed.ID + "/restore"
	staged := fixture.call(t, http.MethodPost, selected, []byte(consent), http.StatusAccepted)
	if strings.Contains(staged.Body.String(), "archiveIdentity") {
		t.Fatalf("stage exposed internal archive verification state: %s", staged.Body.String())
	}
	if err := os.WriteFile(filepath.Join(backupDir(fixture.cfg), confirmed.ID+".zip"), replacementBytes, 0600); err != nil {
		t.Fatal(err)
	}
	restage := fixture.call(t, http.MethodPost, selected, []byte(consent), http.StatusConflict)
	if !strings.Contains(restage.Body.String(), "backup_contents_changed") {
		t.Fatalf("same-name replacement was rejected for the wrong reason: %s", restage.Body.String())
	}
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	fixture = openSystemFixture(t, home, true)
	assertSystemData(t, fixture, "确认后仍在使用的当前数据")
	state := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, base, nil, http.StatusOK))
	if state.Pending != nil || state.LastResult == nil || state.LastResult.ID != confirmed.ID || state.LastResult.Success ||
		!strings.Contains(state.LastResult.Error, "备份内容自确认以来已变化") || len(state.Backups) != 2 {
		t.Fatalf("replacement was applied or left an unexpected rollback: %+v", state)
	}
	fixture.call(t, http.MethodPost, base+"/"+replacement.ID+"/restore", []byte(consent), http.StatusAccepted)
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	fixture = openSystemFixture(t, home, true)
	assertSystemData(t, fixture, "另外一份完整有效的备份")
	applied := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, base, nil, http.StatusOK))
	if applied.LastResult == nil || applied.LastResult.ID != replacement.ID || !applied.LastResult.Success {
		t.Fatalf("explicit confirmation did not apply the repaired archive: %+v", applied)
	}
}
