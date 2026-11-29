package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/core/store"
	"simo/internal/platform/sqlite"
)

func setupWorkbench(t *testing.T) (*Module, *http.ServeMux) {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "simo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	for name, ms := range map[string][]sqlite.Migration{"eventlog": eventlog.Migrations(), "chat": migrations()} {
		if err := db.Migrate(ctx, name, ms); err != nil {
			t.Fatal(err)
		}
	}
	m := &Module{store: store.New(db), perms: newPermissionState()}
	mux := http.NewServeMux()
	m.registerViewHTTP(mux)
	mux.HandleFunc("POST /api/actions/{name}", m.handleActionExecute)
	mux.HandleFunc("GET /api/stats", m.handleStats)
	return m, mux
}

func workbenchRequest(t *testing.T, mux *http.ServeMux, method, path string, body any, want int) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(string(raw))))
	if w.Code != want {
		t.Fatalf("%s %s = %d, want %d: %s", method, path, w.Code, want, w.Body.String())
	}
	var result map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func workbenchSchema() map[string]any {
	return map[string]any{"schemaVersion": 1, "title": "测试工作台", "layout": map[string]any{"kind": "rows"}, "meta": map[string]any{"createdBy": "agent"}, "blocks": []any{
		map[string]any{"id": "feed", "type": "table", "data": map[string]any{"action": "chat.list", "select": "items", "fields": []any{"id", "text"}}},
		map[string]any{"id": "footnote", "type": "text", "props": map[string]any{"text": "说明"}},
	}}
}

func TestUnitWorkbenchBindingsAndSchema(t *testing.T) {
	m := &Module{}
	schema := workbenchSchema()
	for kind := range viewBlockTypes {
		b := map[string]any{"id": "one", "type": kind}
		if kind == "image" {
			b["props"] = map[string]any{"src": "artifact:picture", "alt": "图片"}
		}
		schema["blocks"] = []any{b}
		if _, err := m.validateView(context.Background(), "main", schema); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}
	for _, name := range []string{"text", "markdown", "image", "timeline"} {
		b := []any{map[string]any{"id": "change", "action": "chat.send"}}
		if err := m.validateViewActions(name, b); err == nil {
			t.Errorf("static block %s accepts a write", name)
		}
	}
	if err := m.validateViewBinding(context.Background(), "main", map[string]any{"action": "chat.send"}); err == nil {
		t.Error("write binding accepted")
	}
	if err := m.validateViewBinding(context.Background(), "main", map[string]any{"action": "task.list", "args": map[string]any{"sessionId": "another"}}); err == nil {
		t.Error("explicit other session accepted")
	}
	data := []any{map[string]any{"id": "a", "name": "Alpha", "extra": 5}}
	for _, tc := range []struct {
		path   string
		fields any
		want   any
		fail   bool
	}{
		{"items[0].name", nil, "Alpha", false}, {"items[3]", nil, nil, false}, {"items", []any{"name"}, []any{map[string]any{"name": "Alpha"}}, false}, {"items[0]", []any{"id"}, map[string]any{"id": "a"}, false}, {"", nil, data, false}, {"items[2:3]", nil, nil, true}, {"items", "name", nil, true}, {"items", []any{"a/b"}, nil, true},
	} {
		got, err := projectViewData(data, tc.path, tc.fields)
		if (err != nil) != tc.fail || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%+v got %+v %v", tc, got, err)
		}
	}
}

func TestIntegrationWorkbenchViewLifecycle(t *testing.T) {
	m, mux := setupWorkbench(t)
	ctx := context.Background()
	save := func(data map[string]any, code int) map[string]any {
		data["sessionId"] = "current"
		data["reason"] = "编辑自己的工作台"
		return workbenchRequest(t, mux, "POST", "/api/actions/ui.set_view", data, code)
	}
	const id = "view-week"
	schema := workbenchSchema()
	for i := 0; i < 2; i++ {
		r := save(map[string]any{"pageId": id, "mode": "create", "schema": schema}, 200)
		if r["data"].(map[string]any)["version"] != float64(1) {
			t.Fatal(r)
		}
	}
	// Two writers editing the same base can only create one new immutable version.
	var wg sync.WaitGroup
	statuses := make(chan int, 2)
	for _, name := range []string{"活动", "本周"} {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			local := workbenchSchema()
			local["title"] = name
			_, err := m.uiSetView(ctx, "current", map[string]any{"mode": "replace", "pageId": id, "schema": local, "baseVersion": 1, "reason": "修改标题"})
			if err == nil {
				statuses <- 200
			} else if v, ok := err.(*viewValidationError); ok {
				statuses <- v.Status
			} else {
				statuses <- 500
			}
		}(name)
	}
	wg.Wait()
	close(statuses)
	codes := map[int]int{}
	for status := range statuses {
		codes[status]++
	}
	if codes[200] != 1 || codes[409] != 1 {
		t.Fatal(codes)
	}
	save(map[string]any{"pageId": id, "mode": "rollback", "targetVersion": 1, "baseVersion": 2}, 200)
	versions := workbenchRequest(t, mux, "GET", "/api/views/"+id+"/versions?sessionId=current", nil, 200)
	if versions["total"] != float64(3) {
		t.Fatal(versions)
	}
	cur := workbenchRequest(t, mux, "GET", "/api/views/"+id+"?sessionId=current", nil, 200)
	old := workbenchRequest(t, mux, "GET", "/api/views/"+id+"/versions/1?sessionId=current", nil, 200)
	if !reflect.DeepEqual(cur["schema"], old["schema"]) {
		t.Fatal("rollback did not copy original immutable schema")
	}
	workbenchRequest(t, mux, "GET", "/api/views/"+id+"/versions?sessionId=elsewhere", nil, 403)
	workbenchRequest(t, mux, "GET", "/api/views/"+id+"/versions/1?sessionId=elsewhere", nil, 403)
	workbenchRequest(t, mux, "GET", "/api/views/"+id+"/render-state?sessionId=elsewhere", nil, 403)
	workbenchRequest(t, mux, "POST", "/api/actions/ui.set_view", map[string]any{"sessionId": "elsewhere", "mode": "rollback", "pageId": id, "targetVersion": 1, "reason": "编辑"}, 403)
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO messages(id,session_id,role,text,at,status) VALUES ('owned','current','user','本周进度',10,'done'),('private','elsewhere','user','其他会话',15,'done')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	render := workbenchRequest(t, mux, "GET", "/api/views/"+id+"/render-state?sessionId=current", nil, 200)
	blocks := render["bindings"].([]any)
	feed := blocks[0].(map[string]any)
	want := []any{map[string]any{"id": "owned", "text": "本周进度"}}
	if !reflect.DeepEqual(feed["data"], want) || feed["status"] != "ready" || blocks[1].(map[string]any)["status"] != "not_bound" {
		t.Fatal(render)
	}
}

func TestIntegrationWorkbenchUsageAndCalendar(t *testing.T) {
	m, mux := setupWorkbench(t)
	at := time.Date(2026, 11, 15, 12, 0, 0, 0, time.Local).UnixMilli()
	ctx := context.Background()
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`CREATE TABLE tasks(id TEXT PRIMARY KEY, session_id TEXT NOT NULL,created_at INTEGER NOT NULL)`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO tasks VALUES('one','current',?),('two','elsewhere',?)`, at, at); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO messages(id,session_id,role,text,at,status) VALUES('owned','current','user','消息',?,'done'),('other','elsewhere','user','别处',?,'done')`, at, at); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO events(at,type,payload) VALUES(?,'usage.recorded',?), (?,'usage.recorded',?)`, at, `{"replyId":"owned","usage":{"promptTokens":10,"completionTokens":8,"reasoningTokens":3,"totalTokens":18}}`, at, `{"taskId":"one","usage":{"promptTokens":2,"completionTokens":2,"reasoningTokens":1}}`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	r := workbenchRequest(t, mux, "GET", "/api/stats?from=2026-11-15&to=2026-11-15&sessionId=current&metric=tokens", nil, 200)
	totals := r["totals"].(map[string]any)
	if totals["tokens"] != float64(22) || totals["tasks"] != float64(1) || totals["messages"] != float64(1) || totals["reasoningTokens"] != float64(4) {
		t.Fatal(r)
	}
	if r["buckets"].([]any)[0].(map[string]any)["value"] != float64(22) {
		t.Fatal(r)
	}
	workbenchRequest(t, mux, "GET", "/api/stats?from=2010-01-01&to=2026-11-28", nil, 400)
	workbenchRequest(t, mux, "GET", "/api/stats?metric=other", nil, 400)
	if err := m.store.Write(ctx, func(tx *sql.Tx) error { _, err := tx.Exec("DROP TABLE tasks"); return err }); err != nil {
		t.Fatal(err)
	}
	workbenchRequest(t, mux, "GET", "/api/stats", nil, 500)
}

func TestUnitWorkbenchCalendarBoundaries(t *testing.T) {
	for _, tc := range []struct{ key, start, next, label string }{
		{"day", "2026-01-01", "2026-01-02", "2026-01-01"}, {"week", "2025-12-29", "2026-01-05", "2025-12-29 周"}, {"month", "2026-01-01", "2026-02-01", "2026-01"},
	} {
		t0, _ := parseStatsTime("2026-01-01 12:31:00", false)
		start := bucketStart(t0, tc.key)
		if start.Format("2006-01-02") != tc.start || nextBucket(start, tc.key).Format("2006-01-02") != tc.next || statsLabel(start, tc.key) != tc.label {
			t.Fatal(tc)
		}
	}
	if v, err := parseStatsTime("1234", false); err != nil || v.UnixMilli() != 1234 {
		t.Fatal(v, err)
	}
	if _, err := parseStatsTime("不是日期", true); err == nil {
		t.Fatal("invalid date accepted")
	}
	from, _ := parseStatsTime("2026-11-15", false)
	to, _ := parseStatsTime("2026-11-15", true)
	if !to.Add(time.Millisecond).Equal(from.AddDate(0, 0, 1)) {
		t.Fatal(from, to)
	}
}

func TestUnitWorkbenchPatchAndDescriptor(t *testing.T) {
	m := &Module{}
	original := workbenchSchema()
	original["layout"] = map[string]any{"kind": "grid", "columns": 6, "areas": []any{map[string]any{"block": "feed", "colSpan": 3}, map[string]any{"block": "footnote"}}}
	change := func(ops ...any) (map[string]any, error) { return applyViewPatch(original, map[string]any{"ops": ops}) }
	newSchema, err := change(map[string]any{"op": "set_page_props", "title": "清单"}, map[string]any{"op": "remove_block", "blockId": "footnote"}, map[string]any{"op": "add_block", "after": "feed", "block": map[string]any{"id": "new", "type": "text"}}, map[string]any{"op": "set_block_props", "blockId": "new", "props": map[string]any{"text": "内容"}}, map[string]any{"op": "set_block_actions", "blockId": "feed", "actions": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.validateView(context.Background(), "owner", newSchema); err != nil {
		t.Fatal(err)
	}
	if original["title"] == newSchema["title"] || findViewBlock(original["blocks"].([]any), "footnote") == nil {
		t.Fatal("patch mutated original")
	}
	areas := newSchema["layout"].(map[string]any)["areas"].([]any)
	if areas[0].(map[string]any)["colSpan"] != float64(3) || areas[1].(map[string]any)["block"] != "new" {
		t.Fatal(areas)
	}
	if _, err = change(map[string]any{"op": "replace_blocks", "blocks": []any{map[string]any{"id": "only", "type": "text"}}}); err != nil {
		t.Fatal(err)
	}
	for _, op := range []map[string]any{
		{"op": "replace_blocks", "blocks": "wrong"}, {"op": "remove_block", "blockId": "missing"}, {"op": "set_block_props", "blockId": "missing"}, {"op": "set_block_actions", "blockId": "missing"}, {"op": "add_block", "block": "wrong"}, {"op": "add_block", "after": "missing", "block": map[string]any{"id": "next", "type": "text"}}, {"op": "other"},
	} {
		if _, err := change(op); err == nil {
			t.Errorf("bad patch accepted: %v", op)
		}
	}
	for _, parts := range []struct {
		kind  string
		props map[string]any
	}{
		{"text", map[string]any{"text": strings.Repeat("a", 8193)}}, {"markdown", map[string]any{"markdown": strings.Repeat("x", 32769)}}, {"table", map[string]any{"columns": make([]any, 13)}}, {"table", map[string]any{"pageSize": 101}}, {"form", map[string]any{"fields": make([]any, 21)}}, {"timeline", map[string]any{"maxItems": 101}}, {"ask", map[string]any{"question": strings.Repeat("问", 301)}}, {"ask", map[string]any{"options": []any{"太少"}}}, {"action", map[string]any{"label": strings.Repeat("字", 41)}},
	} {
		if err := checkViewBlockLimits(parts.kind, parts.props); err == nil {
			t.Error(parts.kind)
		}
	}
	for _, tc := range []struct {
		key   string
		value any
	}{
		{"schemaVersion", 99}, {"title", ""}, {"meta", false}, {"layout", false}, {"layout", map[string]any{"kind": "other"}}, {"layout", map[string]any{"kind": "grid", "columns": 13}}, {"layout", map[string]any{"kind": "rows", "areas": []any{map[string]any{"block": "unknown"}}}}, {"blocks", []any{}}, {"blocks", make([]any, 201)}, {"blocks", []any{"not a block"}}, {"blocks", []any{map[string]any{"id": "bad", "type": "unavailable"}}}, {"sessionId", "other"}, {"unknown", true}, {"meta", map[string]any{"createdBy": "unexpected"}},
	} {
		s := workbenchSchema()
		s[tc.key] = tc.value
		if _, err := m.validateView(context.Background(), "owner", s); err == nil {
			t.Errorf("%s accepted %#v", tc.key, tc.value)
		}
	}
	for _, tc := range []struct {
		kind    string
		actions []any
	}{
		{"task", []any{"invalid"}}, {"action", []any{map[string]any{"action": "task.get"}}}, {"action", []any{map[string]any{"id": "a", "action": "unknown"}}}, {"action", []any{map[string]any{"id": "a", "action": "file.delete", "confirm": "none"}}}, {"action", []any{map[string]any{"id": "a", "action": "task.get", "confirm": "wrong"}}},
	} {
		if err := m.validateViewActions(tc.kind, tc.actions); err == nil {
			t.Fatal(tc)
		}
	}
}

func TestIntegrationWorkbenchPageEditingAndFallback(t *testing.T) {
	m, mux := setupWorkbench(t)
	m.events = eventlog.New(m.store.(*store.Store))
	schema := workbenchSchema()
	schema["blocks"] = []any{
		map[string]any{"id": "read", "type": "action", "actions": []any{map[string]any{"id": "version", "action": "system.version"}}},
		map[string]any{"id": "limited", "type": "table", "data": map[string]any{"action": "session.decisions"}},
		map[string]any{"id": "workflows", "type": "kanban", "data": map[string]any{"action": "workflow.list"}},
	}
	schema["equivalence"] = map[string]any{"chatPrompt": "查看系统版本和工作流列表"}
	const id = "view-edit"
	commands := func(name string, body map[string]any, code int) map[string]any {
		body["sessionId"] = "main"
		return workbenchRequest(t, mux, "POST", "/api/actions/"+name, body, code)
	}
	wrong := workbenchSchema()
	wrong["title"] = ""
	commands("ui.set_view", map[string]any{"pageId": id, "reason": "预演", "dryRun": true, "schema": wrong}, 400)
	commands("ui.set_view", map[string]any{"pageId": id, "reason": "预演", "dryRun": true, "schema": schema}, 200)
	workbenchRequest(t, mux, "GET", "/api/views/"+id, nil, 404)
	commands("ui.set_view", map[string]any{"pageId": id, "reason": "新建", "schema": schema}, 200)
	if got := workbenchRequest(t, mux, "GET", "/api/views?sessionId=main", nil, 200)["total"]; got != float64(1) {
		t.Fatal(got)
	}
	workbenchRequest(t, mux, "GET", "/api/views", nil, 400)
	get := commands("ui.get_view", map[string]any{"pageId": id}, 200)
	if get["data"].(map[string]any)["sessionId"] != "main" {
		t.Fatal(get)
	}
	commands("ui.set_view", map[string]any{"pageId": id, "reason": "改名", "baseVersion": 1, "mode": "patch", "patch": map[string]any{"ops": []any{map[string]any{"op": "set_page_props", "title": "更新后的标题"}}}}, 200)
	state := workbenchRequest(t, mux, "GET", "/api/views/"+id+"/render-state?sessionId=main", nil, 200)
	bindings := state["bindings"].([]any)
	if bindings[1].(map[string]any)["status"] != "denied" || bindings[2].(map[string]any)["status"] != "failed" {
		t.Fatal(bindings)
	}
	source := map[string]any{"kind": "view", "pageId": id, "blockId": "read", "actionId": "version"}
	commands("system.version", map[string]any{"source": source}, 200)
	commands("session.get", map[string]any{"source": source}, 403)
	var actionSource string
	err := m.store.QueryRow(context.Background(), `SELECT json_extract(payload,'$.source.pageId') FROM events WHERE type='action.executed' AND json_extract(payload,'$.source.pageId') IS NOT NULL`).Scan(&actionSource)
	if err != nil || actionSource != id {
		t.Fatalf("missing audited view action %q: %v", actionSource, err)
	}
	commands("ui.delete_view", map[string]any{"pageId": id}, 200)
	workbenchRequest(t, mux, "GET", "/api/views/"+id, nil, 410)
	if got := workbenchRequest(t, mux, "GET", "/api/views?sessionId=main", nil, 200)["total"]; got != float64(0) {
		t.Fatal(got)
	}
}

func TestIntegrationWorkbenchMetricsAgreeWithUsage(t *testing.T) {
	m, mux := setupWorkbench(t)
	mux.HandleFunc("GET /api/metrics", m.handleMetrics)
	ctx := context.Background()
	at := time.Now().Add(-time.Minute).UnixMilli()
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`CREATE TABLE tasks(id TEXT PRIMARY KEY, session_id TEXT, status TEXT, attempt INTEGER, created_at INTEGER, updated_at INTEGER)`,
			`CREATE TABLE sessions(id TEXT PRIMARY KEY,title TEXT,archived INTEGER,created_at INTEGER)`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO tasks VALUES('work','own','done',1,?,?)`, at, at+50); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sessions VALUES('own','进度',0,?)`, at); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO messages(id,session_id,role,text,at,status) VALUES('reply-m','own','agent','完成',?,'done')`, at); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO turn_metrics(turn_id,session_id,reply_id,status,started_at,finished_at,ttft_ms,duration_ms,prompt_tokens,completion_tokens,reasoning_tokens,total_tokens) VALUES('turn-s','own','reply-m','done',?,?,100,300,10,8,3,18),('historic','own','earlier','done',?,?,200,500,2,6,2,0)`, at, at+300, at, at+500); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO events(at,type,payload) VALUES(?,'usage.recorded',?),(?,'usage.recorded',?)`, at, `{"replyId":"reply-m","usage":{"promptTokens":10,"completionTokens":8,"reasoningTokens":3,"totalTokens":18}}`, at, `{"taskId":"work","usage":{"promptTokens":5,"completionTokens":5,"reasoningTokens":2}}`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	metrics := workbenchRequest(t, mux, "GET", "/api/metrics?range=7d&tz=UTC", nil, 200)
	totals := metrics["totals"].(map[string]any)
	if totals["totalTokens"] != float64(36) || totals["reasoningTokens"] != float64(7) {
		t.Fatal(totals)
	}
	stats := workbenchRequest(t, mux, "GET", "/api/stats?metric=tokens&sessionId=own", nil, 200)["totals"].(map[string]any)
	if stats["tokens"] != totals["totalTokens"] || stats["reasoningTokens"] != totals["reasoningTokens"] {
		t.Fatalf("historical and current meter data diverged between endpoints: stats=%v, metrics=%v", stats, totals)
	}
	series := metrics["series"].([]any)
	if len(series) != 7 {
		t.Fatal(len(series))
	}
	var day map[string]any
	for _, candidate := range series {
		d := candidate.(map[string]any)
		if d["totalTokens"] == float64(36) {
			day = d
		}
	}
	if day == nil || day["ttftP50Ms"] != totals["ttftP50Ms"] {
		t.Fatalf("day and total latency disagree: day=%v totals=%v", day, totals)
	}
	workbenchRequest(t, mux, "GET", "/api/metrics?range=wide", nil, 400)
	workbenchRequest(t, mux, "GET", "/api/metrics?tz=Unknown/Timezone", nil, 400)
}

func TestUnitWorkbenchMetricsProjection(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		seconds int
	}{{"+08:00", 28800}, {"-05:30", -19800}, {"UTC", 0}, {"Z", 0}} {
		loc, err := parseMetricsLocation(tc.raw)
		if err != nil {
			t.Fatal(err)
		}
		_, offset := time.Now().In(loc).Zone()
		if offset != tc.seconds {
			t.Fatal(tc)
		}
	}
	if _, err := parseMetricsLocation("bad-location"); err == nil || err.Error() == "" {
		t.Error("invalid timezone")
	}
	zone := time.FixedZone("UTC+8", 8*3600)
	from := time.Date(2026, 11, 24, 0, 0, 0, 0, zone)
	now := from.AddDate(0, 0, 2).Add(12 * time.Hour)
	day := from.AddDate(0, 0, 1).UnixMilli()
	input := workbenchMetricsInput{
		sessions:     []metricSessionVal{{id: "one", title: "一", createdAt: day}, {id: "two", title: "二", archived: 1, createdAt: day}},
		turns:        []metricTurnRow{{sessionID: "one", status: "done", started: day, ttft: 10, duration: 150, prompt: 3, completion: 3, reasoning: 2, replyKey: "sample"}, {sessionID: "two", status: "failed", started: day, source: "backfill", total: 6}},
		tokens:       []tokenSample{{at: day, sessionID: "one", model: "m", total: 6, prompt: 3, completion: 3, reasoning: 2}, {at: day, sessionID: "one", model: "m", total: 4, prompt: 2, completion: 2}},
		usageReplies: map[string]bool{"sample": true},
		messages:     []metricMessageVal{{sessionID: "one", role: "agent", at: day}, {sessionID: "one", role: "user", at: day}, {sessionID: "two", role: "user", at: day}},
		tasks:        []metricTaskRow{{sessionID: "one", status: "done", attempt: 1, createdAt: day, updatedAt: day + 200}, {sessionID: "one", status: "failed", attempt: 2, createdAt: day}, {sessionID: "two", status: "running", attempt: 3, createdAt: day}, {sessionID: "two", status: "cancelled", attempt: 1, createdAt: day}},
	}
	got := projectWorkbenchMetrics(input, "custom", 3, from, now)
	if got.Totals.TotalTokens != 16 || got.Series[1].TotalTokens != 16 || got.Kpis.Messages.User != 2 || got.Kpis.Messages.Agent != 1 {
		t.Fatalf("totals diverged: %+v", got.Totals)
	}
	if got.Totals.Failures != 1 || got.Series[1].Failures != 1 || got.Kpis.TTFT.Sample != 1 || *got.Series[1].TTFTP50 != 10 {
		t.Fatal(got.Series)
	}
	if got.TaskQuality.ReworkRate.Numerator != 1 || got.TaskQuality.ReworkRate.Denominator != 3 || got.TaskQuality.FirstPassRate.Numerator != 1 {
		t.Fatal(got.TaskQuality)
	}
	if got.Tables.MessagesBySession[0].Title != "一" || got.Topics.ActiveSessions != 2 || got.Sessions.Archived != 1 {
		t.Fatal(got.Tables)
	}
	empty := projectWorkbenchMetrics(workbenchMetricsInput{}, "7d", 7, from, now)
	if empty.TaskQuality.ReworkRate.Value != nil || empty.Availability["tokens"] != "missing" || empty.Availability["taskAttempts"] != "missing" || empty.Kpis.TTFT.P50 != nil {
		t.Fatal(empty)
	}
}

func TestIntegrationWorkbenchRejectsInvalidEdits(t *testing.T) {
	_, mux := setupWorkbench(t)
	send := func(body map[string]any, code int) {
		workbenchRequest(t, mux, "POST", "/api/actions/ui.set_view", body, code)
	}
	for _, body := range []map[string]any{
		{"schema": workbenchSchema()}, {"reason": "合法", "mode": "unsupported", "schema": workbenchSchema()},
		{"reason": "合法", "pageId": "invalid", "schema": workbenchSchema()}, {"reason": "合法", "schema": "not an object"},
		{"reason": "合法", "mode": "patch", "pageId": "view-new", "patch": map[string]any{"ops": []any{map[string]any{"op": "set_page_props"}}}},
	} {
		code := 400
		if body["mode"] == "patch" {
			code = 404
		}
		send(body, code)
	}
	badScope := workbenchSchema()
	badScope["sessionId"] = "other"
	send(map[string]any{"reason": "关联", "schema": badScope}, 403)
	for _, tc := range []struct {
		change func(map[string]any)
		code   string
	}{
		{func(s map[string]any) {
			s["blocks"] = []any{map[string]any{"id": "a", "type": "text", "props": "unknown"}}
		}, "VIEW_SCHEMA_INVALID"},
		{func(s map[string]any) {
			s["blocks"] = []any{map[string]any{"id": "a", "type": "table", "data": []any{}}}
		}, "VIEW_SCHEMA_INVALID"},
		{func(s map[string]any) {
			s["blocks"] = []any{map[string]any{"id": "a", "type": "form", "actions": false}}
		}, "VIEW_SCHEMA_INVALID"},
		{func(s map[string]any) {
			s["blocks"] = []any{map[string]any{"id": "a", "type": "table", "data": map[string]any{"action": "task.list", "args": "unknown"}}}
		}, "VIEW_BINDING_INVALID"},
		{func(s map[string]any) { s["layout"] = map[string]any{"kind": "grid", "areas": "bad"} }, "VIEW_SCHEMA_INVALID"},
		{func(s map[string]any) {
			s["blocks"] = []any{map[string]any{"id": "x", "type": "table"}, map[string]any{"id": "x", "type": "progress"}}
		}, "VIEW_SCHEMA_INVALID"},
		{func(s map[string]any) {
			s["layout"] = map[string]any{"kind": "rows", "areas": []any{map[string]any{"block": "feed"}}}
		}, "VIEW_SCHEMA_INVALID"},
		{func(s map[string]any) {
			s["blocks"] = []any{map[string]any{"id": "a", "type": "action", "actions": []any{map[string]any{"id": "x", "action": "task.get"}}}}
		}, "VIEW_EQUIVALENCE_MISSING"},
		{func(s map[string]any) { s["equivalence"] = map[string]any{"chatPrompt": strings.Repeat("字", 501)} }, "VIEW_LIMIT_EXCEEDED"},
		{func(s map[string]any) { s["equivalence"] = map[string]any{"chatPrompt": "点击按钮"} }, "VIEW_EQUIVALENCE_MISSING"},
		{func(s map[string]any) {
			s["equivalence"] = map[string]any{"actionSequence": []any{map[string]any{"action": "session.get"}}}
		}, "VIEW_EQUIVALENCE_MISMATCH"},
		{func(s map[string]any) {
			s["equivalence"] = map[string]any{"actionSequence": []any{map[string]any{"action": "unknown"}}}
		}, "VIEW_ACTION_UNKNOWN"},
		{func(s map[string]any) { s["equivalence"] = map[string]any{"actionSequence": []any{}} }, "VIEW_EQUIVALENCE_MISMATCH"},
	} {
		schema := workbenchSchema()
		tc.change(schema)
		r := workbenchRequest(t, mux, "POST", "/api/actions/ui.set_view", map[string]any{"pageId": "view-not-created", "reason": "验证", "schema": schema}, 400)
		if r["error"].(map[string]any)["code"] != tc.code {
			t.Fatal(tc.code, r)
		}
	}
	if items := workbenchRequest(t, mux, "GET", "/api/views?sessionId=main", nil, 200)["total"]; items != float64(0) {
		t.Fatal(items)
	}
	send(map[string]any{"pageId": "view-not-created", "reason": "预演", "dry_run": true, "schema": workbenchSchema()}, 200)
	workbenchRequest(t, mux, "GET", "/api/views/view-not-created", nil, 404)
	send(map[string]any{"pageId": "view-normal", "reason": "创建", "schema": workbenchSchema()}, 200)
	workbenchRequest(t, mux, "GET", "/api/views/view-normal/versions/8", nil, 404)
	send(map[string]any{"pageId": "view-normal", "mode": "rollback", "reason": "旧版", "targetVersion": 0}, 400)
	send(map[string]any{"pageId": "view-normal", "mode": "rollback", "reason": "旧版", "targetVersion": 8}, 404)
	workbenchRequest(t, mux, "POST", "/api/actions/ui.delete_view", map[string]any{"pageId": "view-normal", "baseVersion": 42}, 409)
	workbenchRequest(t, mux, "POST", "/api/actions/ui.delete_view", map[string]any{"pageId": "view-normal", "sessionId": "other"}, 403)
	workbenchRequest(t, mux, "POST", "/api/actions/ui.get_view", map[string]any{"pageId": "view-normal", "sessionId": "other"}, 403)
	workbenchRequest(t, mux, "POST", "/api/actions/ui.delete_view", map[string]any{"pageId": "view-normal"}, 200)
	workbenchRequest(t, mux, "POST", "/api/actions/ui.delete_view", map[string]any{"pageId": "view-normal"}, 410)
	send(map[string]any{"pageId": "view-normal", "reason": "复写", "schema": workbenchSchema()}, 410)
}

func TestUnitWorkbenchRefreshPolicy(t *testing.T) {
	m := &Module{}
	schema := workbenchSchema()
	binding := schema["blocks"].([]any)[0].(map[string]any)["data"].(map[string]any)
	binding["refresh"] = map[string]any{"on": []any{"view.open", "view.refresh", "ws:task.updated", "ws:workflow.updated", "ws:message.created"}, "maxEverySec": 5}
	if _, err := m.validateView(context.Background(), "owner", schema); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []any{false, map[string]any{"on": "view.open"}, map[string]any{"on": []any{}}, map[string]any{"on": []any{"unknown"}}, map[string]any{"maxEverySec": -1}, map[string]any{"maxEverySec": 0.5}, map[string]any{"other": true}} {
		binding["refresh"] = bad
		if _, err := m.validateView(context.Background(), "owner", schema); err == nil {
			t.Errorf("unexpected refresh allowed: %v", bad)
		}
	}
	delete(binding, "refresh")
	schema["meta"].(map[string]any)["on"] = []any{"view.open"}
	if _, err := m.validateView(context.Background(), "owner", schema); err == nil {
		t.Fatal("refresh key allowed outside a data binding")
	}
}

func TestIntegrationWorkbenchRefreshUsesCurrentData(t *testing.T) {
	m, mux := setupWorkbench(t)
	schema := workbenchSchema()
	b := schema["blocks"].([]any)[0].(map[string]any)["data"].(map[string]any)
	b["refresh"] = map[string]any{"on": []any{"ws:message.created"}, "maxEverySec": 1}
	body := map[string]any{"pageId": "view-current", "sessionId": "main", "reason": "消息更新时刷新", "schema": schema}
	workbenchRequest(t, mux, "POST", "/api/actions/ui.set_view", body, 200)
	load := func() []any {
		r := workbenchRequest(t, mux, "GET", "/api/views/view-current/render-state?sessionId=main", nil, 200)
		return r["bindings"].([]any)[0].(map[string]any)["data"].([]any)
	}
	if n := len(load()); n != 0 {
		t.Fatal(n)
	}
	err := m.store.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO messages(id,session_id,role,text,at,status) VALUES('latest','main','user','已更新',100,'done')`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	got := load()
	if len(got) != 1 || got[0].(map[string]any)["text"] != "已更新" {
		t.Fatal(got)
	}
}

func TestIntegrationWorkbenchStructuralEditRetry(t *testing.T) {
	_, mux := setupWorkbench(t)
	const endpoint = "/api/actions/ui.set_view"
	workbenchRequest(t, mux, "POST", endpoint, map[string]any{"sessionId": "owner", "pageId": "view-patch", "reason": "建页", "schema": workbenchSchema()}, 200)
	base := 1
	for _, op := range []map[string]any{
		{"op": "add_block", "after": "feed", "block": map[string]any{"id": "extra", "type": "text"}},
		{"op": "remove_block", "blockId": "footnote"},
	} {
		body := map[string]any{"sessionId": "owner", "pageId": "view-patch", "reason": "调整工作台", "mode": "patch", "baseVersion": base, "patch": map[string]any{"ops": []any{op}}}
		for attempt := 0; attempt < 2; attempt++ {
			result := workbenchRequest(t, mux, "POST", endpoint, body, 200)["data"].(map[string]any)
			if result["version"] != float64(base+1) || (attempt == 1 && result["idempotent"] != true) {
				t.Fatalf("retry of %s: %+v", op["op"], result)
			}
		}
		base++
	}
	versions := workbenchRequest(t, mux, "GET", "/api/views/view-patch/versions?sessionId=owner", nil, 200)
	if versions["total"] != float64(3) {
		t.Fatal(versions)
	}
	for _, invalid := range []any{"1", -2, 1.5, nil} {
		body := map[string]any{"sessionId": "owner", "pageId": "view-patch", "reason": "更新", "mode": "replace", "baseVersion": invalid, "schema": workbenchSchema()}
		if got := workbenchRequest(t, mux, "POST", endpoint, body, 400)["error"].(map[string]any)["code"]; got != "VIEW_SCHEMA_INVALID" {
			t.Fatal(got)
		}
	}
}

func TestUnitWorkbenchRequestBoundaries(t *testing.T) {
	// Invalid requests must be rejected before any storage or service access.
	m := &Module{}
	mux := http.NewServeMux()
	m.registerViewHTTP(mux)
	mux.HandleFunc("GET /api/stats", m.handleStats)
	mux.HandleFunc("GET /api/metrics", m.handleMetrics)
	for _, path := range []string{
		"/api/views", "/api/views?sessionId=%20", "/api/stats?metric=unknown", "/api/stats?granularity=year", "/api/stats?to=never", "/api/stats?from=never", "/api/stats?from=2026-01-02&to=2026-01-01", "/api/stats?from=2020-01-01&to=2026-01-01", "/api/metrics?range=2d", "/api/metrics?window=30d&timezone=unknown", "/api/metrics?tz=%2B%2B1%3A00",
	} {
		workbenchRequest(t, mux, "GET", path, nil, 400)
	}
	ctx := context.Background()
	for _, input := range []map[string]any{
		{}, {"reason": "保存", "sessionId": "other"}, {"reason": "保存", "mode": "surprise"}, {"reason": "保存", "mode": "create", "schema": 3},
		{"reason": "保存", "mode": "create", "schema": map[string]any{"sessionId": "other"}}, {"reason": "保存", "pageId": "unscoped", "mode": "patch"},
	} {
		_, err := m.uiSetView(ctx, "own", input)
		if err == nil {
			t.Fatalf("accepted %+v", input)
		}
		v := viewActionError(err).(*actionError)
		w := httptest.NewRecorder()
		m.writeViewError(w, err)
		if w.Code != v.Status || !strings.Contains(w.Body.String(), v.Code) || err.Error() == "" {
			t.Fatal(v, w.Body.String())
		}
	}
	if _, err := m.uiDeleteView(ctx, "own", nil); err == nil {
		t.Fatal("deleted without a page")
	}
	if _, err := m.uiGetView(ctx, "own", nil); err == nil {
		t.Fatal("read without a page")
	}
	for _, tc := range []struct {
		limit int
		want  string
	}{
		{2, "ready"}, {0, "ready"},
	} {
		mod := &Module{taskSvc: workbenchTaskPort{}}
		block := map[string]any{"id": "tasks", "type": "table", "data": map[string]any{"action": "task.list", "args": map[string]any{"limit": tc.limit}}}
		if binding := mod.resolveViewBinding(ctx, "own", "view-task", block); binding["status"] != tc.want || binding["blockId"] != "tasks" {
			t.Fatal(binding)
		}
	}
	for _, tc := range []struct {
		block map[string]any
		want  string
	}{
		{map[string]any{"id": "note", "type": "text"}, "not_bound"},
		{map[string]any{"id": "missing", "type": "dag", "data": map[string]any{"action": "workflow.list"}}, "failed"},
		{map[string]any{"id": "private", "type": "chat", "data": map[string]any{"action": "session.decisions"}}, "denied"},
	} {
		if b := m.resolveViewBinding(ctx, "own", "view-task", tc.block); b["status"] != tc.want {
			t.Fatal(b)
		}
	}
}

func TestUnitWorkbenchPageBlockBudget(t *testing.T) {
	for kind, limit := range map[string]int{"ask": 1, "image": 10, "progress": 20, "action": 30} {
		blocks := make([]any, 0, limit+1)
		for i := 0; i <= limit; i++ {
			blocks = append(blocks, map[string]any{"type": kind, "props": map[string]any{"alt": "示意图"}})
		}
		if err := validateViewPageBlocks(map[string]any{"blocks": blocks[:limit]}); err != nil {
			t.Fatal(kind, err)
		}
		if err := validateViewPageBlocks(map[string]any{"blocks": blocks}); err == nil || err.(*viewValidationError).Code != "VIEW_LIMIT_EXCEEDED" {
			t.Fatal(kind, err)
		}
	}
	if err := validateViewPageBlocks(map[string]any{"blocks": []any{map[string]any{"type": "image"}}}); err == nil {
		t.Fatal("image requires alternative text")
	}
}

func TestIntegrationWorkbenchHistoryUnavailable(t *testing.T) {
	m, mux := setupWorkbench(t)
	workbenchRequest(t, mux, "POST", "/api/actions/ui.set_view", map[string]any{"sessionId": "own", "pageId": "view-history", "reason": "建页", "schema": workbenchSchema()}, 200)
	workbenchRequest(t, mux, "GET", "/api/views/view-history/versions/99?sessionId=own", nil, 404)
	if err := m.store.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec("ALTER TABLE view_versions RENAME TO unavailable_versions")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/views/view-history/versions", "/api/views/view-history/versions/1"} {
		workbenchRequest(t, mux, "GET", path+"?sessionId=own", nil, 500)
	}
}

func TestIntegrationWorkbenchMetricsFailClosed(t *testing.T) {
	m, mux := setupWorkbench(t)
	mux.HandleFunc("GET /api/metrics", m.handleMetrics)
	storeExec := func(query string) {
		t.Helper()
		if err := m.store.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(query); return err }); err != nil {
			t.Fatal(err)
		}
	}
	storeExec("CREATE TABLE tasks(id TEXT PRIMARY KEY,session_id TEXT,status TEXT,attempt INTEGER,created_at INTEGER,updated_at INTEGER)")
	storeExec("CREATE TABLE sessions(id TEXT PRIMARY KEY,title TEXT,archived INTEGER,created_at INTEGER)")
	for _, table := range []string{"events", "turn_metrics", "messages", "tasks", "sessions"} {
		t.Run(table, func(t *testing.T) {
			storeExec("ALTER TABLE " + table + " RENAME TO unavailable")
			defer storeExec("ALTER TABLE unavailable RENAME TO " + table)
			workbenchRequest(t, mux, "GET", "/api/metrics?window=30d&timezone=UTC", nil, 500)
			if table != "sessions" {
				workbenchRequest(t, mux, "GET", "/api/stats?metric=tasks", nil, 500)
			}
		})
	}
	if got := workbenchRequest(t, mux, "GET", "/api/metrics?range=7d", nil, 200)["totals"].(map[string]any)["totalTokens"]; got != float64(0) {
		t.Fatal(got)
	}
}
