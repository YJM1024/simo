package tasks

import (
	"database/sql/driver"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func (u *taskUnit) expectEligibleRetry(task coretask.Task, reset int) {
	u.mock.ExpectBegin()
	u.readTask(task)
	u.mock.ExpectQuery("SELECT count.*FROM task_steps").WithArgs(task.ID).WillReturnRows(unitRows("n", []driver.Value{reset}))
	u.mock.ExpectExec("UPDATE task_steps SET status='pending'").WithArgs(task.ID).WillReturnResult(sqlmock.NewResult(0, int64(reset)))
	u.expectTaskSave(map[string]driver.Value{"id": task.ID, "session_id": task.SessionID, "status": "queued", "attempt": task.Attempt + 1, "end_message_id": "", "report_message_id": "", "progress": 0}).WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectCommit()
}

func TestUnitPublicRetryRequeuesOnlyEligibleDescendantsAndDoesNotChangeTheirOwner(t *testing.T) {
	for _, path := range []string{"retry chain", "legacy id", "unknown task", "not finished", "interrupted read", "concurrent decision"} {
		t.Run(path, func(t *testing.T) {
			u := taskUnitFixture(t)
			root := unitTaskRow("source", "cancelled")
			root.EndMessageID = "old"
			if path == "unknown task" || path == "interrupted read" {
				q := u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs(root.ID)
				fail := errors.New("storage offline")
				if path == "unknown task" {
					q.WillReturnRows(taskRows())
				} else {
					q.WillReturnError(fail)
				}
				_, attempt, rows, err := u.RetryConv(u.ctx, root.ID)
				if attempt != 0 || rows != 0 {
					t.Fatal(attempt, rows)
				}
				if path == "unknown task" {
					var c *ConvError
					if !errors.As(err, &c) || c.Code != "task_not_found" {
						t.Fatal(err)
					}
				} else if !errors.Is(err, fail) {
					t.Fatal(err)
				}
				u.quiet(t)
				return
			}
			if path == "not finished" {
				root.Status = "running"
			}
			u.readTask(root)
			if path == "not finished" {
				_, _, _, err := u.RetryConv(u.ctx, root.ID)
				var ce *ConvError
				if !errors.As(err, &ce) || ce.Code != "task_state_conflict" {
					t.Fatal(err)
				}
				u.quiet(t)
				return
			}
			if path == "concurrent decision" {
				newer := root
				newer.Attempt++
				u.mock.ExpectBegin()
				u.readTask(newer)
				u.mock.ExpectRollback()
				_, _, _, err := u.RetryConv(u.ctx, root.ID)
				var ce *ConvError
				if !errors.As(err, &ce) || ce.Code != "task_state_conflict" {
					t.Fatal(err)
				}
				u.quiet(t)
				return
			}
			u.expectEligibleRetry(root, 2)
			if path == "legacy id" {
				after := root
				after.Status = "queued"
				after.Attempt++
				after.EndMessageID = ""
				u.readTask(after)
				got, err := u.Retry(u.ctx, root.ID)
				if err != nil || got.ID != root.ID || got.Attempt != after.Attempt || got.Status != "queued" {
					t.Fatal(got, err)
				}
				return
			}
			for _, e := range []struct {
				id       string
				children []string
			}{{"source", []string{"failed", "done"}}, {"failed", []string{"still-running"}}, {"done", []string{"still-running"}}, {"still-running", nil}} {
				children := unitRows("child")
				for _, ch := range e.children {
					children.AddRow(ch)
				}
				u.mock.ExpectQuery("SELECT task_id FROM task_deps WHERE dep_id").WithArgs(e.id).WillReturnRows(children)
			}
			u.mock.ExpectQuery("SELECT id FROM tasks WHERE id IN").WithArgs("failed", "done", "still-running").WillReturnRows(unitRows("id", []driver.Value{"done"}, []driver.Value{"failed"}, []driver.Value{"still-running"}))
			u.readTask(unitTaskRow("done", "done"))
			failed := unitTaskRow("failed", "interrupted")
			failed.Attempt = 4
			u.readTask(failed)
			u.expectEligibleRetry(failed, 1)
			u.readTask(unitTaskRow("still-running", "running"))
			got, attempt, n, err := u.RetryConv(u.ctx, root.ID)
			if err != nil || got.ID != root.ID || got.SessionID != root.SessionID || attempt != 2 || n != 2 {
				t.Fatal(got, attempt, n, err)
			}
			u.mu.Lock()
			defer u.mu.Unlock()
			if len(u.active) != 2 || u.active["source"].attempt != 2 || u.active["failed"].attempt != 5 {
				t.Fatal(u.active)
			}
			var ids []string
			for _, ev := range u.recorded.items {
				if ev.kind == eventlog.TypeTaskUpdated {
					ids = append(ids, ev.payload["id"].(string))
				}
			}
			if !slices.Equal(ids, []string{"source", "failed"}) {
				t.Fatal(ids)
			}
		})
	}
}
func TestUnitCancelFailureReturnsNoTerminalReceipt(t *testing.T) {
	for _, caseName := range []string{"invalid scope", "missing", "terminal", "cannot read", "cannot order", "missing edge page", "invalid edge row", "cannot update", "interruption lookup failed", "terminal while writing"} {
		t.Run(caseName, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("a", "running")
			scope := "chain"
			fail := errors.New("unavailable")
			if caseName == "terminal" {
				task.Status = "done"
				task.EndMessageID = "receipt"
			}
			switch caseName {
			case "invalid scope":
				scope = "bad"
			case "missing":
				u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs(task.ID).WillReturnRows(taskRows())
			case "cannot read":
				u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs(task.ID).WillReturnError(fail)
			case "interruption lookup failed", "terminal while writing":
				current := task
				if caseName == "terminal while writing" {
					current.Status = "done"
				}
				u.mock.ExpectBegin()
				u.readTask(current)
				if caseName == "terminal while writing" {
					u.mock.ExpectCommit()
				} else {
					u.mock.ExpectQuery("SELECT id FROM task_steps WHERE task_id").WithArgs(task.ID).WillReturnError(fail)
					u.mock.ExpectRollback()
				}
				got, changed, err := u.stopTaskState(u.ctx, task.ID, task.Attempt, "interrupted", "上游已停止")
				if changed {
					t.Fatal(got)
				}
				if caseName == "terminal while writing" {
					if err != nil || got.Status != "done" {
						t.Fatal(got, err)
					}
				} else if !errors.Is(err, fail) {
					t.Fatal(err)
				}
				u.quiet(t)
				return
			default:
				u.readTask(task)
				if caseName != "terminal" {
					edge := u.mock.ExpectQuery("SELECT task_id FROM task_deps WHERE dep_id").WithArgs(task.ID)
					if caseName == "missing edge page" {
						edge.WillReturnError(fail)
					} else if caseName == "invalid edge row" {
						edge.WillReturnRows(unitRows("task", []driver.Value{nil}))
					} else {
						edge.WillReturnRows(unitRows("task"))
						order := u.mock.ExpectQuery("SELECT id FROM tasks WHERE id IN").WithArgs(task.ID)
						if caseName == "cannot order" {
							order.WillReturnError(fail)
						} else {
							order.WillReturnRows(unitRows("id", []driver.Value{task.ID}))
							u.readTask(task)
							u.mock.ExpectBegin()
							u.readTask(task)
							u.mock.ExpectExec("UPDATE task_steps").WithArgs(task.ID).WillReturnError(fail)
							u.mock.ExpectRollback()
						}
					}
				}
			}
			got, ids, changed, err := u.CancelScope(u.ctx, task.ID, scope)
			if changed || len(ids) != 0 {
				t.Fatal(got, ids, changed, err)
			}
			switch caseName {
			case "invalid scope", "missing":
				var ce *ConvError
				if !errors.As(err, &ce) || ce.Status != map[string]int{"invalid scope": 400, "missing": 404}[caseName] {
					t.Fatal(err)
				}
			case "terminal":
				if err != nil || got.EndMessageID != "receipt" {
					t.Fatal(got, err)
				}
			case "invalid edge row":
				if err == nil {
					t.Fatal(got)
				}
			default:
				if !errors.Is(err, fail) {
					t.Fatal(err)
				}
			}
			u.quiet(t)
		})
	}
}
func TestUnitDeadlineLoopStopsAfterOneTickWhenServiceStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := taskUnitFixture(t)
		u.mock.ExpectQuery("deadline_at > 0 AND deadline_reminded_at = 0").WithArgs(sqlmock.AnyArg()).WillReturnRows(taskRows())
		u.startReminderLoop(u.Module.ctx)
		synctest.Wait()
		time.Sleep(30 * time.Second)
		synctest.Wait()
		if err := u.Stop(u.ctx); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		u.quiet(t)
	})
}
