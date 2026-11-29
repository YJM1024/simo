package eventlog_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/core/store"
	"simo/internal/platform/sqlite"
)

func TestIntegrationI95SlowLiveConsumerCanReplayDurableRemainderAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(t.Context(), "core/eventlog", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	log := eventlog.New(store.New(db))
	t.Cleanup(log.Close)
	live, unsubscribe := log.Subscribe(t.Context())
	defer unsubscribe()
	entries := make([]eventlog.Entry, 280)
	for i := range entries {
		entries[i] = eventlog.Entry{Type: eventlog.TypeMessageCreated, Payload: map[string]any{"message": i + 1}}
	}
	committed, err := log.AppendWith(t.Context(), entries, nil)
	if err != nil || len(committed) != len(entries) {
		t.Fatalf("could not commit complete backlog: %d, %v", len(committed), err)
	}
	// Reading starts after the producer has outgrown the delivery buffer.
	var cursor int64
	var received int
	for {
		select {
		case frame, ok := <-live:
			if !ok {
				goto disconnected
			}
			if frame.ID != cursor+1 {
				t.Fatalf("live subscriber got out-of-order ID %d after %d", frame.ID, cursor)
			}
			cursor = frame.ID
			received++
		default:
			t.Fatal("overrun subscriber was not removed")
		}
	}
disconnected:
	if received <= 0 || received >= len(entries) {
		t.Fatalf("fixture did not exhaust the live buffer: %d", received)
	}
	log.Close()
	closed, unsubscribe := log.Subscribe(t.Context())
	defer unsubscribe()
	if _, ok := <-closed; ok {
		t.Fatal("closed logger accepted a new live subscriber")
	}
	late, err := log.Append(t.Context(), eventlog.TypeMessageDone, map[string]any{"message": "completed during shutdown"})
	if err != nil || late.ID != committed[len(committed)-1].ID+1 {
		t.Fatalf("closing the live broadcast discarded a late durable outcome: %+v / %v", late, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	next := eventlog.New(store.New(reopened))
	defer next.Close()
	batch, err := next.Replay(t.Context(), cursor)
	if err != nil || len(batch) != len(entries)-received+1 || batch[0].ID != cursor+1 || batch[len(batch)-1].ID != late.ID ||
		!strings.Contains(string(batch[len(batch)-1].Payload), "completed during shutdown") {
		t.Fatalf("replay lost event after an interrupted consumer: %d events, %v", len(batch), err)
	}
}

func TestIntegrationI95EventReplayReturnsFailureForPartiallyUnreadableStore(t *testing.T) {
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(t.Context(), "core/eventlog", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	apply := func(statement string) {
		t.Helper()
		if err := db.Write(t.Context(), func(ctxTx *sql.Tx) error {
			_, err := ctxTx.ExecContext(t.Context(), statement)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	log := eventlog.New(store.New(db))
	defer log.Close()
	for _, text := range []string{"first", "second"} {
		if _, err := log.Append(t.Context(), eventlog.TypeMessageCreated, text); err != nil {
			t.Fatal(err)
		}
	}
	apply(`UPDATE events SET at='broken prior timestamp' WHERE id=2`)
	if batch, err := log.Replay(t.Context(), 0); err == nil || !strings.Contains(err.Error(), "扫描事件失败") || batch != nil {
		t.Fatalf("replay published a partial batch: %v, %v", batch, err)
	}
	apply(`UPDATE events SET at=2 WHERE id=2`)
	apply(`ALTER TABLE events RENAME TO retained_events`)
	if _, err := log.Replay(t.Context(), 0); err == nil || !strings.Contains(err.Error(), "查询事件失败") {
		t.Fatalf("missing log was reported as valid empty replay: %v", err)
	}
	if _, err := log.LatestID(t.Context()); err == nil || !strings.Contains(err.Error(), "读取最新事件 id 失败") {
		t.Fatalf("missing log published an empty cursor: %v", err)
	}
	apply(`ALTER TABLE retained_events RENAME TO events`)
	if batch, err := log.Replay(context.Background(), 0); err != nil || len(batch) != 2 || batch[1].ID != 2 {
		t.Fatalf("restored log lost a committed event: %v, %v", batch, err)
	}
}
