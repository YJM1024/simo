package chat

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	corememory "simo/internal/core/memory"
	coreTask "simo/internal/core/task"
)

type sol30Tasks struct {
	coreTask.Service
	rows       []coreTask.Task
	listScopes []string
	getIDs     []string
	err        error
}

func (p *sol30Tasks) List(_ context.Context, sessionID string) ([]coreTask.Task, error) {
	p.listScopes = append(p.listScopes, sessionID)
	var out []coreTask.Task
	for _, row := range p.rows {
		if sessionID == "" || row.SessionID == sessionID {
			out = append(out, row)
		}
	}
	return out, p.err
}

func (p *sol30Tasks) Get(_ context.Context, id string) (coreTask.Task, error) {
	p.getIDs = append(p.getIDs, id)
	for _, row := range p.rows {
		if row.ID == id {
			return row, p.err
		}
	}
	return coreTask.Task{}, errors.New("task does not exist")
}

type sol30TaskAdmin struct {
	*sol30Tasks
	cancelled []string
	retried   []string
}

func TestUnitTaskListActionFiltersOnlyItsSelectedScope(t *testing.T) {
	repository := &sol30Tasks{rows: []coreTask.Task{
		{ID: "failed", SessionID: "child", Status: coreTask.StatusFailed},
		{ID: "queued", SessionID: "child", Status: coreTask.StatusQueued, DisplayStatus: coreTask.StatusPending},
		{ID: "outside", SessionID: "foreign", Status: coreTask.StatusQueued, DisplayStatus: coreTask.StatusPending},
	}}
	m := &Module{taskSvc: repository}
	for _, status := range []string{coreTask.StatusPending, coreTask.StatusQueued} {
		data, err := m.executeAction(t.Context(), "child", "task.list", map[string]any{"session": "child", "status": status})
		rows, ok := data.([]coreTask.Task)
		if err != nil || !ok || len(rows) != 1 || rows[0].ID != "queued" {
			t.Fatalf("listing %q returned %+v (%v)", status, data, err)
		}
	}
	for _, status := range []any{false, "unknown"} {
		var refusal *actionError
		if _, err := m.executeAction(t.Context(), "child", "task.list", map[string]any{"sessionId": "child", "status": status}); !errors.As(err, &refusal) || refusal.Code != "invalid_task_status" {
			t.Fatalf("invalid filter %v reached storage: %v", status, err)
		}
	}
	if !reflect.DeepEqual(repository.listScopes, []string{"child", "child"}) {
		t.Fatalf("task query escaped its selected scope: %v", repository.listScopes)
	}
}

func TestUnitTaskActionsReturnUnsupportedWhenOptionalTaskServiceIsAbsent(t *testing.T) {
	m := &Module{}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"task.list", map[string]any{}},
		{"task.get", map[string]any{"id": "task-1"}},
		{"task.cancel", map[string]any{"id": "task-1"}},
		{"task.retry", map[string]any{"id": "task-1"}},
		{"session.tasks", map[string]any{"sessionId": "owner"}},
		{"session.task.get", map[string]any{"sessionId": "owner", "taskId": "task-1"}},
		{"task.graph", map[string]any{"sessionId": "owner"}},
		{"task.plan.list", map[string]any{"sessionId": "owner"}},
		{"task.resume", map[string]any{"sessionId": "owner", "taskId": "task-1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := m.executeScheduleAction(t.Context(), "owner", tc.name, tc.args)
			var refusal *actionError
			if !errors.As(err, &refusal) || refusal.Status != http.StatusNotImplemented || refusal.Code != "ACTION_UNSUPPORTED" {
				t.Fatalf("optional task service returned %v, want a bounded unsupported response", err)
			}
		})
	}
}

func TestUnitFileUploadActionRequiresMultipartContents(t *testing.T) {
	m := &Module{}
	var refusal *actionError
	if _, err := m.executeAction(t.Context(), "child", "file.upload", map[string]any{"path": "provided.txt"}); !errors.As(err, &refusal) || refusal.Code != "UPLOAD_REQUIRES_MULTIPART" {
		t.Fatalf("the server path argument reached an upload handler: %v", err)
	}
}

func (p *sol30TaskAdmin) Cancel(ctx context.Context, id string) (coreTask.Task, error) {
	p.cancelled = append(p.cancelled, id)
	row, err := p.Get(ctx, id)
	row.Status = "cancelled"
	return row, err
}

func (p *sol30TaskAdmin) Retry(ctx context.Context, id string) (coreTask.Task, error) {
	p.retried = append(p.retried, id)
	row, err := p.Get(ctx, id)
	row.Attempt++
	row.Status = "pending"
	return row, err
}

func TestUnitSol30TaskActionsScopeAndControl(t *testing.T) {
	f := unitLoop(t)
	tasks := &sol30Tasks{rows: []coreTask.Task{
		{ID: "t-1", SessionID: "child", Status: "failed", Attempt: 2},
		{ID: "t-2", SessionID: "outside", Status: "running", Attempt: 1},
	}}
	admin := &sol30TaskAdmin{sol30Tasks: tasks}
	f.m.taskSvc = admin

	list := sol30Request(t, f.m, "POST", "/api/actions/task.list", `{"sessionId":"child"}`, "", 200)
	results := list["data"].([]any)
	if len(results) != 1 || sol30Object(t, results[0])["id"] != "t-1" ||
		!reflect.DeepEqual(tasks.listScopes, []string{"child"}) {
		t.Fatalf("task listing learned about a different session: %v, scopes=%v", list, tasks.listScopes)
	}

	for _, tc := range []struct {
		action, status string
		attempt        float64
	}{
		{"task.get", "failed", 2},
		{"task.cancel", "cancelled", 2},
		{"task.retry", "pending", 3},
	} {
		t.Run(tc.action, func(t *testing.T) {
			result := sol30Request(t, f.m, "POST", "/api/actions/"+tc.action, `{"id":"t-1"}`, sol30Loopback, 200)
			data := sol30Object(t, result["data"])
			if data["id"] != "t-1" || data["status"] != tc.status || data["attempt"] != tc.attempt {
				t.Fatalf("task projection = %v", data)
			}
		})
	}
	if !reflect.DeepEqual(admin.cancelled, []string{"t-1"}) || !reflect.DeepEqual(admin.retried, []string{"t-1"}) {
		t.Fatalf("task controls reached wrong port operations: cancelled=%v retried=%v", admin.cancelled, admin.retried)
	}
	f.m.taskSvc = tasks
	for _, name := range []string{"task.cancel", "task.retry"} {
		sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/actions/"+name, `{"id":"t-1"}`, sol30Loopback, 501), "ACTION_UNSUPPORTED")
	}
	if len(tasks.getIDs) != 3 {
		t.Fatalf("unavailable controls dispatched unexpectedly: %v", tasks.getIDs)
	}
}

type sol30WorkflowControls struct {
	sol30WorkflowPort
	known coreTask.Workflow
	calls []string
}

func (p *sol30WorkflowControls) ListWorkflows(_ context.Context, session string) ([]coreTask.Workflow, error) {
	p.calls = append(p.calls, "list:"+session)
	if session != p.known.SessionID {
		return []coreTask.Workflow{}, p.err
	}
	return []coreTask.Workflow{p.known}, p.err
}

func (p *sol30WorkflowControls) act(kind, id, status string) (coreTask.Workflow, error) {
	p.calls = append(p.calls, kind+":"+id)
	if id != p.known.ID {
		return coreTask.Workflow{}, errors.New("workflow does not exist")
	}
	copy := p.known
	copy.Status = status
	return copy, p.err
}

func (p *sol30WorkflowControls) GetWorkflow(_ context.Context, id string) (coreTask.Workflow, error) {
	return p.act("get", id, p.known.Status)
}

func (p *sol30WorkflowControls) PauseWorkflow(_ context.Context, id string) (coreTask.Workflow, error) {
	return p.act("pause", id, "paused")
}

func (p *sol30WorkflowControls) ResumeWorkflow(_ context.Context, id string) (coreTask.Workflow, error) {
	return p.act("resume", id, "running")
}

func (p *sol30WorkflowControls) CancelWorkflow(_ context.Context, id string) (coreTask.Workflow, error) {
	return p.act("cancel", id, "cancelled")
}

func TestUnitSol30WorkflowActionScopeAndState(t *testing.T) {
	f := unitLoop(t)
	disabled := sol30Request(t, f.m, "POST", "/api/actions/workflow.list", "{}", "", 200)
	if rows, ok := disabled["data"].([]any); !ok || len(rows) != 0 {
		t.Fatalf("disabled workflow list = %v", disabled)
	}
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/actions/workflow.pause", "{}", "", 501), "ACTION_UNSUPPORTED")
	controls := &sol30WorkflowControls{known: coreTask.Workflow{ID: "w-1", SessionID: "quote", Status: "draft"}}
	f.m.taskSvc = controls
	list := sol30Request(t, f.m, "POST", "/api/actions/workflow.list", `{"sessionId":"quote"}`, "", 200)
	rows := list["data"].([]any)
	if len(rows) != 1 || sol30Object(t, rows[0])["id"] != "w-1" {
		t.Fatalf("workflow list = %v", list)
	}
	for _, tc := range []struct{ action, status string }{
		{"get", "draft"}, {"pause", "paused"}, {"resume", "running"}, {"cancel", "cancelled"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			payload := sol30Request(t, f.m, "POST", "/api/actions/workflow."+tc.action, `{"id":"w-1"}`, "", 200)
			data := sol30Object(t, payload["data"])
			if data["id"] != "w-1" || data["status"] != tc.status || data["sessionId"] != "quote" {
				t.Fatalf("workflow %s result = %v", tc.action, data)
			}
		})
	}
	expected := []string{"list:quote", "get:w-1", "pause:w-1", "resume:w-1", "cancel:w-1"}
	if !reflect.DeepEqual(controls.calls, expected) {
		t.Fatalf("workflow operations = %v, want %v", controls.calls, expected)
	}
}

type sol30MemoryPort struct {
	corememory.Service
	search corememory.SearchRequest
	filter corememory.ItemFilter
	items  []corememory.Item
	err    error
}

func (p *sol30MemoryPort) Search(_ context.Context, req corememory.SearchRequest) (corememory.SearchResult, error) {
	p.search = req
	return corememory.SearchResult{Query: req.Query, Items: p.items, Scopes: req.Scopes}, p.err
}

func (p *sol30MemoryPort) Items(_ context.Context, filter corememory.ItemFilter) ([]corememory.Item, error) {
	p.filter = filter
	return p.items, p.err
}

func (p *sol30MemoryPort) Scopes(context.Context) ([]corememory.ScopeInfo, error) {
	return []corememory.ScopeInfo{{Scope: "global", Count: len(p.items)}}, p.err
}

func (p *sol30MemoryPort) Conflicts(context.Context) ([]corememory.Conflict, error) {
	return []corememory.Conflict{{ID: "conflict", Scope: "global", Status: "disputed"}}, p.err
}

func (p *sol30MemoryPort) MemoryEntities(_ context.Context, kind, query string, limit int) ([]map[string]any, error) {
	return []map[string]any{{"kind": kind, "query": query, "limit": limit}}, p.err
}

func (p *sol30MemoryPort) MemoryGraph(_ context.Context, entityID string, depth int) (map[string]any, error) {
	return map[string]any{"entity": entityID, "depth": depth}, p.err
}

func (p *sol30MemoryPort) MemoryPyramid(_ context.Context, entityID string, level int, view string) (map[string]any, error) {
	return map[string]any{"entity": entityID, "level": level, "view": view}, p.err
}

func TestUnitSol30MemoryActionsForwardFiltersAndPreserveProvenance(t *testing.T) {
	f := unitLoop(t)
	memory := &sol30MemoryPort{items: []corememory.Item{
		{ID: "different", Scope: "global"},
		{ID: "picked", Scope: "task:quote", Content: "latest quote", Refs: []string{"message-1"}, CanonicalRefs: []string{"source-1"}},
	}}
	f.m.memory = memory
	call := func(action, body string) any {
		return sol30Request(t, f.m, "POST", "/api/actions/memory."+action, body, "127.0.0.1:1234", 200)["data"]
	}
	search := sol30Object(t, call("search", `{"q":"quote","limit":4}`))
	if search["query"] != "quote" || memory.search.Query != "quote" || memory.search.Limit != 4 ||
		len(search["items"].([]any)) != 2 {
		t.Fatalf("memory search = %v, port request = %+v", search, memory.search)
	}
	call("search", `{"q":"default"}`)
	if memory.search.Limit != 20 || memory.search.Query != "default" {
		t.Fatalf("default search request = %+v", memory.search)
	}
	f.sql.ExpectQuery("SELECT m.id,m.type,m.sub_type AS subType,m.owner_agent AS ownerAgent").WithArgs("picked").
		WillReturnRows(sqlmock.NewRows([]string{"id", "type", "subType", "ownerAgent", "assertion", "attributedTo", "factKey", "content", "canonicalRefs", "source", "authority", "confidence", "status", "version", "layer", "importance", "strength", "validFrom", "validUntil", "kind", "scope", "conflictsWith", "rawRefs", "createdAt", "updatedAt"}).
			AddRow("picked", "semantic", "fact", "reviewer", "fact", "reviewer", "quote", "latest quote", `["source-1"]`, "conversation", "user_confirmed", 0.9, "active", int64(1), int64(1), int64(5), int64(1), int64(1), int64(0), "fact", "task:quote", `[]`, `["message-1"]`, int64(1), int64(2)))
	f.sql.ExpectQuery("SELECT entity_id AS entityId FROM memory_entities WHERE memory_id=").WithArgs("picked").
		WillReturnRows(sqlmock.NewRows([]string{"entityId"}))
	f.sql.ExpectQuery("SELECT version,content,status,created_at AS createdAt FROM memory_item_history").WithArgs("picked").
		WillReturnRows(sqlmock.NewRows([]string{"version", "content", "status", "createdAt"}))
	f.sql.ExpectQuery("SELECT attributed_to AS attributedTo,stance,confidence,source FROM attribution").WithArgs("picked").
		WillReturnRows(sqlmock.NewRows([]string{"attributedTo", "stance", "confidence", "source"}))
	f.sql.ExpectQuery("SELECT id,type,memory_a AS memoryA,memory_b AS memoryB,status,reason,created_at AS createdAt FROM conflicts").WithArgs("picked", "picked").
		WillReturnRows(sqlmock.NewRows([]string{"id", "type", "memoryA", "memoryB", "status", "reason", "createdAt"}))
	data := sol30Object(t, call("get", `{"id":"picked"}`))
	item := sol30Object(t, data["item"])
	if data["id"] != "picked" || item["content"] != "latest quote" || item["scope"] != "task:quote" ||
		!reflect.DeepEqual(item["rawRefs"], []any{"message-1"}) ||
		!reflect.DeepEqual(item["canonicalRefs"], []any{"source-1"}) {
		t.Fatalf("memory provenance or item filters lost: %v", data)
	}
	f.sql.ExpectQuery("SELECT m.id,m.type,m.sub_type AS subType,m.owner_agent AS ownerAgent").WithArgs("absent").
		WillReturnRows(sqlmock.NewRows([]string{"id", "type", "subType", "ownerAgent", "assertion", "attributedTo", "factKey", "content", "canonicalRefs", "source", "authority", "confidence", "status", "version", "layer", "importance", "strength", "validFrom", "validUntil", "kind", "scope", "conflictsWith", "rawRefs", "createdAt", "updatedAt"}))
	missing := sol30Request(t, f.m, "POST", "/api/actions/memory.get", `{"id":"absent"}`, "127.0.0.1:1234", 404)
	sol30ErrorCode(t, missing, "NOT_FOUND")
	for _, tc := range []struct {
		action, raw string
		array       bool
		want        map[string]any
	}{
		{"entities", `{"kind":"person","q":"Al","limit":7}`, true, map[string]any{"kind": "person", "query": "Al", "limit": float64(7)}},
		{"agents", "{}", true, map[string]any{"kind": "agent", "query": "", "limit": float64(50)}},
		{"graph", `{"entityId":"entity-1"}`, false, map[string]any{"entity": "entity-1", "depth": float64(1)}},
		{"pyramid", `{"entityId":"entity-1","level":2,"view":"evidence"}`, false,
			map[string]any{"entity": "entity-1", "level": float64(2), "view": "evidence"}},
		{"traverse", "{}", true, map[string]any{"scope": "global", "count": float64(2)}},
		{"conflicts", "{}", true, map[string]any{"id": "conflict", "status": "disputed"}},
	} {
		t.Run(tc.action, func(t *testing.T) {
			data := call(tc.action, tc.raw)
			if tc.array {
				rows, ok := data.([]any)
				if !ok || len(rows) != 1 {
					t.Fatalf("expected a single result: %v", data)
				}
				data = rows[0]
			}
			payload := sol30Object(t, data)
			for key, expected := range tc.want {
				if payload[key] != expected {
					t.Fatalf("unexpected %s: got %v, want %v in %v", key, payload[key], expected, payload)
				}
			}
		})
	}
	f.sql.ExpectQuery("SELECT m.id,m.type,m.sub_type AS subType,m.owner_agent AS ownerAgent").WithArgs("picked").
		WillReturnError(errors.New("memory store offline"))
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/actions/memory.get", `{"id":"picked"}`, "127.0.0.1:1234", 500), "ACTION_INTERNAL")
}

func TestUnitSol30DisabledMemoryActionsReturnExpectedEmptyShapes(t *testing.T) {
	f := unitLoop(t)
	for _, tc := range []struct {
		name string
		want any
	}{
		{"search", map[string]any{"items": nil, "query": "", "maxChars": float64(0)}},
		{"entities", []any{}},
		{"agents", []any{}},
		{"traverse", []any{}},
		{"conflicts", []any{}},
		{"graph", map[string]any{"nodes": []any{}, "edges": []any{}}},
		{"pyramid", map[string]any{"nodes": []any{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := sol30Request(t, f.m, "POST", "/api/actions/memory."+tc.name, "{}", "", 200)["data"]
			if !reflect.DeepEqual(data, tc.want) {
				t.Fatalf("unavailable memory payload = %#v, want %#v", data, tc.want)
			}
		})
	}
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/actions/memory.get", `{"id":"missing"}`, "", 404), "NOT_FOUND")
}

func sol30FileRows(f loopFixture, session string) {
	f.sql.ExpectQuery("FROM task_artifacts a").WithArgs(session, "session:"+session, "").
		WillReturnRows(sqlmock.NewRows([]string{"id", "task_id", "name", "rel_path", "mime", "size", "created_at", "storage_scope", "workspace_rel_path"}).
			AddRow("deliverable", "t-1", "report.md", "reports/report.md", "text/markdown", 17, 40, "legacy_artifacts", "").
			AddRow("other-scope", "t-2", "private.md", "", "text/markdown", 60, 30, "workspace", "main/conversations/other/tasks/t-2/output/private.md")).
		RowsWillBeClosed()
	f.sql.ExpectQuery("FROM uploads u").WithArgs(session).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "rel_path", "mime", "size", "created_at", "message_id"}).
			AddRow("attachment", "notes.txt", "main/conversations/owner/input/notes.txt", "text/plain", 25, 50, "msg-1")).
		RowsWillBeClosed()
}

func TestUnitSol30FileActionReturnsScopedMetadataAndLinks(t *testing.T) {
	f := unitLoop(t)
	for _, tc := range []struct {
		name, id, kind, wantID, url string
	}{
		{"file.get", "deliverable", "artifact", "file-artifact-deliverable", ""},
		{"file.preview", "file-artifact-deliverable", "artifact", "file-artifact-deliverable", "/api/artifacts/deliverable/content?source=files"},
		{"file.download", "attachment", "upload", "file-upload-attachment", "/api/uploads/attachment"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sol30FileRows(f, "owner")
			payload := sol30Request(t, f.m, "POST", "/api/actions/"+tc.name, sol30JSON(t, map[string]any{
				"sessionId": "owner", "id": tc.id,
			}), "", 200)
			data := sol30Object(t, payload["data"])
			file := data
			if tc.url != "" {
				file = sol30Object(t, data["file"])
				if data["url"] != tc.url {
					t.Fatalf("file link = %v, want %s", data["url"], tc.url)
				}
			}
			if file["id"] != tc.wantID || file["kind"] != tc.kind {
				t.Fatalf("file action projection = %v", file)
			}
		})
	}
	sol30FileRows(f, "owner")
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/actions/file.get", `{"sessionId":"owner","id":"other-scope"}`, "", 404), "FILE_NOT_FOUND")
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/actions/file.session-list", `{"sessionId":"owner","id":"other"}`, "", 403), "VIEW_CROSS_SESSION_DENIED")

	f.sql.ExpectQuery("FROM task_artifacts a").WithArgs("owner", "session:owner", "").
		WillReturnError(errors.New("artifact store offline"))
	errorData := sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/actions/file.get", `{"sessionId":"owner","id":"deliverable"}`, "", 500), "ACTION_INTERNAL")
	if !strings.Contains(errorData["message"].(string), "artifact store offline") {
		t.Fatalf("storage error = %v", errorData)
	}
	f.sql.ExpectQuery("FROM uploads u").WithArgs("owner").
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "rel_path", "mime", "size", "created_at", "message_id"}).
			AddRow("attachment", "notes.txt", "owner/input/notes.txt", "text/plain", 25, 50, "msg-1"))
	uploads := sol30Request(t, f.m, "POST", "/api/actions/file.list", `{"sessionId":"owner","kind":"upload"}`, "", 200)
	data := uploads["data"].([]any)
	if len(data) != 1 || sol30Object(t, data[0])["id"] != "file-upload-attachment" {
		t.Fatalf("upload filter = %v", uploads)
	}
}

func TestUnitSol30SessionDecisionActionProjectsStoredRows(t *testing.T) {
	f := unitLoop(t)
	f.sql.ExpectQuery("FROM decisions ORDER BY created_at DESC").
		WillReturnRows(sqlmock.NewRows([]string{"id", "turn_id", "kind", "payload", "created_at"}).
			AddRow("d-1", "turn-1", "answer", `{"reason":"quote"}`, 123)).
		RowsWillBeClosed()
	decisions := sol30Request(t, f.m, "POST", "/api/actions/session.decisions", "", "127.0.0.1:9104", 200)
	values := decisions["data"].([]any)
	if len(values) != 1 || !reflect.DeepEqual(values[0], map[string]any{"id": "d-1", "turnId": "turn-1",
		"kind": "answer", "payload": `{"reason":"quote"}`, "createdAt": float64(123)}) {
		t.Fatalf("decision projection = %v", decisions)
	}
	f.sql.ExpectQuery("FROM decisions ORDER BY").WillReturnError(errors.New("read unavailable"))
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/actions/session.decisions", "", "127.0.0.1:9104", 500), "ACTION_INTERNAL")
}
