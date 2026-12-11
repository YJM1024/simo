package system

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"simo/internal/core/eventlog"
	"simo/internal/core/store"
	"simo/internal/platform/sqlite"
)

func TestIntegrationP8ConfirmationAndCancellationCanRecoverFromBlockedPendingStorage(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	const endpoint, confirm = "/api/system/backups", `{"confirm":true}`
	writeSystemData(t, fixture, "live across staging failure")
	created := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, endpoint, nil, 201)).Backup
	restore := endpoint + "/" + created.ID + "/restore"
	file := filepath.Join(backupDir(fixture.cfg), "pending.json")
	marker := filepath.Join(file, "local-owner-note.txt")
	blockState := func() error {
		if err := os.Mkdir(file, 0700); err != nil {
			return err
		}
		return os.WriteFile(marker, []byte("preserve operator-owned file"), 0600)
	}
	originalVerify := fixture.service.verifyArchive
	fixture.service.verifyArchive = func(ctx context.Context, path, directory string) (string, error) {
		identity, err := originalVerify(ctx, path, directory)
		if err != nil {
			return "", err
		}
		return identity, blockState()
	}
	failed := fixture.call(t, http.MethodPost, restore, []byte(confirm), 500)
	if !strings.Contains(failed.Body.String(), "登记恢复操作失败") {
		t.Fatalf("operator received the wrong confirmation failure: %s", failed.Body)
	}
	assertPreserved := func() {
		t.Helper()
		if raw, err := os.ReadFile(marker); err != nil || string(raw) != "preserve operator-owned file" {
			t.Fatalf("failed maintenance touched the existing path: %q (%v)", raw, err)
		}
		assertSystemData(t, fixture, "live across staging failure")
	}
	assertPreserved()
	failed = fixture.call(t, http.MethodDelete, endpoint+"/pending", nil, 500)
	if !strings.Contains(failed.Body.String(), "取消恢复操作失败") {
		t.Fatalf("operator received the wrong cancellation failure: %s", failed.Body)
	}
	assertPreserved()
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	fixture.service.verifyArchive = originalVerify
	fixture.call(t, http.MethodPost, restore, []byte(confirm), 202)
	fixture.call(t, http.MethodPost, restore, []byte(confirm), 202)
	state := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, endpoint, nil, 200))
	if state.Pending == nil || state.Pending.ID != created.ID || len(state.Backups) != 1 {
		t.Fatalf("repair and retry did not leave exactly one verified confirmation: %+v", state)
	}
	fixture.call(t, http.MethodDelete, endpoint+"/pending", nil, 200)
	state = decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, endpoint, nil, 200))
	if state.Pending != nil || len(state.Backups) != 1 {
		t.Fatalf("ordinary cancellation removed or duplicated the verified backup: %+v", state)
	}
	var staged, cancelled int
	if err := fixture.db.QueryRow(t.Context(), `SELECT
		count(CASE WHEN json_extract(payload,'$.action')='backup.restore' THEN 1 END),
		count(CASE WHEN json_extract(payload,'$.action')='backup.cancel' THEN 1 END)
		FROM events WHERE type='system.backup.staged'`).Scan(&staged, &cancelled); err != nil || staged != 1 || cancelled != 1 {
		t.Fatalf("failed and repeated confirmation changed audit count: %d staged, %d cancelled (%v)", staged, cancelled, err)
	}
}

func TestIntegrationP8RuntimeLogKeepsLongRedactedMessagesReadable(t *testing.T) {
	f := openSystemFixture(t, t.TempDir(), false)
	const endpoint = "/api/system/logs"
	if empty := f.call(t, http.MethodGet, endpoint, nil, 200); !strings.Contains(empty.Body.String(), `"entries":[]`) {
		t.Fatalf("an inactive collector did not return an empty page: %s", empty.Body)
	}

	const secret = "fixture-credential"
	registry := NewRuntimeLogs(secret)
	f.service.SetRuntimeLogs(registry)
	logger := registry.Attach(slog.New(slog.NewTextHandler(io.Discard, nil)))
	logger.Warn(secret + strings.Repeat("账", 400))
	page := decodeSystem[struct {
		Entries []runtimeLogEntry `json:"entries"`
	}](t, f.call(t, http.MethodGet, endpoint, nil, 200))
	if len(page.Entries) != 1 || !strings.HasPrefix(page.Entries[0].Message, "[redacted]") ||
		strings.Contains(page.Entries[0].Message, secret) || !utf8.ValidString(page.Entries[0].Message) ||
		utf8.RuneCountInString(page.Entries[0].Message) != 300 {
		t.Fatalf("the bounded runtime page leaked a secret or damaged Unicode text: %+v", page)
	}
}

func TestIntegrationP8MovedBackupVolumeReturnsItsOriginalArchiveWhenRestored(t *testing.T) {
	f := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, f, "active sqlite and workspace")
	f.cfg.Home = filepath.Join(t.TempDir(), "configured-backup-volume")
	if err := os.Mkdir(f.cfg.Home, 0700); err != nil {
		t.Fatal(err)
	}
	f.service = New(f.cfg, f.db, eventlog.New(store.New(f.db)))
	f.mux = http.NewServeMux()
	f.service.Register(f.mux)
	const backups = "/api/system/backups"
	created := decodeSystem[systemBackupResponse](t, f.call(t, http.MethodPost, backups, nil, 201)).Backup
	download := backups + "/" + created.ID + "/download"
	expected := f.call(t, http.MethodGet, download, nil, 200).Body.Bytes()

	displaced := f.cfg.Home + "-displaced"
	if err := os.Rename(f.cfg.Home, displaced); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{backups, download} {
		response := f.call(t, http.MethodGet, path, nil, http.StatusInternalServerError)
		if !strings.Contains(response.Body.String(), "无法访问备份目录") || response.Header().Get("Content-Disposition") != "" {
			t.Fatalf("unmounted storage returned a successful inventory or download: %s", response.Body)
		}
	}
	assertSystemData(t, f, "active sqlite and workspace")
	if err := os.Rename(displaced, f.cfg.Home); err != nil {
		t.Fatal(err)
	}
	state := decodeSystem[systemBackupResponse](t, f.call(t, http.MethodGet, backups, nil, 200))
	if len(state.Backups) != 1 || !state.Backups[0].Available || state.Backups[0].ID != created.ID || state.Pending != nil {
		t.Fatalf("restoring the volume lost the validated archive: %+v", state)
	}
	if recovered := f.call(t, http.MethodGet, download, nil, 200).Body.Bytes(); !bytes.Equal(recovered, expected) {
		t.Fatal("reconnecting backup storage changed the existing archive")
	}
}

func TestIntegrationP8PendingRestoreRepairsAMissingDatabase(t *testing.T) {
	home := t.TempDir()
	fixture := openSystemFixture(t, home, false)
	const backups = "/api/system/backups"
	writeSystemData(t, fixture, "recoverable project")
	created := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, backups, nil, 201)).Backup
	download := backups + "/" + created.ID + "/download"
	archive := fixture.call(t, http.MethodGet, download, nil, 200).Body.Bytes()
	writeSystemData(t, fixture, "later project data")
	fixture.call(t, http.MethodPost, backups+"/"+created.ID+"/restore", []byte(`{"confirm":true}`), 202)
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	displaced := filepath.Join(t.TempDir(), "displaced.sqlite")
	if err := os.Rename(fixture.cfg.DBPath, displaced); err != nil {
		t.Fatal(err)
	}

	restarted := openSystemFixture(t, home, true)
	assertSystemData(t, restarted, "recoverable project")
	reply := decodeSystem[systemBackupResponse](t, restarted.call(t, http.MethodGet, backups, nil, 200))
	if reply.Pending != nil || reply.LastResult == nil || !reply.LastResult.Success ||
		reply.LastResult.ID != created.ID || len(reply.Backups) != 1 || reply.Backups[0].ID != created.ID {
		t.Fatalf("restoring a missing database changed the archive inventory or did not commit: %+v", reply)
	}
	if rebuilt := restarted.call(t, http.MethodGet, download, nil, 200).Body.Bytes(); !bytes.Equal(archive, rebuilt) {
		t.Fatal("the restore changed the verified backup archive")
	}
	original, err := sqlite.Open(displaced)
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	var value string
	if err := original.QueryRow(t.Context(), "SELECT body FROM notes WHERE id=1").Scan(&value); err != nil || value != "later project data" {
		t.Fatalf("restore lost the displaced database contents: %q (%v)", value, err)
	}
}

func TestIntegrationP8RecoveryKeepsLiveDataIfCandidateMetadataFailsAtStartup(t *testing.T) {
	current := openSystemFixture(t, t.TempDir(), false)
	candidate := openSystemFixture(t, t.TempDir(), false)
	const backups = "/api/system/backups"
	const startupError = "candidate metadata is temporarily unwritable"
	writeSystemData(t, current, "original operator data")
	writeSystemData(t, candidate, "verified but unstartable candidate")
	if err := candidate.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `CREATE TRIGGER refuse_platform_metadata BEFORE INSERT ON schema_migrations
			WHEN NEW.module='__platform__'
			BEGIN SELECT RAISE(ABORT, 'candidate metadata is temporarily unwritable'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	exported := decodeSystem[systemBackupResponse](t, candidate.call(t, http.MethodPost, backups, nil, 201)).Backup
	archive := candidate.call(t, http.MethodGet, backups+"/"+exported.ID+"/download", nil, 200).Body.Bytes()
	imported := decodeSystem[systemBackupResponse](t, current.call(t, http.MethodPost, backups+"/import", archive, 201)).Backup
	current.call(t, http.MethodPost, backups+"/"+imported.ID+"/restore", []byte(`{"confirm":true}`), 202)
	if err := current.db.Close(); err != nil {
		t.Fatal(err)
	}

	recovery := NewRecovery(current.cfg)
	prepared := false
	db, err := sqlite.OpenWithMaintenance(current.cfg.DBPath, func(path string) error {
		if err := recovery.Prepare(t.Context(), path); err != nil {
			return err
		}
		prepared = true
		return nil
	}, recovery.RollbackUncommitted)
	if db != nil {
		_ = db.Close()
	}
	if db != nil || !prepared || err == nil || !strings.Contains(err.Error(), startupError) {
		t.Fatalf("the prepared candidate was accepted or rejected before metadata initialization: db=%v prepared=%v err=%v", db, prepared, err)
	}

	reopened := openSystemFixture(t, current.cfg.Home, true)
	assertSystemData(t, reopened, "original operator data")
	response := decodeSystem[systemBackupResponse](t, reopened.call(t, http.MethodGet, backups, nil, 200))
	if response.Pending != nil || response.LastResult == nil || response.LastResult.ID != imported.ID || response.LastResult.Success ||
		!strings.Contains(response.LastResult.Error, "已保留原数据") {
		t.Fatalf("metadata failure did not produce the operator's actual recovery receipt: %+v", response)
	}
	if actual := reopened.call(t, http.MethodGet, backups+"/"+imported.ID+"/download", nil, 200).Body.Bytes(); !bytes.Equal(actual, archive) {
		t.Fatal("failed startup modified the imported archive")
	}
}

func TestIntegrationP8RestoreStorageFailuresKeepCurrentDataAndAllowVerifiedRetry(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		interrupt func(*Recovery)
	}{
		{"verified image displaced", func(recovery *Recovery) {
			verify := recovery.verifyArchive
			recovery.verifyArchive = func(ctx context.Context, archive, stage string) (string, error) {
				id, err := verify(ctx, archive, stage)
				if err != nil {
					return "", err
				}
				return id, os.Rename(filepath.Join(stage, "simo.db"), filepath.Join(stage, "displaced.db"))
			}
		}},
		{"verified workspace path blocked", func(recovery *Recovery) {
			verify := recovery.verifyArchive
			recovery.verifyArchive = func(ctx context.Context, archive, stage string) (string, error) {
				id, err := verify(ctx, archive, stage)
				if err != nil {
					return "", err
				}
				workspace := filepath.Join(stage, "workspace")
				if err := os.Rename(workspace, filepath.Join(stage, "displaced-workspace")); err != nil {
					return "", err
				}
				return id, os.WriteFile(workspace, []byte("storage obstruction"), 0600)
			}
		}},
		{"rollback snapshot path blocked", func(recovery *Recovery) {
			snapshot := recovery.snapshotLocked
			recovery.snapshotLocked = func(ctx context.Context, source, output string) error {
				if err := os.Mkdir(output, 0700); err != nil {
					return err
				}
				return snapshot(ctx, source, output)
			}
		}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			home := t.TempDir()
			fixture := openSystemFixture(t, home, false)
			const backups, confirm = "/api/system/backups", `{"confirm":true}`
			writeSystemData(t, fixture, "archive data")
			backup := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, backups, nil, 201)).Backup
			writeSystemData(t, fixture, "active data before restore")
			restore := backups + "/" + backup.ID + "/restore"
			download := backups + "/" + backup.ID + "/download"
			archive := fixture.call(t, http.MethodGet, download, nil, 200).Body.Bytes()
			fixture.call(t, http.MethodPost, restore, []byte(confirm), 202)
			if err := fixture.db.Close(); err != nil {
				t.Fatal(err)
			}
			recovery := NewRecovery(fixture.cfg)
			scenario.interrupt(recovery)
			active, err := sqlite.OpenAfterLock(fixture.cfg.DBPath, func(path string) error {
				return recovery.Apply(t.Context(), path)
			})
			if err != nil {
				t.Fatalf("the failed restore blocked startup with the original database: %v", err)
			}
			t.Cleanup(func() { _ = active.Close() })
			events := eventlog.New(store.New(active))
			if err := recovery.Record(t.Context(), events); err != nil {
				t.Fatal(err)
			}
			fixture.db, fixture.service = active, New(fixture.cfg, active, events)
			fixture.mux = http.NewServeMux()
			fixture.service.Register(fixture.mux)
			assertSystemData(t, fixture, "active data before restore")
			result := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, backups, nil, 200))
			if result.Pending != nil || result.LastResult == nil || result.LastResult.Success || result.LastResult.ID != backup.ID ||
				len(result.Backups) != 1 || result.Backups[0].ID != backup.ID {
				t.Fatalf("failed preparation changed the public archive inventory or lacked a failure result: %+v", result)
			}
			if saved := fixture.call(t, http.MethodGet, download, nil, 200).Body.Bytes(); !bytes.Equal(saved, archive) {
				t.Fatal("failed preparation changed the confirmed archive")
			}
			for _, directory := range []string{home, filepath.Join(home, "backups")} {
				entries, err := os.ReadDir(directory)
				if err != nil {
					t.Fatal(err)
				}
				for _, child := range entries {
					if strings.HasPrefix(child.Name(), ".") {
						t.Fatalf("failed preparation left private recovery files behind: %s", child.Name())
					}
				}
			}
			fixture.call(t, http.MethodPost, restore, []byte(confirm), 202)
			if err := active.Close(); err != nil {
				t.Fatal(err)
			}
			retried := openSystemFixture(t, home, true)
			assertSystemData(t, retried, "archive data")
			result = decodeSystem[systemBackupResponse](t, retried.call(t, http.MethodGet, backups, nil, 200))
			if result.Pending != nil || result.LastResult == nil || !result.LastResult.Success || result.LastResult.ID != backup.ID {
				t.Fatalf("the verified archive could not be restored after repair: %+v", result)
			}
		})
	}
}

func TestIntegrationP8AuditFailsCleanlyAndRecoversWhenAStoredEventIsUnreadable(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	actual, err := fixture.service.appendEvent(t.Context(), eventlog.TypeToolCall, map[string]string{
		"tool": "read", "sessionId": "main", "decision": "allow", "risk": "R0",
	})
	if err != nil {
		t.Fatal(err)
	}
	sqlChange := func(statements ...string) {
		t.Helper()
		if err := fixture.db.Write(t.Context(), func(tx *sql.Tx) error {
			for _, query := range statements {
				if _, err := tx.ExecContext(t.Context(), query); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	const route = "/api/system/audit"
	sqlChange("ALTER TABLE events RENAME TO preserved_events",
		`CREATE VIEW events AS SELECT 'unreadable fixture id' AS id, at, type, payload FROM preserved_events`)
	failed := fixture.call(t, http.MethodGet, route, nil, 500)
	if strings.Contains(failed.Body.String(), "unreadable fixture id") || !strings.Contains(failed.Body.String(), "读取审计日志失败") {
		t.Fatalf("audit did not report the unavailable history safely: %s", failed.Body)
	}
	sqlChange("DROP VIEW events", "ALTER TABLE preserved_events RENAME TO events")
	recovered := decodeSystem[struct{ Events []auditEvent }](t, fixture.call(t, http.MethodGet, route, nil, 200))
	if len(recovered.Events) != 1 || recovered.Events[0].ID != actual.ID || recovered.Events[0].Tool != "read" ||
		recovered.Events[0].SessionID != "main" || recovered.Events[0].Result != "allow" {
		t.Fatalf("schema repair lost the original durable audit event: %+v", recovered)
	}
}

func TestIntegrationP8AuditCanRepairAnUnreadableRecoveryReceiptWithoutDuplicatingIt(t *testing.T) {
	home := t.TempDir()
	fixture := openSystemFixture(t, home, false)
	const backups = "/api/system/backups"
	writeSystemData(t, fixture, "saved ledger")
	backup := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, backups, nil, 201)).Backup
	writeSystemData(t, fixture, "updated ledger")
	fixture.call(t, http.MethodPost, backups+"/"+backup.ID+"/restore", []byte(`{"confirm":true}`), 202)
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := openSystemFixture(t, home, true)
	assertSystemData(t, restarted, "saved ledger")
	path := filepath.Join(backupDir(restarted.cfg), "last-result.json")
	committed := mustRead(t, path)
	audit := eventlog.New(store.New(restarted.db))
	count := func() {
		t.Helper()
		var receipts int
		if err := restarted.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM events
			WHERE type=? AND json_extract(payload,'$.action')='backup.restore'`, eventlog.TypeBackupApplied).Scan(&receipts); err != nil || receipts != 1 {
			t.Fatalf("expected one durable restore audit, got %d (%v)", receipts, err)
		}
	}
	count()

	if err := os.WriteFile(path, []byte(`{"id":`), 0600); err != nil {
		t.Fatal(err)
	}
	restarted.call(t, http.MethodGet, backups, nil, 500)
	if err := NewRecovery(restarted.cfg).Record(t.Context(), audit); err == nil {
		t.Fatal("a truncated receipt was replayed as a valid audit record")
	}
	count()
	if err := writeLocalJSON(path, recoveryResult{ID: backup.ID, Kind: "restore", Success: true, Attempt: "invalid-restoration-id"}); err != nil {
		t.Fatal(err)
	}
	if err := NewRecovery(restarted.cfg).Record(t.Context(), audit); err != nil {
		t.Fatalf("an unrecognized receipt attempt prevented reading existing audit: %v", err)
	}
	count()
	if err := os.WriteFile(path, committed, 0600); err != nil {
		t.Fatal(err)
	}
	if err := NewRecovery(restarted.cfg).Record(t.Context(), audit); err != nil {
		t.Fatal(err)
	}
	count()
	result := decodeSystem[systemBackupResponse](t, restarted.call(t, http.MethodGet, backups, nil, 200))
	if result.Pending != nil || result.LastResult == nil || !result.LastResult.Success || result.LastResult.ID != backup.ID {
		t.Fatalf("repair did not restore the public recovery outcome: %+v", result)
	}
	assertSystemData(t, restarted, "saved ledger")
}

func TestIntegrationP8ExportCancelsDuringPackagingAndKeepsExistingDownloads(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, fixture, "ordinary application data")
	const route = "/api/system/backups"
	prior := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, 201)).Backup
	priorPath := route + "/" + prior.ID + "/download"
	priorZip := fixture.call(t, http.MethodGet, priorPath, nil, 200).Body.String()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	snapshot := fixture.service.backupSnapshot
	var captured bool
	fixture.service.backupSnapshot = func(_ context.Context, target string, consume func() error) error {
		return snapshot(t.Context(), target, func() error {
			captured = true
			cancel()
			return consume()
		})
	}
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:8787"+route, nil)
	request.RemoteAddr = "127.0.0.1:9329"
	failed := httptest.NewRecorder()
	fixture.mux.ServeHTTP(failed, request)
	fixture.service.backupSnapshot = snapshot
	if !captured || failed.Code != http.StatusInternalServerError || !strings.Contains(failed.Body.String(), "context canceled") {
		t.Fatalf("cancelled packaging published a file or never captured SQLite: %t, HTTP %d %s", captured, failed.Code, failed.Body)
	}
	state := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, 200))
	if len(state.Backups) != 1 || state.Backups[0].ID != prior.ID || !state.Backups[0].Available {
		t.Fatalf("aborted packaging changed inventory: %+v", state)
	}
	if entries, err := os.ReadDir(backupDir(fixture.cfg)); err != nil || len(entries) != 1 {
		t.Fatalf("aborted packaging left a staging directory: %v (%v)", entries, err)
	}
	if preserved := fixture.call(t, http.MethodGet, priorPath, nil, 200).Body.String(); preserved != priorZip {
		t.Fatal("aborted export overwrote the already downloaded backup")
	}
	assertSystemData(t, fixture, "ordinary application data")
	retry := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, 201)).Backup
	if !retry.Available || retry.ID == prior.ID {
		t.Fatalf("cancelled backup left the storage lock or archive stuck: %+v", retry)
	}
}

func TestIntegrationP8BackupPublicationRecoversFromPrivateStorageInterruptions(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	const route = "/api/system/backups"
	writeSystemData(t, fixture, "active project data")
	known := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, 201)).Backup
	download := route + "/" + known.ID + "/download"
	original := fixture.call(t, http.MethodGet, download, nil, 200).Body.Bytes()
	parked := t.TempDir()
	verify := fixture.service.verifyArchive
	snapshot := fixture.service.backupSnapshot
	assertInventory := func() {
		t.Helper()
		state := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, 200))
		if len(state.Backups) != 1 || state.Backups[0].ID != known.ID || !state.Backups[0].Available || state.Pending != nil {
			t.Fatalf("a failed operation changed the backup inventory: %+v", state)
		}
		files, err := os.ReadDir(backupDir(fixture.cfg))
		if err != nil || len(files) != 1 || files[0].Name() != known.ID+".zip" {
			t.Fatalf("a failed operation left private storage exposed: %v (%v)", files, err)
		}
		if saved := fixture.call(t, http.MethodGet, download, nil, 200).Body.Bytes(); !bytes.Equal(saved, original) {
			t.Fatal("an unsuccessful backup operation damaged the existing portable file")
		}
		assertSystemData(t, fixture, "active project data")
	}
	fixture.service.backupSnapshot = func(ctx context.Context, target string, consume func() error) error {
		if err := os.Mkdir(target, 0700); err != nil {
			return err
		}
		return snapshot(ctx, target, consume)
	}
	if reply := fixture.call(t, http.MethodPost, route, nil, 500); !strings.Contains(reply.Body.String(), "生成 SQLite 快照失败") {
		t.Fatalf("unavailable snapshot storage was not reported: %s", reply.Body)
	}
	assertInventory()

	fixture.service.backupSnapshot = func(ctx context.Context, target string, consume func() error) error {
		return snapshot(ctx, target, func() error {
			if err := os.Mkdir(filepath.Join(filepath.Dir(target), "backup.zip"), 0700); err != nil {
				return err
			}
			return consume()
		})
	}
	if reply := fixture.call(t, http.MethodPost, route, nil, 500); !strings.Contains(reply.Body.String(), "backup_failed") {
		t.Fatalf("an occupied private archive path did not block publication: %s", reply.Body)
	}
	assertInventory()

	fixture.service.backupSnapshot = func(ctx context.Context, target string, consume func() error) error {
		return snapshot(ctx, target, func() error {
			if err := consume(); err != nil {
				return err
			}
			return os.Rename(filepath.Join(filepath.Dir(target), "backup.zip"), filepath.Join(parked, "unpublished-export.zip"))
		})
	}
	if reply := fixture.call(t, http.MethodPost, route, nil, 500); !strings.Contains(reply.Body.String(), "backup_failed") {
		t.Fatalf("unavailable final export did not report publication failure: %s", reply.Body)
	}
	assertInventory()
	fixture.service.backupSnapshot = snapshot

	for _, obstruction := range []string{"workspace", "simo.db"} {
		fixture.service.verifyArchive = func(ctx context.Context, archive, scratch string) (string, error) {
			if err := os.MkdirAll(scratch, 0700); err != nil {
				return "", err
			}
			if err := os.WriteFile(filepath.Join(scratch, obstruction), []byte("inaccessible extraction path"), 0600); err != nil {
				return "", err
			}
			return verify(ctx, archive, scratch)
		}
		if reply := fixture.call(t, http.MethodPost, route+"/import", original, 400); !strings.Contains(reply.Body.String(), "invalid_backup") {
			t.Fatalf("archive extraction continued using an obstructed %q: %s", obstruction, reply.Body)
		}
		assertInventory()
	}
	fixture.service.verifyArchive = func(ctx context.Context, archive, scratch string) (string, error) {
		identity, err := verify(ctx, archive, scratch)
		if err != nil {
			return "", err
		}
		return identity, os.Rename(archive, filepath.Join(parked, "unpublished-import.zip"))
	}
	if reply := fixture.call(t, http.MethodPost, route+"/import", original, 500); !strings.Contains(reply.Body.String(), "导入备份失败") {
		t.Fatalf("verified import was reported as available without publication: %s", reply.Body)
	}
	assertInventory()
	fixture.service.verifyArchive = verify

	extra := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, 201)).Backup
	imported := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route+"/import", original, 201)).Backup
	if !extra.Available || !imported.Available || extra.ID == known.ID || imported.ID == known.ID || extra.ID == imported.ID {
		t.Fatalf("ordinary retries after storage repair did not produce independent archives: %+v / %+v", extra, imported)
	}
	if restored := fixture.call(t, http.MethodGet, route+"/"+imported.ID+"/download", nil, 200).Body.Bytes(); !bytes.Equal(restored, original) {
		t.Fatal("retry did not publish the exact verified input")
	}
}
