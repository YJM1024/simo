package eventlog

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/store"
	"simo/internal/platform/sqlite"
)

type sol95EventStorage struct {
	db         *sql.DB
	checkpoint func(context.Context) error
}

type synchronousEventStorage struct {
	sol95EventStorage
	afterWrite func()
}

func (s synchronousEventStorage) WriteSynchronous(ctx context.Context, change func(*sql.Tx) error) error {
	err := s.Write(ctx, change)
	s.afterWrite()
	return err
}

func (s sol95EventStorage) Write(ctx context.Context, change func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := change(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s sol95EventStorage) Flush(ctx context.Context) error {
	return s.checkpoint(ctx)
}

func (s sol95EventStorage) Query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return s.db.QueryContext(ctx, query, args...)
}

func (s sol95EventStorage) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	return s.db.QueryRowContext(ctx, query, args...)
}

func sol95Events(t *testing.T, checkpoint func(context.Context) error) (*Logger, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	log := New(nil)
	log.store = sol95EventStorage{db: db, checkpoint: checkpoint}
	t.Cleanup(func() {
		log.Close()
		_ = db.Close()
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	return log, mock
}

func sol95NoPublishedEvent(t *testing.T, stream <-chan Event) {
	t.Helper()
	select {
	case got := <-stream:
		t.Fatalf("published before durability barrier: %+v", got)
	default:
	}
}

func TestUnitSynchronousEventBatchPublishesOnlyAfterACommittedWrite(t *testing.T) {
	log, mock := sol95Events(t, func(context.Context) error {
		t.Fatal("synchronous commit ran a second durability barrier")
		return nil
	})
	live, cancel := log.Subscribe(nil)
	defer cancel()
	writes := 0
	log.store = synchronousEventStorage{log.store.(sol95EventStorage), func() {
		sol95NoPublishedEvent(t, live)
		writes++
	}}
	log.now = func() int64 { return 81 }
	ctx := t.Context()
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO events").WithArgs(81, TypeTaskUpdated, `"blocked"`).WillReturnResult(sqlmock.NewResult(11, 1))
	fault := errors.New("cannot commit")
	mock.ExpectCommit().WillReturnError(fault)
	if events, err := log.AppendWith(ctx, []Entry{{Type: TypeTaskUpdated, Payload: "blocked"}}, nil); events != nil || !errors.Is(err, fault) {
		t.Fatalf("uncommitted batch = %v, %v", events, err)
	}
	sol95NoPublishedEvent(t, live)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO events").WithArgs(81, TypeTaskUpdated, `"queued"`).WillReturnResult(sqlmock.NewResult(11, 1))
	mock.ExpectExec("INSERT INTO events").WithArgs(81, TypeTaskUpdated, `"running"`).WillReturnResult(sqlmock.NewResult(12, 1))
	mock.ExpectCommit()
	batch, err := log.AppendWith(ctx, []Entry{
		{Type: TypeTaskUpdated, Payload: "queued"},
		{Type: TypeTaskUpdated, Payload: "running"},
	}, nil)
	if err != nil || len(batch) != 2 || writes != 2 {
		t.Fatalf("synchronous batch = %v, writes=%d, err=%v", batch, writes, err)
	}
	for _, want := range batch {
		select {
		case got := <-live:
			if got.ID != want.ID || string(got.Payload) != string(want.Payload) {
				t.Fatalf("published out of order: %+v instead of %+v", got, want)
			}
		default:
			t.Fatalf("missing committed event %d", want.ID)
		}
	}
}

func TestUnitEventStorageCommitsMutationAndPublishesInCursorOrderAfterCheckpoint(t *testing.T) {
	ctx := t.Context()
	var live <-chan Event
	flushed := 0
	log, mock := sol95Events(t, func(gotCtx context.Context) error {
		if gotCtx != ctx {
			t.Errorf("checkpoint context = %v, want %v", gotCtx, ctx)
		}
		sol95NoPublishedEvent(t, live)
		flushed++
		return nil
	})
	live, cancel := log.Subscribe(nil)
	defer cancel()
	var timestamp int64 = 10
	log.now = func() int64 { timestamp++; return timestamp }

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE tasks SET status").WithArgs("finished", "task-a").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO events").WithArgs(11, TypeTaskUpdated, `{"taskId":"task-a"}`).WillReturnResult(sqlmock.NewResult(71, 1))
	mock.ExpectExec("INSERT INTO events").WithArgs(12, TypeTaskReport, `"已检查"`).WillReturnResult(sqlmock.NewResult(72, 1))
	mock.ExpectCommit()

	batch, err := log.AppendWith(ctx, []Entry{
		{Type: TypeTaskUpdated, Payload: map[string]string{"taskId": "task-a"}},
		{Type: TypeTaskReport, Payload: "已检查"},
	}, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE tasks SET status=? WHERE id=?", "finished", "task-a")
		return err
	})
	if err != nil || flushed != 1 || len(batch) != 2 {
		t.Fatalf("durable batch = %+v, checkpoints %d, error = %v", batch, flushed, err)
	}
	for i, event := range batch {
		if event.ID != int64(71+i) || event.At != int64(11+i) {
			t.Errorf("event position %d = %+v", i, event)
		}
		select {
		case broadcast := <-live:
			if !reflect.DeepEqual(broadcast, event) {
				t.Errorf("subscriber got %+v, want %+v", broadcast, event)
			}
		default:
			t.Errorf("missing event %d", event.ID)
		}
	}
}

func TestUnitEventAppendReturnsDurableIDsOnCheckpointFailureAndSuppressesUncommittedEvents(t *testing.T) {
	for _, stage := range []string{"begin", "mutation", "event insert", "cursor id", "commit", "checkpoint"} {
		t.Run(stage, func(t *testing.T) {
			failure := errors.New("storage interrupted")
			flushes := 0
			log, mock := sol95Events(t, func(context.Context) error { flushes++; return failure })
			log.now = func() int64 { return 31 }
			live, unsubscribe := log.Subscribe(nil)
			defer unsubscribe()
			begin := mock.ExpectBegin()
			if stage == "begin" {
				begin.WillReturnError(failure)
			} else if stage == "mutation" {
				mock.ExpectExec("UPDATE tasks SET status").WithoutArgs().WillReturnError(failure)
				mock.ExpectRollback()
			} else {
				insert := mock.ExpectExec("INSERT INTO events").WithArgs(31, TypeTaskUpdated, `"finished"`)
				switch stage {
				case "event insert":
					insert.WillReturnError(failure)
					mock.ExpectRollback()
				case "cursor id":
					insert.WillReturnResult(sqlmock.NewErrorResult(failure))
					mock.ExpectRollback()
				default:
					insert.WillReturnResult(sqlmock.NewResult(47, 1))
					commit := mock.ExpectCommit()
					if stage == "commit" {
						commit.WillReturnError(failure)
					}
				}
			}
			var change func(*sql.Tx) error
			if stage == "mutation" {
				change = func(tx *sql.Tx) error {
					_, err := tx.Exec("UPDATE tasks SET status='done'")
					return err
				}
			}
			batch, err := log.AppendWith(t.Context(), []Entry{{Type: TypeTaskUpdated, Payload: "finished"}}, change)
			if !errors.Is(err, failure) {
				t.Fatalf("%s error = %v", stage, err)
			}
			if stage == "checkpoint" {
				if flushes != 1 || len(batch) != 1 || batch[0].ID != 47 || batch[0].At != 31 ||
					batch[0].Type != TypeTaskUpdated || string(batch[0].Payload) != `"finished"` {
					t.Fatalf("durable failure = %+v, checkpoints %d", batch, flushes)
				}
			} else if batch != nil || flushes != 0 {
				t.Fatalf("uncommitted result = %+v, checkpoints %d", batch, flushes)
			}
			sol95NoPublishedEvent(t, live)
		})
	}
}

func TestUnitSingleEventAppendReturnsThePersistedCursorAndDefaultTimestamp(t *testing.T) {
	log, mock := sol95Events(t, func(context.Context) error { return nil })
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO events").WithArgs(sqlmock.AnyArg(), TypeSessionRead, `{"sessionId":"current"}`).
		WillReturnResult(sqlmock.NewResult(81, 1))
	mock.ExpectCommit()
	ev, err := log.Append(t.Context(), TypeSessionRead, map[string]string{"sessionId": "current"})
	if err != nil || ev.ID != 81 || ev.At <= 0 || ev.Type != TypeSessionRead || string(ev.Payload) != `{"sessionId":"current"}` {
		t.Fatalf("appended event = %+v, %v", ev, err)
	}
}

func TestUnitEventReplayPreservesCursorOrderAndRejectsIncompletePages(t *testing.T) {
	for _, name := range []string{"page", "query failed", "malformed row", "iteration interrupted", "empty"} {
		t.Run(name, func(t *testing.T) {
			log, mock := sol95Events(t, func(context.Context) error { t.Fatal("replay ran checkpoint"); return nil })
			fault := errors.New("connection interrupted")
			read := mock.ExpectQuery("SELECT id, at, type, payload FROM events WHERE id > . ORDER BY id ASC").WithArgs(int64(26))
			if name == "query failed" {
				read.WillReturnError(fault)
			} else {
				rows := sqlmock.NewRows([]string{"id", "at", "type", "payload"})
				if name != "empty" {
					rows.AddRow(int64(27), 10, TypeTaskUpdated, []byte(`{"step":"first"}`)).
						AddRow(int64(29), 11, TypeTaskReport, []byte(`"complete"`))
				}
				if name == "malformed row" {
					rows.AddRow("bad cursor", 12, TypeTaskStep, []byte(`null`))
				}
				if name == "iteration interrupted" {
					rows.RowError(1, fault)
				}
				read.WillReturnRows(rows)
			}
			events, err := log.Replay(t.Context(), 26)
			switch name {
			case "page":
				if err != nil || len(events) != 2 || events[0].ID != 27 || events[0].At != 10 ||
					events[0].Type != TypeTaskUpdated || string(events[0].Payload) != `{"step":"first"}` ||
					events[1].ID != 29 || events[1].Type != TypeTaskReport || string(events[1].Payload) != `"complete"` {
					t.Fatalf("replayed page = %+v, %v", events, err)
				}
			case "empty":
				if err != nil || events == nil || len(events) != 0 {
					t.Fatalf("empty page = %+v, %v", events, err)
				}
			default:
				if err == nil || events != nil || (name == "malformed row" && !strings.Contains(err.Error(), "扫描事件失败")) ||
					(name != "malformed row" && !errors.Is(err, fault)) {
					t.Fatalf("incomplete page leaked = %+v, %v", events, err)
				}
			}
		})
	}
}

func TestUnitLatestEventIDDistinguishesEmptyLogFromUnavailableCursor(t *testing.T) {
	log, mock := sol95Events(t, func(context.Context) error { t.Fatal("cursor read ran checkpoint"); return nil })
	failure := errors.New("cursor inaccessible")
	for _, want := range []int64{0, 102} {
		mock.ExpectQuery("SELECT COALESCE.*FROM events").WithoutArgs().WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(want))
		got, err := log.LatestID(t.Context())
		if err != nil || got != want {
			t.Errorf("latest ID = %d, %v, want %d", got, err, want)
		}
	}
	mock.ExpectQuery("SELECT COALESCE.*FROM events").WithoutArgs().WillReturnError(failure)
	if id, err := log.LatestID(t.Context()); id != 0 || !errors.Is(err, failure) {
		t.Fatalf("failed latest ID = %d, %v", id, err)
	}
}

func TestUnitEventLoggerUsesTheProvidedStoreThroughThePublicConstructor(t *testing.T) {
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
	db, err := sqlite.OpenWithConnector(filepath.Join(t.TempDir(), "events.db"), func(string, string) (*sql.DB, error) { return raw, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	logger := New(store.New(db))
	defer logger.Close()
	live, cancel := logger.Subscribe(nil)
	defer cancel()
	mock.ExpectQuery("PRAGMA synchronous").WithoutArgs().WillReturnRows(sqlmock.NewRows([]string{"synchronous"}).AddRow(1))
	mock.ExpectExec("PRAGMA synchronous=FULL").WithoutArgs().WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO events").WithArgs(sqlmock.AnyArg(), TypeSessionRead, `{"sessionId":"owner"}`).
		WillReturnResult(sqlmock.NewResult(20, 1))
	mock.ExpectCommit()
	mock.ExpectExec("PRAGMA synchronous=1").WithoutArgs().WillReturnResult(sqlmock.NewResult(0, 0))
	ev, err := logger.Append(t.Context(), TypeSessionRead, map[string]string{"sessionId": "owner"})
	if err != nil || ev.ID != 20 || ev.Type != TypeSessionRead {
		t.Fatalf("committed event = %+v, %v", ev, err)
	}
	select {
	case got := <-live:
		if !reflect.DeepEqual(got, ev) {
			t.Errorf("subscriber = %+v, expected %+v", got, ev)
		}
	default:
		t.Fatal("durable event was not broadcast")
	}
	mock.ExpectClose()
}
