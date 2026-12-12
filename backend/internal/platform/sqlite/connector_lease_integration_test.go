package sqlite

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestIntegrationConnectionFailurePreservesTheLeaseUntilMaintenanceRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "live.db")
	ctx := t.Context()
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.WriteSynchronous(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("CREATE TABLE receipt(note TEXT); INSERT INTO receipt VALUES('accepted')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("driver failed to open the volume")
	for _, closed := range []bool{false, true} {
		aborted := false
		open := func(driver, dsn string) (*sql.DB, error) {
			if closed {
				return nil, nil
			}
			return nil, failure
		}
		got, err := openLocked(path, open, processAlive, nil, func() error {
			aborted = true
			if other, err := Open(path); !errors.Is(err, ErrLocked) || other != nil {
				t.Fatalf("lease released before rollback: %v", err)
			}
			return nil
		})
		if got != nil || err == nil || (!closed && !errors.Is(err, failure)) || !aborted {
			t.Fatalf("failure did not roll back before unlock: %v / %v", aborted, err)
		}
		if _, err := os.Stat(path + ".lock"); !os.IsNotExist(err) {
			t.Fatalf("connection failure leaked a lease: %v", err)
		}
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var receipt string
	if err := reopened.QueryRow(ctx, "SELECT note FROM receipt").Scan(&receipt); err != nil || receipt != "accepted" {
		t.Fatalf("lost transaction after failed restart: %q / %v", receipt, err)
	}
}

func TestIntegrationUnavailableLegacyConnectionCannotCreateAnEmptyProfileAtAnEscapedName(t *testing.T) {
	old := filepath.Join(t.TempDir(), "profile.db")
	requested := old + "#work"
	ctx := t.Context()
	db, err := Open(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("CREATE TABLE notes(id INTEGER); INSERT INTO notes VALUES(15)")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	connectors := []func(string, string) (*sql.DB, error){
		nil,
		func(string, string) (*sql.DB, error) { return nil, errors.New("legacy storage offline") },
		func(string, string) (*sql.DB, error) { return nil, nil },
		sql.Open,
	}
	for _, connect := range connectors {
		if got, err := OpenWithConnector(requested, connect); err == nil || got != nil {
			t.Fatal("opened an empty profile despite legacy storage ambiguity")
		}
		for _, path := range []string{requested, requested + ".lock"} {
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed startup created %q: %v", path, err)
			}
		}
	}
	recovered, err := Open(old)
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	var id int
	if err := recovered.QueryRow(ctx, "SELECT id FROM notes").Scan(&id); err != nil || id != 15 {
		t.Fatalf("profile damaged: %d / %v", id, err)
	}
}
