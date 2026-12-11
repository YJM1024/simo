package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	corememory "simo/internal/core/memory"
	coretask "simo/internal/core/task"
	"simo/internal/modules/memory"
)

func i95ViewSchema(blocks ...any) map[string]any {
	return map[string]any{"schemaVersion": 1, "title": "Release overview", "meta": map[string]any{"createdBy": "user"},
		"layout": map[string]any{"kind": "rows"}, "blocks": blocks}
}

func i95ViewBlock(id, kind string, props map[string]any) map[string]any {
	block := map[string]any{"id": id, "type": kind}
	if props != nil {
		block["props"] = props
	}
	return block
}

func TestIntegrationI95ViewMemoryBindingRefreshesOnlyItsSessionTaskScopes(t *testing.T) {
	site := newFollowupSite(t, nil)
	m, ctx := site.chat, t.Context()
	mux := http.NewServeMux()
	m.Register(mux)
	sessionsModule, ok := m.sessions.(interface{ Register(*http.ServeMux) })
	if !ok {
		t.Fatal("fixture has no HTTP session service")
	}
	sessionsModule.Register(mux)
	owner := i95ChatSession(t, mux, "main", "Review memory")
	other := i95ChatSession(t, mux, "main", "Unrelated memory")
	mem := memory.New(site.store, site.events, m.log)
	if err := site.db.Migrate(ctx, mem.ID(), mem.Migrations()); err != nil {
		t.Fatal(err)
	}
	createTask := func(session, title string) string {
		t.Helper()
		task, err := m.taskSvc.Create(ctx, coretask.NewTask{SessionID: session, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		return task.ID
	}
	owned := "task:" + createTask(owner, "Check partner memo")
	foreign := "task:" + createTask(other, "Check separate memo")
	submit := func(key, scope, content string) string {
		t.Helper()
		written, err := mem.Submit(ctx, corememory.Candidate{Scope: scope, Kind: corememory.KindFact, Key: key,
			Content: content, Authority: corememory.AuthorityUserConfirmed, Source: corememory.SourceUser})
		if err != nil || written.Item.ID == "" {
			t.Fatalf("persist memo %s: %+v (%v)", key, written, err)
		}
		return written.Item.ID
	}
	want := map[string]string{
		submit("partner-summary", owned, "Topaz partner review due Monday"):                   "Topaz partner review due Monday",
		submit("general-schedule", corememory.ScopeGlobal, "Topaz office hours every Friday"): "Topaz office hours every Friday",
	}
	submit("separate-summary", foreign, "Topaz separate team's review due Tuesday")
	const page = "view-scoped-memories"
	schema := i95ViewSchema(map[string]any{"id": "matches", "type": "table", "data": map[string]any{
		"action": "memory.search", "args": map[string]any{"q": "Topaz", "limit": 10},
		"select": "items", "fields": []string{"id", "content"},
	}})
	created := i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": owner, "pageId": page, "schema": schema, "reason": "Review useful exact notes"})
	if created["version"] != float64(1) {
		t.Fatal(created)
	}
	render := func() map[string]any {
		t.Helper()
		response := fiveHTTP(t, mux, "GET", "/api/views/"+page+"/render-state?sessionId="+owner, nil, 200)
		return sol30Object(t, i95ChatItems(t, response["bindings"], 1)[0])
	}
	assertUnavailable := func() {
		t.Helper()
		failed := render()
		if failed["status"] != "failed" || stringArg(failed, "message") == "" || failed["data"] != nil {
			t.Fatal(failed)
		}
	}
	assertAvailable := func() {
		t.Helper()
		binding := render()
		if binding["status"] != "ready" {
			t.Fatal(binding)
		}
		got := make(map[string]string)
		for _, item := range i95ChatItems(t, binding["data"], len(want)) {
			projected := sol30Object(t, item)
			if len(projected) != 2 {
				t.Fatal(projected)
			}
			got[stringArg(projected, "id")] = stringArg(projected, "content")
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("scoped notes %v, want %v", got, want)
		}
	}
	assertUnavailable()
	m.memory = mem
	assertAvailable()
	i95ChatExec(t, m, "ALTER TABLE tasks RENAME TO temporarily_unavailable_scope_tasks")
	assertUnavailable()
	i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_scope_tasks RENAME TO tasks")
	assertAvailable()
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.pageId')=?", 2, eventlog.TypeViewBindingFailed, page)
}

func TestIntegrationI95ViewTimelineKeepsScopedHistoryAndLimitsRenderedRows(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Release review timeline")
	other := i95ChatSession(t, mux, "main", "Separate timeline")
	i95ChatExec(t, m, `WITH RECURSIVE history(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM history WHERE n<105)
		INSERT INTO messages(id,session_id,role,text,at,status,category)
		SELECT printf('release-%03d',n),?,'agent',printf('Checkpoint %d',n),2000+n,'done','progress' FROM history`, owner)
	i95ChatExec(t, m, `INSERT INTO messages(id,session_id,role,text,at,status,category)
		VALUES('separate-review',?,'agent','Separate review',2106,'done','progress')`, other)
	const page = "view-review-timeline"
	fields := []string{"id", "text"}
	timeline := i95ViewBlock("log", "timeline", nil)
	timeline["data"] = map[string]any{"action": "chat.list", "args": map[string]any{"sessionId": "$session"}, "fields": fields,
		"refresh": map[string]any{"on": []string{"view.open", "ws:message.created"}, "maxEverySec": 4}}
	last := i95ViewBlock("latest", "table", nil)
	last["data"] = map[string]any{"action": "chat.list", "args": map[string]any{"limit": 1}, "select": "items[0]", "fields": fields}
	args := map[string]any{"sessionId": owner, "pageId": page, "reason": "Inspect the operational history", "schema": i95ViewSchema(timeline, last)}
	i95ChatObjectAction(t, mux, "ui.set_view", args)
	path := "/api/views/" + page + "/render-state?sessionId=" + owner
	read := func() (map[string]any, map[string]any) {
		t.Helper()
		state := i95ChatItems(t, fiveHTTP(t, mux, "GET", path, nil, 200)["bindings"], 2)
		return sol30Object(t, state[0]), sol30Object(t, state[1])
	}
	verify := func() {
		t.Helper()
		log, preview := read()
		if log["blockId"] != "log" || log["status"] != "ready" || preview["blockId"] != "latest" || preview["status"] != "ready" {
			t.Fatal(log, preview)
		}
		items := i95ChatItems(t, log["data"], 100)
		if head, tail := sol30Object(t, items[0]), sol30Object(t, items[99]); head["id"] != "release-001" || tail["id"] != "release-100" {
			t.Fatal(head, tail)
		}
		if newest := sol30Object(t, preview["data"]); len(newest) != 2 || newest["id"] != "release-105" || newest["text"] != "Checkpoint 105" {
			t.Fatal(newest)
		}
	}
	verify()
	i95ChatExec(t, m, "ALTER TABLE messages RENAME TO temporarily_unavailable_timeline_messages")
	log, preview := read()
	for _, block := range []map[string]any{log, preview} {
		if block["status"] != "failed" || block["data"] != nil || stringArg(block, "message") == "" {
			t.Fatal(block)
		}
	}
	i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_timeline_messages RENAME TO messages")
	verify()
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.pageId')=?", 2, eventlog.TypeViewBindingFailed, page)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_versions WHERE page_id=?", 1, page)
}

func TestIntegrationI95ViewKanbanLimitsCardsAndRunsOnlyDeclaredOwnedTaskAction(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Large existing review board")
	other := i95ChatSession(t, mux, "main", "Independent review board")
	i95ChatExec(t, m, `WITH RECURSIVE backlog(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM backlog WHERE n<501)
		INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at)
		SELECT printf('review-%03d',n),?,printf('Review item %d',n),'review','queued','{}',n,n FROM backlog`, owner)
	foreign, err := m.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: other, Title: "Separate review"})
	if err != nil {
		t.Fatal(err)
	}
	const page = "view-large-review-board"
	board := i95ViewBlock("board", "kanban", map[string]any{"groupBy": "status", "columns": []string{"queued", "cancelled"}})
	board["data"] = map[string]any{"action": "task.list", "args": map[string]any{"status": []string{"queued"}}, "fields": []string{"id", "sessionId", "status"}}
	board["actions"] = []any{map[string]any{"id": "cancel-row", "action": "task.cancel", "confirm": "always"}}
	control := i95ViewBlock("controls", "action", nil)
	control["actions"] = []any{map[string]any{"id": "list-all", "action": "task.list"}}
	schema := i95ViewSchema(board, control)
	schema["equivalence"] = map[string]any{"chatPrompt": "List work items and cancel a selected obsolete review on confirmation"}
	i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": owner, "pageId": page, "schema": schema, "reason": "Review existing work"})
	render := func(first, last string) {
		t.Helper()
		state := fiveHTTP(t, mux, "GET", "/api/views/"+page+"/render-state?sessionId="+owner, nil, 200)
		column := sol30Object(t, i95ChatItems(t, state["bindings"], 2)[0])
		cards := i95ChatItems(t, column["data"], 500)
		if column["status"] != "ready" || sol30Object(t, cards[0])["id"] != first || sol30Object(t, cards[499])["id"] != last {
			t.Fatal(column["status"], cards[0], cards[499])
		}
		for _, card := range cards {
			row := sol30Object(t, card)
			if row["sessionId"] != owner || row["status"] != "queued" {
				t.Fatal(row)
			}
		}
	}
	render("review-001", "review-500")
	list := map[string]any{"sessionId": owner, "source": map[string]any{"kind": "view", "pageId": page, "blockId": "controls", "actionId": "list-all"}}
	all := i95ChatItems(t, i95ChatAction(t, mux, "task.list", list), 501)
	if sol30Object(t, all[500])["id"] != "review-501" {
		t.Fatal(all[500])
	}
	cancel := map[string]any{"sessionId": owner, "id": foreign.ID, "idempotencyKey": "remove-one-row",
		"source": map[string]any{"kind": "view", "pageId": page, "blockId": "board", "actionId": "cancel-row"}}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/task.cancel", cancel, 403), "VIEW_CROSS_SESSION_DENIED")
	cancel["sessionId"] = other
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/task.cancel", cancel, 403), "VIEW_CROSS_SESSION_DENIED")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_action_receipts WHERE page_id=?", 0, page)
	cancel["sessionId"] = owner
	cancel["id"] = "review-001"
	for range 2 {
		if row := i95ChatObjectAction(t, mux, "task.cancel", cancel); row["id"] != "review-001" || row["status"] != "cancelled" {
			t.Fatal(row)
		}
	}
	render("review-002", "review-501")
	i95ChatObjectAction(t, mux, "ui.delete_view", map[string]any{"pageId": page, "sessionId": owner, "baseVersion": 1})
	cancel["id"], cancel["idempotencyKey"] = "review-002", "retired-board-action"
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/task.cancel", cancel, 410), "VIEW_DELETED")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM tasks WHERE id='review-002' AND status='queued' AND session_id=?", 1, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM tasks WHERE id=? AND session_id=? AND status=?", 1, foreign.ID, other, foreign.Status)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_action_receipts WHERE page_id=?", 1, page)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.action')='task.cancel' AND json_extract(payload,'$.source.pageId')=?", 1, eventlog.TypeActionExecuted, page)
}

func TestIntegrationI95ViewBindingsResolveOwnPageAndRejectGlobalDataSource(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Scoped status screen")
	other := i95ChatSession(t, mux, "main", "Independent status")
	otherSchedule := sol30Object(t, fiveHTTP(t, mux, "POST", "/api/schedules", map[string]any{"sessionId": other, "title": "Separate reminder",
		"triggerType": "interval", "triggerExpr": "3600", "prompt": "Review the separate ticket"}, 201)["schedule"])
	if otherSchedule["sessionId"] != other {
		t.Fatal(otherSchedule)
	}
	const page = "view-scoped-status-screen"
	task, err := m.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: owner, Title: "Review attached details"})
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := m.workflowService().CreateWorkflow(t.Context(), coretask.NewWorkflow{SessionID: owner,
		Title: "Review new request", Tasks: []coretask.NewWorkflowTask{{Key: "review", Title: "Read request"}}})
	if err != nil {
		t.Fatal(err)
	}
	makeBinding := func(id, action string, input map[string]any) map[string]any {
		return map[string]any{"id": id, "type": "table", "data": map[string]any{"action": action, "args": input}}
	}
	pageState := makeBinding("page", "ui.get_view", map[string]any{"pageId": "$page"})
	schema := i95ViewSchema(pageState, makeBinding("task", "task.get", map[string]any{"id": task.ID}),
		makeBinding("flow", "workflow.get", map[string]any{"id": workflow.ID}),
		makeBinding("schedules", "schedule.list", map[string]any{}))
	i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": owner, "pageId": page, "schema": schema, "reason": "Read scoped status"})
	get := func() map[string]map[string]any {
		t.Helper()
		state := fiveHTTP(t, mux, "GET", "/api/views/"+page+"/render-state?sessionId="+owner, nil, 200)
		out := map[string]map[string]any{}
		for _, raw := range i95ChatItems(t, state["bindings"], 4) {
			row := sol30Object(t, raw)
			out[stringArg(row, "blockId")] = row
		}
		if data := sol30Object(t, out["page"]["data"]); out["page"]["status"] != "ready" || data["pageId"] != page || data["sessionId"] != owner {
			t.Fatal(out["page"])
		}
		if out["schedules"]["status"] != "denied" || out["schedules"]["data"] != nil {
			t.Fatal(out["schedules"])
		}
		return out
	}
	assertReady := func(bindings map[string]map[string]any) {
		t.Helper()
		for key, id := range map[string]string{"task": task.ID, "flow": workflow.ID} {
			binding := bindings[key]
			if binding["status"] != "ready" || sol30Object(t, binding["data"])["id"] != id {
				t.Fatal(binding)
			}
		}
	}
	assertReady(get())
	for _, source := range []struct{ table, block string }{{"tasks", "task"}, {"workflows", "flow"}} {
		i95ChatExec(t, m, "ALTER TABLE "+source.table+" RENAME TO temporarily_unavailable_view_source")
		state := get()
		if result := state[source.block]; result["status"] != "failed" || result["data"] != nil {
			t.Fatal(result)
		}
		i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_view_source RENAME TO "+source.table)
	}
	assertReady(get())
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.pageId')=? AND json_extract(payload,'$.blockId')='schedules'", 4, eventlog.TypeViewBindingDenied, page)
}

type i95ViewTaskSnapshotGate struct {
	coretask.Service
	blocked, release chan struct{}
	paused           atomic.Bool
}

func (g *i95ViewTaskSnapshotGate) Get(ctx context.Context, id string) (coretask.Task, error) {
	snapshot, err := g.Service.Get(ctx, id)
	if err == nil && g.paused.CompareAndSwap(false, true) {
		close(g.blocked)
		<-g.release
	}
	return snapshot, err
}

func TestIntegrationI95ViewRenderRechecksServerVersionAndRejectsUnreliableEventSnapshot(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Review operations view")
	tasks := m.taskSvc
	first, err := tasks.Create(t.Context(), coretask.NewTask{SessionID: owner, Title: "Earlier review"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := tasks.Create(t.Context(), coretask.NewTask{SessionID: owner, Title: "Current review"})
	if err != nil {
		t.Fatal(err)
	}
	const page = "view-render-version-proof"
	save := func(target string, base int) map[string]any {
		t.Helper()
		block := i95ViewBlock("work", "table", nil)
		block["data"] = map[string]any{"action": "task.get", "args": map[string]any{"id": target}, "fields": []string{"id", "title"}}
		args := map[string]any{"pageId": page, "sessionId": owner, "schema": i95ViewSchema(block), "reason": "Review live task"}
		if base > 0 {
			args["mode"], args["baseVersion"] = "replace", base
		}
		return args
	}
	i95ChatObjectAction(t, mux, "ui.set_view", save(first.ID, 0))
	path := "/api/views/" + page + "/render-state?sessionId=" + owner
	start := func() (chan *httptest.ResponseRecorder, func()) {
		t.Helper()
		gate := &i95ViewTaskSnapshotGate{Service: tasks, blocked: make(chan struct{}), release: make(chan struct{})}
		m.taskSvc = gate
		release := sync.OnceFunc(func() { close(gate.release) })
		t.Cleanup(release)
		result := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), "GET", path, nil))
			result <- response
		}()
		awaitChatTest(t, gate.blocked, "render reads the real task before checking visual consistency")
		return result, release
	}
	read := func(result <-chan *httptest.ResponseRecorder, status int) map[string]any {
		t.Helper()
		select {
		case response := <-result:
			if response.Code != status {
				t.Fatalf("render status %d, want %d: %s", response.Code, status, response.Body)
			}
			var payload map[string]any
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			return payload
		case <-time.After(3 * time.Second):
			t.Fatal("render did not return after releasing its task data source")
			return nil
		}
	}
	assertCurrent := func(render map[string]any) {
		t.Helper()
		row := sol30Object(t, i95ChatItems(t, render["bindings"], 1)[0])
		data := sol30Object(t, row["data"])
		if render["version"] != float64(2) || row["status"] != "ready" || data["id"] != second.ID || data["title"] != second.Title {
			t.Fatal(render)
		}
	}
	result, resume := start()
	if updated := i95ChatObjectAction(t, mux, "ui.set_view", save(second.ID, 1)); updated["version"] != float64(2) {
		t.Fatal(updated)
	}
	resume()
	assertCurrent(read(result, 200))
	result, resume = start()
	// An ordinary update can make the first binding stale before the journal
	// encounters a damaged event. The retry must still report that damage.
	at := time.Now().UnixMilli()
	i95ChatExec(t, m, `INSERT INTO events(at,type,payload) VALUES(?,?,json_object('sessionId',?,'fixture','render-recheck')),(?,?,?)`,
		at, eventlog.TypeTaskProgress, owner, at, eventlog.TypeTaskProgress, "{")
	resume()
	if failed := read(result, 500); failed["bindings"] != nil || !strings.Contains(stringArg(failed, "error"), "核对渲染版本") {
		t.Fatal(failed)
	}
	i95ChatExec(t, m, "DELETE FROM events WHERE type=? AND (payload='{' OR payload=json_object('sessionId',?,'fixture','render-recheck'))", eventlog.TypeTaskProgress, owner)
	assertCurrent(fiveHTTP(t, mux, "GET", path, nil, 200))
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_versions WHERE page_id=?", 2, page)
}

func TestIntegrationI95ViewProjectsOwnedWorkflowTaskAndArtifactData(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "View data owner")
	other := i95ChatSession(t, mux, "main", "Independent page")
	ctx := t.Context()
	create := func(session, name string) coretask.Task {
		t.Helper()
		task, err := m.taskSvc.Create(ctx, coretask.NewTask{SessionID: session, Title: name})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	queued := create(owner, "Owned queued task")
	done := create(owner, "Owned completed task")
	foreign := create(other, "Separate task")
	i95ChatExec(t, m, "UPDATE tasks SET status='done' WHERE id=?", done.ID)
	makeFlow := func(session, title string) coretask.Workflow {
		t.Helper()
		flow, err := m.workflowService().CreateWorkflow(ctx, coretask.NewWorkflow{SessionID: session, Title: title,
			Tasks: []coretask.NewWorkflowTask{{Key: "review", Title: "Review draft"}}})
		if err != nil {
			t.Fatal(err)
		}
		return flow
	}
	workflow, stranger := makeFlow(owner, "Owned workflow"), makeFlow(other, "Separate workflow")
	content := "release notes"
	artifact, err := m.publishDelivery(ctx, owner, "release-notes.txt", "text/plain", strings.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	assetID := "file-artifact-" + artifact.ID
	makeBinding := func(id, action string, args map[string]any, field any) any {
		data := map[string]any{"action": action, "fields": field}
		if args != nil {
			data["args"] = args
		}
		return map[string]any{"id": id, "type": "table", "data": data}
	}
	page := "view-runtime-readers"
	fields := []any{"id", "title"}
	schema := i95ViewSchema(
		makeBinding("queued", "task.list", map[string]any{"sessionId": "$session", "status": []any{queued.Status, false}}, fields),
		makeBinding("mine", "task.get", map[string]any{"taskId": done.ID}, fields),
		makeBinding("not-mine", "task.get", map[string]any{"id": foreign.ID}, fields),
		makeBinding("flow", "workflow.get", map[string]any{"workflowId": workflow.ID}, fields),
		makeBinding("not-flow", "workflow.get", map[string]any{"id": stranger.ID}, fields),
		makeBinding("flows", "workflow.list", nil, fields),
		makeBinding("owner", "session.get", map[string]any{"id": "$session"}, fields),
		makeBinding("other-session", "session.get", map[string]any{"id": other}, fields),
		makeBinding("asset", "file.get", map[string]any{"id": assetID}, []any{"id", "name"}),
		makeBinding("assets", "file.list", map[string]any{"sessionId": "$session"}, []any{"id", "name"}),
	)
	created := i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": owner, "pageId": page, "reason": "Show owned operational data", "schema": schema})
	if created["version"] != float64(1) || stringArg(created, "schemaHash") == "" {
		t.Fatal(created)
	}
	path := "/api/views/" + page + "/render-state?sessionId="
	fiveHTTP(t, mux, "GET", path+other, nil, 403)
	render := fiveHTTP(t, mux, "GET", path+owner, nil, 200)
	got := make(map[string]map[string]any)
	for _, item := range i95ChatItems(t, render["bindings"], 10) {
		binding := sol30Object(t, item)
		got[stringArg(binding, "blockId")] = binding
	}
	for _, expected := range []struct {
		block, id, label, field string
	}{
		{"mine", done.ID, done.Title, "title"}, {"flow", workflow.ID, workflow.Title, "title"},
		{"owner", owner, "View data owner", "title"}, {"asset", assetID, "release-notes.txt", "name"},
	} {
		value := sol30Object(t, got[expected.block]["data"])
		if got[expected.block]["status"] != "ready" || len(value) != 2 || value["id"] != expected.id || value[expected.field] != expected.label {
			t.Fatalf("binding %s has the wrong durable projection: %v", expected.block, got[expected.block])
		}
	}
	for _, key := range []string{"not-mine", "not-flow", "other-session"} {
		if got[key]["status"] != "denied" || got[key]["data"] != nil {
			t.Fatalf("unexpected foreign data in %s: %v", key, got[key])
		}
	}
	queuedIDs := make(map[string]bool)
	for _, row := range i95ChatItems(t, got["queued"]["data"], 2) {
		task := sol30Object(t, row)
		if len(task) != 2 {
			t.Fatal(task)
		}
		queuedIDs[stringArg(task, "id")] = true
	}
	if !queuedIDs[queued.ID] || !queuedIDs[workflow.Tasks[0].ID] || queuedIDs[done.ID] {
		t.Fatal(queuedIDs)
	}
	if flow := sol30Object(t, i95ChatItems(t, got["flows"]["data"], 1)[0]); flow["id"] != workflow.ID {
		t.Fatal(flow)
	}
	if asset := sol30Object(t, i95ChatItems(t, got["assets"]["data"], 1)[0]); asset["id"] != assetID {
		t.Fatal(asset)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.pageId')=?", 3, eventlog.TypeViewBindingDenied, page)
	for _, action := range []string{"file.preview", "file.download"} {
		actual := i95ChatObjectAction(t, mux, action, map[string]any{"sessionId": owner, "id": artifact.ID})
		if !strings.HasSuffix(stringArg(actual, "url"), "/content") && !strings.Contains(stringArg(actual, "url"), "/content?") {
			t.Fatalf("asset %s did not resolve an artifact URL: %v", action, actual)
		}
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/file.get", map[string]any{"sessionId": other, "id": artifact.ID}, 404), "FILE_NOT_FOUND")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/file.session-list", map[string]any{"sessionId": other, "id": owner}, 403), "VIEW_CROSS_SESSION_DENIED")
}

func TestIntegrationI95ViewStructuralChangesRollbackAndRejectedBatches(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Workbench writer")
	other := i95ChatSession(t, mux, "main", "Unrelated workbench")
	const page = "view-structural-edits"
	check := i95ViewBlock("check", "action", nil)
	check["actions"] = []any{map[string]any{"id": "health", "action": "system.health"}}
	schema := i95ViewSchema(i95ViewBlock("summary", "text", map[string]any{"text": "Summary now"}), check)
	schema["layout"] = map[string]any{"kind": "grid", "columns": 4, "areas": []any{
		map[string]any{"block": "summary", "span": 3}, map[string]any{"block": "check", "span": 1}}}
	schema["equivalence"] = map[string]any{"chatPrompt": "Check runtime health"}
	i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": owner, "pageId": page, "reason": "initial", "schema": schema})
	patch := func(ops any) map[string]any {
		return map[string]any{"sessionId": owner, "pageId": page, "mode": "patch", "reason": "change disposition", "baseVersion": 1, "patch": ops}
	}
	operations := func(items ...any) map[string]any { return map[string]any{"ops": items} }
	for _, item := range []any{
		"not an object", operations(),
		operations(map[string]any{"op": "replace_blocks", "blocks": false}),
		operations(map[string]any{"op": "set_block_props", "blockId": "retired-block"}),
		operations(map[string]any{"op": "set_block_actions", "blockId": "retired-block"}),
		operations(map[string]any{"op": "add_block", "block": "not a block"}),
		operations(map[string]any{"op": "add_block", "after": "retired-block", "block": i95ViewBlock("new", "text", nil)}),
		operations(map[string]any{"op": "remove_block", "blockId": "retired-block"}),
		operations(map[string]any{"op": "recalculate"}),
	} {
		sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/ui.set_view", patch(item), 400), "VIEW_SCHEMA_INVALID")
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_versions WHERE page_id=?", 1, page)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.pageId')=?", 1, eventlog.TypeViewUpdated, page)

	add := patch(operations(
		map[string]any{"op": "set_block_props", "blockId": "summary", "props": map[string]any{"text": "Updated summary"}},
		map[string]any{"op": "set_block_actions", "blockId": "check", "actions": []any{map[string]any{"id": "version", "action": "system.version"}}},
		map[string]any{"op": "add_block", "after": "summary", "block": i95ViewBlock("details", "text", nil)},
	))
	if saved := i95ChatObjectAction(t, mux, "ui.set_view", add); saved["version"] != float64(2) {
		t.Fatal(saved)
	}
	if replay := i95ChatObjectAction(t, mux, "ui.set_view", add); replay["version"] != float64(2) || replay["idempotent"] != true {
		t.Fatal(replay)
	}
	read := func() map[string]any {
		t.Helper()
		return sol30Object(t, fiveHTTP(t, mux, "GET", "/api/views/"+page+"?sessionId="+owner, nil, 200)["schema"])
	}
	edited := read()
	blocks := i95ChatItems(t, edited["blocks"], 3)
	areas := i95ChatItems(t, sol30Object(t, edited["layout"])["areas"], 3)
	if sol30Object(t, blocks[1])["id"] != "details" || sol30Object(t, areas[0])["span"] != float64(3) ||
		sol30Object(t, areas[1])["block"] != "details" || sol30Object(t, areas[2])["block"] != "check" {
		t.Fatalf("geometry no longer agrees with saved blocks: %v %v", blocks, areas)
	}
	second := patch(operations(
		map[string]any{"op": "remove_block", "blockId": "details"},
		map[string]any{"op": "replace_blocks", "blocks": []any{i95ViewBlock("summary", "text", map[string]any{"text": "Text only"})}},
	))
	second["baseVersion"] = 2
	if updated := i95ChatObjectAction(t, mux, "ui.set_view", second); updated["version"] != float64(3) {
		t.Fatal(updated)
	}
	current := read()
	if area := sol30Object(t, i95ChatItems(t, sol30Object(t, current["layout"])["areas"], 1)[0]); area["block"] != "summary" || area["span"] != float64(3) {
		t.Fatal(area)
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/ui.view.rollback", map[string]any{"sessionId": owner, "pageId": page,
		"baseVersion": 3, "targetVersion": 0, "reason": "bad version"}, 400), "VIEW_SCHEMA_INVALID")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/ui.view.rollback", map[string]any{"sessionId": owner, "pageId": page,
		"baseVersion": 3, "targetVersion": 10, "reason": "missing version"}, 404), "VIEW_NOT_FOUND")
	rollback := i95ChatObjectAction(t, mux, "ui.view.rollback", map[string]any{"sessionId": owner, "pageId": page,
		"baseVersion": 3, "targetVersion": 1, "reason": "restore honest summary"})
	if rollback["version"] != float64(4) || !reflect.DeepEqual(read()["blocks"], deepCopyMap(schema)["blocks"]) {
		t.Fatal(rollback)
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/ui.set_view", add, 409), "VIEW_BASE_CONFLICT")
	duplicate := i95ViewSchema(i95ViewBlock("renamed", "text", map[string]any{"text": "Unrelated replacement"}))
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/ui.set_view", map[string]any{"sessionId": owner, "pageId": page, "schema": duplicate, "reason": "Reusing the page address"}, 409), "VIEW_BASE_CONFLICT")
	if existing := read(); !reflect.DeepEqual(existing["blocks"], deepCopyMap(schema)["blocks"]) {
		t.Fatal(existing)
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/ui.delete_view", map[string]any{"sessionId": other, "pageId": page}, 403), "VIEW_CROSS_SESSION_DENIED")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/ui.delete_view", map[string]any{"sessionId": owner, "pageId": page, "baseVersion": 1}, 409), "VIEW_BASE_CONFLICT")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_versions WHERE page_id=?", 4, page)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_pages WHERE id=? AND session_id=? AND status='active' AND current_version=4", 1, page, owner)
}

func TestIntegrationI95ViewRejectsInvalidBindingsAndLayoutBeforeVersionWrite(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Valid layout")
	const page = "view-rejected-layout"
	base := func() map[string]any {
		return i95ViewSchema(i95ViewBlock("info", "text", map[string]any{"text": "Reference report"}))
	}
	withBlock := func(fields map[string]any) func(map[string]any) {
		return func(schema map[string]any) {
			block := i95ViewBlock("info", "action", nil)
			for key, value := range fields {
				block[key] = value
			}
			schema["blocks"] = []any{block}
			schema["equivalence"] = map[string]any{"chatPrompt": "Summarize the report"}
		}
	}
	bind := func(data map[string]any) func(map[string]any) { return withBlock(map[string]any{"data": data}) }
	many := func(n int) []any {
		result := make([]any, 0, n)
		for i := range n {
			result = append(result, i95ViewBlock("line-"+strconv.Itoa(i), "text", map[string]any{"text": "Readable report line"}))
		}
		return result
	}
	for _, bad := range []struct {
		name, code string
		alter      func(map[string]any)
	}{
		{"newer schema version", "VIEW_SCHEMA_VERSION_UNSUPPORTED", func(s map[string]any) { s["schemaVersion"] = 2 }},
		{"empty blocks", "VIEW_SCHEMA_INVALID", func(s map[string]any) { s["blocks"] = []any{} }},
		{"undefined top-level preference", "VIEW_UNKNOWN_FIELD", func(s map[string]any) { s["fontScale"] = 2 }},
		{"layout scalar", "VIEW_SCHEMA_INVALID", func(s map[string]any) { s["layout"] = "rows" }},
		{"layout too wide", "VIEW_LIMIT_EXCEEDED", func(s map[string]any) { s["layout"] = map[string]any{"kind": "grid", "columns": 13} }},
		{"wrong layout kind", "VIEW_SCHEMA_INVALID", func(s map[string]any) { s["layout"] = map[string]any{"kind": "lanes"} }},
		{"wrong meta shape", "VIEW_SCHEMA_INVALID", func(s map[string]any) { s["meta"] = "user" }},
		{"wrong meta kind", "VIEW_SCHEMA_INVALID", func(s map[string]any) { s["meta"] = map[string]any{"createdBy": "runtime"} }},
		{"too many blocks", "VIEW_LIMIT_EXCEEDED", func(s map[string]any) { s["blocks"] = many(201) }},
		{"too many bytes", "VIEW_LIMIT_EXCEEDED", func(s map[string]any) { s["title"] = strings.Repeat("a", 257<<10) }},
		{"block scalar", "VIEW_SCHEMA_INVALID", func(s map[string]any) { s["blocks"] = []any{"info"} }},
		{"layout areas shape", "VIEW_SCHEMA_INVALID", func(s map[string]any) { s["layout"] = map[string]any{"kind": "grid", "areas": 1} }},
		{"layout area limit", "VIEW_LIMIT_EXCEEDED", func(s map[string]any) { s["layout"] = map[string]any{"kind": "grid", "areas": make([]any, 201)} }},
		{"layout missing area", "VIEW_SCHEMA_INVALID", func(s map[string]any) { s["layout"] = map[string]any{"kind": "grid", "areas": []any{}} }},
		{"layout unknown area", "VIEW_SCHEMA_INVALID", func(s map[string]any) {
			s["layout"] = map[string]any{"kind": "grid", "areas": []any{map[string]any{"block": "missing"}}}
		}},
		{"block props shape", "VIEW_SCHEMA_INVALID", withBlock(map[string]any{"props": true})},
		{"unsupported visual override", "VIEW_UNSAFE_CONTENT", withBlock(map[string]any{"props": map[string]any{"style": "plain"}})},
		{"unsupported interaction prop", "VIEW_UNSAFE_CONTENT", withBlock(map[string]any{"props": map[string]any{"onFocus": "show message"}})},
		{"unresolved text template", "VIEW_UNSAFE_CONTENT", withBlock(map[string]any{"props": map[string]any{"text": "Review {{customer}} notes"}})},
		{"unknown block type", "VIEW_UNKNOWN_BLOCK", withBlock(map[string]any{"type": "accordion"})},
		{"unknown block preference", "VIEW_UNKNOWN_FIELD", withBlock(map[string]any{"fontScale": 2})},
		{"binding shape", "VIEW_SCHEMA_INVALID", withBlock(map[string]any{"data": []any{}})},
		{"action container shape", "VIEW_SCHEMA_INVALID", withBlock(map[string]any{"actions": map[string]any{}})},
		{"action shape", "VIEW_SCHEMA_INVALID", withBlock(map[string]any{"actions": []any{"system.health"}})},
		{"action does not exist", "VIEW_ACTION_UNKNOWN", withBlock(map[string]any{"actions": []any{map[string]any{"id": "check", "action": "retired.read"}}})},
		{"missing action ID", "VIEW_SCHEMA_INVALID", withBlock(map[string]any{"actions": []any{map[string]any{"action": "system.health"}}})},
		{"reduce workflow confirmation", "VIEW_ACTION_NOT_ALLOWED", withBlock(map[string]any{"actions": []any{map[string]any{"id": "start", "action": "workflow.start", "confirm": "none"}}})},
		{"invalid confirmation", "VIEW_SCHEMA_INVALID", withBlock(map[string]any{"actions": []any{map[string]any{"id": "read", "action": "system.health", "confirm": "later"}}})},
		{"action incompatible with plain text", "VIEW_ACTION_NOT_ALLOWED", withBlock(map[string]any{"type": "text", "actions": []any{map[string]any{"id": "read", "action": "system.health"}}})},
		{"action unavailable as data source", "VIEW_ACTION_UNKNOWN", bind(map[string]any{"action": "retired.summary"})},
		{"data source writes state", "VIEW_BINDING_INVALID", bind(map[string]any{"action": "task.cancel"})},
		{"selector must be structural", "VIEW_BINDING_INVALID", bind(map[string]any{"action": "task.list", "select": "items[*]"})},
		{"field list is not an object", "VIEW_BINDING_INVALID", bind(map[string]any{"action": "task.list", "fields": "title"})},
		{"field list rejects nested paths", "VIEW_BINDING_INVALID", bind(map[string]any{"action": "task.list", "fields": []any{"title.text"}})},
		{"data args type", "VIEW_BINDING_INVALID", bind(map[string]any{"action": "task.list", "args": []any{}})},
		{"event list malformed", "VIEW_BINDING_INVALID", bind(map[string]any{"action": "task.list", "refresh": map[string]any{"on": "view.open"}})},
		{"event not supported", "VIEW_BINDING_INVALID", bind(map[string]any{"action": "task.list", "refresh": map[string]any{"on": []any{"view.timer"}}})},
		{"refresh type", "VIEW_BINDING_INVALID", bind(map[string]any{"action": "task.list", "refresh": false})},
		{"non-positive refresh", "VIEW_BINDING_INVALID", bind(map[string]any{"action": "task.list", "refresh": map[string]any{"maxEverySec": 0}})},
		{"fractional refresh", "VIEW_BINDING_INVALID", bind(map[string]any{"action": "task.list", "refresh": map[string]any{"maxEverySec": 2.2}})},
		{"unknown refresh parameter", "VIEW_UNKNOWN_FIELD", bind(map[string]any{"action": "task.list", "refresh": map[string]any{"interval": 2}})},
		{"image missing alt", "VIEW_SCHEMA_INVALID", withBlock(map[string]any{"type": "image", "props": map[string]any{"src": "artifact:release"}})},
		{"image references an unregistered file", "VIEW_UNSAFE_CONTENT", withBlock(map[string]any{"type": "image", "props": map[string]any{"src": "cover.png", "alt": "Project cover"}})},
		{"unsupported timeline count", "VIEW_LIMIT_EXCEEDED", withBlock(map[string]any{"type": "timeline", "props": map[string]any{"maxItems": 101}})},
		{"too many columns", "VIEW_LIMIT_EXCEEDED", withBlock(map[string]any{"type": "table", "props": map[string]any{"columns": make([]any, 13)}})},
		{"too much data in text block", "VIEW_LIMIT_EXCEEDED", withBlock(map[string]any{"type": "text", "props": map[string]any{"text": strings.Repeat("Note ", 1660)}})},
		{"too much data in markdown block", "VIEW_LIMIT_EXCEEDED", withBlock(map[string]any{"type": "markdown", "props": map[string]any{"markdown": strings.Repeat("* Note\n", 4800)}})},
		{"duplicate user question", "VIEW_LIMIT_EXCEEDED", func(s map[string]any) {
			s["blocks"] = []any{i95ViewBlock("timeline-question", "ask", map[string]any{"question": "Which checkpoint?"}), i95ViewBlock("resource-question", "ask", map[string]any{"question": "Which report?"})}
		}},
		{"oversized question", "VIEW_LIMIT_EXCEEDED", withBlock(map[string]any{"type": "ask", "props": map[string]any{"question": strings.Repeat("请", 301)}})},
		{"question with no choices", "VIEW_LIMIT_EXCEEDED", withBlock(map[string]any{"type": "ask", "props": map[string]any{"options": []any{"only"}}})},
		{"oversized label", "VIEW_LIMIT_EXCEEDED", withBlock(map[string]any{"props": map[string]any{"label": strings.Repeat("a", 41)}})},
	} {
		t.Run(bad.name, func(t *testing.T) {
			schema := base()
			bad.alter(schema)
			got := fiveHTTP(t, mux, "POST", "/api/actions/ui.set_view", map[string]any{
				"sessionId": session, "pageId": page, "reason": "Publish layout", "schema": schema}, 400)
			sol30ErrorCode(t, got, bad.code)
		})
	}
	other := i95ChatSession(t, mux, "main", "Other view scope")
	wrongScope := base()
	bind(map[string]any{"action": "task.list", "args": map[string]any{"sessionId": other}})(wrongScope)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/ui.set_view", map[string]any{
		"sessionId": session, "pageId": page, "reason": "Publish scoped status", "schema": wrongScope}, 403), "VIEW_CROSS_SESSION_DENIED")
	for _, lookup := range []string{"ui.get_view", "ui.delete_view"} {
		sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/"+lookup, map[string]any{"sessionId": session}, 400), "VIEW_SCHEMA_INVALID")
		sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/"+lookup, map[string]any{"sessionId": session, "pageId": page}, 404), "VIEW_NOT_FOUND")
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/ui.delete_view", map[string]any{"sessionId": session, "pageId": page, "baseVersion": "draft"}, 400), "VIEW_SCHEMA_INVALID")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_pages WHERE id=?", 0, page)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_versions WHERE page_id=?", 0, page)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.pageId')=?", 0, eventlog.TypeViewUpdated, page)
	large := i95ViewSchema(many(51)...)
	validated := i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": session, "pageId": page, "reason": "Retain full report", "schema": large})
	warning := i95ChatItems(t, validated["warnings"], 1)[0]
	if text, ok := warning.(string); !ok || !strings.Contains(text, "拆分") || validated["version"] != float64(1) {
		t.Fatal(validated)
	}
	pageData := i95ChatObjectAction(t, mux, "ui.get_view", map[string]any{"sessionId": session, "pageId": page})
	i95ChatItems(t, sol30Object(t, pageData["schema"])["blocks"], 51)
}

func TestIntegrationI95ViewActionReceiptFaultDoesNotRepeatCommittedWorkflowChange(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Operations view owner")
	other := i95ChatSession(t, mux, "main", "Separate operations")
	create := func(scope, title string) coretask.Workflow {
		t.Helper()
		wf, err := m.workflowService().CreateWorkflow(t.Context(), coretask.NewWorkflow{SessionID: scope, Title: title,
			Tasks: []coretask.NewWorkflowTask{{Key: "review", Title: "Review input"}}})
		if err != nil {
			t.Fatal(err)
		}
		return wf
	}
	own, foreign := create(owner, "Owned workflow"), create(other, "Separate workflow")
	const page = "view-operations-approval"
	block := i95ViewBlock("workflow", "action", nil)
	block["actions"] = []any{
		map[string]any{"id": "pause", "action": "workflow.pause"},
		map[string]any{"id": "resume", "action": "workflow.resume"},
		map[string]any{"id": "task-read", "action": "task.get"},
	}
	schema := i95ViewSchema(block)
	schema["equivalence"] = map[string]any{"chatPrompt": "Pause or resume the selected workflow and read its task"}
	i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": owner, "pageId": page, "reason": "Publish workflow controls", "schema": schema})
	request := func(actionID, target, key string) map[string]any {
		return map[string]any{"sessionId": owner, "id": target, "idempotencyKey": key,
			"source": map[string]any{"kind": "view", "pageId": page, "blockId": "workflow", "actionId": actionID}}
	}
	pause := "/api/actions/workflow.pause"
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", pause, request("pause", foreign.ID, "separate-row"), 403), "VIEW_CROSS_SESSION_DENIED")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/task.get", request("task-read", foreign.Tasks[0].ID, "foreign-task"), 403), "VIEW_CROSS_SESSION_DENIED")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_action_receipts WHERE page_id=?", 0, page)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE id=? AND status='running'", 1, foreign.ID)
	read := i95ChatObjectAction(t, mux, "task.get", request("task-read", own.Tasks[0].ID, "own-task"))
	if read["id"] != own.Tasks[0].ID || read["sessionId"] != owner {
		t.Fatal(read)
	}

	args := request("pause", own.ID, "pause-once")
	i95ChatExec(t, m, `CREATE TRIGGER decline_view_claim BEFORE INSERT ON view_action_receipts
		BEGIN SELECT RAISE(ABORT, 'fixture declined action claim'); END`)
	fiveHTTP(t, mux, "POST", pause, args, 500)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE id=? AND status='running'", 1, own.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_action_receipts WHERE page_id=?", 0, page)
	i95ChatExec(t, m, "DROP TRIGGER decline_view_claim")
	i95ChatExec(t, m, `CREATE TRIGGER decline_view_result BEFORE UPDATE ON view_action_receipts
		BEGIN SELECT RAISE(ABORT, 'fixture declined result publication'); END`)
	failed := fiveHTTP(t, mux, "POST", pause, args, 500)
	if !strings.Contains(stringArg(failed, "error"), "先核对页面") {
		t.Fatal(failed)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE id=? AND status='paused'", 1, own.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_action_receipts WHERE page_id=? AND response_status=0", 1, page)
	i95ChatExec(t, m, "DROP TRIGGER decline_view_result")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", pause, args, 409), "VIEW_ACTION_PENDING")
	if visible := i95ChatObjectAction(t, mux, "workflow.get", map[string]any{"id": own.ID}); visible["status"] != "paused" {
		t.Fatal(visible)
	}
	resume := request("resume", own.ID, "resume-once")
	if visible := i95ChatObjectAction(t, mux, "workflow.resume", resume); visible["status"] != "running" {
		t.Fatal(visible)
	}
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.action')='workflow.pause'
		AND json_extract(payload,'$.source.pageId')=?`, 1, eventlog.TypeActionExecuted, page)
}

func TestIntegrationI95ViewCanRetryAfterApprovalInsertFailsAndReplaysCompletedAction(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Workflow review panel")
	const page = "view-approval-retry"
	block := i95ViewBlock("workflow", "action", nil)
	block["actions"] = []any{map[string]any{"id": "start", "action": "workflow.start", "confirm": "risk"}}
	schema := i95ViewSchema(block)
	schema["equivalence"] = map[string]any{"chatPrompt": "Start the requested workflow"}
	i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": session, "pageId": page, "reason": "Publish workflow review", "schema": schema})
	args := map[string]any{"sessionId": session, "title": "Review customer file", "idempotencyKey": "submit-review",
		"source": map[string]any{"kind": "view", "pageId": page, "blockId": "workflow", "actionId": "start"}}
	const path = "/api/actions/workflow.start"
	i95ChatExec(t, m, `CREATE TRIGGER fixture_blocks_view_approval BEFORE INSERT ON approvals
		BEGIN SELECT RAISE(ABORT, 'review receipt storage unavailable'); END`)
	failed := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", path, args, 503), "APPROVAL_UNAVAILABLE")
	if !strings.Contains(stringArg(failed, "message"), "重试") || failed["approvalId"] != nil {
		t.Fatal(failed)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_action_receipts WHERE page_id=?", 0, page)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 0, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, session)
	i95ChatExec(t, m, "DROP TRIGGER fixture_blocks_view_approval")
	queued := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", path, args, 409), "APPROVAL_REQUIRED")
	id := stringArg(queued, "approvalId")
	if id == "" {
		t.Fatal(queued)
	}
	if pending := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", path, args, 409), "APPROVAL_REQUIRED"); pending["approvalId"] != id {
		t.Fatal(pending)
	}
	i95ChatExec(t, m, "ALTER TABLE approvals RENAME TO temporarily_unreadable_view_approval")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", path, args, 409), "VIEW_APPROVAL_UNAVAILABLE")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_action_receipts WHERE page_id=?", 1, page)
	i95ChatExec(t, m, "ALTER TABLE temporarily_unreadable_view_approval RENAME TO approvals")
	if recovered := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", path, args, 409), "APPROVAL_REQUIRED"); recovered["approvalId"] != id {
		t.Fatal(recovered)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=? AND id=? AND status='pending'", 1, session, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, session)
	decision := fiveHTTP(t, mux, "POST", "/api/approvals/"+id+"?sessionId="+session, map[string]any{"decision": "allow_once"}, 200)
	if decision["status"] != "approved" {
		t.Fatal(decision)
	}
	for range 2 {
		if replay := i95ChatObjectAction(t, mux, "workflow.start", args); stringArg(replay, "id") == "" || replay["title"] != args["title"] {
			t.Fatal(replay)
		}
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=? AND id=? AND status='approved'", 1, session, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=? AND title=?", 1, session, args["title"])
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_action_receipts WHERE page_id=?", 1, page)

	// A deferred constraint lets the approval INSERT succeed, then rejects the
	// commit. The HTTP layer cannot infer a safe replay from that failure.
	i95ChatExec(t, m, "CREATE TABLE fixture_approval_parent(id TEXT PRIMARY KEY)")
	i95ChatExec(t, m, `CREATE TABLE fixture_approval_child(parent_id TEXT
		REFERENCES fixture_approval_parent(id) DEFERRABLE INITIALLY DEFERRED)`)
	i95ChatExec(t, m, `CREATE TRIGGER fixture_blocks_view_commit AFTER INSERT ON approvals
		BEGIN INSERT INTO fixture_approval_child(parent_id) VALUES(NEW.id); END`)
	args["title"] = "Review next customer file"
	args["idempotencyKey"] = "ambiguous-review"
	uncertain := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", path, args, 503), "APPROVAL_UNAVAILABLE")
	if !strings.Contains(stringArg(uncertain, "message"), "审批列表核对") || uncertain["approvalId"] != nil {
		t.Fatal(uncertain)
	}
	i95ChatExec(t, m, "DROP TRIGGER fixture_blocks_view_commit")
	if replay := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", path, args, 503), "APPROVAL_UNAVAILABLE"); !reflect.DeepEqual(replay, uncertain) {
		t.Fatal(replay)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 1, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 1, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_action_receipts WHERE page_id=? AND response_status=503", 1, page)
}

func TestIntegrationI95ViewHistoryAndRenderRecoverFromUnavailableStorage(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "View history owner")
	const page = "view-recoverable-storage"
	data := map[string]any{"pageId": page, "sessionId": owner, "reason": "Publish editable notice",
		"schema": i95ViewSchema(i95ViewBlock("notes", "text", map[string]any{"text": "Initial note"}))}
	i95ChatObjectAction(t, mux, "ui.set_view", data)
	path := "/api/views/" + page
	query := "?sessionId=" + owner
	v1 := fiveHTTP(t, mux, "GET", path+"/versions/1"+query, nil, 200)
	if text := sol30Object(t, v1["schema"])["title"]; text != "Release overview" || v1["version"] != float64(1) {
		t.Fatal(v1)
	}
	fiveHTTP(t, mux, "GET", path+"/versions/missing"+query, nil, 404)
	current := fiveHTTP(t, mux, "GET", path+"/render-state"+query, nil, 200)
	i95ChatExec(t, m, "ALTER TABLE view_versions RENAME TO recovery_fixture_view_versions")
	fiveHTTP(t, mux, "GET", path+"/versions"+query, nil, 500)
	fiveHTTP(t, mux, "GET", path+"/versions/1"+query, nil, 500)
	fiveHTTP(t, mux, "GET", path+query, nil, 200)
	i95ChatExec(t, m, "ALTER TABLE recovery_fixture_view_versions RENAME TO view_versions")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_versions WHERE page_id=?", 1, page)
	var snapshot string
	if err := m.store.QueryRow(t.Context(), "SELECT schema_json FROM view_versions WHERE page_id=? AND version=1", page).Scan(&snapshot); err != nil {
		t.Fatal(err)
	}
	i95ChatExec(t, m, "UPDATE view_versions SET schema_json='{' WHERE page_id=? AND version=1", page)
	fiveHTTP(t, mux, "GET", path+"/versions/1"+query, nil, 500)
	i95ChatExec(t, m, "UPDATE view_versions SET schema_json=? WHERE page_id=? AND version=1", snapshot, page)
	i95ChatExec(t, m, "ALTER TABLE events RENAME TO temporary_render_event_storage")
	fiveHTTP(t, mux, "GET", path+"/render-state"+query, nil, 500)
	i95ChatExec(t, m, "ALTER TABLE temporary_render_event_storage RENAME TO events")
	recovered := fiveHTTP(t, mux, "GET", path+"/render-state"+query, nil, 200)
	if recovered["version"] != current["version"] || recovered["asOfSeq"].(float64) < current["asOfSeq"].(float64) ||
		!reflect.DeepEqual(recovered["bindings"], current["bindings"]) {
		t.Fatal(recovered, current)
	}

	i95ChatExec(t, m, "ALTER TABLE view_pages RENAME TO temporary_workspace_view_storage")
	fiveHTTP(t, mux, "GET", "/api/views"+query, nil, 500)
	i95ChatExec(t, m, "ALTER TABLE temporary_workspace_view_storage RENAME TO view_pages")
	if listed := fiveHTTP(t, mux, "GET", "/api/views"+query, nil, 200); listed["total"] != float64(1) {
		t.Fatal(listed)
	}
}

func TestIntegrationI95ViewWritesKeepCurrentSchemaAndHistoryAtomic(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Change review")
	const page = "view-transactional-review"
	const set = "/api/actions/ui.set_view"
	const rollback = "/api/actions/ui.view.rollback"
	const remove = "/api/actions/ui.delete_view"
	const journal = "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.pageId')=?"
	v1 := i95ViewSchema(i95ViewBlock("instructions", "text", map[string]any{"text": "Read source documents"}))
	v1["id"] = page
	create := map[string]any{"sessionId": session, "reason": "Publish first instructions", "schema": v1}
	list := "/api/views?sessionId=" + session
	address := "/api/views/" + page
	i95ChatExec(t, m, `CREATE TRIGGER fixture_blocks_view_version BEFORE INSERT ON view_versions
		BEGIN SELECT RAISE(ABORT, 'unable to persist version'); END`)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", set, create, 500), "ACTION_INTERNAL")
	i95ChatItems(t, fiveHTTP(t, mux, "GET", list, nil, 200)["views"], 0)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_pages WHERE id=?", 0, page)
	assertDeliveryCount(t, m, journal, 0, eventlog.TypeViewUpdated, page)
	i95ChatExec(t, m, "DROP TRIGGER fixture_blocks_view_version")
	if response := i95ChatObjectAction(t, mux, "ui.set_view", create); response["pageId"] != page || response["version"] != float64(1) {
		t.Fatal(response)
	}
	assertVersion := func(version int, title string, versions int) {
		t.Helper()
		current := i95ChatObjectAction(t, mux, "ui.get_view", map[string]any{"sessionId": session, "pageId": page})
		if current["version"] != float64(version) || sol30Object(t, current["schema"])["title"] != title {
			t.Fatal(current)
		}
		i95ChatItems(t, fiveHTTP(t, mux, "GET", address+"/versions?sessionId="+session, nil, 200)["versions"], versions)
		assertDeliveryCount(t, m, journal, versions, eventlog.TypeViewUpdated, page)
	}
	v2 := i95ViewSchema(i95ViewBlock("instructions", "text", map[string]any{"text": "Review findings"}))
	v2["title"] = "Revised change review"
	replace := map[string]any{"sessionId": session, "reason": "Publish revised instructions", "pageId": page, "mode": "replace", "baseVersion": 1, "schema": v2}
	i95ChatExec(t, m, `CREATE TRIGGER fixture_blocks_view_pointer BEFORE UPDATE OF current_version ON view_pages
		BEGIN SELECT RAISE(ABORT, 'unable to update current version'); END`)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", set, replace, 500), "ACTION_INTERNAL")
	assertVersion(1, stringArg(v1, "title"), 1)
	i95ChatExec(t, m, "DROP TRIGGER fixture_blocks_view_pointer")
	i95ChatObjectAction(t, mux, "ui.set_view", replace)
	assertVersion(2, stringArg(v2, "title"), 2)
	back := map[string]any{"sessionId": session, "reason": "Restore original review instructions", "pageId": page, "baseVersion": 2, "targetVersion": 1}
	i95ChatExec(t, m, "ALTER TABLE view_versions RENAME TO temporarily_unreadable_view_versions")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", rollback, back, 500), "ACTION_INTERNAL")
	i95ChatExec(t, m, "ALTER TABLE temporarily_unreadable_view_versions RENAME TO view_versions")
	assertVersion(2, stringArg(v2, "title"), 2)
	if result := i95ChatObjectAction(t, mux, "ui.view.rollback", back); result["version"] != float64(3) {
		t.Fatal(result)
	}
	assertVersion(3, stringArg(v1, "title"), 3)
	drop := map[string]any{"sessionId": session, "pageId": page, "baseVersion": 3, "reason": "Archive finished review"}
	i95ChatExec(t, m, `CREATE TRIGGER fixture_blocks_view_removal BEFORE UPDATE OF status ON view_pages
		WHEN NEW.status='deleted' BEGIN SELECT RAISE(ABORT, 'unable to save view removal'); END`)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", remove, drop, 500), "ACTION_INTERNAL")
	assertVersion(3, stringArg(v1, "title"), 3)
	i95ChatExec(t, m, "DROP TRIGGER fixture_blocks_view_removal")
	if result := i95ChatObjectAction(t, mux, "ui.delete_view", drop); result["pageId"] != page || result["deleted"] != true {
		t.Fatal(result)
	}
	i95ChatItems(t, fiveHTTP(t, mux, "GET", list, nil, 200)["views"], 0)
	fiveHTTP(t, mux, "GET", address+"?sessionId="+session, nil, 410)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_versions WHERE page_id=?", 3, page)
	assertDeliveryCount(t, m, journal, 4, eventlog.TypeViewUpdated, page)
}

func TestIntegrationI95ViewHistoricalSchemaReadErrorsLeaveCurrentVersionUsable(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Historical operator view")
	const page = "view-historical-operator"
	first := i95ViewSchema(i95ViewBlock("review", "text", map[string]any{"text": "Consider the first checklist"}))
	patch := map[string]any{"ops": []any{map[string]any{"op": "set_block_props", "blockId": "review", "props": map[string]any{"text": "Consider the revised checklist"}}}}
	i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": owner, "pageId": page, "schema": first, "reason": "Publish original"})
	update := map[string]any{"sessionId": owner, "pageId": page, "baseVersion": 1, "mode": "patch", "patch": patch, "reason": "Publish revisions"}
	i95ChatObjectAction(t, mux, "ui.set_view", update)
	current := func() {
		t.Helper()
		address := "/api/views/" + page + "/render-state?sessionId=" + owner
		if report := fiveHTTP(t, mux, "GET", address, nil, 200); report["version"] != float64(2) {
			t.Fatal(report)
		}
	}
	const stored = "SELECT schema_json,created_at FROM view_versions WHERE page_id=? AND version=1"
	var original string
	var at int64
	if err := m.store.QueryRow(t.Context(), stored, page).Scan(&original, &at); err != nil {
		t.Fatal(err)
	}
	const set = "/api/actions/ui.set_view"
	const rollback = "/api/actions/ui.view.rollback"
	const updateSchema = "UPDATE view_versions SET schema_json=? WHERE page_id=? AND version=1"
	address := "/api/views/" + page + "/versions"
	list := "/api/views?sessionId=" + owner
	var currentSchema string
	var createdAt int64
	if err := m.store.QueryRow(t.Context(), "SELECT schema_json,created_at FROM view_pages WHERE id=?", page).Scan(&currentSchema, &createdAt); err != nil {
		t.Fatal(err)
	}
	i95ChatExec(t, m, "UPDATE view_pages SET created_at='unreadable page date' WHERE id=?", page)
	if failure := fiveHTTP(t, mux, "GET", list, nil, 500); failure["pages"] != nil {
		t.Fatal(failure)
	}
	i95ChatExec(t, m, "UPDATE view_pages SET created_at=?,schema_json='{' WHERE id=?", createdAt, page)
	fiveHTTP(t, mux, "GET", "/api/views/"+page+"?sessionId="+owner, nil, 500)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/ui.get_view", map[string]any{"sessionId": owner, "pageId": page}, 500), "ACTION_INTERNAL")
	i95ChatExec(t, m, "UPDATE view_pages SET schema_json=? WHERE id=?", currentSchema, page)
	i95ChatExec(t, m, "ALTER TABLE view_pages RENAME TO temporarily_unavailable_view_headers")
	fiveHTTP(t, mux, "GET", "/api/views/"+page+"?sessionId="+owner, nil, 500)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", set, update, 500), "ACTION_INTERNAL")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/ui.delete_view", map[string]any{"sessionId": owner, "pageId": page}, 500), "ACTION_INTERNAL")
	i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_view_headers RENAME TO view_pages")
	current()
	i95ChatExec(t, m, "UPDATE view_versions SET created_at='invalid historical date' WHERE page_id=? AND version=1", page)
	if response := fiveHTTP(t, mux, "GET", address+"?sessionId="+owner, nil, 500); response["versions"] != nil {
		t.Fatal(response)
	}
	i95ChatExec(t, m, "UPDATE view_versions SET created_at=? WHERE page_id=? AND version=1", at, page)
	i95ChatExec(t, m, "ALTER TABLE view_versions RENAME TO original_versions_for_projection")
	i95ChatExec(t, m, `CREATE VIEW view_versions AS SELECT page_id,version,schema_json,created_by,
		CASE WHEN version=1 THEN json_extract('bad historical data','$.stamp') ELSE created_at END AS created_at,
		base_version,reason,schema_hash FROM original_versions_for_projection`)
	if failed := fiveHTTP(t, mux, "GET", address+"?sessionId="+owner, nil, 500); failed["versions"] != nil {
		t.Fatal(failed)
	}
	i95ChatExec(t, m, "DROP VIEW view_versions")
	i95ChatExec(t, m, "ALTER TABLE original_versions_for_projection RENAME TO view_versions")
	back := map[string]any{"sessionId": owner, "pageId": page, "baseVersion": 2, "targetVersion": 1, "reason": "Restore the first checklist"}
	i95ChatExec(t, m, updateSchema, "{", page)
	fiveHTTP(t, mux, "GET", address+"/1?sessionId="+owner, nil, 500)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", rollback, back, 500), "ACTION_INTERNAL")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", set, update, 500), "ACTION_INTERNAL")
	current()
	i95ChatExec(t, m, updateSchema, original, page)
	i95ChatExec(t, m, "ALTER TABLE view_versions RENAME TO temporarily_unavailable_patch_ancestor")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", set, update, 500), "ACTION_INTERNAL")
	current()
	i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_patch_ancestor RENAME TO view_versions")
	if replay := i95ChatObjectAction(t, mux, "ui.set_view", update); replay["idempotent"] != true || replay["version"] != float64(2) {
		t.Fatal(replay)
	}
	if recovered := i95ChatObjectAction(t, mux, "ui.view.rollback", back); recovered["version"] != float64(3) {
		t.Fatal(recovered)
	}
	result := fiveHTTP(t, mux, "GET", address+"/3?sessionId="+owner, nil, 200)
	if result["baseVersion"] != float64(2) || sol30JSON(t, result["schema"]) != original {
		t.Fatal(result)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_versions WHERE page_id=?", 3, page)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.pageId')=?`, 3, eventlog.TypeViewUpdated, page)
}

func TestIntegrationI95ViewListDoesNotReturnPartialCatalogAfterRuntimeReadError(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Restored dashboard catalog")
	for i, page := range []string{"view-older-dashboard", "view-current-dashboard"} {
		i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": owner, "pageId": page, "reason": "Publish dashboard",
			"schema": i95ViewSchema(i95ViewBlock("notice", "text", map[string]any{"text": "Dashboard status"}))})
		i95ChatExec(t, m, "UPDATE view_pages SET updated_at=? WHERE id=?", i+1, page)
	}
	path := "/api/views?sessionId=" + owner
	checkCatalog := func() {
		t.Helper()
		response := fiveHTTP(t, mux, "GET", path, nil, 200)
		items := i95ChatItems(t, response["views"], 2)
		for i, id := range []string{"view-current-dashboard", "view-older-dashboard"} {
			page := sol30Object(t, items[i])
			if page["id"] != id || page["version"] != float64(1) || page["status"] != "active" {
				t.Fatal(page)
			}
		}
	}
	checkCatalog()
	i95ChatExec(t, m, "ALTER TABLE view_pages RENAME TO original_dashboard_catalog")
	i95ChatExec(t, m, `CREATE VIEW view_pages AS SELECT id,session_id,current_version,status,created_at,updated_at,
		CASE WHEN updated_at=1 THEN json_extract('invalid restored dashboard metadata','$.title') ELSE title END AS title
		FROM original_dashboard_catalog`)
	failed := fiveHTTP(t, mux, "GET", path, nil, 500)
	for _, key := range []string{"views", "pages", "items", "total"} {
		if failed[key] != nil {
			t.Fatalf("catalog exposed part of its result: %v", failed)
		}
	}
	i95ChatExec(t, m, "DROP VIEW view_pages")
	i95ChatExec(t, m, "ALTER TABLE original_dashboard_catalog RENAME TO view_pages")
	checkCatalog()
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_pages WHERE session_id=? AND current_version=1 AND status='active'", 2, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?", 2, eventlog.TypeViewUpdated, owner)
}
