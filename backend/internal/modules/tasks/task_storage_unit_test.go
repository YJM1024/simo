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
