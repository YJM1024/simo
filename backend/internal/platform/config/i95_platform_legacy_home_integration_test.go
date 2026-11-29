package config

import (
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"simo/internal/platform/sqlite"
)

func TestIntegrationStartupImportsLegacyHomeTreeAndSQLiteBeforeApplyingSettings(t *testing.T) {
	userRoot := t.TempDir()
	t.Setenv("SIMO_HOME", "")
	t.Setenv("SIMO_CONFIG", "")
	legacy := filepath.Join(userRoot, legacyHomeDirName)
	workspace := filepath.Join(legacy, "workspace", "invoices")
	if err := os.MkdirAll(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(workspace, "2025.txt")
	if err := os.WriteFile(receipt, []byte("invoice 1234"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "config.local.json"), []byte(`{"modelMode":"mock","reasoning":{"default":"low"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(legacy, "workspace", "current.txt")
	linkAvailable := os.Symlink(filepath.Join("invoices", "2025.txt"), name) == nil
	old, err := sqlite.Open(filepath.Join(legacy, legacyDBName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	if err := old.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TABLE archive_receipts (value TEXT); INSERT INTO archive_receipts VALUES ('receipt-1234')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	arrived, err := homeDir(func() (string, error) { return userRoot, nil })
	if err != nil || arrived != filepath.Join(userRoot, ".simo") {
		t.Fatalf("default workspace import = %q / %v", arrived, err)
	}
	if _, err := os.Stat(filepath.Join(arrived, legacyDBName+"-wal")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("transient legacy WAL was copied separately: %v", err)
	}
	t.Setenv("SIMO_HOME", arrived)
	cfg, err := Parse([]string{"-model", "mock", "-addr", "127.0.0.1:0"})
	if err != nil || cfg.DBPath != filepath.Join(arrived, "simo.db") {
		t.Fatalf("startup did not activate the imported path: %s / %v", cfg.DBPath, err)
	}
	paths := []string{receipt, filepath.Join(cfg.WorkspaceDir, "invoices", "2025.txt")}
	if linkAvailable {
		paths = append(paths, filepath.Join(cfg.WorkspaceDir, "current.txt"))
	}
	for _, path := range paths {
		if data, err := os.ReadFile(path); err != nil || string(data) != "invoice 1234" {
			t.Fatalf("imported or original workspace file %s = %q / %v", path, data, err)
		}
	}
	active, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer active.Close()
	var persisted string
	if err := active.QueryRow(t.Context(), `SELECT value FROM archive_receipts`).Scan(&persisted); err != nil || persisted != "receipt-1234" {
		t.Fatalf("activated DB did not include the committed legacy value: %q / %v", persisted, err)
	}
}

func TestIntegrationConcurrentConfigConsumersPublishOneLegacyDatabaseAndKeepLocalUpdates(t *testing.T) {
	base := t.TempDir()
	t.Setenv("SIMO_HOME", base)
	t.Setenv("SIMO_CONFIG", "")
	legacy, err := sqlite.Open(filepath.Join(base, legacyDBName))
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	if err := legacy.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("CREATE TABLE intake (label TEXT NOT NULL)"); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO intake VALUES ('archived order')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	args := []string{"-model", "mock", "-addr", "127.0.0.1:0", "-db", "working/simo.db"}
	const consumers = 4
	start := make(chan struct{})
	type parsed struct {
		cfg Config
		err error
	}
	outcomes := make(chan parsed, consumers)
	for range consumers {
		go func() {
			<-start
			cfg, err := Parse(args)
			outcomes <- parsed{cfg, err}
		}()
	}
	close(start)
	target := filepath.Join(base, "working", "simo.db")
	for range consumers {
		actual := <-outcomes
		if actual.err != nil || actual.cfg.DBPath != target {
			t.Errorf("concurrent startup observed different DB selection: %s / %v", actual.cfg.DBPath, actual.err)
		}
	}
	if t.Failed() {
		return
	}
	active, err := sqlite.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer active.Close()
	var n int
	if err := active.QueryRow(t.Context(), "SELECT count(*) FROM intake WHERE label='archived order'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("active archive copy has %d rows / %v", n, err)
	}
	if err := active.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO intake VALUES ('subsequent order')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if cfg, err := Parse(args); err != nil || cfg.DBPath != active.Path() {
		t.Fatalf("restart chose a different DB: %s / %v", cfg.DBPath, err)
	}
	if err := active.QueryRow(t.Context(), "SELECT count(*) FROM intake").Scan(&n); err != nil || n != 2 {
		t.Fatalf("reapplying config discarded current DB state: %d / %v", n, err)
	}
	if err := legacy.QueryRow(t.Context(), "SELECT count(*) FROM intake").Scan(&n); err != nil || n != 1 {
		t.Fatalf("updates from the active app reached archived storage: %d / %v", n, err)
	}
	if copies, err := filepath.Glob(filepath.Join(filepath.Dir(target), ".simo-db-*")); err != nil || len(copies) != 0 {
		t.Fatalf("concurrent migration left provisional DB files: %v / %v", copies, err)
	}
	custom, err := Parse([]string{"-model", "mock", "-addr", "127.0.0.1:0", "-db", "manual/profile.sqlite"})
	if err != nil || custom.DBPath != filepath.Join(base, "manual", "profile.sqlite") {
		t.Fatalf("explicit profile configuration = %s / %v", custom.DBPath, err)
	}
	if _, err := os.Stat(custom.DBPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("archive import incorrectly initialized explicitly named profile: %v", err)
	}
}
