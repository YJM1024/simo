package config

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"simo/internal/platform/sqlite"
)

func TestIntegrationI95ProjectionReadonlyLegacyImportKeepsCurrentProfileAfterArchiveMoves(t *testing.T) {
	root := sol30ConfigEnv(t)
	archived := filepath.Join(root, legacyDBName)
	seed, err := sqlite.Open(archived)
	if err != nil {
		t.Fatal(err)
	}
	if err := seed.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("CREATE TABLE monthly_review(note TEXT); INSERT INTO monthly_review VALUES('original totals')")
		return err
	}); err != nil {
		_ = seed.Close()
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(archived)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(archived, 0444); err != nil {
		t.Fatal(err)
	}
	moved := archived + ".retained"
	t.Cleanup(func() {
		if info, err := os.Stat(archived); err == nil && !info.IsDir() {
			_ = os.Chmod(archived, 0600)
		}
		_ = os.Chmod(moved, 0600)
	})

	args := []string{"-model", "mock", "-addr", "127.0.0.1:0", "-db", "approved-profile/simo.db"}
	first, err := Parse(args)
	if err != nil || first.DBPath == archived || first.DBPath != filepath.Join(root, "approved-profile", "simo.db") {
		t.Fatalf("read-only archive did not activate its selected writable profile: %q (%v)", first.DBPath, err)
	}
	active, err := sqlite.Open(first.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer active.Close()
	var historical string
	if err := active.QueryRow(t.Context(), "SELECT note FROM monthly_review ORDER BY rowid").Scan(&historical); err != nil || historical != "original totals" {
		t.Fatalf("read-only archive was not copied into the selected profile: %q (%v)", historical, err)
	}
	if err := active.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO monthly_review VALUES('new review after migration')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(archived, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(archived, 0700); err != nil {
		t.Fatal(err)
	}
	next, err := Parse(args)
	if err != nil || next.DBPath != first.DBPath {
		t.Fatalf("a later unavailable archive overrode the active profile: %q (%v)", next.DBPath, err)
	}
	var count int
	if err := active.QueryRow(t.Context(), "SELECT COUNT(*) FROM monthly_review").Scan(&count); err != nil || count != 2 {
		t.Fatalf("second startup discarded archived or current rows: %d (%v)", count, err)
	}
	if retained, err := os.ReadFile(moved); err != nil || !bytes.Equal(retained, original) {
		t.Fatalf("activation modified the readonly source: original=%d retained=%d (%v)", len(original), len(retained), err)
	}
	if state, err := os.Stat(moved); err != nil || state.Mode().Perm()&0222 != 0 {
		t.Fatalf("startup changed archived file permissions: %v (%v)", state, err)
	}
}
