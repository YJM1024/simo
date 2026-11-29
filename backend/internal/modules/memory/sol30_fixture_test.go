package memory

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

// sol30MockTx uses the explicit transaction input of the memory writers.
func sol30MockTx(t *testing.T) (*sql.Tx, sqlmock.Sqlmock) {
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

func sol30Rows(columns string) *sqlmock.Rows {
	return sqlmock.NewRows(strings.Fields(columns))
}

func sol30Query(mock sqlmock.Sqlmock, query string, args ...driver.Value) *sqlmock.ExpectedQuery {
	return mock.ExpectQuery(regexp.QuoteMeta(query)).WithArgs(args...)
}

func sol30Exec(mock sqlmock.Sqlmock, query string, args ...driver.Value) {
	mock.ExpectExec(regexp.QuoteMeta(query)).WithArgs(args...).WillReturnResult(sqlmock.NewResult(0, 1))
}

type sol30ID struct {
	prefix string
	value  string
}

func (i *sol30ID) Match(v driver.Value) bool {
	s, ok := v.(string)
	if !ok || !strings.HasPrefix(s, i.prefix+"-") || len(s) <= len(i.prefix)+1 {
		return false
	}
	if i.value == "" {
		i.value = s
	}
	return s == i.value
}
