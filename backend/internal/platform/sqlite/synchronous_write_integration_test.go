package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestIntegrationSynchronousSQLiteCommitSurvivesAnUnclosedProcessAndEntersSnapshots(t *testing.T) {
	const childEnv = "SIMO_TEST_SYNCHRONOUS_SQLITE_PROCESS"
	ctx := t.Context()
	if path := os.Getenv(childEnv); path != "" {
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "CREATE TABLE receipts (id INTEGER PRIMARY KEY, status TEXT NOT NULL)")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Flush(ctx); err != nil {
			t.Fatal(err)
		}
		rollback := errors.New("cancel before committing the receipt")
		write := func(id int, status string) func(*sql.Tx) error {
			return func(tx *sql.Tx) error {
				var mode int
				if err := tx.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&mode); err != nil || mode != 2 {
					t.Fatalf("in-transaction synchronous mode = %d, err = %v", mode, err)
				}
				if _, err := tx.ExecContext(ctx, "INSERT INTO receipts VALUES (?,?)", id, status); err != nil {
					return err
				}
				if status == "cancelled" {
					return rollback
				}
				return nil
			}
		}
		if err := db.WriteSynchronous(ctx, write(1, "cancelled")); !errors.Is(err, rollback) {
			t.Fatalf("cancelled write returned %v", err)
		}
		if err := db.WriteSynchronous(ctx, write(1, "published")); err != nil {
			t.Fatal(err)
		}
		var mode int
		if err := db.QueryRow(ctx, "PRAGMA synchronous").Scan(&mode); err != nil || mode != 1 {
			t.Fatalf("ordinary connection synchronous mode = %d, err = %v", mode, err)
		}
		// Deliberately leave SQLite open so the uncheckpointed transaction is
		// recovered from the WAL, not from a checkpoint on database close.
		os.Exit(0)
	}

	path := filepath.Join(t.TempDir(), "receipts.db")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(ctx, executable, "-test.run=^"+t.Name()+"$")
	child.Env = append(os.Environ(), childEnv+"="+path)
	if output, err := child.CombinedOutput(); err != nil {
		t.Fatalf("SQLite child failed: %v\n%s", err, output)
	}
	if wal, err := os.Stat(path + "-wal"); err != nil || wal.Size() <= 32 {
		t.Fatalf("committed WAL sidecar unavailable: %v / %v", wal, err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	assertReceipt := func(source func(context.Context, string, ...any) *sql.Row) {
		t.Helper()
		var count int
		var state string
		if err := source(ctx, "SELECT COUNT(*), MAX(status) FROM receipts").Scan(&count, &state); err != nil || count != 1 || state != "published" {
			t.Fatalf("recovered receipts: rows=%d status=%q err=%v", count, state, err)
		}
	}
	assertReceipt(db.QueryRow)
	snapshot := filepath.Join(t.TempDir(), "standalone.db")
	if err := db.Snapshot(ctx, snapshot, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := VerifySnapshot(ctx, snapshot); err != nil {
		t.Fatal(err)
	}
	image, err := sql.Open("sqlite", databaseURI(snapshot)+"?mode=ro&immutable=1")
	if err != nil {
		t.Fatal(err)
	}
	defer image.Close()
	assertReceipt(image.QueryRowContext)
}
