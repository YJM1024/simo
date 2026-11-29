package tasks

import (
	"database/sql/driver"
	"errors"
	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	"strings"
	"testing"
)

// Each generated identity must be reused by the card, task/step rows and dependency edge.
type generatedTaskID struct{ prefix, value string }

func (g *generatedTaskID) Match(v driver.Value) bool {
	s, ok := v.(string)
	if !ok || !strings.HasPrefix(s, g.prefix) || len(s) <= len(g.prefix) {
		return false
	}
	if g.value == "" {
		g.value = s
	}
	return g.value == s
}
func TestUnitBatchWritesOwnedDAGAndNeverPublishesRejectedWrites(t *testing.T) {
	for _, scenario := range []string{"accepted", "edge rejected", "card rejected", "storage rejected"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			request := BatchCreateInput{ClientMutationID: "monthly-once", Goal: "月结", Inputs: []string{"账单"}, Constraints: []string{"中文"}, Complexity: "C2", Tasks: []BatchTaskInput{
				{Key: "read", Title: "读取账单", Steps: []string{"加载账单"}}, {Key: "close", Title: "核对余额", Mode: "explore", DependsOn: []string{"read"}, JoinMode: "all"},
			}}
			batch := &generatedTaskID{prefix: "batch-"}
			msg := &generatedTaskID{prefix: "msg-"}
			a := &generatedTaskID{prefix: "task-"}
			b := &generatedTaskID{prefix: "task-"}
			any := sqlmock.AnyArg()
			problem := errors.New("cannot persist")
			u.mock.ExpectBegin()
			u.mock.ExpectQuery("SELECT id,message_id FROM task_batches").WithArgs("owner", request.ClientMutationID).WillReturnRows(unitRows("batch msg"))
			header := u.mock.ExpectExec("INSERT INTO task_batches").WithArgs(batch, "owner", request.ClientMutationID, 2, msg, any)
			if scenario == "storage rejected" {
				header.WillReturnError(problem)
				u.mock.ExpectRollback()
			} else {
				header.WillReturnResult(sqlmock.NewResult(0, 1))
				steps := [][]string{{"加载账单"}, {"收集信息", "产出草稿", "整理结果"}}
				for i, id := range []*generatedTaskID{a, b} {
					item := request.Tasks[i]
					mode, state, wait := "plan", "queued", ""
					if i == 1 {
						mode, state, wait = "explore", "pending", WaitingDependency
					}
					u.expectTaskSave(map[string]driver.Value{"id": id, "session_id": "owner", "kind": "mock", "status": state, "order_index": i, "attempt": 1, "title": item.Title, "batch_id": batch, "inputs_json": `["账单"]`, "constraints_json": `["中文"]`, "mode": mode, "goal": "月结", "waiting_reason": wait, "complexity": "C2"}).WillReturnResult(sqlmock.NewResult(0, 1))
					u.mock.ExpectExec("DELETE FROM task_steps").WithArgs(id).WillReturnResult(sqlmock.NewResult(0, 0))
					for j, title := range steps[i] {
						u.mock.ExpectExec("INSERT INTO task_steps").WithArgs(&generatedTaskID{prefix: "step-"}, id, j+1, title, "pending", "", "", 0, 0).WillReturnResult(sqlmock.NewResult(0, 1))
					}
				}
				edge := u.mock.ExpectExec("INSERT OR REPLACE INTO task_deps").WithArgs(b, a, "all", any)
				if scenario == "edge rejected" {
					edge.WillReturnError(problem)
					u.mock.ExpectRollback()
				} else {
					edge.WillReturnResult(sqlmock.NewResult(0, 1))
					card := u.mock.ExpectExec("INSERT INTO messages").WithArgs(msg, "owner", "已创建 2 个任务", any, a, any, batch)
					if scenario == "card rejected" {
						card.WillReturnError(problem)
						u.mock.ExpectRollback()
					} else {
						card.WillReturnResult(sqlmock.NewResult(0, 1))
						u.mock.ExpectCommit()
						for _, id := range []*generatedTaskID{a, b} {
							u.mock.ExpectQuery("FROM task_steps WHERE task_id").WithArgs(id).WillReturnRows(unitRows("id task seq title status summary fail start finish"))
							u.mock.ExpectQuery("SELECT step_id, COUNT").WithArgs(id).WillReturnRows(unitRows("id count"))
						}
						// Separate readback verifies the persisted ready/waiting states without running workers.
						taskB := unitTaskRow("returned-dependent", "pending")
						taskB.WaitingReason = WaitingDependency
						u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs(b).WillReturnRows(taskRows(taskB))
						u.mock.ExpectQuery("FROM task_deps").WithArgs(b).WillReturnRows(unitRows("id join status", []driver.Value{"root", "all", "queued"}))
						u.mock.ExpectQuery("FROM tasks WHERE batch_id").WithArgs(batch).WillReturnRows(taskRows(unitTaskRow("returned-root", "queued"), taskB))
						u.mock.ExpectQuery("SELECT status, COUNT").WithArgs("owner").WillReturnRows(unitRows("status count", []driver.Value{"queued", 1}, []driver.Value{"pending", 1}))
					}
				}
			}
			got, err := u.CreateBatch(u.ctx, "owner", request)
			if scenario != "accepted" {
				if !errors.Is(err, problem) || got.MessageID != "" || got.BatchID != "" {
					t.Fatal(got, err)
				}
				u.quiet(t)
				return
			}
			if err != nil || got.BatchID != batch.value || got.MessageID != msg.value || got.Total != 2 || got.Idempotent || got.Counts["all"] != 2 || got.Tasks[1].WaitingReason != WaitingDependency || a.value == b.value {
				t.Fatal(got, err)
			}
			e := u.recorded.items
			if len(e) != 3 || e[0].kind != eventlog.TypeTaskCreated || e[0].payload["id"] != a.value || e[1].payload["id"] != b.value || e[1].payload["waitingReason"] != WaitingDependency || e[2].kind != eventlog.TypeMessageCreated || e[2].payload["id"] != msg.value {
				t.Fatal(e)
			}
		})
	}
}
func TestUnitBatchReplayUsesOriginalReceiptAndTaskCounts(t *testing.T) {
	u := taskUnitFixture(t)
	u.mock.ExpectBegin()
	u.mock.ExpectQuery("SELECT id,message_id FROM task_batches").WithArgs("owner", "again").WillReturnRows(unitRows("id msg", []driver.Value{"batch-original", "message-original"}))
	u.mock.ExpectCommit()
	u.mock.ExpectQuery("FROM tasks WHERE batch_id").WithArgs("batch-original").WillReturnRows(taskRows(unitTaskRow("original", "done")))
	u.mock.ExpectQuery("SELECT status, COUNT").WithArgs("owner").WillReturnRows(unitRows("status count", []driver.Value{"done", 1}, []driver.Value{"cancelled", 3}))
	result, err := u.CreateBatch(u.ctx, "owner", BatchCreateInput{Title: "重提同一请求", ClientMutationID: "again"})
	if err != nil || !result.Idempotent || result.Total != 1 || result.Tasks[0].ID != "original" || result.BatchID != "batch-original" || result.MessageID != "message-original" || result.Counts["all"] != 4 || result.Counts["failed"] != 3 {
		t.Fatal(result, err)
	}
	u.quiet(t)
}
