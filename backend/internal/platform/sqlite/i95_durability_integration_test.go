package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"simo/internal/platform/sqlite"
)

func TestIntegrationI95SQLiteReclaimsDeadProcessLockAndPreservesHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "persistent.db")
	toolchain := filepath.Join(runtime.GOROOT(), "bin", "go")
	if runtime.GOOS == "windows" {
		toolchain += ".exe"
	}
	child := exec.CommandContext(t.Context(), toolchain, "version")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	pid := child.Process.Pid
	if err := child.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".lock", []byte(fmt.Sprintf("pid=%d started=1\n", pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(t.Context(), "  evidence ", []sqlite.Migration{{Version: 1, Up: func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TABLE evidence(value TEXT); INSERT INTO evidence VALUES('persistent')`)
		return err
	}}}); err != nil {
		t.Fatal(err)
	}
	owner, err := os.ReadFile(path + ".lock")
	if err != nil || !strings.Contains(string(owner), fmt.Sprintf("pid=%d", os.Getpid())) {
		t.Fatalf("dead process lock was not replaced: %q / %v", owner, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var value string
	if err := reopened.QueryRow(t.Context(), `SELECT value FROM evidence`).Scan(&value); err != nil || value != "persistent" {
		t.Fatalf("reopening the reclaimed store lost the write: %q / %v", value, err)
	}
}

func TestIntegrationI95SQLiteOpenFailureReleasesLockAndMetadataCanRecover(t *testing.T) {
	dir := t.TempDir()
	invalidParent := filepath.Join(dir, "file-parent")
	if err := os.WriteFile(invalidParent, []byte("existing regular file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if db, err := sqlite.Open(filepath.Join(invalidParent, "child.db")); err == nil || db != nil || !strings.Contains(err.Error(), "创建数据目录失败") {
		t.Fatalf("opening beneath a regular file = %v, %v", db, err)
	}
	badData := filepath.Join(dir, "invalid.db")
	if err := os.WriteFile(badData, []byte("previous content not SQLite"), 0o600); err != nil {
		t.Fatal(err)
	}
	if db, err := sqlite.Open(badData); err == nil || db != nil {
		t.Fatalf("invalid on-disk database = %v, %v", db, err)
	}
	if _, err := os.Stat(badData + ".lock"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("connection failure retained lock: %v", err)
	}
	meta := filepath.Join(dir, "legacy.db")
	raw, err := sql.Open("sqlite", meta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE TABLE schema_migrations(renamed INTEGER); CREATE TABLE old_notes(title TEXT); INSERT INTO old_notes VALUES('saved before upgrade')`); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err := sqlite.Open(meta); err == nil || db != nil {
		t.Fatalf("malformed stored schema metadata = %v, %v", db, err)
	}
	if _, err := os.Stat(meta + ".lock"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("failed metadata migration retained lock: %v", err)
	}
	raw, err = sql.Open("sqlite", meta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`DROP TABLE schema_migrations`); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	recovered, err := sqlite.Open(meta)
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	var text string
	if err := recovered.QueryRow(t.Context(), `SELECT title FROM old_notes`).Scan(&text); err != nil || text != "saved before upgrade" {
		t.Fatalf("recovery replaced the previous data: %q, %v", text, err)
	}
	if version, err := recovered.CurrentVersion(t.Context(), "__platform__"); err != nil || version != 1 {
		t.Fatalf("missing repaired metadata: %d, %v", version, err)
	}
}

func TestIntegrationI95SQLiteDoesNotReclaimAnUnreadableLockOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "receipts.db")
	lock := path + ".lock"
	const old = "pid=unknown started=1\n"
	if err := os.WriteFile(lock, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	candidate, err := sqlite.Open(path)
	if candidate != nil {
		candidate.Close()
	}
	if candidate != nil || !errors.Is(err, sqlite.ErrLocked) {
		t.Fatalf("owner could not be proved dead, but opening accepted its lock: %v / %v", candidate, err)
	}
	if data, err := os.ReadFile(lock); err != nil || string(data) != old {
		t.Fatalf("failed open altered the incident evidence: %q / %v", data, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("failed open initialized a new archive: %v", err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Ping(t.Context()); err != nil {
		t.Fatalf("explicit reconciliation did not allow first boot: %v", err)
	}
}

func TestIntegrationI95SQLiteDoesNotConfuseLiteralWorkspaceWithAnUnrelatedDatabase(t *testing.T) {
	dir := t.TempDir()
	decoded := filepath.Join(dir, "inspection copy.db")
	literal := filepath.Join(dir, "inspection%20copy.db")
	foreign, err := sql.Open("sqlite", decoded)
	if err != nil {
		t.Fatal(err)
	}
	defer foreign.Close()
	if _, err := foreign.ExecContext(t.Context(), `CREATE TABLE external_notes(note TEXT); INSERT INTO external_notes VALUES('unrelated archive')`); err != nil {
		t.Fatal(err)
	}
	local, err := sqlite.Open(literal)
	if err != nil {
		t.Fatalf("an unrelated SQLite database blocked its distinct literal neighbor: %v", err)
	}
	if err := local.Migrate(t.Context(), "deliveries", []sqlite.Migration{{Version: 1, Up: func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TABLE receipts(value TEXT); INSERT INTO receipts VALUES('local receipt')`)
		return err
	}}}); err != nil {
		_ = local.Close()
		t.Fatal(err)
	}
	if other, err := sqlite.Open(literal); !errors.Is(err, sqlite.ErrLocked) || other != nil {
		if other != nil {
			_ = other.Close()
		}
		t.Fatalf("second owner bypassed the live database lock: %v / %v", other, err)
	}
	if err := local.Close(); err != nil {
		t.Fatal(err)
	}
	var note string
	if err := foreign.QueryRowContext(t.Context(), `SELECT note FROM external_notes`).Scan(&note); err != nil || note != "unrelated archive" {
		t.Fatalf("opening literal database changed adjacent SQLite data: %q / %v", note, err)
	}
	var migrated int
	if err := foreign.QueryRowContext(t.Context(), `SELECT count(*) FROM sqlite_master WHERE name='schema_migrations'`).Scan(&migrated); err != nil || migrated != 0 {
		t.Fatalf("literal migration ran on the decoded neighbor: %d / %v", migrated, err)
	}
	local, err = sqlite.Open(literal)
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	if err := local.QueryRow(t.Context(), `SELECT value FROM receipts`).Scan(&note); err != nil || note != "local receipt" {
		t.Fatalf("literal workspace failed to reopen its own committed data: %q / %v", note, err)
	}
}

func TestIntegrationI95SQLiteKeepsLiteralNamesWhenLegacyURIHasNoDatabase(t *testing.T) {
	root := t.TempDir()
	unrelated := filepath.Join(root, "collection preview.db")
	if err := os.Mkdir(unrelated, 0700); err != nil {
		t.Fatal(err)
	}
	document := filepath.Join(unrelated, "memo.txt")
	const text = "unrelated retained workspace"
	if err := os.WriteFile(document, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"collection%20preview.db", "receipts%pending.db"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(root, name)
			db, err := sqlite.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Write(t.Context(), func(tx *sql.Tx) error {
				if _, err := tx.ExecContext(t.Context(), `CREATE TABLE manifests(value TEXT)`); err != nil {
					return err
				}
				_, err := tx.ExecContext(t.Context(), `INSERT INTO manifests VALUES(?)`, name)
				return err
			}); err != nil {
				_ = db.Close()
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
				t.Fatalf("literal database does not exist at its selected path: %v / %v", info, err)
			}
			reopened, err := sqlite.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			var value string
			if err := reopened.QueryRow(t.Context(), `SELECT value FROM manifests`).Scan(&value); err != nil || value != name {
				t.Fatalf("reopening selected another workspace's database: %q / %v", value, err)
			}
		})
	}
	if stored, err := os.ReadFile(document); err != nil || string(stored) != text {
		t.Fatalf("opening a literal database changed the unrelated decoded folder: %q / %v", stored, err)
	}
}

func TestIntegrationI95SQLiteReportsBlockedReleaseAndRecoversCommittedHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archive.db")
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `CREATE TABLE logs(value TEXT); INSERT INTO logs VALUES('approved receipt')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	lock := path + ".lock"
	displaced := lock + ".retained"
	if err := os.Rename(lock, displaced); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(lock, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(lock, "archive-note")
	if err := os.WriteFile(marker, []byte("retained lock directory"), 0600); err != nil {
		t.Fatal(err)
	}
	closeErr := db.Close()
	var pathErr *os.PathError
	if !errors.As(closeErr, &pathErr) || pathErr.Path != lock || db.Close() != closeErr {
		t.Fatalf("shutdown hid its incomplete lock release, or its receipt changed on retry: %v", closeErr)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "retained lock directory" {
		t.Fatalf("shutdown removed a user's replacement file: %q / %v", got, err)
	}
	if denied, err := sqlite.Open(path); denied != nil || !errors.Is(err, sqlite.ErrLocked) {
		if denied != nil {
			_ = denied.Close()
		}
		t.Fatalf("restart ignored the damaged lock path before repair: %v / %v", denied, err)
	}
	if err := os.Rename(lock, lock+".saved"); err != nil {
		t.Fatal(err)
	}
	next, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	var value string
	if err := next.QueryRow(t.Context(), `SELECT value FROM logs`).Scan(&value); err != nil || value != "approved receipt" {
		t.Fatalf("repair replaced previously committed history: %q / %v", value, err)
	}
}

func TestIntegrationI95SQLiteOpenRequiresAWritableLockDirectoryAndPreservesArchivedData(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "archive.db")
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `CREATE TABLE review(value TEXT); INSERT INTO review VALUES('restored sign-off')`)
		return err
	}); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(root, 0700)
	if probe, err := os.CreateTemp(root, "separate-lock-probe-"); err == nil {
		_ = probe.Close()
		_ = os.Remove(probe.Name())
		t.Skip("local user can write a read-only directory")
	}
	if blocked, err := sqlite.Open(path); blocked != nil || !errors.Is(err, fs.ErrPermission) ||
		!strings.Contains(err.Error(), "获取数据库锁失败") {
		if blocked != nil {
			_ = blocked.Close()
		}
		t.Fatalf("opening a read-only archive did not report its actual lock failure: %v / %v", blocked, err)
	}
	if _, err := os.Stat(path + ".lock"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("access failure left a claimed DB lock: %v", err)
	}
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	restored, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	var value string
	if err := restored.QueryRow(t.Context(), `SELECT value FROM review`).Scan(&value); err != nil || value != "restored sign-off" {
		t.Fatalf("reopening after permissions repair lost the committed archive: %q / %v", value, err)
	}
}

func TestIntegrationI95SQLiteRejectsMalformedUpgradesAndCanceledWritesWithoutStateChange(t *testing.T) {
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "queued.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	up := func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TABLE upgrades(key TEXT)`)
		return err
	}
	for _, entry := range []struct {
		module string
		steps  []sqlite.Migration
	}{
		{"", []sqlite.Migration{{Version: 1, Up: up}}}, {"notes", []sqlite.Migration{{Version: -1, Up: up}}},
		{"notes", []sqlite.Migration{{Version: 1}}}, {"notes", []sqlite.Migration{{Version: 1, Up: up}, {Version: 1, Up: up}}},
	} {
		if err := db.Migrate(t.Context(), entry.module, entry.steps); err == nil {
			t.Fatal("invalid migration wrote schema")
		}
	}
	if version, err := db.CurrentVersion(t.Context(), "notes"); err != nil || version != 0 {
		t.Fatalf("invalid application advertised a new schema: %d %v", version, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := db.Write(ctx, func(tx *sql.Tx) error { return up(ctx, tx) }); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled write did not preserve cause: %v", err)
	}
	if err := db.Flush(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled checkpoint did not preserve cause: %v", err)
	}
	if err := db.Migrate(ctx, "notes", []sqlite.Migration{{Version: 1, Up: up}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled preflight did not preserve cause: %v", err)
	}
	var count int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM sqlite_master WHERE name='upgrades'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed write changed schema: %d %v", count, err)
	}
	if err := db.Migrate(t.Context(), "notes", []sqlite.Migration{{Version: 1, Up: up}}); err != nil {
		t.Fatal(err)
	}
	if version, err := db.CurrentVersion(t.Context(), "notes"); err != nil || version != 1 {
		t.Fatalf("retry under active context did not advance schema: %d %v", version, err)
	}
	writeCtx, cancelWrite := context.WithCancel(t.Context())
	defer cancelWrite()
	if err := db.Write(writeCtx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(writeCtx, `INSERT INTO upgrades VALUES('canceled while committing')`); err != nil {
			return err
		}
		cancelWrite()
		return nil
	}); err == nil || !strings.Contains(err.Error(), "提交事务失败") {
		t.Fatalf("write acknowledged data after losing its operation context at commit: %v", err)
	}
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM upgrades`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("canceled commit left visible data or blocked shared reader: %d %v", count, err)
	}
}

func TestIntegrationI95SQLiteDeferredConstraintFailureKeepsThePreviousGenerationUsable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.db")
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(t.Context(), "catalog", []sqlite.Migration{{Version: 1, Up: func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TABLE volumes(id INTEGER PRIMARY KEY,title TEXT);
			CREATE TABLE catalog(index_no INTEGER PRIMARY KEY, volume_id INTEGER NOT NULL,
				FOREIGN KEY(volume_id) REFERENCES volumes(id) DEFERRABLE INITIALLY DEFERRED);
			INSERT INTO volumes VALUES(1,'original');
			INSERT INTO catalog VALUES(1,1)`)
		return err
	}}}); err != nil {
		t.Fatal(err)
	}
	replace := func(volumeID int) error {
		return db.Write(t.Context(), func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(t.Context(), `UPDATE volumes SET title='revised' WHERE id=1`); err != nil {
				return err
			}
			_, err := tx.ExecContext(t.Context(), `INSERT INTO catalog VALUES(2,?)`, volumeID)
			return err
		})
	}
	if err := replace(99); err == nil || !strings.Contains(err.Error(), "提交事务失败") || !strings.Contains(err.Error(), "FOREIGN KEY") {
		t.Fatalf("SQLite did not reject the orphaned catalog entry during commit: %v", err)
	}
	check := func(d *sqlite.DB, title string, rows int) {
		t.Helper()
		var got string
		var count int
		err := d.QueryRow(t.Context(), `SELECT title,(SELECT count(*) FROM catalog) FROM volumes WHERE id=1`).Scan(&got, &count)
		if err != nil || got != title || count != rows {
			t.Fatalf("state across durable transaction: title %q, entries %d / %v", got, count, err)
		}
	}
	check(db, "original", 1)
	if err := replace(1); err != nil {
		t.Fatalf("writer could not retry after the failed commit: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	check(reopened, "revised", 2)
}
