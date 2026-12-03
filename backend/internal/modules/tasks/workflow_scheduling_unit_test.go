package tasks

import (
	"database/sql/driver"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func wfRow(id, status string) *sqlmock.Rows {
	return unitRows("id session title status plan summary created updated", []driver.Value{id, "owner", "月结", status, "{}", "", 1, 3})
}
func (u *taskUnit) workflowRead(id, status string, tasks ...coretask.Task) {
	u.mock.ExpectQuery("FROM workflows WHERE id").WithArgs(id).WillReturnRows(wfRow(id, status))
	u.mock.ExpectQuery("FROM tasks WHERE workflow_id").WithArgs(id).WillReturnRows(taskRows(tasks...))
	for _, t := range tasks {
		u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(t.ID).WillReturnRows(unitRows("id task name mime size created kind scope path"))
	}
}
func TestUnitWorkflowSchedulesOnlyReadyTasksWithinLimits(t *testing.T) {
	for _, name := range []string{"one slot", "full", "unknown capacity", "paused", "claim lost", "write rejected"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SIMO_WORKFLOW_CONCURRENCY", "2")
			t.Setenv("SIMO_MAX_CONCURRENCY", "3")
			u := taskUnitFixture(t)
			items := []coretask.Task{unitTaskRow("source", "done"), unitTaskRow("active", "running"), unitTaskRow("wait", "pending"), unitTaskRow("ready", "pending"), unitTaskRow("another", "pending")}
			items[2].DependsOn = []string{"active"}
			items[3].DependsOn = []string{"source"}
			for i := range items {
				items[i].WorkflowID = "flow"
			}
			if name == "paused" {
				u.workflowRead("flow", "paused")
				u.startReadyTasks("flow")
				u.quiet(t)
				return
			}
			u.workflowRead("flow", "running", items...)
			count := u.mock.ExpectQuery("SELECT COUNT.*FROM tasks WHERE status IN.*json_each").WithArgs("{}")
			if name == "unknown capacity" {
				count.WillReturnError(errors.New("busy"))
				u.startReadyTasks("flow")
				u.quiet(t)
				return
			}
			used := 2
			if name == "full" {
				used = 3
			}
			count.WillReturnRows(unitRows("count", []driver.Value{used}))
			if name == "one slot" {
				// The queued dependent is selected below, but this unit test only
				// verifies the scheduler's slot claim, not its worker's DB lifecycle.
				u.cancel()
			}
			if name != "full" {
				for _, task := range items[3:] {
					u.mock.ExpectBegin()
					q := u.mock.ExpectExec("UPDATE tasks SET status='queued'.*attempt=. AND status=..*EXISTS.*workflows").WithArgs(sqlmock.AnyArg(), task.ID, 1, task.Status, "flow", "flow")
					if name == "write rejected" {
						q.WillReturnError(errors.New("busy"))
						u.mock.ExpectRollback()
					} else {
						affected := 1
						if name == "claim lost" {
							affected = 0
						}
						q.WillReturnResult(sqlmock.NewResult(0, int64(affected)))
						u.mock.ExpectCommit()
					}
					if name == "one slot" {
						break
					}
				}
			}
			// A second committed snapshot drives completion while tasks are still pending.
			u.workflowRead("flow", "running", items...)
			u.startReadyTasks("flow")
			if name == "one slot" {
				events := u.recorded.items
				if len(events) != 1 || events[0].kind != eventlog.TypeTaskUpdated || events[0].payload["status"] != "queued" || events[0].payload["id"] != "ready" {
					t.Fatal(events)
				}
			} else {
				u.quiet(t)
			}
		})
	}
}
func TestUnitWorkflowReadsOriginalProgressAndPropagatesIncompleteReads(t *testing.T) {
	for _, scenario := range []string{"scoped list", "get original", "get missing", "tasks inaccessible", "files inaccessible", "list invalid workflow"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			fail := errors.New("unavailable")
			a, b := unitTaskRow("a", "done"), unitTaskRow("b", "running")
			if scenario == "get missing" {
				u.mock.ExpectQuery("FROM workflows WHERE id").WithArgs("flow").WillReturnRows(unitRows("id session title status plan summary created updated"))
				_, err := u.GetWorkflow(u.ctx, " flow ")
				if !errors.Is(err, ErrNotFound) {
					t.Fatal(err)
				}
				return
			}
			list := scenario == "scoped list" || scenario == "list invalid workflow"
			if list {
				u.mock.ExpectQuery("FROM workflows WHERE session_id").WithArgs("owner").WillReturnRows(wfRow("flow", "running"))
			} else {
				u.mock.ExpectQuery("FROM workflows WHERE id").WithArgs("flow").WillReturnRows(wfRow("flow", "running"))
			}
			q := u.mock.ExpectQuery("FROM tasks WHERE workflow_id").WithArgs("flow")
			if scenario == "tasks inaccessible" || scenario == "list invalid workflow" {
				q.WillReturnError(fail)
			} else {
				q.WillReturnRows(taskRows(a, b))
				q = u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs("a")
				if scenario == "files inaccessible" {
					q.WillReturnError(fail)
				} else {
					q.WillReturnRows(unitRows("id task name mime size created kind scope rel", []driver.Value{"art-a", "a", "报告.pdf", "application/pdf", 15, 2, "user_delivery", "workspace", "a/output/报告.pdf"}))
					u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs("b").WillReturnRows(unitRows("id task name mime size created kind scope rel"))
				}
			}
			var wf coretask.Workflow
			var err error
			if list {
				var out []coretask.Workflow
				out, err = u.ListWorkflows(u.ctx, "owner")
				if err == nil && len(out) == 1 {
					wf = out[0]
				}
			} else {
				wf, err = u.GetWorkflow(u.ctx, "flow")
			}
			if scenario != "scoped list" && scenario != "get original" {
				if !errors.Is(err, fail) || wf.ID != "" {
					t.Fatal(wf, err)
				}
				return
			}
			if err != nil || wf.ID != "flow" || wf.SessionID != "owner" || wf.Progress != 50 || len(wf.Tasks) != 2 || len(wf.Tasks[0].Artifacts) != 1 || wf.Tasks[0].Artifacts[0].Name != "报告.pdf" || wf.Tasks[1].ID != "b" {
				t.Fatal(wf, err)
			}
		})
	}
}

func TestUnitWorkflowRecoveryTimerStopsWithService(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := taskUnitFixture(t)
		task := unitTaskRow("pending", "queued")
		task.WorkflowID = "flow"
		u.mock.ExpectQuery("SELECT id FROM workflows WHERE status = 'running'").WillReturnRows(unitRows("id", []driver.Value{"flow"}))
		u.mock.ExpectQuery("FROM tasks WHERE workflow_id").WithArgs("flow").WillReturnRows(taskRows(task))
		u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(task.ID).WillReturnRows(unitRows("id task name mime size created kind scope path"))
		u.mock.ExpectBegin()
		u.mock.ExpectExec("INSERT INTO recovery_actions").WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "workflow", "flow", "resumed", sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectCommit()
		u.workflowRead("flow", "running", task)
		u.recoverWorkflows()
		if err := u.Stop(u.ctx); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		time.Sleep(time.Second)
		synctest.Wait()
		if len(u.active) != 0 || len(u.recorded.items) != 1 || u.recorded.items[0].kind != eventlog.TypeTaskReport {
			t.Fatal(u.active, u.recorded.items)
		}
	})
}
