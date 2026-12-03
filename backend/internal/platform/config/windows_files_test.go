//go:build windows

package config

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func assertWindowsFileBytes(t *testing.T, path string, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("file content = %q, want %q", got, want)
	}
}

func exerciseWindowsFilePublication(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	from := filepath.Join(dir, "staged.json")
	dst := filepath.Join(dir, "published.json")
	if err := os.WriteFile(from, []byte("new durable setting"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := publishSnapshot(from, dst); err != nil {
		t.Fatalf("publish initial snapshot: %v", err)
	}
	assertWindowsFileBytes(t, dst, "new durable setting")
	if err := os.WriteFile(from, []byte("must not replace"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := publishSnapshot(from, dst); err == nil {
		t.Fatal("publishing an existing snapshot unexpectedly replaced it")
	}
	assertWindowsFileBytes(t, dst, "new durable setting")

	if err := os.WriteFile(from, []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := replaceFile(from, dst); err != nil {
		t.Fatalf("replace existing setting: %v", err)
	}
	assertWindowsFileBytes(t, dst, "replacement")
}

func TestUnitWindowsFilePublicationPreservesReplaceAndNoReplaceSemantics(t *testing.T) {
	exerciseWindowsFilePublication(t)
}

func TestUnitWindowsFilePublicationRejectsNulPaths(t *testing.T) {
	if err := publishSnapshot("bad\x00source", "target"); err == nil {
		t.Fatal("snapshot publisher accepted an invalid Windows source path")
	}
	if err := publishSnapshot("source", "bad\x00target"); err == nil {
		t.Fatal("snapshot publisher accepted an invalid Windows target path")
	}
	if err := replaceFile("bad\x00source", "target"); err == nil {
		t.Fatal("replacement accepted an invalid Windows source path")
	}
	if err := replaceFile("source", "bad\x00target"); err == nil {
		t.Fatal("replacement accepted an invalid Windows target path")
	}
}

func TestUnitWindowsLegacyHomeReadFailureLeavesSourceAndDestinationUntouched(t *testing.T) {
	base := t.TempDir()
	legacy := filepath.Join(base, legacyHomeDirName)
	if err := os.WriteFile(legacy, []byte("legacy path blocker"), 0o600); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(base, ".simo")
	err := migrateLegacyHomeWithSnapshot(destination, sol95UserHome(base), func(string, string) error {
		t.Fatal("snapshot started when the legacy home is not a directory")
		return nil
	})
	if err == nil {
		t.Fatal("migration accepted a regular file as the legacy home")
	}
	assertWindowsFileBytes(t, legacy, "legacy path blocker")
	if _, err := os.Lstat(destination); !os.IsNotExist(err) {
		t.Fatalf("failed migration published a destination: %v", err)
	}
	sol95NoMigrationStages(t, base)
}

func TestUnitWindowsLegacyHomePreservesAvailableFileSymlink(t *testing.T) {
	base := t.TempDir()
	legacy := filepath.Join(base, legacyHomeDirName)
	target := filepath.Join(legacy, "owner-note.txt")
	link := filepath.Join(legacy, "current-note.txt")
	sol95File(t, target, "owner note")
	if err := os.Symlink("owner-note.txt", link); err != nil {
		t.Skipf("file symlink creation is unavailable: %v", err)
	}
	destination := filepath.Join(base, ".simo")
	if err := migrateLegacyHomeWithSnapshot(destination, sol95UserHome(base), func(string, string) error {
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(filepath.Join(destination, "current-note.txt")); err != nil || got != "owner-note.txt" {
		t.Fatalf("migrated symbolic link = %q, %v", got, err)
	}
	assertWindowsFileBytes(t, filepath.Join(destination, "current-note.txt"), "owner note")
}

func TestIntegrationWindowsSettingsPublishCompleteReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), ModelSelectionFile)
	if err := SaveModelSelection(filepath.Dir(path), ModelSelection{Mode: ModelReal, Name: "provider/model-v2"}); err != nil {
		t.Fatal(err)
	}
	got, err := ReadModelSelection(filepath.Dir(path))
	if err != nil || got != (ModelSelection{Mode: ModelReal, Name: "provider/model-v2"}) {
		t.Fatalf("persisted model selection = %#v (%v)", got, err)
	}
	if err := SaveModelSelection(filepath.Dir(path), ModelSelection{Mode: ModelMock, Name: "mock:team"}); err != nil {
		t.Fatal(err)
	}
	got, err = ReadModelSelection(filepath.Dir(path))
	if err != nil || got != (ModelSelection{Mode: ModelMock, Name: "mock:team"}) {
		t.Fatalf("atomically replaced model selection = %#v (%v)", got, err)
	}
}

func TestIntegrationWindowsHomeMigrationPublishesACompleteSnapshotAndRetainsLegacyFiles(t *testing.T) {
	// HomeDir must derive the destination from the supplied user home and run
	// the legacy import. An inherited SIMO_HOME overrides that path and would
	// make this test pass without exercising startup migration at all.
	t.Setenv("SIMO_HOME", "")
	base := t.TempDir()
	legacy := filepath.Join(base, legacyHomeDirName)
	database := filepath.Join(legacy, legacyDBName)
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	oldDB, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	defer oldDB.Close()
	if _, err := oldDB.ExecContext(t.Context(), `PRAGMA journal_mode=WAL`); err != nil {
		t.Fatal(err)
	}
	if _, err := oldDB.ExecContext(t.Context(), `PRAGMA wal_autocheckpoint=0`); err != nil {
		t.Fatal(err)
	}
	if _, err := oldDB.ExecContext(t.Context(), `CREATE TABLE receipts(value TEXT); INSERT INTO receipts VALUES ('legacy database image')`); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(database + "-wal"); err != nil {
		t.Fatalf("fixture did not retain committed WAL data: %v", err)
	}
	sol95File(t, filepath.Join(legacy, "preferences.json"), "legacy preferences")
	home, err := homeDir(sol95UserHome(base))
	wantHome := filepath.Join(base, ".simo")
	if err != nil || home != wantHome {
		t.Fatalf("migrated home = %q (%v), want %q", home, err, wantHome)
	}
	assertSQLiteReceipt := func(path string) {
		t.Helper()
		migratedDB, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer migratedDB.Close()
		var receipt string
		if err := migratedDB.QueryRowContext(context.Background(), `SELECT value FROM receipts`).Scan(&receipt); err != nil || receipt != "legacy database image" {
			t.Fatalf("SQLite receipt at %s = %q (%v)", path, receipt, err)
		}
	}
	assertSQLiteReceipt(filepath.Join(home, legacyDBName))
	assertWindowsFileBytes(t, filepath.Join(home, "preferences.json"), "legacy preferences")
	if _, err := os.Lstat(filepath.Join(home, legacyDBName+"-wal")); !os.IsNotExist(err) {
		t.Fatalf("transient WAL file was copied separately: %v", err)
	}
	assertSQLiteReceipt(database)
}
