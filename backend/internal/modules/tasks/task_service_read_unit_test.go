package tasks

import (
	"context"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coresession "simo/internal/core/session"
	coretask "simo/internal/core/task"
)

type artifactScope struct {
	coresession.Service
	owners    []string
	err       error
	requested string
	depth     int
}

func (s *artifactScope) DescendantIDs(_ context.Context, id string, depth int) ([]string, error) {
	s.requested = id
	s.depth = depth
	return s.owners, s.err
}
func TestUnitSessionArtifactsKeepOwnerScopeAndDeliveryLocation(t *testing.T) {
	for _, scenario := range []string{"exact", "owner only", "descendants", "empty descendants", "descendants unavailable", "artifact query unavailable", "bad stored size"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			scope := &artifactScope{}
			u.SetSessions(scope)
			fail := errors.New("incomplete session tree")
			args := []driver.Value{"owner", "session:owner", "user_delivery"}
			query := "WHERE .*t.session_id IN .*OR a.task_id IN .*AND a.delivery_kind = . AND .*a.storage_scope"
			if scenario == "descendants" {
				scope.owners = []string{"owner", "child"}
				args = []driver.Value{"owner", "child", "session:owner", "session:child", "user_delivery"}
			}
			if scenario == "descendants unavailable" {
				scope.err = fail
			}
			if scenario == "exact" {
				query = "WHERE .*t.session_id = . OR a.task_id = .. AND a.delivery_kind = . AND .*a.storage_scope"
			}
			if scope.err == nil {
				q := u.mock.ExpectQuery(query).WithArgs(args...)
				if scenario == "artifact query unavailable" {
					q.WillReturnError(fail)
				} else {
					size := driver.Value(22)
					if scenario == "bad stored size" {
						size = "not numeric"
					}
					q.WillReturnRows(unitRows("id task name mime size created kind scope path", []driver.Value{"f", "session:owner", "预算.txt", "text/plain", size, 32, "user_delivery", "workspace", "main/owner/output/预算.txt"}))
				}
			}
			var files []coretask.Artifact
			var err error
			if scenario == "exact" {
				files, err = u.ListArtifactsBySession(u.ctx, "owner")
			} else {
				files, err = u.ListArtifactsForSession(u.ctx, "owner", scenario != "owner only")
			}
			switch scenario {
			case "descendants unavailable", "artifact query unavailable":
				if !errors.Is(err, fail) || files != nil {
					t.Fatal(files, err)
				}
			case "bad stored size":
				if err == nil || files != nil {
					t.Fatal(files, err)
				}
			default:
				if err != nil || len(files) != 1 || !files[0].UserDelivery || files[0].ID != "f" || files[0].Size != 22 || files[0].DownloadURL != "/api/artifacts/f/content?download=1" {
					t.Fatal(files, err)
				}
			}
			if scenario == "exact" || scenario == "owner only" {
				if scope.requested != "" {
					t.Fatal(scope)
				}
			} else if scope.requested != "owner" || scope.depth != 16 {
				t.Fatal(scope)
			}
			u.quiet(t)
		})
	}
}
func TestUnitTaskServiceReadsHistoricalAttachmentsAndDoesNotRetryActiveWork(t *testing.T) {
	for _, scenario := range []string{"all", "by owner", "list failure", "list scan failure", "get", "missing", "attachment failure", "terminal cancellation", "active retry", "completed retry", "missing cancel", "missing retry"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("old", "running")
			task.ExecutorAgentID = "agent:monthly"
			failure := errors.New("unavailable")
			if strings.Contains(scenario, "list") || scenario == "all" || scenario == "by owner" {
				var q *sqlmock.ExpectedQuery
				owner := "owner"
				if scenario == "all" {
					owner = ""
					q = u.mock.ExpectQuery("FROM tasks ORDER BY created_at ASC, id ASC")
				} else {
					q = u.mock.ExpectQuery("FROM tasks WHERE session_id = . ORDER BY created_at ASC, id ASC").WithArgs(owner)
				}
				if scenario == "list failure" {
					q.WillReturnError(failure)
				} else if scenario == "list scan failure" {
					q.WillReturnRows(unitRows("id", []driver.Value{"bad"}))
				} else {
					q.WillReturnRows(taskRows(task))
				}
				list, err := u.List(u.ctx, owner)
				switch scenario {
				case "all", "by owner":
					if err != nil || len(list) != 1 || list[0].ExecutorAgentID != task.ExecutorAgentID || list[0].SessionID != "owner" {
						t.Fatal(list, err)
					}
				case "list failure":
					if !errors.Is(err, failure) {
						t.Fatal(err)
					}
				default:
					if err == nil {
						t.Fatal(list)
					}
				}
				return
			}
			if strings.HasPrefix(scenario, "missing") {
				u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs(task.ID).WillReturnRows(taskRows())
			} else {
				if scenario == "terminal cancellation" || scenario == "completed retry" {
					task.Status = "done"
					task.EndMessageID = "past-receipt"
				}
				u.readTask(task)
			}
			if scenario == "active retry" || scenario == "completed retry" || scenario == "missing retry" {
				_, err := u.Retry(u.ctx, task.ID)
				if scenario == "missing retry" {
					if !errors.Is(err, ErrNotFound) {
						t.Fatal(err)
					}
				} else {
					var ce *ConvError
					if !errors.As(err, &ce) || ce.Code != "task_state_conflict" {
						t.Fatal(err)
					}
				}
				u.quiet(t)
				return
			}
			if scenario == "terminal cancellation" || scenario == "missing cancel" {
				got, err := u.Cancel(u.ctx, task.ID)
				if scenario == "missing cancel" {
					if !errors.Is(err, ErrNotFound) {
						t.Fatal(err)
					}
				} else if err != nil || got.Status != "done" || got.EndMessageID != "past-receipt" || got.UpdatedAt != 10 {
					t.Fatal(got, err)
				}
				u.quiet(t)
				return
			}
			if scenario != "missing" {
				q := u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(task.ID)
				if scenario == "attachment failure" {
					q.WillReturnError(failure)
				} else {
					q.WillReturnRows(unitRows("id task name mime size created kind scope rel", []driver.Value{"old-id", task.ID, "历史进展", "text/plain", 23, 4, "internal", "legacy_artifacts", ""}))
				}
			}
			got, err := u.Get(u.ctx, task.ID)
			switch scenario {
			case "get":
				if err != nil || got.ID != task.ID || len(got.Artifacts) != 1 || got.Artifacts[0].UserDelivery || got.Artifacts[0].ID != "old-id" {
					t.Fatal(got, err)
				}
			case "missing":
				if !errors.Is(err, ErrNotFound) {
					t.Fatal(err)
				}
			case "attachment failure":
				if !errors.Is(err, failure) || got.ID != "" {
					t.Fatal(got, err)
				}
			}
			u.quiet(t)
		})
	}
}
func TestUnitLegacyCreationEmitsQueuedStateOnlyAfterAllStepsPersist(t *testing.T) {
	for _, scenario := range []string{"default", "custom", "missing owner", "step failure"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			input := coretask.NewTask{SessionID: "owner", Payload: "分三步"}
			title, kind := "未命名任务", "mock"
			if scenario == "custom" {
				input.Title, input.Kind = " 月结 ", " 汇总 "
				title, kind = "月结", "汇总"
			}
			fail := errors.New("step write failed")
			id := &generatedTaskID{prefix: "task-"}
			if scenario == "missing owner" {
				input.SessionID = "  "
			} else {
				u.mock.ExpectBegin()
				u.expectTaskSave(map[string]driver.Value{"id": id, "session_id": "owner", "title": title, "kind": kind, "status": "queued", "attempt": 1, "progress": 0, "payload": input.Payload}).WillReturnResult(sqlmock.NewResult(0, 1))
				u.mock.ExpectExec("DELETE FROM task_steps").WithArgs(id).WillReturnResult(sqlmock.NewResult(0, 0))
				for i, name := range []string{"收集信息", "产出草稿", "整理结果"} {
					q := u.mock.ExpectExec("INSERT INTO task_steps").WithArgs(&generatedTaskID{prefix: "step-"}, id, i+1, name, "pending", "", "", 0, 0)
					if scenario == "step failure" && i == 1 {
						q.WillReturnError(fail)
						break
					}
					q.WillReturnResult(sqlmock.NewResult(0, 1))
				}
				if scenario == "step failure" {
					u.mock.ExpectRollback()
				} else {
					u.mock.ExpectCommit()
				}
			}
			got, err := u.Create(u.ctx, input)
			switch scenario {
			case "step failure":
				if !errors.Is(err, fail) || got.ID != "" {
					t.Fatal(got, err)
				}
				u.quiet(t)
			case "missing owner":
				if err == nil || got.ID != "" {
					t.Fatal(got, err)
				}
				u.quiet(t)
			default:
				if err != nil || got.Status != "queued" || got.Attempt != 1 || got.Title != title || len(got.Phases) != 3 || len(got.Steps) != 3 || got.Steps[1].PhaseID != "execute" {
					t.Fatal(got, err)
				}
				seen := u.recorded.items
				if len(seen) != 3 || seen[0].kind != eventlog.TypeTaskCreated || seen[0].payload["id"] != got.ID || seen[1].kind != eventlog.TypeTaskUpdated || seen[2].kind != eventlog.TypeTaskProgress || seen[2].payload["progress"] != 0 {
					t.Fatal(seen)
				}
			}
		})
	}
}

func TestUnitTaskUpdateEventCarriesStoredProgressTimestamp(t *testing.T) {
	task := unitTaskRow("replayed-progress", coretask.StatusRunning)
	task.Attempt, task.Progress, task.UpdatedAt = 3, 40, 750
	payload := taskEvent(task, "phase", "step")
	if payload["id"] != task.ID || payload["sessionId"] != task.SessionID || payload["attempt"] != task.Attempt ||
		payload["progress"] != task.Progress || payload["updatedAtMs"] != task.UpdatedAt {
		t.Fatalf("task event does not identify the stored progress snapshot: %+v", payload)
	}
}
