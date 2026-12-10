package tasks_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sqliteDriver "modernc.org/sqlite"
	coretask "simo/internal/core/task"
	"simo/internal/platform/sqlite"
)

type cancelStoragePhaseKey struct{}

type cancelStoragePhase struct {
	checkpoints int
	fullCommits int
	slowRead    bool
	delayedRead bool
}

type cancelStorageProbe struct{ dsn string }

func (p *cancelStorageProbe) Driver() driver.Driver { return &sqliteDriver.Driver{} }

func (p *cancelStorageProbe) open(path string) (*sqlite.DB, error) {
	return sqlite.OpenWithConnector(path, func(_, dsn string) (*sql.DB, error) {
		p.dsn = dsn
		return sql.OpenDB(p), nil
	})
}

func (p *cancelStorageProbe) Connect(context.Context) (driver.Conn, error) {
	connection, err := p.Driver().Open(p.dsn)
	if err != nil {
		return nil, err
	}
	return &cancelStorageConnection{connection.(taskSQLiteConnection)}, nil
}

type cancelStorageConnection struct{ taskSQLiteConnection }

func (c *cancelStorageConnection) ExecContext(ctx context.Context, sql string, args []driver.NamedValue) (driver.Result, error) {
	if phase, ok := ctx.Value(cancelStoragePhaseKey{}).(*cancelStoragePhase); ok {
		switch sql {
		case "PRAGMA wal_checkpoint(PASSIVE)":
			phase.checkpoints++
			if err := waitForCancelStorage(ctx, 4100*time.Millisecond); err != nil {
				return nil, err
			}
		case "PRAGMA synchronous=FULL":
			phase.fullCommits++
		}
	}
	return c.taskSQLiteConnection.ExecContext(ctx, sql, args)
}

func (c *cancelStorageConnection) QueryContext(ctx context.Context, sql string, args []driver.NamedValue) (driver.Rows, error) {
	if phase, ok := ctx.Value(cancelStoragePhaseKey{}).(*cancelStoragePhase); ok &&
		phase.slowRead && !phase.delayedRead && strings.Contains(sql, "FROM tasks WHERE id = ?") &&
		strings.HasPrefix(sql, "SELECT id, session_id, title") {
		phase.delayedRead = true
		if err := waitForCancelStorage(ctx, 1100*time.Millisecond); err != nil {
			return nil, err
		}
	}
	return c.taskSQLiteConnection.QueryContext(ctx, sql, args)
}

func waitForCancelStorage(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestIntegrationCancellationAndPublicReadUseDurableWALUnderSlowStorage(t *testing.T) {
	entered := make(chan struct{})
	interrupted := make(chan struct{})
	s := newTaskSiteWithDatabase(t, executionFunc(func(ctx context.Context, _ coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		close(entered)
		<-ctx.Done()
		close(interrupted)
		return coretask.ExecutionResult{Report: "迟到的执行结果"}, nil
	}), nil, (&cancelStorageProbe{}).open)
	session := s.child("取消慢盘中的运行任务")
	task := s.launch(session)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("executor never entered")
	}
	detailPath := "/api/tasks/" + task.ID + "?sessionId=" + session
	cancelPath := "/api/sessions/" + session + "/tasks/" + task.ID + "/cancel"
	if before := s.request(http.MethodGet, detailPath, nil, http.StatusOK).Task; before.Status != "running" || before.EndMessageID != "" {
		t.Fatalf("unexpected starting state: %+v", before)
	}

	type response struct {
		Task    coretask.Task
		Changed bool
	}
	request := func(method, path string, phase *cancelStoragePhase) response {
		recorder := httptest.NewRecorder()
		ctx := context.WithValue(t.Context(), cancelStoragePhaseKey{}, phase)
		s.mux.ServeHTTP(recorder, httptest.NewRequestWithContext(ctx, method, path, nil))
		var result response
		if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil || recorder.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s (%v)", method, path, recorder.Code, recorder.Body, err)
		}
		return result
	}
	// Keep the public read slow in both versions so it shares the original five-second budget.
	cancelPhase, readPhase := &cancelStoragePhase{}, &cancelStoragePhase{slowRead: true}
	start := time.Now()
	cancelled := request(http.MethodPost, cancelPath, cancelPhase)
	postTime := time.Since(start)
	read := request(http.MethodGet, detailPath, readPhase).Task
	elapsed := time.Since(start)
	t.Logf("cancel %s, exact public GET %s, combined %s, checkpoints %d, FULL %d, slow read %t",
		postTime, elapsed-postTime, elapsed, cancelPhase.checkpoints, cancelPhase.fullCommits, readPhase.delayedRead)
	if !cancelled.Changed || cancelled.Task.Status != "cancelled" || read.Status != "cancelled" ||
		read.Attempt != 1 || read.EndMessageID == "" || read.EndMessageID != cancelled.Task.EndMessageID {
		t.Fatalf("terminal cancellation did not survive public readback: %+v / %+v", cancelled, read)
	}

	select {
	case <-interrupted:
	default:
		t.Fatal("successful cancellation did not stop its executor")
	}
	if count := s.number("SELECT count(*) FROM task_steps WHERE task_id=? AND status='running'", task.ID); count != 0 {
		t.Fatalf("left %d running steps", count)
	}
	if count := s.number("SELECT count(*) FROM task_artifacts WHERE task_id=?", task.ID); count != 0 {
		t.Fatalf("late executor published %d artifacts", count)
	}
	if count := s.number("SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务结束：%'", task.ID); count != 1 {
		t.Fatalf("stored %d terminal receipts", count)
	}
	if count := s.number("SELECT count(*) FROM events WHERE type='message.created' AND json_extract(payload,'$.id')=?", read.EndMessageID); count != 1 {
		t.Fatalf("stored %d durable terminal receipt events", count)
	}
	repeated := request(http.MethodPost, cancelPath, &cancelStoragePhase{})
	if repeated.Changed || repeated.Task.EndMessageID != read.EndMessageID {
		t.Fatalf("repeated cancellation changed terminal receipt: %+v", repeated)
	}
	if elapsed > 5*time.Second || cancelPhase.checkpoints != 0 || cancelPhase.fullCommits != 1 || !readPhase.delayedRead {
		t.Fatal("durable cancellation and readback exceeded the original 5s window or bypassed the storage test")
	}
}
