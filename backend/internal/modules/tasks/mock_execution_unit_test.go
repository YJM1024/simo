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

type usedBudget int

func (n usedBudget) Match(v driver.Value) bool {
	raw, ok := v.(string)
	if !ok {
		return false
	}
	var b struct {
		Used int `json:"usedSteps"`
	}
	return json.Unmarshal([]byte(raw), &b) == nil && b.Used == int(n)
}
func (u *taskUnit) expectProgressStep(task coretask.Task, seq int, state string, progress, used int, stale bool) {
	u.mock.ExpectBegin()
	if stale {
		u.expectScope(task, "cancelled", task.Attempt, "")
		u.mock.ExpectCommit()
		return
	}
	u.expectScope(task, "running", task.Attempt, "")
	a := sqlmock.AnyArg()
	u.mock.ExpectExec("UPDATE task_steps SET status=.*WHERE task_id=. AND seq=. AND status<>").WithArgs(state, state, a, state, a, task.ID, seq, state).WillReturnResult(sqlmock.NewResult(0, 1))
	u.expectTaskSave(map[string]driver.Value{"id": task.ID, "attempt": task.Attempt, "status": "running", "waiting_reason": "", "progress": progress, "budget_json": usedBudget(used)}).WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectCommit()
}
func TestUnitMockExecutorStopsAtBudgetBoundaryAndPersistsOnlyCurrentStep(t *testing.T) {
	for _, name := range []string{"exact allowance", "resume with completed step", "already at limit", "next step needs quota", "cancelled while writing", "provider error", "stale attempt", "blocked before dispatch"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				u := taskUnitFixture(t)
				u.StartDelay = time.Second
				u.RunDelay = 2 * time.Second
				task := unitTaskRow("budget", "queued")
				task.Attempt = 4
				task.BudgetJSON = `{"maxSteps":1,"maxTokens":50,"usedSteps":0,"usedTokens":0}`
				task.Steps = []coretask.Step{{ID: "first", PhaseID: "p", Title: "复核", Status: "pending"}}
				task.Phases = []coretask.Phase{{ID: "p", Status: "pending"}}
				if name == "next step needs quota" || name == "resume with completed step" {
					task.Steps = append(task.Steps, coretask.Step{ID: "second", PhaseID: "p", Title: "汇总", Status: "pending"})
				}
				if name == "resume with completed step" {
					task.Steps[0].Status = "done"
					task.Status = "running"
					task.ReportMessageID = "earlier"
					task.Progress = 44
				}
				if name == "already at limit" {
					task.BudgetJSON = `{"maxSteps":1,"maxTokens":50,"usedSteps":1,"usedTokens":0}`
				}
				if name == "provider error" {
					task.Title = "mock:fail 汇总"
				}
				if name == "blocked before dispatch" {
					task.WaitingReason = WaitingConfirmation
				}
				u.readTask(task)
				if name == "stale attempt" || name == "blocked before dispatch" {
					attempt := task.Attempt
					if name == "stale attempt" {
						attempt--
					}
					u.runAttempt(u.ctx, task.ID, attempt)
					u.quiet(t)
					return
				}
				a := sqlmock.AnyArg()
				startCount := 0
				if task.Status == "queued" {
					id := &generatedTaskID{prefix: "msg-"}
					u.mock.ExpectBegin()
					u.mock.ExpectExec("UPDATE tasks SET status=.*report_message_id").WithArgs("running", 2, id, a, a, task.ID, task.Attempt).WillReturnResult(sqlmock.NewResult(0, 1))
					u.mock.ExpectExec("INSERT INTO messages").WithArgs(id, task.SessionID, "任务开始："+task.Title, a, task.ID, "", a).WillReturnResult(sqlmock.NewResult(1, 1))
					u.mock.ExpectCommit()
					startCount = 1
				}
				u.mock.ExpectBegin()
				u.mock.ExpectExec("INSERT OR IGNORE INTO runtime_checkpoints").WithArgs(a, task.ID, task.Attempt, a, a, "dispatch", a).WillReturnResult(sqlmock.NewResult(0, 1))
				u.mock.ExpectCommit()
				progress := 2
				seq := 1
				if name == "resume with completed step" {
					progress = task.Progress
					seq = 2
				}
				if name != "already at limit" {
					u.expectProgressStep(task, seq, "running", progress, 0, name == "cancelled while writing")
					if name != "cancelled while writing" {
						progress = 2 + 95*seq/len(task.Steps)
						u.expectProgressStep(task, seq, "done", progress, 1, false)
					}
				}
				state, outcome, wait := "done", "success", ""
				endCount := 1
				if name == "already at limit" || name == "next step needs quota" {
					state, outcome, wait = "running", "budget_exceeded", WaitingResource
					endCount = 0
				}
				if name == "provider error" {
					state, outcome = "failed", "failed"
				}
				if name != "cancelled while writing" {
					u.mock.ExpectBegin()
					u.expectScope(task, "running", task.Attempt, "")
					if state == "failed" {
						u.mock.ExpectExec("UPDATE task_steps SET status='failed'").WithArgs(a, a, task.ID).WillReturnResult(sqlmock.NewResult(0, 0))
					}
					if state == "done" {
						progress = 100
						u.mock.ExpectExec("UPDATE task_steps SET status='done'").WithArgs(a, task.ID).WillReturnResult(sqlmock.NewResult(0, 0))
					}
					u.expectTaskSave(map[string]driver.Value{"id": task.ID, "attempt": task.Attempt, "status": state, "outcome": outcome, "progress": progress, "waiting_reason": wait, "budget_json": usedBudget(1)}).WillReturnResult(sqlmock.NewResult(0, 1))
					if endCount > 0 {
						u.expectTerminalNotice(task, state)
					}
					u.mock.ExpectCommit()
					if endCount > 0 {
						u.mock.ExpectQuery("SELECT id FROM workflows").WithArgs("").WillReturnRows(unitRows("id"))
					}
					if state == "done" {
						u.mock.ExpectQuery("SELECT task_id FROM task_deps").WithArgs(task.ID).WillReturnRows(unitRows("id"))
						u.mock.ExpectQuery("FROM task_deps d JOIN tasks").WithArgs(task.ID).WillReturnRows(unitRows("id join status"))
					}
				}
				u.runAttempt(u.ctx, task.ID, task.Attempt)
				if name == "cancelled while writing" {
					if len(u.recorded.items) != 3 {
						t.Fatal(u.recorded.items)
					}
					return
				}
				var last map[string]any
				messages := 0
				for _, e := range u.recorded.items {
					if e.kind == eventlog.TypeTaskUpdated {
						last = e.payload
					}
					if e.kind == eventlog.TypeMessageCreated {
						messages++
					}
				}
				if last["status"] != state || last["outcome"] != outcome || last["progress"] != progress || messages != startCount+endCount {
					t.Fatal(last, u.recorded.items)
				}
			})
		})
	}
}

func TestUnitSchedulingResumesStandaloneRowsInTheirOriginalAttempt(t *testing.T) {
	for _, name := range []string{"queued, pending and workflow", "no rows", "read fails"} {
		t.Run(name, func(t *testing.T) {
			u := taskUnitFixture(t)
			q := u.mock.ExpectQuery("FROM tasks WHERE .*waiting_reason=''")
			if name == "read fails" {
				q.WillReturnError(errors.New("interrupted"))
			} else if name == "no rows" {
				q.WillReturnRows(taskRows())
			} else {
				root := unitTaskRow("queued", "queued")
				root.Attempt = 3
				pending := unitTaskRow("unblocked", "pending")
				pending.BatchID = "batch"
				pending.Attempt = 4
				wf := unitTaskRow("workflow", "queued")
				wf.WorkflowID = "flow"
				q.WillReturnRows(taskRows(root, pending, wf))
			}
			u.scheduleQueued()
			u.mu.Lock()
			defer u.mu.Unlock()
			if name == "queued, pending and workflow" {
				if len(u.active) != 2 || u.active["unblocked"] == nil || u.active["queued"] == nil || u.active["unblocked"].attempt != 4 || u.active["queued"].attempt != 3 {
					t.Fatal(u.active)
				}
			} else if len(u.active) != 0 {
				t.Fatal(u.active)
			}
			u.quiet(t)
		})
	}
}
func TestUnitStopBeforeDeadlineLeavesNoDelayedAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := taskUnitFixture(t)
		u.StartDelay = time.Hour
		u.startAttempt("item", 3)
		u.startAttempt("item", 2)
		u.mu.Lock()
		original := u.active["item"]
		u.mu.Unlock()
		if original == nil || original.attempt != 3 {
			t.Fatal(original)
		}
		if err := u.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Hour)
		synctest.Wait()
		if len(u.active) != 0 {
			t.Fatal(u.active)
		}
		u.quiet(t)
	})
}
