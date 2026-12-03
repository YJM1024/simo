package chat

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

type unitTaskConfirmationPort struct {
	coretask.Service
	resolve func(context.Context, coretask.ToolConfirmation) error
}

func (p unitTaskConfirmationPort) ResolveToolConfirmation(ctx context.Context, decision coretask.ToolConfirmation) error {
	return p.resolve(ctx, decision)
}

func TestUnitP9TaskApprovalPersistsAnAttemptScopedQueueReceiptWithoutExecuting(t *testing.T) {
	f := unitLoop(t)
	f.m.sandbox = unitToolModule(t).sandbox
	f.sql.ExpectQuery("FROM approvals WHERE id =").WithArgs("appr-unit").
		WillReturnRows(sol30ApprovalRows("write", `{"file_path":"decision-note.txt","content":"fixture"}`, "owner", "task-1", 3))
	f.sql.ExpectBegin()
	f.sql.ExpectExec("UPDATE approvals SET status=.*AND task_id=.+ AND session_id=.+ AND task_attempt=.+").
		WithArgs("approved", "", "allow_once", sqlmock.AnyArg(), "user", "ready", "appr-unit", sqlmock.AnyArg(), "task-1", "owner", 3).
		WillReturnResult(sqlmock.NewResult(0, 1))
	f.sql.ExpectCommit()
	handoffs := 0
	f.m.taskSvc = unitTaskConfirmationPort{resolve: func(ctx context.Context, decision coretask.ToolConfirmation) error {
		handoffs++
		if decision.TaskID != "task-1" || decision.SessionID != "owner" || decision.Attempt != 3 {
			t.Fatalf("approval received an inappropriate task owner or decision: %+v", decision)
		}
		return f.m.store.Write(ctx, decision.Record)
	}}
	result, err := f.m.resolveApproval(t.Context(), "appr-unit", "allow_once", "user", "owner")
	if err != nil || result.Status != "approved" || result.Result != "" || handoffs != 1 {
		t.Fatalf("bound decision was not handed to the task writer exactly once: %+v (%v), handoffs=%d", result, err, handoffs)
	}
	if got := f.events.kinds(); len(got) != 1 || got[0] != eventlog.TypeApprovalResolved {
		t.Fatalf("request published a tool completion before the task consumed its receipt: %v", got)
	}
}

func TestUnitP9TaskApprovalConflictsWhenTheOwningAttemptChanges(t *testing.T) {
	f := unitLoop(t)
	f.m.sandbox = unitToolModule(t).sandbox
	f.sql.ExpectQuery("FROM approvals WHERE id =").WithArgs("appr-unit").
		WillReturnRows(sol30ApprovalRows("write", `{"file_path":"decision-note.txt"}`, "owner", "task-1", 3))
	f.m.taskSvc = unitTaskConfirmationPort{resolve: func(context.Context, coretask.ToolConfirmation) error {
		return coretask.ErrToolConfirmationChanged
	}}
	approval, err := f.m.resolveApproval(t.Context(), "appr-unit", "allow_once", "user", "owner")
	var conflict *actionError
	if approval.ID != "" || !errors.As(err, &conflict) || conflict.Status != 409 || conflict.Code != "APPROVAL_NOT_PENDING" {
		t.Fatalf("superseded attempt returned an active approval: %+v (%v)", approval, err)
	}
	if len(f.events.kinds()) != 0 {
		t.Fatal("superseded task emitted approval events")
	}
}

func TestUnitP9TaskApprovalDenialCanOnlyRecordAgainstTheWaitingAttempt(t *testing.T) {
	for _, failure := range []error{nil, sql.ErrConnDone} {
		f := unitLoop(t)
		f.sql.ExpectQuery("FROM approvals WHERE id =").WithArgs("appr-unit").
			WillReturnRows(sol30ApprovalRows("write", `{}`, "owner", "task-1", 3))
		f.sql.ExpectBegin()
		waiting := f.sql.ExpectQuery("SELECT EXISTS.*FROM tasks.*attempt=.+status='running' AND waiting_reason='confirmation'").
			WithArgs("task-1", "owner", 3)
		if failure == nil {
			waiting.WillReturnRows(sqlmock.NewRows([]string{"current"}).AddRow(false))
		} else {
			waiting.WillReturnError(failure)
		}
		f.sql.ExpectRollback()
		result, err := f.m.resolveApproval(t.Context(), "appr-unit", "deny", "user", "owner")
		var conflict *actionError
		if failure == nil {
			if !errors.As(err, &conflict) || conflict.Status != 409 {
				t.Fatalf("denial for a stale attempt returned %v", err)
			}
		} else if !errors.Is(err, failure) {
			t.Fatalf("unavailable approval owner returned %v", err)
		}
		if result.ID != "" || len(f.events.kinds()) != 0 {
			t.Fatalf("denial recorded a receipt without a verified waiting task: %+v", result)
		}
	}
}

func TestUnitP9TaskApprovalRecoveryRequiresACheckpointAndAnUnambiguousDispatch(t *testing.T) {
	for _, row := range []struct {
		name    string
		ready   bool
		readErr error
	}{
		{"stable receipt", true, nil},
		{"missing or indeterminate approval", false, nil},
		{"unavailable state", false, sql.ErrConnDone},
	} {
		t.Run(row.name, func(t *testing.T) {
			f := unitLoop(t)
			query := f.sql.ExpectQuery("SELECT EXISTS.*FROM approvals.*AND NOT EXISTS.*FROM approvals.*AND EXISTS.*FROM runtime_checkpoints").
				WithArgs("task-1", "owner", 3, "task-1", "owner", 3, "task-1", 3)
			if row.readErr != nil {
				query.WillReturnError(row.readErr)
			} else {
				query.WillReturnRows(sqlmock.NewRows([]string{"resumable"}).AddRow(row.ready))
			}
			ready, err := f.m.CanResumeToolConfirmation(t.Context(), coretask.Task{ID: "task-1", SessionID: "owner", Attempt: 3})
			if ready != row.ready || !errors.Is(err, row.readErr) {
				t.Fatalf("approval recovery returned %t (%v)", ready, err)
			}
		})
	}
}
