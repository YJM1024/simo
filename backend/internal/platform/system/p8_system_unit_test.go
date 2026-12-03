package system

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/platform/config"
	"simo/internal/platform/sqlite"
)

func TestP8UnitBackupMetadataAndLayoutRejectInvalidInputs(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{Home: home, DBPath: filepath.Join(home, "simo.db"), WorkspaceDir: filepath.Join(home, "workspace"), ArtifactsDir: filepath.Join(home, "artifacts")}
	if err := checkBackupLayout(cfg); err != nil {
		t.Fatalf("safe layout rejected: %v", err)
	}
	cfg.DBPath = filepath.Join(cfg.WorkspaceDir, "simo.db")
	if err := checkBackupLayout(cfg); err == nil || !strings.Contains(err.Error(), "之外") {
		t.Fatalf("database nested in workspace must be rejected: %v", err)
	}

	file := filepath.Join(home, "backups")
	if err := os.WriteFile(file, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureBackupDir(config.Config{Home: home}); err == nil {
		t.Fatal("backup directory file was accepted")
	}
	if _, err := archiveMetadata(home, "../manual-aaaaaaaaaaaaaaaaaaaaaaaa"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid archive id error = %v", err)
	}
}

func TestP8UnitArchiveWriterRejectsMissingAndNonRegularSources(t *testing.T) {
	home := t.TempDir()
	missing := filepath.Join(home, "missing.db")
	if _, err := writeBackup(context.Background(), filepath.Join(home, "missing.zip"), missing, nil); err == nil {
		t.Fatal("missing database source unexpectedly backed up")
	}

	source := filepath.Join(home, "source.db")
	if err := os.WriteFile(source, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "link")
	if err := os.Symlink(source, link); err != nil {
		t.Fatal(err)
	}
	err := func() error {
		_, err := writeBackup(context.Background(), filepath.Join(home, "symlink.zip"), source, []archiveRoot{{name: "workspace", path: link}})
		return err
	}()
	if err == nil || !strings.Contains(err.Error(), "普通目录") {
		t.Fatalf("symlink root error = %v", err)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := writeBackup(cancelled, filepath.Join(home, "cancelled.zip"), source, nil); err == nil {
		t.Fatal("cancelled archive build unexpectedly succeeded")
	}
}

func TestP8UnitReadLocalJSONDistinguishesMissingMalformedAndValid(t *testing.T) {
	missing, err := readLocalJSON[recoveryJournal](filepath.Join(t.TempDir(), "missing.json"))
	if err != nil || missing != nil {
		t.Fatalf("missing JSON = %+v, %v", missing, err)
	}
	file := filepath.Join(t.TempDir(), "journal.json")
	if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readLocalJSON[recoveryJournal](file); err == nil {
		t.Fatal("malformed recovery JSON accepted")
	}
	body, _ := json.Marshal(recoveryJournal{Token: "manual-aaaaaaaaaaaaaaaaaaaaaaaa"})
	if err := os.WriteFile(file, body, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readLocalJSON[recoveryJournal](file)
	if err != nil || got == nil || got.Token != "manual-aaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("valid journal = %+v, %v", got, err)
	}
}

func TestP8UnitRecoveryRejectsMalformedAndMismatchedJournal(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{Home: home, DBPath: filepath.Join(home, "simo.db"), WorkspaceDir: filepath.Join(home, "workspace"), ArtifactsDir: filepath.Join(home, "artifacts")}
	if err := os.MkdirAll(backupDir(cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	journalPath := filepath.Join(backupDir(cfg), "recovery.json")
	if err := os.WriteFile(journalPath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := NewRecovery(cfg).Apply(context.Background(), cfg.DBPath); err == nil {
		t.Fatal("malformed journal accepted")
	}
	journal := recoveryJournal{Pending: pendingBackup{DB: filepath.Join(home, "another.db")}, Token: "bad", Existing: []bool{true}}
	body, _ := json.Marshal(journal)
	if err := os.WriteFile(journalPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := NewRecovery(cfg).Apply(context.Background(), cfg.DBPath); err == nil || !strings.Contains(err.Error(), "不匹配") {
		t.Fatalf("mismatched journal error = %v", err)
	}
}

func TestP8UnitPortableManifestEncodingRejectsCanceledContext(t *testing.T) {
	var output bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	info := packageInfo{Version: "1.0.0", OS: "linux", Arch: "amd64"}
	if err := writePortableZip(ctx, &output, info, os.Args[0]); err == nil {
		t.Fatal("cancelled portable packaging unexpectedly succeeded")
	}
	if output.Len() == 0 {
		t.Fatal("packaging should write enough to expose cancellation handling")
	}
	reader, err := zip.NewReader(bytes.NewReader(output.Bytes()), int64(output.Len()))
	if err == nil && len(reader.File) == 0 {
		t.Fatal("partial ZIP must not be empty")
	}
}

func TestP8UnitRecoveryMissingDirectoryAndMalformedPendingAreSafe(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{Home: home, DBPath: filepath.Join(home, "simo.db"), WorkspaceDir: filepath.Join(home, "workspace"), ArtifactsDir: filepath.Join(home, "artifacts")}
	recovery := NewRecovery(cfg)
	if err := recovery.Prepare(context.Background(), cfg.DBPath); err != nil {
		t.Fatalf("missing backup directory should be a no-op: %v", err)
	}
	if err := os.WriteFile(backupDir(cfg), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recovery.Prepare(context.Background(), cfg.DBPath); err == nil {
		t.Fatal("non-directory recovery path accepted")
	}
	if err := os.Remove(backupDir(cfg)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(backupDir(cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backupDir(cfg), "pending.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recovery.Prepare(context.Background(), cfg.DBPath); err == nil {
		t.Fatal("malformed staged request accepted")
	}
}

func TestP8UnitRecoveryPrepareRollbackKeepsPreRestoreData(t *testing.T) {
	home := t.TempDir()
	f := openSystemFixture(t, home, false)
	writeSystemData(t, f, "before-restore")
	dir, err := ensureBackupDir(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	backup, err := makeBackup(t.Context(), f.cfg, dir, "manual", func(image string, consume func() error) error {
		if err := sqlite.SnapshotLocked(t.Context(), f.cfg.DBPath, image); err != nil {
			return err
		}
		return consume()
	})
	if err != nil {
		t.Fatal(err)
	}
	writeSystemData(t, f, "keep-original")
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	pending := pendingBackup{ID: backup.ID, Kind: "manual", DB: f.cfg.DBPath}
	if err := writeLocalJSON(filepath.Join(dir, "pending.json"), pending); err != nil {
		t.Fatal(err)
	}
	recovery := NewRecovery(f.cfg)
	if err := recovery.Prepare(t.Context(), f.cfg.DBPath); err != nil {
		t.Fatalf("prepare recovery: %v", err)
	}
	installed, err := os.ReadFile(filepath.Join(f.cfg.WorkspaceDir, "value.txt"))
	if err != nil || string(installed) != "before-restore" {
		t.Fatalf("candidate not installed: %q %v", installed, err)
	}
	if err := recovery.RollbackUncommitted(); err != nil {
		t.Fatalf("rollback failed startup candidate: %v", err)
	}
	for _, root := range []string{f.cfg.WorkspaceDir, f.cfg.ArtifactsDir} {
		body, err := os.ReadFile(filepath.Join(root, "value.txt"))
		if err != nil || string(body) != "keep-original" {
			t.Fatalf("original %s not restored: %q %v", root, body, err)
		}
	}
	var result recoveryResult
	if err := json.Unmarshal(mustRead(t, filepath.Join(dir, "last-result.json")), &result); err != nil {
		t.Fatal(err)
	}
	if result.Success || !strings.Contains(result.Error, "未能启动") {
		t.Fatalf("failed startup result = %+v", result)
	}
	if _, err := os.Stat(filepath.Join(dir, "pending.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending intent not cleared: %v", err)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return body
}
