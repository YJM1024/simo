package config

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func openLegacyFixture(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA wal_autocheckpoint=0"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE notes(id INTEGER PRIMARY KEY,n TEXT NOT NULL); INSERT INTO notes(n) VALUES('first'); PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO notes(n) VALUES('committed only in WAL')`); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path + "-wal"); err != nil || info.Size() <= 32 {
		t.Fatal("no active WAL", err)
	}
	return db
}

func notesCount(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM notes").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestIntegrationLegacyDBPublicationIncludesWALAndIsIdempotent(t *testing.T) {
	home := filepath.Join(t.TempDir(), "记忆 #")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	old := openLegacyFixture(t, filepath.Join(home, legacyDBName))
	dst := filepath.Join(t.TempDir(), "separate dir", "simo.db")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := migrateLegacyDB(home, dst); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := notesCount(t, dst); n != 2 {
		t.Fatalf("snapshot has %d notes", n)
	}
	if _, err := old.Exec("INSERT INTO notes(n) VALUES('written after snapshot')"); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyDB(home, dst); err != nil {
		t.Fatal(err)
	}
	if n := notesCount(t, dst); n != 2 {
		t.Fatalf("published database was replaced (%d notes)", n)
	}
	var n int
	if err := old.QueryRow("SELECT count(*) FROM notes").Scan(&n); err != nil || n != 3 {
		t.Fatalf("legacy db changed: %d %v", n, err)
	}
	if tmp, err := filepath.Glob(filepath.Join(filepath.Dir(dst), ".simo-db-*")); err != nil || len(tmp) != 0 {
		t.Fatal(tmp, err)
	}
}

func TestIntegrationLegacyDBFailureBlocksStartupAndCanRetry(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SIMO_HOME", home)
	src := filepath.Join(home, legacyDBName)
	dst := filepath.Join(home, "simo.db")
	if err := os.WriteFile(src, []byte("incomplete db"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse([]string{"-model", "mock"}); err == nil || !strings.Contains(err.Error(), "迁移旧数据库") {
		t.Fatalf("startup accepted unreadable legacy database %v", err)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial new db published", err)
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	openLegacyFixture(t, src)
	if _, err := Parse([]string{"-model", "mock"}); err != nil {
		t.Fatal(err)
	}
	if n := notesCount(t, dst); n != 2 {
		t.Fatal(n)
	}
}

func TestIntegrationLegacyHomePublishesOnlyCompleteDirectory(t *testing.T) {
	userDir := t.TempDir()
	t.Setenv("HOME", userDir)
	t.Setenv("USERPROFILE", userDir)
	t.Setenv("SIMO_HOME", "")
	oldHome := filepath.Join(userDir, legacyHomeDirName)
	newHome := filepath.Join(userDir, ".simo")
	if err := os.Mkdir(oldHome, 0700); err != nil {
		t.Fatal(err)
	}
	oldDB := filepath.Join(oldHome, legacyDBName)
	if err := os.WriteFile(oldDB, []byte("bad legacy data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldHome, "settings.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := HomeDir(); err == nil {
		t.Fatal("accepted incomplete copy")
	}
	if _, err := os.Stat(newHome); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial home published", err)
	}
	if err := os.Remove(oldDB); err != nil {
		t.Fatal(err)
	}
	openLegacyFixture(t, oldDB)
	got, err := HomeDir()
	if err != nil || got != newHome {
		t.Fatal(got, err)
	}
	if _, err := os.Stat(filepath.Join(got, "settings.json")); err != nil {
		t.Fatal(err)
	}
	if n := notesCount(t, filepath.Join(got, legacyDBName)); n != 2 {
		t.Fatal(n)
	}
	if tmp, err := filepath.Glob(filepath.Join(userDir, ".simo-home-*")); err != nil || len(tmp) != 0 {
		t.Fatal(tmp, err)
	}
}

func TestUnitLegacyDBSkipsExplicitNewPathAndExistingDB(t *testing.T) {
	home := t.TempDir()
	if err := migrateLegacyDB(home, filepath.Join(home, "custom.db")); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyDB(home, filepath.Join(home, "simo.db")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "simo.db"), []byte("owned"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, legacyDBName), []byte("do not read"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyDB(home, filepath.Join(home, "simo.db")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(home, "simo.db"))
	if err != nil || string(data) != "owned" {
		t.Fatal(string(data), err)
	}
}
