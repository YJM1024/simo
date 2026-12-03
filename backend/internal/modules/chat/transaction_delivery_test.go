package chat

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	"simo/internal/core/store"
	"simo/internal/modules/sessions"
	"simo/internal/platform/sqlite"
)

func TestUnitFix2ScheduleLaunchFollowsClaimCommit(t *testing.T) {
	f, simTime := unitSchedule(t)
	s := Schedule{ID: "briefing", SessionID: "main", Prompt: "Review completed work"}
	now := simTime.Now().UnixMilli()
	const targetDue = int64(100)
	var launches atomic.Int32
	f.m.schedTurn = func(_ context.Context, session, prompt string) error {
		if session != s.SessionID || prompt != s.Prompt {
			t.Errorf("unexpected launch %s / %s", session, prompt)
		}
		launches.Add(1)
		return nil
	}

	expectClaim := func() {
		t.Helper()
		f.sql.ExpectBegin()
		f.record("INSERT OR IGNORE INTO schedule_fires", s.ID, targetDue, now)
		f.sql.ExpectQuery("last_status = 'running', run_count = run_count").WithArgs(now, int64(0), now, s.ID, false, targetDue).
			WillReturnRows(sqlmock.NewRows([]string{"last_run_at"}).AddRow(now))
		expectScheduleIntent(f, s, targetDue, now)
	}
	expectClaim()
	failure := errors.New("claim commit unavailable")
	f.sql.ExpectCommit().WillReturnError(failure)
	if err := f.m.fireSchedule(s, targetDue, false); !errors.Is(err, failure) ||
		launches.Load() != 0 || len(f.events.entries) != 0 {
		t.Fatalf("uncommitted claim was dispatched: err=%v calls=%d events=%v", err, launches.Load(), f.events.kinds())
	}

	// The recovered transaction admits the original due slot once.
	expectClaim()
	f.sql.ExpectCommit()
	for range 14 {
		f.sql.ExpectQuery("SELECT id FROM approvals").WithArgs(s.SessionID, now).WillReturnError(sql.ErrNoRows)
	}
	committed := s
	committed.LastRunAt = now
	expectScheduleSilentCompletion(f, committed, targetDue, now+3250, "done")
	worker := &scheduleCompletionStore{chatStore: f.m.store, done: make(chan struct{})}
	f.m.store = worker
	if err := f.m.fireSchedule(s, targetDue, false); err != nil {
		t.Fatal(err)
	}
	awaitChatTest(t, worker.done, "schedule completion after claim recovery")
	if launches.Load() != 1 {
		t.Fatalf("recovered claim launched %d turns", launches.Load())
	}
	f.sql.ExpectBegin()
	f.sql.ExpectExec("INSERT OR IGNORE INTO schedule_fires").WithArgs(s.ID, targetDue, now+3250).
		WillReturnResult(sqlmock.NewResult(0, 0))
	f.sql.ExpectCommit()
	if err := f.m.fireSchedule(s, targetDue, false); err != nil || launches.Load() != 1 {
		t.Fatalf("claimed due slot ran again: err=%v calls=%d", err, launches.Load())
	}
}

func TestUnitFix2ScheduleReceiptRetriesWithoutPublishingUncommittedMessages(t *testing.T) {
	for _, fault := range []string{"stage failure", "message failure", "publication commit failure"} {
		t.Run(fault, func(t *testing.T) {
			f, simTime := unitSchedule(t)
			now := simTime.Now().UnixMilli()
			s := Schedule{ID: "briefing", SessionID: "main", LastRunAt: now - 100}
			const due, report = int64(50), "定时任务已暂停，等待审批"
			firstID := &sol30GeneratedID{prefix: "msg"}
			stage := expectScheduleReceiptStage(f, s, due, firstID, report, now, true)
			if fault == "stage failure" {
				stage.WillReturnError(errors.New(fault))
				f.sql.ExpectRollback()
			} else {
				stage.WillReturnResult(sqlmock.NewResult(0, 1))
				expectScheduleReceiptPause(f, s, now)
				f.sql.ExpectCommit()
				if fault == "message failure" {
					f.sql.ExpectBegin()
					f.record("UPDATE schedule_receipts SET published=1", firstID)
					f.sql.ExpectExec("INSERT INTO messages").WillReturnError(errors.New(fault))
					f.sql.ExpectRollback()
				} else {
					expectScheduleReceiptPublish(f, s, firstID, report, now, true)
					f.sql.ExpectCommit().WillReturnError(errors.New(fault))
				}
			}

			f.m.queueScheduleReceipt(s, due, report, true)
			if len(f.events.entries) != 0 {
				t.Fatalf("failure notified a receipt absent from durable history: %v", f.events.kinds())
			}
			if fault == "stage failure" {
				if err := f.m.fireSchedule(s, due+1, false); err != nil {
					t.Fatal(err)
				}
				expectScheduleReceiptStage(f, s, due, firstID, report, now, true).WillReturnResult(sqlmock.NewResult(0, 1))
				expectScheduleReceiptPause(f, s, now)
				f.sql.ExpectCommit()
			}
			expectPendingScheduleReceipts(f).WillReturnRows(scheduleReceiptRows().
				AddRow(s.ID, due, s.LastRunAt, firstID.id, s.SessionID, report, now, true, "failed"))
			expectScheduleReceiptPublish(f, s, firstID, report, now, true)
			f.sql.ExpectCommit()
			f.m.retryScheduleReceipts(t.Context())
			expectPendingScheduleReceipts(f).WillReturnRows(scheduleReceiptRows())
			f.m.retryScheduleReceipts(t.Context())
			if !reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeMessageCreated}) ||
				len(f.m.scheduleReceipts.pending) != 0 {
				t.Fatalf("recovered scheduler did not publish once: %v", f.events.kinds())
			}
			msg := f.events.entries[0].data.(Message)
			if msg.ID != firstID.id || msg.SessionID != s.SessionID || msg.Text != report {
				t.Fatalf("published receipt = %+v", msg)
			}
		})
	}
}

func TestUnitFix2WatchdogRecoversAfterCommitFailureEvenAfterWorkerExit(t *testing.T) {
	f := unitRuntimeAt(t)
	a := &activeTurn{ID: "turn", ReplyID: "reply", SessionID: "main"}
	const reason, label = "reply_idle_timeout", "回复超时：长时间没有新内容，已自动中止。"
	a.setTimeoutReason(reason)
	expectWatchdogWrite(f, a, "草稿正文", label, reason)
	f.sql.ExpectCommit().WillReturnError(errors.New("timeout commit unavailable"))
	f.m.failTimedOut(a, reason)
	if len(f.events.entries) != 0 || len(f.m.active) != 0 || len(f.m.pendingTimeouts) != 1 || a.timeoutCommitted {
		t.Fatalf("uncommitted timeout emitted a terminal state: events=%v retry=%v", f.events.kinds(), f.m.pendingTimeouts)
	}
	expectWatchdogTimeout(f, a, "草稿正文", label, reason)
	f.m.checkTurnWatchdogAt(1000)
	f.m.checkTurnWatchdogAt(2000)
	if !reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeReplyDone, eventlog.TypeMessageDone}) || len(f.m.pendingTimeouts) != 0 {
		t.Fatalf("background retry did not publish exactly one terminal outcome: %v", f.events.kinds())
	}
	for _, entry := range f.events.entries {
		if payload := entry.data.(donePayload); payload.ID != a.ReplyID || payload.Status != StatusFailed || payload.Reason != reason {
			t.Fatalf("wrong timeout receipt: %+v", payload)
		}
	}
}

func TestIntegrationFix2ConcurrentTeamMessageReplaysStoredDelivery(t *testing.T) {
	m, mux := generationSite(t)
	team, members, err := m.createTeam(t.Context(), "main", "Review group", []map[string]any{{"name": "Reviewer"}, {"name": "Writer"}})
	if err != nil || len(members) != 2 {
		t.Fatalf("setup could not create team: %v %v %v", team, members, err)
	}
	teamID, from, to := stringArg(team, "id"), stringArg(members[0], "sessionId"), stringArg(members[1], "sessionId")
	start := make(chan struct{})
	type result struct {
		receipt map[string]any
		err     error
	}
	results := make(chan result, 2)
	for range cap(results) {
		go func() {
			<-start
			receipt, err := m.sendTeamMessage(t.Context(), teamID, from, to, "Review finished", "delivery-review")
			results <- result{receipt, err}
		}()
	}
	close(start)
	first, again := <-results, <-results
	if first.err != nil || again.err != nil || !reflect.DeepEqual(first.receipt, again.receipt) ||
		stringArg(first.receipt, "id") == "" || first.receipt["createdAt"].(int64) == 0 {
		t.Fatalf("receipts differ: first=%+v retry=%+v", first, again)
	}
	list := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/messages?sessionId=main", nil, 200)
	items := list["messages"].([]any)
	if len(items) != 1 {
		t.Fatalf("durable messages = %v", items)
	}
	msg := sol30Object(t, items[0])
	if msg["id"] != first.receipt["id"] || msg["createdAt"] != float64(first.receipt["createdAt"].(int64)) {
		t.Fatalf("stored delivery lost canonical ID or time: %v vs %v", msg, first.receipt)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.messageId')=?",
		1, eventlog.TypeTeamMessageDelivered, msg["id"])
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=?", 0, msg["id"])
}

// This failure is raised after the state callback, while the outer event
// transaction is still open, so the fixture exercises a real SQLite rollback.
type rollbackDeliveryJournal struct {
	chatEvents
	kind string
}

func (j rollbackDeliveryJournal) AppendWith(ctx context.Context, entries []eventlog.Entry, write func(*sql.Tx) error) ([]eventlog.Event, error) {
	if len(entries) == 0 || entries[0].Type != j.kind {
		return j.chatEvents.AppendWith(ctx, entries, write)
	}
	return j.chatEvents.AppendWith(ctx, entries, func(tx *sql.Tx) error {
		if err := write(tx); err != nil {
			return err
		}
		return errors.New("local fixture aborted publication")
	})
}

func assertDeliveryCount(t *testing.T, m *Module, query string, want int, args ...any) {
	t.Helper()
	var count int
	if err := m.store.QueryRow(t.Context(), query, args...).Scan(&count); err != nil || count != want {
		t.Fatalf("%s %v saw %d, want %d: %v", query, args, count, want, err)
	}
}

func TestIntegrationFix2ScheduleReceiptOutboxSurvivesWorkerRestart(t *testing.T) {
	m, _ := generationSite(t)
	ctx := t.Context()
	s, err := m.createSchedule(ctx, scheduleInput{SessionID: "main", Title: "Review", Prompt: "Review progress",
		Trigger: &ScheduleTrigger{Type: scheduleInterval, Expr: "900", Timezone: "UTC"}})
	if err != nil {
		t.Fatal(err)
	}
	journal := m.events
	m.events = rollbackDeliveryJournal{chatEvents: journal, kind: eventlog.TypeMessageCreated}
	const firstRun, laterRun, due = int64(501), int64(700), int64(500)
	s.LastRunAt = firstRun
	// Only the latest status may be changed by a recovered old result.
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO schedule_fires(schedule_id,due_at,created_at) VALUES(?,?,?)", s.ID, due, firstRun); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO schedule_run_intents(schedule_id,due_at,run_at,worker_id) VALUES(?,?,?,?)",
			s.ID, due, firstRun, m.scheduleWorkerID()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE schedules SET last_run_at=?,last_status='done' WHERE id=?", laterRun, s.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	staleEdit := s
	staleEdit.Title = "Revised review cadence"
	if err := m.saveSchedule(ctx, &staleEdit); err != nil || staleEdit.LastRunAt != laterRun || staleEdit.LastStatus != "done" {
		t.Fatalf("editing the schedule reverted a concurrent run: %+v (%v)", staleEdit, err)
	}
	m.queueScheduleReceipt(s, due, "旧轮等待审批，已登记回执", true)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=? AND published=0 AND status='failed'", 1, s.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id=?", 0, s.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=?", 0, "main")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeMessageCreated)

	restarted := &Module{store: m.store, events: journal, log: m.log, sessions: m.sessions}
	ticks := make(chan time.Time, 2)
	ticks <- time.Now()
	ticks <- time.Now()
	close(ticks)
	restarted.runScheduleTicks(ctx, ticks)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=? AND published=1", 1, s.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages JOIN schedule_receipts ON message_id=messages.id WHERE schedule_id=?", 1, s.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 1, eventlog.TypeMessageCreated)
	current, err := restarted.getSchedule(ctx, s.ID)
	if err != nil || current.LastRunAt != laterRun || current.LastStatus != "done" || !current.Enabled || current.NextRunAt != s.NextRunAt {
		t.Fatalf("older receipt overrode later run: %+v (%v)", current, err)
	}
}

func TestIntegrationFix2WorkflowReportCommitsWithItsCreationEvent(t *testing.T) {
	m, _ := generationSite(t)
	msg := Message{ID: "report-briefing", SessionID: "main", Role: RoleAgent, Text: "复核完成", At: 10,
		Status: StatusDone, WorkflowID: "workflow-review", TaskID: "task-review", Category: CategoryProgress}
	journal := m.events
	m.events = rollbackDeliveryJournal{chatEvents: journal, kind: eventlog.TypeMessageCreated}
	if err := m.publishTaskReport(t.Context(), msg); err == nil {
		t.Fatal("aborted report returned success")
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=?", 0, msg.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeMessageCreated)

	m.events = journal
	for range 2 {
		if err := m.publishTaskReport(t.Context(), msg); err != nil {
			t.Fatal(err)
		}
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND workflow_id=? AND text=?", 1, msg.ID, msg.WorkflowID, msg.Text)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 1, eventlog.TypeMessageCreated, msg.ID)
}

func TestIntegrationFix2WatchdogRetriesOneDurableTerminalOutcome(t *testing.T) {
	m, _ := generationSite(t)
	ctx := t.Context()
	a := &activeTurn{ID: "turn-review", ReplyID: "reply-review", SessionID: "main"}
	const reason = "reply_idle_timeout"
	a.setTimeoutReason(reason)
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		if err := insertTurn(ctx, tx, TurnRecord{ID: a.ID, SessionID: a.SessionID, Status: "running", StartedAt: 10}); err != nil {
			return err
		}
		return insertMessage(ctx, tx, Message{ID: a.ReplyID, SessionID: a.SessionID, Role: RoleAgent,
			Text: "草稿正文", At: 10, Status: StatusStreaming})
	}); err != nil {
		t.Fatal(err)
	}
	journal := m.events
	m.events = rollbackDeliveryJournal{chatEvents: journal, kind: eventlog.TypeReplyDone}
	m.failTimedOut(a, reason)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND status='streaming'", 1, a.ReplyID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM recovery_actions WHERE ref_id=?", 0, a.ReplyID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type IN (?, ?)", 0, eventlog.TypeReplyDone, eventlog.TypeMessageDone)

	m.events = journal
	m.checkTurnWatchdogAt(500)
	m.checkTurnWatchdogAt(600)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE id=? AND status='timeout' AND ended_at>0", 1, a.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM recovery_actions WHERE ref_id=? AND action='streaming_timeout'", 1, a.ReplyID)
	for _, typ := range []string{eventlog.TypeReplyDone, eventlog.TypeMessageDone} {
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 1, typ, a.ReplyID)
	}
	var text string
	if err := m.store.QueryRow(ctx, "SELECT text FROM messages WHERE id=? AND status='failed' AND finished_at>0", a.ReplyID).Scan(&text); err != nil ||
		!strings.HasPrefix(text, "草稿正文") || strings.Count(text, "回复超时") != 1 {
		t.Fatalf("persisted timeout did not preserve its text: %q (%v)", text, err)
	}
}

type beforeExpiryWriteStore struct {
	chatStore
	before func(context.Context, *sql.Tx) error
}

func (s *beforeExpiryWriteStore) Write(ctx context.Context, write func(*sql.Tx) error) error {
	if s.before != nil {
		before := s.before
		s.before = nil
		if err := s.chatStore.Write(ctx, func(tx *sql.Tx) error { return before(ctx, tx) }); err != nil {
			return err
		}
	}
	return s.chatStore.Write(ctx, write)
}

func TestIntegrationFix2ApprovalExpiryDoesNotOverwriteConcurrentDecision(t *testing.T) {
	m, _ := generationSite(t)
	ctx := t.Context()
	create := func() Approval {
		t.Helper()
		approval, err := m.createApproval(ctx, "main", "workflow.start", map[string]any{}, "R3", sandboxWorkspaceWrite)
		if err != nil {
			t.Fatal(err)
		}
		return approval
	}
	resolved, expired := create(), create()
	m.runtimeCfg = defaultRuntimeConfig
	m.runtimeCfg.FakeNowMs = max(resolved.ExpiresAt, expired.ExpiresAt) + 1
	m.store = &beforeExpiryWriteStore{chatStore: m.store, before: func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE approvals SET status='denied', decision='deny', decided_by='local_user' WHERE id=?", resolved.ID)
		return err
	}}
	m.expireApprovals(t.Context())
	m.expireApprovals(t.Context())

	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND status='denied' AND decided_by='local_user'", 1, resolved.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND status='expired' AND decided_by='timeout'", 1, expired.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 1, eventlog.TypeApprovalExpired)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 1,
		eventlog.TypeApprovalExpired, expired.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM recovery_actions WHERE action='superseded_approval'", 1)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM recovery_actions WHERE json_extract(detail_json,'$.approvalId')=?", 0, resolved.ID)
}

type rollbackScheduleClaimStore struct{ chatStore }

func (s rollbackScheduleClaimStore) Write(ctx context.Context, write func(*sql.Tx) error) error {
	return s.chatStore.Write(ctx, func(tx *sql.Tx) error {
		if err := write(tx); err != nil {
			return err
		}
		return errors.New("local fixture aborted scheduled claim")
	})
}

func TestIntegrationFix2ScheduleClaimRollbackLeavesRunEligible(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	m.schedClock = &scheduleTestClock{now: time.Date(2026, time.January, 5, 10, 0, 0, 0, time.UTC)}
	s, err := m.createSchedule(ctx, scheduleInput{SessionID: "main", Title: "Review", Prompt: "Review progress",
		Trigger: &ScheduleTrigger{Type: scheduleInterval, Expr: "900", Timezone: "UTC"}})
	if err != nil {
		t.Fatal(err)
	}
	var launches atomic.Int32
	m.schedTurn = func(_ context.Context, session, prompt string) error {
		if session != s.SessionID || prompt != s.Prompt {
			t.Errorf("unexpected target for committed claim: %q / %q", session, prompt)
		}
		launches.Add(1)
		return nil
	}
	base := m.store
	m.store = rollbackScheduleClaimStore{chatStore: base}
	path := "/api/schedules/" + s.ID + "/run-now"
	failure := fiveHTTP(t, mux, "POST", path, nil, 503)
	if launches.Load() != 0 || !strings.Contains(stringArg(failure, "error"), "稍后重试") {
		t.Fatalf("uncommitted manual claim started a turn or returned a success: %v, calls=%d", failure, launches.Load())
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 0, s.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id=?", 0, s.ID)
	current, err := m.getSchedule(ctx, s.ID)
	if err != nil || current.RunCount != 0 || current.LastStatus != "pending" || current.NextRunAt != s.NextRunAt {
		t.Fatalf("aborted claim changed projection: %+v (%v)", current, err)
	}

	worker := &scheduleCompletionStore{chatStore: base, done: make(chan struct{})}
	m.store = worker
	fiveHTTP(t, mux, "POST", path, nil, 200)
	awaitChatTest(t, worker.done, "manual schedule persistence")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 1, s.ID)
	current, err = m.getSchedule(ctx, s.ID)
	if err != nil || launches.Load() != 1 || current.RunCount != 1 || current.LastStatus != "done" || current.NextRunAt != s.NextRunAt {
		t.Fatalf("recovered manual claim did not launch once: %+v (%v), calls=%d", current, err, launches.Load())
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id=?", 0, s.ID)
	restarted := &Module{store: base, events: m.events, log: m.log, sessions: m.sessions}
	restarted.retryScheduleReceipts(ctx)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=?", 0, s.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeMessageCreated)

}

func TestIntegrationFix2DeletedScheduleCancelsPendingReceipts(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	s, err := m.createSchedule(ctx, scheduleInput{SessionID: "main", Title: "Review", Prompt: "Review progress",
		Trigger: &ScheduleTrigger{Type: scheduleInterval, Expr: "900", Timezone: "UTC"}})
	if err != nil {
		t.Fatal(err)
	}
	journal := m.events
	m.events = rollbackDeliveryJournal{chatEvents: journal, kind: eventlog.TypeMessageCreated}
	m.queueScheduleReceipt(s, 80, "旧定时投递回执", false)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=? AND published=0", 1, s.ID)

	fiveHTTP(t, mux, "DELETE", "/api/schedules/"+s.ID, nil, 200)
	m.events = journal
	// A worker that finishes after the schedule was deleted must not recreate
	// a receipt or leave a retry that will run again on every tick.
	m.queueScheduleReceipt(s, 81, "稍后到达的回执", false)
	m.retryScheduleReceipts(ctx)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=?", 0, s.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeMessageCreated)
	if len(m.scheduleReceipts.pending) != 0 {
		t.Fatal("deleted schedule re-entered retry queue")
	}
}

type scheduleStageFaultObserver struct {
	chatStore
	failed chan struct{}
	writes atomic.Int32
}

func (s *scheduleStageFaultObserver) Write(ctx context.Context, write func(*sql.Tx) error) error {
	err := s.chatStore.Write(ctx, write)
	if s.writes.Add(1) == 2 {
		close(s.failed)
	}
	return err
}

func TestIntegrationFix2InterruptedScheduleRecoversClaimWithoutRedelivery(t *testing.T) {
	db, m := fix2ScheduleDatabase(t)
	closeOriginal := sync.OnceValue(db.Close)
	t.Cleanup(func() { _ = closeOriginal() })
	ctx := t.Context()
	if err := db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	startTime := time.Date(2026, time.January, 5, 10, 0, 0, 0, time.UTC)
	m.schedClock = &scheduleTestClock{now: startTime}
	s, err := m.createSchedule(ctx, scheduleInput{SessionID: "main", Title: "Review", Prompt: "Review progress",
		Trigger: &ScheduleTrigger{Type: scheduleInterval, Expr: "900", Timezone: "UTC"}})
	if err != nil {
		t.Fatal(err)
	}
	base := m.store
	if err := base.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER reject_receipt_stage BEFORE INSERT ON schedule_receipts
			BEGIN SELECT RAISE(ABORT, 'unit fixture denies receipt storage'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	fault := &scheduleStageFaultObserver{chatStore: base, failed: make(chan struct{})}
	m.store = fault
	entered, exit := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(exit) })
	defer release()
	var priorAttempts atomic.Int32
	m.schedTurn = func(_ context.Context, _, _ string) error {
		if priorAttempts.Add(1) == 1 {
			close(entered)
			<-exit
		}
		return errors.New("result was seen by the interrupted worker")
	}
	due := startTime.UnixMilli()
	if err := m.fireSchedule(s, due, true); err != nil {
		t.Fatal(err)
	}
	awaitChatTest(t, entered, "claim followed by live scheduled worker")
	// A tick in the original module may not mistake its current dispatch for
	// an abandoned intent, even before the outcome is known.
	m.retryScheduleReceipts(ctx)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts", 0)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id=? AND due_at=? AND worker_id=?", 1,
		s.ID, due, m.scheduleWorkerID())
	release()
	awaitChatTest(t, fault.failed, "SQLite stage rejection")
	if priorAttempts.Load() != 3 {
		t.Fatalf("original test worker reached %d attempts", priorAttempts.Load())
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=? AND due_at=?", 1, s.ID, due)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id=? AND due_at=?", 1, s.ID, due)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts", 0)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeMessageCreated)

	if err := base.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DROP TRIGGER reject_receipt_stage")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := closeOriginal(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sqlite.Open(base.(*store.Store).Path())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	reopenedStore := store.New(reopened)
	reopenedJournal := eventlog.New(reopenedStore)
	reopenedSessions := sessions.New(reopenedStore, m.log, sessions.Options{})
	var restartAttempts atomic.Int32
	restart := func(journal chatEvents) *Module {
		return &Module{store: reopenedStore, events: journal, log: m.log, sessions: reopenedSessions,
			schedClock: &scheduleTestClock{now: startTime.Add(3 * time.Second)},
			schedTurn: func(context.Context, string, string) error {
				restartAttempts.Add(1)
				return errors.New("unexpected new attempt")
			}}
	}
	// Throw away the old module's memory. Fail publication once too, to prove
	// the recovered intent and the resulting outbox hand off durably.
	firstRestart := restart(rollbackDeliveryJournal{chatEvents: reopenedJournal, kind: eventlog.TypeMessageCreated})
	firstRestart.retryScheduleReceipts(ctx)
	assertDeliveryCount(t, firstRestart, "SELECT COUNT(*) FROM schedule_run_intents", 0)
	assertDeliveryCount(t, firstRestart, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=? AND due_at=? AND status='interrupted' AND published=0",
		1, s.ID, due)
	assertDeliveryCount(t, firstRestart, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeMessageCreated)

	begin := make(chan struct{})
	done := make(chan struct{}, 2)
	for range cap(done) {
		next := restart(reopenedJournal)
		go func() {
			<-begin
			ticks := make(chan time.Time, 1)
			ticks <- startTime
			close(ticks)
			next.runScheduleTicks(ctx, ticks)
			done <- struct{}{}
		}()
	}
	close(begin)
	for range cap(done) {
		awaitChatTest(t, done, "concurrent restarted scheduler")
	}
	restart(reopenedJournal).retryScheduleReceipts(ctx)
	if restartAttempts.Load() != 0 {
		t.Fatalf("restored workers called the delivery port %d times", restartAttempts.Load())
	}
	assertDeliveryCount(t, firstRestart, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=? AND due_at=? AND published=1", 1, s.ID, due)
	assertDeliveryCount(t, firstRestart, "SELECT COUNT(*) FROM messages WHERE session_id='main' AND text LIKE '%Review%已领取%实际结果未确认%'", 1)
	assertDeliveryCount(t, firstRestart, "SELECT COUNT(*) FROM events WHERE type=?", 1, eventlog.TypeMessageCreated)
	got, err := firstRestart.getSchedule(ctx, s.ID)
	if err != nil || got.LastStatus != "interrupted" || got.RunCount != 1 {
		t.Fatalf("unknown outcome is not projected truthfully: %+v (%v)", got, err)
	}
}

func fix2ScheduleDatabase(t *testing.T) (*sqlite.DB, *Module) {
	t.Helper()
	ctx := t.Context()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "schedule.db"))
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(db)
	journal := eventlog.New(st)
	sessionsModule := sessions.New(st, slog.Default(), sessions.Options{})
	if err := db.Migrate(ctx, "core/eventlog", eventlog.Migrations()); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, sessionsModule.ID(), sessionsModule.Migrations()); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	return db, New(st, journal, nil, nil, nil, nil, nil, Options{Sessions: sessionsModule})
}

func TestIntegrationFix2LegacyMigrationRecoversOnlyAcceptedRunningSchedule(t *testing.T) {
	ctx := t.Context()
	db, m := fix2ScheduleDatabase(t)
	t.Cleanup(func() { _ = db.Close() })
	st := m.store
	if err := db.Migrate(ctx, m.ID(), m.Migrations()[:28]); err != nil {
		t.Fatal(err)
	}
	for _, legacy := range []struct {
		id, status string
		hasClaim   bool
	}{
		{"legacy-finished", "done", true},
		{"legacy-running", "running", true},
		{"legacy-no-claim", "running", false},
	} {
		if err := st.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `INSERT INTO schedules(id,session_id,title,trigger_type,trigger_expr,prompt,
				enabled,last_run_at,last_status,run_count,created_at,updated_at) VALUES(?,'main',?,'interval','900','review',0,100,?,2,5,100)`,
				legacy.id, legacy.id, legacy.status); err != nil {
				return err
			}
			if !legacy.hasClaim {
				return nil
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO schedule_fires(schedule_id,due_at,created_at) VALUES(?,10,12),(?,90,99)`,
				legacy.id, legacy.id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents", 1)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id='legacy-running' AND due_at=90 AND run_at=100", 1)
	m.retryScheduleReceipts(ctx)
	m.retryScheduleReceipts(ctx)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires", 4)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents", 0)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id='legacy-running' AND due_at=90 AND published=1", 1)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedules WHERE id='legacy-finished' AND last_status='done'", 1)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 1, eventlog.TypeMessageCreated)
}
