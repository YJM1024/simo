package tasks

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

// The unit fixture substitutes every database result and every event. The
// separate integration suite owns SQLite syntax, migrations and disk effects.
type taskUnitStore struct{ *sql.DB }

func (s taskUnitStore) Query(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return s.QueryContext(ctx, q, args...)
}
func (s taskUnitStore) QueryRow(ctx context.Context, q string, args ...any) *sql.Row {
	return s.QueryRowContext(ctx, q, args...)
}
func (s taskUnitStore) Write(ctx context.Context, write func(*sql.Tx) error) error {
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err = write(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

type unitTaskEvent struct {
	kind    string
	payload map[string]any
}
type unitTaskEvents struct{ items []unitTaskEvent }

func (e *unitTaskEvents) Append(_ context.Context, kind string, payload any) (eventlog.Event, error) {
	data, _ := payload.(map[string]any)
	e.items = append(e.items, unitTaskEvent{kind, data})
	return eventlog.Event{}, nil
}

type unitBatchTaskEvents struct {
	db       *sql.DB
	recorded *unitTaskEvents
	failure  error
}

func (e *unitBatchTaskEvents) Append(ctx context.Context, kind string, payload any) (eventlog.Event, error) {
	return e.recorded.Append(ctx, kind, payload)
}

func (e *unitBatchTaskEvents) AppendWith(ctx context.Context, entries []eventlog.Entry, change func(*sql.Tx) error) ([]eventlog.Event, error) {
	if e.failure != nil {
		return nil, e.failure
	}
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	if change != nil {
		if err := change(tx); err != nil {
			_ = tx.Rollback()
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	for _, entry := range entries {
		data, _ := entry.Payload.(map[string]any)
		e.recorded.items = append(e.recorded.items, unitTaskEvent{entry.Type, data})
	}
	return make([]eventlog.Event, len(entries)), nil
}

func TestUnitBatchedTaskStartEventsKeepDurableOrderAndRecoveryProgress(t *testing.T) {
	u := taskUnitFixture(t)
	u.events = &unitBatchTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded}
	task := unitTaskRow("startup", coretask.StatusRunning)
	task.Progress, task.UpdatedAt = 5, 21
	step := &ConvStep{ID: "first", Seq: 1, Title: "执行", Status: "running", StartedAt: 20}
	u.mock.ExpectBegin()
	u.mock.ExpectCommit()
	if !u.emitTaskStartEvents(u.ctx, task, step) {
		t.Fatal("durable start event batch failed")
	}
	want := []string{eventlog.TypeTaskUpdated, eventlog.TypeTaskProgress, eventlog.TypeTaskStep}
	if len(u.recorded.items) != len(want) {
		t.Fatalf("start event batch = %+v", u.recorded.items)
	}
	for i, kind := range want {
		if u.recorded.items[i].kind != kind {
			t.Fatalf("start event order = %+v", u.recorded.items)
		}
	}
	if u.recorded.items[2].payload["stepId"] != step.ID || u.recorded.items[2].payload["status"] != "running" {
		t.Fatalf("running step event missing from batch: %+v", u.recorded.items[2])
	}
	if progress := u.startProgressEntry(task); progress != nil {
		t.Fatalf("unchanged progress should not be emitted again: %+v", progress)
	}

	u.startupQueued[task.ID] = struct{}{}
	task.Progress++
	u.mock.ExpectBegin()
	u.mock.ExpectCommit()
	if !u.emitTaskStartEvents(u.ctx, task, nil) {
		t.Fatal("recovered start event batch failed")
	}
	if got := u.recorded.items[len(u.recorded.items)-1].kind; got != eventlog.TypeTaskUpdated {
		t.Fatalf("recovered queue emitted stale initial progress: %+v", u.recorded.items)
	}
}

func TestUnitBatchedCompletionReceiptPrecedesTaskUpdate(t *testing.T) {
	u := taskUnitFixture(t)
	u.events = &unitBatchTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded}
	u.mock.ExpectBegin()
	u.mock.ExpectCommit()
	u.mock.ExpectQuery("SELECT id FROM workflows").WithArgs("").WillReturnRows(unitRows("id"))
	task := unitTaskRow("completed", coretask.StatusDone)
	task.EndMessageID, task.UpdatedAt = "end-message", 23
	u.publishTaskCompletion(u.ctx, task, "任务已完成")
	if len(u.recorded.items) != 2 || u.recorded.items[0].kind != eventlog.TypeMessageCreated ||
		u.recorded.items[1].kind != eventlog.TypeTaskUpdated || u.recorded.items[0].payload["id"] != task.EndMessageID {
		t.Fatalf("completion batch lost receipt-before-state order: %+v", u.recorded.items)
	}
}

type taskUnit struct {
	*Module
	mock     sqlmock.Sqlmock
	recorded *unitTaskEvents
	ctx      context.Context
}

func taskUnitFixture(t *testing.T) *taskUnit {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	events := &unitTaskEvents{}
	m := New(nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	m.store = taskUnitStore{db}
	m.events = events
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.StartDelay = time.Hour
	t.Cleanup(func() {
		m.cancel()
		m.wg.Wait()
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
		mock.ExpectClose()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return &taskUnit{m, mock, events, t.Context()}
}

const unitTaskCols = "id session_id title kind status payload phases steps progress summary outcome attempt workflow_id depends_on_json order_index report_message_id end_message_id budget_json created_at updated_at mode batch_id goal inputs_json constraints_json context_json waiting_reason waiting_since started_at finished_at fail_reason deadline_at deadline_reminded_at trigger_count complexity executor_agent_id"

func taskRows(tasks ...coretask.Task) *sqlmock.Rows {
	result := sqlmock.NewRows(strings.Fields(unitTaskCols))
	jsonValue := func(v any) string { raw, _ := json.Marshal(v); return string(raw) }
	for _, t := range tasks {
		result.AddRow(t.ID, t.SessionID, t.Title, t.Kind, t.Status, t.Payload, jsonValue(t.Phases), jsonValue(t.Steps), t.Progress,
			t.Summary, t.Outcome, t.Attempt, t.WorkflowID, jsonValue(t.DependsOn), t.OrderIndex, t.ReportMessageID, t.EndMessageID,
			t.BudgetJSON, t.CreatedAt, t.UpdatedAt, t.Mode, t.BatchID, t.Goal, jsonValue(t.Inputs), jsonValue(t.Constraints), t.ContextJSON,
			t.WaitingReason, t.WaitingSince, t.StartedAt, t.FinishedAt, t.FailReason, t.DeadlineAt, t.DeadlineRemindedAt, t.TriggerCount, t.Complexity, t.ExecutorAgentID)
	}
	return result
}
func unitTaskRow(id, status string) coretask.Task {
	return coretask.Task{ID: id, SessionID: "owner", Title: "任务 " + id, Status: status, Attempt: 1, UpdatedAt: 10}
}
func (u *taskUnit) readTask(task coretask.Task) {
	u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs(task.ID).WillReturnRows(taskRows(task))
}
func unitRows(cols string, rows ...[]driver.Value) *sqlmock.Rows {
	out := sqlmock.NewRows(strings.Fields(cols))
	for _, row := range rows {
		out.AddRow(row...)
	}
	return out
}
func (u *taskUnit) quiet(t *testing.T) {
	t.Helper()
	if len(u.recorded.items) != 0 {
		t.Fatalf("unexpected events: %+v", u.recorded.items)
	}
}

func (u *taskUnit) expectTaskSave(fields map[string]driver.Value) *sqlmock.ExpectedExec {
	columns := strings.Fields(unitTaskCols)
	args := make([]driver.Value, len(columns)-1) // executor ownership is assigned at creation.
	for i, name := range columns[:len(args)] {
		if match, ok := fields[name]; ok {
			args[i] = match
		} else {
			args[i] = sqlmock.AnyArg()
		}
	}
	return u.mock.ExpectExec("INSERT INTO tasks").WithArgs(args...)
}
func (u *taskUnit) expectSteps(taskID string, rows ...[]driver.Value) {
	u.mock.ExpectQuery("SELECT id, task_id, seq, title, status, summary, fail_reason, started_at, finished_at FROM task_steps").
		WithArgs(taskID).WillReturnRows(unitRows("id task seq title status summary reason started finished", rows...))
	u.mock.ExpectQuery("SELECT step_id, COUNT").WithArgs(taskID).WillReturnRows(unitRows("step traces"))
}
