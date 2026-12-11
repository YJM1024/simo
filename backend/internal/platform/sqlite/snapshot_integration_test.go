package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestIntegrationSQLiteSnapshotCopiesCommittedRowsAndRecoversFromFilesystemFailure(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	source := filepath.Join(root, "workspace # snapshot.db")
	db, err := Open(source)
	if err != nil {
		t.Fatal(err)
	}

	if err := db.Migrate(ctx, "snapshot_acceptance", []Migration{{
		Version: 1,
		Name:    "create durable acceptance rows",
		Up: func(ctx context.Context, tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `CREATE TABLE snapshot_receipts (id TEXT PRIMARY KEY, body TEXT NOT NULL)`)
			return err
		},
	}}); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO snapshot_receipts(id, body) VALUES(?, ?)`, "receipt-1", "committed before snapshot")
		return err
	}); err != nil {
		db.Close()
		t.Fatal(err)
	}

	target := filepath.Join(root, "backup", "first.db")
	if err := os.Mkdir(filepath.Dir(target), 0o700); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Snapshot(ctx, target, func() error {
		if db.writeMu.TryLock() {
			db.writeMu.Unlock()
			return errors.New("snapshot lease was released before related files could be captured")
		}
		info, err := os.Stat(target)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return errors.Join(errors.New("snapshot image was not published"), err)
		}
		image, err := sql.Open("sqlite", databaseURI(target)+"?mode=ro&immutable=1")
		if err != nil {
			return err
		}
		defer image.Close()
		var body string
		if err := image.QueryRowContext(ctx, `SELECT body FROM snapshot_receipts WHERE id=?`, "receipt-1").Scan(&body); err != nil {
			return err
		}
		if body != "committed before snapshot" {
			return errors.New("snapshot did not retain the committed receipt")
		}
		return nil
	}); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := VerifySnapshot(ctx, target); err != nil {
		db.Close()
		t.Fatalf("published image failed SQLite integrity/platform verification: %v", err)
	}

	// The normal public snapshot entry point must return the write lease after
	// VACUUM INTO fails against an existing directory, then continue to serve data.
	blockedTarget := filepath.Join(root, "cannot-be-a-db")
	if err := os.Mkdir(blockedTarget, 0o700); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Snapshot(ctx, blockedTarget, func() error {
		return errors.New("consumer must not run after SQLite failed to publish an image")
	}); err == nil {
		db.Close()
		t.Fatal("VACUUM INTO unexpectedly replaced an existing directory")
	}
	if !db.writeMu.TryLock() {
		db.Close()
		t.Fatal("failed snapshot retained the SQLite write lease")
	}
	db.writeMu.Unlock()
	var persisted string
	if err := db.QueryRow(ctx, `SELECT body FROM snapshot_receipts WHERE id=?`, "receipt-1").Scan(&persisted); err != nil || persisted != "committed before snapshot" {
		db.Close()
		t.Fatalf("source database was damaged by snapshot failure: %q, %v", persisted, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// SnapshotLocked is the startup-recovery path: it reads the existing DB
	// without opening it read/write and still produces a verified standalone file.
	lockedTarget := filepath.Join(root, "backup", "startup.db")
	if err := SnapshotLocked(ctx, source, lockedTarget); err != nil {
		t.Fatal(err)
	}
	if err := VerifySnapshot(ctx, lockedTarget); err != nil {
		t.Fatalf("startup snapshot failed verification: %v", err)
	}
	image, err := sql.Open("sqlite", databaseURI(lockedTarget)+"?mode=ro&immutable=1")
	if err != nil {
		t.Fatal(err)
	}
	defer image.Close()
	if err := image.QueryRowContext(ctx, `SELECT body FROM snapshot_receipts WHERE id=?`, "receipt-1").Scan(&persisted); err != nil || persisted != "committed before snapshot" {
		t.Fatalf("startup snapshot lost committed data: %q, %v", persisted, err)
	}

	if err := VerifySnapshot(ctx, filepath.Join(root, "missing", "not-a-db.sqlite")); err == nil {
		t.Fatal("verification accepted a missing snapshot file")
	}
}

func TestIntegrationSQLiteCompatibilityComparesEachPersistedModuleVersion(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	openSchema := func(name string, modules map[string]int) string {
		t.Helper()
		path := filepath.Join(root, name)
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		for module, version := range modules {
			migrations := make([]Migration, 0, version)
			for current := 1; current <= version; current++ {
				migrations = append(migrations, Migration{
					Version: current,
					Name:    "acceptance version",
					Up:      func(context.Context, *sql.Tx) error { return nil },
				})
			}
			if err := db.Migrate(ctx, module, migrations); err != nil {
				db.Close()
				t.Fatal(err)
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		return path
	}

	current := openSchema("current.db", map[string]int{"chat": 1, "workspace": 3})
	compatible := openSchema("compatible.db", map[string]int{"chat": 1, "workspace": 2, "files": 2})
	tooNew := openSchema("too-new.db", map[string]int{"chat": 2, "workspace": 3})

	if err := VerifyCompatibleSnapshot(ctx, compatible, current); err != nil {
		t.Fatalf("older module version and an uninstalled archived module should remain importable: %v", err)
	}
	if err := VerifyCompatibleSnapshot(ctx, tooNew, current); err == nil || !strings.Contains(err.Error(), "chat schema") {
		t.Fatalf("newer chat schema must identify the incompatible module: %v", err)
	}
	if err := VerifyCompatibleSnapshot(ctx, current, current); err == nil || !strings.Contains(err.Error(), "独立") {
		t.Fatalf("live database must not be accepted as its own recovery image: %v", err)
	}
	if err := VerifyCompatibleSnapshot(ctx, filepath.Join(root, "missing-image.db"), current); err == nil {
		t.Fatal("missing recovery image was accepted")
	}
}
