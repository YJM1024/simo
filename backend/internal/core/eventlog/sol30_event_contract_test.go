package eventlog

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestUnitEventAppendRejectsUnknownAndUnserializableEventsBeforePublishing(t *testing.T) {
	log := New(nil)
	defer log.Close()
	stream, unsubscribe := log.Subscribe(nil)
	defer unsubscribe()

	ev, err := log.Append(t.Context(), "hello", map[string]any{"ready": true})
	if !errors.Is(err, ErrUnknownEventType) || ev.ID != 0 || ev.Payload != nil {
		t.Fatalf("greeting append = %+v, %v", ev, err)
	}
	ev, err = log.Append(t.Context(), TypeTaskUpdated, make(chan string))
	var invalid *json.UnsupportedTypeError
	if !errors.As(err, &invalid) || ev.ID != 0 || ev.Payload != nil {
		t.Fatalf("invalid payload append = %+v, %v", ev, err)
	}
	select {
	case got := <-stream:
		t.Fatalf("invalid event reached subscriber: %+v", got)
	default:
	}
	for _, typ := range []string{TypeTaskUpdated, TypeTaskConfirmed, TypeUsageRecorded, TypePermissionChange, TypeSessionRead} {
		if !IsPersistedType(typ) {
			t.Errorf("registered event %q is missing from the persistent contract", typ)
		}
	}
	if IsPersistedType("hello") || IsPersistedType("") {
		t.Fatal("connection frame or empty type entered the persistent contract")
	}
}

func TestUnitBrokerCancelsOneSubscriptionWithoutInterruptingItsPeer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		broker := NewBroker()
		defer broker.Close()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		first, unsubscribe := broker.Subscribe(ctx)
		defer unsubscribe()
		other, stopOther := broker.Subscribe(nil)
		defer stopOther()
		broker.Publish(Event{ID: 4, Type: TypeTaskProgress})
		cancel()
		synctest.Wait()
		select {
		case ev, open := <-first:
			if !open || ev.ID != 4 {
				t.Fatalf("first queued event = %+v, open = %t", ev, open)
			}
		default:
			t.Fatal("first subscription missed its queued event")
		}
		select {
		case _, open := <-first:
			if open {
				t.Fatal("cancelled subscription still delivered an event")
			}
		default:
			t.Fatal("cancelled subscription is still open")
		}
		unsubscribe()
		unsubscribe()
		broker.Publish(Event{ID: 5, Type: TypeTaskUpdated})
		for _, id := range []int64{4, 5} {
			select {
			case ev, open := <-other:
				if !open || ev.ID != id {
					t.Fatalf("peer event = %+v, open = %t, want %d", ev, open, id)
				}
			default:
				t.Fatalf("peer missed event %d", id)
			}
		}
	})
}

func TestUnitEventLoggerCloseDrainsDeliveredEventsAndRejectsFutureSubscriptions(t *testing.T) {
	log := New(nil)
	first, cancelFirst := log.Subscribe(nil)
	second, cancelSecond := log.Subscribe(nil)
	defer cancelFirst()
	defer cancelSecond()
	log.broker.Publish(Event{ID: 9, Type: TypeReplyDone})
	log.Close()
	log.Close()
	log.broker.Publish(Event{ID: 10, Type: TypeReplyDelta})
	for _, stream := range []<-chan Event{first, second} {
		select {
		case ev, open := <-stream:
			if !open || ev.ID != 9 {
				t.Fatalf("closing dropped a delivered event: %+v, open = %t", ev, open)
			}
		default:
			t.Fatal("closing did not leave delivered event available")
		}
		select {
		case _, open := <-stream:
			if open {
				t.Fatal("closed logger delivered a later event")
			}
		default:
			t.Fatal("logger left a subscription open")
		}
	}
	late, stop := log.Subscribe(nil)
	defer stop()
	select {
	case _, open := <-late:
		if open {
			t.Fatal("closed logger accepted a subscriber")
		}
	default:
		t.Fatal("closed logger returned an open stream")
	}
}

func TestUnitEventSchemaDefinesMonotonicCursorAndReturnsWriteErrors(t *testing.T) {
	for _, name := range []string{"schema created", "schema unavailable"} {
		t.Run(name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			migrations := Migrations()
			if len(migrations) == 0 || migrations[0].Version != 1 || migrations[0].Up == nil {
				t.Fatalf("event migrations = %+v", migrations)
			}
			mock.ExpectBegin()
			create := mock.ExpectExec("CREATE TABLE IF NOT EXISTS events .*id INTEGER PRIMARY KEY AUTOINCREMENT," +
				" at INTEGER NOT NULL, type TEXT NOT NULL, payload TEXT NOT NULL").
				WithoutArgs()
			fault := errors.New("schema unavailable")
			if name == "schema unavailable" {
				create.WillReturnError(fault)
				mock.ExpectRollback()
			} else {
				create.WillReturnResult(sqlmock.NewResult(0, 0))
				mock.ExpectCommit()
			}

			tx, err := db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			got := migrations[0].Up(t.Context(), tx)
			if name == "schema unavailable" {
				if !errors.Is(got, fault) {
					t.Errorf("schema fault = %v, want %v", got, fault)
				}
				err = tx.Rollback()
			} else {
				if got != nil {
					t.Errorf("schema = %v", got)
				}
				err = tx.Commit()
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
			mock.ExpectClose()
		})
	}
}
