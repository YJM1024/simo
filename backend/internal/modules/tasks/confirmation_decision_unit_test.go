package tasks

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"strings"
	"testing"
)

type taskApprovalProbe struct {
	noTaskExecution
	allowed        bool
	fail           error
	called         int
	task           coretask.Task
	confirm, local bool
}

func (p *taskApprovalProbe) DecideTaskApproval(_ context.Context, _ *sql.Tx, task coretask.Task, confirm, local bool) (bool, error) {
	p.called++
	p.task = task
	p.confirm = confirm
	p.local = local
	return p.allowed, p.fail
}
func TestUnitConfirmUsesOneTaskAttemptAndNeverEmitsFailedDecisions(t *testing.T) {
	cases := []string{"approve local", "approve remote without tool", "remote tool refused", "approval already decided", "tool write failed", "stale attempt", "stale wait", "cannot read steps", "not waiting", "too long", "unsupported", "missing", "deny active step", "deny first pending"}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("expense", "running")
			task.Attempt = 3
			task.WaitingReason = WaitingConfirmation
			task.TriggerCount = 2
			p := &taskApprovalProbe{allowed: true}
			u.SetExecutor(p)
			input := ConfirmationInput{Decision: "confirm"}
			local := true
			if strings.HasPrefix(name, "deny") {
				input.Decision = "cancel"
			}
			fail := errors.New("unavailable")
			switch name {
			case "too long":
				input.Note = strings.Repeat("超", 501)
			case "unsupported":
				input.Decision = "stop"
			case "remote tool refused":
				local = false
				p.allowed = false
			case "approve remote without tool":
				local = false
			case "approval already decided":
				p.allowed = false
			case "tool write failed":
				p.fail = fail
			case "not waiting":
				task.WaitingReason = WaitingResource
			}
			if name != "too long" && name != "unsupported" {
				if name == "missing" {
					u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs(task.ID).WillReturnRows(taskRows())
				} else {
					u.readTask(task)
				}
				if name != "missing" && name != "not waiting" {
					if name == "cannot read steps" {
						u.mock.ExpectQuery("FROM task_steps").WithArgs(task.ID).WillReturnError(fail)
					} else {
						state := "running"
						if name == "deny first pending" {
							state = "pending"
						}
						u.expectSteps(task.ID, []driver.Value{"complete", task.ID, 1, "已核对", "done", "", "", 10, 20}, []driver.Value{"current", task.ID, 2, "批准付款", state, "", "", 30, 0})
						u.mock.ExpectBegin()
						wait, attempt := WaitingConfirmation, 3
						if name == "stale attempt" {
							attempt++
						}
						if name == "stale wait" {
							wait = WaitingResource
						}
						u.mock.ExpectQuery("SELECT waiting_reason, status, attempt").WithArgs(task.ID).WillReturnRows(unitRows("wait state attempt", []driver.Value{wait, "running", attempt}))
						if !p.allowed || p.fail != nil || name == "stale attempt" || name == "stale wait" {
							u.mock.ExpectRollback()
						} else {
							status, outcome := "running", ""
							if input.Decision == "cancel" {
								status, outcome = "failed", "cancelled_by_user"
								u.mock.ExpectExec("DELETE FROM task_steps").WithArgs(task.ID).WillReturnResult(sqlmock.NewResult(0, 2))
								u.mock.ExpectExec("INSERT INTO task_steps").WithArgs("complete", task.ID, 1, "已核对", "done", "", "", 10, 20).WillReturnResult(sqlmock.NewResult(0, 1))
								u.mock.ExpectExec("INSERT INTO task_steps").WithArgs("current", task.ID, 2, "批准付款", "failed", "", "用户取消", 30, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
							}
							u.expectTaskSave(map[string]driver.Value{"id": task.ID, "session_id": task.SessionID, "attempt": 3, "status": status, "outcome": outcome, "waiting_reason": "", "trigger_count": 2}).WillReturnResult(sqlmock.NewResult(0, 1))
							if input.Decision == "cancel" {
								u.mock.ExpectQuery("FROM task_artifacts").WithArgs(task.ID).WillReturnRows(unitRows("id task name mime size created"))
								u.mock.ExpectExec("UPDATE tasks SET end_message_id").WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, 3, "failed").WillReturnResult(sqlmock.NewResult(0, 1))
								u.mock.ExpectExec("INSERT INTO messages").WithArgs(sqlmock.AnyArg(), task.SessionID, sqlmock.AnyArg(), sqlmock.AnyArg(), task.ID, "", sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
							}
							u.mock.ExpectCommit()
							if input.Decision == "cancel" {
								u.mock.ExpectQuery("SELECT id FROM workflows").WithArgs("").WillReturnRows(unitRows("id"))
								u.mock.ExpectBegin()
								u.mock.ExpectQuery("SELECT steps FROM tasks").WithArgs(task.ID).WillReturnRows(unitRows("steps", []driver.Value{`[{"id":"complete","phaseId":"audit"},{"id":"current","phaseId":"finance"}]`}))
								u.mock.ExpectQuery("SELECT id,title,status FROM task_steps").WithArgs(task.ID).WillReturnRows(unitRows("id title status", []driver.Value{"complete", "已核对", "done"}, []driver.Value{"current", "批准付款", "failed"}))
								u.mock.ExpectExec("UPDATE tasks SET steps").WithArgs(sqlmock.AnyArg(), task.ID).WillReturnResult(sqlmock.NewResult(0, 1))
								u.mock.ExpectCommit()
							}
						}
					}
				}
			}
			got, step, err := u.confirmConv(u.ctx, task.ID, input, local)
			switch name {
			case "approve local", "approve remote without tool", "deny active step", "deny first pending":
				if err != nil || got.Attempt != task.Attempt || got.ID != task.ID || got.TriggerCount != 2 || got.WaitingReason != "" || step != "current" || p.called != 1 || p.task.ID != task.ID || p.task.SessionID != task.SessionID || p.task.Attempt != 3 || p.confirm != (input.Decision == "confirm") || p.local != local {
					t.Fatal(got, step, err, p)
				}
				if input.Decision == "confirm" {
					if got.Status != "running" || len(u.recorded.items) != 2 || u.recorded.items[0].kind != eventlog.TypeTaskStep {
						t.Fatal(got, u.recorded.items)
					}
				} else if got.Status != "failed" || got.Outcome != "cancelled_by_user" || got.EndMessageID == "" || got.FailReason != "用户取消" {
					t.Fatal(got)
				}
			default:
				if err == nil || step != "" || got.ID != "" {
					t.Fatal(got, step, err)
				}
				if name == "cannot read steps" || name == "tool write failed" {
					if !errors.Is(err, fail) {
						t.Fatal(err)
					}
				} else {
					code := "task_state_conflict"
					switch name {
					case "remote tool refused":
						code = "local_approval_required"
					case "too long", "unsupported":
						code = "invalid_argument"
					case "missing":
						code = "task_not_found"
					}
					var ce *ConvError
					if !errors.As(err, &ce) || ce.Code != code {
						t.Fatal(err)
					}
				}
				u.quiet(t)
			}
		})
	}
}
