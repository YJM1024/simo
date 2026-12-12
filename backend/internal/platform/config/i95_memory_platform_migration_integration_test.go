package config

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"simo/internal/platform/sqlite"
)

func TestIntegrationI95MemoryDefaultHomeRecoversAfterUnreadablePathMetadata(t *testing.T) {
	sol30ConfigEnv(t)
	t.Setenv("SIMO_HOME", "")
	root := t.TempDir()
	oldHome := filepath.Join(root, legacyHomeDirName)
	newHome := filepath.Join(root, ".simo")
	locate := func() (string, error) { return root, nil }
	failImport := func() {
		t.Helper()
		if resolved, err := homeDir(locate); err == nil || resolved != "" || !strings.Contains(err.Error(), "迁移旧数据目录失败") {
			t.Fatalf("unreadable archive path became the active home: %q / %v", resolved, err)
		}
		if leaked, err := filepath.Glob(filepath.Join(root, ".simo-home-*")); err != nil || len(leaked) != 0 {
			t.Fatalf("unsuccessful import exposed staging directories: %v / %v", leaked, err)
		}
	}
	for _, alias := range []string{newHome, oldHome} {
		if err := os.Symlink(filepath.Base(alias), alias); err != nil {
			t.Fatal(err)
		}
		failImport()
		if target, err := os.Readlink(alias); err != nil || target != filepath.Base(alias) {
			t.Fatalf("startup rewrote an unresolved user-owned path: %q / %v", target, err)
		}
		if err := os.Remove(alias); err != nil {
			t.Fatal(err)
		}
	}
	const preserved = "legacy exported package notes"
	if err := os.WriteFile(oldHome, []byte(preserved), 0600); err != nil {
		t.Fatal(err)
	}
	failImport()
	if content, err := os.ReadFile(oldHome); err != nil || string(content) != preserved {
		t.Fatalf("an unrecognized legacy home was modified: %q / %v", content, err)
	}
	if err := os.Rename(oldHome, oldHome+".retained"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(oldHome, "workspace"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldHome, "workspace", "old-manifest.txt"), []byte(preserved), 0600); err != nil {
		t.Fatal(err)
	}
	writeArchiveReceipt(t, filepath.Join(oldHome, legacyDBName), "retained manifest")
	if resolved, err := homeDir(locate); err != nil || resolved != newHome {
		t.Fatalf("healthy archive did not recover at the same path: %q / %v", resolved, err)
	}
	t.Setenv("SIMO_HOME", newHome)
	cfg, err := Parse([]string{"-model", "mock", "-addr", "127.0.0.1:0", "-db", ""})
	if err != nil || cfg.DBPath != filepath.Join(newHome, "simo.db") {
		t.Fatalf("recovered home did not load default DB: %s / %v", cfg.DBPath, err)
	}
	checkArchiveReceipt(t, cfg.DBPath, "retained manifest")
	if content, err := os.ReadFile(filepath.Join(cfg.WorkspaceDir, "old-manifest.txt")); err != nil || string(content) != preserved {
		t.Fatalf("recovered workspace lost archived companion document: %q / %v", content, err)
	}
}

func TestIntegrationI95MemoryLegacySnapshotRetriesAnUnreadableSourceWithoutReplacingHistory(t *testing.T) {
	root := sol30ConfigEnv(t)
	path := filepath.Join(root, legacyDBName)
	work := filepath.Join(root, "records", "simo.db")
	args := []string{"-model", "mock", "-addr", "127.0.0.1:0", "-db", work}
	if err := os.Symlink(legacyDBName, path); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(args); err == nil || !strings.Contains(err.Error(), "迁移旧数据库失败") {
		t.Fatalf("unreadable legacy reference was mistaken for an absent archive: %v", err)
	}
	if _, err := os.Lstat(work); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("failed source check initialized a different database: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	writeArchiveReceipt(t, path, "retained receipt")
	if cfg, err := Parse(args); err != nil || cfg.DBPath != work {
		t.Fatalf("same selection did not recover: %s / %v", cfg.DBPath, err)
	}
	checkArchiveReceipt(t, work, "retained receipt")
	checkArchiveReceipt(t, path, "retained receipt")
}

func TestIntegrationI95MemoryNestedLegacyDocumentsStayPrivateUntilEverySourceCanBeRead(t *testing.T) {
	sol30ConfigEnv(t)
	t.Setenv("SIMO_HOME", "")
	root := t.TempDir()
	oldHome := filepath.Join(root, legacyHomeDirName)
	newHome := filepath.Join(root, ".simo")
	workspace := filepath.Join(oldHome, "workspace", "exported")
	if err := os.MkdirAll(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	writeArchiveReceipt(t, filepath.Join(oldHome, legacyDBName), "original catalog")
	document := filepath.Join(workspace, "ledger.txt")
	const note = "sealed ledger supplement"
	if err := os.WriteFile(document, []byte(note), 0600); err != nil {
		t.Fatal(err)
	}
	for _, source := range []struct {
		path     string
		readonly fs.FileMode
		restore  fs.FileMode
	}{
		{document, 0, 0600},
		{workspace, 0100, 0700},
	} {
		t.Run(filepath.Base(source.path), func(t *testing.T) {
			if err := os.Chmod(source.path, source.readonly); err != nil {
				t.Fatal(err)
			}
			defer os.Chmod(source.path, source.restore)
			probe, err := os.Open(source.path)
			if err == nil {
				_ = probe.Close()
				t.Skip("local user can read permission-restricted source")
			}
			if resolved, err := homeDir(func() (string, error) { return root, nil }); err == nil || resolved != "" ||
				!strings.Contains(err.Error(), source.path) || !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("a single unreadable legacy document was treated as a complete workspace: %q / %v", resolved, err)
			}
			if _, err := os.Lstat(newHome); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("migration activated an incomplete workspace: %v", err)
			}
			if leaked, err := filepath.Glob(filepath.Join(root, ".simo-home-*")); err != nil || len(leaked) != 0 {
				t.Fatalf("unreadable archive leaked its SQLite staging copy: %v / %v", leaked, err)
			}
		})
	}
	if resolved, err := homeDir(func() (string, error) { return root, nil }); err != nil || resolved != newHome {
		t.Fatalf("home selection did not recover after restoring read permissions: %q / %v", resolved, err)
	}
	t.Setenv("SIMO_HOME", newHome)
	cfg, err := Parse([]string{"-model", "mock", "-addr", "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{document, filepath.Join(cfg.WorkspaceDir, "exported", "ledger.txt")} {
		if stored, err := os.ReadFile(path); err != nil || string(stored) != note {
			t.Fatalf("recovering archive changed a companion document: %q / %v", stored, err)
		}
	}
	checkArchiveReceipt(t, cfg.DBPath, "original catalog")
}

func TestIntegrationI95MemoryDefaultHomePublicationFailureKeepsSourceAndCanRetry(t *testing.T) {
	sol30ConfigEnv(t)
	t.Setenv("SIMO_HOME", "")
	root := t.TempDir()
	oldHome := filepath.Join(root, legacyHomeDirName)
	newHome := filepath.Join(root, ".simo")
	if err := os.Mkdir(oldHome, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(oldHome, legacyDBName)
	writer, release := lockArchiveSource(t, source, "publication receipt")
	defer release()
	locate := func() (string, error) { return root, nil }
	// The parent remains searchable, so the stage and its SQLite file remain
	// accessible while publication of the sibling home requires directory writes.
	if err := os.Chmod(root, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(root, 0700)
	if probe, err := os.MkdirTemp(root, "temp-write-"); err == nil {
		_ = os.Remove(probe)
		t.Skip("local user can write a read-only directory")
	}
	if _, err := homeDir(locate); err == nil || !strings.Contains(err.Error(), ".simo-home-") || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("unwritable profile parent was accepted as active: %v", err)
	}
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() {
		_, err := homeDir(locate)
		finished <- err
	}()
	waitArchiveStaging(t, root, ".simo-home-*")
	if err := os.Chmod(root, 0500); err != nil {
		t.Fatal(err)
	}
	release()
	var report string
	select {
	case err := <-finished:
		var link *os.LinkError
		if !errors.As(err, &link) || link.Op != "rename" || link.New != newHome || !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("workspace was selected despite a failed native directory publish: %v", err)
		}
		report = err.Error()
	case <-time.After(7 * time.Second):
		t.Fatal("profile migration did not return its publication failure")
	}
	if _, err := os.Lstat(newHome); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("failed publication exposed an active home: %v", err)
	}
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	if files, err := filepath.Glob(filepath.Join(root, ".simo-home-*")); err != nil {
		t.Fatal(err)
	} else {
		if len(files) != 1 || !strings.Contains(report, files[0]) || !strings.Contains(report, "核实归属") {
			t.Fatalf("missing exact cleanup instructions for %v: %s", files, report)
		}
		if err := os.RemoveAll(files[0]); err != nil {
			t.Fatal(err)
		}
	}
	var receipt string
	if err := writer.QueryRowContext(t.Context(), `SELECT value FROM archive_receipt`).Scan(&receipt); err != nil || receipt != "publication receipt" {
		t.Fatalf("read-only publication attempt modified the source: %q / %v", receipt, err)
	}
	if got, err := homeDir(locate); err != nil || got != newHome {
		t.Fatalf("same archive did not publish with repaired directory permissions: %q / %v", got, err)
	}
	t.Setenv("SIMO_HOME", newHome)
	cfg, err := Parse([]string{"-model", "mock", "-addr", "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	checkArchiveReceipt(t, cfg.DBPath, "publication receipt")
}

func TestIntegrationI95MemoryLegacyHomeRestartsIfAnEnumeratedDocumentMovesDuringImport(t *testing.T) {
	sol30ConfigEnv(t)
	t.Setenv("SIMO_HOME", "")
	root := t.TempDir()
	oldHome := filepath.Join(root, legacyHomeDirName)
	newHome := filepath.Join(root, ".simo")
	if err := os.Mkdir(oldHome, 0700); err != nil {
		t.Fatal(err)
	}
	const first = "00-archive-index.txt"
	const later = "zz-signed-receipt.txt"
	for _, name := range []string{first, later} {
		if err := os.WriteFile(filepath.Join(oldHome, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_, release := lockArchiveSource(t, filepath.Join(oldHome, legacyDBName), "signed receipt history")
	defer release()
	locate := func() (string, error) { return root, nil }
	finished := make(chan error, 1)
	go func() {
		_, err := homeDir(locate)
		finished <- err
	}()
	stage := waitArchiveStaging(t, root, ".simo-home-*")
	deadline := time.Now().Add(3 * time.Second)
	for {
		if stored, err := os.ReadFile(filepath.Join(stage, first)); err == nil && string(stored) == first {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("did not observe an archived document copied before the locked source database")
		}
		time.Sleep(5 * time.Millisecond)
	}
	original := filepath.Join(oldHome, later)
	moved := original + ".preserved"
	if err := os.Rename(original, moved); err != nil {
		t.Fatal(err)
	}
	release()
	select {
	case err := <-finished:
		if err == nil || !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), original) {
			t.Fatalf("enumerated file loss did not stop publication: %v", err)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("database source did not unblock")
	}
	for _, path := range []string{stage, newHome} {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("source interruption left partial workspace at %s: %v", path, err)
		}
	}
	if stored, err := os.ReadFile(moved); err != nil || string(stored) != later {
		t.Fatalf("failed import changed the original receipt: %q / %v", stored, err)
	}
	if err := os.Rename(moved, original); err != nil {
		t.Fatal(err)
	}
	if got, err := homeDir(locate); err != nil || got != newHome {
		t.Fatalf("the same archive did not recover: %q / %v", got, err)
	}
	checkArchiveReceipt(t, filepath.Join(newHome, legacyDBName), "signed receipt history")
	if stored, err := os.ReadFile(filepath.Join(newHome, later)); err != nil || string(stored) != later {
		t.Fatalf("restart published a workspace missing the signed receipt: %q / %v", stored, err)
	}
}

func writeArchiveReceipt(t *testing.T, filename, label string) {
	t.Helper()
	db, err := sqlite.Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `CREATE TABLE archive_receipt(value TEXT)`); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO archive_receipt VALUES(?)`, label)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func checkArchiveReceipt(t *testing.T, filename, want string) {
	t.Helper()
	db, err := sqlite.Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var got string
	if err := db.QueryRow(t.Context(), `SELECT value FROM archive_receipt`).Scan(&got); err != nil || got != want {
		t.Fatalf("archive selected from %s = %q, want %q / %v", filename, got, want, err)
	}
}

func TestIntegrationI95MemoryConcurrentHomePublicationPreservesTheCompleteWinner(t *testing.T) {
	sol30ConfigEnv(t)
	t.Setenv("SIMO_HOME", "")
	root := t.TempDir()
	oldHome := filepath.Join(root, legacyHomeDirName)
	newHome := filepath.Join(root, ".simo")
	if err := os.Mkdir(oldHome, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(oldHome, legacyDBName)
	writer, release := lockArchiveSource(t, source, "old receipt")
	defer release()
	type outcome struct {
		path string
		err  error
	}
	finished := make(chan outcome, 1)
	go func() {
		path, err := homeDir(func() (string, error) { return root, nil })
		finished <- outcome{path, err}
	}()
	stage := waitArchiveStaging(t, root, ".simo-home-*")
	winner := filepath.Join(root, "complete-profile")
	if err := os.MkdirAll(filepath.Join(winner, "workspace"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(winner, "workspace", "current.txt"), []byte("already selected workspace"), 0600); err != nil {
		t.Fatal(err)
	}
	writeArchiveReceipt(t, filepath.Join(winner, "simo.db"), "winning receipt")
	if err := os.Rename(winner, newHome); err != nil {
		t.Fatal(err)
	}
	release()
	select {
	case result := <-finished:
		if result.err != nil || result.path != newHome {
			t.Fatalf("older in-flight profile did not accept the complete winner: %+v", result)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("profile migration did not finish after releasing actual SQLite writer")
	}
	if _, err := os.Lstat(stage); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("losing migration left its staging directory: %v", err)
	}
	t.Setenv("SIMO_HOME", newHome)
	cfg, err := Parse([]string{"-model", "mock", "-addr", "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	checkArchiveReceipt(t, cfg.DBPath, "winning receipt")
	var original string
	if err := writer.QueryRowContext(t.Context(), `SELECT value FROM archive_receipt`).Scan(&original); err != nil || original != "old receipt" {
		t.Fatalf("publication changed the older source: %q / %v", original, err)
	}
	if file, err := os.ReadFile(filepath.Join(cfg.WorkspaceDir, "current.txt")); err != nil || string(file) != "already selected workspace" {
		t.Fatalf("profile loser changed user workspace: %q / %v", file, err)
	}
}

func TestIntegrationI95MemoryDatabaseSnapshotRetriesWhenTheTargetVolumeStopsAcceptingWrites(t *testing.T) {
	root := sol30ConfigEnv(t)
	dir := filepath.Join(root, "approved-snapshots")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0700)
	if probe, err := os.CreateTemp(dir, "separate-write-probe-"); err == nil {
		_ = probe.Close()
		_ = os.Remove(probe.Name())
		t.Skip("local user can write a read-only directory")
	}
	source := filepath.Join(root, legacyDBName)
	target := filepath.Join(dir, "simo.db")
	args := []string{"-model", "mock", "-addr", "127.0.0.1:0", "-db", target}
	writer, release := lockArchiveSource(t, source, "signed archive receipt")
	defer release()
	if _, err := Parse(args); err == nil || !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), ".simo-db-") {
		t.Fatalf("unwritable snapshot volume was treated as usable: %v", err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() {
		_, err := Parse(args)
		finished <- err
	}()
	waitArchiveStaging(t, dir, ".simo-db-*")
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	release()
	var report string
	select {
	case err := <-finished:
		if err == nil || !strings.Contains(err.Error(), "复制旧 SQLite 快照") || !strings.Contains(err.Error(), "readonly") {
			t.Fatalf("archive did not report SQLite refusing to write its staged snapshot: %v", err)
		}
		report = err.Error()
	case <-time.After(7 * time.Second):
		t.Fatal("database import did not return its publication failure")
	}
	if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("failed snapshot unexpectedly became active: %v", err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if files, err := filepath.Glob(filepath.Join(dir, ".simo-db-*")); err != nil {
		t.Fatal(err)
	} else {
		if len(files) != 1 || !strings.Contains(report, files[0]) || !strings.Contains(report, "核实归属") {
			t.Fatalf("missing exact cleanup instructions for %v: %s", files, report)
		}
		if err := os.RemoveAll(files[0]); err != nil {
			t.Fatal(err)
		}
	}
	var receipt string
	if err := writer.QueryRowContext(t.Context(), `SELECT value FROM archive_receipt`).Scan(&receipt); err != nil || receipt != "signed archive receipt" {
		t.Fatalf("failed publication damaged a real legacy receipt: %q / %v", receipt, err)
	}
	if cfg, err := Parse(args); err != nil || cfg.DBPath != target {
		t.Fatalf("same destination did not recover after its volume was repaired: %s / %v", cfg.DBPath, err)
	}
	checkArchiveReceipt(t, target, "signed archive receipt")
	// Once imported, a non-writable workspace must fail preflight without replacing
	// the active database or taking a second copy of the legacy archive.
	workspace := filepath.Join(root, "workspace")
	if err := os.Chmod(workspace, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(workspace, 0700)
	if _, err := Parse(args); err == nil || !errors.Is(err, fs.ErrPermission) ||
		!strings.Contains(err.Error(), "SIMO_HOME 不可写") || !strings.Contains(err.Error(), workspace) {
		t.Fatalf("active profile bypassed a non-writable workspace: %v", err)
	}
	checkArchiveReceipt(t, target, "signed archive receipt")
	if err := os.Chmod(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	if cfg, err := Parse(args); err != nil || cfg.DBPath != target {
		t.Fatalf("repairing workspace permissions changed the selected database: %s / %v", cfg.DBPath, err)
	}
}

func TestIntegrationI95MemoryConcurrentDatabasePublicationDoesNotReplaceTheWinner(t *testing.T) {
	root := sol30ConfigEnv(t)
	dir := filepath.Join(root, "active-database")
	source := filepath.Join(root, legacyDBName)
	target := filepath.Join(dir, "simo.db")
	args := []string{"-model", "mock", "-addr", "127.0.0.1:0", "-db", target}
	writer, release := lockArchiveSource(t, source, "already archived receipt")
	defer release()
	type outcome struct {
		cfg Config
		err error
	}
	finished := make(chan outcome, 1)
	go func() {
		cfg, err := Parse(args)
		finished <- outcome{cfg, err}
	}()
	stage := waitArchiveStaging(t, dir, ".simo-db-*")
	// A different running configuration has initialized this destination while
	// the old reader is blocked on the SQLite snapshot.
	writeArchiveReceipt(t, target, "current profile has newer receipts")
	release()
	select {
	case got := <-finished:
		if got.err != nil || got.cfg.DBPath != target {
			t.Fatalf("startup did not accept the newly published owner: %q / %v", got.cfg.DBPath, got.err)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("archive publication did not finish")
	}
	if _, err := os.Lstat(stage); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("losing archive snapshot remained after publication: %v", err)
	}
	checkArchiveReceipt(t, target, "current profile has newer receipts")
	var retained string
	if err := writer.QueryRowContext(t.Context(), `SELECT value FROM archive_receipt`).Scan(&retained); err != nil || retained != "already archived receipt" {
		t.Fatalf("a concurrent profile imported into the original archive: %q / %v", retained, err)
	}
}

// A real SQLite writer holds the archive in rollback-journal mode until the import has staged.
func lockArchiveSource(t *testing.T, path, receipt string) (*sql.DB, func()) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(t.Context(), `PRAGMA journal_mode=DELETE; CREATE TABLE archive_receipt(value TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO archive_receipt VALUES(?)`, receipt); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), `BEGIN EXCLUSIVE`); err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	release := func() {
		if conn == nil {
			return
		}
		if _, err := conn.ExecContext(context.Background(), `ROLLBACK`); err != nil {
			t.Error(err)
		}
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
		conn = nil
	}
	return db, release
}

func waitArchiveStaging(t *testing.T, dir, pattern string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		files, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 1 {
			return files[0]
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("configuration never staged its archive under %s", dir)
	return ""
}
