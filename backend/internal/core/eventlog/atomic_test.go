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
