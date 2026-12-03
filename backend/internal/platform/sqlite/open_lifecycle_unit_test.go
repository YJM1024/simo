package sqlite

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestUnitOpenAfterLockInitializationFailureReleasesLeaseAndAllowsRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "project", "simo.db")
	interrupted := errors.New("workspace restoration interrupted")
	var initializedPath string
	db, err := OpenAfterLock(path, func(got string) error {
		initializedPath = got
		return interrupted
	})
	if db != nil || !errors.Is(err, interrupted) {
		t.Fatalf("failed initialization returned db=%v err=%v", db, err)
	}
	absolute, absErr := filepath.Abs(path)
	if absErr != nil || initializedPath != absolute {
		t.Fatalf("maintenance received path %q, want %q (%v)", initializedPath, absolute, absErr)
	}
	if _, err := os.Stat(path + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed startup stranded the SQLite lease: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed maintenance opened or replaced the database: %v", err)
	}

	// A later healthy startup must acquire the same path and persist normally.
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `CREATE TABLE recovery_receipt(value TEXT); INSERT INTO recovery_receipt VALUES ('retry succeeded')`)
		return err
	}); err != nil {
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
	var receipt string
	if err := reopened.QueryRow(t.Context(), `SELECT value FROM recovery_receipt`).Scan(&receipt); err != nil || receipt != "retry succeeded" {
		t.Fatalf("retry did not preserve durable recovery receipt %q: %v", receipt, err)
	}
}

func TestUnitSQLiteReclaimsStalePIDLeaseAndPersistsAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archives", "history.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	lockPath := path + ".lock"
	if err := os.WriteFile(lockPath, []byte("pid=987654321 started=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var probed int
	db, err := openLocked(path, sql.Open, func(pid int) bool {
		probed = pid
		return false // deterministic stand-in for a confirmed exited owner
	}, nil, nil)
	if err != nil {
		t.Fatalf("stale lock could not be reclaimed: %v", err)
	}
	if probed != 987654321 {
		t.Fatalf("lock probe pid = %d", probed)
	}
	var lockOwner string
	if raw, err := os.ReadFile(lockPath); err != nil {
		t.Fatal(err)
	} else {
		lockOwner = string(raw)
	}
	if !strings.Contains(lockOwner, "pid=") || strings.Contains(lockOwner, "pid=987654321 ") {
		t.Fatalf("stale owner was not replaced by the new process lease: %q", lockOwner)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `CREATE TABLE lease_receipt(value TEXT); INSERT INTO lease_receipt VALUES ('reclaimed')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("close left the recovered lease behind: %v", err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var receipt string
	if err := reopened.QueryRow(t.Context(), `SELECT value FROM lease_receipt`).Scan(&receipt); err != nil || receipt != "reclaimed" {
		t.Fatalf("reclaimed database lost its receipt %q: %v", receipt, err)
	}
}

func TestUnitSQLiteOpenAndClosePreserveMaintenanceErrorsAndReleaseLease(t *testing.T) {
	connectFailure := errors.New("connector unavailable")
	recoveryFailure := errors.New("recovery receipt failed")
	path := filepath.Join(t.TempDir(), "connector.db")
	called := false
	_, err := openLocked(path, func(string, string) (*sql.DB, error) {
		return nil, connectFailure
	}, func(int) bool { return true }, nil, func() error {
		called = true
		return recoveryFailure
	})
	if !called || !errors.Is(err, connectFailure) || !errors.Is(err, recoveryFailure) {
		t.Fatalf("connector and recovery errors were not both retained: called=%v err=%v", called, err)
	}
	if _, err := os.Stat(path + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("connector failure stranded the database lease: %v", err)
	}

	pingFailure := errors.New("database ping failed")
	connection, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectPing().WillReturnError(pingFailure)
	mock.ExpectClose()
	pingPath := filepath.Join(t.TempDir(), "ping.db")
	called = false
	_, err = openLocked(pingPath, func(string, string) (*sql.DB, error) {
		return connection, nil
	}, func(int) bool { return true }, nil, func() error {
		called = true
		return recoveryFailure
	})
	if !called || !errors.Is(err, pingFailure) || !errors.Is(err, recoveryFailure) {
		t.Fatalf("ping and maintenance failures were not both retained: called=%v err=%v", called, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pingPath + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ping failure stranded the database lease: %v", err)
	}

	closeFailure := errors.New("shutdown receipt failed")
	closePath := filepath.Join(t.TempDir(), "close.db")
	db, err := OpenWithMaintenance(closePath, nil, func() error { return closeFailure })
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); !errors.Is(err, closeFailure) {
		t.Fatalf("close hid maintenance failure: %v", err)
	}
	if err := db.Close(); !errors.Is(err, closeFailure) {
		t.Fatalf("repeated close changed its original receipt: %v", err)
	}
	if _, err := os.Stat(closePath + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("maintenance failure stranded the closed database lease: %v", err)
	}
	reopened, err := Open(closePath)
	if err != nil {
		t.Fatalf("database could not be reopened after callback failure: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
}
