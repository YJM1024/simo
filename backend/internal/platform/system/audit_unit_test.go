package system

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	"simo/internal/core/store"
	"simo/internal/platform/config"
	"simo/internal/platform/sqlite"
)

func openUnitSystemDatabase(t *testing.T, path string) (*sqlite.DB, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectPing()
	mock.ExpectBegin()
	mock.ExpectExec("CREATE TABLE IF NOT EXISTS schema_migrations").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT OR IGNORE INTO schema_migrations").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	database, err := sqlite.OpenWithConnector(path, func(string, string) (*sql.DB, error) {
		return sqlDB, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mock.ExpectClose()
		if err := database.Close(); err != nil {
			t.Error(err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	return database, mock
}

func TestUnitSystemAuditProjectionFailsClosedOnStorageFaultsAndHidesUnapprovedFields(t *testing.T) {
	database, mock := openUnitSystemDatabase(t, filepath.Join(t.TempDir(), "audit.db"))
	s := New(config.Config{}, database, nil)
	fixture := systemFixture{service: s, mux: http.NewServeMux()}
	s.Register(fixture.mux)
	const route = "/api/system/audit"
	const query = `SELECT id, at, type, payload FROM events`
	columns := []string{"id", "at", "type", "payload"}
	mock.ExpectQuery(query).WithArgs(0, 0, 3).WillReturnRows(sqlmock.NewRows(columns).
		AddRow(9, 100, "tool.call", `{"sessionId":"sess-alpha","tool":"inspect-v1","action":"private/value","decision":"allow_once","risk":"R3","apiKey":"not-in-projection","args":"not-in-projection"}`).
		AddRow(8, 94, "capability.changed", `{"action":"`+strings.Repeat("x", 129)+`","decision":"arbitrary text","risk":"R999"}`).
		AddRow(7, 80, "system.backup.created", `{}`)).RowsWillBeClosed()
	type page struct {
		Events     []auditEvent
		NextBefore int64
	}
	out := fixture.call(t, http.MethodGet, route+"?limit=2", nil, http.StatusOK)
	first := decodeSystem[page](t, out)
	if len(first.Events) != 2 || first.NextBefore != 8 || strings.Contains(out.Body.String(), "not-in-projection") {
		t.Fatalf("audit page did not apply safe pagination and field projection: %s", out.Body)
	}
	if event := first.Events[0]; event != (auditEvent{ID: 9, At: 100, Type: "tool.call", SessionID: "sess-alpha", Tool: "inspect-v1", Result: "allow_once", Risk: "R3"}) {
		t.Fatalf("recent permitted audit fields changed: %+v", event)
	}
	if event := first.Events[1]; event != (auditEvent{ID: 8, At: 94, Type: "capability.changed"}) {
		t.Fatalf("malformed or unexpectedly long fields appeared in the projection: %+v", event)
	}
	mock.ExpectQuery(query).WithArgs(8, 8, 3).WillReturnRows(sqlmock.NewRows(columns).
		AddRow(7, 80, "system.backup.created", `{`)).RowsWillBeClosed()
	last := decodeSystem[page](t, fixture.call(t, http.MethodGet, route+"?limit=2&before=8", nil, http.StatusOK))
	if len(last.Events) != 1 || last.Events[0] != (auditEvent{ID: 7, At: 80, Type: "system.backup.created"}) || last.NextBefore != 0 {
		t.Fatalf("cursor or malformed payload caused an invented audit outcome: %+v", last)
	}

	fault := errors.New("database read failed")
	mock.ExpectQuery(query).WithArgs(0, 0, 51).WillReturnError(fault)
	fixture.call(t, http.MethodGet, route, nil, http.StatusInternalServerError)
	mock.ExpectQuery(query).WithArgs(0, 0, 51).WillReturnRows(sqlmock.NewRows(columns).
		AddRow("invalid-id", 100, "tool.call", `{}`)).RowsWillBeClosed()
	fixture.call(t, http.MethodGet, route, nil, http.StatusInternalServerError)
	mock.ExpectQuery(query).WithArgs(0, 0, 51).WillReturnRows(sqlmock.NewRows(columns).
		AddRow(9, 100, "tool.call", `{}`).AddRow(8, 94, "tool.call", `{}`).RowError(1, fault)).RowsWillBeClosed()
	out = fixture.call(t, http.MethodGet, route, nil, http.StatusInternalServerError)
	if strings.Contains(out.Body.String(), `"events"`) {
		t.Fatalf("an interrupted database read exposed a partial success: %s", out.Body)
	}
}

func expectAuditCommitMode(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("PRAGMA synchronous").WithoutArgs().WillReturnRows(sqlmock.NewRows([]string{"synchronous"}).AddRow(1))
	mock.ExpectExec("PRAGMA synchronous=FULL").WithoutArgs().WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectBegin()
}

func TestUnitSystemRecoveryAuditRecordsOneSafeDecisionForEachFinalResult(t *testing.T) {
	database, mock := openUnitSystemDatabase(t, filepath.Join(t.TempDir(), "audit.db"))
	events := eventlog.New(store.New(database))
	defer events.Close()
	recovery := NewRecovery(config.Config{})
	if err := recovery.Record(t.Context(), events); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		success bool
		payload string
	}{
		{true, `{"action":"backup.restore","decision":"applied"}`},
		{false, `{"action":"backup.restore","decision":"failed"}`},
	} {
		expectAuditCommitMode(mock)
		mock.ExpectExec("INSERT INTO events").WithArgs(sqlmock.AnyArg(), eventlog.TypeBackupApplied, tc.payload).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()
		mock.ExpectExec("PRAGMA synchronous=1").WillReturnResult(sqlmock.NewResult(0, 0))
		recovery.result = &recoveryResult{Success: tc.success, Kind: "restore", Error: "private local path"}
		if err := recovery.Record(t.Context(), events); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUnitP8RecoveryAuditRetriesAfterStorageFailureWithoutRepeatingAnAttempt(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	directory, err := ensureBackupDir(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "last-result.json")
	db, mock := openUnitSystemDatabase(t, cfg.DBPath)
	events := eventlog.New(store.New(db))
	defer events.Close()
	record := func() error { return NewRecovery(cfg).Record(t.Context(), events) }
	if err := record(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("unreadable JSON"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := record(); err == nil {
		t.Fatal("corrupt local recovery result was reported as audited")
	}
	result := recoveryResult{ID: operationID("manual"), Kind: "restore", Error: "confidential local path"}
	if err := writeLocalJSON(path, result); err != nil {
		t.Fatal(err)
	}
	if err := record(); err != nil {
		t.Fatalf("legacy result without an attempt was replayed: %v", err)
	}
	result.Attempt = operationID("manual")
	if err := writeLocalJSON(path, result); err != nil {
		t.Fatal(err)
	}
	const query = "SELECT EXISTS"
	fault := errors.New("temporary audit storage failure")
	expectAuditCommitMode(mock)
	mock.ExpectQuery(query).WithArgs(eventlog.TypeBackupApplied, result.Attempt).WillReturnError(fault)
	mock.ExpectRollback()
	mock.ExpectExec("PRAGMA synchronous=1").WillReturnResult(sqlmock.NewResult(0, 0))
	if err := record(); !errors.Is(err, fault) {
		t.Fatalf("failed audit operation reported unrelated error: %v", err)
	}
	expectAuditCommitMode(mock)
	mock.ExpectQuery(query).WithArgs(eventlog.TypeBackupApplied, result.Attempt).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	payload := `{"action":"backup.restore","attempt":"` + result.Attempt + `","decision":"failed"}`
	mock.ExpectExec("INSERT INTO events").WithArgs(sqlmock.AnyArg(), eventlog.TypeBackupApplied, payload).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	mock.ExpectExec("PRAGMA synchronous=1").WillReturnResult(sqlmock.NewResult(0, 0))
	if err := record(); err != nil {
		t.Fatalf("audit did not recover after a temporary storage failure: %v", err)
	}
	expectAuditCommitMode(mock)
	mock.ExpectQuery(query).WithArgs(eventlog.TypeBackupApplied, result.Attempt).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectRollback()
	mock.ExpectExec("PRAGMA synchronous=1").WillReturnResult(sqlmock.NewResult(0, 0))
	if err := record(); err != nil {
		t.Fatalf("reopening an audited attempt returned an error: %v", err)
	}
}
