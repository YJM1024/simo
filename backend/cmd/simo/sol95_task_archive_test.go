package main

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coresession "simo/internal/core/session"
	corespec "simo/internal/core/spec"
	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

func TestUnitAppArchiveKeepsChildTaskReadableInItsOwnSession(t *testing.T) {
	const parentID, childID, taskID = "parent", "child", "child-task"
	cfg := sol95AppConfig(t, map[string]bool{"sessions": true, "tasks": true})
	open, mock := sol95AppStorage(t)
	sol95Schema(mock, "core/eventlog", 1)
	for range 2 {
		sol95Schema(mock, "sessions", 7)
		sol95Schema(mock, "tasks", 15)
	}
	a, err := buildAppWithDatabaseOpener(t.Context(), cfg, slog.New(slog.DiscardHandler), llm.NewMock(), open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	query := func(fragment string) *sqlmock.ExpectedQuery {
		return mock.ExpectQuery(regexp.QuoteMeta(fragment))
	}
	rows := func(columns string) *sqlmock.Rows { return sqlmock.NewRows(strings.Fields(columns)) }
	readTask := func() coretask.Task {
		query("FROM tasks WHERE id = ?").WithArgs(taskID).WillReturnRows(rows(`id session_id title kind status payload phases steps
			progress summary outcome attempt workflow_id depends_on_json order_index report_message_id end_message_id budget_json
			created_at updated_at mode batch_id goal inputs_json constraints_json context_json waiting_reason waiting_since started_at
			finished_at fail_reason deadline_at deadline_reminded_at trigger_count complexity executor_agent_id`).
			AddRow(taskID, childID, "分支对账", "echo", coretask.StatusDone, "{}", "[]", "[]", 100, "完成", "", 1, "", "[]", 0,
				"started", "completed", "{}", 30, 35, "", "", "", "[]", "[]", "{}", "", 0, 31, 35, "", 0, 0, 1, "", ""))
		query("FROM task_artifacts WHERE task_id = ?").WithArgs(taskID).
			WillReturnRows(rows("id task_id name mime size created_at delivery_kind storage_scope workspace_rel_path").
				AddRow("delivery", taskID, "对账.csv", "text/csv", 20, 35, "user_delivery", "legacy_artifacts", ""))
		query("SELECT executor_agent_id FROM specs WHERE session_id=? AND executor_configured=1").WithArgs(childID).
			WillReturnRows(rows("executor_agent_id").AddRow(corespec.ExecutorTaskNPC))
		query("SELECT parent_id, id FROM sessions WHERE parent_id IN").WithArgs(childID).WillReturnRows(rows("parent_id id"))
		query("FROM task_steps WHERE task_id = ?").WithArgs(taskID).WillReturnRows(rows("id"))
		query("SELECT step_id, COUNT(*) FROM task_traces").WithArgs(taskID).WillReturnRows(rows("step_id count"))
		query("FROM task_traces WHERE task_id = ? ORDER BY seq DESC LIMIT ?").WithArgs(taskID, 201).WillReturnRows(rows("id"))
		var result struct {
			OK   bool
			Task coretask.Task
		}
		rec := httptest.NewRecorder()
		a.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tasks/"+taskID+"?sessionId="+childID, nil))
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != http.StatusOK || !result.OK {
			t.Fatalf("child detail = %d %s, decode error %v", rec.Code, rec.Body, err)
		}
		return result.Task
	}
	before := readTask()
	readUnarchivedParent := func() {
		query("SELECT id, parent_id, title, created_at, archived, pinned, owner_agent_id FROM sessions WHERE id = ?").
			WithArgs(parentID).WillReturnRows(rows("id parent_id title created_at archived pinned owner_agent_id").
			AddRow(parentID, "main", "父会话", 10, 0, 0, "simo"))
	}
	readUnarchivedParent()
	const specID = "spec-" + parentID
	query("FROM specs WHERE session_id = ?").WithArgs(parentID).
		WillReturnRows(rows(`id session_id status version acceptance_keys evidence goal constraints current plan
			executor_agent_id state_reason reopened_count last_injected_version created_at updated_at`).
			AddRow(specID, parentID, "confirmed", 1, "[]", "[]", "", "[]", "", "", "", "", 0, 0, 10, 10))
	query("FROM specs WHERE id = ?").WithArgs(specID).
		WillReturnRows(rows("id session_id status version acceptance_keys evidence created_at updated_at").
			AddRow(specID, parentID, "confirmed", 1, "[]", "[]", 10, 10))
	query("FROM tasks WHERE session_id = ? ORDER BY created_at ASC").WithArgs(parentID).WillReturnRows(rows("id"))
	mock.ExpectBegin()
	readUnarchivedParent()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE sessions SET archived = ? WHERE id = ?")).WithArgs(1, parentID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	query("SELECT status FROM specs WHERE session_id = ?").WithArgs(parentID).WillReturnRows(rows("status").AddRow("confirmed"))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE specs SET status = ?, version = version + 1, updated_at = ? WHERE session_id = ?")).
		WithArgs("archived", sqlmock.AnyArg(), parentID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	query("SELECT status, version, COALESCE(goal,'')").WithArgs(parentID).
		WillReturnRows(rows("status version goal constraints evidence").AddRow("archived", 2, "", "[]", "[]"))
	query("SELECT COALESCE(parent_id,'') FROM sessions WHERE id = ?").WithArgs(parentID).
		WillReturnRows(rows("parent_id").AddRow("main"))
	query("FROM sqlite_master WHERE type='table' AND name = ?").WithArgs("messages").WillReturnRows(rows("one"))
	var archived struct {
		OK      bool
		Session coresession.Session
	}
	rec := httptest.NewRecorder()
	a.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sessions/"+parentID+"/archive", nil))
	if err := json.Unmarshal(rec.Body.Bytes(), &archived); err != nil || rec.Code != http.StatusOK ||
		!archived.OK || archived.Session.ID != parentID || archived.Session.Archived != 1 {
		t.Fatalf("parent archive = %d %s, decode error %v", rec.Code, rec.Body, err)
	}
	after := readTask()
	if before.Status != coretask.StatusDone || after.Status != before.Status || after.ID != taskID ||
		after.SessionID != childID || after.Progress != before.Progress || after.EndMessageID != before.EndMessageID ||
		before.ExecutorAgentID != corespec.ExecutorTaskNPC || after.ExecutorAgentID != before.ExecutorAgentID ||
		len(after.Artifacts) != 1 || after.Artifacts[0].ID != "delivery" {
		t.Fatalf("archiving parent changed child task: before %+v, after %+v", before, after)
	}
	mock.ExpectClose()
}
