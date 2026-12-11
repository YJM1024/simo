package sessions

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
)

// commitThenReportFailureStore models the caller losing the commit receipt: the
// SQLite transaction commits, but the adapter reports an error to its caller.
// MaterializeDraft must reconcile from durable state instead of creating a
// duplicate or leaving an in-memory draft behind.
type commitThenReportFailureStore struct {
	sessionStore
	failNextWrite bool
}

func (s *commitThenReportFailureStore) Write(ctx context.Context, fn func(*sql.Tx) error) error {
	err := s.sessionStore.Write(ctx, fn)
	if err == nil && s.failNextWrite {
		s.failNextWrite = false
		return errors.New("commit receipt lost after durable write")
	}
	return err
}

func TestIntegrationSessionDraftReconcilesCommittedSQLiteWriteAndDescendants(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	ctx := t.Context()
	draft, err := a.session.CreateDraft(ctx, DefaultSessionID, "草稿提交恢复")
	if err != nil {
		t.Fatal(err)
	}
	if !a.session.IsDraft(ctx, draft.ID) {
		t.Fatal("new draft was not held in memory before persistence")
	}

	// The adapter commits through the real SQLite store, then loses the receipt.
	// The service must reread that exact ID, clear the draft, and return success.
	a.session.store = &commitThenReportFailureStore{
		sessionStore:  a.session.store,
		failNextWrite: true,
	}
	persisted, materialized, err := a.session.MaterializeDraft(ctx, draft.ID)
	if err != nil || !materialized || persisted.ID != draft.ID || persisted.Title != draft.Title {
		t.Fatalf("materialization did not reconcile durable commit: session=%+v materialized=%v err=%v", persisted, materialized, err)
	}
	if a.session.IsDraft(ctx, draft.ID) {
		t.Fatal("durably persisted draft remained in memory")
	}
	var persistedCount, specCount int
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE id=?`, draft.ID).Scan(&persistedCount); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM specs WHERE session_id=?`, draft.ID).Scan(&specCount); err != nil {
		t.Fatal(err)
	}
	if persistedCount != 1 || specCount != 1 {
		t.Fatalf("expected one durable session and spec, got session=%d spec=%d", persistedCount, specCount)
	}
	if _, materialized, err := a.session.MaterializeDraft(ctx, draft.ID); err != nil || materialized {
		t.Fatalf("repeated materialization was not idempotent: materialized=%v err=%v", materialized, err)
	}
	if _, materialized, err := a.session.MaterializeDraft(ctx, "not-a-draft"); err != nil || materialized {
		t.Fatalf("unknown draft should be a no-op: materialized=%v err=%v", materialized, err)
	}

	child, err := a.session.Create(ctx, DefaultSessionID, "树节点一")
	if err != nil {
		t.Fatal(err)
	}
	grandchild, err := a.session.Create(ctx, child.ID, "树节点二")
	if err != nil {
		t.Fatal(err)
	}
	// Older imported databases may contain a parent cycle. Traversal still
	// returns each durable session once and honors a normalized default depth.
	a.exec(t, `UPDATE sessions SET parent_id=? WHERE id=?`, grandchild.ID, DefaultSessionID)
	if got, err := a.session.DescendantIDs(ctx, "  ", 1); err != nil || len(got) != 0 {
		t.Fatalf("blank root should return an empty descendant set: %v err=%v", got, err)
	}
	if got, err := a.session.DescendantIDs(ctx, "missing-session", 1); err != nil || len(got) != 0 {
		t.Fatalf("unknown root should return an empty descendant set: %v err=%v", got, err)
	}
	got, err := a.session.DescendantIDs(ctx, DefaultSessionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{DefaultSessionID: true, draft.ID: true, child.ID: true, grandchild.ID: true}
	seen := make(map[string]bool, len(got))
	for _, id := range got {
		if !want[id] || seen[id] {
			t.Fatalf("cycle-safe descendant walk contains unexpected/duplicate ID %q: %v", id, got)
		}
		seen[id] = true
	}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("cycle-safe descendant walk = %v, want each of %v exactly once", got, want)
	}
}

func TestIntegrationSessionStartupCleanupToleratesMissingOptionalTables(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	ctx := t.Context()
	empty, err := a.session.Create(ctx, DefaultSessionID, "启动时清理的空会话")
	if err != nil {
		t.Fatal(err)
	}
	// These tables are optional cross-module references or auxiliary projections.
	// Old/partial databases can lack them; startup cleanup must still remove an
	// unreferenced empty session atomically while preserving the root session.
	for _, table := range []string{
		"workflows", "schedules", "teams", "team_members",
		"spec_transitions", "spec_evidence", "session_overviews",
	} {
		a.exec(t, `DROP TABLE `+table)
	}

	i95StartModule(t, a.session)
	if _, err := a.session.Get(ctx, empty.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("startup should remove the unreferenced empty session; get error=%v", err)
	}
	if _, err := a.session.Get(ctx, DefaultSessionID); err != nil {
		t.Fatalf("startup cleanup removed the protected root session: %v", err)
	}
	var sessionCount, specCount int
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE id=?`, empty.ID).Scan(&sessionCount); err != nil {
		t.Fatal(err)
	}
	if err := a.db.QueryRow(ctx, `SELECT count(*) FROM specs WHERE session_id=?`, empty.ID).Scan(&specCount); err != nil {
		t.Fatal(err)
	}
	if sessionCount != 0 || specCount != 0 {
		t.Fatalf("cleanup left orphaned durable records: session=%d spec=%d", sessionCount, specCount)
	}
}
