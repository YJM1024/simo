package sqlite

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Both files are real SQLite volumes. A valid platform header alone is not a
// license to replace a live database with unreadable migration metadata.
func TestIntegrationSQLiteCompatibilityRejectsMalformedModuleVersionsBeforeReplacingLiveData(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	current := filepath.Join(dir, "active.db")
	candidate := filepath.Join(dir, "candidate.db")
	write := func(path, stmt string) {
		t.Helper()
		db, err := sql.Open("sqlite", databaseURI(path))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	setup := "CREATE TABLE schema_migrations(module TEXT,version INTEGER); INSERT INTO schema_migrations VALUES('__platform__',1);"
	write(current, setup+"INSERT INTO schema_migrations VALUES('sessions',2)")
	write(candidate, setup+"INSERT INTO schema_migrations VALUES('sessions','damaged')")
	original, err := os.ReadFile(current)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySnapshot(ctx, candidate); err != nil {
		t.Fatal(err)
	}
	if err := VerifyCompatibleSnapshot(ctx, candidate, current); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("invalid candidate accepted: %v", err)
	}
	write(candidate, "UPDATE schema_migrations SET version=1 WHERE module='sessions'")
	if err := VerifyCompatibleSnapshot(ctx, candidate, current); err != nil {
		t.Fatalf("valid older schema rejected: %v", err)
	}
	if after, err := os.ReadFile(current); err != nil || string(after) != string(original) {
		t.Fatalf("schema probe changed live data: %v", err)
	}
	write(current, "UPDATE schema_migrations SET version='damaged' WHERE module='sessions'")
	if err := VerifyCompatibleSnapshot(ctx, candidate, current); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("invalid local migration version accepted: %v", err)
	}
}
