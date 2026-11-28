package tasks

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"strings"
	"testing"
)

func TestUnitTaskDetailScopesStepsPagesAndDeliveries(t *testing.T) {
	for _, scenario := range []string{"current", "legacy", "pending only", "complete", "wrong owner", "absent", "unreadable steps", "unreadable trace", "unreadable files"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("monthly", "running")
			task.Goal = "核对月报"
			task.Inputs = []string{"四月.csv"}
			task.Constraints = []string{"中文"}
			task.Steps = []coretask.Step{{ID: "old", Title: "历史待办", Status: "pending"}}
			failure := errors.New("storage unavailable")
			owner := task.SessionID
			if scenario == "wrong owner" {
				owner = "other"
			}
			if scenario == "absent" {
				u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs(task.ID).WillReturnRows(taskRows())
			} else {
				u.readTask(task)
			}
			if scenario != "wrong owner" && scenario != "absent" {
				u.mock.ExpectQuery("SELECT parent_id, id FROM sessions").WithArgs(owner).WillReturnRows(unitRows("parent child", []driver.Value{owner, "child"}))
				if scenario == "unreadable steps" {
					u.mock.ExpectQuery("FROM task_steps WHERE task_id").WithArgs(task.ID).WillReturnError(failure)
				} else {
					switch scenario {
					case "legacy":
						u.expectSteps(task.ID)
					case "pending only", "complete":
						status := "pending"
						if scenario == "complete" {
							status = "done"
						}
						u.expectSteps(task.ID, []driver.Value{"later", task.ID, 1, "后续", status, "", "", 0, 0})
					default:
						u.expectSteps(task.ID, []driver.Value{"later", task.ID, 1, "后续", "pending", "", "", 0, 0}, []driver.Value{"now", task.ID, 2, "当前", "running", "处理中", "", 1, 0})
					}
					trace := u.mock.ExpectQuery("seq < . ORDER BY seq DESC LIMIT").WithArgs(task.ID, 12, 3)
					if scenario == "unreadable trace" {
						trace.WillReturnError(failure)
					} else {
						tr := unitRows("id task step seq category tool text at")
						for _, seq := range []int{11, 10, 9} {
							tr.AddRow(fmt.Sprint(seq), task.ID, "now", seq, "observe", "read", "记录", seq*100)
						}
						trace.WillReturnRows(tr)
						file := u.mock.ExpectQuery("FROM task_artifacts a WHERE task_id = . AND delivery_kind = 'user_delivery'").WithArgs(task.ID)
						if scenario == "unreadable files" {
							file.WillReturnError(failure)
						} else {
							file.WillReturnRows(unitRows("id task name mime size created", []driver.Value{"file", task.ID, "月报.pdf", "application/pdf", 88, 102}))
						}
					}
				}
			}
			detail, err := u.ConvTaskDetail(u.ctx, owner, task.ID, 2, 12)
			switch scenario {
			case "absent", "wrong owner":
				var ce *ConvError
				if !errors.As(err, &ce) || ce.Status != 404 || detail.Task.ID != "" || len(detail.Deliverables) != 0 {
					t.Fatal(detail, err)
				}
			case "unreadable steps", "unreadable trace", "unreadable files":
				if !errors.Is(err, failure) || detail.Task.ID != "" {
					t.Fatal(detail, err)
				}
			default:
				step := map[string]string{"current": "now", "pending only": "later", "legacy": "old", "complete": ""}[scenario]
				if err != nil || detail.Task.SessionID != owner || detail.Task.ChildSessionCount != 1 || detail.Task.ChildSessionIDs[0] != "child" || detail.CurrentStepID != step || detail.Context["goal"] != task.Goal || detail.Context["historyCount"] != 0 {
					t.Fatal(detail, err)
				}
				if len(detail.Traces) != 2 || detail.Traces[0].Seq != 10 || detail.Traces[1].Seq != 11 || !detail.TracesHasMore || len(detail.Deliverables) != 1 || detail.Deliverables[0].DownloadURL != "/api/artifacts/file/content?download=1" {
					t.Fatal(detail)
				}
			}
			u.quiet(t)
		})
	}
}

func TestUnitTaskTraceBoundsEventAfterSuccessfulWrite(t *testing.T) {
	for _, scenario := range []string{"full text", "minimal denial", "described denial", "no sequence", "write fails", "commit fails"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("case", "running")
			tool, category := "read_file", "action"
			content := strings.Repeat("读", 210)
			if scenario == "minimal denial" {
				category = "observe"
				tool = ""
				content = "403 permission_denied: 范围限制"
			}
			if scenario == "described denial" {
				category = "observe"
				content = "403 permission_denied: 范围限制 tool=read_file path=outside"
			}
			failure := errors.New("trace unavailable")
			u.mock.ExpectBegin()
			seq := u.mock.ExpectQuery("MAX\\(seq\\).*FROM task_traces WHERE task_id").WithArgs(task.ID)
			if scenario == "no sequence" {
				seq.WillReturnError(failure)
				u.mock.ExpectRollback()
			} else {
				seq.WillReturnRows(unitRows("next", []driver.Value{7}))
				write := u.mock.ExpectExec("INSERT INTO task_traces").WithArgs(sqlmock.AnyArg(), task.ID, "stage", 7, category, tool, content, sqlmock.AnyArg())
				if scenario == "write fails" {
					write.WillReturnError(failure)
					u.mock.ExpectRollback()
				} else {
					write.WillReturnResult(sqlmock.NewResult(0, 1))
					commit := u.mock.ExpectCommit()
					if scenario == "commit fails" {
						commit.WillReturnError(failure)
					}
				}
			}
			var got ConvTrace
			var err error
			if category == "observe" {
				path := ""
				if scenario == "described denial" {
					path = "outside"
				}
				got, err = u.recordPermissionDenied(u.ctx, task, "stage", tool, path, " 范围限制 ")
			} else {
				got, err = u.appendTrace(u.ctx, task, "stage", category, tool, content)
			}
			if strings.HasSuffix(scenario, "fails") || scenario == "no sequence" {
				if !errors.Is(err, failure) || got.ID != "" {
					t.Fatal(got, err)
				}
				u.quiet(t)
				return
			}
			if err != nil || got.Seq != 7 || got.Text != content || got.StepID != "stage" || got.ID == "" || len(u.recorded.items) != 1 {
				t.Fatal(got, err, u.recorded.items)
			}
			e := u.recorded.items[0]
			if e.kind != eventlog.TypeTaskTrace || e.payload["text"] != truncateRunes(content, 200) || e.payload["traceId"] != got.ID || e.payload["sessionId"] != task.SessionID {
				t.Fatal(e)
			}
		})
	}
}

func TestUnitTaskTransitionChecksWriterStateBeforeCallingMutation(t *testing.T) {
	for _, pair := range [][2]string{{"running", "pending"}, {"running", "queued"}, {"done", "running"}, {"queued", "running"}, {"running", "running"}, {"interrupted", "queued"}, {"failed", "queued"}} {
		t.Run(pair[0]+" to "+pair[1], func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("item", pair[0])
			u.mock.ExpectBegin()
			u.readTask(task)
			allowed := pair[1] == "running" && pair[0] != "done" || pair[1] == "queued" && pair[0] != "running"
			if allowed {
				u.expectTaskSave(map[string]driver.Value{"id": task.ID, "status": pair[1], "waiting_reason": "confirmation"}).WillReturnResult(sqlmock.NewResult(0, 1))
				u.mock.ExpectCommit()
			} else {
				u.mock.ExpectRollback()
			}
			called := false
			got, err := u.Transition(u.ctx, task.ID, pair[1], func(task *coretask.Task) { called = true; task.WaitingReason = WaitingConfirmation })
			if allowed {
				if err != nil || !called || got.Status != pair[1] || got.WaitingReason != WaitingConfirmation {
					t.Fatal(got, err)
				}
			} else {
				var ce *ConvError
				if !errors.As(err, &ce) || ce.Code != "task_state_conflict" || called {
					t.Fatal(got, called, err)
				}
			}
			u.quiet(t)
		})
	}
}
