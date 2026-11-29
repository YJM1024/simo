package sessions

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	corespec "simo/internal/core/spec"
	"simo/internal/core/store"
)

type sessionUnitStore struct {
	*sql.DB
	writes sync.Mutex
}

func (s *sessionUnitStore) Query(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return s.QueryContext(ctx, q, args...)
}

func (s *sessionUnitStore) QueryRow(ctx context.Context, q string, args ...any) *sql.Row {
	return s.QueryRowContext(ctx, q, args...)
}

func (s *sessionUnitStore) Write(ctx context.Context, change func(*sql.Tx) error) error {
	s.writes.Lock()
	defer s.writes.Unlock()
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := change(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type sessionUnit struct {
	*Module
	mock sqlmock.Sqlmock
	http *http.ServeMux
}

func newSessionUnit(t *testing.T, opts Options) sessionUnit {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	fixture := sessionUnit{Module: sol30SessionModule(opts), mock: mock, http: http.NewServeMux()}
	fixture.store = &sessionUnitStore{DB: db}
	fixture.Register(fixture.http)
	t.Cleanup(func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
		mock.ExpectClose()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return fixture
}

func (f sessionUnit) request(t *testing.T, method, path, body string, etag string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:5432"
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	res := httptest.NewRecorder()
	f.http.ServeHTTP(res, req)
	return res
}

func (f sessionUnit) query(fragment string, args ...driver.Value) *sqlmock.ExpectedQuery {
	return f.mock.ExpectQuery(regexp.QuoteMeta(fragment)).WithArgs(args...)
}

func (f sessionUnit) exec(fragment string, args ...driver.Value) *sqlmock.ExpectedExec {
	return f.mock.ExpectExec(regexp.QuoteMeta(fragment)).WithArgs(args...)
}

func sessionRows(sessions ...Session) *sqlmock.Rows {
	r := sqlmock.NewRows(strings.Fields("id parent_id title created_at archived pinned owner_agent_id"))
	for _, s := range sessions {
		r.AddRow(s.ID, s.ParentID, s.Title, s.CreatedAt, s.Archived, s.Pinned, s.OwnerAgentID)
	}
	return r
}

const sessionSelect = "SELECT id, parent_id, title, created_at, archived, pinned, owner_agent_id FROM sessions"

func (f sessionUnit) find(id string, rows ...Session) {
	f.query(sessionSelect+" WHERE id = ?", id).WillReturnRows(sessionRows(rows...)).RowsWillBeClosed()
}

func (f sessionUnit) list(rows ...Session) {
	f.query(sessionSelect + " ORDER BY pinned DESC, created_at DESC, id DESC").WillReturnRows(sessionRows(rows...)).RowsWillBeClosed()
}

func (f sessionUnit) has(table string, exists bool) {
	rows := sqlmock.NewRows([]string{"found"})
	if exists {
		rows.AddRow(1)
	}
	f.query("FROM sqlite_master WHERE type='table' AND name", table).WillReturnRows(rows)
}

func (f sessionUnit) oneCount(id string, n int) {
	f.has("messages", true)
	f.query("SELECT COUNT(*) FROM messages WHERE session_id = ? AND internal = 0", id).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(n))
}

func rootAndChild() (Session, Session) {
	return Session{ID: "main", Title: "主会话", OwnerAgentID: "simo", CreatedAt: 10},
		Session{ID: "child", ParentID: "main", Title: "发票复核", OwnerAgentID: "builder", CreatedAt: 20}
}

func specRows(spec corespec.Spec, keysJSON, evidenceJSON, constraintsJSON string) *sqlmock.Rows {
	return sqlmock.NewRows(strings.Fields("id session_id status version acceptance_keys evidence goal constraints current plan executor_agent_id state_reason reopened_count last_injected_version created_at updated_at")).
		AddRow(spec.ID, spec.SessionID, spec.Status, spec.Version, keysJSON, evidenceJSON, spec.Goal, constraintsJSON, spec.Current,
			spec.Plan, spec.ExecutorAgentID, spec.StateReason, spec.ReopenedCount, spec.LastInjectedVersion, spec.CreatedAt, spec.UpdatedAt)
}

const specLookup = "FROM specs WHERE session_id = ?"

func (f sessionUnit) spec(s corespec.Spec, keys, evidence, constraints string) {
	f.query(specLookup, s.SessionID).WillReturnRows(specRows(s, keys, evidence, constraints))
}

func (f sessionUnit) missingSpec(id string) {
	f.query(specLookup, id).WillReturnError(sql.ErrNoRows)
}

func (f sessionUnit) checkArchive(s corespec.Spec, keys, evidence string) {
	f.query("FROM specs WHERE id = ?", s.ID).WillReturnRows(sqlmock.NewRows(strings.Fields("id session_id status version acceptance_keys evidence created_at updated_at")).
		AddRow(s.ID, s.SessionID, s.Status, s.Version, keys, evidence, s.CreatedAt, s.UpdatedAt))
}

func (f sessionUnit) updateSpecRead(s corespec.Spec, keys, evidence string) {
	f.query(specLookup, s.SessionID).WillReturnRows(sqlmock.NewRows(strings.Fields("id session_id status version acceptance_keys evidence created_at updated_at")).
		AddRow(s.ID, s.SessionID, s.Status, s.Version, keys, evidence, s.CreatedAt, s.UpdatedAt))
}

func (f sessionUnit) updateSpecWrite(s corespec.Spec, keys, evidence string) *sqlmock.ExpectedExec {
	return f.exec("ON CONFLICT(id) DO UPDATE SET status=excluded.status", s.ID, s.SessionID, s.Status, s.Version, keys, evidence, s.CreatedAt, sqlmock.AnyArg())
}

func (f sessionUnit) insertSpec(id string, at driver.Value) *sqlmock.ExpectedExec {
	return f.exec("INSERT OR IGNORE INTO specs(", "spec-"+id, id, corespec.StatusDraft, 1, "[]", "[]", at, at)
}

func TestUnitSessionConstructorPreservesOptionalStoreAndWriteFailure(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	without := New(nil, logger)
	if without.store != nil {
		t.Fatal("missing store became a typed nil dependency")
	}
	// An unopened platform store must retain its usual write error, and the
	// business callback must never see a transaction that failed to begin.
	closed := store.New(nil)
	with := New(closed, logger)
	called := false
	err := with.store.Write(t.Context(), func(*sql.Tx) error { called = true; return nil })
	if with.store != closed || err == nil || err.Error() != "数据库未打开" || called {
		t.Fatalf("constructor changed closed-store semantics: callback=%v error=%v", called, err)
	}
}
