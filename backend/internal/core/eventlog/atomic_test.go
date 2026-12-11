package eventlog_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/core/store"
	"simo/internal/platform/sqlite"
)

func TestUnitEventBatchRejectsAllEntriesBeforeChangingState(t *testing.T) {
	log := eventlog.New(nil)
	for _, entry := range []eventlog.Entry{{Type: "not in contract"}, {Type: eventlog.TypeStatus, Payload: make(chan bool)}} {
		writes := 0
		ev, err := log.AppendWith(context.Background(), []eventlog.Entry{{Type: eventlog.TypeReplyCreated, Payload: "valid"}, entry}, func(*sql.Tx) error { writes++; return nil })
		if err == nil || len(ev) != 0 || writes != 0 {
			t.Fatalf("partial batch %v %d %v", ev, writes, err)
		}
	}
}

func TestUnitPreparedEventBatchRejectsEntriesAndRollsBackChange(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "prepared-events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(ctx, "eventlog", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	st := store.New(db)
	log := eventlog.New(st)
	defer log.Close()
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("CREATE TABLE operations(id TEXT PRIMARY KEY)")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.AppendPrepared(ctx, func(tx *sql.Tx) ([]eventlog.Entry, error) {
		if _, err := tx.Exec("INSERT INTO operations VALUES('rolled-back')"); err != nil {
			return nil, err
		}
		return []eventlog.Entry{{Type: "not persisted", Payload: "invalid"}}, nil
	}); err == nil {
		t.Fatal("invalid prepared event batch committed")
	}
	var count int
	if err := st.QueryRow(ctx, "SELECT COUNT(*) FROM operations").Scan(&count); err != nil || count != 0 {
		t.Fatalf("prepared state survived invalid event batch: %d / %v", count, err)
	}
}

func TestUnitPreparedEventBatchRequiresCallbackAndRollsBackCallbackFailure(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "prepared-callback.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(ctx, "eventlog", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	st := store.New(db)
	log := eventlog.New(st)
	defer log.Close()
	if _, err := log.AppendPrepared(ctx, nil); err == nil {
		t.Fatal("nil preparation callback was accepted")
	}
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("CREATE TABLE operations(id TEXT PRIMARY KEY)")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	callbackFailure := errors.New("state preparation failed")
	if events, err := log.AppendPrepared(ctx, func(tx *sql.Tx) ([]eventlog.Entry, error) {
		if _, err := tx.Exec("INSERT INTO operations VALUES('rolled-back')"); err != nil {
			return nil, err
		}
		return nil, callbackFailure
	}); !errors.Is(err, callbackFailure) || len(events) != 0 {
		t.Fatalf("callback failure result = %+v / %v", events, err)
	}
	var count int
	if err := st.QueryRow(ctx, "SELECT COUNT(*) FROM operations").Scan(&count); err != nil || count != 0 {
		t.Fatalf("callback mutation survived rollback: %d / %v", count, err)
	}
	if events, err := log.Replay(ctx, 0); err != nil || len(events) != 0 {
		t.Fatalf("callback failure published durable events: %+v / %v", events, err)
	}
}

func TestIntegrationEventBatchCommitReplayAndRollback(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(ctx, "eventlog", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	st := store.New(db)
	log := eventlog.New(st)
	defer log.Close()
	live, stop := log.Subscribe(t.Context())
	defer stop()
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("CREATE TABLE operations(name TEXT PRIMARY KEY)")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	entries := []eventlog.Entry{{Type: eventlog.TypeMessageCreated, Payload: "request"}, {Type: eventlog.TypeReplyCreated, Payload: "response"}}
	change := func(tx *sql.Tx) error { _, err := tx.Exec("INSERT INTO operations VALUES('once')"); return err }
	err = st.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("CREATE TRIGGER reject_second BEFORE INSERT ON events WHEN NEW.type='reply.created' BEGIN SELECT RAISE(ABORT,'fault');END")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if ev, err := log.AppendWith(ctx, entries, change); err == nil || len(ev) != 0 {
		t.Fatal(ev, err)
	}
	var count int
	if err := st.QueryRow(ctx, "SELECT COUNT(*) FROM operations").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	logged, err := log.Replay(ctx, 0)
	if err != nil || len(logged) != 0 {
		t.Fatal(logged, err)
	}
	select {
	case ev := <-live:
		t.Fatalf("rolled-back event was published %+v", ev)
	default:
	}
	if err := st.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec("DROP TRIGGER reject_second"); return err }); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("client change failed")
	if _, err := log.AppendWith(ctx, entries, func(*sql.Tx) error { return failed }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	ev, err := log.AppendWith(ctx, entries, change)
	if err != nil || len(ev) != 2 {
		t.Fatal(ev, err)
	}
	logged, err = log.Replay(ctx, 0)
	if err != nil || len(logged) != 2 {
		t.Fatal(logged, err)
	}
	for i, e := range ev {
		select {
		case received := <-live:
			if received.ID != e.ID || received.ID != logged[i].ID || received.Type != entries[i].Type {
				t.Fatal(received, e, logged[i])
			}
		case <-time.After(time.Second):
			t.Fatal("durable event missing")
		}
	}
	if err := st.QueryRow(ctx, "SELECT COUNT(*) FROM operations").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestIntegrationPreparedEventBatchCommitsGeneratedReceiptBeforePublication(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "prepared-receipt.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(ctx, "eventlog", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	st := store.New(db)
	log := eventlog.New(st)
	defer log.Close()
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("CREATE TABLE receipts(id TEXT PRIMARY KEY, status TEXT NOT NULL)")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	live, stop := log.Subscribe(t.Context())
	defer stop()
	events, err := log.AppendPrepared(ctx, func(tx *sql.Tx) ([]eventlog.Entry, error) {
		if _, err := tx.Exec("INSERT INTO receipts VALUES('receipt-1','done')"); err != nil {
			return nil, err
		}
		var status string
		if err := tx.QueryRow("SELECT status FROM receipts WHERE id='receipt-1'").Scan(&status); err != nil {
			return nil, err
		}
		return []eventlog.Entry{
			{Type: eventlog.TypeMessageCreated, Payload: map[string]any{"id": "receipt-1", "status": status}},
			{Type: eventlog.TypeTaskUpdated, Payload: map[string]any{"id": "task-1", "status": status}},
		}, nil
	})
	if err != nil || len(events) != 2 || events[0].ID >= events[1].ID {
		t.Fatalf("prepared receipt events = %+v / %v", events, err)
	}
	var status string
	if err := st.QueryRow(ctx, "SELECT status FROM receipts WHERE id='receipt-1'").Scan(&status); err != nil || status != "done" {
		t.Fatalf("prepared receipt state = %q / %v", status, err)
	}
	for i, want := range events {
		select {
		case received := <-live:
			if received.ID != want.ID || received.Type != want.Type {
				t.Fatalf("publication order[%d] = %+v, want %+v", i, received, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("prepared event %d was not published", want.ID)
		}
	}
}
