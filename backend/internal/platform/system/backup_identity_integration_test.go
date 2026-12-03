package system

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/platform/sqlite"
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

func TestIntegrationP8RecoveryRestoresCurrentGenerationAfterARealDirectorySwapFailure(t *testing.T) {
	home := t.TempDir()
	fixture := openSystemFixture(t, home, false)
	const base, consent = "/api/system/backups", `{"confirm":true}`
	writeSystemData(t, fixture, "原始备份代")
	archive := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, base, nil, http.StatusCreated)).Backup
	writeSystemData(t, fixture, "继续使用的当前代")
	route := base + "/" + archive.ID + "/restore"
	fixture.call(t, http.MethodPost, route, []byte(consent), http.StatusAccepted)
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	recovery := NewRecovery(fixture.cfg)
	snapshot := recovery.snapshotLocked
	var removedCandidate string
	recovery.snapshotLocked = func(ctx context.Context, path, image string) error {
		if err := snapshot(ctx, path, image); err != nil {
			return err
		}
		artifactDirectory := fixture.cfg.ArtifactsDir
		stagingPath := filepath.Join(filepath.Dir(artifactDirectory), "."+filepath.Base(artifactDirectory)+".simo-manual-*-new")
		pending, err := filepath.Glob(stagingPath)
		if err != nil || len(pending) != 1 {
			t.Fatalf("actual recovery did not stage its artifact directory: %v (%v)", pending, err)
		}
		removedCandidate = filepath.Join(t.TempDir(), "unavailable-target")
		return os.Rename(pending[0], removedCandidate)
	}
	db, err := sqlite.OpenWithMaintenance(fixture.cfg.DBPath, func(locked string) error {
		return recovery.Prepare(t.Context(), locked)
	}, recovery.RollbackUncommitted)
	if err != nil {
		t.Fatal(err)
	}
	if removedCandidate == "" {
		t.Fatal("filesystem fault did not happen after obtaining the current database snapshot")
	}
	if err := recovery.Commit(); err != nil {
		t.Fatal(err)
	}
	fixture.db = db
	assertSystemData(t, fixture, "继续使用的当前代")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	fixture = openSystemFixture(t, home, true)
	state := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, base, nil, http.StatusOK))
	if state.LastResult == nil || state.LastResult.ID != archive.ID || state.LastResult.Success || state.LastResult.Error == "" || state.Pending != nil {
		t.Fatalf("filesystem rollback did not publish a clear recovery failure: %+v", state)
	}
	fixture.call(t, http.MethodPost, route, []byte(consent), http.StatusAccepted)
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	fixture = openSystemFixture(t, home, true)
	assertSystemData(t, fixture, "原始备份代")
	applied := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, base, nil, http.StatusOK))
	if applied.LastResult == nil || !applied.LastResult.Success || applied.LastResult.ID != archive.ID || applied.Pending != nil {
		t.Fatalf("healthy retry did not apply the original confirmed archive: %+v", applied)
	}
}

func TestIntegrationP8RecoveryKeepsTheCurrentDatabaseWhenTheCandidateCannotOpen(t *testing.T) {
	home := t.TempDir()
	fixture := openSystemFixture(t, home, false)
	const base, consent = "/api/system/backups", `{"confirm":true}`
	writeSystemData(t, fixture, "原本有效的备份候选")
	backup := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, base, nil, http.StatusCreated)).Backup
	writeSystemData(t, fixture, "候选拒绝后仍可用的当前数据")
	fixture.call(t, http.MethodPost, base+"/"+backup.ID+"/restore", []byte(consent), http.StatusAccepted)
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	recovery := NewRecovery(fixture.cfg)
	prepared := false
	db, err := sqlite.OpenWithMaintenance(fixture.cfg.DBPath, func(locked string) error {
		if err := recovery.Prepare(t.Context(), locked); err != nil {
			return err
		}
		prepared = true
		return os.WriteFile(locked, []byte("candidate storage disappeared during service startup"), 0600)
	}, recovery.RollbackUncommitted)
	if db != nil || err == nil || !prepared {
		t.Fatalf("unreadable candidate was accepted during startup: %v (%v), prepared=%v", db, err, prepared)
	}
	fixture = openSystemFixture(t, home, true)
	assertSystemData(t, fixture, "候选拒绝后仍可用的当前数据")
	result := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, base, nil, http.StatusOK))
	if result.Pending != nil || result.LastResult == nil || result.LastResult.ID != backup.ID || result.LastResult.Success {
		t.Fatalf("startup failed to reconcile the refused candidate: %+v", result)
	}
}
