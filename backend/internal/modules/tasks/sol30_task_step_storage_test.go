package tasks

import (
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func TestUnitSessionTaskDetailReturnsNoPartialDataFromCorruptRows(t *testing.T) {
	for _, stage := range []string{"step", "steps iterator", "count query", "count row", "counts iterator", "trace", "traces iterator", "deliverable"} {
		t.Run(stage, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("work", coretask.StatusRunning)
			u.readTask(task)
			u.mock.ExpectQuery("SELECT parent_id, id FROM sessions").WithArgs(task.SessionID).
				WillReturnRows(unitRows("parent child"))
			storeFault := errors.New("query interrupted")
			saved := []driver.Value{"active", task.ID, 1, "核对", "running", "", "", 12, 0}
			steps := unitRows("id task seq title status summary reason started finished", saved)
			switch stage {
			case "step":
				steps.AddRow("broken", task.ID, "invalid", "失效", "running", "", "", 20, 0)
			case "steps iterator":
				steps.AddRow(saved...).RowError(1, storeFault)
			}
			u.mock.ExpectQuery("FROM task_steps WHERE task_id").WithArgs(task.ID).WillReturnRows(steps)

			switch stage {
			case "count query":
				u.mock.ExpectQuery("SELECT step_id, COUNT").WithArgs(task.ID).WillReturnError(storeFault)
			case "count row":
				u.mock.ExpectQuery("SELECT step_id, COUNT").WithArgs(task.ID).
					WillReturnRows(unitRows("step count", []driver.Value{"active", "invalid"}))
			case "counts iterator":
				u.mock.ExpectQuery("SELECT step_id, COUNT").WithArgs(task.ID).
					WillReturnRows(unitRows("step count", []driver.Value{"active", 1}, []driver.Value{"next", 2}).RowError(1, storeFault))
			case "trace", "traces iterator", "deliverable":
				u.mock.ExpectQuery("SELECT step_id, COUNT").WithArgs(task.ID).
					WillReturnRows(unitRows("step count", []driver.Value{"active", 1}))
				entry := []driver.Value{"trace", task.ID, "active", 1, "action", "read_file", "已读取", 13}
				traces := unitRows("id task step seq category tool text at", entry)
				if stage == "trace" {
					traces.AddRow("broken", task.ID, "active", "invalid", "action", "read_file", "损坏", 13)
				}
				if stage == "traces iterator" {
					traces.AddRow(entry...).RowError(1, storeFault)
				}
				u.mock.ExpectQuery("FROM task_traces WHERE task_id").WithArgs(task.ID, defaultTraceLimit+1).WillReturnRows(traces)
				if stage == "deliverable" {
					u.mock.ExpectQuery("FROM task_artifacts a WHERE task_id").WithArgs(task.ID).
						WillReturnRows(unitRows("id task name mime size created",
							[]driver.Value{"file", task.ID, "月报.txt", "text/plain", 7, 16},
							[]driver.Value{"broken", task.ID, "错误.txt", "text/plain", "invalid", 17}))
				}
			}

			got := sol30HTTP[struct {
				sol30TaskResponse
				CurrentStepID string
				Deliverables  []DeliverableFile
			}](t, u.Module, "GET", "/api/sessions/owner/tasks/work", "", 500)
			if got.OK || got.Code != "internal" || got.Task != nil || got.CurrentStepID != "" ||
				got.Steps != nil || got.Traces != nil || got.Deliverables != nil || got.Context != nil {
				t.Fatalf("partial task detail = %+v", got)
			}
			u.quiet(t)
		})
	}
}

func TestUnitRunningStepDoesNotPublishUntilNormalizedStepAndLegacyMirrorAgree(t *testing.T) {
	for _, stage := range []string{"complete", "unreadable", "persist failed", "invalid legacy steps", "mirror write failed"} {
		t.Run(stage, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("work", coretask.StatusRunning)
			task.Steps = []coretask.Step{{ID: "active", PhaseID: "audit", Title: "核对", Status: "pending"}}
			task.Phases = []coretask.Phase{{ID: "audit", Title: "复核", Status: "pending"}}
			failed := errors.New("storage interrupted")
			switch stage {
			case "complete":
				u.expectSteps(task.ID, []driver.Value{"active", task.ID, 1, "核对", "done", "", "", 3, 5})
			case "unreadable":
				u.mock.ExpectQuery("FROM task_steps WHERE task_id").WithArgs(task.ID).WillReturnError(failed)
			default:
				u.expectSteps(task.ID, []driver.Value{"active", task.ID, 1, "核对", "pending", "", "", 0, 0})
				u.mock.ExpectBegin()
				remove := u.mock.ExpectExec("DELETE FROM task_steps").WithArgs(task.ID)
				if stage == "persist failed" {
					remove.WillReturnError(failed)
				} else {
					remove.WillReturnResult(sqlmock.NewResult(0, 1))
					u.mock.ExpectExec("INSERT INTO task_steps").WithArgs("active", task.ID, 1, "核对", "running", "", "", sqlmock.AnyArg(), 0).
						WillReturnResult(sqlmock.NewResult(0, 1))
					u.mock.ExpectCommit()
					u.mock.ExpectBegin()
					legacy := u.mock.ExpectQuery("SELECT steps FROM tasks").WithArgs(task.ID)
					if stage == "invalid legacy steps" {
						legacy.WillReturnRows(unitRows("steps", []driver.Value{`{"broken"`}))
					} else {
						legacy.WillReturnRows(unitRows("steps", []driver.Value{`[{"id":"active","phaseId":"audit","title":"核对","status":"pending"}]`}))
						u.mock.ExpectQuery("SELECT id,title,status FROM task_steps").WithArgs(task.ID).
							WillReturnRows(unitRows("id title status", []driver.Value{"active", "核对", "running"}))
						u.mock.ExpectExec("UPDATE tasks SET steps").WithArgs(`[{"id":"active","phaseId":"audit","title":"核对","status":"running"}]`, task.ID).
							WillReturnError(failed)
					}
				}
				u.mock.ExpectRollback()
			}

			u.startRunningStep(u.ctx, &task)
			if task.Steps[0].Status != "pending" || task.Phases[0].Status != "pending" {
				t.Fatalf("unpublished snapshot changed: steps %+v, phases %+v", task.Steps, task.Phases)
			}
			u.quiet(t)
		})
	}
}

func TestUnitToolActionWithoutAnActiveStepKeepsTaskTraceUnassigned(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("work", coretask.StatusRunning)
	u.expectSteps(task.ID,
		[]driver.Value{"finished", task.ID, 1, "已有结果", "done", "", "", 3, 5},
		[]driver.Value{"later", task.ID, 2, "下一步", "pending", "", "", 0, 0})
	sol30ExpectTrace(u, task.ID, "", "action", "read_file", "已读任务上下文", 6)
	u.recordToolAction(u.ctx, task, "read_file", "已读任务上下文")
	events := u.recorded.items
	if len(events) != 1 || events[0].kind != eventlog.TypeTaskTrace || events[0].payload["taskId"] != task.ID ||
		events[0].payload["stepId"] != "" || events[0].payload["seq"] != 6 {
		t.Fatalf("task trace = %+v", events)
	}
}

func TestUnitToolActionSuppressesTraceWhenStepOwnershipCannotBeRead(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("work", coretask.StatusRunning)
	u.mock.ExpectQuery("FROM task_steps WHERE task_id").WithArgs(task.ID).WillReturnError(errors.New("step state unavailable"))
	u.recordToolAction(u.ctx, task, "read_file", "已读任务上下文")
	u.quiet(t)
}
