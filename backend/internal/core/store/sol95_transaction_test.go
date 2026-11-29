package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/platform/sqlite"
)

func TestUnitStoreForwardsRollbackRowsAndExplicitCheckpoint(t *testing.T) {
	raw, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = raw.Close()
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	mock.ExpectBegin()
	mock.ExpectExec("CREATE TABLE IF NOT EXISTS schema_migrations").WithoutArgs().WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT OR IGNORE INTO schema_migrations").WithoutArgs().WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	path := filepath.Join(t.TempDir(), "unit.db")
	db, err := sqlite.OpenWithConnector(path, func(string, string) (*sql.DB, error) { return raw, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	st := New(db)
	if st.Path() != path {
		t.Fatalf("diagnostic path = %s, want %s", st.Path(), path)
	}
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE notes SET text").WithArgs("draft", 7).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectRollback()
	discard := errors.New("mutation interrupted")
	ctx := t.Context()
	err = st.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE notes SET text=? WHERE id=?", "draft", 7); err != nil {
			return err
		}
		return discard
	})
	if !errors.Is(err, discard) {
		t.Fatalf("rollback cause = %v", err)
	}
	mock.ExpectQuery("SELECT text FROM notes WHERE id").WithArgs(7).
		WillReturnRows(sqlmock.NewRows([]string{"text"}).AddRow("accepted"))
	var current string
	if err := st.QueryRow(ctx, "SELECT text FROM notes WHERE id=?", 7).Scan(&current); err != nil || current != "accepted" {
		t.Fatalf("current record = %q, %v", current, err)
	}
	mock.ExpectQuery("SELECT id FROM notes WHERE owner").WithArgs("root").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	rows, err := st.Query(ctx, "SELECT id FROM notes WHERE owner=?", "root")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var id int
	if !rows.Next() || rows.Scan(&id) != nil || id != 7 || rows.Next() || rows.Err() != nil {
		t.Fatalf("owner note ID = %d, row error %v", id, rows.Err())
	}
	mock.ExpectExec("PRAGMA wal_checkpoint").WithoutArgs().WillReturnResult(sqlmock.NewResult(0, 0))
	if err := st.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	mock.ExpectClose()
}
