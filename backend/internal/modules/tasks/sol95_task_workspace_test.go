package tasks

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"simo/internal/platform/workspace"
)

func sol95TaskSandbox(t *testing.T) *workspace.Policy {
	t.Helper()
	root := t.TempDir()
	policy, err := workspace.New(root, filepath.Join(root, "workspace"), filepath.Join(root, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func sol95PutArtifact(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func sol95TaskReadFile(t *testing.T, path, expected string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != expected {
		t.Fatalf("file %s = %q, %v, want %q", path, got, err, expected)
	}
}

func sol95TaskAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected %s to be absent: %v", path, err)
	}
}

func sol95ReportWorkspacePath(policy *workspace.Policy, taskID, name string) string {
	return filepath.Join(policy.Main, "conversations", "owner", "tasks", taskID, "_internal", name)
}

func TestUnitTaskWorkspaceCommitsOwnedDirectoriesAndRollsBackOnlyWhatItCreated(t *testing.T) {
	for _, name := range []string{"success", "SQL change failed", "owner read failed", "storage root missing", "area collision", "SQL commit failed"} {
		t.Run(name, func(t *testing.T) {
			u := taskUnitFixture(t)
			policy := sol95TaskSandbox(t)
			u.sandbox = policy
			if name == "storage root missing" {
				if err := os.Remove(policy.Workspace); err != nil {
					t.Fatal(err)
				}
			}
			task := unitTaskRow("audit", coretask.StatusQueued)
			ownerRoot := filepath.Join(policy.Main, "conversations", task.SessionID)
			base := filepath.Join(ownerRoot, "tasks", task.ID)
			preexisting := filepath.Join(ownerRoot, "other-task", "output", "kept.txt")
			if name == "area collision" {
				sol95PutArtifact(t, filepath.Join(base, "data"), "user-owned bytes")
				sol95PutArtifact(t, preexisting, "neighbor output")
			}
			fault := errors.New("transaction interrupted")
			u.mock.ExpectBegin()
			write := u.mock.ExpectExec("INSERT INTO task_audit_queue").WithArgs(task.ID)
			if name == "SQL change failed" {
				write.WillReturnError(fault)
			} else {
				write.WillReturnResult(sqlmock.NewResult(0, 1))
				if name != "storage root missing" {
					parent := u.mock.ExpectQuery("SELECT COALESCE.*FROM sessions WHERE id").WithArgs(task.SessionID)
					if name == "owner read failed" {
						parent.WillReturnError(fault)
					} else {
						parent.WillReturnRows(unitRows("parent", []driver.Value{"main"}))
					}
				}
			}
			switch name {
			case "success":
				u.mock.ExpectCommit()
			case "SQL commit failed":
				u.mock.ExpectCommit().WillReturnError(fault)
			default:
				u.mock.ExpectRollback()
			}
			err := u.createTasksWithDirs(u.ctx, func(tx *sql.Tx) ([]coretask.Task, error) {
				_, err := tx.ExecContext(u.ctx, "INSERT INTO task_audit_queue VALUES(?)", task.ID)
				return []coretask.Task{task}, err
			})
			switch name {
			case "success":
				if err != nil {
					t.Fatal(err)
				}
				for _, area := range []string{"code", "data", "output", "_internal"} {
					path := filepath.Join(base, area)
					if info, err := os.Stat(path); err != nil || !info.IsDir() {
						t.Errorf("owned directory %s = %v, %v", path, info, err)
					}
				}
			case "area collision":
				if err == nil || !strings.Contains(err.Error(), "不是目录") {
					t.Fatalf("file as task area = %v", err)
				}
				sol95TaskReadFile(t, filepath.Join(base, "data"), "user-owned bytes")
				sol95TaskReadFile(t, preexisting, "neighbor output")
				for _, area := range []string{"code", "output", "_internal"} {
					sol95TaskAbsent(t, filepath.Join(base, area))
				}
			default:
				if err == nil {
					t.Fatal("incomplete workspace committed")
				}
				if name != "storage root missing" && !errors.Is(err, fault) {
					t.Errorf("workspace failure lost cause %v", err)
				}
				sol95TaskAbsent(t, ownerRoot)
			}
			u.quiet(t)
		})
	}
}

func TestUnitTaskResultPublishesInternalReportOnCommitAndRemovesFailedAttemptFile(t *testing.T) {
	for _, name := range []string{"commit", "metadata write", "publish file", "commit failed"} {
		t.Run(name, func(t *testing.T) {
			u := taskUnitFixture(t)
			p := sol95TaskSandbox(t)
			u.sandbox = p
			task := unitTaskRow("audit", coretask.StatusDone)
			task.Title, task.Attempt, task.Progress, task.Outcome, task.Summary = "月结", 3, 100, "success", "核对完成"
			older := sol95ReportWorkspacePath(p, task.ID, "report-attempt-2.md")
			sol95PutArtifact(t, older, "previous durable report")
			reportName := "report-attempt-3.md"
			area := filepath.Join("main", "conversations", "owner", "tasks", task.ID, "_internal")
			directory := filepath.Join(p.Artifacts, area)
			if name == "publish file" {
				sol95PutArtifact(t, directory, "original conflict")
			}
			content := "# 月结\n\n- 状态：done\n- 进度：100%\n- 尝试：3\n\n核对完成\n"
			fault := errors.New("report transaction interrupted")
			a := sqlmock.AnyArg()
			u.mock.ExpectBegin()
			u.expectScope(task, coretask.StatusRunning, task.Attempt, "")
			u.mock.ExpectExec("UPDATE task_steps SET status='done'").WithArgs(0, task.ID).
				WillReturnResult(sqlmock.NewResult(0, 1))
			u.mock.ExpectQuery("SELECT COALESCE.*FROM sessions WHERE id").WithArgs(task.SessionID).
				WillReturnRows(unitRows("parent", []driver.Value{"main"}))
			id := &generatedTaskID{prefix: "art-"}
			artifact := u.mock.ExpectExec("INSERT INTO task_artifacts").WithArgs(
				id, task.ID, reportName, a, "text/markdown", len(content), a, "internal", coretask.ArtifactStorageArtifacts)
			if name == "metadata write" {
				artifact.WillReturnError(fault)
			} else {
				artifact.WillReturnResult(sqlmock.NewResult(0, 1))
			}
			if name == "commit" || name == "commit failed" {
				u.expectTaskSave(map[string]driver.Value{"id": task.ID, "attempt": 3, "status": "done", "outcome": "success"}).
					WillReturnResult(sqlmock.NewResult(0, 1))
				u.expectTerminalNotice(task, coretask.StatusDone)
				commit := u.mock.ExpectCommit()
				if name == "commit failed" {
					commit.WillReturnError(fault)
				} else {
					u.mock.ExpectQuery("SELECT id FROM workflows").WithArgs("").WillReturnRows(unitRows("id"))
				}
			} else {
				u.mock.ExpectRollback()
			}
			if name != "commit" {
				newer := task
				newer.Attempt++
				u.readTask(newer)
			}

			report := ""
			saved := u.saveExecution(u.ctx, &task, 0, &report, true)
			if saved != (name == "commit") {
				t.Fatalf("report save accepted = %v", saved)
			}
			reportPath := filepath.Join(directory, id.value+".md")
			if saved {
				sol95TaskReadFile(t, reportPath, content)
				if events := u.recorded.items; len(events) != 2 || events[0].kind != eventlog.TypeMessageCreated ||
					events[0].payload["taskId"] != task.ID || events[0].payload["id"] != task.EndMessageID {
					t.Fatalf("completion events = %+v", events)
				}
			} else {
				if name == "publish file" {
					sol95TaskReadFile(t, directory, "original conflict")
				} else {
					sol95TaskAbsent(t, reportPath)
				}
				u.quiet(t)
			}
			sol95TaskReadFile(t, older, "previous durable report")
			if name == "commit failed" {
				entries, err := os.ReadDir(directory)
				if err != nil || len(entries) != 0 {
					t.Fatalf("rolled-back report directory = %v (%v)", entries, err)
				}
			}
		})
	}
}

type reportTimestamp int64

func (stamp *reportTimestamp) Match(value driver.Value) bool {
	n, ok := value.(int64)
	if !ok || (*stamp != 0 && int64(*stamp) != n) {
		return false
	}
	*stamp = reportTimestamp(n)
	return true
}

func TestUnitPreparedCompletionRetainsCommittedArtifactWhenEventFlushFails(t *testing.T) {
	u := taskUnitFixture(t)
	p := sol95TaskSandbox(t)
	u.sandbox = p
	flushFailure := errors.New("post-commit event flush unavailable")
	u.events = &unitPreparedTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded, flushErr: flushFailure}
	task := unitTaskRow("atomic-report", coretask.StatusDone)
	// The executor finished its steps at 42. Completion still requires the report.
	task.FinishedAt, task.UpdatedAt = 42, 42
	var artifactAt, savedAt reportTimestamp
	task.Title, task.Attempt, task.Progress, task.Outcome, task.Summary = "月结", 3, 100, "success", "核对完成"
	content := "# 月结\n\n- 状态：done\n- 进度：100%\n- 尝试：3\n\n结论正文\n"
	a := sqlmock.AnyArg()
	id := &generatedTaskID{prefix: "art-"}
	u.mock.ExpectBegin()
	u.expectScope(task, coretask.StatusRunning, task.Attempt, "")
	u.mock.ExpectExec("UPDATE task_steps SET status='done'").WithArgs(42, task.ID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectQuery("SELECT COALESCE.*FROM sessions WHERE id").WithArgs(task.SessionID).
		WillReturnRows(unitRows("parent", []driver.Value{"main"}))
	u.mock.ExpectExec("INSERT INTO task_artifacts").WithArgs(id, task.ID, "report-attempt-3.md", a,
		"text/markdown", len(content), &artifactAt, "internal", coretask.ArtifactStorageArtifacts).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.expectTaskSave(map[string]driver.Value{"id": task.ID, "attempt": 3, "status": "done", "outcome": "success", "finished_at": &savedAt, "updated_at": &savedAt}).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.expectTerminalNotice(task, coretask.StatusDone)
	u.mock.ExpectCommit()
	u.mock.ExpectQuery("SELECT id FROM workflows w WHERE status='running' AND id<>").
		WithArgs("").WillReturnRows(unitRows("id"))
	report := "结论正文"
	if !u.saveExecution(u.ctx, &task, 0, &report, true) {
		t.Fatal("durable completion was rejected after a post-commit Flush failure")
	}
	if len(u.recorded.items) != 2 || u.recorded.items[0].kind != eventlog.TypeMessageCreated ||
		u.recorded.items[1].kind != eventlog.TypeTaskUpdated || task.EndMessageID == "" {
		t.Fatalf("completion receipt/event sequence = %+v / %+v", task, u.recorded.items)
	}
	if artifactAt <= 42 || savedAt < artifactAt || int64(savedAt) != task.FinishedAt ||
		u.recorded.items[1].payload["finishedAt"] != task.FinishedAt {
		t.Fatalf("step=42 artifact=%d saved=%d event=%v", artifactAt, savedAt, u.recorded.items[1].payload["finishedAt"])
	}
	reportPath := filepath.Join(p.Artifacts, "main", "conversations", "owner", "tasks", task.ID, "_internal", id.value+".md")
	sol95TaskReadFile(t, reportPath, content)
}
