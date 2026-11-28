package chat

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	corememory "simo/internal/core/memory"
	coresession "simo/internal/core/session"
	coretask "simo/internal/core/task"
)

type workbenchTaskPort struct {
	coretask.Service
	coretask.WorkflowService
}

func (workbenchTaskPort) List(_ context.Context, owner string) ([]coretask.Task, error) {
	if owner != "own" {
		return nil, fmt.Errorf("unexpected list scope %s", owner)
	}
	return []coretask.Task{{ID: "t1", SessionID: owner, Title: "制作报告", Status: "running"}, {ID: "t2", SessionID: owner, Title: "完成的任务", Status: "done"}}, nil
}
func (workbenchTaskPort) Get(_ context.Context, id string) (coretask.Task, error) {
	if id == "t1" {
		return coretask.Task{ID: id, SessionID: "own", Title: "制作报告", Status: "running"}, nil
	}
	if id == "sibling" {
		return coretask.Task{ID: id, SessionID: "another"}, nil
	}
	return coretask.Task{}, fmt.Errorf("unavailable task")
}
func (workbenchTaskPort) ListWorkflows(_ context.Context, id string) ([]coretask.Workflow, error) {
	if id != "own" {
		return nil, fmt.Errorf("unexpected list scope %s", id)
	}
	return []coretask.Workflow{{ID: "w1", SessionID: "own", Title: "排期"}}, nil
}
func (workbenchTaskPort) GetWorkflow(_ context.Context, id string) (coretask.Workflow, error) {
	if id == "w1" {
		return coretask.Workflow{ID: id, SessionID: "own", Title: "排期"}, nil
	}
	if id == "sibling-flow" {
		return coretask.Workflow{ID: id, SessionID: "another"}, nil
	}
	return coretask.Workflow{}, fmt.Errorf("unavailable workflow")
}

type workbenchSessionPort struct{ coresession.Service }

func (workbenchSessionPort) Get(_ context.Context, id string) (coresession.Session, error) {
	if id != "own" {
		return coresession.Session{}, fmt.Errorf("unknown session")
	}
	return coresession.Session{ID: "own", Title: "会话", OwnerAgentID: "worker"}, nil
}

type workbenchMemoryPort struct {
	corememory.Service
	scopes []string
}

func (m *workbenchMemoryPort) Search(_ context.Context, r corememory.SearchRequest) (corememory.SearchResult, error) {
	m.scopes = r.Scopes
	return corememory.SearchResult{Query: r.Query}, nil
}

func TestUnitWorkbenchScopedSources(t *testing.T) {
	memory := &workbenchMemoryPort{}
	m := &Module{taskSvc: workbenchTaskPort{}, sessions: workbenchSessionPort{}, memory: memory}
	for _, tc := range []struct {
		name, selector string
		args           map[string]any
		want           any
	}{
		{"task.list", "items[0].status", map[string]any{"status": []any{"done"}}, "done"},
		{"task.get", "title", map[string]any{"taskId": "t1"}, "制作报告"},
		{"workflow.get", "title", map[string]any{"workflowId": "w1"}, "排期"},
		{"workflow.list", "items[0].id", nil, "w1"},
		{"session.get", "id", map[string]any{"id": "$session"}, "own"},
		{"session.owner.get", "ownerAgentId", nil, "worker"},
		{"memory.search", "query", map[string]any{"q": "资料"}, "资料"},
		{"system.version", "name", map[string]any{"page": "$page"}, "simo"},
	} {
		data := map[string]any{"action": tc.name, "select": tc.selector}
		if tc.args != nil {
			data["args"] = tc.args
		}
		v, err := m.viewData(context.Background(), "own", "view-one", data)
		if err != nil || !reflect.DeepEqual(v, tc.want) {
			t.Errorf("%s want=%+v got=%+v err=%v", tc.name, tc.want, v, err)
		}
	}
	if !reflect.DeepEqual(memory.scopes, []string{"global", "task:t1", "task:t2"}) {
		t.Fatal(memory.scopes)
	}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"task.get", map[string]any{"id": "sibling"}}, {"workflow.get", map[string]any{"id": "sibling-flow"}}, {"session.get", map[string]any{"id": "another"}}, {"task.get", map[string]any{"id": "missing"}}, {"workflow.get", map[string]any{"id": "missing"}}, {"session.decisions", nil}, {"chat.send", nil},
	} {
		d := map[string]any{"action": tc.name}
		if tc.args != nil {
			d["args"] = tc.args
		}
		if _, err := m.viewData(context.Background(), "own", "view-one", d); err == nil {
			t.Errorf("%s granted", tc.name)
		}
	}
	for _, name := range []string{"task.list", "workflow.list", "session.get", "memory.search"} {
		if _, err := (&Module{}).viewData(context.Background(), "own", "view-one", map[string]any{"action": name}); err == nil {
			t.Error(name)
		}
	}
}

func TestIntegrationWorkbenchInteractiveScope(t *testing.T) {
	m, mux := setupWorkbench(t)
	m.taskSvc = workbenchTaskPort{}
	m.sessions = workbenchSessionPort{}
	schema := workbenchSchema()
	bind := func(name string) map[string]any { return map[string]any{"id": name, "action": name} }
	schema["blocks"] = []any{map[string]any{"id": "ops", "type": "action", "actions": []any{bind("task.get"), bind("workflow.get"), bind("session.owner.get")}}}
	schema["equivalence"] = map[string]any{"chatPrompt": "检查任务、工作流和负责人", "actionSequence": []any{map[string]any{"action": "task.get"}, map[string]any{"action": "workflow.get"}, map[string]any{"action": "session.owner.get"}}}
	workbenchRequest(t, mux, "POST", "/api/actions/ui.set_view", map[string]any{"sessionId": "own", "mode": "create", "pageId": "view-ops", "reason": "汇总", "schema": schema}, 200)
	for _, tc := range []struct {
		name, param, id string
		code            int
	}{
		{"task.get", "taskId", "t1", 200}, {"task.get", "id", "sibling", 403}, {"workflow.get", "workflowId", "w1", 200}, {"workflow.get", "id", "sibling-flow", 403}, {"session.owner.get", "id", "own", 200}, {"session.owner.get", "id", "another", 403},
	} {
		w := workbenchRequest(t, mux, "POST", "/api/actions/"+tc.name, map[string]any{"sessionId": "own", tc.param: tc.id, "source": map[string]any{"kind": "view", "pageId": "view-ops", "blockId": "ops", "actionId": tc.name}}, tc.code)
		if tc.code == 200 && w["ok"] != true {
			t.Fatal(w)
		}
	}
}

func TestIntegrationWorkbenchFilesAndActivity(t *testing.T) {
	m, mux := setupWorkbench(t)
	ctx := context.Background()
	err := m.store.Write(ctx, func(tx *sql.Tx) error {
		// task_artifacts belongs to the tasks module. Use only its public columns
		// to combine chat-owned uploads with workspace delivery rows in this fixture.
		for _, q := range []string{
			`CREATE TABLE tasks(id TEXT PRIMARY KEY,session_id TEXT,created_at INTEGER)`,
			`CREATE TABLE task_artifacts(id TEXT,task_id TEXT,name TEXT,rel_path TEXT,mime TEXT,size INTEGER,created_at INTEGER,storage_scope TEXT,workspace_rel_path TEXT,delivery_kind TEXT)`,
			`INSERT INTO uploads(id,session_id,name,rel_path,mime,size,created_at) VALUES ('up','own','说明.txt','own/说明.txt','text/plain',10,100),('else','other','其他.txt','other/其他.txt','text/plain',10,110)`,
			`INSERT INTO tasks VALUES('task-source','own',50)`,
			`INSERT INTO task_artifacts VALUES('report','task-source','核对报告','report.md','text/markdown',20,120,'workspace','main/conversations/own/tasks/task-source/output/报告.md','user_delivery')`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"up", "file-upload-up", "file-artifact-report", "report"} {
		for _, name := range []string{"file.get", "file.preview", "file.download"} {
			r := workbenchRequest(t, mux, http.MethodPost, "/api/actions/"+name, map[string]any{"sessionId": "own", "id": id}, 200)
			if r["data"] == nil {
				t.Fatal(r)
			}
		}
	}
	workbenchRequest(t, mux, "POST", "/api/actions/file.preview", map[string]any{"sessionId": "own", "id": "else"}, 404)
	workbenchRequest(t, mux, "POST", "/api/actions/file.session-list", map[string]any{"sessionId": "own", "id": "other"}, 403)
	files := workbenchRequest(t, mux, "POST", "/api/actions/file.list", map[string]any{"sessionId": "own"}, 200)["data"].([]any)
	if len(files) != 2 {
		t.Fatal(files)
	}
	data, err := m.viewData(ctx, "own", "view-files", map[string]any{"action": "file.list", "args": map[string]any{"kind": "upload"}, "select": "items[0].name"})
	if err != nil || data != "说明.txt" {
		t.Fatal(data, err)
	}
}

type workbenchCreatePort struct {
	coresession.Service
	started chan struct{}
	finish  chan struct{}
	count   int
}

func (p *workbenchCreatePort) Create(_ context.Context, parent, title string) (coresession.Session, error) {
	p.count++
	if p.count == 1 {
		close(p.started)
		<-p.finish
	}
	return coresession.Session{ID: fmt.Sprintf("child-%d", p.count), ParentID: parent, Title: title}, nil
}

func TestIntegrationWorkbenchViewWriteReplay(t *testing.T) {
	m, mux := setupWorkbench(t)
	port := &workbenchCreatePort{started: make(chan struct{}), finish: make(chan struct{})}
	m.sessions = port
	schema := workbenchSchema()
	schema["blocks"] = []any{map[string]any{"id": "form", "type": "form", "actions": []any{map[string]any{"id": "start", "action": "session.create", "args": map[string]any{"title": "$field.title"}}}}}
	schema["equivalence"] = map[string]any{"chatPrompt": "请新建指定会话", "actionSequence": []any{map[string]any{"action": "session.create"}}}
	workbenchRequest(t, mux, "POST", "/api/actions/ui.set_view", map[string]any{"sessionId": "own", "pageId": "view-create-child", "reason": "子会话登记", "schema": schema}, 200)
	body := map[string]any{"sessionId": "own", "title": "待核实", "idempotencyKey": "submit-1", "source": map[string]any{"kind": "view", "pageId": "view-create-child", "blockId": "form", "actionId": "start"}}
	encoded, _ := json.Marshal(body)
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/actions/session.create", bytes.NewReader(encoded)))
		result <- w
	}()
	<-port.started
	pending := workbenchRequest(t, mux, "POST", "/api/actions/session.create", body, 409)
	close(port.finish)
	first := <-result
	if pending["error"].(map[string]any)["code"] != "VIEW_ACTION_PENDING" || first.Code != 200 {
		t.Fatal(pending, first.Body.String())
	}
	newHandler := http.NewServeMux()
	reopened := &Module{store: m.store, sessions: port, perms: newPermissionState()}
	newHandler.HandleFunc("POST /api/actions/{name}", reopened.handleActionExecute)
	replay := workbenchRequest(t, newHandler, "POST", "/api/actions/session.create", body, 200)
	if port.count != 1 || replay["data"].(map[string]any)["id"] != "child-1" {
		t.Fatal(port.count, replay)
	}
	body["title"] = "不同请求"
	conflict := workbenchRequest(t, newHandler, "POST", "/api/actions/session.create", body, 409)
	if port.count != 1 || conflict["error"].(map[string]any)["code"] != "VIEW_REQUEST_CONFLICT" {
		t.Fatal(conflict)
	}
	body["idempotencyKey"] = "submit-2"
	for i := 0; i < 2; i++ {
		workbenchRequest(t, newHandler, "POST", "/api/actions/session.create", body, 200)
	}
	if port.count != 2 {
		t.Fatal(port.count)
	}
}

func TestIntegrationWorkbenchViewReusesApproval(t *testing.T) {
	m, mux := setupWorkbench(t)
	schema := workbenchSchema()
	schema["blocks"] = []any{map[string]any{"id": "jobs", "type": "action", "actions": []any{map[string]any{"id": "run", "action": "workflow.start", "confirm": "risk"}}}}
	schema["equivalence"] = map[string]any{"chatPrompt": "请启动登记的工作流", "actionSequence": []any{map[string]any{"action": "workflow.start"}}}
	workbenchRequest(t, mux, "POST", "/api/actions/ui.set_view", map[string]any{"sessionId": "main", "pageId": "view-jobs", "reason": "排期", "schema": schema}, 200)
	body := map[string]any{"sessionId": "main", "title": "核对进度", "source": map[string]any{"kind": "view", "pageId": "view-jobs", "blockId": "jobs", "actionId": "run"}}
	run := func(code int) map[string]any {
		return workbenchRequest(t, mux, "POST", "/api/actions/workflow.start", body, code)
	}
	first := run(409)["error"].(map[string]any)
	id, _ := first["approvalId"].(string)
	if id == "" {
		t.Fatal(first)
	}
	if again := run(409)["error"].(map[string]any)["approvalId"]; again != id {
		t.Fatal(again)
	}
	// Model the decision/dispatch states persisted by the approvals module. The
	// view must re-read this record; it must never submit a second workflow.
	setStatus := func(status, dispatch, result string) {
		t.Helper()
		if err := m.store.Write(context.Background(), func(tx *sql.Tx) error {
			_, err := tx.Exec(`UPDATE approvals SET status=?,dispatch_state=?,result=? WHERE id=?`, status, dispatch, result, id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	setStatus("approved", "executing", "")
	if code := run(409)["error"].(map[string]any)["code"]; code != "VIEW_ACTION_PENDING" {
		t.Fatal(code)
	}
	setStatus("approved", "done", `{"id":"workflow-recorded"}`)
	if data := run(200)["data"].(map[string]any); data["id"] != "workflow-recorded" {
		t.Fatal(data)
	}
	setStatus("approved", "done", "Error: workflow unavailable")
	if code := run(409)["error"].(map[string]any)["code"]; code != "VIEW_ACTION_FAILED" {
		t.Fatal(code)
	}
	setStatus("denied", "done", "")
	run(403)
	var n int
	if err := m.store.QueryRow(context.Background(), `SELECT count(*) FROM approvals`).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

type workbenchChangingTasks struct {
	workbenchTaskPort
	module *Module
	writes int
	reads  int
	owner  string
}

func (s *workbenchChangingTasks) List(ctx context.Context, session string) ([]coretask.Task, error) {
	s.reads++
	if s.writes > 0 {
		s.writes--
		if err := s.module.store.Write(ctx, func(tx *sql.Tx) error {
			raw, _ := json.Marshal(map[string]any{"sessionId": s.owner})
			_, err := tx.Exec("INSERT INTO events(at,type,payload) VALUES(1,'task.updated',?)", string(raw))
			return err
		}); err != nil {
			return nil, err
		}
	}
	return []coretask.Task{{ID: fmt.Sprintf("read-%d", s.reads), SessionID: session, Title: "已核对"}}, nil
}

func TestIntegrationWorkbenchConsistentRenderSequence(t *testing.T) {
	m, mux := setupWorkbench(t)
	schema := workbenchSchema()
	schema["blocks"] = []any{map[string]any{"id": "tasks", "type": "table", "data": map[string]any{"action": "task.list"}}}
	workbenchRequest(t, mux, "POST", "/api/actions/ui.set_view", map[string]any{"pageId": "view-events", "sessionId": "own", "reason": "建页", "schema": schema}, 200)
	for _, tc := range []struct {
		owner                 string
		writes, reads, status int
	}{
		{"own", 1, 2, 200}, {"own", 2, 2, 409}, {"elsewhere", 3, 1, 200},
	} {
		service := &workbenchChangingTasks{module: m, writes: tc.writes, owner: tc.owner}
		m.taskSvc = service
		result := workbenchRequest(t, mux, "GET", "/api/views/view-events/render-state?sessionId=own", nil, tc.status)
		if service.reads != tc.reads {
			t.Fatal(tc, result, service.reads)
		}
		if tc.status == 200 {
			rows := result["bindings"].([]any)[0].(map[string]any)["data"].([]any)
			if id := rows[0].(map[string]any)["id"]; id != fmt.Sprintf("read-%d", tc.reads) {
				t.Fatal(result)
			}
		} else if result["error"].(map[string]any)["code"] != "VIEW_RENDER_CHANGED" {
			t.Fatal(result)
		}
	}
}
