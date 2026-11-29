package memory

import (
	"context"
	"database/sql"
	"log/slog"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"simo/internal/core/eventlog"
)

type sol95SQLStore struct{ db *sql.DB }

func (s sol95SQLStore) Query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return s.db.QueryContext(ctx, query, args...)
}

func (s sol95SQLStore) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	return s.db.QueryRowContext(ctx, query, args...)
}

func (s sol95SQLStore) Write(ctx context.Context, write func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := write(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type sol95Event struct {
	typ     string
	payload any
}

type sol95Events struct {
	*eventlog.Broker
	log      []sol95Event
	err      error
	onAppend func()
}

func (e *sol95Events) Append(_ context.Context, typ string, payload any) (eventlog.Event, error) {
	e.log = append(e.log, sol95Event{typ, payload})
	if e.onAppend != nil {
		e.onAppend()
	}
	return eventlog.Event{}, e.err
}

func sol95Module(t *testing.T) (*Module, sqlmock.Sqlmock, *sol95Events) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	events := &sol95Events{Broker: eventlog.NewBroker()}
	m := &Module{
		store: sol95SQLStore{db}, events: events, log: slog.New(slog.DiscardHandler),
		v3Read: true, taskTitle: make(map[string]string),
	}
	t.Cleanup(func() {
		events.Close()
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
		mock.ExpectClose()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return m, mock, events
}

func TestUnitSol95MemoryKeepsNilDependenciesInPublicConstructor(t *testing.T) {
	m := New(nil, nil, slog.New(slog.DiscardHandler))
	if m.store != nil || m.events != nil || m.taskTitle == nil {
		t.Fatalf("nil dependency became typed interface value: %T, %T", m.store, m.events)
	}
}
