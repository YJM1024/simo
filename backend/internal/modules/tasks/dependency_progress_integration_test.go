package tasks_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sqliteDriver "modernc.org/sqlite"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"simo/internal/platform/sqlite"
)

func TestIntegrationAnyDependencyStartsWithin500msAfterFirstCompletedPrerequisite(t *testing.T) {
	testAnyDependencyStart(t, nil)
}

func TestIntegrationAnyDependencyStartsWithin500msWithSlowCheckpoint(t *testing.T) {
	testAnyDependencyStart(t, &slowTaskCheckpoint{})
}

type slowTaskCheckpoint struct {
	dsn    string
	active atomic.Bool
	calls  atomic.Int32
}

func (s *slowTaskCheckpoint) open(path string) (*sqlite.DB, error) {
	return sqlite.OpenWithConnector(path, func(_, dsn string) (*sql.DB, error) {
		s.dsn = dsn
		return sql.OpenDB(s), nil
	})
}

func (s *slowTaskCheckpoint) Driver() driver.Driver { return &sqliteDriver.Driver{} }

type taskSQLiteConnection interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ExecerContext
	driver.QueryerContext
}

func (s *slowTaskCheckpoint) Connect(context.Context) (driver.Conn, error) {
	connection, err := s.Driver().Open(s.dsn)
	if err != nil {
		return nil, err
	}
	return &slowTaskCheckpointConnection{taskSQLiteConnection: connection.(taskSQLiteConnection), probe: s}, nil
}

type slowTaskCheckpointConnection struct {
	taskSQLiteConnection
	probe *slowTaskCheckpoint
}

func (c *slowTaskCheckpointConnection) ExecContext(ctx context.Context, sql string, args []driver.NamedValue) (driver.Result, error) {
	if c.probe.active.Load() && sql == "PRAGMA wal_checkpoint(PASSIVE)" {
		c.probe.calls.Add(1)
		timer := time.NewTimer(225 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return c.taskSQLiteConnection.ExecContext(ctx, sql, args)
}

func testAnyDependencyStart(t *testing.T, checkpoint *slowTaskCheckpoint) {
	t.Helper()
	gates := map[string]chan struct{}{
		"前置甲": make(chan struct{}),
		"前置乙": make(chan struct{}),
		"前置丙": make(chan struct{}),
	}
	type startedTask struct {
		title string
		at    time.Time
	}
	rootStarted := make(chan startedTask, len(gates))
	joinedStarted := make(chan time.Time, 2)
	joinedRelease := make(chan struct{})
	executor := executionFunc(func(ctx context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		if gate, ok := gates[req.Task.Title]; ok {
			rootStarted <- startedTask{title: req.Task.Title, at: time.Now()}
			select {
			case <-gate:
			case <-ctx.Done():
				return coretask.ExecutionResult{}, ctx.Err()
			}
		} else {
			joinedStarted <- time.Now()
			select {
			case <-joinedRelease:
			case <-ctx.Done():
				return coretask.ExecutionResult{}, ctx.Err()
			}
		}
		return coretask.ExecutionResult{Report: "完成", Steps: 1}, nil
	})
	open := sqlite.Open
	if checkpoint != nil {
		open = checkpoint.open
	}
	s := newTaskSiteWithDatabase(t, executor, nil, open)
	type eventObservation struct {
		event      eventlog.Event
		receivedAt time.Time
		stage      string
	}
	stream, unsubscribe := s.events.Subscribe(s.ctx)
	defer unsubscribe()
	observedEvents := make(chan eventObservation, 512)
	go func() {
		for event := range stream {
			observedEvents <- eventObservation{event: event, receivedAt: time.Now()}
		}
	}()
	// Keep the ordinary three-second start delay so this exercises the same
	// execution entry point that produced the browser's delayed startedAt.
	s.tasks.StartDelay = 3 * time.Second
	owner := s.child("any dependency start timing")
	admittedAt := time.Now()
	batch, err := s.tasks.CreateBatch(s.ctx, owner, coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{
		{Key: "a", Title: "前置甲"},
		{Key: "b", Title: "前置乙"},
		{Key: "c", Title: "前置丙"},
		{Key: "joined", Title: "any 下游", DependsOn: []string{"a", "b", "c"}, JoinMode: "any"},
	}})
	if err != nil || len(batch.Tasks) != 4 {
		t.Fatal(batch, err)
	}
	parentID, joinedID := batch.Tasks[0].ID, batch.Tasks[3].ID
	var completed coretask.Task
	logDispatchStages := func(callbackAt time.Time) {
		records := make(map[string]eventObservation)
		want := map[string]bool{
			"parent_end_receipt": false, "parent_done": false, "dependency_release": false,
			"child_start_receipt": false, "child_running": false, "child_progress": false, "child_step": false,
		}
		deadline := time.NewTimer(150 * time.Millisecond)
		defer deadline.Stop()
		for {
			all := true
			for _, present := range want {
				all = all && present
			}
			if all {
				break
			}
			select {
			case observed := <-observedEvents:
				var payload struct {
					ID           string `json:"id"`
					TaskID       string `json:"taskId"`
					Status       string `json:"status"`
					Text         string `json:"text"`
					TriggerCount int    `json:"triggerCount"`
				}
				if json.Unmarshal(observed.event.Payload, &payload) != nil {
					continue
				}
				stage := ""
				switch observed.event.Type {
				case eventlog.TypeMessageCreated:
					if payload.TaskID == parentID && strings.HasPrefix(payload.Text, "任务结束：") {
						stage = "parent_end_receipt"
					} else if payload.TaskID == joinedID && strings.HasPrefix(payload.Text, "任务开始：") {
						stage = "child_start_receipt"
					}
				case eventlog.TypeTaskUpdated:
					if payload.ID == parentID && payload.Status == "done" {
						stage = "parent_done"
					} else if payload.ID == joinedID && payload.Status == "queued" && payload.TriggerCount == 1 {
						stage = "dependency_release"
					} else if payload.ID == joinedID && payload.Status == "running" {
						stage = "child_running"
					}
				case eventlog.TypeTaskProgress:
					if payload.TaskID == joinedID {
						stage = "child_progress"
					}
				case eventlog.TypeTaskStep:
					if payload.TaskID == joinedID && payload.Status == "running" {
						stage = "child_step"
					}
				}
				if stage != "" {
					observed.stage = stage
					records[stage] = observed
					want[stage] = true
				}
			case <-deadline.C:
				goto logged
			}
		}
	logged:
		parentEnd, childStart, checkpoint := int64(0), int64(0), int64(0)
		_ = s.db.QueryRow(s.ctx, `SELECT COALESCE(MAX(at),0) FROM messages WHERE task_id=? AND category='progress' AND text LIKE '任务结束：%'`, parentID).Scan(&parentEnd)
		_ = s.db.QueryRow(s.ctx, `SELECT COALESCE(MAX(at),0) FROM messages WHERE task_id=? AND category='progress' AND text LIKE '任务开始：%'`, joinedID).Scan(&childStart)
		var startedAt int64
		var taskStatus string
		_ = s.db.QueryRow(s.ctx, `SELECT status,started_at FROM tasks WHERE id=?`, joinedID).Scan(&taskStatus, &startedAt)
		var attempt int
		_ = s.db.QueryRow(s.ctx, `SELECT attempt FROM tasks WHERE id=?`, joinedID).Scan(&attempt)
		_ = s.db.QueryRow(s.ctx, `SELECT COALESCE(MIN(created_at),0) FROM runtime_checkpoints WHERE scope='task' AND ref_id=? AND attempt=? AND reason='dispatch'`, joinedID, attempt).Scan(&checkpoint)
		eventRows, eventErr := s.db.Query(s.ctx, `SELECT id,at,type,payload FROM events
			WHERE json_extract(payload,'$.id') IN (?,?) OR json_extract(payload,'$.taskId') IN (?,?) ORDER BY id`,
			parentID, joinedID, parentID, joinedID)
		var persistedEvents []string
		if eventErr == nil {
			for eventRows.Next() {
				var id, at int64
				var kind string
				var raw []byte
				if eventRows.Scan(&id, &at, &kind, &raw) != nil {
					continue
				}
				var payload struct {
					ID           string `json:"id"`
					TaskID       string `json:"taskId"`
					Status       string `json:"status"`
					TriggerCount int    `json:"triggerCount"`
				}
				_ = json.Unmarshal(raw, &payload)
				persistedEvents = append(persistedEvents, fmt.Sprintf("%d@%d:%s(task=%s,id=%s,status=%s,trigger=%d)",
					id, at, kind, payload.TaskID, payload.ID, payload.Status, payload.TriggerCount))
			}
			eventRows.Close()
		}
		format := func(stage string) string {
			if observed, ok := records[stage]; ok {
				return fmt.Sprintf("id=%d at=%d received=%s", observed.event.ID, observed.event.At, observed.receivedAt.Format(time.RFC3339Nano))
			}
			return "missing"
		}
		finishedAt := time.UnixMilli(completed.FinishedAt)
		callbackDelay, durableDelay, postStartEvent, afterRelease := time.Duration(0), time.Duration(0), time.Duration(0), time.Duration(0)
		if !callbackAt.IsZero() {
			callbackDelay = callbackAt.Sub(finishedAt)
		}
		if startedAt > 0 {
			durableDelay = time.Duration(startedAt-completed.FinishedAt) * time.Millisecond
		}
		if started, ok := records["child_running"]; ok && !callbackAt.IsZero() {
			postStartEvent = callbackAt.Sub(started.receivedAt)
		}
		if released, ok := records["dependency_release"]; ok {
			if started, found := records["child_start_receipt"]; found {
				afterRelease = started.receivedAt.Sub(released.receivedAt)
			}
		}
		t.Logf("P1_STAGE parent_finished=%d parent_end_message_at=%d child_started=%d child_start_message_at=%d checkpoint_at=%d durable_finished_to_started=%s callback_delay=%s callback_after_running_event=%s release_to_start_receipt=%s status=%s parent_end_receipt={%s} parent_done={%s} dependency_release={%s} child_start_receipt={%s} child_running={%s} child_progress={%s} child_step={%s} persisted_events=%v event_query_error=%v",
			completed.FinishedAt, parentEnd, startedAt, childStart, checkpoint, durableDelay, callbackDelay, postStartEvent, afterRelease,
			taskStatus, format("parent_end_receipt"), format("parent_done"), format("dependency_release"),
			format("child_start_receipt"), format("child_running"), format("child_progress"), format("child_step"), persistedEvents, eventErr)
	}
	// Preparing the three independently delayed real executors is not the
	// dependency SLO. Give that setup one bounded window with room for loaded
	// Windows CI, while keeping the 500ms measurement below unchanged.
	setupDeadline := time.NewTimer(time.Until(admittedAt.Add(15 * time.Second)))
	defer setupDeadline.Stop()
	setupCheckpoint := time.NewTimer(time.Until(admittedAt.Add(5 * time.Second)))
	defer setupCheckpoint.Stop()
	setupCheckpointC := setupCheckpoint.C
	startedPrerequisites := make([]startedTask, 0, len(gates))
	setupSnapshot := func() map[string]string {
		states := make(map[string]string, len(batch.Tasks))
		for _, task := range batch.Tasks {
			var status, waiting string
			var attempt int
			var startedAt, startReceiptAt, runningEventAt int64
			err := s.db.QueryRow(s.ctx, `SELECT status,attempt,started_at,waiting_reason FROM tasks WHERE id=?`, task.ID).
				Scan(&status, &attempt, &startedAt, &waiting)
			if err == nil {
				_ = s.db.QueryRow(s.ctx, `SELECT COALESCE(MIN(at),0) FROM messages WHERE task_id=? AND category='progress' AND text LIKE '任务开始：%'`, task.ID).
					Scan(&startReceiptAt)
				_ = s.db.QueryRow(s.ctx, `SELECT COALESCE(MIN(at),0) FROM events WHERE type=? AND json_extract(payload,'$.id')=? AND json_extract(payload,'$.status')='running'`,
					eventlog.TypeTaskUpdated, task.ID).Scan(&runningEventAt)
			}
			states[task.Title] = fmt.Sprintf("status=%s attempt=%d startedAt=%d waiting=%s startReceiptAt=%d runningEventAt=%d err=%v",
				status, attempt, startedAt, waiting, startReceiptAt, runningEventAt, err)
		}
		return states
	}
	startedSummary := func() []string {
		out := make([]string, 0, len(startedPrerequisites))
		for _, started := range startedPrerequisites {
			out = append(out, fmt.Sprintf("%s@%s(+%s)", started.title, started.at.Format(time.RFC3339Nano), started.at.Sub(admittedAt)))
		}
		return out
	}
	for range gates {
		select {
		case started := <-rootStarted:
			startedPrerequisites = append(startedPrerequisites, started)
			if time.Since(admittedAt) < 2500*time.Millisecond || started.at.Sub(admittedAt) < 2500*time.Millisecond {
				t.Fatalf("ordinary root task %q skipped its configured start delay: admitted=%s started=%s",
					started.title, admittedAt, started.at)
			}
		case <-setupCheckpointC:
			t.Logf("P1_SETUP_CHECKPOINT elapsed=%s started=%v states=%v",
				time.Since(admittedAt), startedSummary(), setupSnapshot())
			setupCheckpointC = nil
		case <-setupDeadline.C:
			t.Fatalf("setup deadline waiting for independently delayed prerequisites; started=%+v states=%v admittedAt=%s",
				startedSummary(), setupSnapshot(), admittedAt.Format(time.RFC3339Nano))
		}
	}
	joined, err := s.tasks.Get(s.ctx, batch.Tasks[3].ID)
	if err != nil || joined.Status != coretask.StatusPending || joined.WaitingReason != "dependency" || joined.StartedAt != 0 || joined.TriggerCount != 0 {
		t.Fatalf("any downstream started before a prerequisite completed: %+v (%v)", joined, err)
	}
	select {
	case <-joinedStarted:
		t.Fatal("any downstream executor was called before a prerequisite completed")
	default:
	}

	if checkpoint != nil {
		checkpoint.active.Store(true)
		defer checkpoint.active.Store(false)
	}
	gateReleasedAt := time.Now()
	close(gates["前置甲"])
	completed = s.awaitTask(batch.Tasks[0].ID, func(task coretask.Task) bool {
		return task.Status == coretask.StatusDone && task.EndMessageID != ""
	})
	completedObservedAt := time.Now()
	var callbackAt time.Time
	select {
	case callbackAt = <-joinedStarted:
	case <-time.After(500 * time.Millisecond):
		stalled, readErr := s.tasks.Get(s.ctx, batch.Tasks[3].ID)
		var startNoticeAt, runningEventAt, progressEventAt, checkpointAt int64
		_ = s.db.QueryRow(s.ctx, `SELECT COALESCE(MIN(at),0) FROM events WHERE type=? AND json_extract(payload,'$.taskId')=?`,
			eventlog.TypeMessageCreated, batch.Tasks[3].ID).Scan(&startNoticeAt)
		_ = s.db.QueryRow(s.ctx, `SELECT COALESCE(MIN(at),0) FROM events WHERE type=? AND json_extract(payload,'$.id')=? AND json_extract(payload,'$.status')='running'`,
			eventlog.TypeTaskUpdated, batch.Tasks[3].ID).Scan(&runningEventAt)
		_ = s.db.QueryRow(s.ctx, `SELECT COALESCE(MIN(at),0) FROM events WHERE type=? AND json_extract(payload,'$.taskId')=?`,
			eventlog.TypeTaskProgress, batch.Tasks[3].ID).Scan(&progressEventAt)
		_ = s.db.QueryRow(s.ctx, `SELECT COALESCE(MIN(created_at),0) FROM runtime_checkpoints WHERE scope='task' AND ref_id=? AND attempt=?`,
			batch.Tasks[3].ID, stalled.Attempt).Scan(&checkpointAt)
		lateCallback := time.Time{}
		select {
		case lateCallback = <-joinedStarted:
		case <-time.After(500 * time.Millisecond):
		}
		logDispatchStages(lateCallback)
		t.Fatalf("executor entry missed 500ms after any prerequisite finished: gateReleasedAt=%s finishedAt=%d observedTaskAt=%s observedDelay=%s startedAt=%d startNoticeEventAt=%d runningEventAt=%d progressEventAt=%d checkpointAt=%d lateCallbackAt=%s lateCallbackDelay=%s steps=%+v target=%+v readErr=%v",
			gateReleasedAt.Format(time.RFC3339Nano), completed.FinishedAt,
			completedObservedAt.Format(time.RFC3339Nano), completedObservedAt.Sub(time.UnixMilli(completed.FinishedAt)),
			stalled.StartedAt, startNoticeAt, runningEventAt, progressEventAt, checkpointAt,
			lateCallback.Format(time.RFC3339Nano), lateCallback.Sub(time.UnixMilli(completed.FinishedAt)), stalled.Steps, stalled, readErr)
	}
	joined = s.awaitTask(batch.Tasks[3].ID, func(task coretask.Task) bool { return task.StartedAt > 0 })
	delay := time.Duration(joined.StartedAt-completed.FinishedAt) * time.Millisecond
	callbackDelay := callbackAt.Sub(time.UnixMilli(completed.FinishedAt))
	logDispatchStages(callbackAt)
	if joined.Attempt != 1 || joined.TriggerCount != 1 || delay < 0 || delay > 500*time.Millisecond || callbackDelay < 0 || callbackDelay > 500*time.Millisecond {
		t.Fatalf("any release state=%+v predecessor=%+v durableDelay=%s executorCallbackAt=%s callbackDelay=%s gateReleasedAt=%s completedObservedAt=%s",
			joined, completed, delay, callbackAt.Format(time.RFC3339Nano), callbackDelay,
			gateReleasedAt.Format(time.RFC3339Nano), completedObservedAt.Format(time.RFC3339Nano))
	}
	if checkpoint != nil {
		checkpoint.active.Store(false)
		if calls := checkpoint.calls.Load(); calls != 0 {
			t.Fatalf("dependency execution still waited for %d whole-database checkpoints", calls)
		}
		checkpoint.active.Store(true)
		if err := s.db.Flush(s.ctx); err != nil {
			t.Fatal(err)
		}
		checkpoint.active.Store(false)
		if calls := checkpoint.calls.Load(); calls != 1 {
			t.Fatalf("checkpoint probe observed %d explicit checkpoints, want one", calls)
		}
		t.Log("no whole-database checkpoint before executor; explicit checkpoint still uses the real SQLite driver")
	}
	var checkpointCount, startMessageCount, runningSteps int
	if err := s.db.QueryRow(s.ctx, `SELECT COUNT(*) FROM runtime_checkpoints WHERE scope='task' AND ref_id=? AND attempt=? AND reason='dispatch'`,
		joined.ID, joined.Attempt).Scan(&checkpointCount); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(s.ctx, `SELECT COUNT(*) FROM messages WHERE task_id=? AND category='progress' AND text LIKE '任务开始：%'`,
		joined.ID).Scan(&startMessageCount); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(s.ctx, `SELECT COUNT(*) FROM task_steps WHERE task_id=? AND status='running'`, joined.ID).Scan(&runningSteps); err != nil {
		t.Fatal(err)
	}
	if checkpointCount != 1 || startMessageCount != 1 || runningSteps != 1 {
		t.Fatalf("dispatch transaction did not persist one start receipt/checkpoint/running step before execution: task=%+v checkpoint=%d message=%d runningSteps=%d",
			joined, checkpointCount, startMessageCount, runningSteps)
	}
	var parentReceiptEvent, parentTerminalEvent int64
	if err := s.db.QueryRow(s.ctx, `SELECT id FROM events WHERE type=? AND json_extract(payload,'$.id')=?`,
		eventlog.TypeMessageCreated, completed.EndMessageID).Scan(&parentReceiptEvent); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(s.ctx, `SELECT id FROM events WHERE type=? AND json_extract(payload,'$.id')=?
		AND json_extract(payload,'$.status')='done' AND json_extract(payload,'$.endMessageId')=? ORDER BY id LIMIT 1`,
		eventlog.TypeTaskUpdated, completed.ID, completed.EndMessageID).Scan(&parentTerminalEvent); err != nil {
		t.Fatal(err)
	}
	if parentReceiptEvent == 0 || parentTerminalEvent != parentReceiptEvent+1 {
		t.Fatalf("parent terminal receipt and state event were not appended as one ordered durable batch: receipt=%d terminal=%d",
			parentReceiptEvent, parentTerminalEvent)
	}
	var prerequisiteDoneEvent, dependentReleaseEvent, dependentStartMessageEvent, dependentRunningEvent int64
	if err := s.db.QueryRow(s.ctx, `SELECT MIN(id) FROM events WHERE type=? AND json_extract(payload,'$.id')=? AND json_extract(payload,'$.status')='done'`,
		eventlog.TypeTaskUpdated, batch.Tasks[0].ID).Scan(&prerequisiteDoneEvent); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(s.ctx, `SELECT MIN(id) FROM events WHERE type=? AND json_extract(payload,'$.id')=? AND json_extract(payload,'$.triggerCount')=1 AND json_extract(payload,'$.status')='queued'`,
		eventlog.TypeTaskUpdated, batch.Tasks[3].ID).Scan(&dependentReleaseEvent); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(s.ctx, `SELECT MIN(id) FROM events WHERE type=? AND json_extract(payload,'$.taskId')=? AND json_extract(payload,'$.text') LIKE '任务开始：%'`,
		eventlog.TypeMessageCreated, batch.Tasks[3].ID).Scan(&dependentStartMessageEvent); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(s.ctx, `SELECT MIN(id) FROM events WHERE type=? AND json_extract(payload,'$.id')=? AND json_extract(payload,'$.status')='running'`,
		eventlog.TypeTaskUpdated, batch.Tasks[3].ID).Scan(&dependentRunningEvent); err != nil {
		t.Fatal(err)
	}
	if prerequisiteDoneEvent == 0 || dependentReleaseEvent == 0 || dependentStartMessageEvent == 0 || dependentRunningEvent == 0 ||
		prerequisiteDoneEvent >= dependentReleaseEvent || dependentReleaseEvent >= dependentStartMessageEvent ||
		dependentStartMessageEvent >= dependentRunningEvent {
		t.Fatalf("event replay ordering lost prerequisite completion before dependent release/start: done=%d release=%d startMessage=%d running=%d",
			prerequisiteDoneEvent, dependentReleaseEvent, dependentStartMessageEvent, dependentRunningEvent)
	}
	close(joinedRelease)
	for _, key := range []string{"前置乙", "前置丙"} {
		close(gates[key])
	}
	for _, source := range batch.Tasks[1:3] {
		s.awaitTask(source.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
	}
	finished := s.awaitTask(batch.Tasks[3].ID, func(task coretask.Task) bool {
		return task.Status == coretask.StatusDone && task.EndMessageID != ""
	})
	if finished.Attempt != 1 || finished.TriggerCount != 1 {
		t.Fatalf("later prerequisite completions retriggered an any dependency: %+v", finished)
	}
	var storedStepIDs []string
	stepRows, err := s.db.Query(s.ctx, `SELECT id FROM task_steps WHERE task_id=? AND status='done' ORDER BY seq`, parentID)
	if err != nil {
		t.Fatal(err)
	}
	for stepRows.Next() {
		var id string
		if err := stepRows.Scan(&id); err != nil {
			stepRows.Close()
			t.Fatal(err)
		}
		storedStepIDs = append(storedStepIDs, id)
	}
	if err := stepRows.Err(); err != nil {
		stepRows.Close()
		t.Fatal(err)
	}
	stepRows.Close()
	var persistedStepEvents []string
	var persistedStepEventIDs []int64
	var persistedStepAttempts []int
	rows, err := s.db.Query(s.ctx, `SELECT id,json_extract(payload,'$.stepId'),json_extract(payload,'$.attempt') FROM events WHERE type=? AND json_extract(payload,'$.taskId')=? AND json_extract(payload,'$.status')='done' ORDER BY id`,
		eventlog.TypeTaskStep, parentID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		var eventID int64
		var eventAttempt int
		if err := rows.Scan(&eventID, &id, &eventAttempt); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		persistedStepEventIDs = append(persistedStepEventIDs, eventID)
		persistedStepAttempts = append(persistedStepAttempts, eventAttempt)
		persistedStepEvents = append(persistedStepEvents, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		t.Fatal(err)
	}
	rows.Close()
	if len(storedStepIDs) == 0 || len(persistedStepEvents) != len(storedStepIDs) {
		t.Fatalf("completed step events were lost or partially persisted: stored=%v events=%v", storedStepIDs, persistedStepEvents)
	}
	for i := range storedStepIDs {
		if persistedStepAttempts[i] != completed.Attempt {
			t.Fatalf("completed step event belongs to attempt %d, want %d: %v", persistedStepAttempts[i], completed.Attempt, persistedStepAttempts)
		}
		if persistedStepEvents[i] != storedStepIDs[i] {
			t.Fatalf("completed step event order/identity changed: stored=%v events=%v", storedStepIDs, persistedStepEvents)
		}
		if i > 0 && persistedStepEventIDs[i] != persistedStepEventIDs[i-1]+1 {
			t.Fatalf("completed step events were not persisted as one ordered batch: eventIDs=%v", persistedStepEventIDs)
		}
	}
	replayed, err := s.events.Replay(s.ctx, prerequisiteDoneEvent-1)
	if err != nil {
		t.Fatal(err)
	}
	var replayedStepIDs []string
	for _, event := range replayed {
		if event.Type != eventlog.TypeTaskStep {
			continue
		}
		var payload struct {
			TaskID string `json:"taskId"`
			StepID string `json:"stepId"`
			Status string `json:"status"`
		}
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.TaskID == parentID && payload.Status == "done" {
			replayedStepIDs = append(replayedStepIDs, payload.StepID)
		}
	}
	if len(replayedStepIDs) != len(storedStepIDs) {
		t.Fatalf("event replay lost completed step events: stored=%v replayed=%v", storedStepIDs, replayedStepIDs)
	}
	for i := range storedStepIDs {
		if replayedStepIDs[i] != storedStepIDs[i] {
			t.Fatalf("event replay reordered completed steps: stored=%v replayed=%v", storedStepIDs, replayedStepIDs)
		}
	}
	var tailIDs []int64
	var tailTypes []string
	tailRows, err := s.db.Query(s.ctx, `SELECT id,type FROM events WHERE id>? AND (
		(type=? AND json_extract(payload,'$.taskId')=? AND json_extract(payload,'$.status')='done') OR
		(type=? AND json_extract(payload,'$.id')=? AND json_extract(payload,'$.status')='done') OR
		(type=? AND json_extract(payload,'$.taskId')=? AND json_extract(payload,'$.progress')=100)
		) ORDER BY id`, dependentReleaseEvent, eventlog.TypeTaskStep, parentID,
		eventlog.TypeTaskUpdated, parentID, eventlog.TypeTaskProgress, parentID)
	if err != nil {
		t.Fatal(err)
	}
	for tailRows.Next() {
		var id int64
		var kind string
		if err := tailRows.Scan(&id, &kind); err != nil {
			tailRows.Close()
			t.Fatal(err)
		}
		tailIDs = append(tailIDs, id)
		tailTypes = append(tailTypes, kind)
	}
	if err := tailRows.Err(); err != nil {
		tailRows.Close()
		t.Fatal(err)
	}
	tailRows.Close()
	if len(tailIDs) != len(storedStepIDs)+2 || tailTypes[len(tailTypes)-2] != eventlog.TypeTaskUpdated ||
		tailTypes[len(tailTypes)-1] != eventlog.TypeTaskProgress {
		t.Fatalf("terminal projection tail order/count = ids %v types %v, want %d steps then task.updated and progress",
			tailIDs, tailTypes, len(storedStepIDs))
	}
	for i := 1; i < len(tailIDs); i++ {
		if tailIDs[i] != tailIDs[i-1]+1 {
			t.Fatalf("terminal projection was not committed as one contiguous event batch: ids=%v types=%v", tailIDs, tailTypes)
		}
	}
	select {
	case <-joinedStarted:
		t.Fatal("any downstream executed more than once")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestIntegrationDependencyDispatchStepProjectionFailureRunsQuietlyOnce(t *testing.T) {
	parentGate := make(chan struct{})
	childGate := make(chan struct{})
	parentStarted := make(chan struct{}, 1)
	childStarted := make(chan time.Time, 2)
	var childCalls atomic.Int32
	s := newTaskSite(t, executionFunc(func(ctx context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		switch req.Task.Title {
		case "前置任务":
			parentStarted <- struct{}{}
			select {
			case <-parentGate:
			case <-ctx.Done():
				return coretask.ExecutionResult{}, ctx.Err()
			}
		case "依赖任务":
			childCalls.Add(1)
			childStarted <- time.Now()
			select {
			case <-childGate:
			case <-ctx.Done():
				return coretask.ExecutionResult{}, ctx.Err()
			}
		}
		return coretask.ExecutionResult{Report: "完成", Steps: 1}, nil
	}))
	s.tasks.StartDelay = 0
	owner := s.child("dependency dispatch step projection")
	batch, err := s.tasks.CreateBatch(s.ctx, owner, coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{
		{Key: "parent", Title: "前置任务"},
		{Key: "child", Title: "依赖任务", DependsOn: []string{"parent"}, JoinMode: "all"},
	}})
	if err != nil || len(batch.Tasks) != 2 {
		t.Fatal(batch, err)
	}
	select {
	case <-parentStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("prerequisite did not enter its executor")
	}
	childID := batch.Tasks[1].ID
	if err := s.db.Write(s.ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(s.ctx, `CREATE TRIGGER refuse_dependency_step_start
			BEFORE INSERT ON task_steps WHEN NEW.task_id='`+childID+`' AND NEW.status='running'
			BEGIN SELECT RAISE(FAIL, 'fixture rejects dependent step'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	close(parentGate)
	completed := s.awaitTask(batch.Tasks[0].ID, func(task coretask.Task) bool {
		return task.Status == coretask.StatusDone && task.EndMessageID != ""
	})
	select {
	case <-childStarted:
	case <-time.After(5 * time.Second):
		t.Fatalf("step projection failure blocked the otherwise admitted task; parent=%+v", completed)
	}
	child, err := s.tasks.Get(s.ctx, childID)
	if err != nil || child.Status != coretask.StatusRunning || child.WaitingReason != "" ||
		child.Attempt != 1 || child.TriggerCount != 1 || child.StartedAt == 0 || child.ReportMessageID == "" || childCalls.Load() != 1 {
		t.Fatalf("optional step projection failure should run the admitted task once: child=%+v calls=%d err=%v",
			child, childCalls.Load(), err)
	}
	if checkpoints := s.number(`SELECT COUNT(*) FROM runtime_checkpoints WHERE scope='task' AND ref_id=? AND attempt=1 AND reason='dispatch'`, childID); checkpoints != 1 {
		t.Fatalf("quiet fallback must keep exactly one required dispatch checkpoint, got %d", checkpoints)
	}
	if messages := s.number(`SELECT COUNT(*) FROM messages WHERE task_id=? AND category='progress' AND text LIKE '任务开始：%'`, childID); messages != 1 {
		t.Fatalf("quiet fallback must keep exactly one start receipt, got %d", messages)
	}
	if running := s.number(`SELECT COUNT(*) FROM task_steps WHERE task_id=? AND status='running'`, childID); running != 0 {
		t.Fatalf("quiet fallback must leave the failed step projection pending, got %d running steps", running)
	}
	if events := s.number(`SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.taskId')=? AND json_extract(payload,'$.status')='running'`,
		eventlog.TypeTaskStep, childID); events != 0 {
		t.Fatalf("quiet fallback published a running step event despite projection failure: %d", events)
	}
	close(childGate)
	finished := s.awaitTask(childID, func(task coretask.Task) bool {
		return task.Status == coretask.StatusDone && task.EndMessageID != ""
	})
	if childCalls.Load() != 1 || finished.Attempt != 1 || finished.TriggerCount != 1 || finished.ReportMessageID == "" {
		t.Fatalf("quiet step fallback did not complete exactly once: task=%+v calls=%d", finished, childCalls.Load())
	}
	select {
	case <-childStarted:
		t.Fatal("step projection fallback executed the task more than once")
	default:
	}
}

func TestIntegrationEachDependencyRetriggersOnceWithBothCompletionReceipts(t *testing.T) {
	rootA, rootB, firstFollow := make(chan struct{}), make(chan struct{}), make(chan struct{})
	calls := make(chan int, 3)
	s := newTaskSite(t, executionFunc(func(ctx context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		var gate chan struct{}
		switch req.Task.Title {
		case "甲":
			gate = rootA
		case "乙":
			gate = rootB
		case "跟进":
			calls <- req.Task.Attempt
			if req.Task.TriggerCount == 1 {
				gate = firstFollow
			}
		}
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return coretask.ExecutionResult{}, ctx.Err()
			}
		}
		return coretask.ExecutionResult{Report: "资料已复核", Steps: 1}, nil
	}))
	owner := s.child("逐项跟进")
	batch, err := s.tasks.CreateBatch(s.ctx, owner, coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{
		{Key: "a", Title: "甲"}, {Key: "b", Title: "乙"}, {Key: "follow", Title: "跟进", DependsOn: []string{"a", "b"}, JoinMode: "each"},
	}})
	if err != nil || len(batch.Tasks) != 3 {
		t.Fatal(batch, err)
	}
	follow := batch.Tasks[2]
	close(rootA)
	select {
	case n := <-calls:
		if n != follow.Attempt+1 {
			t.Fatal(n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first source did not start follow-up")
	}
	close(rootB)
	s.awaitTask(batch.Tasks[1].ID, func(t coretask.Task) bool { return t.Status == "done" && t.EndMessageID != "" })
	active, err := s.tasks.Get(s.ctx, follow.ID)
	if err != nil || active.Status != "running" || active.Attempt != follow.Attempt+1 || active.TriggerCount != 1 || active.EndMessageID != "" {
		t.Fatal(active, err)
	}
	close(firstFollow)
	select {
	case n := <-calls:
		if n != follow.Attempt+2 {
			t.Fatal(n)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("second source completed during work but did not cause follow-up: %s", eachDependencyFailureSnapshot(s, follow.ID))
	}
	done := s.awaitTask(follow.ID, func(t coretask.Task) bool {
		return t.Status == "done" && t.Attempt == follow.Attempt+2 && t.EndMessageID != ""
	})
	if done.TriggerCount != 2 || done.ReportMessageID == active.ReportMessageID || done.Progress != 100 {
		t.Fatal(done)
	}
	for _, prefix := range []string{"任务开始：%", "任务结束：%"} {
		if n := s.number("SELECT count(*) FROM messages WHERE task_id=? AND text LIKE ?", follow.ID, prefix); n != 2 {
			t.Fatal(prefix, n)
		}
	}
	detail, err := s.tasks.ConvTaskDetail(s.ctx, owner, done.ID, 10, 0)
	if err != nil || len(detail.Steps) != 3 {
		t.Fatal(detail, err)
	}
	for _, step := range detail.Steps {
		if step.Status != "done" {
			t.Fatal(step)
		}
	}
	select {
	case n := <-calls:
		t.Fatal("unexpected repeated dispatch", n)
	default:
	}
}

func eachDependencyFailureSnapshot(s *taskSite, taskID string) string {
	task, taskErr := s.tasks.Get(s.ctx, taskID)
	rows, depErr := s.db.Query(s.ctx, `SELECT d.dep_id,t.status FROM task_deps d
		LEFT JOIN tasks t ON t.id=d.dep_id WHERE d.task_id=? ORDER BY d.dep_id`, taskID)
	var deps []string
	if depErr == nil {
		for rows.Next() {
			var id string
			var status sql.NullString
			if err := rows.Scan(&id, &status); err != nil {
				deps = append(deps, "scan-error="+err.Error())
				break
			}
			deps = append(deps, fmt.Sprintf("%s:%s", id, status.String))
		}
		depErr = rows.Err()
		rows.Close()
	}
	var starts, ends, dispatch int
	countsErr := s.db.QueryRow(s.ctx, `SELECT count(CASE WHEN text LIKE '任务开始：%' THEN 1 END),
		count(CASE WHEN text LIKE '任务结束：%' THEN 1 END) FROM messages WHERE task_id=?`, taskID).Scan(&starts, &ends)
	if err := s.db.QueryRow(s.ctx, `SELECT count(*) FROM runtime_checkpoints WHERE scope='task' AND ref_id=? AND attempt=? AND reason='dispatch'`,
		taskID, task.Attempt).Scan(&dispatch); countsErr == nil {
		countsErr = err
	}
	events, eventErr := s.db.Query(s.ctx, `SELECT id,type,payload FROM events
		WHERE json_extract(payload,'$.id')=? OR json_extract(payload,'$.taskId')=? ORDER BY id DESC LIMIT 8`, taskID, taskID)
	var recent []string
	if eventErr == nil {
		for events.Next() {
			var id int64
			var kind string
			var payload []byte
			if err := events.Scan(&id, &kind, &payload); err != nil {
				recent = append(recent, "scan-error="+err.Error())
				break
			}
			recent = append(recent, fmt.Sprintf("%d:%s:%s", id, kind, payload))
		}
		eventErr = events.Err()
		events.Close()
	}
	return fmt.Sprintf("task=%+v getErr=%v deps=%v depErr=%v receipts(start=%d end=%d) dispatchCheckpoints=%d countErr=%v events=%v eventErr=%v",
		task, taskErr, deps, depErr, starts, ends, dispatch, countsErr, recent, eventErr)
}
func TestIntegrationCancelChainInterruptsOnlyStartedDescendants(t *testing.T) {
	rootA, rootB, follow := make(chan struct{}), make(chan struct{}), make(chan struct{})
	active := make(chan struct{})
	s := newTaskSite(t, executionFunc(func(ctx context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		var gate chan struct{}
		switch req.Task.Title {
		case "先完成":
			gate = rootA
		case "将停止":
			gate = rootB
		case "已启动":
			gate = follow
			close(active)
		case "等两份":
			return coretask.ExecutionResult{}, nil
		}
		select {
		case <-gate:
			return coretask.ExecutionResult{Report: "完成"}, nil
		case <-ctx.Done():
			return coretask.ExecutionResult{}, ctx.Err()
		}
	}))
	owner := s.child("分支停止")
	batch, err := s.tasks.CreateBatch(s.ctx, owner, coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{
		{Key: "a", Title: "先完成"}, {Key: "b", Title: "将停止"}, {Key: "running", Title: "已启动", DependsOn: []string{"a", "b"}, JoinMode: "any"}, {Key: "waiting", Title: "等两份", DependsOn: []string{"a", "b"}, JoinMode: "all"},
	}})
	if err != nil || len(batch.Tasks) != 4 {
		t.Fatal(batch, err)
	}
	close(rootA)
	select {
	case <-active:
	case <-time.After(5 * time.Second):
		t.Fatal("downstream did not start")
	}
	target, ids, changed, err := s.tasks.CancelScope(s.ctx, batch.Tasks[1].ID, "chain")
	if err != nil || !changed || len(ids) != 1 || ids[0] != target.ID || target.Status != "cancelled" {
		t.Fatal(target, ids, changed, err)
	}
	for i, state := range []string{"done", "cancelled", "interrupted", "pending"} {
		tsk, err := s.tasks.Get(s.ctx, batch.Tasks[i].ID)
		if err != nil || tsk.Status != state {
			t.Fatal(tsk, err)
		}
		switch i {
		case 2:
			if s.number("SELECT count(*) FROM task_traces WHERE task_id=? AND category='interrupt'", tsk.ID) != 1 {
				t.Fatal("interrupt trace", tsk)
			}
		case 3:
			if tsk.WaitingReason != "dependency" || tsk.TriggerCount != 0 || tsk.StartedAt != 0 || tsk.ReportMessageID != "" {
				t.Fatal(tsk)
			}
		}
	}
	repeated, ids, changed, err := s.tasks.CancelScope(s.ctx, target.ID, "chain")
	if err != nil || changed || len(ids) != 0 || repeated.EndMessageID != target.EndMessageID || repeated.UpdatedAt != target.UpdatedAt {
		t.Fatal(repeated, ids, changed, err)
	}
}

func TestIntegrationTerminalEventFailureRollsBackReportAndDoesNotStartDependent(t *testing.T) {
	entered := make(chan string, 1)
	release := make(chan struct{})
	var calls atomic.Int32
	s := newTaskSite(t, executionFunc(func(ctx context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		calls.Add(1)
		if req.Task.Title == "前置账单" {
			entered <- req.Task.ExecutorAgentID
			select {
			case <-release:
			case <-ctx.Done():
				return coretask.ExecutionResult{}, ctx.Err()
			}
			return coretask.ExecutionResult{Report: "已核对账单", Summary: "账单核对完成", Steps: 1}, nil
		}
		return coretask.ExecutionResult{Report: "下游不应运行", Steps: 1}, nil
	}))
	s.tasks.StartDelay = 0
	owner := s.child("原子完成回执")
	if _, err := s.sessions.SetExecutorAgent(s.ctx, owner, "simo"); err != nil {
		t.Fatal(err)
	}
	flow, err := s.tasks.CreateWorkflow(s.ctx, coretask.NewWorkflow{SessionID: owner, Title: "账单核对", Tasks: []coretask.NewWorkflowTask{
		{Key: "source", Title: "前置账单"},
		{Key: "dependent", Title: "核对下游", DependsOn: []string{"source"}},
	}})
	if err != nil || len(flow.Tasks) != 2 {
		t.Fatalf("workflow admission = %+v / %v", flow, err)
	}
	var storedExecutor string
	if err := s.db.QueryRow(s.ctx, "SELECT executor_agent_id FROM tasks WHERE id=?", flow.Tasks[0].ID).Scan(&storedExecutor); err != nil || storedExecutor != "" {
		t.Fatalf("session executor override was unexpectedly copied into the legacy task row: %q / %v", storedExecutor, err)
	}
	select {
	case executor := <-entered:
		if executor != "agent:simo" {
			t.Fatalf("real executor did not receive the session override: %q", executor)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("source task did not enter its executor")
	}
	if err := s.db.Write(s.ctx, func(tx *sql.Tx) error {
		statement := fmt.Sprintf(`CREATE TRIGGER refuse_source_done_event BEFORE INSERT ON events
			WHEN NEW.type='task.updated' AND json_extract(NEW.payload,'$.id')='%s' AND json_extract(NEW.payload,'$.status')='done'
			BEGIN SELECT RAISE(ABORT, 'terminal event unavailable'); END`, flow.Tasks[0].ID)
		_, err := tx.ExecContext(s.ctx, statement)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	close(release)
	failed := s.awaitTask(flow.Tasks[0].ID, func(task coretask.Task) bool {
		return task.Status == coretask.StatusFailed && task.EndMessageID != ""
	})
	if failed.Attempt != 1 || calls.Load() != 1 || s.number(`SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=? AND json_extract(payload,'$.status')='done'`,
		eventlog.TypeTaskUpdated, flow.Tasks[0].ID) != 0 {
		t.Fatalf("failed atomic completion was replayed or published as success: task=%+v calls=%d", failed, calls.Load())
	}
	dependent := s.awaitTask(flow.Tasks[1].ID, func(task coretask.Task) bool { return task.Status == coretask.StatusBlocked })
	if dependent.Attempt != 1 || dependent.ReportMessageID != "" || calls.Load() != 1 {
		t.Fatalf("a failed terminal commit dispatched its dependent: %+v calls=%d", dependent, calls.Load())
	}
	if artifacts := s.number("SELECT COUNT(*) FROM task_artifacts WHERE task_id=?", flow.Tasks[0].ID); artifacts != 0 {
		t.Fatalf("rolled-back completion retained artifact metadata: %d", artifacts)
	}
	artifactRoot := filepath.Join(filepath.Dir(s.workspace), "artifacts")
	var files []string
	if err := filepath.WalkDir(artifactRoot, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			files = append(files, path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("rolled-back completion retained report files: %v", files)
	}
}
