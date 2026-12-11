package tasks_test

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"simo/internal/platform/sqlite"
)

func TestIntegrationDependencyDispatchRetainsItsAttemptWhenStorageCannotRecordStartOrFailure(t *testing.T) {
	completeParent := make(chan struct{})
	var parentCalls, childCalls atomic.Int32
	executor := executionFunc(func(ctx context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		if req.Task.Title == "前置任务" {
			parentCalls.Add(1)
			select {
			case <-completeParent:
			case <-ctx.Done():
				return coretask.ExecutionResult{}, ctx.Err()
			}
		} else {
			childCalls.Add(1)
		}
		return coretask.ExecutionResult{Report: "依赖工作已完成", Steps: 1}, nil
	})
	writeFailures := make(dispatchFailureNotifications, 1)
	log := slog.New(slog.NewTextHandler(writeFailures, nil))
	s := newTaskSiteWithDatabaseAndLog(t, executor, nil, sqlite.Open, log)
	owner := s.child("依赖启动恢复")
	path := "/api/sessions/" + owner + "/tasks"
	accepted := s.request(http.MethodPost, path, coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{
		{Key: "parent", Title: "前置任务"},
		{Key: "child", Title: "依赖任务", DependsOn: []string{"parent"}, JoinMode: "any"},
	}}, http.StatusCreated)
	if len(accepted.Tasks) != 2 {
		t.Fatalf("expected parent and dependent, got %+v", accepted.Tasks)
	}
	parentID, childID := accepted.Tasks[0].ID, accepted.Tasks[1].ID
	childPath := path + "/" + childID

	writeSQL := func(statements ...string) {
		t.Helper()
		if err := s.db.Write(s.ctx, func(tx *sql.Tx) error {
			for _, statement := range statements {
				if _, err := tx.ExecContext(s.ctx, statement); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	// SQLite rejects the sequenced running event after the start transaction
	// has prepared the state and receipt. It also cannot store a failure receipt.
	writeSQL(
		`CREATE TRIGGER refuse_dependent_start_event BEFORE INSERT ON events
			WHEN NEW.type='task.updated' AND json_extract(NEW.payload,'$.id')='`+childID+`'
			AND json_extract(NEW.payload,'$.status')='running'
			BEGIN SELECT RAISE(ABORT, 'dependent start event rejected'); END`,
		`CREATE TRIGGER refuse_dependent_failure_receipt BEFORE INSERT ON messages
			WHEN NEW.task_id='`+childID+`' AND EXISTS (SELECT 1 FROM tasks WHERE id=NEW.task_id AND status='failed')
			BEGIN SELECT RAISE(ABORT, 'dependent failure receipt rejected'); END`,
	)
	close(completeParent)

	select {
	case record := <-writeFailures:
		if !strings.Contains(record, childID) || !strings.Contains(record, "dependent failure receipt rejected") {
			t.Fatalf("unexpected dispatch failure record: %s", record)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("dependent did not reach the attempted failure-receipt write")
	}

	parent := s.request(http.MethodGet, path+"/"+parentID, nil, http.StatusOK).Task
	child := s.request(http.MethodGet, childPath, nil, http.StatusOK).Task
	if parent.Status != coretask.StatusDone || parent.EndMessageID == "" ||
		child.Status != coretask.StatusQueued || child.WaitingReason != "" || child.TriggerCount != 1 ||
		child.Attempt != 1 || child.StartedAt != 0 || child.ReportMessageID != "" || child.EndMessageID != "" ||
		parentCalls.Load() != 1 || childCalls.Load() != 0 {
		t.Fatalf("failed dispatch advertised work it could not store: parent=%+v child=%+v calls=%d/%d",
			parent, child, parentCalls.Load(), childCalls.Load())
	}
	assertRows := func(query string, want int, args ...any) {
		t.Helper()
		if got := s.number(query, args...); got != want {
			t.Fatalf("%s: got %d, want %d", query, got, want)
		}
	}
	const checkpoints = `SELECT COUNT(*) FROM runtime_checkpoints WHERE scope='task' AND ref_id=?
		AND attempt=1 AND reason='dispatch'`
	const visibleState = `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?
		AND json_extract(payload,'$.status')=?`
	const receipts = `SELECT COUNT(*) FROM messages WHERE task_id=? AND text LIKE ?`
	assertRows(checkpoints, 0, childID)
	assertRows(visibleState, 0, eventlog.TypeTaskUpdated, childID, "running")
	assertRows(visibleState, 0, eventlog.TypeTaskUpdated, childID, "failed")
	assertRows(receipts, 0, childID, "任务开始：%")

	if err := s.tasks.Stop(s.ctx); err != nil {
		t.Fatal(err)
	}
	writeSQL("DROP TRIGGER refuse_dependent_start_event", "DROP TRIGGER refuse_dependent_failure_receipt")
	if err := s.tasks.Start(s.ctx); err != nil {
		t.Fatal(err)
	}
	s.awaitTask(childID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
	finished := s.request(http.MethodGet, childPath, nil, http.StatusOK).Task
	if finished.Status != coretask.StatusDone || finished.Attempt != child.Attempt || finished.TriggerCount != 1 ||
		finished.StartedAt == 0 || finished.ReportMessageID == "" || parentCalls.Load() != 1 || childCalls.Load() != 1 {
		t.Fatalf("restart did not recover exactly the original admitted work: task=%+v calls=%d/%d",
			finished, parentCalls.Load(), childCalls.Load())
	}
	assertRows(checkpoints, 1, childID)
	assertRows(visibleState, 1, eventlog.TypeTaskUpdated, childID, "running")
	assertRows(`SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?
		AND json_extract(payload,'$.taskId')=?`, 1, eventlog.TypeMessageCreated, finished.EndMessageID, childID)
	assertRows(receipts, 1, childID, "任务开始：%")
	assertRows(`SELECT COUNT(*) FROM messages WHERE id=? AND task_id=?`, 1, finished.EndMessageID, childID)
}

type dispatchFailureNotifications chan string

func (notifications dispatchFailureNotifications) Write(data []byte) (int, error) {
	if record := string(data); strings.Contains(record, "保存任务启动失败回执失败") {
		select {
		case notifications <- record:
		default:
		}
	}
	return len(data), nil
}
