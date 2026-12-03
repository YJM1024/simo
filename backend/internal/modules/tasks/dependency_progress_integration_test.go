package tasks_test

import (
	"context"
	"database/sql"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"sync/atomic"
	"testing"
	"time"
)

func TestIntegrationAnyDependencyStartsWithin500msAfterFirstCompletedPrerequisite(t *testing.T) {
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
	s := newTaskSite(t, executionFunc(func(ctx context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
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
	}))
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
	for range gates {
		select {
		case started := <-rootStarted:
			if time.Since(admittedAt) < 2500*time.Millisecond || started.at.Sub(admittedAt) < 2500*time.Millisecond {
				t.Fatalf("ordinary root task %q skipped its configured start delay: admitted=%s started=%s",
					started.title, admittedAt, started.at)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("all independent prerequisites should start through the normal delayed path")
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

	gateReleasedAt := time.Now()
	close(gates["前置甲"])
	completed := s.awaitTask(batch.Tasks[0].ID, func(task coretask.Task) bool {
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
		t.Fatalf("executor entry missed 500ms after any prerequisite finished: gateReleasedAt=%s finishedAt=%d observedTaskAt=%s observedDelay=%s startedAt=%d startNoticeEventAt=%d runningEventAt=%d progressEventAt=%d checkpointAt=%d lateCallbackAt=%s lateCallbackDelay=%s steps=%+v target=%+v readErr=%v",
			gateReleasedAt.Format(time.RFC3339Nano), completed.FinishedAt,
			completedObservedAt.Format(time.RFC3339Nano), completedObservedAt.Sub(time.UnixMilli(completed.FinishedAt)),
			stalled.StartedAt, startNoticeAt, runningEventAt, progressEventAt, checkpointAt,
			lateCallback.Format(time.RFC3339Nano), lateCallback.Sub(time.UnixMilli(completed.FinishedAt)), stalled.Steps, stalled, readErr)
	}
	joined = s.awaitTask(batch.Tasks[3].ID, func(task coretask.Task) bool { return task.StartedAt > 0 })
	delay := time.Duration(joined.StartedAt-completed.FinishedAt) * time.Millisecond
	callbackDelay := callbackAt.Sub(time.UnixMilli(completed.FinishedAt))
	t.Logf("verified dependency timestamps: predecessorFinishedAt=%d taskStartedAt=%d durableDelay=%s callbackDelay=%s attempt=%d triggerCount=%d", completed.FinishedAt, joined.StartedAt, delay, callbackDelay, joined.Attempt, joined.TriggerCount)
	if joined.Attempt != 1 || joined.TriggerCount != 1 || delay < 0 || delay > 500*time.Millisecond || callbackDelay < 0 || callbackDelay > 500*time.Millisecond {
		t.Fatalf("any release state=%+v predecessor=%+v durableDelay=%s executorCallbackAt=%s callbackDelay=%s gateReleasedAt=%s completedObservedAt=%s",
			joined, completed, delay, callbackAt.Format(time.RFC3339Nano), callbackDelay,
			gateReleasedAt.Format(time.RFC3339Nano), completedObservedAt.Format(time.RFC3339Nano))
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
	t.Logf("verified ordered dispatch receipts: doneEvent=%d releaseEvent=%d startMessageEvent=%d runningEvent=%d traceStepCount=%d checkpoints=%d", prerequisiteDoneEvent, dependentReleaseEvent, dependentStartMessageEvent, dependentRunningEvent, runningSteps, checkpointCount)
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
	select {
	case <-joinedStarted:
		t.Fatal("any downstream executed more than once")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestIntegrationDependencyDispatchWriteFailureRollsBackAndRestartsOnce(t *testing.T) {
	parentGate := make(chan struct{})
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
		}
		return coretask.ExecutionResult{Report: "完成", Steps: 1}, nil
	}))
	s.tasks.StartDelay = 0
	owner := s.child("dependency dispatch rollback")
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
			BEFORE UPDATE OF status ON task_steps WHEN OLD.task_id='`+childID+`' AND NEW.status='running'
			BEGIN SELECT RAISE(FAIL, 'fixture rejects dependent step'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	close(parentGate)
	completed := s.awaitTask(batch.Tasks[0].ID, func(task coretask.Task) bool {
		return task.Status == coretask.StatusDone && task.EndMessageID != ""
	})
	child := s.awaitTask(childID, func(task coretask.Task) bool {
		return task.Status == coretask.StatusQueued && task.WaitingReason == "" && task.TriggerCount == 1
	})
	time.Sleep(150 * time.Millisecond)
	child, err = s.tasks.Get(s.ctx, childID)
	if err != nil || child.Status != coretask.StatusQueued || child.WaitingReason != "" ||
		child.Attempt != 1 || child.TriggerCount != 1 || child.StartedAt != 0 || child.ReportMessageID != "" || childCalls.Load() != 0 {
		t.Fatalf("failed atomic step write changed the ready child or invoked its executor: child=%+v calls=%d err=%v",
			child, childCalls.Load(), err)
	}
	if checkpoints := s.number(`SELECT COUNT(*) FROM runtime_checkpoints WHERE scope='task' AND ref_id=? AND attempt=1`, childID); checkpoints != 0 {
		t.Fatalf("rolled back start left checkpoint count=%d", checkpoints)
	}
	if messages := s.number(`SELECT COUNT(*) FROM messages WHERE task_id=? AND category='progress' AND text LIKE '任务开始：%'`, childID); messages != 0 {
		t.Fatalf("rolled back start left a start receipt count=%d", messages)
	}
	if running := s.number(`SELECT COUNT(*) FROM task_steps WHERE task_id=? AND status='running'`, childID); running != 0 {
		t.Fatalf("rolled back start left %d running steps", running)
	}
	if err := s.db.Write(s.ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(s.ctx, "DROP TRIGGER refuse_dependency_step_start")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.tasks.Stop(s.ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.tasks.Start(s.ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-childStarted:
	case <-time.After(5 * time.Second):
		t.Fatalf("queued dependency was not recovered after restart; parent=%+v child=%+v", completed, child)
	}
	finished := s.awaitTask(childID, func(task coretask.Task) bool {
		return task.Status == coretask.StatusDone && task.EndMessageID != ""
	})
	if childCalls.Load() != 1 || finished.Attempt != 1 || finished.TriggerCount != 1 || finished.ReportMessageID == "" {
		t.Fatalf("restart replay duplicated or lost dependency execution: task=%+v calls=%d", finished, childCalls.Load())
	}
	if checkpoints := s.number(`SELECT COUNT(*) FROM runtime_checkpoints WHERE scope='task' AND ref_id=? AND attempt=1 AND reason='dispatch'`, childID); checkpoints != 1 {
		t.Fatalf("restart should create exactly one durable dispatch checkpoint, got %d", checkpoints)
	}
	if messages := s.number(`SELECT COUNT(*) FROM messages WHERE task_id=? AND category='progress' AND text LIKE '任务开始：%'`, childID); messages != 1 {
		t.Fatalf("restart should create exactly one start receipt, got %d", messages)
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
		t.Fatal("second source completed during work but did not cause follow-up")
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
