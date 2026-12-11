package tasks_test

import (
	"context"
	"database/sql"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	coretask "simo/internal/core/task"
)

func TestIntegrationRequiredDispatchCheckpointFailureIsVisibleAndRetryable(t *testing.T) {
	var calls atomic.Int32
	s := newTaskSite(t, executionFunc(func(context.Context, coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		calls.Add(1)
		return coretask.ExecutionResult{Report: "已完成"}, nil
	}))
	s.tasks.StartDelay = 0
	owner := s.child("required checkpoint recovery")
	if err := s.db.Write(s.ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(s.ctx, `CREATE TRIGGER refuse_dispatch_checkpoint
			BEFORE INSERT ON runtime_checkpoints WHEN NEW.scope='task' AND NEW.reason='dispatch'
			BEGIN SELECT RAISE(ABORT, 'dispatch checkpoint unavailable'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	task, err := s.tasks.Create(s.ctx, coretask.NewTask{SessionID: owner, Title: "检查必要恢复点"})
	if err != nil {
		t.Fatal(err)
	}
	failed := s.awaitTask(task.ID, func(item coretask.Task) bool {
		return item.Status == coretask.StatusFailed && item.EndMessageID != ""
	})
	if calls.Load() != 0 || failed.Attempt != 1 || failed.StartedAt != 0 || failed.ReportMessageID != "" ||
		!strings.Contains(failed.FailReason, "读取任务续跑记录") {
		t.Fatalf("required recovery checkpoint failure must fail closed with a visible receipt: task=%+v calls=%d", failed, calls.Load())
	}
	if got := s.number(`SELECT COUNT(*) FROM messages WHERE task_id=? AND category='progress' AND text LIKE '任务开始：%'`, task.ID); got != 0 {
		t.Fatalf("rolled back required checkpoint failure left %d start receipts", got)
	}
	if got := s.number(`SELECT COUNT(*) FROM runtime_checkpoints WHERE scope='task' AND ref_id=? AND attempt=1`, task.ID); got != 0 {
		t.Fatalf("failed dispatch wrote %d runtime checkpoints", got)
	}
	if err := s.db.Write(s.ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(s.ctx, `DROP TRIGGER refuse_dispatch_checkpoint`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.tasks.Retry(s.ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	completed := s.awaitTask(task.ID, func(item coretask.Task) bool {
		return item.Status == coretask.StatusDone && item.EndMessageID != ""
	})
	if calls.Load() != 1 || completed.Attempt != 2 || completed.ReportMessageID == "" || completed.EndMessageID == failed.EndMessageID {
		t.Fatalf("repair and retry did not run exactly one new attempt: task=%+v calls=%d", completed, calls.Load())
	}
	if got := s.number(`SELECT COUNT(*) FROM runtime_checkpoints WHERE scope='task' AND ref_id=? AND attempt=2 AND reason='dispatch'`, task.ID); got != 1 {
		t.Fatalf("retry dispatch checkpoint count=%d, want 1", got)
	}
}

func TestIntegrationStartReceiptFailureKeepsOriginalAttemptForRestart(t *testing.T) {
	var calls atomic.Int32
	s := newTaskSite(t, executionFunc(func(context.Context, coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		calls.Add(1)
		return coretask.ExecutionResult{Report: "已完成"}, nil
	}))
	s.tasks.StartDelay = 0
	owner := s.child("required start receipt recovery")
	if err := s.db.Write(s.ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(s.ctx, `CREATE TRIGGER refuse_task_start_receipt
			BEFORE INSERT ON messages WHEN NEW.category='progress' AND NEW.text LIKE '任务开始：%'
			BEGIN SELECT RAISE(ABORT, 'start receipt unavailable'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	task, err := s.tasks.Create(s.ctx, coretask.NewTask{SessionID: owner, Title: "检查开始回执"})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	queued, err := s.tasks.Get(s.ctx, task.ID)
	if err != nil || queued.Status != coretask.StatusQueued || queued.Attempt != 1 || queued.StartedAt != 0 ||
		queued.ReportMessageID != "" || queued.EndMessageID != "" || calls.Load() != 0 {
		t.Fatalf("start receipt write failure must leave the original attempt replayable: task=%+v calls=%d err=%v", queued, calls.Load(), err)
	}
	if starts := s.number(`SELECT COUNT(*) FROM messages WHERE task_id=? AND category='progress' AND text LIKE '任务开始：%'`, task.ID); starts != 0 {
		t.Fatalf("failed receipt transaction left %d start messages", starts)
	}
	if checkpoints := s.number(`SELECT COUNT(*) FROM runtime_checkpoints WHERE scope='task' AND ref_id=? AND attempt=1`, task.ID); checkpoints != 0 {
		t.Fatalf("failed receipt transaction left %d recovery checkpoints", checkpoints)
	}
	if err := s.db.Write(s.ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(s.ctx, `DROP TRIGGER refuse_task_start_receipt`)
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
	completed := s.awaitTask(task.ID, func(item coretask.Task) bool {
		return item.Status == coretask.StatusDone && item.EndMessageID != ""
	})
	if calls.Load() != 1 || completed.Attempt != 1 || completed.StartedAt == 0 || completed.ReportMessageID == "" {
		t.Fatalf("restart did not reuse the original attempt exactly once: task=%+v calls=%d", completed, calls.Load())
	}
	if starts := s.number(`SELECT COUNT(*) FROM messages WHERE task_id=? AND category='progress' AND text LIKE '任务开始：%'`, task.ID); starts != 1 {
		t.Fatalf("restart created %d start receipts, want 1", starts)
	}
}
