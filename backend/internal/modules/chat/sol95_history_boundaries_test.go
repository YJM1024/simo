package chat

import (
	"database/sql/driver"
	"errors"
	"reflect"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreSession "simo/internal/core/session"
)

func TestUnitSol95HistoryRejectsPartialMessageProjection(t *testing.T) {
	for _, route := range []struct {
		name, method, path, body string
		query                    string
		args                     []driver.Value
		hasReasoning, loadsPlans bool
	}{
		{"action history", "POST", "/api/actions/chat.list", `{"sessionId":"owner"}`,
			"reasoning_content, sequence FROM messages", []driver.Value{"owner"}, true, true},
		{"paged history", "GET", "/api/messages?sessionId=owner&limit=2", "",
			"ORDER BY at DESC, sequence DESC LIMIT", []driver.Value{"owner", 3}, false, true},
		{"aggregated history", "GET", "/api/messages?sessionId=owner&includeChildren=true", "",
			"ORDER BY at ASC, sequence ASC", []driver.Value{"owner", "child"}, false, false},
	} {
		t.Run(route.name, func(t *testing.T) {
			failures := []string{"rows unavailable", "corrupt message", "interrupted cursor", "attachments unavailable", "invalid attachment", "task count unavailable"}
			if route.loadsPlans {
				failures = append(failures, "plan unavailable", "invalid plan", "interrupted plan cursor")
			}
			for _, step := range failures {
				t.Run(step, func(t *testing.T) {
					f := unitLoop(t)
					f.m.sessions = &sol30ConversationTree{sol30SessionPort: &sol30SessionPort{}, descendants: []string{"owner", "child"}}
					query := f.sql.ExpectQuery(route.query).WithArgs(route.args...)
					var at driver.Value = 20
					if step == "corrupt message" {
						at = "invalid timestamp"
					}
					values := []driver.Value{"approval", "owner", RoleAgent, "Proceed?", at, StatusDone,
						"", "", "", "", "confirmation", "", "batch"}
					rows := sol30MessageRows()
					if route.hasReasoning {
						rows = sqlmock.NewRows([]string{"id", "session_id", "role", "text", "at", "status", "task_id", "workflow_id",
							"tool", "approval_id", "category", "reply_to_id", "batch_id", "reasoning_content", "sequence"})
						values = append(values, "")
					}
					mockHistoryFailure(f, step, query, rows.AddRow(append(values, 17)...))

					response := sol30Request(t, f.m, route.method, route.path, route.body, "", 500)
					if route.method == "POST" {
						sol30ErrorCode(t, response, "ACTION_INTERNAL")
					} else if response["code"] != "internal" || response["error"] != "读取消息失败" {
						t.Fatalf("failed history error = %v", response)
					}
					if response["data"] != nil || response["messages"] != nil || response["nextBefore"] != nil || len(f.events.entries) != 0 {
						t.Fatalf("failed history exposed partial data: %v, events=%v", response, f.events.kinds())
					}
				})
			}
		})
	}
}

func mockHistoryFailure(f loopFixture, step string, query *sqlmock.ExpectedQuery, rows *sqlmock.Rows) {
	failure := errors.New("history storage unavailable")
	switch step {
	case "rows unavailable":
		query.WillReturnError(failure)
		return
	case "corrupt message":
		query.WillReturnRows(rows).RowsWillBeClosed()
		return
	case "interrupted cursor":
		query.WillReturnRows(rows.RowError(0, failure)).RowsWillBeClosed()
		return
	}
	query.WillReturnRows(rows).RowsWillBeClosed()
	attachments := f.sql.ExpectQuery("FROM message_attachments").WithArgs("approval")
	switch step {
	case "attachments unavailable":
		attachments.WillReturnError(failure)
		return
	case "invalid attachment":
		attachments.WillReturnRows(sqlmock.NewRows([]string{"message_id", "upload_id", "name", "rel_path", "mime", "size", "created_at"}).
			AddRow("approval", "file", "report.txt", "uploads/owner/report.txt", "text/plain", "invalid size", 55)).
			RowsWillBeClosed()
		return
	}
	attachments.WillReturnRows(sqlmock.NewRows([]string{"message_id"})).RowsWillBeClosed()
	batch := f.sql.ExpectQuery("FROM task_batches").WithArgs("batch")
	if step == "task count unavailable" {
		batch.WillReturnError(failure)
		return
	}
	batch.WillReturnRows(sqlmock.NewRows([]string{"id", "task_count"}).AddRow("batch", 2)).RowsWillBeClosed()
	plan := f.sql.ExpectQuery("FROM task_plans WHERE plan_message_id IN").WithArgs("approval")
	if step == "plan unavailable" {
		plan.WillReturnError(failure)
		return
	}
	planRows := sqlmock.NewRows([]string{"id", "session_id", "complexity", "status", "plan_message_id",
		"plan_steps_json", "child_session_ids", "task_ids_json", "request_text", "task_count", "child_session_count",
		"attempt", "created_at", "decided_at", "expires_at", "rejected_reason"})
	if step == "invalid plan" {
		planRows.AddRow("plan", "owner", "C2", "pending", "approval", "[]", "[]", "[]", "Compare", "unknown", 0, 1, 10, 0, 50, "")
	} else {
		planRows.AddRow("plan", "owner", "C2", "pending", "approval", "[]", "[]", "[]", "Compare", 1, 0, 1, 10, 0, 50, "").RowError(0, failure)
	}
	plan.WillReturnRows(planRows).RowsWillBeClosed()
}

func TestUnitSol95HistoryScopesEmptyChildrenAndProtectsArchivedRowsFromPartialExport(t *testing.T) {
	f := unitLoop(t)
	f.m.sessions = &sol30ConversationTree{sol30SessionPort: &sol30SessionPort{rows: []coreSession.Session{
		{ID: "owner", Archived: 1}, {ID: "elsewhere"},
	}}, descendants: []string{}}
	for _, path := range []string{
		"/api/messages?sessionId=owner&includeChildren=1",
		"/api/messages?sessionId=owner&includeChildren=1&limit=3",
	} {
		noMatches := sol30Request(t, f.m, "GET", path, "", "", 200)
		if !reflect.DeepEqual(noMatches["messages"], []any{}) {
			t.Fatalf("empty child scope fell back to global history: %v", noMatches)
		}
	}
	const path = "/api/sessions/owner/messages/all"
	const count = "SELECT COUNT"
	f.sql.ExpectQuery(count).WithArgs("owner").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(maxAllSessionMessages + 1))
	sol30ErrorCode(t, sol30Request(t, f.m, "GET", path, "", "", 413), "messages_too_many")
	f.sql.ExpectQuery(count).WithArgs("owner").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	f.sql.ExpectQuery(regexp.QuoteMeta("WHERE session_id IN (?) AND internal = 0 ORDER BY at ASC, sequence ASC")).
		WithArgs("owner").WillReturnError(errors.New("history fetch unavailable"))
	failed := sol30Request(t, f.m, "GET", path, "", "", 500)
	if failed["messages"] != nil || failed["code"] != "internal" {
		t.Fatalf("failed archived history export = %v", failed)
	}
	f.sql.ExpectQuery(count).WithArgs("owner").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	f.sql.ExpectQuery(regexp.QuoteMeta("WHERE session_id IN (?) AND internal = 0 ORDER BY at ASC, sequence ASC")).
		WithArgs("owner").WillReturnRows(sol30MessageRows()).RowsWillBeClosed()
	out := sol30Request(t, f.m, "GET", path, "", "", 200)
	if out["archived"] != true || out["scope"] != "all" || out["pagination"] != false ||
		out["total"] != float64(0) || !reflect.DeepEqual(out["messages"], []any{}) {
		t.Fatalf("archived export was not readable in its own scope: %v", out)
	}
}
