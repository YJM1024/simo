package tasks

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func TestUnitToolConfirmationQueuesOnlyTheOwningAttemptAndCommitsItsApprovalOnce(t *testing.T) {
	type scenario struct {
		name, actualSession, currentStatus, currentWait string
		actualAttempt                                   int
		commitError                                     error
	}
	refused := errors.New("approval write refused")
	for _, row := range []scenario{
		{"stale session", "other", "running", WaitingConfirmation, 1, nil},
		{"old attempt", "main", "running", WaitingConfirmation, 2, nil},
		{"already finished", "main", "done", "", 1, nil},
		{"wait cleared during decision", "main", "running", "", 1, nil},
		{"approval recording failure", "main", "running", WaitingConfirmation, 1, refused},
		{"confirmed", "main", "running", WaitingConfirmation, 1, nil},
	} {
		t.Run(row.name, func(t *testing.T) {
			u := taskUnitFixture(t)
			u.cancel()
			task := unitTaskRow("approved-task", coretask.StatusRunning)
			task.SessionID, task.Attempt, task.WaitingReason = row.actualSession, row.actualAttempt, WaitingConfirmation
			if row.name == "already finished" {
				task.Status, task.WaitingReason = row.currentStatus, row.currentWait
			}
			u.readTask(task)
			eligible := task.SessionID == "main" && task.Attempt == 1 && task.Status == "running" && task.WaitingReason == WaitingConfirmation
			if eligible {
				u.expectSteps(task.ID, []driver.Value{"active-step", task.ID, 1, "核查", "running", "", "", 10, 0})
				u.mock.ExpectBegin()
				u.mock.ExpectQuery("SELECT waiting_reason, status, attempt FROM tasks WHERE id=.+ AND session_id=.+").
					WithArgs(task.ID, "main").
					WillReturnRows(unitRows("wait status attempt", []driver.Value{row.currentWait, row.currentStatus, task.Attempt}))
				if row.name == "confirmed" {
					u.expectTaskSave(map[string]driver.Value{"id": task.ID, "status": "queued", "waiting_reason": "", "attempt": 1}).
						WillReturnResult(sqlmock.NewResult(0, 1))
					u.mock.ExpectCommit()
				} else {
					u.mock.ExpectRollback()
				}
			}
			calls := 0
			err := u.ResolveToolConfirmation(u.ctx, coretask.ToolConfirmation{
				TaskID: task.ID, SessionID: "main", Attempt: 1, Approved: true,
				Record: func(tx *sql.Tx) error {
					if tx == nil {
						t.Fatal("approval decision had no writer transaction")
					}
					calls++
					return row.commitError
				},
			})
			want := coretask.ErrToolConfirmationChanged
			if row.name == "confirmed" {
				want = nil
			} else if row.commitError != nil {
				want = row.commitError
			}
			expectedCalls := 0
			if row.name == "confirmed" || row.commitError != nil {
				expectedCalls = 1
			}
			if !errors.Is(err, want) || calls != expectedCalls {
				t.Fatalf("same-attempt decision returned error %v and recorded %d decisions", err, calls)
			}
			if row.name == "confirmed" {
				if e := u.recorded.items; len(e) != 2 || e[1].kind != eventlog.TypeTaskUpdated ||
					e[1].payload["status"] != coretask.StatusQueued || e[1].payload["attempt"] != 1 {
					t.Fatalf("committed decision did not publish the queued original attempt: %+v", e)
				}
			} else if len(u.recorded.items) != 0 {
				t.Fatalf("refused decision still published a state change: %+v", u.recorded.items)
			}
		})
	}
}

func TestUnitToolConfirmationDoesNotResumeAManuallyPausedWorkflow(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("approved-task", coretask.StatusQueued)
	task.WorkflowID = "review-workflow"
	u.mock.ExpectBegin()
	u.mock.ExpectQuery("SELECT waiting_reason, status, attempt FROM tasks WHERE id=. AND session_id=.").
		WithArgs(task.ID, task.SessionID).
		WillReturnRows(unitRows("wait status attempt", []driver.Value{WaitingConfirmation, "running", task.Attempt}))
	u.expectTaskSave(map[string]driver.Value{"id": task.ID, "status": "queued", "waiting_reason": ""}).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectExec("UPDATE workflows SET status='running'.*WHERE id=. AND status='paused' AND summary=. AND NOT EXISTS").
		WithArgs(task.UpdatedAt, task.WorkflowID, workflowToolConfirmationSummary, task.WorkflowID).
		WillReturnResult(sqlmock.NewResult(0, 0))
	u.mock.ExpectCommit()
	resolution := &coretask.ToolConfirmation{TaskID: task.ID, SessionID: task.SessionID, Attempt: task.Attempt,
		Approved: true, Record: func(*sql.Tx) error { return nil }}
	if err := u.commitTaskConfirmation(u.ctx, &task, nil, true, true, resolution); err != nil {
		t.Fatal(err)
	}
	u.quiet(t)
}

func TestUnitToolConfirmationPauseIgnoresAnApprovalResolvedBeforeTheWorkflowUpdate(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("approved-task", coretask.StatusRunning)
	task.WorkflowID = "review-workflow"
	u.mock.ExpectBegin()
	u.mock.ExpectExec("UPDATE workflows SET status = .*.AND status='running' AND EXISTS").
		WithArgs(workflowPaused, workflowToolConfirmationSummary, sqlmock.AnyArg(), task.WorkflowID, task.ID, task.Attempt).
		WillReturnResult(sqlmock.NewResult(0, 0))
	u.mock.ExpectRollback()
	u.pauseWorkflowForToolConfirmation(u.ctx, task)
	u.quiet(t)
}
