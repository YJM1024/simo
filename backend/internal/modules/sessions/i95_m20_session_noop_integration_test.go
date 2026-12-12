package sessions

import (
	"errors"
	"testing"
)

func TestIntegrationI95M20SameValueSessionUpdatesAreNoOpsAndChangedValuesWriteOnce(t *testing.T) {
	app := i95OpenSessions(t, t.TempDir())
	ctx := t.Context()
	created, err := app.session.Create(ctx, DefaultSessionID, "Stable title")
	if err != nil {
		t.Fatal(err)
	}

	// This abort guard proves the valid same-value calls do not issue UPDATE at all.
	app.exec(t, `CREATE TRIGGER reject_noop_session_update BEFORE UPDATE ON sessions
		WHEN OLD.id=NEW.id AND OLD.title=NEW.title AND OLD.pinned=NEW.pinned AND OLD.owner_agent_id=NEW.owner_agent_id
		BEGIN SELECT RAISE(ABORT,'same-value update must be skipped'); END`)
	rename, err := app.session.Rename(ctx, created.ID, created.Title)
	if err != nil || rename.Title != created.Title {
		t.Fatalf("same title rename did not return the persisted row: session=%+v err=%v", rename, err)
	}
	pinned, err := app.session.SetPinned(ctx, created.ID, false)
	if err != nil || pinned.Pinned {
		t.Fatalf("same pin state did not return the persisted row: session=%+v err=%v", pinned, err)
	}
	owned, err := app.session.SetOwner(ctx, created.ID, created.OwnerAgentID)
	if err != nil || owned.OwnerAgentID != created.OwnerAgentID {
		t.Fatalf("same owner did not return the persisted row: session=%+v err=%v", owned, err)
	}
	app.exec(t, `DROP TRIGGER reject_noop_session_update`)

	app.exec(t, `CREATE TABLE session_update_audit(id INTEGER PRIMARY KEY,session_id TEXT,title_before TEXT,title_after TEXT,pinned_before INTEGER,pinned_after INTEGER,owner_before TEXT,owner_after TEXT)`)
	app.exec(t, `CREATE TRIGGER audit_session_update AFTER UPDATE ON sessions BEGIN
		INSERT INTO session_update_audit(session_id,title_before,title_after,pinned_before,pinned_after,owner_before,owner_after)
		VALUES(OLD.id,OLD.title,NEW.title,OLD.pinned,NEW.pinned,OLD.owner_agent_id,NEW.owner_agent_id); END`)
	if _, err := app.session.Rename(ctx, created.ID, "Renamed once"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.session.SetPinned(ctx, created.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := app.session.SetOwner(ctx, created.ID, "reviewer"); err != nil {
		t.Fatal(err)
	}
	if got := i95RowCount(t, app, `SELECT count(*) FROM session_update_audit WHERE session_id=?`, created.ID); got != 3 {
		t.Fatalf("changing title, pin and owner must each write exactly once; audit count=%d", got)
	}
	final, err := app.session.Get(ctx, created.ID)
	if err != nil || final.Title != "Renamed once" || !final.Pinned || final.OwnerAgentID != "reviewer" {
		t.Fatalf("new session values were not durably read back: session=%+v err=%v", final, err)
	}

	if _, err := app.session.Archive(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.session.Rename(ctx, created.ID, final.Title); !errors.Is(err, ErrArchived) {
		t.Fatalf("no-op rename bypassed the archived read-only rule: %v", err)
	}
	if _, err := app.session.SetPinned(ctx, created.ID, true); !errors.Is(err, ErrArchived) {
		t.Fatalf("no-op pin bypassed the archived read-only rule: %v", err)
	}
	if _, err := app.session.SetOwner(ctx, created.ID, final.OwnerAgentID); !errors.Is(err, ErrArchived) {
		t.Fatalf("no-op owner bypassed the archived read-only rule: %v", err)
	}
}
