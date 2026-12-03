package chat

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreaction "simo/internal/core/action"
	coreTask "simo/internal/core/task"
)

func TestUnitSol95TaskApprovalDecisionKeepsOwnerAndDispatchBarriers(t *testing.T) {
	for _, tc := range []struct {
		label                         string
		confirm, allow, busy, pending bool
		want                          bool
		outcome, decision, dispatch   string
	}{
		{label: "direct approval already executing", confirm: true, allow: true, busy: true},
		{label: "plain confirmation cannot approve tool request", confirm: true, pending: true},
		{label: "plain confirmation when no tool request is pending", confirm: true, want: true, outcome: "approved", decision: "allow_once", dispatch: "ready"},
		{label: "explicit tool decision authorizes this attempt once", confirm: true, allow: true, want: true, outcome: "approved", decision: "allow_once", dispatch: "ready"},
		{label: "reject without dispatch", want: true, outcome: "denied", decision: "deny", dispatch: "done"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := unitLoop(t)
			ctx := t.Context()
			task := coreTask.Task{ID: "task", SessionID: "owner", Attempt: 4}
			f.sql.ExpectBegin()
			f.sql.ExpectQuery("SELECT EXISTS.*dispatch_state='executing'").WithArgs(task.SessionID, task.ID, task.Attempt).
				WillReturnRows(sqlmock.NewRows([]string{"executing"}).AddRow(tc.busy))
			if tc.confirm && !tc.allow {
				f.sql.ExpectQuery("SELECT EXISTS.*status='pending'").WithArgs(task.SessionID, task.ID, task.Attempt, sqlmock.AnyArg()).
					WillReturnRows(sqlmock.NewRows([]string{"pending"}).AddRow(tc.pending))
			}
			if tc.want {
				f.record("UPDATE approvals SET status=", tc.outcome, tc.decision, tc.dispatch,
					sqlmock.AnyArg(), task.ID, task.SessionID, task.Attempt, sqlmock.AnyArg())
			}
			f.sql.ExpectCommit()
			err := f.m.store.Write(ctx, func(tx *sql.Tx) error {
				released, err := f.m.DecideTaskApproval(ctx, tx, task, tc.confirm, tc.allow)
				if released != tc.want {
					t.Errorf("task wait release=%v, want %v", released, tc.want)
				}
				return err
			})
			if err != nil || len(f.events.entries) != 0 {
				t.Fatalf("decision mutated outside owning transaction: err=%v events=%v", err, f.events.entries)
			}
		})
	}
}

func TestUnitSol95TaskApprovalDecisionRollsBackOnStorageError(t *testing.T) {
	for _, phase := range []string{"executing lookup", "pending lookup", "approval write"} {
		t.Run(phase, func(t *testing.T) {
			f := unitLoop(t)
			ctx := t.Context()
			fault := errors.New("simulated storage outage")
			f.sql.ExpectBegin()
			running := f.sql.ExpectQuery("SELECT EXISTS.*dispatch_state='executing'").WithArgs("owner", "task", 4)
			if phase == "executing lookup" {
				running.WillReturnError(fault)
			} else {
				running.WillReturnRows(sqlmock.NewRows([]string{"executing"}).AddRow(false))
				pending := f.sql.ExpectQuery("SELECT EXISTS.*status='pending'").WithArgs("owner", "task", 4, sqlmock.AnyArg())
				if phase == "pending lookup" {
					pending.WillReturnError(fault)
				} else {
					pending.WillReturnRows(sqlmock.NewRows([]string{"pending"}).AddRow(false))
					f.sql.ExpectExec("UPDATE approvals SET status=").WillReturnError(fault)
				}
			}
			f.sql.ExpectRollback()
			task := coreTask.Task{ID: "task", SessionID: "owner", Attempt: 4}
			err := f.m.store.Write(ctx, func(tx *sql.Tx) error {
				released, err := f.m.DecideTaskApproval(ctx, tx, task, true, false)
				if released {
					t.Error("failure released waiting task")
				}
				return err
			})
			if !errors.Is(err, fault) {
				t.Fatalf("wrong failure detail %v", err)
			}
		})
	}
}

func TestUnitSol95ReadyTaskApprovalSurfacesValidationAndCompletionFailure(t *testing.T) {
	const stored = `{"id":"target"}`
	tool := coreaction.ToolName("session.get")
	for _, tc := range []struct {
		label, raw, wantError string
		changed, commit       bool
	}{
		{"review scope hardened before resume", stored, "", true, true},
		{"stored arguments malformed", "{", "unexpected end", true, true},
		{"failed to claim", stored, "claim offline", false, false},
		{"claimed action cannot update result", stored, "结果未保存", true, true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := unitLoop(t)
			request := coreTask.Task{ID: "task", SessionID: "owner", Attempt: 2}
			f.m.perms.set("owner", permissionSettings{Sandbox: sandboxReadOnly, Approval: approvalNever})
			expectApprovalDispatch(f, request, approvalDispatchRows().
				AddRow("receipt", tool, tc.raw, sandboxWorkspaceWrite, "approved", "", "ready", "task_confirmation"))
			f.sql.ExpectBegin()
			claim := f.sql.ExpectExec("UPDATE approvals SET dispatch_state='executing'").WithArgs("receipt")
			if !tc.changed {
				claim.WillReturnError(errors.New("claim offline"))
			} else {
				claim.WillReturnResult(sqlmock.NewResult(0, 1))
			}
			if tc.commit {
				f.sql.ExpectCommit()
			} else {
				f.sql.ExpectRollback()
			}
			if tc.label == "claimed action cannot update result" {
				f.sql.ExpectBegin()
				f.sql.ExpectExec("UPDATE approvals SET result=").WithArgs(sqlmock.AnyArg(), "receipt").
					WillReturnError(errors.New("结果未保存"))
				f.sql.ExpectRollback()
			} else if tc.wantError == "" {
				f.write("UPDATE approvals SET result=", "Error: 当前权限已变更，请重新申请 (code=denied)", "receipt")
			}
			result, err := f.m.resumeTaskTools(t.Context(), request, func(string, string) {
				t.Fatal("refused or uncommitted attempt traced successful application")
			})
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || result != nil {
					t.Fatalf("failed attempt emitted receipt: %v (%v)", result, err)
				}
			} else if err != nil || len(result) != 2 || result[1].ToolCallID != "receipt" ||
				!strings.Contains(result[1].Content, "code=denied") {
				t.Fatalf("policy change failed to block approved operation: %v (%v)", result, err)
			}
		})
	}
}

func TestUnitSol95ApprovalMigrationRollsBackFaultsInAuthoredGrantCleanup(t *testing.T) {
	for _, phase := range []string{"DDL", "query", "scan", "iterate", "revoke automatic"} {
		t.Run(phase, func(t *testing.T) {
			f := unitLoop(t)
			fault := errors.New("migration operation failed")
			f.sql.ExpectBegin()
			for i, pattern := range []string{"ADD COLUMN task_id", "ADD COLUMN task_attempt", "ADD COLUMN dispatch_state",
				"CREATE UNIQUE INDEX idx_approvals_pending_task", "CREATE INDEX idx_approvals_task"} {
				if phase == "DDL" && i == 2 {
					f.sql.ExpectExec(pattern).WillReturnError(fault)
					break
				}
				f.record(pattern)
			}
			if phase != "DDL" {
				query := f.sql.ExpectQuery("SELECT session_id,tool,args,decided_by FROM approvals")
				rows := sqlmock.NewRows([]string{"session_id", "tool", "args", "decided_by"})
				switch phase {
				case "query":
					query.WillReturnError(fault)
				case "scan":
					query.WillReturnRows(rows.AddRow(nil, "write", "{}", "task_confirmation"))
				case "iterate":
					query.WillReturnRows(rows.AddRow("s", "write", "{}", "task_confirmation").RowError(0, fault))
				case "revoke automatic":
					query.WillReturnRows(rows.AddRow("s", "write_file", `{"file_path":"workspace/private.md"}`, "task_confirmation"))
					f.sql.ExpectExec("DELETE FROM approval_grants").WithArgs("s", "write", "path:private.md").WillReturnError(fault)
				}
			}
			f.sql.ExpectRollback()
			err := f.m.store.Write(t.Context(), func(tx *sql.Tx) error { return migrateTaskApprovals(t.Context(), tx) })
			if err == nil || (phase != "scan" && !errors.Is(err, fault)) || (phase == "scan" && !strings.Contains(err.Error(), "converting NULL")) {
				t.Fatalf("grant cleanup failure %s = %v", phase, err)
			}
		})
	}
}

func TestUnitSol95TaskCheckpointCorruptionAndScopeValidation(t *testing.T) {
	f := unitLoop(t)
	task := coreTask.Task{ID: "task", SessionID: "owned", Attempt: 2}
	checkpointQuery(f, task).WillReturnRows(sqlmock.NewRows([]string{"state_json"}).AddRow("{broken"))
	if _, err := f.m.loadExecutionCheckpoint(t.Context(), task); err == nil {
		t.Fatal("corrupt checkpoint treated as fresh task")
	}
	state := taskExecutionCheckpoint{NextStep: 4}
	f.sql.ExpectBegin()
	f.sql.ExpectExec("INSERT INTO runtime_checkpoints").
		WithArgs("run-task-2", "task", 2, sqlmock.AnyArg(), sol30JSON(t, state), sqlmock.AnyArg(), "task", "owned", 2).
		WillReturnError(fmt.Errorf("cannot write checkpoint"))
	f.sql.ExpectRollback()
	if err := f.m.saveExecutionCheckpoint(t.Context(), task, state); err == nil || !strings.Contains(err.Error(), "cannot write checkpoint") {
		t.Fatalf("unsaved checkpoint was acknowledged: %v", err)
	}
	noStore := &Module{}
	if got, err := noStore.loadExecutionCheckpoint(t.Context(), task); err != nil || !reflect.DeepEqual(got, taskExecutionCheckpoint{}) {
		t.Fatalf("optional checkpoint store result = %+v (%v)", got, err)
	}
	if got, err := noStore.resumeTaskTools(t.Context(), task, nil); err != nil || len(got) != 0 {
		t.Fatalf("optional approval store result = %v (%v)", got, err)
	}
}
