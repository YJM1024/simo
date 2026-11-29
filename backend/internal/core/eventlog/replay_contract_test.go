package eventlog_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/core/store"
	"simo/internal/platform/sqlite"
)

func TestUnitSlowSessionSubscriberCanReconnectWithoutBlockingOtherTabs(t *testing.T) {
	broker := eventlog.NewBroker()
	defer broker.Close()
	slow, stopSlow := broker.Subscribe(nil)
	fast, stopFast := broker.Subscribe(nil)
	defer stopSlow()
	defer stopFast()
	limit := cap(slow)
	for id := 1; id <= limit+1; id++ {
		event := eventlog.Event{ID: int64(id), Type: eventlog.TypeSessionRead}
		broker.Publish(event)
		if received := <-fast; received.ID != event.ID {
			t.Fatalf("responsive tab missed %d, got %d", id, received.ID)
		}
	}
	for id := 1; id <= limit; id++ {
		event, open := <-slow
		if !open || event.ID != int64(id) {
			t.Fatalf("slow tab cursor %d: %+v, open=%t", id, event, open)
		}
	}
	if _, open := <-slow; open {
		t.Fatal("out-of-date subscriber still connected")
	}
	broker.Close()
	late, cancel := broker.Subscribe(t.Context())
	defer cancel()
	if _, open := <-late; open {
		t.Fatal("subscribed to a stopped broker")
	}
}

func TestIntegrationEventReplayResumesAtLastPersistedCursor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "simo.db")
	open := func() (*sqlite.DB, *eventlog.Logger) {
		t.Helper()
		db, err := sqlite.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Migrate(t.Context(), "events", eventlog.Migrations()); err != nil {
			db.Close()
			t.Fatal(err)
		}
		return db, eventlog.New(store.New(db))
	}
	db, log := open()
	t.Cleanup(func() { log.Close(); _ = db.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream, unsubscribe := log.Subscribe(ctx)
	defer unsubscribe()
	cursor := int64(0)
	for _, kind := range []string{eventlog.TypeMessageCreated, eventlog.TypeTaskProgress, eventlog.TypeMessageDone} {
		ev, err := log.Append(ctx, kind, map[string]string{"sessionId": "child"})
		if err != nil {
			t.Fatal(err)
		}
		live := <-stream
		rows, err := log.Replay(ctx, cursor)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || live.ID != ev.ID || rows[0].ID != ev.ID || ev.ID <= cursor || live.Type != kind || string(live.Payload) != `{"sessionId":"child"}` {
			t.Fatalf("live %+v, replay %+v, cursor %d", live, rows, cursor)
		}
		cursor = ev.ID
	}
	if _, err := log.Append(ctx, "hello", nil); !errors.Is(err, eventlog.ErrUnknownEventType) {
		t.Fatalf("connection greeting was persisted: %v", err)
	}
	if _, err := log.Append(ctx, eventlog.TypeStatus, make(chan bool)); err == nil {
		t.Fatal("invalid event accepted")
	}
	if last, err := log.LatestID(ctx); err != nil || last != cursor {
		t.Fatalf("rejected event changed cursor: %d %v", last, err)
	}
	log.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	resumedDB, resumed := open()
	defer resumedDB.Close()
	defer resumed.Close()
	rows, err := resumed.Replay(ctx, cursor-1)
	if err != nil || len(rows) != 1 || rows[0].ID != cursor || rows[0].Type != eventlog.TypeMessageDone {
		t.Fatalf("resume returned %+v, %v", rows, err)
	}
}
