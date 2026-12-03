package system

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/platform/config"
)

func unitRecoveryConfig(t *testing.T) config.Config {
	t.Helper()
	home := t.TempDir()
	return config.Config{Home: home, DBPath: filepath.Join(home, "simo.db"), WorkspaceDir: filepath.Join(home, "workspace"), ArtifactsDir: filepath.Join(home, "artifacts")}
}

func fixtureBackupArchive(t *testing.T, archive, text string) {
	t.Helper()
	image := filepath.Join(t.TempDir(), "image.db")
	if err := os.WriteFile(image, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := writeBackup(t.Context(), archive, image, nil); err != nil {
		t.Fatal(err)
	}
}

func TestUnitP8RecoveryKeepsTheOriginalWhenPreparedStateCannotBePublished(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	dir, err := ensureBackupDir(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.DBPath, []byte("original database"), 0o600); err != nil {
		t.Fatal(err)
	}
	pending := pendingBackup{Kind: "restore", ID: operationID("manual"), DB: cfg.DBPath}
	pendingPath := filepath.Join(dir, "pending.json")
	if err := writeLocalJSON(pendingPath, pending); err != nil {
		t.Fatal(err)
	}
	journalPath := filepath.Join(dir, "recovery.json")
	fixtureBackupArchive(t, filepath.Join(dir, pending.ID+".zip"), "archive candidate")
	r := NewRecovery(cfg)
	r.verifyArchive = func(_ context.Context, _, extract string) (string, error) {
		return "fixture", os.WriteFile(filepath.Join(extract, "simo.db"), []byte("archive candidate"), 0o600)
	}
	r.verifySchema = func(context.Context, string, string) error { return nil }
	r.snapshotLocked = func(_ context.Context, _, copy string) error {
		if err := os.WriteFile(copy, []byte("rollback of original"), 0o600); err != nil {
			return err
		}
		return os.Mkdir(journalPath, 0o700)
	}
	if err := r.Prepare(t.Context(), cfg.DBPath); err == nil {
		t.Fatal("unable to publish the recovery journal but startup still attempted a swap")
	}
	if got := string(mustRead(t, cfg.DBPath)); got != "original database" || r.active != nil {
		t.Fatalf("failed journal publication mutated the original database: %q", got)
	}
	if files, err := filepath.Glob(filepath.Join(cfg.Home, ".*.simo-*-new")); err != nil || len(files) != 0 {
		t.Fatalf("failed publication abandoned private candidate files: %v (%v)", files, err)
	}
	staged, err := readLocalJSON[pendingBackup](pendingPath)
	if err != nil || staged == nil || staged.ID != pending.ID {
		t.Fatalf("the same confirmed operation could not be retried after repair: %+v (%v)", staged, err)
	}
}

func TestUnitP8CommittedSwapSurvivesARecoveryReceiptWriteFailure(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	dir, err := ensureBackupDir(cfg)
	if err != nil {
		t.Fatal(err)
	}
	resultPath := filepath.Join(dir, "last-result.json")
	if err := os.Mkdir(resultPath, 0o700); err != nil {
		t.Fatal(err)
	}
	r := NewRecovery(cfg)
	items := r.restoreItems(cfg.DBPath)
	journal := &recoveryJournal{
		Pending: pendingBackup{ID: operationID("manual"), DB: cfg.DBPath, Kind: "restore"},
		Token:   operationID("manual"), Existing: make([]bool, len(items)),
	}
	journal.Existing[0] = true
	old := items[0].privatePath(journal.Token, "old")
	if err := os.WriteFile(old, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.DBPath, []byte("verified candidate"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.active = &activeRecovery{dir: dir, items: items, journal: journal}
	if err := r.Commit(); err == nil {
		t.Fatal("unwritable recovery receipt was reported as finalized")
	}
	stored, err := readLocalJSON[recoveryJournal](filepath.Join(dir, "recovery.json"))
	if err != nil || stored == nil || !stored.Committed || stored.Token != journal.Token || r.active != nil {
		t.Fatalf("verified candidate was left ambiguous after the receipt failed: %+v (%v)", stored, err)
	}
	if err := r.RollbackUncommitted(); err != nil || string(mustRead(t, cfg.DBPath)) != "verified candidate" || string(mustRead(t, old)) != "original" {
		t.Fatalf("post-commit cleanup tried to roll back a verified candidate: %v", err)
	}
	if err := os.Remove(resultPath); err != nil {
		t.Fatal(err)
	}
	if err := NewRecovery(cfg).Apply(t.Context(), cfg.DBPath); err != nil {
		t.Fatal(err)
	}
	result, err := readLocalJSON[recoveryResult](resultPath)
	if err != nil || result == nil || !result.Success || result.ID != journal.Pending.ID {
		t.Fatalf("startup did not finalize the committed candidate after repairing storage: %+v (%v)", result, err)
	}
	if got := string(mustRead(t, cfg.DBPath)); got != "verified candidate" {
		t.Fatalf("startup loaded a different database: %q", got)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old private image remained after recording the final outcome: %v", err)
	}
}

func TestUnitSystemVerifiedImportStagesOneRestartWithoutLeakingTheDatabasePath(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	db, _ := openUnitSystemDatabase(t, cfg.DBPath)
	s := New(cfg, db, nil)
	fixture := systemFixture{cfg: cfg, service: s, mux: http.NewServeMux()}
	s.Register(fixture.mux)
	var events []string
	s.appendEvent = func(_ context.Context, event string, _ any) (eventlog.Event, error) {
		events = append(events, event)
		return eventlog.Event{}, nil
	}
	archive := filepath.Join(t.TempDir(), "source.zip")
	fixtureBackupArchive(t, archive, "candidate snapshot")
	bytesOnDisk := mustRead(t, archive)
	archivesVerified := 0
	archiveReplacedDuringVerification := false
	s.verifyArchive = func(_ context.Context, file, extract string) (string, error) {
		archivesVerified++
		if !bytes.Equal(mustRead(t, file), bytesOnDisk) || !filepath.IsAbs(extract) {
			t.Fatalf("backup validation did not receive original archive and private directory: %s %s", file, extract)
		}
		reader, err := zip.OpenReader(file)
		if err != nil {
			return "", err
		}
		defer reader.Close()
		manifest, err := readBackupManifest(reader)
		if err == nil && archiveReplacedDuringVerification {
			return "another verified archive", nil
		}
		return manifest.identity, err
	}
	const route = "/api/system/backups"
	imported := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route+"/import", bytesOnDisk, http.StatusCreated)).Backup
	if !strings.HasPrefix(imported.ID, "import-") || !imported.Available || archivesVerified != 1 || len(events) != 1 {
		t.Fatalf("verified import was not published exactly once: %+v %d %v", imported, archivesVerified, events)
	}
	download := fixture.call(t, http.MethodGet, route+"/"+imported.ID+"/download", nil, http.StatusOK)
	if !bytes.Equal(download.Body.Bytes(), bytesOnDisk) || download.Header().Get("Content-Disposition") == "" {
		t.Fatalf("verified archive was changed on export or the download lacked a filename: %v", download.Header())
	}
	const confirm = `{"confirm":true}`
	schemaChecks := 0
	allowSchema := false
	s.verifySchema = func(_ context.Context, candidate, installed string) error {
		schemaChecks++
		if filepath.Base(candidate) != "simo.db" || installed != db.Path() || candidate == installed {
			t.Fatalf("schema check confused the staging and installed databases: %s %s", candidate, installed)
		}
		if !allowSchema {
			return errors.New("newer module schema")
		}
		return nil
	}
	stage := route + "/" + imported.ID + "/restore"
	archiveReplacedDuringVerification = true
	if rejected := fixture.call(t, http.MethodPost, stage, []byte(confirm), http.StatusConflict); !strings.Contains(rejected.Body.String(), "backup_contents_changed") {
		t.Fatalf("archive changed during verification but could be staged: %s", rejected.Body)
	}
	archiveReplacedDuringVerification = false
	fixture.call(t, http.MethodPost, stage, []byte(confirm), http.StatusConflict)
	allowSchema = true
	for range 2 {
		body := fixture.call(t, http.MethodPost, stage, []byte(confirm), http.StatusAccepted).Body.String()
		if strings.Contains(body, db.Path()) || !strings.Contains(body, `"restartRequired":true`) {
			t.Fatalf("stage receipt exposed local data or pretended to apply immediately: %s", body)
		}
	}
	stored, err := readLocalJSON[pendingBackup](filepath.Join(backupDir(cfg), "pending.json"))
	if err != nil || stored == nil || stored.DB != db.Path() || stored.ID != imported.ID || stored.ArchiveIdentity == "" || schemaChecks != 2 || archivesVerified != 4 ||
		len(events) != 2 || events[1] != eventlog.TypeBackupStaged {
		t.Fatalf("repeated stage replaced the package or duplicated a validation and audit: %+v %v %d %d %v", stored, err, schemaChecks, archivesVerified, events)
	}
}

func TestUnitSystemRecoveryTransitionsKeepAUsableRollbackImageAndCleanPrivateStages(t *testing.T) {
	for _, result := range []string{"commit", "rejected schema", "snapshot failure", "abort after swap"} {
		t.Run(result, func(t *testing.T) {
			cfg := unitRecoveryConfig(t)
			dir, err := ensureBackupDir(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(cfg.WorkspaceDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cfg.DBPath, []byte("original SQLite bytes"), 0o600); err != nil {
				t.Fatal(err)
			}
			data := filepath.Join(cfg.WorkspaceDir, "receipt.txt")
			if err := os.WriteFile(data, []byte("original workspace bytes"), 0o600); err != nil {
				t.Fatal(err)
			}
			pending := pendingBackup{ID: operationID("manual"), Kind: "restore", DB: cfg.DBPath}
			archive := filepath.Join(dir, pending.ID+".zip")
			fixtureBackupArchive(t, archive, "new SQLite fixture")
			if err := writeLocalJSON(filepath.Join(dir, "pending.json"), pending); err != nil {
				t.Fatal(err)
			}
			recovery := NewRecovery(cfg)
			recovery.verifyArchive = func(_ context.Context, file, dest string) (string, error) {
				if file != archive {
					t.Fatalf("recovery prepared a different selected archive: %s", file)
				}
				folder := filepath.Join(dest, "workspace")
				if err := os.Mkdir(folder, 0o700); err != nil {
					return "", err
				}
				if err := os.WriteFile(filepath.Join(folder, "receipt.txt"), []byte("replacement workspace"), 0o600); err != nil {
					return "", err
				}
				return "fixture", os.WriteFile(filepath.Join(dest, "simo.db"), []byte("candidate SQLite bytes"), 0o600)
			}
			recovery.verifySchema = func(_ context.Context, candidate, original string) error {
				if original != cfg.DBPath || string(mustRead(t, candidate)) != "candidate SQLite bytes" {
					t.Fatalf("startup checked schema against the wrong database: %s %s", candidate, original)
				}
				if result == "rejected schema" {
					return errors.New("newer schema")
				}
				return nil
			}
			recovery.snapshotLocked = func(_ context.Context, source, target string) error {
				if source != cfg.DBPath || string(mustRead(t, source)) != "original SQLite bytes" {
					t.Fatalf("pre-recovery snapshot touched new data too early: %s", source)
				}
				if result == "snapshot failure" {
					return errors.New("snapshot interrupted")
				}
				return os.WriteFile(target, mustRead(t, source), 0o600)
			}
			if err := recovery.Prepare(t.Context(), cfg.DBPath); err != nil {
				t.Fatal(err)
			}
			expectedDB, expectedFile := "original SQLite bytes", "original workspace bytes"
			if result == "commit" || result == "abort after swap" {
				if recovery.active == nil || string(mustRead(t, cfg.DBPath)) != "candidate SQLite bytes" || string(mustRead(t, data)) != "replacement workspace" {
					t.Fatal("expected active recovery with both replacement resources")
				}
				if result == "commit" {
					if err := recovery.Commit(); err != nil {
						t.Fatal(err)
					}
					expectedDB, expectedFile = "candidate SQLite bytes", "replacement workspace"
				} else if err := recovery.RollbackUncommitted(); err != nil {
					t.Fatal(err)
				}
				rollback, err := filepath.Glob(filepath.Join(dir, "rollback-*.zip"))
				if err != nil || len(rollback) != 1 {
					t.Fatalf("recovery left no previous-data backup: %v %v", rollback, err)
				}
				zipFile, err := zip.OpenReader(rollback[0])
				if err != nil {
					t.Fatal(err)
				}
				defer zipFile.Close()
				for file, expected := range map[string]string{"simo.db": "original SQLite bytes", "workspace/receipt.txt": "original workspace bytes"} {
					entry, err := zipFile.Open(file)
					if err != nil {
						t.Fatal(err)
					}
					body, err := io.ReadAll(entry)
					entry.Close()
					if err != nil || string(body) != expected {
						t.Fatalf("rollback image lost %s: %q %v", file, body, err)
					}
				}
			}
			if string(mustRead(t, cfg.DBPath)) != expectedDB || string(mustRead(t, data)) != expectedFile || recovery.active != nil ||
				recovery.result == nil || recovery.result.Success != (result == "commit") || recovery.result.ID != pending.ID {
				t.Fatalf("unexpected filesystem or final transition: %+v", recovery.result)
			}
			for _, state := range []string{"pending.json", "recovery.json"} {
				if _, err := os.Stat(filepath.Join(dir, state)); !os.IsNotExist(err) {
					t.Fatalf("finished recovery left state %s: %v", state, err)
				}
			}
		})
	}
}

func TestUnitSystemPendingStateDisallowsMutationWhenUnreadableAndSurfacesUnavailableBackupStorage(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	cfg.Home = filepath.Join(cfg.Home, "unavailable")
	s := New(cfg, nil, nil)
	fixture := systemFixture{cfg: cfg, service: s, mux: http.NewServeMux()}
	s.Register(fixture.mux)
	const route = "/api/system/backups"
	const id = "manual-0123456789abcdef01234567"
	const confirm = `{"confirm":true}`
	for _, tc := range []struct{ method, suffix, request string }{
		{http.MethodGet, "", ""}, {http.MethodPost, "", ""}, {http.MethodDelete, "/pending", ""},
		{http.MethodPost, "/import", "unsaved input"}, {http.MethodPost, "/" + id + "/restore", confirm},
		{http.MethodGet, "/" + id + "/download", ""},
	} {
		out := fixture.call(t, tc.method, route+tc.suffix, []byte(tc.request), http.StatusInternalServerError)
		if !strings.Contains(out.Body.String(), "无法访问备份目录") {
			t.Fatalf("unavailable storage returned the wrong operation state: %s", out.Body)
		}
	}
	if err := os.Mkdir(cfg.Home, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := ensureBackupDir(cfg)
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, id+".zip")
	fixtureBackupArchive(t, archive, "snapshot fixture")
	const unreadable = `{"id":`
	pending := filepath.Join(dir, "pending.json")
	if err := os.WriteFile(pending, []byte(unreadable), 0o600); err != nil {
		t.Fatal(err)
	}
	s.verifyArchive = func(context.Context, string, string) (string, error) {
		t.Error("unreadable pending operation reached archive validation")
		return "", errors.New("cannot begin verification")
	}
	fixture.call(t, http.MethodGet, route, nil, http.StatusInternalServerError)
	fixture.call(t, http.MethodPost, route+"/"+id+"/restore", []byte(confirm), http.StatusInternalServerError)
	if string(mustRead(t, pending)) != unreadable {
		t.Fatal("listing or staging overwrote the unreadable pending state")
	}
}

func TestUnitSystemFailedFilesystemSwapRestoresTheMovedOriginal(t *testing.T) {
	root := t.TempDir()
	items := []restoreItem{{filepath.Join(root, "file.db"), "simo.db"}, {filepath.Join(root, "records"), "workspace"}}
	journal := &recoveryJournal{Token: operationID("manual"), Existing: []bool{true, true}}
	if err := os.WriteFile(items[0].target, []byte("old bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(items[0].privatePath(journal.Token, "new"), []byte("new bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(items[1].target, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(items[1].target, "receipt.txt")
	if err := os.WriteFile(marker, []byte("persisted receipt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := swapData(items, journal); !os.IsNotExist(err) {
		t.Fatalf("swap unexpectedly succeeded without a staged workspace directory: %v", err)
	}
	if string(mustRead(t, items[0].target)) != "new bytes" {
		t.Fatal("fixture failed to reach the intermediate replaced database")
	}
	if err := rollbackSwaps(items, journal); err != nil {
		t.Fatal(err)
	}
	if string(mustRead(t, items[0].target)) != "old bytes" || string(mustRead(t, marker)) != "persisted receipt" {
		t.Fatal("recovery lost either original resource during partial swap")
	}
}
