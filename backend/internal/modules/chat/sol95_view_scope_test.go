package chat

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coreTask "simo/internal/core/task"
)

func TestUnitSol95ViewWorkflowReadNormalizesIDAndRejectsForeignOrUnavailableWorkflow(t *testing.T) {
	for _, tc := range []struct {
		label, id, owner string
		unavailable      bool
		allowed          bool
	}{
		{"owner can retrieve current workflow", "wf", "owner", false, true},
		{"foreign workflows denied before projection", "wf", "outside", false, false},
		{"unavailable workflow indistinguishable from foreign workflow", "missing", "owner", false, false},
		{"unconfigured workflow service is denied", "wf", "owner", true, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := unitLoop(t)
			port := &sol30WorkflowControls{known: coreTask.Workflow{ID: "wf", SessionID: tc.owner, Title: "Review quotes", Status: "running"}}
			if !tc.unavailable {
				f.m.taskSvc = port
			}
			sol30ViewRow(t, f, sol30PageID, "owner", "active", 5,
				map[string]any{"blocks": []any{sol30ViewBlock("workflow.get")}})
			input := sol30ViewActionInput(t, "owner", "controls", "", map[string]any{"workflowId": tc.id})
			const path = "/api/actions/workflow.get"
			if tc.allowed {
				payload := sol30Request(t, f.m, "POST", path, input, "", 200)
				workflow := sol30Object(t, payload["data"])
				if workflow["id"] != "wf" || workflow["sessionId"] != "owner" || workflow["title"] != "Review quotes" ||
					!reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeActionExecuted}) {
					t.Fatalf("scoped read yielded wrong workflow or audit: %v, %v", workflow, f.events.kinds())
				}
				audit := sol30Object(t, f.events.entries[0].data)
				source := sol30Object(t, audit["source"])
				if audit["sessionId"] != "owner" || source["pageId"] != sol30PageID || source["blockId"] != "controls" || source["actionId"] != "run" {
					t.Fatalf("workflow read audit lost source ownership: %v", audit)
				}
			} else {
				payload := sol30Request(t, f.m, "POST", path, input, "", 403)
				sol30ErrorCode(t, payload, "VIEW_CROSS_SESSION_DENIED")
				if payload["data"] != nil || len(f.events.entries) != 0 {
					t.Fatalf("denied view projection was executed: %v, %v", payload, f.events.kinds())
				}
			}
			if (len(port.calls) == 0) != tc.unavailable {
				t.Fatalf("workflow lookup did not use the configured service: %v", port.calls)
			}
			for _, call := range port.calls {
				if call != "get:"+tc.id {
					t.Fatalf("view read performed unrelated workflow action: %v", port.calls)
				}
			}
		})
	}
}

func TestUnitSol95ViewNewSessionPreviewRestrictsParentToPageOwner(t *testing.T) {
	for _, parent := range []string{"", "outside"} {
		t.Run("parent="+parent, func(t *testing.T) {
			f := unitLoop(t)
			port := &teamSessionPort{children: map[string]string{"Review": "child"}}
			f.m.sessions = port
			sol30ViewRow(t, f, sol30PageID, "owner", "active", 3, map[string]any{
				"blocks": []any{sol30ViewBlock("session.create")},
			})
			fields := map[string]any{"parentId": parent, "title": "Review", "dryRun": true}
			raw := sol30ViewActionInput(t, "owner", "controls", "", fields)
			const path = "/api/actions/session.create"
			if parent != "" {
				sol30ErrorCode(t, sol30Request(t, f.m, "POST", path, raw, "", 403), "VIEW_CROSS_SESSION_DENIED")
			} else {
				response := sol30Request(t, f.m, "POST", path, raw, "", 200)
				data := sol30Object(t, response["data"])
				invoke := sol30Object(t, data["args"])
				if response["dryRun"] != true || invoke["parentId"] != "owner" || invoke["title"] != "Review" {
					t.Fatalf("new session preview escaped page owner: %v", response)
				}
			}
			if len(port.createCalls) != 0 || len(f.events.entries) != 0 {
				t.Fatalf("preview/rejection produced side effects: sessions=%v events=%v", port.createCalls, f.events.kinds())
			}
		})
	}
}

func TestUnitSol95ViewRenderSelectsScopedRowsWithinBlockBudget(t *testing.T) {
	f := unitLoop(t)
	port := &sol30Tasks{rows: []coreTask.Task{{ID: "foreign", SessionID: "outside", Title: "Private"}}}
	for i := range 501 {
		port.rows = append(port.rows, coreTask.Task{
			ID: fmt.Sprintf("task-%03d", i), Title: fmt.Sprintf("Task %d", i), SessionID: "owner", Status: "running",
		})
	}
	f.m.taskSvc = port
	const page, owner = "view-quote-list", "owner"
	for _, tc := range []struct {
		kind  string
		limit int
	}{
		{"table", 200}, {"timeline", 100}, {"dag", 100}, {"kanban", 500},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			binding := f.m.resolveViewBinding(t.Context(), owner, page, map[string]any{
				"id": "task-list", "type": tc.kind, "data": map[string]any{
					"action": "task.list", "fields": []any{"id", "title"},
				},
			})
			rows, ok := binding["data"].([]any)
			if !ok || binding["status"] != "ready" || len(rows) != tc.limit {
				t.Fatalf("render budget for %s = %d (%v)", tc.kind, len(rows), binding["status"])
			}
			for i, data := range rows {
				expected := map[string]any{"id": fmt.Sprintf("task-%03d", i), "title": fmt.Sprintf("Task %d", i)}
				if !reflect.DeepEqual(data, expected) {
					t.Fatalf("wrong order, scope or projection at index %d: %v", i, data)
				}
			}
		})
	}
	if !reflect.DeepEqual(port.listScopes, []string{owner, owner, owner, owner}) || len(f.events.entries) != 0 {
		t.Fatalf("action owner scope or successful-render events = %v/%v", port.listScopes, f.events.kinds())
	}
}

func TestUnitSol95ViewFileAndChatBindingsNeverUseGlobalSources(t *testing.T) {
	f := unitLoop(t)
	const owner, page = "owner", "view-review"
	f.sql.ExpectQuery("FROM uploads u WHERE u.session_id").WithArgs(owner).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "rel_path", "mime", "size", "created_at", "message_id"}).
			AddRow("upload-3", "quote.txt", "uploads/owner/quote.txt", "text/plain", 18, 19, "message-3")).RowsWillBeClosed()
	binding := f.m.resolveViewBinding(t.Context(), owner, page, map[string]any{
		"id": "evidence", "type": "deliverable", "data": map[string]any{
			"action": "file.list", "args": map[string]any{"kind": "upload"}, "select": "items[0]", "fields": []any{"id", "name", "previewUrl"},
		},
	})
	want := map[string]any{"id": "file-upload-upload-3", "name": "quote.txt", "previewUrl": "/api/uploads/upload-3?preview=1"}
	if binding["status"] != "ready" || !reflect.DeepEqual(binding["data"], want) {
		t.Fatalf("file binding lost owned record or projected path: %v", binding)
	}

	f.sql.ExpectQuery("ORDER BY at DESC, sequence DESC LIMIT").WithArgs(owner, 8).
		WillReturnRows(sol30MessageRows()).RowsWillBeClosed()
	binding = f.m.resolveViewBinding(t.Context(), owner, page, map[string]any{
		"id": "chat", "type": "chat", "data": map[string]any{"action": "chat.list", "args": map[string]any{"limit": 7}},
	})
	if binding["status"] != "ready" || !reflect.DeepEqual(binding["data"], []any{}) || len(f.events.entries) != 0 {
		t.Fatalf("empty scoped conversation binding = %v, events=%v", binding, f.events.kinds())
	}
}
