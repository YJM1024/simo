package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUnitMigrationRejectsInvalidChangeSetsBeforeWriting(t *testing.T) {
	up := func(context.Context, *sql.Tx) error { t.Fatal("invalid migration executed"); return nil }
	for _, tc := range []struct {
		name   string
		module string
		steps  []Migration
	}{
		{"empty module", " ", nil},
		{"nonpositive version", "files", []Migration{{Version: 0, Up: up}}},
		{"no work supplied", "files", []Migration{{Version: 1}}},
		{"duplicate version", "files", []Migration{{Version: 1, Up: up}, {Version: 1, Up: up}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := (*DB)(nil).Migrate(t.Context(), tc.module, tc.steps); err == nil {
				t.Error("invalid migrations accepted")
			}
		})
	}
}

func TestIntegrationMigrationsPreserveCommittedDataOnFailureAndRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspace", "simo.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if second, err := Open(path); !errors.Is(err, ErrLocked) {
		if second != nil {
			_ = second.Close()
		}
		t.Fatalf("second writer should be locked: %v", err)
	}
	ctx := t.Context()
	create := Migration{Version: 1, Name: "create", Up: func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT NOT NULL)")
		return err
	}}
	seed := Migration{Version: 2, Name: "seed", Up: func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO notes VALUES (1, 'first')")
		return err
	}}
	retryReason := errors.New("interrupted")
	interrupted := seed
	interrupted.Up = func(ctx context.Context, tx *sql.Tx) error {
		if err := seed.Up(ctx, tx); err != nil {
			return err
		}
		return retryReason
	}
	if err := db.Migrate(ctx, "notes", []Migration{interrupted, create}); !errors.Is(err, retryReason) {
		t.Fatalf("rollback cause = %v", err)
	}
	if version, err := db.CurrentVersion(ctx, "notes"); version != 1 || err != nil {
		t.Fatalf("version after failure = %d, %v", version, err)
	}
	var count int
	if err := db.QueryRow(ctx, "SELECT COUNT(*) FROM notes").Scan(&count); err != nil || count != 0 {
		t.Fatalf("rolled back rows = %d, %v", count, err)
	}
	if err := db.Migrate(ctx, "notes", []Migration{seed, create}); err != nil {
		t.Fatal(err)
	}
	if err := db.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.Migrate(ctx, "notes", []Migration{create, seed}); err != nil {
		t.Fatalf("replay inserted twice: %v", err)
	}
	if err := reopened.Migrate(ctx, "notes", []Migration{create}); err == nil {
		t.Fatal("older schema accepted")
	}
	var note string
	if err := reopened.QueryRow(ctx, "SELECT body FROM notes WHERE id=1").Scan(&note); err != nil || note != "first" {
		t.Fatalf("persisted note = %q, %v", note, err)
	}
}

func TestIntegrationWorkspaceDatabaseNameIsLiteral(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "研发 100%20 #归档")
	path := filepath.Join(dir, "simo.db")
	db, err := Open(path)
	if err != nil {
		t.Fatalf("open user workspace: %v", err)
	}
	defer db.Close()
	if err := db.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database not at configured path: %v", err)
	}
}

func TestIntegrationEscapedLegacyWorkspaceKeepsPreviousDatabase(t *testing.T) {
	base := t.TempDir()
	literal := filepath.Join(base, "project%20one", "simo.db")
	legacy := filepath.Join(base, "project one", "simo.db")
	if err := os.MkdirAll(filepath.Dir(literal), 0755); err != nil {
		t.Fatal(err)
	}
	db, err := Open(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if fresh, err := Open(literal); err == nil {
		fresh.Close()
		t.Fatal("silently created an empty workspace next to its legacy database")
	}
	if _, err := os.Stat(literal); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("literal database unexpectedly changed: %v", err)
	}
	old, err := Open(legacy)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if version, err := old.CurrentVersion(t.Context(), "__platform__"); version != 1 || err != nil {
		t.Fatalf("original schema = %d, %v", version, err)
	}
}
