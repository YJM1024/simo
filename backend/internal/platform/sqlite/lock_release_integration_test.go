package sqlite

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestIntegrationI95SQLiteReportsBlockedReleaseAndRecoversCommittedHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archive.db")
	db, err := Open(path)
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
	// Move the test fixture while the handle is closed. Windows intentionally
	// denies renaming the real lock for as long as its handle is open.
	if err := db.lockFile.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(lock, displaced); err != nil {
		t.Fatal(err)
	}
	retained, err := os.Open(displaced)
	if err != nil {
		t.Fatal(err)
	}
	db.lockFile = retained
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
	if denied, err := Open(path); denied != nil || !errors.Is(err, ErrLocked) {
		if denied != nil {
			_ = denied.Close()
		}
		t.Fatalf("restart ignored the damaged lock path before repair: %v / %v", denied, err)
	}
	if err := os.Rename(lock, lock+".saved"); err != nil {
		t.Fatal(err)
	}
	next, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	var value string
	if err := next.QueryRow(t.Context(), `SELECT value FROM logs`).Scan(&value); err != nil || value != "approved receipt" {
		t.Fatalf("repair replaced previously committed history: %q / %v", value, err)
	}
}
