package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreaction "simo/internal/core/action"
	"simo/internal/core/eventlog"
	coreSession "simo/internal/core/session"
	coreTask "simo/internal/core/task"
)

func sol30Request(t *testing.T, m *Module, method, path, body, remote string, wantStatus int) map[string]any {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(t.Context())
	if remote != "" {
		request.RemoteAddr = remote
	}
	mux := http.NewServeMux()
	m.Register(mux)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != wantStatus {
		t.Fatalf("%s %s: HTTP %d, want %d: %s", method, path, response.Code, wantStatus, response.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("%s %s: cannot decode response: %v", method, path, err)
	}
	return payload
}

func sol30Object(t *testing.T, value any) map[string]any {
	t.Helper()
	object, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("expected JSON object, got %T %v", value, value)
	}
	return object
}

func sol30ErrorCode(t *testing.T, payload map[string]any, want string) map[string]any {
	t.Helper()
	if payload["ok"] != false {
		t.Fatalf("expected failure response, got %v", payload)
	}
	errorData := sol30Object(t, payload["error"])
	if errorData["code"] != want {
		t.Fatalf("error = %v, want code %s", errorData, want)
	}
	return errorData
}

func TestUnitSol30ActionDiscoveryAndDebugBoundary(t *testing.T) {
	f := unitLoop(t)
	f.m.debug = true
	list := sol30Request(t, f.m, "GET", "/api/actions", "", "", 200)
	actions, ok := list["actions"].([]any)
	if !ok || len(actions) == 0 || list["count"] != float64(len(actions)) {
		t.Fatalf("inconsistent action directory: %v", list)
	}
	seen := make(map[string]map[string]any)
	for _, item := range actions {
		action := sol30Object(t, item)
		name, ok := action["name"].(string)
		if !ok || name == "" || seen[name] != nil {
			t.Fatalf("missing or duplicate action name: %v", action)
		}
		seen[name] = action
	}
	if seen["chat.correct"] != nil {
		t.Fatal("disabled message editing is advertised")
	}
	visible := seen["chat.send_card"]
	if visible["risk"] != "R2" || visible["readOnly"] != false || visible["idempotent"] != false {
		t.Fatalf("unexpected card capabilities: %v", visible)
	}
	describe := sol30Request(t, f.m, "GET", "/api/actions/chat.send_card", "", "", 200)
	action := sol30Object(t, describe["action"])
	schema := sol30Object(t, action["inputSchema"])
	properties := sol30Object(t, schema["properties"])
	fallback := sol30Object(t, properties["fallbackText"])
	if fallback["type"] != "string" || action["toolName"] != coreaction.ToolName("chat.send_card") {
		t.Fatalf("description lost the card fallback input or tool mapping: %v", action)
	}
	missing := sol30Request(t, f.m, "GET", "/api/actions/unknown.action", "", "", 404)
	if missing["code"] != "UNKNOWN_ACTION" {
		t.Fatalf("unknown action: %v", missing)
	}

	remote := sol30Request(t, f.m, "GET", "/api/debug/routes", "", "192.0.2.5:6000", 403)
	if remote["routes"] != nil || remote["allowlist"] != nil {
		t.Fatalf("non-local debug request exposed route data: %v", remote)
	}
	local := sol30Request(t, f.m, "GET", "/api/debug/routes", "", "[::1]:6000", 200)
	routes, ok := local["routes"].([]any)
	if !ok || local["count"] != float64(len(routes)) {
		t.Fatalf("unexpected routes response: %v", local)
	}
	sources := make(map[string]any)
	for _, routeValue := range routes {
		route := sol30Object(t, routeValue)
		key := route["method"].(string) + " " + route["pattern"].(string)
		if _, duplicate := sources[key]; duplicate {
			t.Fatalf("duplicate route %s", key)
		}
		sources[key] = route["source"]
	}
	// This mux mounts chat only. Session routes are registered by their own module.
	if sources["GET /api/sessions"] != nil || sources["GET /api/messages"] != "actions" || sources["GET /api/debug/routes"] != "modules" {
		t.Fatalf("unexpected route sources: %v", sources)
	}
}

func TestUnitSol30ActionHTTPRequestRejectionsAndDryRun(t *testing.T) {
	f := unitLoop(t)
	f.m.perms.set("strict", permissionSettings{Sandbox: sandboxReadOnly, Approval: approvalNever})
	for _, tc := range []struct {
		name, action, body, code string
		status                   int
	}{
		{"unknown", "made.up", "{}", "UNKNOWN_ACTION", 404},
		{"disabled editing", "chat.correct", "{}", "edit_disabled", 400},
		{"malformed", "session.get", "{", "INVALID_ACTION_ARGS", 400},
		{"array", "session.get", "[]", "INVALID_ACTION_ARGS", 400},
		{"oversize", "session.get", strings.Repeat(" ", (1<<20)+1), "INVALID_ACTION_ARGS", 413},
		{"destructive", "session.delete", `{"id":"child"}`, "DENIED_R4", 403},
		{"never policy", "workflow.start", `{"session":"strict"}`, "DENIED_NEVER", 403},
		{"remote approval", "permission.approve", `{"id":"a"}`, "HUMAN_DECISION_REQUIRED", 403},
		{"remote denial", "permission.deny", `{"id":"a"}`, "HUMAN_DECISION_REQUIRED", 403},
		{"card validation mapped", "chat.send_card", "{}", "CARD_FALLBACK_REQUIRED", 400},
		{"known action without implementation", "session.move", `{"id":"child"}`, "ACTION_UNSUPPORTED", 501},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := sol30Request(t, f.m, "POST", "/api/actions/"+tc.action, tc.body, "", tc.status)
			sol30ErrorCode(t, payload, tc.code)
		})
	}
	for _, key := range []string{"dryRun", "dry_run"} {
		payload := sol30Request(t, f.m, "POST", "/api/actions/session.delete", `{"id":"child","`+key+`":true}`, "", 200)
		data := sol30Object(t, payload["data"])
		args := sol30Object(t, data["args"])
		if payload["ok"] != true || payload["dryRun"] != true || data["risk"] != "R4" ||
			payload["action"] != "session.delete" || args["id"] != "child" {
			t.Fatalf("dry run did not preserve planned action and arguments: %v", payload)
		}
	}
	if len(f.events.entries) != 2 || f.events.entries[0].typ != eventlog.TypeActionExecuted || f.events.entries[1].typ != eventlog.TypeActionExecuted {
		t.Fatalf("expected one R4 denial and one never policy denial: %v", f.events.entries)
	}
	denial, ok := f.events.entries[0].data.(map[string]any)
	if !ok || denial["action"] != "session.delete" || denial["risk"] != "R4" ||
		denial["decision"] != "deny" || denial["reason"] != "DENIED_R4" {
		t.Fatalf("R4 denial audit lost its decision context: %#v", f.events.entries[0].data)
	}
	never, ok := f.events.entries[1].data.(map[string]any)
	if !ok || len(never) != 5 || never["sessionId"] != "strict" || never["action"] != "workflow.start" || never["risk"] != "R3" || never["decision"] != "deny" || never["reason"] != "DENIED_NEVER" {
		t.Fatalf("never denial audit lost its decision context: %#v", f.events.entries[1].data)
	}
}

func TestUnitActionR4RefusalFailsClosedWhenAuditAppendFails(t *testing.T) {
	f := unitLoop(t)
	f.events.fail = eventlog.TypeActionExecuted
	payload := sol30Request(t, f.m, http.MethodPost, "/api/actions/session.delete", `{"id":"child"}`, "", http.StatusServiceUnavailable)
	if payload["ok"] != false || payload["code"] != "DENIED_R4_AUDIT_UNAVAILABLE" || !strings.Contains(payload["error"].(string), "拒绝审计") {
		t.Fatalf("audit failure response did not explain fail-closed refusal: %v", payload)
	}
	if len(f.events.entries) != 0 {
		t.Fatalf("failed audit append was reported or duplicated: %v", f.events.entries)
	}
}

type sol30UnreadableBody struct{}

func (sol30UnreadableBody) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestUnitSol30ActionHTTPUnreadableBody(t *testing.T) {
	f := unitLoop(t)
	request := httptest.NewRequest("POST", "/api/actions/session.get", sol30UnreadableBody{})
	response := httptest.NewRecorder()
	f.m.handleActionExecute(response, request)
	var payload map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || response.Code != 400 {
		t.Fatalf("unreadable input: HTTP %d, %s (%v)", response.Code, response.Body.String(), err)
	}
	sol30ErrorCode(t, payload, "INVALID_ACTION_ARGS")
}

type sol30SessionPort struct {
	coreSession.Service
	rows  []coreSession.Session
	calls []string
	err   error
}

func (s *sol30SessionPort) List(context.Context) ([]coreSession.Session, error) {
	return s.rows, s.err
}

func (s *sol30SessionPort) Tree(context.Context) ([]coreSession.Session, error) {
	return []coreSession.Session{{ID: "root", Children: s.rows}}, s.err
}

func (s *sol30SessionPort) Get(_ context.Context, id string) (coreSession.Session, error) {
	s.calls = append(s.calls, "get:"+id)
	if s.err != nil {
		return coreSession.Session{}, s.err
	}
	for _, item := range s.rows {
		if item.ID == id {
			return item, nil
		}
	}
	return coreSession.Session{}, coreSession.ErrNotFound
}

func (s *sol30SessionPort) Create(_ context.Context, parent, title string) (coreSession.Session, error) {
	s.calls = append(s.calls, "create:"+parent)
	return coreSession.Session{ID: "new", ParentID: parent, Title: title}, s.err
}

func (s *sol30SessionPort) Rename(_ context.Context, id, title string) (coreSession.Session, error) {
	s.calls = append(s.calls, "rename:"+id)
	return coreSession.Session{ID: id, Title: title}, s.err
}

type sol30SessionAdmin struct{ *sol30SessionPort }

func (s sol30SessionAdmin) SetPinned(ctx context.Context, id string, pinned bool) (coreSession.Session, error) {
	item, err := s.Get(ctx, id)
	item.Pinned = pinned
	return item, err
}

func (s sol30SessionAdmin) SetOwner(ctx context.Context, id, owner string) (coreSession.Session, error) {
	item, err := s.Get(ctx, id)
	item.OwnerAgentID = owner
	return item, err
}

func (s sol30SessionAdmin) Archive(ctx context.Context, id string) (coreSession.Session, error) {
	item, err := s.Get(ctx, id)
	item.Archived = 1
	return item, err
}

func (s sol30SessionAdmin) Unarchive(ctx context.Context, id string) (coreSession.Session, error) {
	item, err := s.Get(ctx, id)
	item.Archived = 0
	return item, err
}

func TestUnitSol30SessionActionSelectionAndAdministration(t *testing.T) {
	f := unitLoop(t)
	sessions := &sol30SessionPort{rows: []coreSession.Session{
		{ID: "pinned", Title: "Review Quote", Pinned: true},
		{ID: "unpinned", Title: "Review quote"},
		{ID: "different", Title: "Draft", Pinned: true, Archived: 1, OwnerAgentID: "reviewer"},
	}}
	f.m.sessions = sol30SessionAdmin{sessions}
	request := func(name, body string) any {
		payload := sol30Request(t, f.m, "POST", "/api/actions/"+name, body, "", 200)
		if payload["action"] != name || payload["ok"] != true {
			t.Fatalf("unexpected success envelope: %v", payload)
		}
		return payload["data"]
	}

	list := request("session.list", `{"q":"  QUOTE ","pinned":true}`).([]any)
	if len(list) != 1 || sol30Object(t, list[0])["id"] != "pinned" {
		t.Fatalf("combined title/pin filter yielded %v", list)
	}
	tree := request("session.tree", "").([]any)
	root := sol30Object(t, tree[0])
	if root["id"] != "root" || len(root["children"].([]any)) != 3 {
		t.Fatalf("session tree lost child nodes: %v", tree)
	}

	for _, tc := range []struct {
		action, body, key string
		want              any
	}{
		{"session.get", `{"session":"different"}`, "id", "different"},
		{"session.get", `{"session":"different","id":"pinned"}`, "id", "pinned"},
		{"session.create", `{"title":"Draft"}`, "parentId", defaultSessionID},
		{"session.create", `{"parentId":"different","title":"Draft"}`, "parentId", "different"},
		{"session.rename", `{"id":"different","title":"Published"}`, "title", "Published"},
		{"session.pin", `{"sessionId":"unpinned"}`, "pinned", true},
		{"session.unpin", `{"sessionId":"pinned"}`, "pinned", false},
		{"session.archive", `{"id":"unpinned"}`, "archived", float64(1)},
		{"session.unarchive", `{"id":"different"}`, "archived", float64(0)},
		{"session.owner.get", `{"id":"different"}`, "ownerAgentId", "reviewer"},
		{"session.owner.set", `{"id":"different","agentId":"writer"}`, "ownerAgentId", "writer"},
		{"agent.set-owner", `{"id":"different","agentId":"planner"}`, "ownerAgentId", "planner"},
	} {
		t.Run(tc.action+"/"+tc.key, func(t *testing.T) {
			data := sol30Object(t, request(tc.action, tc.body))
			if data[tc.key] != tc.want {
				t.Fatalf("%s = %v, want %v in %v", tc.key, data[tc.key], tc.want, data)
			}
		})
	}
	if len(f.events.entries) != 14 {
		t.Fatalf("expected one audit per successful action, got %d", len(f.events.entries))
	}
	for _, event := range f.events.entries {
		payload := sol30Object(t, event.data)
		if event.typ != eventlog.TypeActionExecuted || payload["source"] != "http" || payload["sessionId"] == "" {
			t.Fatalf("action execution audit lacks source/scope: %+v", event)
		}
	}
	f.m.sessions = sessions
	for _, action := range []string{"session.pin", "session.archive", "session.owner.set"} {
		payload := sol30Request(t, f.m, "POST", "/api/actions/"+action, "{}", "", 501)
		sol30ErrorCode(t, payload, "ACTION_UNSUPPORTED")
	}
	sessions.err = errors.New("session port unavailable")
	for _, action := range []string{"session.list", "session.owner.get"} {
		payload := sol30Request(t, f.m, "POST", "/api/actions/"+action, `{"id":"different"}`, "", 500)
		if got := sol30ErrorCode(t, payload, "ACTION_INTERNAL")["message"]; got != sessions.err.Error() {
			t.Fatalf("error message = %v", got)
		}
	}
}

type sol30WorkflowPort struct {
	coreTask.Service
	coreTask.WorkflowService
	input coreTask.NewWorkflow
	err   error
}

func (p *sol30WorkflowPort) CreateWorkflow(_ context.Context, input coreTask.NewWorkflow) (coreTask.Workflow, error) {
	p.input = input
	return coreTask.Workflow{ID: "wf-1", SessionID: input.SessionID, Title: input.Title, Status: "running"}, p.err
}

func TestUnitSol30ActionWorkflowGrantOrApproval(t *testing.T) {
	for _, tc := range []struct {
		name           string
		grant, fail    bool
		approvalError  bool
		expectedStatus int
	}{
		{name: "grant runs the requested workflow", grant: true, expectedStatus: 200},
		{name: "grant surfaces workflow failure", grant: true, fail: true, expectedStatus: 500},
		{name: "missing grant requests approval", expectedStatus: 409},
		{name: "approval persistence failure still blocks execution", approvalError: true, expectedStatus: 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			port := &sol30WorkflowPort{}
			if tc.fail {
				port.err = errors.New("dispatcher unavailable")
			}
			f.m.taskSvc = port
			const raw = `{"sessionId":"project"}`
			f.sql.ExpectQuery("FROM action_approval_receipts").WithArgs("project", sqlmock.AnyArg()).WillReturnError(sql.ErrNoRows)
			grantQuery := f.sql.ExpectQuery("SELECT 1 FROM approval_grants").
				WithArgs("project", coreaction.ToolName("workflow.start"), "args:"+raw, "args:"+raw, sqlmock.AnyArg(), sqlmock.AnyArg())
			switch {
			case tc.grant:
				grantQuery.WillReturnRows(sqlmock.NewRows([]string{"found"}).AddRow(1))
				f.write("INSERT INTO action_approval_receipts", sqlmock.AnyArg(), sqlmock.AnyArg(), nil, false, true, "Error: "+workflowUnavailableMessage)
				f.write("UPDATE action_approval_receipts SET response_status", tc.expectedStatus, sqlmock.AnyArg(), sqlmock.AnyArg())
			default:
				grantQuery.WillReturnError(sql.ErrNoRows)
				f.sql.ExpectBegin()
				insert := f.sql.ExpectExec("INSERT INTO approvals").WithArgs(
					sqlmock.AnyArg(), coreaction.ToolName("workflow.start"), raw, "pending", "R3",
					sandboxWorkspaceWrite, "project", sqlmock.AnyArg(), sqlmock.AnyArg(),
					"deny_and_pause", []byte(`{"taskId":""}`), "", 0)
				if tc.approvalError {
					insert.WillReturnError(errors.New("approval log unavailable"))
					f.sql.ExpectRollback()
				} else {
					insert.WillReturnResult(sqlmock.NewResult(1, 1))
					f.sql.ExpectExec("INSERT INTO action_approval_receipts").WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), false, true, "Error: "+workflowUnavailableMessage).
						WillReturnResult(sqlmock.NewResult(1, 1))
					f.sql.ExpectCommit()
				}
			}

			payload := sol30Request(t, f.m, "POST", "/api/actions/workflow.start", raw, "127.0.0.1:5100", tc.expectedStatus)
			if tc.grant {
				if port.input.SessionID != "project" || port.input.Title == "" || len(port.input.Tasks) != 1 ||
					port.input.Tasks[0].Key != "main" || port.input.Tasks[0].Title != port.input.Title {
					t.Fatalf("default workflow plan = %+v", port.input)
				}
				if tc.fail {
					sol30ErrorCode(t, payload, "ACTION_INTERNAL")
					if len(f.events.entries) != 0 {
						t.Fatalf("failed action got execution audit: %v", f.events.entries)
					}
					return
				}
				data := sol30Object(t, payload["data"])
				if data["id"] != "wf-1" || data["sessionId"] != "project" || len(f.events.entries) != 1 ||
					f.events.entries[0].typ != eventlog.TypeActionExecuted {
					t.Fatalf("workflow result %v, audit %v", data, f.events.entries)
				}
				return
			}
			code := "APPROVAL_REQUIRED"
			if tc.approvalError {
				code = "APPROVAL_UNAVAILABLE"
			}
			data := sol30ErrorCode(t, payload, code)
			approvalID, _ := data["approvalId"].(string)
			if (!tc.approvalError && !strings.HasPrefix(approvalID, "appr")) ||
				(tc.approvalError && approvalID != "") || data["risk"] != "R3" ||
				port.input.SessionID != "" || len(f.events.entries) != 0 {
				t.Fatalf("approval response %v, workflow %+v, audit %v", data, port.input, f.events.entries)
			}
		})
	}
}
