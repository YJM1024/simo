package tasks

import (
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coretask "simo/internal/core/task"
)

func TestUnitBatchReplayPreservesOriginalMutationWhenReceiptReadFails(t *testing.T) {
	for _, stage := range []string{"mutation lookup", "tasks query", "task row", "session counts"} {
		t.Run(stage, func(t *testing.T) {
			u := taskUnitFixture(t)
			request := BatchCreateInput{Title: "重发月结", ClientMutationID: "same-request"}
			fault := errors.New("receipt unavailable")
			u.mock.ExpectBegin()
			lookup := u.mock.ExpectQuery("SELECT id,message_id FROM task_batches").WithArgs("owner", request.ClientMutationID)
			if stage == "mutation lookup" {
				lookup.WillReturnError(fault)
				u.mock.ExpectRollback()
			} else {
				lookup.WillReturnRows(unitRows("batch message", []driver.Value{"stored-batch", "stored-message"}))
				u.mock.ExpectCommit()
				read := u.mock.ExpectQuery("FROM tasks WHERE batch_id").WithArgs("stored-batch")
				switch stage {
				case "tasks query":
					read.WillReturnError(fault)
				case "task row":
					read.WillReturnRows(unitRows("unexpected_column", []driver.Value{"invalid"}))
				case "session counts":
					item := unitTaskRow("persisted", coretask.StatusDone)
					read.WillReturnRows(taskRows(item))
					u.mock.ExpectQuery("SELECT status, COUNT").WithArgs("owner").WillReturnError(fault)
				}
			}

			got, err := u.CreateBatch(u.ctx, "owner", request)
			if err == nil || (stage != "task row" && !errors.Is(err, fault)) || got.BatchID != "" ||
				got.MessageID != "" || got.Tasks != nil || got.Idempotent {
				t.Fatalf("batch result = %+v, err = %v", got, err)
			}
			u.quiet(t)
		})
	}
}

func TestUnitTaskRetryDoesNotDispatchWhenStepResetCannotCommit(t *testing.T) {
	for _, stage := range []string{"writer read", "step count", "step write", "commit"} {
		t.Run(stage, func(t *testing.T) {
			u := taskUnitFixture(t)
			failed := unitTaskRow("work", coretask.StatusFailed)
			failed.Attempt, failed.Progress, failed.EndMessageID = 3, 60, "old-receipt"
			fault := errors.New("retry interrupted")
			u.readTask(failed)
			u.mock.ExpectBegin()
			switch stage {
			case "writer read":
				u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs(failed.ID).WillReturnError(fault)
			case "step count":
				u.readTask(failed)
				u.mock.ExpectQuery("SELECT count.*FROM task_steps WHERE task_id").WithArgs(failed.ID).WillReturnError(fault)
			case "step write", "commit":
				u.readTask(failed)
				u.mock.ExpectQuery("SELECT count.*FROM task_steps WHERE task_id").WithArgs(failed.ID).
					WillReturnRows(unitRows("count", []driver.Value{2}))
				reset := u.mock.ExpectExec("UPDATE task_steps SET status='pending'").WithArgs(failed.ID)
				if stage == "step write" {
					reset.WillReturnError(fault)
				} else {
					reset.WillReturnResult(sqlmock.NewResult(0, 2))
					u.expectTaskSave(map[string]driver.Value{"id": failed.ID, "status": "queued", "attempt": 4, "end_message_id": ""}).
						WillReturnResult(sqlmock.NewResult(0, 1))
				}
			}
			if stage == "commit" {
				u.mock.ExpectCommit().WillReturnError(fault)
			} else {
				u.mock.ExpectRollback()
			}
			got, err := u.Retry(u.ctx, failed.ID)
			if !errors.Is(err, fault) || got.ID != "" || got.Attempt != 0 {
				t.Fatalf("failed reset = %+v, err = %v", got, err)
			}
			if len(u.active) != 0 {
				t.Fatalf("uncommitted attempt was scheduled: %+v", u.active)
			}
			u.quiet(t)
		})
	}
}

func TestUnitDependencyWakeDoesNotLaunchOnStaleOwnershipOrStorageFailure(t *testing.T) {
	for _, fault := range []string{"dependent row gone", "dependency read", "invalid dependency row", "newer trigger",
		"claim read", "step reset", "task write", "commit failure"} {
		t.Run(fault, func(t *testing.T) {
			u := taskUnitFixture(t)
			waiting := unitTaskRow("child", coretask.StatusPending)
			waiting.Attempt, waiting.WaitingReason, waiting.TriggerCount = 3, WaitingDependency, 1
			unavailable := errors.New("storage unavailable")
			u.mock.ExpectQuery("SELECT task_id FROM task_deps WHERE dep_id").WithArgs("parent").
				WillReturnRows(unitRows("id", []driver.Value{nil}, []driver.Value{waiting.ID}))
			if fault == "dependent row gone" {
				u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs(waiting.ID).WillReturnRows(taskRows())
			} else {
				u.readTask(waiting)
				deps := u.mock.ExpectQuery("SELECT d.dep_id, d.join_mode, t.status").WithArgs(waiting.ID)
				switch fault {
				case "dependency read":
					deps.WillReturnError(unavailable)
				case "invalid dependency row":
					deps.WillReturnRows(unitRows("id join status", []driver.Value{"parent", "each", "done"}, []driver.Value{"other", "each", nil}))
				default:
					deps.WillReturnRows(unitRows("id join status", []driver.Value{"parent", "each", "done"}, []driver.Value{"other", "each", "done"}))
					u.mock.ExpectBegin()
					switch fault {
					case "newer trigger":
						concurrent := waiting
						concurrent.TriggerCount++
						u.readTask(concurrent)
						u.mock.ExpectCommit()
					case "claim read":
						u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs(waiting.ID).WillReturnError(unavailable)
						u.mock.ExpectRollback()
					default:
						u.readTask(waiting)
						reset := u.mock.ExpectExec("UPDATE task_steps SET status='pending'").WithArgs(waiting.ID)
						if fault == "step reset" {
							reset.WillReturnError(unavailable)
							u.mock.ExpectRollback()
						} else {
							reset.WillReturnResult(sqlmock.NewResult(0, 1))
							save := u.expectTaskSave(map[string]driver.Value{"id": waiting.ID, "status": "queued", "attempt": 4,
								"trigger_count": 2, "waiting_reason": ""})
							if fault == "task write" {
								save.WillReturnError(unavailable)
								u.mock.ExpectRollback()
							} else {
								save.WillReturnResult(sqlmock.NewResult(0, 1))
								u.mock.ExpectCommit().WillReturnError(unavailable)
							}
						}
					}
				}
			}

			u.notifyDependents(u.ctx, "parent")
			if len(u.active) != 0 {
				t.Fatalf("unqueued child was scheduled: %+v", u.active)
			}
			u.quiet(t)
		})
	}
}

func TestUnitSessionDeliverablesDiscardGroupsWhenRowsAreUnreadable(t *testing.T) {
	for _, stage := range []string{"bad file size", "cursor interrupted"} {
		t.Run(stage, func(t *testing.T) {
			u := taskUnitFixture(t)
			fault := errors.New("files cursor interrupted")
			rows := unitRows("id name mime size created task title status",
				[]driver.Value{"first", "前置材料.txt", "text/plain", 20, 12, "task-a", "复核", "done"})
			if stage == "cursor interrupted" {
				rows.AddRow("last", "后续材料.txt", "text/plain", 22, 14, "task-a", "复核", "done").RowError(1, fault)
			} else {
				rows.AddRow("last", "后续材料.txt", "text/plain", "invalid", 14, "task-a", "复核", "done")
			}
			u.mock.ExpectQuery("LEFT JOIN task_artifacts .*WHERE t.session_id = .*AND t.id").WithArgs("owner", "task-a").
				WillReturnRows(rows)
			got, err := u.SessionDeliverables(u.ctx, "owner", "task-a", maxListLimit+1)
			if err == nil || (stage == "cursor interrupted" && !errors.Is(err, fault)) ||
				got.Groups != nil || got.Total != 0 || got.FileCount != 0 || got.HasMore {
				t.Fatalf("partial groups = %+v, err = %v", got, err)
			}
			u.quiet(t)
		})
	}
}
