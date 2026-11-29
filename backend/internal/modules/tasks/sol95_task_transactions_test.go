package tasks

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func TestUnitTaskTerminalTransitionPublishesOnlyCommittedStatusesAndCompletionReceipt(t *testing.T) {
	for _, stage := range []string{"missing", "read failed", "save failed", "notice failed", "commit failed", "committed"} {
		t.Run(stage, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("work", coretask.StatusRunning)
			failure := errors.New("task update interrupted")
			u.mock.ExpectBegin()
			switch stage {
			case "missing":
				u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs(task.ID).WillReturnError(sql.ErrNoRows)
			case "read failed":
				u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs(task.ID).WillReturnError(failure)
			default:
				u.readTask(task)
				write := u.expectTaskSave(map[string]driver.Value{"id": task.ID, "status": "done", "summary": "核对完成", "progress": 100})
				if stage == "save failed" {
					write.WillReturnError(failure)
				} else {
					write.WillReturnResult(sqlmock.NewResult(0, 1))
					if stage == "notice failed" {
						u.mock.ExpectQuery("FROM task_artifacts a WHERE task_id").WithArgs(task.ID).WillReturnError(failure)
					} else {
						u.expectTerminalNotice(task, coretask.StatusDone)
					}
				}
			}
			switch stage {
			case "commit failed":
				u.mock.ExpectCommit().WillReturnError(failure)
			case "committed":
				u.mock.ExpectCommit()
				u.mock.ExpectQuery("SELECT id FROM workflows").WithArgs("").WillReturnRows(unitRows("id"))
			default:
				u.mock.ExpectRollback()
			}
			touched := 0
			got, err := u.Transition(u.ctx, task.ID, coretask.StatusDone, func(changing *coretask.Task) {
				touched++
				changing.Summary, changing.Progress = "核对完成", 100
			})
			if stage == "committed" {
				if err != nil || touched != 1 || got.ID != task.ID || got.Status != coretask.StatusDone ||
					got.Summary != "核对完成" || got.Progress != 100 || got.EndMessageID == "" {
					t.Fatalf("committed transition = %+v, touches=%d, err=%v", got, touched, err)
				}
				events := u.recorded.items
				if len(events) != 2 || events[0].kind != eventlog.TypeMessageCreated ||
					events[0].payload["messageId"] != got.EndMessageID || events[0].payload["taskId"] != task.ID {
					t.Fatalf("terminal events = %+v", events)
				}
				return
			}
			if got.ID != "" || (stage == "missing" || stage == "read failed") && touched != 0 {
				t.Fatalf("failed transition leaked state or callback: %+v, touches %d", got, touched)
			}
			if stage == "missing" {
				var apiErr *ConvError
				if !errors.As(err, &apiErr) || apiErr.Code != "task_not_found" || apiErr.Error() != "任务不存在" {
					t.Fatalf("missing task error = %v", err)
				}
			} else if !errors.Is(err, failure) {
				t.Fatalf("transition failure = %v", err)
			}
			u.quiet(t)
		})
	}
}

func TestUnitTaskPublicConfirmationUsesOneAttemptAndKeepsWaitingOnStepFailure(t *testing.T) {
	for _, stage := range []string{"confirmed", "task unavailable", "denial step write", "task write"} {
		t.Run(stage, func(t *testing.T) {
			u := taskUnitFixture(t)
			u.cancel()
			task := unitTaskRow("review", coretask.StatusRunning)
			task.WaitingReason, task.TriggerCount = WaitingConfirmation, 2
			failure := errors.New("confirmation unavailable")
			decision := "confirm"
			if stage == "task unavailable" {
				u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs(task.ID).WillReturnError(failure)
			} else {
				u.readTask(task)
				u.expectSteps(task.ID, []driver.Value{"current", task.ID, 1, "复核", "running", "", "", 10, 0})
				u.mock.ExpectBegin()
				u.mock.ExpectQuery("SELECT waiting_reason, status, attempt").WithArgs(task.ID).
					WillReturnRows(unitRows("wait status attempt", []driver.Value{WaitingConfirmation, task.Status, task.Attempt}))
				switch stage {
				case "confirmed":
					u.expectTaskSave(map[string]driver.Value{"id": task.ID, "status": "running", "waiting_reason": "", "trigger_count": 2}).
						WillReturnResult(sqlmock.NewResult(0, 1))
					u.mock.ExpectCommit()
				case "denial step write":
					decision = "cancel"
					u.mock.ExpectExec("DELETE FROM task_steps").WithArgs(task.ID).WillReturnError(failure)
					u.mock.ExpectRollback()
				case "task write":
					u.expectTaskSave(map[string]driver.Value{"id": task.ID, "status": "running", "waiting_reason": ""}).
						WillReturnError(failure)
					u.mock.ExpectRollback()
				}
			}
			got, step, err := u.ConfirmConv(u.ctx, task.ID, ConfirmationInput{Decision: decision})
			if stage != "confirmed" {
				if got.ID != "" || step != "" || !errors.Is(err, failure) {
					t.Fatalf("failed confirmation = %+v, %s, %v", got, step, err)
				}
				u.quiet(t)
				return
			}
			events := u.recorded.items
			if err != nil || got.ID != task.ID || got.Attempt != task.Attempt || got.WaitingReason != "" ||
				got.TriggerCount != task.TriggerCount || step != "current" || len(events) != 2 ||
				events[0].kind != eventlog.TypeTaskStep || events[1].kind != eventlog.TypeTaskUpdated {
				t.Fatalf("confirmation = %+v, %s, %v, events %+v", got, step, err, events)
			}
		})
	}
}

func TestUnitTaskResumeRejectsWriterReadOrStepUpdateFailures(t *testing.T) {
	for _, stage := range []string{"writer read", "step update"} {
		t.Run(stage, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("work", coretask.StatusRunning)
			task.WaitingReason = WaitingResource
			fault := errors.New("resumption interrupted")
			u.mock.ExpectBegin()
			if stage == "writer read" {
				u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs(task.ID).WillReturnError(fault)
			} else {
				u.readTask(task)
				u.mock.ExpectQuery("SELECT id FROM task_steps WHERE task_id").WithArgs(task.ID).
					WillReturnRows(unitRows("id", []driver.Value{"current"}))
				u.mock.ExpectExec("UPDATE task_steps SET status='running'").WithArgs(sqlmock.AnyArg(), task.ID, "current").
					WillReturnError(fault)
			}
			u.mock.ExpectRollback()
			got, step, err := u.ResumeConv(u.ctx, task.ID, "继续")
			if got.ID != "" || step != "" || !errors.Is(err, fault) || len(u.active) != 0 {
				t.Fatalf("failed resume = %+v, %s, %v, workers = %+v", got, step, err, u.active)
			}
			u.quiet(t)
		})
	}
}

func TestUnitPartialWorkflowDoesNotDropAnAttemptThatAlreadyStarted(t *testing.T) {
	u := taskUnitFixture(t)
	observed := unitTaskRow("candidate", coretask.StatusPending)
	observed.WorkflowID = "flow"
	current := observed
	current.Status = coretask.StatusRunning
	u.mock.ExpectBegin()
	u.readTask(current)
	u.mock.ExpectCommit()
	task, changed, err := u.dropPendingTask(u.ctx, observed, "工作流已部分完成")
	if err != nil || changed || task.ID != current.ID || task.Attempt != current.Attempt || task.Status != coretask.StatusRunning {
		t.Fatalf("concurrently started task = %+v, changed=%v, err=%v", task, changed, err)
	}
	u.quiet(t)
}

func TestUnitTaskGraphRejectsOwnerResultReadFailuresWithoutAPartialGraph(t *testing.T) {
	for _, stage := range []string{"query", "malformed task", "cursor"} {
		t.Run(stage, func(t *testing.T) {
			u := taskUnitFixture(t)
			fault := errors.New("graph input unavailable")
			read := u.mock.ExpectQuery("FROM tasks WHERE session_id").WithArgs("owner")
			switch stage {
			case "query":
				read.WillReturnError(fault)
			case "malformed task":
				read.WillReturnRows(unitRows("invalid_column", []driver.Value{"wrong projection"}))
			case "cursor":
				rows := taskRows(unitTaskRow("first", coretask.StatusDone), unitTaskRow("next", coretask.StatusPending))
				read.WillReturnRows(rows.RowError(1, fault))
			}
			graph, err := u.TaskGraph(u.ctx, "owner", "")
			if err == nil || graph.Nodes != nil || graph.Edges != nil || graph.Layers != nil ||
				(stage != "malformed task" && !errors.Is(err, fault)) {
				t.Fatalf("incomplete graph = %+v, %v", graph, err)
			}
			u.quiet(t)
		})
	}
}

func TestUnitTaskPageDoesNotExposePartialRecordsWhenResultRowsAreMalformed(t *testing.T) {
	for _, stage := range []string{"task row", "cursor", "session aggregate"} {
		t.Run(stage, func(t *testing.T) {
			u := taskUnitFixture(t)
			query := u.mock.ExpectQuery("FROM tasks WHERE session_id.*LIMIT").WithArgs("owner", defaultListLimit+1)
			fault := errors.New("cursor interrupted")
			switch stage {
			case "task row":
				query.WillReturnRows(unitRows("invalid_column", []driver.Value{"broken"}))
			case "cursor":
				query.WillReturnRows(taskRows(unitTaskRow("first", coretask.StatusDone), unitTaskRow("next", coretask.StatusPending)).RowError(1, fault))
			default:
				query.WillReturnRows(taskRows())
				u.mock.ExpectQuery("SELECT status, COUNT").WithArgs("owner").
					WillReturnRows(unitRows("status count", []driver.Value{"done", "broken"}))
			}
			got := sol30HTTP[sol30TaskResponse](t, u.Module, "GET", "/api/sessions/owner/tasks", "", 500)
			if got.OK || got.Code != "internal" || got.Tasks != nil || !strings.Contains(got.Error, "任务操作失败") {
				t.Fatalf("incomplete task page = %+v", got)
			}
			u.quiet(t)
		})
	}
}
