package chat

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func i95ChatRaw(t *testing.T, mux http.Handler, method, path string, body io.Reader, loopback bool, code int) map[string]any {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, body)
	if loopback {
		req.RemoteAddr = "127.0.0.1:50000"
	}
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, req)
	if res.Code != code {
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, res.Code, code, res.Body)
	}
	var data map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &data); err != nil {
		t.Fatalf("%s %s did not return JSON: %s", method, path, res.Body)
	}
	return data
}

func i95ChatAction(t *testing.T, mux *http.ServeMux, name string, args map[string]any) any {
	t.Helper()
	result := fiveHTTP(t, mux, "POST", "/api/actions/"+name, args, http.StatusOK)
	if result["ok"] != true || result["action"] != name {
		t.Fatalf("%s action receipt: %v", name, result)
	}
	return result["data"]
}

func i95ChatObjectAction(t *testing.T, mux *http.ServeMux, name string, args map[string]any) map[string]any {
	t.Helper()
	return sol30Object(t, i95ChatAction(t, mux, name, args))
}

func i95ChatItems(t *testing.T, value any, count int) []any {
	t.Helper()
	items, ok := value.([]any)
	if !ok || len(items) != count {
		t.Fatalf("expected %d objects, got %v", count, value)
	}
	return items
}

func i95ChatSession(t *testing.T, mux *http.ServeMux, parent, title string) string {
	t.Helper()
	row := i95ChatObjectAction(t, mux, "session.create", map[string]any{"parentId": parent, "title": title})
	id := stringArg(row, "id")
	if id == "" || row["title"] != title {
		t.Fatalf("session create: %v", row)
	}
	return id
}

func TestIntegrationI95ActionCatalogueAndSessionChangesThroughDedicatedReaders(t *testing.T) {
	m, mux := generationSite(t)
	list := fiveHTTP(t, mux, "GET", "/api/actions", nil, 200)
	defs := list["actions"].([]any)
	if len(defs) == 0 || list["count"] != float64(len(defs)) {
		t.Fatal(list)
	}
	var described bool
	for _, def := range defs {
		data := sol30Object(t, def)
		if data["name"] == "workflow.start" {
			described = data["risk"] == "R3" && data["confirmation"] == "approval" && data["readOnly"] == false && data["inputSchema"] != nil
		}
		if data["name"] == "chat.correct" {
			t.Fatal("disabled action advertised")
		}
	}
	if !described {
		t.Fatal("workflow approval policy missing from action catalogue")
	}
	detail := sol30Object(t, fiveHTTP(t, mux, "GET", "/api/actions/session.rename", nil, 200)["action"])
	if detail["name"] != "session.rename" || detail["httpRoute"] != "PATCH /api/sessions/{id}" || detail["readOnly"] != false {
		t.Fatal(detail)
	}
	fiveHTTP(t, mux, "GET", "/api/actions/no-such-action", nil, 404)
	debugMux := http.NewServeMux()
	m.debug = true
	m.Register(debugMux)
	route := fiveHTTP(t, debugMux, "GET", "/api/debug/routes", nil, 200)
	routes := route["routes"].([]any)
	seenRoutes := make(map[string]bool, len(routes))
	for _, item := range routes {
		def := sol30Object(t, item)
		key := stringArg(def, "method") + " " + stringArg(def, "pattern")
		if seenRoutes[key] || key == " " {
			t.Fatalf("route discovery duplicate/empty: %q", key)
		}
		seenRoutes[key] = true
	}
	if !seenRoutes["POST /api/chat"] || !seenRoutes["GET /api/ws"] || route["count"] != float64(len(routes)) {
		t.Fatal("route discovery omitted a working conversation route")
	}
	i95ChatRaw(t, debugMux, "GET", "/api/debug/routes", nil, false, 403)

	parent := i95ChatSession(t, mux, "main", "Release notebook")
	child := i95ChatSession(t, mux, parent, "Pending supplier report")
	sibling := i95ChatSession(t, mux, parent, "Separate interview")
	arg := map[string]any{"id": child, "sessionId": child}
	if row := i95ChatObjectAction(t, mux, "session.pin", arg); row["pinned"] != true {
		t.Fatal(row)
	}
	renamed := i95ChatObjectAction(t, mux, "session.rename", map[string]any{"id": child, "title": "Supplier report final"})
	if renamed["title"] != "Supplier report final" {
		t.Fatal(renamed)
	}
	pinned := i95ChatItems(t, i95ChatAction(t, mux, "session.list", map[string]any{"q": "supplier", "pinned": true}), 1)
	if sol30Object(t, pinned[0])["id"] != child {
		t.Fatal(pinned)
	}
	if only := sol30Object(t, i95ChatItems(t, i95ChatAction(t, mux, "session.list", map[string]any{"pinned": true}), 1)[0]); only["id"] != child {
		t.Fatal(only)
	}
	agents, ok := i95ChatAction(t, mux, "agent.list", nil).([]any)
	if !ok {
		t.Fatal("agent directory is not a JSON list")
	}
	var researcher string
	for _, raw := range agents {
		entry := sol30Object(t, raw)
		if entry["id"] == "researcher" {
			researcher = stringArg(entry, "name")
		}
	}
	if item := i95ChatObjectAction(t, mux, "agent.get", map[string]any{"id": "researcher"}); researcher == "" || item["name"] != researcher {
		t.Fatalf("agent directory and detail disagree: %q %v", researcher, item)
	}
	if row := i95ChatObjectAction(t, mux, "agent.set-owner", map[string]any{"id": child, "agentId": "researcher"}); row["ownerAgentId"] != "researcher" {
		t.Fatal(row)
	}
	owner := fiveHTTP(t, mux, "GET", "/api/sessions/"+child+"/owner", nil, 200)
	if owner["ownerAgentId"] != "researcher" || i95ChatObjectAction(t, mux, "session.get", map[string]any{"session": child})["title"] != "Supplier report final" {
		t.Fatal(owner)
	}
	root := sol30Object(t, i95ChatItems(t, i95ChatAction(t, mux, "session.tree", nil), 1)[0])
	notebook := sol30Object(t, i95ChatItems(t, root["children"], 1)[0])
	if root["id"] != "main" || notebook["id"] != parent || notebook["title"] != "Release notebook" {
		t.Fatal(root)
	}
	children := make(map[string]string)
	for _, value := range i95ChatItems(t, notebook["children"], 2) {
		item := sol30Object(t, value)
		children[stringArg(item, "id")] = stringArg(item, "title")
	}
	if children[child] != "Supplier report final" || children[sibling] != "Separate interview" {
		t.Fatal(children)
	}
	i95ChatObjectAction(t, mux, "session.archive", arg)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE id=? AND archived=1 AND pinned=1", 1, child)
	i95ChatObjectAction(t, mux, "session.unarchive", arg)
	if row := i95ChatObjectAction(t, mux, "session.unpin", arg); row["pinned"] != false {
		t.Fatal(row)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE id=? AND archived=0 AND pinned=0 AND title=?", 1, child, "Supplier report final")
	i95ChatExec(t, m, "ALTER TABLE sessions RENAME TO temporarily_unavailable_scope_actions")
	for _, action := range []string{"session.list", "session.owner.get"} {
		if result := fiveHTTP(t, mux, "POST", "/api/actions/"+action, arg, 500); result["data"] != nil {
			t.Fatal(result)
		}
	}
	i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_scope_actions RENAME TO sessions")
	if recovered := i95ChatObjectAction(t, mux, "session.owner.get", arg); recovered["ownerAgentId"] != "researcher" || recovered["sessionId"] != child {
		t.Fatal(recovered)
	}

	for _, req := range []struct {
		name, body, errorCode string
		code                  int
	}{
		{"session.rename", "{", "INVALID_ACTION_ARGS", 400},
		{"session.rename", strings.Repeat(" ", 1<<20) + "{}", "INVALID_ACTION_ARGS", 413},
		{"no-such-action", "{}", "UNKNOWN_ACTION", 404},
		{"chat.correct", "{}", "edit_disabled", 400},
		{"agent.get", `{"id":"retired-role"}`, "UNKNOWN_AGENT", 404},
		{"session.delete", sol30JSON(t, arg), "DENIED_R4", 403},
	} {
		response := i95ChatRaw(t, mux, "POST", "/api/actions/"+req.name, strings.NewReader(req.body), true, req.code)
		sol30ErrorCode(t, response, req.errorCode)
	}
	dry := fiveHTTP(t, mux, "POST", "/api/actions/session.rename", map[string]any{"id": child, "title": "Dry run title", "dry_run": true}, 200)
	if dry["dryRun"] != true || sol30Object(t, dry["data"])["risk"] != "R2" {
		t.Fatal(dry)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE id=? AND title=?", 1, child, "Supplier report final")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.action')='session.rename'", 1, eventlog.TypeActionExecuted)
}

func TestIntegrationWorkflowActionPreservesItsTypedPlan(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Typed workflow owner")
	start := "/api/actions/workflow.start"
	open := func(plan any) string {
		t.Helper()
		request := map[string]any{"sessionId": owner, "title": "Typed workflow", "plan": plan}
		response := fiveHTTP(t, mux, "POST", start, request, 409)
		return stringArg(sol30ErrorCode(t, response, "APPROVAL_REQUIRED"), "approvalId")
	}
	approve := func(id string) map[string]any {
		t.Helper()
		return i95ChatObjectAction(t, mux, "permission.approve", map[string]any{"id": id, "sessionId": owner, "decision": "allow_once"})
	}
	const countWorkflows = "SELECT COUNT(*) FROM workflows WHERE session_id=?"
	toggle := "/api/capabilities/workflow.start"
	p9Request(t, mux, "PUT", toggle, map[string]any{"enabled": false}, 200)
	blocked := fiveHTTP(t, mux, "POST", start, map[string]any{"sessionId": owner, "plan": map[string]any{"title": "Blocked workflow"}}, 403)
	if blocked["code"] != "capability_disabled" {
		t.Fatalf("disabled workflow action produced the wrong response: %v", blocked)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 0, owner)
	assertDeliveryCount(t, m, countWorkflows, 0, owner)
	p9Request(t, mux, "PUT", toggle, map[string]any{"enabled": true}, 200)

	for _, invalid := range []struct {
		plan any
		want string
	}{
		{`{"title":`, "无法解析工作流计划"},
		{true, "plan 必须是 JSON 对象或文本"},
		{map[string]any{"tasks": []any{}}, "工作流至少需要一个任务"},
		{map[string]any{"tasks": []map[string]any{{"title": "Broken dependency", "dependsOn": []string{"absent"}}}}, "依赖不存在"},
	} {
		id := open(invalid.plan)
		failed := approve(id)
		if failed["approvalId"] != id || !strings.Contains(stringArg(failed, "result"), invalid.want) {
			t.Fatalf("invalid plan %+v produced the wrong approval result: %v", invalid.plan, failed)
		}
		assertDeliveryCount(t, m, countWorkflows, 0, owner)
	}
	id := open(map[string]any{"title": "Nested title", "tasks": []map[string]string{{"title": "Typed input task"}}})
	result := approve(id)
	if result["approvalId"] != id {
		t.Fatalf("typed plan did not keep its approval identity: %v", result)
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM workflows w JOIN tasks t ON t.workflow_id=w.id WHERE w.session_id=? AND w.title=? AND t.title=?",
		1, owner, "Typed workflow", "Typed input task")
}

func TestIntegrationI95ActionPermissionWorkflowAndTaskLifecycle(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Workflow owner")
	other := i95ChatSession(t, mux, "main", "Other workflow")
	args := map[string]any{"sessionId": owner, "title": "Review contract"}
	set := func(sessionID, policy string) {
		t.Helper()
		got := i95ChatObjectAction(t, mux, "permission.set", map[string]any{"sessionId": sessionID, "sandbox": "workspace-write", "approval": policy})
		if got["approval"] != policy || got["sessionId"] != sessionID {
			t.Fatal(got)
		}
	}
	const start = "/api/actions/workflow.start"
	set(owner, "never")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", start, args, 403), "DENIED_NEVER")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 0, owner)
	set(owner, "ask")
	openApproval := func(data map[string]any) string {
		t.Helper()
		got := fiveHTTP(t, mux, "POST", start, data, 409)
		detail := sol30ErrorCode(t, got, "APPROVAL_REQUIRED")
		id := stringArg(detail, "approvalId")
		if id == "" {
			t.Fatal(got)
		}
		return id
	}
	denied := openApproval(args)
	body := sol30JSON(t, map[string]any{"sessionId": owner, "id": denied})
	sol30ErrorCode(t, i95ChatRaw(t, mux, "POST", "/api/actions/permission.deny", strings.NewReader(body), false, 403), "HUMAN_DECISION_REQUIRED")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/permission.deny", map[string]any{"sessionId": other, "id": denied}, 404), "APPROVAL_NOT_FOUND")
	if receipt := i95ChatObjectAction(t, mux, "permission.deny", map[string]any{"sessionId": owner, "id": denied}); receipt["approvalId"] != denied || receipt["status"] != "denied" {
		t.Fatal(receipt)
	}
	if state := i95ChatObjectAction(t, mux, "permission.get", map[string]any{"sessionId": other}); state["approval"] == "never" {
		t.Fatalf("second session unexpectedly changed its approval mode: %v", state)
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", start, args, 403), "DENIED")

	args["idempotencyKey"] = "separate-reviewed-workflow"
	approved := openApproval(args)
	i95ChatItems(t, i95ChatAction(t, mux, "permission.approvals", nil), 2)
	record := i95ChatObjectAction(t, mux, "permission.approval.get", map[string]any{"id": approved})
	if record["status"] != "pending" || record["id"] != approved {
		t.Fatal(record)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND session_id=? AND status='pending'", 1, approved, owner)
	receipt := i95ChatObjectAction(t, mux, "permission.approve", map[string]any{"sessionId": owner, "id": approved, "decision": "allow_session"})
	if receipt["status"] != "approved" || receipt["decision"] != "allow_session" {
		t.Fatal(receipt)
	}
	flows := i95ChatItems(t, i95ChatAction(t, mux, "workflow.list", map[string]any{"sessionId": owner}), 1)
	id := stringArg(sol30Object(t, flows[0]), "id")
	i95ChatItems(t, i95ChatAction(t, mux, "workflow.list", map[string]any{"sessionId": other}), 0)
	if wf := i95ChatObjectAction(t, mux, "workflow.get", map[string]any{"id": id}); wf["title"] != args["title"] {
		t.Fatal(wf)
	}
	for _, step := range []struct{ action, expected string }{
		{"workflow.pause", "paused"},
		{"workflow.resume", "running"},
		{"workflow.cancel", "cancelled"},
	} {
		row := i95ChatObjectAction(t, mux, step.action, map[string]any{"id": id})
		if row["status"] != step.expected {
			t.Fatalf("%s: %v", step.action, row)
		}
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE id=? AND session_id=? AND status=?", 1, id, owner, step.expected)
	}
	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_granted_workflow BEFORE INSERT ON workflows
		BEGIN SELECT RAISE(ABORT, 'granted workflow could not be persisted'); END`)
	args["idempotencyKey"] = "granted-workflow-unavailable"
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", start, args, 500), "ACTION_INTERNAL")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 1, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 2, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants WHERE session_id=?", 1, owner)
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_granted_workflow")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", start, args, 500), "ACTION_INTERNAL")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 1, owner)
	args["idempotencyKey"] = "explicit-new-workflow-after-service-recovered"
	granted := i95ChatObjectAction(t, mux, "workflow.start", args)
	grantedID := stringArg(granted, "id")
	if grantedID == "" || grantedID == id || granted["sessionId"] != owner {
		t.Fatal(granted)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE id=? AND session_id=? AND title=?", 1, grantedID, owner, args["title"])
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 2, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants WHERE session_id=?", 1, owner)

	task, err := m.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: owner, Title: "Check references"})
	if err != nil {
		t.Fatal(err)
	}
	taskArgs := map[string]any{"id": task.ID, "sessionId": owner}
	fiveHTTP(t, mux, "POST", "/api/actions/task.get", map[string]any{"id": task.ID, "sessionId": other}, 404)
	item := i95ChatObjectAction(t, mux, "task.get", taskArgs)
	if item["title"] != "Check references" || item["sessionId"] != owner {
		t.Fatal(item)
	}
	if row := i95ChatObjectAction(t, mux, "task.cancel", taskArgs); row["status"] != "cancelled" {
		t.Fatal(row)
	}
	if row := i95ChatObjectAction(t, mux, "task.retry", taskArgs); row["status"] != "queued" {
		t.Fatal(row)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM tasks WHERE id=? AND session_id=? AND status='queued'", 1, task.ID, owner)
}
