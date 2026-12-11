package tasks

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

type completionTailCountingStore struct {
	taskStorage
	queries int
}

func (s *completionTailCountingStore) Query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	s.queries++
	return s.taskStorage.Query(ctx, query, args...)
}

func (s *completionTailCountingStore) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	s.queries++
	return s.taskStorage.QueryRow(ctx, query, args...)
}

type completionTailEventProbe struct {
	batchErr     error
	durableBatch bool
	batches      [][]eventlog.Entry
	appended     []eventlog.Entry
}

func (p *completionTailEventProbe) Append(_ context.Context, kind string, payload any) (eventlog.Event, error) {
	p.appended = append(p.appended, eventlog.Entry{Type: kind, Payload: payload})
	return eventlog.Event{}, nil
}

func (p *completionTailEventProbe) AppendWith(_ context.Context, entries []eventlog.Entry, _ func(*sql.Tx) error) ([]eventlog.Event, error) {
	p.batches = append(p.batches, append([]eventlog.Entry(nil), entries...))
	if p.batchErr == nil {
		return make([]eventlog.Event, len(entries)), nil
	}
	if p.durableBatch {
		return make([]eventlog.Event, len(entries)), p.batchErr
	}
	return nil, p.batchErr
}

func TestUnitCompletionTailUsesOneDurableOrderedBatch(t *testing.T) {
	unit := taskUnitFixture(t)
	probe := &completionTailEventProbe{}
	unit.events = probe
	task := unitTaskRow("tail", coretask.StatusDone)
	task.ExecutorAgentID, task.Progress, task.UpdatedAt = "agent:test", 100, 42
	steps := []ConvStep{
		{ID: "step-a", TaskID: task.ID, Seq: 1, Status: "done"},
		{ID: "step-b", TaskID: task.ID, Seq: 2, Status: "done"},
	}

	unit.emitTaskCompletionTail(unit.ctx, task, steps)

	if len(probe.batches) != 1 || len(probe.appended) != 0 {
		t.Fatalf("completion tail used batches=%d individual appends=%d", len(probe.batches), len(probe.appended))
	}
	entries := probe.batches[0]
	want := []string{eventlog.TypeTaskStep, eventlog.TypeTaskStep, eventlog.TypeTaskUpdated, eventlog.TypeTaskProgress}
	if len(entries) != len(want) {
		t.Fatalf("completion tail batch = %+v", entries)
	}
	for i := range want {
		if entries[i].Type != want[i] {
			t.Fatalf("completion tail order = %+v", entries)
		}
	}
}

func TestUnitCompletionTailFallsBackOnlyBeforeCommit(t *testing.T) {
	commitFailure := errors.New("event transaction rejected")
	flushFailure := errors.New("checkpoint after commit failed")
	for _, tc := range []struct {
		name         string
		err          error
		durable      bool
		wantAppended int
	}{
		{name: "rollback before commit", err: commitFailure, wantAppended: 4},
		{name: "flush failed after commit", err: flushFailure, durable: true, wantAppended: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			unit := taskUnitFixture(t)
			probe := &completionTailEventProbe{batchErr: tc.err, durableBatch: tc.durable}
			unit.events = probe
			task := unitTaskRow("tail", coretask.StatusDone)
			task.ExecutorAgentID, task.Progress, task.UpdatedAt = "agent:test", 100, 42
			steps := []ConvStep{{ID: "step-a", TaskID: task.ID, Seq: 1, Status: "done"}, {ID: "step-b", TaskID: task.ID, Seq: 2, Status: "done"}}

			unit.emitTaskCompletionTail(unit.ctx, task, steps)

			if got := len(probe.appended); got != tc.wantAppended {
				t.Fatalf("fallback emitted %d individual events, want %d", got, tc.wantAppended)
			}
			if len(probe.batches) != 1 || len(probe.batches[0]) != 4 {
				t.Fatalf("completion batch = %+v", probe.batches)
			}
		})
	}
}

func TestUnitEmptyCompletionDoesNotWakeWorkflowQueues(t *testing.T) {
	unit := taskUnitFixture(t)
	counted := &completionTailCountingStore{taskStorage: unit.store}
	unit.store = counted
	unit.publishTaskCompletionMode(unit.ctx, unitTaskRow("waiting", coretask.StatusRunning), "", true)
	if counted.queries != 0 {
		t.Fatalf("empty/nonterminal completion triggered %d workflow queue reads", counted.queries)
	}
}
