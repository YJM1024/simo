package sessions

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	corespec "simo/internal/core/spec"
)

func sol30SessionTx(t *testing.T) (*sql.Tx, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectBegin()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mock.ExpectRollback()
		if err := tx.Rollback(); err != nil {
			t.Error(err)
		}
		mock.ExpectClose()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	return tx, mock
}

func TestUnitSol30SessionSchemaMigratesLegacyRowsWithoutReplacingOwnership(t *testing.T) {
	tx, db := sol30SessionTx(t)
	m := sol30SessionModule(Options{})
	change := func(sqlPrefix string) *sqlmock.ExpectedExec {
		return db.ExpectExec("^" + regexp.QuoteMeta(sqlPrefix)).WillReturnResult(sqlmock.NewResult(0, 1))
	}
	change("CREATE TABLE IF NOT EXISTS sessions (")
	change("INSERT OR IGNORE INTO sessions(id, title, created_at, archived) VALUES (?, ?, ?, 0)").WithArgs(DefaultSessionID, DefaultSessionTitle, sqlmock.AnyArg())
	change("ALTER TABLE sessions ADD COLUMN parent_id TEXT NOT NULL DEFAULT ''")
	change("UPDATE sessions SET parent_id = '' WHERE id = ?").WithArgs(DefaultSessionID)
	change("CREATE INDEX IF NOT EXISTS idx_sessions_parent ON sessions(parent_id, created_at)")
	change("CREATE TABLE IF NOT EXISTS specs (")
	change("CREATE INDEX IF NOT EXISTS idx_specs_session ON specs(session_id)")
	change("INSERT OR IGNORE INTO specs(id, session_id, status, version, acceptance_keys, evidence, created_at, updated_at) SELECT 'spec-' || id, id, 'draft', 1, '[]', '[]', created_at, created_at FROM sessions")
	change("CREATE TABLE IF NOT EXISTS session_overviews (")
	change("ALTER TABLE sessions ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0")
	change("ALTER TABLE sessions ADD COLUMN owner_agent_id TEXT NOT NULL DEFAULT 'simo'")
	change("UPDATE sessions SET owner_agent_id = 'simo' WHERE owner_agent_id = ''")
	for _, stmt := range []string{
		"ALTER TABLE specs ADD COLUMN goal TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE specs ADD COLUMN constraints TEXT NOT NULL DEFAULT '[]'",
		"ALTER TABLE specs ADD COLUMN current TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE specs ADD COLUMN plan TEXT NOT NULL DEFAULT '{}'",
		"ALTER TABLE specs ADD COLUMN executor_agent_id TEXT NOT NULL DEFAULT 'agent:task-npc'",
		"ALTER TABLE specs ADD COLUMN state_reason TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE specs ADD COLUMN reopened_count INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE specs ADD COLUMN last_injected_version INTEGER NOT NULL DEFAULT 0",
		"UPDATE specs SET executor_agent_id = 'agent:task-npc' WHERE executor_agent_id = ''",
		"CREATE TABLE IF NOT EXISTS spec_transitions (",
		"CREATE INDEX IF NOT EXISTS idx_spec_transitions_spec ON spec_transitions(spec_id, version)",
		"CREATE TABLE IF NOT EXISTS spec_evidence (",
		"ALTER TABLE session_overviews ADD COLUMN source_spec_version INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE session_overviews ADD COLUMN dirty INTEGER NOT NULL DEFAULT 0",
		"INSERT OR IGNORE INTO spec_evidence(id, spec_id, session_id, acceptance_key, task_id, kind, ref, hash, created_at) SELECT 'ev-migrate-' || id, id, session_id, 'legacy', '', 'user_confirm', id, '', updated_at FROM specs",
	} {
		change(stmt)
	}
	for i, migration := range m.Migrations() {
		if migration.Version > 6 {
			break
		}
		if migration.Version != i+1 {
			t.Fatalf("missing legacy compatibility step before version %d", migration.Version)
		}
		if err := migration.Up(t.Context(), tx); err != nil {
			t.Fatalf("migration %d: %v", migration.Version, err)
		}
	}
}

func TestUnitSol30SessionMigrationReturnsFailureBeforeBackfill(t *testing.T) {
	for _, tc := range []struct {
		version int
		stmt    string
	}{
		{1, "CREATE TABLE IF NOT EXISTS sessions ("},
		{2, "ALTER TABLE sessions ADD COLUMN parent_id"},
		{3, "CREATE TABLE IF NOT EXISTS specs ("},
		{5, "ALTER TABLE sessions ADD COLUMN pinned"},
		{6, "ALTER TABLE specs ADD COLUMN goal"},
	} {
		t.Run(fmt.Sprintf("version %d", tc.version), func(t *testing.T) {
			tx, db := sol30SessionTx(t)
			writeErr := errors.New("injected schema change failure")
			db.ExpectExec("^" + regexp.QuoteMeta(tc.stmt)).WillReturnError(writeErr)
			migration := migrations()[tc.version-1]
			if err := migration.Up(t.Context(), tx); !errors.Is(err, writeErr) {
				t.Fatalf("migration %d returned %v, want original failure %v", migration.Version, err, writeErr)
			}
		})
	}
}

func TestUnitSol30SessionInitialSpecHasScopedIdentityAndEmptyAcceptanceArrays(t *testing.T) {
	tx, db := sol30SessionTx(t)
	session := Session{ID: "child-archive", ParentID: "main", CreatedAt: 310}
	spec := specFromSession(session)
	if spec.SessionID != session.ID || spec.ID != "spec-child-archive" || spec.Version != 1 || spec.Status != corespec.StatusDraft || spec.CreatedAt != 310 || spec.UpdatedAt != 310 {
		t.Fatalf("initial spec = %+v", spec)
	}
	db.ExpectExec(`^INSERT OR IGNORE INTO specs\(`).
		WithArgs("spec-child-archive", "child-archive", "draft", 1, "[]", "[]", int64(310), int64(310)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	if err := insertSpecTx(t.Context(), tx, spec); err != nil {
		t.Fatalf("idempotent write returned failure: %v", err)
	}
	writeErr := errors.New("spec store rejected insert")
	db.ExpectExec(`^INSERT OR IGNORE INTO specs\(`).
		WithArgs("spec-child-archive", "child-archive", "draft", 1, `["task:trade"]`, `["receipt:02"]`, int64(310), int64(310)).
		WillReturnError(writeErr)
	spec.AcceptanceKeys = []string{"task:trade"}
	spec.Evidence = []string{"receipt:02"}
	if err := insertSpecTx(t.Context(), tx, spec); !errors.Is(err, writeErr) {
		t.Fatalf("expected original write failure, got %v", err)
	}
}
