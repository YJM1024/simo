package chat

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coreSession "simo/internal/core/session"
)

func scriptedMessageEvent(typ, raw string) eventlog.Event {
	return eventlog.Event{Type: typ, Payload: []byte(raw)}
}

func TestUnitSol95StaleReplyRecoverySkipsActiveAndUncommittedMessages(t *testing.T) {
	f := unitRuntimeAt(t)
	f.m.active["running"] = &activeTurn{ReplyID: "running", SessionID: "active-session"}
	f.sql.ExpectQuery("SELECT id,session_id FROM messages WHERE status='streaming'").
		WillReturnRows(sqlmock.NewRows([]string{"id", "session_id"}).AddRow(nil, "bad row").
			AddRow("stale", "owner").AddRow("running", "active-session").AddRow("fault", "other")).
		RowsWillBeClosed()
	const text = "服务重启时检测到未完成的回复，已自动标记为失败。"
	f.write("UPDATE messages SET status='failed', finished_at=", sqlmock.AnyArg(), text, "\n\n["+text+"]", "stale")
	f.write("INSERT INTO recovery_actions", sqlmock.AnyArg(), int64(20000), "message", "stale", "streaming_recovered",
		`{"reason":"instance restarted while streaming"}`)
	f.writeError("UPDATE messages SET status='failed', finished_at=")
	f.m.recoverStaleStreaming(t.Context())
	if !reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeReplyDone, eventlog.TypeMessageDone, eventlog.TypeStatus}) {
		t.Fatalf("recovery emitted events for active/uncommitted replies: %v", f.events.kinds())
	}
	for _, ev := range f.events.entries[:2] {
		done, ok := ev.data.(donePayload)
		if !ok || done.ID != "stale" || done.SessionID != "owner" || done.Status != StatusFailed ||
			done.Reason != "instance_restarted_streaming_recovered" {
			t.Fatalf("durable failure was not projected to right session: %+v", ev)
		}
	}
	if status := f.events.entries[2].data.(statusPayload); status.State != "idle" {
		t.Fatalf("recovery did not clear streaming UI state: %+v", status)
	}
	f.sql.ExpectQuery("SELECT id,session_id FROM messages WHERE status='streaming'").
		WillReturnError(errors.New("database not ready"))
	f.m.recoverStaleStreaming(t.Context())
	if len(f.events.entries) != 3 {
		t.Fatalf("unreadable recovery published status: %v", f.events.kinds())
	}
}

type watchdogCloseStore struct {
	chatStore
	writes atomic.Int32
	done   chan struct{}
}

func (s *watchdogCloseStore) Write(ctx context.Context, write func(*sql.Tx) error) error {
	err := s.chatStore.Write(ctx, write)
	if s.writes.Add(1) == 2 {
		close(s.done)
	}
	return err
}

func expectWatchdogTimeout(f loopFixture, turn *activeTurn, old, label, reason string) {
	expectWatchdogWrite(f, turn, old, label, reason)
	f.sql.ExpectCommit()
	f.write("INSERT OR IGNORE INTO turn_metrics")
}

func expectWatchdogWrite(f loopFixture, turn *activeTurn, old, label, reason string) {
	f.sql.ExpectBegin()
	f.sql.ExpectQuery(regexp.QuoteMeta("SELECT text FROM messages WHERE id=? AND status='streaming'")).WithArgs(turn.ReplyID).
		WillReturnRows(sqlmock.NewRows([]string{"text"}).AddRow(old))
	finalText := label + " 你可以重新发送消息。"
	if strings.TrimSpace(old) != "" {
		finalText = strings.TrimRight(old, " \n") + "\n\n[" + label + "]"
	}
	f.record("UPDATE messages SET status='failed',text=", finalText, sqlmock.AnyArg(), turn.ReplyID)
	f.record("UPDATE turns SET status", "timeout", sqlmock.AnyArg(), turn.ID)
	f.record("INSERT INTO recovery_actions", sqlmock.AnyArg(), sqlmock.AnyArg(), turn.ReplyID,
		`{"reason":"`+reason+`","text":"`+label+`"}`)
}

func TestUnitSol95WatchdogUsesIdleAndTotalTimeAndFinalizesOnce(t *testing.T) {
	t.Setenv("SIMO_STREAM_IDLE_TIMEOUT_MS", " 100 ")
	t.Setenv("SIMO_TURN_TIMEOUT_MS", "300")
	for _, tc := range []struct {
		name, reason, label, text string
		started, lastActivity     int64
	}{
		{"idle gap", "reply_idle_timeout", "回复超时：长时间没有新内容，已自动中止。", "已有正文 \n", 800, 850},
		{"total limit despite activity", "reply_total_timeout", "回复超时：本轮总时长超过上限，已自动中止。", "", 600, 990},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitRuntimeAt(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			socket := &activeTurn{ID: "turn", ReplyID: "reply", UserMsgID: "user", SessionID: "owner",
				StartedAt: tc.started, cancel: cancel, ctx: ctx}
			socket.lastActivity.Store(tc.lastActivity)
			f.m.active[socket.ReplyID] = socket
			f.m.active["nil-old"] = nil
			f.m.active["already-finished"] = &activeTurn{}
			f.m.active["already-finished"].setTimeoutReason("reply_idle_timeout")
			storage := &watchdogCloseStore{chatStore: f.m.store, done: make(chan struct{})}
			f.m.store = storage
			f.events.store = storage
			expectWatchdogTimeout(f, socket, tc.text, tc.label, tc.reason)

			f.m.checkTurnWatchdogAt(1000)
			awaitChatTest(t, storage.done, "durable watchdog finalization")
			if socket.timeout() != tc.reason || !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatalf("expired reply was not canceled: reason=%s, err=%v", socket.timeout(), ctx.Err())
			}
			f.m.failTimedOut(socket, tc.reason)
			f.m.checkTurnWatchdogAt(1100)
			if !reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeReplyDone, eventlog.TypeMessageDone}) ||
				storage.writes.Load() != 2 {
				t.Fatalf("timeout duplicated recovery or final events: writes=%d events=%v", storage.writes.Load(), f.events.kinds())
			}
			for _, ev := range f.events.entries {
				done := ev.data.(donePayload)
				if done.SessionID != "owner" || done.ID != "reply" || done.Status != StatusFailed || done.Reason != tc.reason {
					t.Fatalf("timeout terminal projection = %+v", done)
				}
			}
		})
	}
	f := unitRuntimeAt(t)
	probe := &activeTurn{StartedAt: 700, cancel: func() { t.Fatal("timeout triggered at exact limit") }}
	probe.lastActivity.Store(900)
	f.m.active = map[string]*activeTurn{"at-boundary": probe}
	f.m.checkTurnWatchdogAt(1000)
	if probe.timeout() != "" {
		t.Fatalf("watchdog crossed threshold too soon: %s", probe.timeout())
	}
}

func TestUnitSol95WatchdogDurationEnvironmentValidation(t *testing.T) {
	for _, tc := range []struct {
		raw               string
		wantIdle, wantMax time.Duration
	}{
		{"", defaultStreamIdleTimeout, defaultTurnTotalTimeout},
		{"bad", defaultStreamIdleTimeout, defaultTurnTotalTimeout},
		{"0", defaultStreamIdleTimeout, defaultTurnTotalTimeout},
		{" 225 ", 225 * time.Millisecond, 225 * time.Millisecond},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			t.Setenv("SIMO_STREAM_IDLE_TIMEOUT_MS", tc.raw)
			t.Setenv("SIMO_TURN_TIMEOUT_MS", tc.raw)
			if idle, total := streamIdleTimeout(), turnTotalTimeout(); idle != tc.wantIdle || total != tc.wantMax {
				t.Fatalf("watchdog duration validation idle=%v total=%v", idle, total)
			}
		})
	}
}

func TestUnitSol95UnreadHubDebouncesAndRecoversAfterRead(t *testing.T) {
	f := unitLoop(t)
	hub := f.m.unread
	now := time.Unix(2, 0)
	hub.now = func() time.Time { return now }
	primary := make(chan wsEnvelope, 6)
	other := make(chan wsEnvelope, 2)
	other <- wsEnvelope{Type: "sentinel-1"}
	other <- wsEnvelope{Type: "sentinel-2"}
	primaryID := hub.register(primary)
	hub.register(other)
	position := messagePosition{At: 42, Order: 1}
	if hub.broadcast("", position) || !hub.broadcast("older", position) || hub.broadcast("older", position) {
		t.Fatal("invalid/duplicate unread notification was not suppressed")
	}
	now = now.Add(unreadBroadcastWindow)
	if !hub.broadcast("own", position) || len(primary) != 2 || len(other) != 2 {
		t.Fatal("slow connections blocked notifications")
	}
	if _, ok := hub.lastSent["older"]; ok {
		t.Fatal("unread debounce retained expired history")
	}
	for _, match := range []string{"older", "own"} {
		got := <-primary
		if got.Type != wsFrameSessionUnread || got.ID != 0 || got.Data.(sessionUnreadEvent).SessionID != match {
			t.Fatalf("unread frame=%+v, want %s", got, match)
		}
	}

	query := "SELECT m.at, m.rowid FROM messages m"
	f.sql.ExpectQuery(query).WithArgs("failed", "own", RoleAgent).WillReturnError(errors.New("lookup failed"))
	f.sql.ExpectQuery(query).WithArgs("seen", "own", RoleAgent).
		WillReturnRows(sqlmock.NewRows([]string{"at", "rowid"}))
	f.sql.ExpectQuery(query).WithArgs("new", "own", RoleAgent).
		WillReturnRows(sqlmock.NewRows([]string{"at", "rowid"}).AddRow(42, 2))
	in := make(chan eventlog.Event, 10)
	for _, ev := range []eventlog.Event{
		scriptedMessageEvent(eventlog.TypeTaskUpdated, `{}`),
		scriptedMessageEvent(eventlog.TypeMessageCreated, `{"x":`),
		scriptedMessageEvent(eventlog.TypeMessageCreated, `{"role":"agent","sessionId":""}`),
		scriptedMessageEvent(eventlog.TypeMessageCreated, `{"role":"user","sessionId":"own"}`),
		scriptedMessageEvent(eventlog.TypeMessageCreated, `{"role":"agent","internal":true,"sessionId":"own"}`),
		scriptedMessageEvent(eventlog.TypeMessageCreated, `{"id":"failed","role":"agent","sessionId":"own"}`),
		scriptedMessageEvent(eventlog.TypeMessageCreated, `{"id":"seen","role":"agent","sessionId":"own"}`),
		scriptedMessageEvent(eventlog.TypeSessionRead, `{"sessionId":"own"}`),
		scriptedMessageEvent(eventlog.TypeMessageCreated, `{"id":"new","role":"agent","sessionId":"own"}`),
	} {
		in <- ev
	}
	close(in)
	f.m.eventWG.Add(1)
	f.m.consumeUnreadEvents(in)
	if len(primary) != 1 {
		t.Fatalf("reading during debounce did not allow exactly one new update, got %d", len(primary))
	}
	if got := (<-primary).Data.(sessionUnreadEvent); got.SessionID != "own" || got.Position != (messagePosition{At: 42, Order: 2}) {
		t.Fatalf("unread hint does not identify the persisted position: %+v", got)
	}
	hub.unregister(primaryID)
	now = now.Add(unreadBroadcastWindow)
	hub.broadcast("own", position)
	if len(primary) != 0 {
		t.Fatal("disconnected client received unread notification")
	}
}

func TestUnitSol95TaskReportConsumerPublishesOneScopedMessage(t *testing.T) {
	f := unitLoop(t)
	f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "s", Title: "Review", OwnerAgentID: "reviewer"}}}
	const raw = `{"reportId":"report","taskId":"task","workflowId":"flow","sessionId":"s","title":"Report","text":"检查结束","status":"done"}`
	for _, outcome := range []string{"commit fails", "reports once", "already stored"} {
		affected := int64(1)
		if outcome == "already stored" {
			affected = 0
		}
		f.sql.ExpectBegin()
		f.sql.ExpectExec("INSERT INTO messages").WithArgs("report", "s", RoleAgent, "检查结束",
			sqlmock.AnyArg(), StatusDone, "task", "flow", CategoryProgress).
			WillReturnResult(sqlmock.NewResult(0, affected))
		switch outcome {
		case "commit fails":
			f.sql.ExpectCommit().WillReturnError(errors.New("report transaction unavailable"))
		case "already stored":
			f.sql.ExpectRollback()
		default:
			f.sql.ExpectCommit()
		}
	}
	f.writeError("INSERT INTO messages")

	in := make(chan eventlog.Event, 7)
	in <- scriptedMessageEvent(eventlog.TypeTaskCreated, raw)
	in <- scriptedMessageEvent(eventlog.TypeTaskReport, `{"reportId":`)
	in <- scriptedMessageEvent(eventlog.TypeTaskReport, `{"reportId":"report","sessionId":"s","text":"  "}`)
	for range 4 {
		in <- scriptedMessageEvent(eventlog.TypeTaskReport, raw)
	}
	close(in)
	f.m.eventWG.Add(1)
	f.m.consumeTaskReports(in)
	if len(f.events.entries) != 1 || f.events.entries[0].typ != eventlog.TypeMessageCreated {
		t.Fatalf("duplicate/invalid/faulty task report became a visible reply: %v", f.events.kinds())
	}
	message := f.events.entries[0].data.(Message)
	if message.ID != "report" || message.TaskID != "task" || message.WorkflowID != "flow" ||
		message.SessionID != "s" || message.SessionTitle != "Review" || message.AgentID != "reviewer" || message.Text != "检查结束" {
		t.Fatalf("task report projection = %+v", message)
	}
}

type lifecycleJournal struct {
	chatEvents
	subscribed   atomic.Int32
	unsubscribed atomic.Int32
}

func (s *lifecycleJournal) Subscribe(ctx context.Context) (<-chan eventlog.Event, func()) {
	s.subscribed.Add(1)
	ch := make(chan eventlog.Event)
	return ch, func() {
		s.unsubscribed.Add(1)
		close(ch)
	}
}

func TestUnitSol95ModuleLifecycleUnsubscribesAndCancelsActiveTurn(t *testing.T) {
	f, simTime := unitSchedule(t)
	simTime.after = make(chan time.Time)
	journal := &lifecycleJournal{}
	f.m.events = journal
	f.sql.ExpectQuery("SELECT id,session_id FROM messages WHERE status='streaming'").
		WillReturnRows(sqlmock.NewRows([]string{"id", "session_id"})).RowsWillBeClosed()
	if err := f.m.Start(nil); err != nil {
		t.Fatal(err)
	}
	activeCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.m.active["own"] = &activeTurn{ReplyID: "own", cancel: cancel}
	if err := f.m.Stop(t.Context()); err != nil {
		t.Fatalf("stop returned while worker lifecycle was incomplete: %v", err)
	}
	if journal.subscribed.Load() != 2 || journal.unsubscribed.Load() != 2 ||
		!errors.Is(activeCtx.Err(), context.Canceled) {
		t.Fatalf("stop left subscribers or active turn: subs=%d unsubs=%d stopped=%v", journal.subscribed.Load(),
			journal.unsubscribed.Load(), activeCtx.Err())
	}

	m, _ := unitSchedule(t)
	m.m.wg.Add(1)
	defer m.m.wg.Done()
	ctx, cancelStop := context.WithCancel(t.Context())
	cancelStop()
	if err := m.m.Stop(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("stop ignored caller cancellation with unfinished worker: %v", err)
	}
}
