package sessions

import (
	"context"
	"database/sql"
	"log/slog"
	"path/filepath"
	"testing"

	corespec "simo/internal/core/spec"
	"simo/internal/core/store"
	"simo/internal/platform/sqlite"
)

func TestIntegrationArchiveAndRestoreRollBackTogetherInSQLite(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "archive.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	m := New(store.New(db), slog.New(slog.DiscardHandler))
	if err := db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	child, err := m.Create(ctx, DefaultSessionID, "复核账目")
	if err != nil {
		t.Fatal(err)
	}
	write := func(query string, args ...any) {
		t.Helper()
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, query, args...)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	write(`UPDATE specs SET goal = ?, acceptance_keys = ?, evidence = ? WHERE session_id = ?`, "原始目标", `["signed"]`, `["signed"]`, child.ID)
	assertState := func(archived int64, status string, version int) {
		t.Helper()
		saved, err := m.Get(ctx, child.ID)
		if err != nil || saved.Archived != archived || saved.Title != child.Title || saved.ParentID != child.ParentID {
			t.Fatalf("session changed independently: %+v / %v", saved, err)
		}
		spec, err := m.GetBySession(ctx, child.ID)
		if err != nil || spec.Status != status || spec.Version != version || spec.Goal != "原始目标" ||
			len(spec.AcceptanceKeys) != 1 || spec.AcceptanceKeys[0] != "signed" || len(spec.Evidence) != 1 || spec.Evidence[0] != "signed" {
			t.Fatalf("spec changed independently or lost evidence: %+v / %v", spec, err)
		}
	}
	for _, op := range []struct {
		apply       func(context.Context, string) (Session, error)
		beforeFlag  int64
		beforeState string
		afterFlag   int64
		afterState  string
		version     int
	}{
		{m.Archive, 0, corespec.StatusDraft, 1, corespec.StatusArchived, 1},
		{m.Unarchive, 1, corespec.StatusArchived, 0, corespec.StatusConfirmed, 2},
	} {
		write(`CREATE TRIGGER reject_test_spec_status BEFORE UPDATE OF status ON specs
			BEGIN SELECT RAISE(ABORT, 'spec status write intentionally rejected'); END`)
		if _, err := op.apply(ctx, child.ID); err == nil {
			t.Fatal("database rejected spec write but operation succeeded")
		}
		assertState(op.beforeFlag, op.beforeState, op.version)
		write(`DROP TRIGGER reject_test_spec_status`)
		if got, err := op.apply(ctx, child.ID); err != nil || got.Archived != op.afterFlag {
			t.Fatalf("retry rejected or returned inconsistent state: %+v / %v", got, err)
		}
		assertState(op.afterFlag, op.afterState, op.version+1)
	}
}
