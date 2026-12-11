package system

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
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

func TestIntegrationP8RecoveryKeepsCurrentDataWhenTheConfirmedArchiveDisappears(t *testing.T) {
	home := t.TempDir()
	fixture := openSystemFixture(t, home, false)
	const route, confirm = "/api/system/backups", `{"confirm":true}`
	writeSystemData(t, fixture, "保存到另一个磁盘的备份")
	backup := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, 201)).Backup
	portable := fixture.call(t, http.MethodGet, route+"/"+backup.ID+"/download", nil, 200).Body.Bytes()
	writeSystemData(t, fixture, "操作员正在使用的现有数据")
	fixture.call(t, http.MethodPost, route+"/"+backup.ID+"/restore", []byte(confirm), 202)
	if err := os.Remove(filepath.Join(backupDir(fixture.cfg), backup.ID+".zip")); err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	firstRestart := openSystemFixture(t, home, true)
	assertSystemData(t, firstRestart, "操作员正在使用的现有数据")
	state := decodeSystem[systemBackupResponse](t, firstRestart.call(t, http.MethodGet, route, nil, 200))
	if len(state.Backups) != 0 || state.Pending != nil || state.LastResult == nil || state.LastResult.Success ||
		state.LastResult.ID != backup.ID || !strings.Contains(state.LastResult.Error, "备份文件不存在") {
		t.Fatalf("missing file did not leave a clear recovery outcome: %+v", state)
	}
	imported := decodeSystem[systemBackupResponse](t, firstRestart.call(t, http.MethodPost, route+"/import", portable, 201)).Backup
	if imported.ID == backup.ID || !imported.Available {
		t.Fatalf("new operator import must be a separate available backup: %+v", imported)
	}
	state = decodeSystem[systemBackupResponse](t, firstRestart.call(t, http.MethodGet, route, nil, 200))
	if state.Pending != nil {
		t.Fatalf("new import reused the old user's confirmation: %+v", state.Pending)
	}
	firstRestart.call(t, http.MethodPost, route+"/"+imported.ID+"/restore", []byte(confirm), 202)
	if err := firstRestart.db.Close(); err != nil {
		t.Fatal(err)
	}
	secondRestart := openSystemFixture(t, home, true)
	assertSystemData(t, secondRestart, "保存到另一个磁盘的备份")
	state = decodeSystem[systemBackupResponse](t, secondRestart.call(t, http.MethodGet, route, nil, 200))
	if state.Pending != nil || state.LastResult == nil || !state.LastResult.Success || state.LastResult.ID != imported.ID {
		t.Fatalf("a newly approved import was not restored on restart: %+v", state)
	}
}

func TestIntegrationP8RestorationDoesNotSwapDataUntilThePreparedJournalCanBePublished(t *testing.T) {
	home := t.TempDir()
	fixture := openSystemFixture(t, home, false)
	const route, confirm = "/api/system/backups", `{"confirm":true}`
	writeSystemData(t, fixture, "备份文件与数据库内容")
	backup := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, 201)).Backup
	writeSystemData(t, fixture, "等待正式提交的当前数据")
	fixture.call(t, http.MethodPost, route+"/"+backup.ID+"/restore", []byte(confirm), 202)
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(backupDir(fixture.cfg), "recovery.json")
	protected := filepath.Join(journal, "owner-note.txt")
	recovery := NewRecovery(fixture.cfg)
	recovery.snapshotLocked = func(ctx context.Context, source, target string) error {
		if err := sqlite.SnapshotLocked(ctx, source, target); err != nil {
			return err
		}
		// Delay the real filesystem failure until after the original generation
		// has a complete durable rollback image.
		if err := os.Mkdir(journal, 0o700); err != nil {
			return err
		}
		return os.WriteFile(protected, []byte("preserve existing owner data"), 0o600)
	}
	db, err := sqlite.OpenWithMaintenance(fixture.cfg.DBPath, func(path string) error {
		return recovery.Prepare(t.Context(), path)
	}, recovery.RollbackUncommitted)
	if err == nil || db != nil {
		t.Fatalf("startup accepted an unwritable recovery journal: db=%v error=%v", db, err)
	}
	if entries, err := filepath.Glob(filepath.Join(home, ".*.simo-*-new")); err != nil || len(entries) != 0 {
		t.Fatalf("an unpublished candidate left prepared files: %v (%v)", entries, err)
	}
	if bytes, err := os.ReadFile(protected); err != nil || string(bytes) != "preserve existing owner data" {
		t.Fatalf("failed journal write touched existing files: %q (%v)", bytes, err)
	}
	unchanged := openSystemFixture(t, home, false)
	assertSystemData(t, unchanged, "等待正式提交的当前数据")
	state := decodeSystem[systemBackupResponse](t, unchanged.call(t, http.MethodGet, route, nil, 200))
	if state.Pending == nil || state.Pending.ID != backup.ID || state.LastResult != nil || len(state.Backups) != 2 ||
		!state.Backups[0].Available || !state.Backups[1].Available {
		t.Fatalf("failed staged write did not preserve the confirmation and complete archives: %+v", state)
	}
	if err := unchanged.db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(journal, journal+".preserved"); err != nil {
		t.Fatal(err)
	}
	success := openSystemFixture(t, home, true)
	assertSystemData(t, success, "备份文件与数据库内容")
	state = decodeSystem[systemBackupResponse](t, success.call(t, http.MethodGet, route, nil, 200))
	if state.Pending != nil || state.LastResult == nil || !state.LastResult.Success || state.LastResult.ID != backup.ID {
		t.Fatalf("repair did not retry and commit the originally confirmed restore: %+v", state)
	}
}

func TestIntegrationP8RestoreConfirmsOnlyTheArchiveInspectedBeforeVerification(t *testing.T) {
	home := t.TempDir()
	fixture := openSystemFixture(t, home, false)
	const route, confirm = "/api/system/backups", `{"confirm":true}`
	backup := func(value string) (backupSummary, []byte) {
		t.Helper()
		writeSystemData(t, fixture, value)
		entry := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, 201)).Backup
		return entry, fixture.call(t, http.MethodGet, route+"/"+entry.ID+"/download", nil, 200).Body.Bytes()
	}
	selected, original := backup("operator's selected snapshot")
	_, replacement := backup("different but valid snapshot")
	writeSystemData(t, fixture, "newer data remains active")
	archivePath := filepath.Join(backupDir(fixture.cfg), selected.ID+".zip")
	restore := route + "/" + selected.ID + "/restore"
	if err := os.WriteFile(archivePath, p8AlterWorkspaceMember(t, original), 0o600); err != nil {
		t.Fatal(err)
	}
	invalid := fixture.call(t, http.MethodPost, restore, []byte(confirm), 400)
	if !strings.Contains(invalid.Body.String(), "备份校验失败") || !strings.Contains(invalid.Body.String(), "workspace/value.txt") {
		t.Fatalf("valid manifest concealed a changed file: %s", invalid.Body.String())
	}
	if state := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, 200)); state.Pending != nil {
		t.Fatalf("damaged data was scheduled for recovery: %+v", state.Pending)
	}
	if err := os.WriteFile(archivePath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	verify := fixture.service.verifyArchive
	var changed bool
	fixture.service.verifyArchive = func(ctx context.Context, archive, scratch string) (string, error) {
		if filepath.Base(archive) != selected.ID+".zip" {
			t.Fatalf("unexpected archive verification target %q", archive)
		}
		if err := os.WriteFile(archive, replacement, 0o600); err != nil {
			return "", err
		}
		changed = true
		return verify(ctx, archive, scratch)
	}
	denied := fixture.call(t, http.MethodPost, restore, []byte(confirm), 409)
	if !changed || !strings.Contains(denied.Body.String(), "backup_contents_changed") {
		t.Fatalf("a second valid archive raced past the operator's selection: %s", denied.Body.String())
	}
	state := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, 200))
	if state.Pending != nil || len(state.Backups) != 2 {
		t.Fatalf("rejected verification altered available recovery: %+v", state)
	}
	assertSystemData(t, fixture, "newer data remains active")
	if entries, err := os.ReadDir(backupDir(fixture.cfg)); err != nil || len(entries) != 2 {
		t.Fatalf("rejected verification retained private files: %v (%v)", entries, err)
	}
	fixture.service.verifyArchive = verify
	if err := os.WriteFile(archivePath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	fixture.call(t, http.MethodPost, restore, []byte(confirm), 202)
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := openSystemFixture(t, home, true)
	assertSystemData(t, restarted, "operator's selected snapshot")
}

func p8AlterWorkspaceMember(t *testing.T, original []byte) []byte {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(original), int64(len(original)))
	if err != nil {
		t.Fatal(err)
	}
	var altered bytes.Buffer
	writer := zip.NewWriter(&altered)
	var changed bool
	for _, file := range reader.File {
		if file.Name != "workspace/value.txt" {
			if err := writer.Copy(file); err != nil {
				t.Fatal(err)
			}
			continue
		}
		entry, err := writer.Create(file.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(bytes.Repeat([]byte{'x'}, int(file.UncompressedSize64))); err != nil {
			t.Fatal(err)
		}
		changed = true
	}
	if err := writer.Close(); err != nil || !changed {
		t.Fatalf("fixture could not alter a real workspace member: %t (%v)", changed, err)
	}
	return altered.Bytes()
}

func TestIntegrationP8RecoveryRechecksTheEntireArchiveAfterConfirmation(t *testing.T) {
	for _, scenario := range []struct {
		name  string
		alter func(*testing.T, []byte) []byte
	}{
		{"unreadable_archive", func(_ *testing.T, _ []byte) []byte { return []byte("incomplete portable archive") }},
		{"unverified_file", p8AlterWorkspaceMember},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			home := t.TempDir()
			fixture := openSystemFixture(t, home, false)
			const route, confirm = "/api/system/backups", `{"confirm":true}`
			writeSystemData(t, fixture, "original backup data")
			archive := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, http.StatusCreated)).Backup
			archivePath := filepath.Join(backupDir(fixture.cfg), archive.ID+".zip")
			restorePath := route + "/" + archive.ID + "/restore"
			original := fixture.call(t, http.MethodGet, route+"/"+archive.ID+"/download", nil, http.StatusOK).Body.Bytes()
			writeSystemData(t, fixture, "current data which must survive")
			fixture.call(t, http.MethodPost, restorePath, []byte(confirm), http.StatusAccepted)
			if err := fixture.db.Close(); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(archivePath, scenario.alter(t, original), 0600); err != nil {
				t.Fatal(err)
			}

			started := openSystemFixture(t, home, true)
			assertSystemData(t, started, "current data which must survive")
			state := decodeSystem[systemBackupResponse](t, started.call(t, http.MethodGet, route, nil, http.StatusOK))
			if state.Pending != nil || state.LastResult == nil || state.LastResult.ID != archive.ID || state.LastResult.Success ||
				state.LastResult.Error == "" || len(state.Backups) != 1 {
				t.Fatalf("startup did not publish a failed restore, or published a rollback it never needed: %+v", state)
			}
			if scenario.name == "unverified_file" && !strings.Contains(state.LastResult.Error, "workspace/value.txt") {
				t.Fatalf("startup did not verify the archived file against the selected manifest: %+v", state.LastResult)
			}
			if err := os.WriteFile(archivePath, original, 0600); err != nil {
				t.Fatal(err)
			}
			started.call(t, http.MethodPost, restorePath, []byte(confirm), http.StatusAccepted)
			if err := started.db.Close(); err != nil {
				t.Fatal(err)
			}
			restarted := openSystemFixture(t, home, true)
			assertSystemData(t, restarted, "original backup data")
			state = decodeSystem[systemBackupResponse](t, restarted.call(t, http.MethodGet, route, nil, http.StatusOK))
			if state.Pending != nil || state.LastResult == nil || !state.LastResult.Success || state.LastResult.ID != archive.ID || len(state.Backups) != 2 {
				t.Fatalf("the repaired archive did not restore after a new confirmation: %+v", state)
			}
		})
	}
}

func TestIntegrationP8RecoveryRequiresTheDatabaseLayoutAndSchemaTheOperatorConfirmed(t *testing.T) {
	home := t.TempDir()
	fixture := openSystemFixture(t, home, false)
	const backups, confirm = "/api/system/backups", `{"confirm":true}`
	setInstalledSchema := func(f systemFixture, version int) {
		t.Helper()
		if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(t.Context(), "DELETE FROM schema_migrations WHERE module='fixture-review'"); err != nil {
				return err
			}
			_, err := tx.ExecContext(t.Context(), "INSERT INTO schema_migrations(module, version) VALUES ('fixture-review', ?)", version)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	setInstalledSchema(fixture, 2)
	writeSystemData(t, fixture, "archived data in the originally approved layout")
	selected := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, backups, nil, 201)).Backup
	route := backups + "/" + selected.ID + "/restore"
	writeSystemData(t, fixture, "active data in the originally approved layout")
	fixture.call(t, http.MethodPost, route, []byte(confirm), 202)
	stop := func(db *sqlite.DB) {
		t.Helper()
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	stop(fixture.db)

	differentDB := filepath.Join(home, "secondary.sqlite")
	secondary, err := sqlite.Open(differentDB)
	if err != nil {
		t.Fatal(err)
	}
	if err := secondary.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), "CREATE TABLE original_note(value TEXT); INSERT INTO original_note VALUES ('unrelated data')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	stop(secondary)
	recovery := NewRecovery(fixture.cfg)
	blocked, err := sqlite.OpenAfterLock(differentDB, func(path string) error { return recovery.Apply(t.Context(), path) })
	if err == nil || blocked != nil || !strings.Contains(err.Error(), "属于其他数据库") {
		if blocked != nil {
			stop(blocked)
		}
		t.Fatalf("confirmation followed a different database path: %v", err)
	}
	pendingPath := filepath.Join(backupDir(fixture.cfg), "pending.json")
	if pending, err := readLocalJSON[pendingBackup](pendingPath); err != nil || pending == nil || pending.ID != selected.ID {
		t.Fatalf("the unrelated database consumed the original confirmation: %+v (%v)", pending, err)
	}
	secondary, err = sqlite.Open(differentDB)
	if err != nil {
		t.Fatal(err)
	}
	var note string
	if err := secondary.QueryRow(t.Context(), "SELECT value FROM original_note").Scan(&note); err != nil || note != "unrelated data" {
		t.Fatalf("misdirected startup touched unrelated database contents: %q (%v)", note, err)
	}
	stop(secondary)

	changed := fixture.cfg
	changed.WorkspaceDir = t.TempDir()
	movedFile := filepath.Join(changed.WorkspaceDir, "value.txt")
	if err := os.WriteFile(movedFile, []byte("other configured workspace"), 0600); err != nil {
		t.Fatal(err)
	}
	recovery = NewRecovery(changed)
	current, err := sqlite.OpenAfterLock(changed.DBPath, func(path string) error { return recovery.Apply(t.Context(), path) })
	if err != nil {
		t.Fatal(err)
	}
	if moved, err := os.ReadFile(movedFile); err != nil || string(moved) != "other configured workspace" {
		t.Fatalf("confirmation followed another workspace: %q (%v)", moved, err)
	}
	stop(current)
	assertOutcome := func(f systemFixture, wantData, failure string, backupsCount int) {
		t.Helper()
		assertSystemData(t, f, wantData)
		state := decodeSystem[systemBackupResponse](t, f.call(t, http.MethodGet, backups, nil, 200))
		if state.LastResult == nil || state.LastResult.ID != selected.ID || state.Pending != nil || len(state.Backups) != backupsCount ||
			state.LastResult.Success != (failure == "") || !strings.Contains(state.LastResult.Error, failure) {
			t.Fatalf("maintenance did not publish the corresponding durable outcome: %+v", state)
		}
	}
	fixture = openSystemFixture(t, home, true)
	assertOutcome(fixture, "active data in the originally approved layout", "目录自确认恢复以来已变化", 1)
	fixture.call(t, http.MethodPost, route, []byte(confirm), 202)
	setInstalledSchema(fixture, 1)
	stop(fixture.db)

	fixture = openSystemFixture(t, home, true)
	assertOutcome(fixture, "active data in the originally approved layout", "fixture-review", 1)
	if _, err := os.Stat(pendingPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a rejected schema-dependent restore remained active: %v", err)
	}
	fixture.call(t, http.MethodPost, route, []byte(confirm), 409)
	setInstalledSchema(fixture, 2)
	fixture.call(t, http.MethodPost, route, []byte(confirm), 202)
	stop(fixture.db)
	assertOutcome(openSystemFixture(t, home, true), "archived data in the originally approved layout", "", 2)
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
