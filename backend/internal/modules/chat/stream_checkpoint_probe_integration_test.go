package chat

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sqliteDriver "modernc.org/sqlite"

	"simo/internal/core/eventlog"
	"simo/internal/core/store"
	"simo/internal/modules/sessions"
	"simo/internal/platform/llm"
	"simo/internal/platform/sqlite"
)

type deltaCheckpointProbe struct {
	dsn                     string
	database                *sqlite.DB
	allCheckpoints          atomic.Int64
	checkpoints             atomic.Int64
	deltaCommits            atomic.Int64
	synchronousDeltaCommits atomic.Int64
	bodyCommits             atomic.Int64
	checkpointNs            atomic.Int64
	deltaCommitNs           atomic.Int64
}

func (p *deltaCheckpointProbe) Driver() driver.Driver { return &sqliteDriver.Driver{} }

func (p *deltaCheckpointProbe) open(path string) (*sqlite.DB, error) {
	database, err := sqlite.OpenWithConnector(path, func(_, dsn string) (*sql.DB, error) {
		p.dsn = dsn
		return sql.OpenDB(p), nil
	})
	p.database = database
	return database, err
}

func (p *deltaCheckpointProbe) Connect(context.Context) (driver.Conn, error) {
	conn, err := p.Driver().Open(p.dsn)
	if err != nil {
		return nil, err
	}
	return &deltaProbeConnection{deltaSQLiteConnection: conn.(deltaSQLiteConnection), probe: p}, nil
}

type deltaSQLiteConnection interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ExecerContext
	driver.QueryerContext
}

type deltaProbeConnection struct {
	deltaSQLiteConnection
	probe       *deltaCheckpointProbe
	active      *deltaProbeTx
	lastDelta   bool
	synchronous bool
}

func (c *deltaProbeConnection) BeginTx(ctx context.Context, options driver.TxOptions) (driver.Tx, error) {
	tx, err := c.deltaSQLiteConnection.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}
	wrapped := &deltaProbeTx{Tx: tx, conn: c}
	c.active = wrapped
	return wrapped, nil
}

func (c *deltaProbeConnection) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if query == "PRAGMA wal_checkpoint(PASSIVE)" {
		c.probe.allCheckpoints.Add(1)
	}
	if query == "PRAGMA wal_checkpoint(PASSIVE)" && c.lastDelta {
		c.lastDelta = false
		c.probe.checkpoints.Add(1)
		begin := time.Now()
		pause := time.NewTimer(100 * time.Millisecond)
		defer pause.Stop()
		select {
		case <-pause.C:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		defer func() { c.probe.checkpointNs.Add(time.Since(begin).Nanoseconds()) }()
	}
	result, err := c.deltaSQLiteConnection.ExecContext(ctx, query, args)
	if err != nil {
		return result, err
	}
	if query == "PRAGMA synchronous=FULL" {
		c.synchronous = true
	}
	if query == "PRAGMA synchronous=1" {
		c.synchronous = false
	}
	if c.active != nil && strings.HasPrefix(query, "UPDATE messages SET text = text ||") {
		c.active.body = true
	}
	if c.active != nil && strings.HasPrefix(query, "INSERT INTO events(") && len(args) > 1 {
		c.active.delta = args[1].Value == eventlog.TypeReplyDelta || args[1].Value == eventlog.TypeMessageDelta
		if cancel, ok := ctx.Value(cancelAfterPrimary{}).(context.CancelFunc); ok && args[1].Value == eventlog.TypeReplyDelta {
			cancel()
		}
	}
	return result, nil
}

type deltaProbeTx struct {
	driver.Tx
	conn        *deltaProbeConnection
	delta, body bool
}

func (t *deltaProbeTx) Commit() error {
	started := time.Now()
	err := t.Tx.Commit()
	t.conn.active = nil
	t.conn.lastDelta = err == nil && t.delta
	if err == nil && t.body {
		t.conn.probe.bodyCommits.Add(1)
	}
	if err == nil && t.delta {
		t.conn.probe.deltaCommits.Add(1)
		t.conn.probe.deltaCommitNs.Add(time.Since(started).Nanoseconds())
		if t.conn.synchronous {
			t.conn.probe.synchronousDeltaCommits.Add(1)
		}
	}
	return err
}

func (t *deltaProbeTx) Rollback() error {
	t.conn.active = nil
	return t.Tx.Rollback()
}

func TestIntegrationAncestorReplyStreamsThroughSlowExplicitCheckpoints(t *testing.T) {
	probe := &deltaCheckpointProbe{}
	m, mux := generationSiteWithDatabase(t, probe.open)
	t.Cleanup(m.wg.Wait)
	m.sessions.(*sessions.Module).SetUnreadSource(m)
	m.provider = llm.NewMock()
	live, unsubscribe := m.events.Subscribe(t.Context())
	defer unsubscribe()
	text := "根会话第1轮问候。" + strings.Repeat("今天阳光很好，我们在笔记里写下这段普通的问候。", 10)
	start := time.Now()
	admission := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": "main", "text": text}, 202)
	if stringArg(admission, "messageId") == "" {
		t.Fatal(admission)
	}
	accepted := time.Now()
	var first, done time.Time
	var finalID string
	var terminalCount int
	var liveDeltas []eventlog.Event
	var pendingPayload deltaPayload
	var rebuilt strings.Builder
	deadline := time.NewTimer(20 * time.Second)
	defer deadline.Stop()
	for done.IsZero() {
		select {
		case event := <-live:
			switch event.Type {
			case eventlog.TypeReplyDelta:
				liveDeltas = append(liveDeltas, event)
				if pendingPayload.ID != "" {
					t.Fatal("duplicate modern delta without its legacy companion")
				}
				if err := json.Unmarshal(event.Payload, &pendingPayload); err != nil || pendingPayload.ID == "" ||
					pendingPayload.SessionID != "main" || pendingPayload.Delta == "" {
					t.Fatalf("invalid committed reply delta %+v: %v", pendingPayload, err)
				}
				if first.IsZero() {
					first = time.Now()
					finalID = pendingPayload.ID
				}
				rebuilt.WriteString(pendingPayload.Delta)
			case eventlog.TypeMessageDelta:
				liveDeltas = append(liveDeltas, event)
				var companion deltaPayload
				if err := json.Unmarshal(event.Payload, &companion); err != nil || companion != pendingPayload || len(liveDeltas) < 2 || event.ID != liveDeltas[len(liveDeltas)-2].ID+1 {
					t.Fatalf("unpaired compatibility delta %+v != %+v: %v", companion, pendingPayload, err)
				}
				pendingPayload = deltaPayload{}
			case eventlog.TypeReplyDone, eventlog.TypeMessageDone:
				var terminal donePayload
				if err := json.Unmarshal(event.Payload, &terminal); err != nil || terminal.Status != StatusDone || terminal.ID != finalID {
					t.Fatalf("unexpected terminal reply %+v: %v", terminal, err)
				}
				want := []string{eventlog.TypeReplyDone, eventlog.TypeMessageDone}[terminalCount]
				if event.Type != want {
					t.Fatalf("terminal event %s arrived out of order, want %s", event.Type, want)
				}
				terminalCount++
				if terminalCount == 2 {
					done = time.Now()
				}
			}
		case <-deadline.C:
			t.Fatal("probe did not receive both real terminal events")
		}
	}
	m.wg.Wait()
	history := i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/messages?sessionId=main&limit=10", nil, 200)["messages"], 2)
	reply := sol30Object(t, history[1])
	if reply["id"] != finalID || reply["text"] != rebuilt.String() || reply["status"] != StatusDone ||
		!strings.Contains(rebuilt.String(), text) || pendingPayload.ID != "" {
		t.Fatal("public durable history did not match ordered event pairs")
	}
	events, err := m.events.Replay(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	var replayedDeltas []eventlog.Event
	for _, event := range events {
		if event.Type == eventlog.TypeReplyDelta || event.Type == eventlog.TypeMessageDelta {
			replayedDeltas = append(replayedDeltas, event)
		}
	}
	if int64(len(replayedDeltas)) != 2*probe.bodyCommits.Load() || !reflect.DeepEqual(replayedDeltas, liveDeltas) {
		t.Fatalf("durable replay does not match the two live delta events per committed text segment: live=%d replayed=%d",
			len(liveDeltas), len(replayedDeltas))
	}
	readBadge := func() bool {
		t.Helper()
		result := fiveHTTP(t, mux, "GET", "/api/sessions/tree", nil, 200)
		for _, raw := range i95ChatItems(t, result["sessions"], 1) {
			row := sol30Object(t, raw)
			if row["id"] == "main" {
				return row["hasUnread"] == true
			}
		}
		t.Fatal("missing main session")
		return false
	}
	if !readBadge() {
		t.Fatal("real unvisited reply did not mark its session unread")
	}
	marked := fiveHTTP(t, mux, "POST", "/api/sessions/main/read", nil, 200)
	position := sol30Object(t, marked["position"])
	var cursorID string
	var at, order int64
	if err := m.store.QueryRow(t.Context(), `SELECT c.last_read_message_id, c.last_read_at, messages.rowid
		FROM session_read_cursors c JOIN messages ON messages.id=c.last_read_message_id WHERE c.session_id='main'`).
		Scan(&cursorID, &at, &order); err != nil || cursorID != finalID ||
		position["at"] != float64(at) || position["order"] != float64(order) || readBadge() {
		t.Fatalf("committed read cursor did not cover the streamed reply and clear its real badge: %v %v %s", marked, err, cursorID)
	}
	t.Logf("DELTA_PHASE admitted=%s firstDelta=%s firstToBothDone=%s chunks=%d deltaCommits=%d synchronousDeltaCommits=%d passiveCheckpoints=%d passiveTotal=%s driverCommitTotal=%s",
		accepted.Sub(start), first.Sub(start), done.Sub(first), probe.bodyCommits.Load(), probe.deltaCommits.Load(),
		probe.synchronousDeltaCommits.Load(), probe.checkpoints.Load(), time.Duration(probe.checkpointNs.Load()), time.Duration(probe.deltaCommitNs.Load()))
	if elapsed := done.Sub(first); elapsed > 8*time.Second {
		t.Fatalf("stream did not finish within the browser's 8s after the first visible delta: %s", elapsed)
	}
	if commits := probe.deltaCommits.Load(); commits != probe.bodyCommits.Load() || 2*commits != int64(len(replayedDeltas)) ||
		probe.synchronousDeltaCommits.Load() != commits || probe.checkpoints.Load() != 0 || probe.allCheckpoints.Load() != 0 {
		t.Fatal("delta events must be synchronized in the WAL without explicit whole-database checkpoints")
	}
	previous := probe.allCheckpoints.Load()
	if err := probe.database.Flush(t.Context()); err != nil || probe.allCheckpoints.Load() != previous+1 {
		t.Fatalf("explicit checkpoint calibration reached no real driver call: %v", err)
	}
	t.Logf("DELTA_CALIBRATION explicitCheckpointDelta=%d", probe.allCheckpoints.Load()-previous)
}

func TestIntegrationInterruptedProcessRecoversBothLiveDeltasFromTheWAL(t *testing.T) {
	const childEnv = "SIMO_TEST_STREAM_WAL_CHILD"
	const replyID = "interrupted-live-reply"
	const body = "这是已经持久化的正文片段。"
	ctx := t.Context()
	if path := os.Getenv(childEnv); path != "" {
		probe := &deltaCheckpointProbe{}
		m, _ := generationSiteWithDatabase(t, func(string) (*sqlite.DB, error) { return probe.open(path) })
		if err := m.createMessage(ctx, Message{
			ID: replyID, SessionID: "main", Role: RoleAgent, Status: StatusStreaming,
			At: time.Now().UnixMilli(),
		}); err != nil {
			t.Fatal(err)
		}
		if err := probe.database.Flush(ctx); err != nil {
			t.Fatal(err)
		}
		checkpointsBeforeDelta := probe.allCheckpoints.Load()
		if err := m.emitDelta(ctx, &activeTurn{SessionID: "main", ReplyID: replyID}, body); err != nil {
			t.Fatal(err)
		}
		if probe.allCheckpoints.Load() != checkpointsBeforeDelta || probe.synchronousDeltaCommits.Load() != 1 {
			t.Fatal("streaming unexpectedly checkpointed before interruption")
		}
		// Leave the database and its process lock open to exercise uncheckpointed restart.
		os.Exit(0)
	}

	path := filepath.Join(t.TempDir(), "stream.db")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(ctx, executable, "-test.run=^"+t.Name()+"$")
	child.Env = append(os.Environ(), childEnv+"="+path)
	if output, err := child.CombinedOutput(); err != nil {
		t.Fatalf("interrupted stream process: %v\n%s", err, output)
	}
	if info, err := os.Stat(path + "-wal"); err != nil || info.Size() <= 32 {
		t.Fatalf("committed WAL missing before recovery: %v / %v", info, err)
	}
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var text, status string
	if err := db.QueryRow(ctx, "SELECT text,status FROM messages WHERE id=?", replyID).Scan(&text, &status); err != nil || text != body || status != StatusStreaming {
		t.Fatalf("recovered stream text=%q status=%q err=%v", text, status, err)
	}
	journal := eventlog.New(store.New(db))
	defer journal.Close()
	events, err := journal.Replay(ctx, 0)
	if err != nil || len(events) != 2 || events[0].Type != eventlog.TypeReplyDelta || events[1].Type != eventlog.TypeMessageDelta ||
		events[1].ID != events[0].ID+1 {
		t.Fatalf("recovery must replay only the two ordered delta events: %+v, err=%v", events, err)
	}
	for _, event := range events {
		var delta deltaPayload
		if err := json.Unmarshal(event.Payload, &delta); err != nil ||
			delta.ID != replyID || delta.SessionID != "main" || delta.Delta != body {
			t.Fatalf("unexpected recovered delta %+v, err=%v", delta, err)
		}
	}
}

// A reader recovering by cursor must never see just the first wire format.
// Abort after the first successful insert, both via context cancellation and
// a real SQLite rejection of the companion row.
func TestIntegrationDeltaPairRollbackKeepsCommittedBodyAndNoHalfReplay(t *testing.T) {
	for _, failure := range []string{"cancel", "reject companion"} {
		t.Run(failure, func(t *testing.T) {
			probe := &deltaCheckpointProbe{}
			m, _ := generationSiteWithDatabase(t, probe.open)
			ctx := t.Context()
			const id = "interrupted-pair"
			if err := m.createMessage(ctx, Message{
				ID: id, SessionID: "main", Role: RoleAgent, Status: StatusStreaming,
				At: time.Now().UnixMilli(),
			}); err != nil {
				t.Fatal(err)
			}
			if failure == "reject companion" {
				i95ChatExec(t, m, `CREATE TRIGGER reject_companion BEFORE INSERT ON events
					WHEN NEW.type='message.delta' BEGIN SELECT RAISE(ABORT, 'legacy write failed'); END`)
			}
			live, unsubscribe := m.events.Subscribe(ctx)
			defer unsubscribe()
			writeCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			if failure == "cancel" {
				writeCtx = context.WithValue(writeCtx, cancelAfterPrimary{}, cancel)
			}
			turn := &activeTurn{SessionID: "main", ReplyID: id}
			if err := m.emitDelta(writeCtx, turn, "已存正文"); err == nil {
				t.Fatal("failed delta pair reported success")
			}
			if failure == "cancel" && writeCtx.Err() != context.Canceled {
				t.Fatal("did not cancel after inserting the primary delta")
			}
			assertDeliveryCount(t, m, "SELECT count(*) FROM messages WHERE id=? AND text=?", 1, id, "已存正文")
			if replay, err := m.events.Replay(ctx, 0); err != nil || len(replay) != 0 {
				t.Fatalf("half of a failed pair reached replay: %+v, %v", replay, err)
			}
			select {
			case e := <-live:
				t.Fatalf("uncommitted event published: %+v", e)
			default:
			}
			if failure == "reject companion" {
				i95ChatExec(t, m, "DROP TRIGGER reject_companion")
			}
			if err := m.emitDelta(ctx, turn, "继续"); err != nil {
				t.Fatal(err)
			}
			replay, err := m.events.Replay(ctx, 0)
			if err != nil || len(replay) != 2 || replay[0].Type != eventlog.TypeReplyDelta ||
				replay[1].Type != eventlog.TypeMessageDelta || replay[1].ID != replay[0].ID+1 {
				t.Fatalf("recovery did not publish exactly one new pair: %+v, %v", replay, err)
			}
			assertDeliveryCount(t, m, "SELECT count(*) FROM messages WHERE id=? AND text=?", 1, id, "已存正文继续")
			for _, want := range replay {
				select {
				case got := <-live:
					if !reflect.DeepEqual(got, want) {
						t.Fatalf("published %+v, replayed %+v", got, want)
					}
				default:
					t.Fatalf("missing committed event %d", want.ID)
				}
			}
		})
	}
}

type cancelAfterPrimary struct{}
