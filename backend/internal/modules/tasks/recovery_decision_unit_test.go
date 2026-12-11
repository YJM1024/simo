package tasks

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"testing"
	"testing/synctest"
	"time"
)

type noTaskExecution struct{}

func (noTaskExecution) ExecuteTask(context.Context, coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
	return coretask.ExecutionResult{}, errors.New("unexpected execution")
}

type approvalRecoveryExecution struct {
	noTaskExecution
	err error
}

func (e approvalRecoveryExecution) CanResumeToolConfirmation(context.Context, coretask.Task) (bool, error) {
	return e.err == nil, e.err
}

func TestUnitRecoveryRestoresOnlySafeAttemptsAndRecordsOnlyCommittedDecisions(t *testing.T) {
	for _, scenario := range []string{"resumable mock", "resumable approval", "approval checkpoint unreadable", "existing queued", "budget wait", "confirmation wait", "unknown tool effect", "tool history unreadable", "real interrupted", "missing checkpoint", "checkpoint unreadable", "blocked write failure", "interruption write failure"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			old := unitTaskRow("audit", "running")
			old.Attempt = 4
			old.Progress = 32
			old.Steps = []coretask.Step{{ID: "past", Title: "读取", Status: "done"}, {ID: "now", Title: "检查", Status: "running"}}
			old.Phases = []coretask.Phase{{ID: "read", Status: "done"}, {ID: "check", Status: "running"}}
			switch scenario {
			case "existing queued":
				old.Status = "queued"
			case "budget wait":
				old.WaitingReason = WaitingResource
			case "confirmation wait":
				old.WaitingReason = WaitingConfirmation
			case "real interrupted":
				u.SetExecutor(noTaskExecution{})
			case "resumable approval":
				u.SetExecutor(approvalRecoveryExecution{})
			case "approval checkpoint unreadable":
				u.SetExecutor(approvalRecoveryExecution{err: errors.New("checkpoint unreadable")})
			}
			u.mock.ExpectQuery("FROM tasks WHERE status IN").WillReturnRows(taskRows(old))
			if old.Status == "queued" || old.WaitingReason != "" {
				u.recoverInterrupted()
				u.quiet(t)
				return
			}
			failure := errors.New("unavailable")
			unknown := scenario == "unknown tool effect" || scenario == "tool history unreadable" || scenario == "blocked write failure"
			lookup := u.mock.ExpectQuery("FROM tool_effects WHERE task_id = . AND attempt=").WithArgs(old.ID, 4)
			if scenario == "tool history unreadable" {
				lookup.WillReturnError(failure)
			} else {
				lookup.WillReturnRows(unitRows("count", []driver.Value{btoi(unknown)}))
			}
			if !unknown && u.executor == nil {
				ck := u.mock.ExpectQuery("FROM runtime_checkpoints WHERE scope = 'task' AND ref_id = . AND attempt=").WithArgs(old.ID, 4)
				if scenario == "checkpoint unreadable" {
					ck.WillReturnError(failure)
				} else {
					ck.WillReturnRows(unitRows("count", []driver.Value{btoi(scenario == "resumable mock")}))
				}
			}
			state, outcome, decision := "interrupted", "interrupted", "marked_interrupted"
			if unknown {
				state, outcome, decision = "blocked", "waiting_person", "marked_blocked"
			} else if scenario == "resumable mock" || scenario == "resumable approval" {
				state, outcome, decision = "queued", "", "recovered"
			}
			u.mock.ExpectBegin()
			if state == "interrupted" {
				u.mock.ExpectExec("UPDATE task_steps SET status='pending'.*WHERE task_id=. AND status='running'").WithArgs(old.ID).WillReturnResult(sqlmock.NewResult(0, 1))
			}
			fields := map[string]driver.Value{"id": old.ID, "session_id": old.SessionID, "status": state, "attempt": 4, "outcome": outcome, "progress": 32}
			if state == "interrupted" {
				want := old.Steps
				want[1].Status = "pending"
				raw, err := json.Marshal(want)
				if err != nil {
					t.Fatal(err)
				}
				fields["steps"] = string(raw)
			}
			save := u.expectTaskSave(fields)
			if scenario == "blocked write failure" || scenario == "interruption write failure" {
				save.WillReturnError(failure)
				u.mock.ExpectRollback()
				u.recoverInterrupted()
				u.quiet(t)
				return
			}
			save.WillReturnResult(sqlmock.NewResult(0, 1))
			u.mock.ExpectCommit()
			any := sqlmock.AnyArg()
			if state == "queued" {
				u.mock.ExpectBegin()
				u.mock.ExpectExec("INSERT OR IGNORE INTO runtime_checkpoints").WithArgs(any, old.ID, 4, any, any, "recovery", any).WillReturnResult(sqlmock.NewResult(0, 1))
				u.mock.ExpectCommit()
			}
			u.mock.ExpectBegin()
			u.mock.ExpectExec("INSERT INTO recovery_actions").WithArgs(any, any, "task", old.ID, decision, any).WillReturnResult(sqlmock.NewResult(0, 1))
			u.mock.ExpectCommit()
			u.recoverInterrupted()
			e := u.recorded.items
			if len(e) != 2 || e[0].kind != eventlog.TypeTaskUpdated || e[0].payload["status"] != state || e[0].payload["attempt"] != 4 || e[1].kind != eventlog.TypeTaskProgress || e[1].payload["progress"] != 32 {
				t.Fatal(e)
			}
		})
	}
}

func TestUnitRecoveryPrefersUncertainWorkAndPublishesNoUncommittedPause(t *testing.T) {
	for _, name := range []string{"uncertain effect and queued sibling", "recovery write aborted", "fresh queued work paused during delay"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				u := taskUnitFixture(t)
				flow := "flow"
				block := unitTaskRow("unsettled", "blocked")
				queued := unitTaskRow("queued", "queued")
				block.WorkflowID, queued.WorkflowID = flow, flow
				u.mock.ExpectQuery("SELECT id FROM workflows WHERE status = 'running'").WillReturnRows(unitRows("id", []driver.Value{flow}))
				items := []coretask.Task{queued, block}
				if name == "fresh queued work paused during delay" {
					items = items[:1]
				}
				u.mock.ExpectQuery("FROM tasks WHERE workflow_id").WithArgs(flow).WillReturnRows(taskRows(items...))
				for _, task := range items {
					u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(task.ID).WillReturnRows(unitRows("id task name mime size created kind scope path"))
				}
				any := sqlmock.AnyArg()
				if name == "fresh queued work paused during delay" {
					u.mock.ExpectBegin()
					u.mock.ExpectExec("INSERT INTO recovery_actions").WithArgs(any, any, "workflow", flow, "resumed", any).WillReturnResult(sqlmock.NewResult(0, 1))
					u.mock.ExpectCommit()
					u.workflowRead(flow, "running", queued)
					u.workflowRead(flow, "paused", queued)
					u.recoverWorkflows()
					synctest.Wait()
					time.Sleep(time.Second)
					synctest.Wait()
					if len(u.active) != 0 || len(u.recorded.items) != 1 || u.recorded.items[0].kind != eventlog.TypeTaskReport {
						t.Fatal(u.active, u.recorded.items)
					}
					return
				}
				u.mock.ExpectBegin()
				write := u.mock.ExpectExec("UPDATE workflows SET status").WithArgs("paused", "存在结果未知的副作用，已暂停等待人工确认", any, flow)
				if name == "recovery write aborted" {
					write.WillReturnError(errors.New("busy"))
					u.mock.ExpectRollback()
					u.recoverWorkflows()
					u.quiet(t)
					return
				}
				write.WillReturnResult(sqlmock.NewResult(0, 1))
				u.mock.ExpectQuery("UPDATE tasks SET status='pending'.*RETURNING id, *attempt").WithArgs(any, flow).WillReturnRows(unitRows("id attempt", []driver.Value{queued.ID, queued.Attempt}))
				u.mock.ExpectCommit()
				u.workflowRead(flow, "paused", items...)
				u.mock.ExpectBegin()
				u.mock.ExpectExec("INSERT INTO workflow_events").WithArgs(flow, eventlog.TypeWorkflowUpdated, any, any).WillReturnResult(sqlmock.NewResult(0, 1))
				u.mock.ExpectCommit()
				u.workflowRead(flow, "paused", items...)
				u.mock.ExpectBegin()
				u.mock.ExpectExec("INSERT INTO recovery_actions").WithArgs(any, any, "workflow", flow, "marked_blocked", any).WillReturnResult(sqlmock.NewResult(0, 1))
				u.mock.ExpectCommit()
				u.recoverWorkflows()
				time.Sleep(time.Second)
				synctest.Wait()
				events := u.recorded.items
				if len(u.active) != 0 || len(events) != 2 || events[1].kind != eventlog.TypeTaskReport || events[1].payload["status"] != "paused" {
					t.Fatal(u.active, events)
				}
			})
		})
	}
}
