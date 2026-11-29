package memory

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"simo/internal/core/eventlog"
	corememory "simo/internal/core/memory"
	"simo/internal/core/store"
	"simo/internal/modules/sessions"
	"simo/internal/platform/sqlite"
)

func memorySQL(t *testing.T, m *Module, query string, args ...any) {
	t.Helper()
	if err := m.store.Write(t.Context(), func(tx *sql.Tx) error { _, err := tx.Exec(query, args...); return err }); err != nil {
		t.Fatal(err)
	}
}
func memoryScalar[T int | string](t *testing.T, m *Module, query string, args ...any) T {
	t.Helper()
	var v T
	if err := m.store.QueryRow(t.Context(), query, args...).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}
func memoryJSON(t *testing.T, m *Module, method, path, body string, code int) map[string]any {
	t.Helper()
	w, obj := memoryRequest(t, m, method, path, body)
	if w.Code != code {
		t.Fatalf("%s %s: %d, expected %d (%s)", method, path, w.Code, code, w.Body.String())
	}
	return obj
}

func TestIntegrationLegacyMigrationRollbackAndRetry(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(ctx, "memory", migrations()[:1]); err != nil {
		t.Fatal(err)
	}
	m := testModuleOn(t, db)
	for index, id := range []string{"old-yellow", "old-blue"} {
		memorySQL(t, m, `INSERT INTO memory_items(id,kind,scope,key,content,source,authority,confidence,status,version,importance,refs,conflict_with,created_at,updated_at)
			VALUES(?,'fact','domain:catalog','paint',?,'conversation','user',1,'disputed',3,5,'["source-message"]',?,4,9)`, id, id+" pigment", `["old-`+[]string{"blue", "yellow"}[index]+`"]`)
	}
	memorySQL(t, m, `INSERT INTO memory_conflicts VALUES('original-pair','old-yellow','old-blue','conflicting reports',7)`)
	memorySQL(t, m, `INSERT INTO memory_item_history(item_id,kind,scope,content,source,authority,confidence,status,version,created_at,updated_at)
		VALUES('old-blue','fact','domain:catalog','previous paint','conversation','user',1,'active',2,2,3)`)
	if err := db.Migrate(ctx, "memory", migrations()[:6]); err != nil {
		t.Fatal(err)
	}
	// Simulate a failed upgrade and verify its data and schema changes roll back together.
	memorySQL(t, m, `CREATE TRIGGER block_migration BEFORE UPDATE ON memories BEGIN SELECT RAISE(ABORT,'controlled write failure'); END`)
	if err := db.Migrate(ctx, "memory", migrations()); err == nil {
		t.Fatal("migration did not report write failure")
	}
	if got := memoryScalar[int](t, m, `SELECT max(version) FROM schema_migrations WHERE module='memory'`); got != 6 {
		t.Fatal(got)
	}
	if got := memoryScalar[string](t, m, `SELECT raw_refs_json FROM memories WHERE id='old-blue'`); got != "[]" {
		t.Fatal(got)
	}
	memorySQL(t, m, `DROP TRIGGER block_migration`)
	for i := 0; i < 2; i++ {
		if err := db.Migrate(ctx, "memory", migrations()); err != nil {
			t.Fatal(err)
		}
	}
	if got := memoryScalar[int](t, m, `SELECT COUNT(*) FROM memories WHERE raw_refs_json='["source-message"]' AND status='disputed' AND version=3 AND json_array_length(conflict_with_json)=1`); got != 2 {
		t.Fatal(got)
	}
	if got := memoryScalar[int](t, m, `SELECT COUNT(*) FROM memory_item_history WHERE item_id='old-blue' AND version=2`); got != 1 {
		t.Fatal(got)
	}
	if got := memoryScalar[int](t, m, `SELECT COUNT(*) FROM conflicts WHERE id='original-pair'`); got != 1 {
		t.Fatal(got)
	}
	status := memoryJSON(t, m, "GET", "/api/memory/maintenance", "", 200)
	if status["legacyItems"] != 2.0 || status["items"] != 2.0 || status["missingItems"] != 0.0 {
		t.Fatalf("migration status: %v", status)
	}
	t.Setenv("SIMO_MEMORY_V3", "off")
	legacy := testModuleOn(t, db)
	status = memoryJSON(t, legacy, "GET", "/api/memory/maintenance", "", 200)
	if status["readModel"] != "legacy" {
		t.Fatal(status)
	}
	res, err := legacy.Submit(ctx, corememory.Candidate{Kind: "fact", Scope: "global", Content: "compatible write after rollback"})
	if err != nil || res.Item.ID == "" {
		t.Fatal(res, err)
	}
	if got := memoryScalar[int](t, m, `SELECT COUNT(*) FROM memories WHERE id=?`, res.Item.ID); got != 1 {
		t.Fatal("rollback mode lost dual-write")
	}
}

func TestIntegrationLegacyRetractionRemovesDerivedDataWithoutChangingAttribution(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "before-v7.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(ctx, "memory", migrations()[:1]); err != nil {
		t.Fatal(err)
	}
	m := testModuleOn(t, db)
	memorySQL(t, m, `INSERT INTO memory_items(id,scope,kind,content,source,authority,confidence,status,version,importance,created_at,updated_at) VALUES('retired','global','fact','old proposal','user','user',1,'active',1,5,1,1)`)
	if err := db.Migrate(ctx, "memory", migrations()[:6]); err != nil {
		t.Fatal(err)
	}
	memorySQL(t, m, `UPDATE memories SET owner_agent='agent:owner', attributed_to='reviewer', canonical_refs_json='["proposal"]' WHERE id='retired'`)
	memorySQL(t, m, `INSERT INTO pyramid_nodes(id,entity_id,level,view,text,created_at) VALUES('old-summary','ent-global',1,'what_is','old quotation',1)`)
	memorySQL(t, m, `INSERT INTO pyramid_sources(node_id,source_kind,source_id) VALUES('old-summary','memory','retired')`)
	memorySQL(t, m, `UPDATE memory_items SET status='retracted',version=2,updated_at=3 WHERE id='retired'`)
	if err := db.Migrate(ctx, "memory", migrations()); err != nil {
		t.Fatal(err)
	}
	if n := memoryScalar[int](t, m, `SELECT COUNT(*) FROM memories WHERE id='retired' AND owner_agent='agent:owner' AND attributed_to='reviewer' AND canonical_refs_json='["proposal"]' AND status='retracted' AND version=2 AND updated_at=3`); n != 1 {
		t.Fatal("missing original attribution/mirror", n)
	}
	if n := memoryScalar[int](t, m, `SELECT COUNT(*) FROM memory_fts_v3 WHERE memory_id='retired'`); n != 0 {
		t.Fatal("stale index", n)
	}
	if n := memoryScalar[int](t, m, `SELECT COUNT(*) FROM pyramid_nodes WHERE id='old-summary' AND status='stale' AND invalid_at=3`); n != 1 {
		t.Fatal("stale summary still active", n)
	}
}

func TestIntegrationRebuildAtomicityAndRecall(t *testing.T) {
	m := newTestMemory(t)
	ctx := t.Context()
	c := corememory.Candidate{Kind: "fact", Scope: "domain:paint", Content: "indigo mineral pigment", Refs: []string{"sample-source"}}
	res, err := m.Submit(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	memorySQL(t, m, `DELETE FROM memory_fts_v3 WHERE memory_id=?`, res.Item.ID)
	status := memoryJSON(t, m, "GET", "/api/memory/maintenance", "", 200)
	if status["missingItems"] != 1.0 {
		t.Fatal(status)
	}
	memorySQL(t, m, `CREATE TRIGGER fail_vector BEFORE INSERT ON recall_vectors BEGIN SELECT RAISE(ABORT,'controlled index fault'); END`)
	memoryJSON(t, m, "POST", "/api/maintenance/memory/rebuild", "", 500)
	status = memoryJSON(t, m, "GET", "/api/memory/maintenance", "", 200)
	if status["missingItems"] != 1.0 || status["lastRebuiltAt"] != 0.0 {
		t.Fatalf("failed reindex committed changes %v", status)
	}
	memorySQL(t, m, `DROP TRIGGER fail_vector`)
	for i := 0; i < 2; i++ {
		if got := memoryJSON(t, m, "POST", "/api/maintenance/memory/rebuild", "", 200); got["rebuilt"] != true || got["vectors"].(map[string]any)["documents"] != 1.0 {
			t.Fatal(got)
		}
	}
	status = memoryJSON(t, m, "GET", "/api/memory/maintenance", "", 200)
	if status["missingItems"] != 0.0 || status["indexedItems"] != 1.0 || status["lastRebuiltAt"] == 0.0 {
		t.Fatal(status)
	}
	for _, mode := range []string{"R1", "R2"} {
		t.Setenv("SIMO_RECALL_R2", map[string]string{"R1": "off", "R2": "on"}[mode])
		t.Setenv("SIMO_RECALL_VECTOR", "1")
		resp := memoryJSON(t, m, "GET", "/api/memory/recall?q=indigo", "", 200)
		if resp["mode"] != mode || resp["vectorEnabled"] != true {
			t.Fatal(resp)
		}
		items := resp["items"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["itemId"] != res.Item.ID || items[0].(map[string]any)["cite"] == "" {
			t.Fatal(items)
		}
		if resp["trace"].(map[string]any)["queryPlan"].(map[string]any)["hopLimit"] != map[string]float64{"R1": 1, "R2": 2}[mode] {
			t.Fatal(resp["trace"])
		}
	}
	memoryJSON(t, m, "GET", "/api/memory/recall", "", 400)
	memorySQL(t, m, `DROP TABLE recall_vector_terms`)
	memoryJSON(t, m, "POST", "/api/maintenance/memory/rebuild", "", 500)
	resp := memoryJSON(t, m, "GET", "/api/memory/recall?q=indigo", "", 200)
	warn := resp["warnings"].([]any)
	if !containsJSON(warn, "vector_unavailable") || len(resp["items"].([]any)) != 1 {
		t.Fatal(resp)
	}
}

func containsJSON(a []any, v string) bool {
	for _, x := range a {
		if x == v {
			return true
		}
	}
	return false
}

func TestIntegrationConsolidationPendingIdentityAndConcurrency(t *testing.T) {
	m := newTestMemory(t)
	ctx := t.Context()
	add := func(id, text string) {
		memorySQL(t, m, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at) VALUES(?,'paint','user',?,'pending',101)`, id, text)
	}
	add("msg-z", "记住，项目代号是夜蓝")
	got := memoryJSON(t, m, "POST", "/api/maintenance/memory/consolidate", `{"sessionId":"paint"}`, 200)
	if got["job"].(map[string]any)["status"] != "done" {
		t.Fatal(got)
	}
	add("msg-a", "记住，项目交付物必须使用红色封面")
	memorySQL(t, m, `CREATE TRIGGER stop_audit BEFORE INSERT ON memory_writeback_audit BEGIN SELECT RAISE(ABORT,'controlled interruption'); END`)
	before := memoryScalar[int](t, m, `SELECT COUNT(*) FROM memory_items`)
	if _, _, err := m.consolidate(ctx, "paint", "", "manual", 10, false); err == nil {
		t.Fatal("expected failure")
	}
	if memoryScalar[int](t, m, `SELECT COUNT(*) FROM memory_items`) != before || memoryScalar[int](t, m, `SELECT COUNT(*) FROM memory_consolidation_jobs`) != 1 {
		t.Fatal("partial consolidation committed")
	}
	memorySQL(t, m, `DROP TRIGGER stop_audit`)
	var wg sync.WaitGroup
	ids := make(chan string, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, j, err := m.consolidate(ctx, "paint", "", "manual", 10, false)
			if err != nil || !res.OK {
				t.Error(res, err)
				return
			}
			ids <- j.ID
		}()
	}
	wg.Wait()
	close(ids)
	var job string
	for id := range ids {
		if job != "" && job != id {
			t.Fatal(job, id)
		}
		job = id
	}
	if memoryScalar[int](t, m, `SELECT COUNT(*) FROM memory_consolidated_messages`) != 2 {
		t.Fatal("non-sequential incoming IDs lost")
	}
	resp := memoryJSON(t, m, "GET", "/api/memory/consolidation?sessionId=paint", "", 200)
	if resp["total"] != 2.0 {
		t.Fatal(resp)
	}
	for _, id := range []string{"msg-a", "msg-z"} {
		if memoryScalar[int](t, m, `SELECT COUNT(*) FROM raw_messages WHERE id=?`, id) != 1 {
			t.Fatal(id)
		}
	}
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "off")
	memoryJSON(t, m, "POST", "/api/maintenance/memory/consolidate", `{"sessionId":"paint"}`, 409)
	memoryJSON(t, m, "POST", "/api/maintenance/memory/consolidate", "{", 400)
}

func TestIntegrationMaintenanceIsLocalAndBrowserSameOrigin(t *testing.T) {
	m := newTestMemory(t)
	mux := http.NewServeMux()
	m.Register(mux)
	for _, path := range []string{"/api/memory/maintenance", "/api/memory/recall?q=a", "/api/memory/consolidation", "/api/maintenance/memory/rebuild", "/api/maintenance/memory/consolidate"} {
		method := "GET"
		if strings.Contains(path, "/api/maintenance/") {
			method = "POST"
		}
		req := httptest.NewRequest(method, path, nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatalf("%s remote %d", path, w.Code)
		}
		if method == "POST" {
			req.RemoteAddr = "127.0.0.1:24555"
			req.Header.Set("Sec-Fetch-Site", "cross-site")
			w = httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != 403 {
				t.Fatalf("%s cross-site %d", path, w.Code)
			}
		}
	}
}

func TestIntegrationRebuildPreservesEdgeCitations(t *testing.T) {
	m := newTestMemory(t)
	memorySQL(t, m, `INSERT INTO entity_relations(id,from_entity,to_entity,rel_type,source,confidence,valid_from,created_at,attrs_json) VALUES('r','a','b','references','canonical',1,1,1,'{"sourceItem":"source-1","sourceVersion":3}')`)
	for i := 0; i < 2; i++ {
		resp := memoryJSON(t, m, "POST", "/api/maintenance/memory/rebuild", "", 200)
		if resp["edges"] != 1.0 {
			t.Fatal(resp)
		}
	}
	if memoryScalar[int](t, m, `SELECT COUNT(*) FROM recall_edges WHERE edge_id='r' AND source_item='source-1' AND source_version=3 AND ((direction='forward' AND src_entity='a') OR (direction='reverse' AND src_entity='b'))`) != 2 {
		t.Fatal("rebuild lost citation or reverse direction")
	}
}

func TestIntegrationReadErrorsAreObservable(t *testing.T) {
	m, db := newTestMemoryWithDB(t)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/memory/maintenance", "/api/memory/consolidation"} {
		memoryJSON(t, m, "GET", path, "", 500)
	}
}

func TestIntegrationRecallProtectsPrivateAndDisputedEvidence(t *testing.T) {
	m := newTestMemory(t)
	add := func(scope, owner, body, sensitivity string) string {
		r, err := m.Submit(t.Context(), corememory.Candidate{Content: body, Scope: scope, OwnerAgent: owner, Sensitivity: sensitivity})
		if err != nil {
			t.Fatal(err)
		}
		return r.Item.ID
	}
	marker := add("domain:session-x", "agent:simo", "indigo specimen teal", "sensitive")
	foreign := add("domain:session-y", "agent:other", "indigo specimen amber", "sensitive")
	published := add("global", "agent:simo", "indigo specimen copper", "normal")
	memoryJSON(t, m, "POST", "/api/maintenance/memory/rebuild", "", 200)
	t.Setenv("SIMO_RECALL_VECTOR", "1")
	check := func(session string, allowed []string, blocked ...string) {
		t.Helper()
		w, obj := memoryRequest(t, m, "GET", "/api/memory/recall?q=indigo&agentId=agent:other&sessionId="+session, "")
		if w.Code != 200 {
			t.Fatal(obj)
		}
		for _, id := range allowed {
			if !strings.Contains(w.Body.String(), id) {
				t.Fatalf("missing %s", id)
			}
		}
		for _, id := range blocked {
			if strings.Contains(w.Body.String(), id) {
				t.Fatalf("unexpected evidence %s", id)
			}
		}
	}
	check("x", []string{marker, published}, foreign)
	check("y", []string{published}, marker, foreign)
	memorySQL(t, m, `UPDATE memories SET status='disputed' WHERE id=?`, published)
	w, _ := memoryRequest(t, m, "GET", "/api/memory/recall?q=indigo&sessionId=none&includeDisputed=false", "")
	if strings.Contains(w.Body.String(), published) {
		t.Fatal("disputed item present after opt out")
	}
	w, _ = memoryRequest(t, m, "GET", "/api/memory/recall?q=indigo&sessionId=none", "")
	if !strings.Contains(w.Body.String(), `"trust":"disputed"`) {
		t.Fatal("contradiction was not labeled")
	}
}

func TestIntegrationRecallGraphRoutingAndBudget(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	m := newTestMemory(t)
	seed := `{"entities":[{"id":"a","kind":"person","name":"阿岚","aliases":["Lan"]},{"id":"b","kind":"org","name":"研究所"},{"id":"c","kind":"place","name":"山城"}],"relations":[{"id":"ab","from_entity":"a","to_entity":"b","rel_type":"works_at","source_item":"proof","source_version":2},{"id":"bc","from_entity":"b","to_entity":"c","rel_type":"located_in","source_item":"proof","source_version":2}],"memoryItems":[{"id":"proof","content":"双跳来源","version":2,"entityRefs":["b"]}]}`
	memoryJSON(t, m, "POST", "/api/debug/recall/seed", seed, 200)
	for _, mode := range []string{"r1", "r2"} {
		t.Setenv("SIMO_RECALL_R2", mode)
		got := memoryJSON(t, m, "POST", "/api/debug/recall", `{"query":"Lan","budget":{"maxHop":4,"tokenBudget":1}}`, 200)
		paths := got["paths"].([]any)
		maxHops := 0
		for _, val := range paths {
			p := val.(map[string]any)
			hops := len(p["edges"].([]any))
			if hops > maxHops {
				maxHops = hops
			}
			for _, c := range p["cite"].([]any) {
				if c != "[mem:proof@2]" {
					t.Fatal(c)
				}
			}
		}
		if maxHops != map[string]int{"r1": 1, "r2": 2}[mode] || len(got["items"].([]any)) != 0 || !containsJSON(got["warnings"].([]any), "hop_capped") {
			t.Fatal(mode, got)
		}
	}
	for _, change := range []string{`UPDATE recall_edges SET source_item='nonexistent' WHERE edge_id='ab'`, `UPDATE recall_edges SET source_item='proof',source_version=77 WHERE edge_id='ab'`, `UPDATE recall_edges SET source_version=2,valid_to=1 WHERE edge_id='ab'`} {
		memorySQL(t, m, change)
		out := memoryJSON(t, m, "POST", "/api/debug/recall", `{"query":"Lan"}`, 200)
		if len(out["paths"].([]any)) != 0 {
			t.Fatal("unverifiable or expired relation returned", out)
		}
	}
	w, _ := memoryRequest(t, m, "POST", "/api/debug/recall", "{garbled")
	if w.Code != 400 {
		t.Fatalf("malformed recall returned %d", w.Code)
	}
}

func TestIntegrationGraphRespectsDepthAndFilters(t *testing.T) {
	m := newTestMemory(t)
	ids := []string{"alpha", "bravo", "charlie", "delta"}
	for _, id := range ids {
		memorySQL(t, m, `INSERT INTO entities(id,name,kind,canonical_name,created_at,updated_at) VALUES(?,?,'project',?,1,1)`, id, id, id)
	}
	for i, kind := range []string{"about", "about", "references"} {
		memorySQL(t, m, `INSERT INTO entity_relations(id,from_entity,to_entity,rel_type,source,valid_from,created_at) VALUES(?,?,?,?,'canonical',1,1)`, kind+ids[i], ids[i], ids[i+1], kind)
	}
	for _, tc := range []struct {
		query        string
		nodes, edges int
	}{{"entityId=alpha", 2, 1}, {"entityId=alpha&depth=2", 3, 2}, {"entityId=alpha&depth=2&limitNodes=2", 2, 1}, {"entityId=charlie&depth=2&relTypes=references", 2, 1}, {"entityId=nobody&depth=2", 0, 0}, {"entityId=alpha&depth=3", 0, 0}} {
		resp := memoryJSON(t, m, "GET", "/api/memory/graph?"+tc.query, "", 200)
		n, e := len(resp["nodes"].([]any)), len(resp["edges"].([]any))
		if n != tc.nodes || e != tc.edges {
			t.Errorf("%s got nodes=%d edges=%d", tc.query, n, e)
		}
	}
}

func TestIntegrationModuleConsumesPersistedSessionAndTaskEvents(t *testing.T) {
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "off")
	m := newTestMemory(t)
	ch := make(chan eventlog.Event, 10)
	add := func(kind string, seq int, payload any) {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		ch <- eventlog.Event{ID: int64(seq), Type: kind, Payload: raw, At: int64(200 + seq)}
	}
	add(eventlog.TypeMessageCreated, 1, map[string]any{"id": "source-a", "sessionId": "sample", "role": "user", "text": "记住，项目名称为档案", "at": 201})
	add(eventlog.TypeMessageCreated, 2, map[string]any{"id": "source-a", "sessionId": "sample", "role": "user", "text": "意外的重复更改", "at": 202})
	add(eventlog.TypeToolCall, 3, map[string]any{"sessionId": "sample"})
	add(eventlog.TypeTaskReport, 4, map[string]any{"sessionId": "sample"})
	add(eventlog.TypeTaskCreated, 5, map[string]any{"id": "probe", "title": "整理档案"})
	add(eventlog.TypeTaskUpdated, 6, map[string]any{"id": "probe", "status": "running"})
	add(eventlog.TypeTaskUpdated, 7, map[string]any{"id": "probe", "status": "done", "executorAgentId": "builder", "summary": "目录已核对"})
	close(ch)
	m.wg.Add(1)
	m.consumeEvents(ch)
	if got := memoryScalar[string](t, m, `SELECT text FROM raw_messages WHERE id='source-a' AND session_id='sample'`); got != "记住，项目名称为档案" {
		t.Fatal(got)
	}
	if memoryScalar[int](t, m, `SELECT COUNT(*) FROM raw_events`) != 2 {
		t.Fatal("missing task/tool event")
	}
	if got := memoryScalar[string](t, m, `SELECT content FROM memory_items WHERE scope='task:probe'`); !strings.Contains(got, "整理档案") || !strings.Contains(got, "目录已核对") {
		t.Fatal(got)
	}
	if n := memoryScalar[int](t, m, `SELECT COUNT(*) FROM entity_relations WHERE from_entity='ent-task-probe' AND to_entity='ent-agent-builder' AND rel_type='owned_by'`); n != 1 {
		t.Fatal("missing executor relationship", n)
	}
	if err := m.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationConsolidationUsesRealSessionOwnerForManualThresholdAndSchedule(t *testing.T) {
	ctx := t.Context()
	m, db := newTestMemoryWithDB(t)
	svc := sessions.New(store.New(db), m.log)
	if err := db.Migrate(ctx, "sessions", svc.Migrations()); err != nil {
		t.Fatal(err)
	}
	session, err := svc.Create(ctx, "main", "绘画调研")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetOwner(ctx, session.ID, "reviewer"); err != nil {
		t.Fatal(err)
	}
	m.SetSessionLookup(svc.Get)
	m.ctx = ctx
	add := func(id, body string) {
		memorySQL(t, m, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at) VALUES(?,?,'user',?,'pending',201)`, id, session.ID, body)
	}
	add("written", "记住，项目代号是青鹤")
	out := memoryJSON(t, m, "POST", "/api/maintenance/memory/consolidate", `{"sessionId":"`+session.ID+`","agentId":"unrelated"}`, 200)
	if out["job"].(map[string]any)["agentId"] != "agent:reviewer" {
		t.Fatal(out)
	}
	t.Setenv("SIMO_MEMORY_CONSOLIDATE_THRESHOLD", "1")
	add("threshold", "记住，任务交付物使用青蓝色包装")
	m.maybeConsolidateTrigger(session.ID)
	m.wg.Wait()
	add("scheduled", "今后我们约定核对交付文件的版本")
	for i := 0; i < 2; i++ {
		if err := m.consolidatePendingSessions(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := memoryScalar[int](t, m, `SELECT COUNT(DISTINCT trigger) FROM memory_consolidation_jobs WHERE agent_id='agent:reviewer' AND status='done'`); n != 3 {
		t.Fatal(n)
	}
	if n := memoryScalar[int](t, m, `SELECT COUNT(*) FROM memory_consolidated_messages`); n != 3 {
		t.Fatal(n)
	}
	if n := memoryScalar[int](t, m, `SELECT COUNT(*) FROM entity_relations WHERE from_entity=? AND to_entity='ent-agent-reviewer' AND rel_type='owned_by' AND valid_to=0`, "ent-domain-session-"+session.ID); n != 1 {
		t.Fatal(n)
	}
}

func TestIntegrationSessionRecallIncludesConsolidatedFactsOnlyWithinScope(t *testing.T) {
	m := newTestMemory(t)
	ids := map[string]string{}
	for scope, content := range map[string]string{"domain:session-home": "catalog copper from desk", "domain:session-other": "catalog private notebook", "global": "catalog public handbook", "task:active": "catalog task binder", "task:elsewhere": "catalog held elsewhere"} {
		item, err := m.Submit(t.Context(), corememory.Candidate{Scope: scope, Content: content})
		if err != nil {
			t.Fatal(err)
		}
		ids[scope] = item.Item.ID
	}
	for _, mode := range []string{"R1", "R2"} {
		t.Setenv("SIMO_RECALL_R2", mode)
		req := corememory.SearchRequest{SessionID: "home", AgentID: "agent:simo", TaskID: "active", Scopes: []string{"global"}, Query: "catalog", Limit: 8, MaxChars: 200}
		result, err := m.Search(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, i := range result.Items {
			seen[i.ID] = true
			if len(i.Cite) == 0 {
				t.Fatalf("uncited %v", i)
			}
		}
		for _, scope := range []string{"domain:session-home", "global", "task:active"} {
			if !seen[ids[scope]] {
				t.Fatalf("%s missed %s: %v", mode, scope, result.Items)
			}
		}
		if seen[ids["domain:session-other"]] || seen[ids["task:elsewhere"]] {
			t.Fatal("foreign session/task in context")
		}
	}
	pub := memoryJSON(t, m, "GET", "/api/memory/items?q=catalog&type=semantic&scope=task:,domain:session-home", "", 200)
	if pub["total"] != 3.0 {
		t.Fatalf("multi-scope V3 filtered listing: %v", pub)
	}
}

func TestIntegrationSessionRecallPrioritizesLiteralEvidenceAndReadsHistoricalOwner(t *testing.T) {
	m := newTestMemory(t)
	for _, body := range strings.Fields("pencil eraser ink crayon chalk brush charcoal paper") {
		if _, err := m.Submit(t.Context(), corememory.Candidate{Scope: "global", Content: body + " materials"}); err != nil {
			t.Fatal(err)
		}
	}
	wanted, err := m.Submit(t.Context(), corememory.Candidate{Scope: "domain:session-home", Content: "ultramarine pigment", OwnerAgent: "agent:keeper", Sensitivity: "sensitive"})
	if err != nil {
		t.Fatal(err)
	}
	for _, agent := range []string{"keeper", "agent:keeper"} {
		res, err := m.Search(t.Context(), corememory.SearchRequest{SessionID: "home", AgentID: agent, Query: "ultramarine", Limit: 1})
		if err != nil || len(res.Items) != 1 || res.Items[0].ID != wanted.Item.ID {
			t.Fatal(agent, err, res)
		}
	}
	restricted, err := m.Search(t.Context(), corememory.SearchRequest{SessionID: "home", AgentID: "other", Query: "ultramarine", Limit: 1})
	if err != nil || len(restricted.Items) != 0 {
		t.Fatal(restricted, err)
	}
	match, err := m.Submit(t.Context(), corememory.Candidate{Scope: "global", Content: "ultramarine mineral paint"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.Search(t.Context(), corememory.SearchRequest{SessionID: "another", Query: "ultramarine", Limit: 1})
	if err != nil || len(res.Items) != 1 || res.Items[0].ID != match.Item.ID {
		t.Fatal(res, err)
	}
}

func TestIntegrationPublicErrorsAfterUnavailableStore(t *testing.T) {
	m, db := newTestMemoryWithDB(t)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"entities", "entities/one", "agents", "agents/simo/memory", "canonical/one", "items/one", "items?type=semantic", "pyramid", "graph?entityId=one", "scopes", "conflicts", "recall?q=one"} {
		resp := memoryJSON(t, m, "GET", "/api/memory/"+path, "", 500)
		if resp["ok"] != false {
			t.Fatalf("%s response %v", path, resp)
		}
	}
}

func TestIntegrationContextRecallRecordsRedactedEvidenceOnlyForChat(t *testing.T) {
	m := newTestMemory(t)
	body := "lilac source with a private note"
	item, err := m.Submit(t.Context(), corememory.Candidate{Content: body, Scope: "domain:session-x"})
	if err != nil {
		t.Fatal(err)
	}
	preview := memoryJSON(t, m, "GET", "/api/memory/recall?sessionId=x&q=lilac&trace=full", "", 200)
	trace := preview["trace"].(map[string]any)
	if _, exists := trace["selected"]; exists {
		t.Fatal(trace)
	}
	if n := memoryScalar[int](t, m, `SELECT count(*) FROM events WHERE type='memory.recall'`); n != 0 {
		t.Fatal("preview wrote audit", n)
	}
	res, err := m.Search(t.Context(), corememory.SearchRequest{SessionID: "x", Query: "lilac"})
	if err != nil || len(res.Items) != 1 {
		t.Fatal(err, res)
	}
	raw := memoryScalar[string](t, m, `SELECT payload FROM events WHERE type='memory.recall' ORDER BY id DESC LIMIT 1`)
	if !strings.Contains(raw, item.Item.ID) || strings.Contains(raw, body) {
		t.Fatal("recall trace has missing citation or raw content", raw)
	}
	_, err = m.Search(t.Context(), corememory.SearchRequest{SessionID: "x", Query: strings.Repeat("蓝", 200) + "尾部不能留在审计记录"})
	if err != nil {
		t.Fatal(err)
	}
	raw = memoryScalar[string](t, m, `SELECT payload FROM events WHERE type='memory.recall' ORDER BY id DESC LIMIT 1`)
	if strings.Contains(raw, "尾部不能留在审计记录") {
		t.Fatal("unbounded input stored")
	}
}

func TestIntegrationPartialReferenceReadFailsAndCanRetry(t *testing.T) {
	m := newTestMemory(t)
	res, err := m.Submit(t.Context(), corememory.Candidate{Scope: "global", Content: "new paint", Refs: []string{"source"}})
	if err != nil {
		t.Fatal(err)
	}
	detail := "/api/memory/items/" + res.Item.ID
	memorySQL(t, m, `ALTER TABLE memory_entities RENAME TO offline_entity_refs`)
	memoryJSON(t, m, "GET", detail, "", 500)
	memorySQL(t, m, `ALTER TABLE offline_entity_refs RENAME TO memory_entities`)
	item := memoryJSON(t, m, "GET", detail, "", 200)
	refs := item["canonicalRefs"].([]any)
	if len(refs) != 1 {
		t.Fatal(item)
	}
	canonical := "/api/memory/canonical/" + refs[0].(string)
	memorySQL(t, m, `ALTER TABLE mentions RENAME TO offline_mentions`)
	memoryJSON(t, m, "GET", canonical, "", 500)
	memorySQL(t, m, `ALTER TABLE offline_mentions RENAME TO mentions`)
	memoryJSON(t, m, "GET", canonical, "", 200)
}

func TestIntegrationChatQuestionsSearchTheIndexWithinSessionScopes(t *testing.T) {
	m := newTestMemory(t)
	add := func(scope, text string) string {
		item, err := m.Submit(t.Context(), corememory.Candidate{Scope: scope, Content: text})
		if err != nil {
			t.Fatal(err)
		}
		return item.Item.ID
	}
	note := add("domain:session-local", "我之前的绘画项目代号是青鹤")
	add("domain:session-elsewhere", "另一个绘画项目代号是红鹤")
	add("global", "cobalt ultramarine pigment recipe")
	for _, mode := range []string{"r1", "r2"} {
		t.Setenv("SIMO_RECALL_R2", mode)
		search, err := m.Search(t.Context(), corememory.SearchRequest{SessionID: "local", Query: "请问之前提过的项目代号是什么？", Limit: 1})
		if err != nil || len(search.Items) != 1 || search.Items[0].ID != note {
			t.Fatal(mode, search, err)
		}
		public, err := m.Search(t.Context(), corememory.SearchRequest{SessionID: "local", Query: "Which mineral pigment recipe should I use?", Limit: 1})
		if err != nil || len(public.Items) != 1 || !strings.Contains(public.Items[0].Content, "ultramarine") {
			t.Fatal(mode, public, err)
		}
	}
}

func TestIntegrationVectorIndexDistinguishesUnmatchedAndUnavailable(t *testing.T) {
	m := newTestMemory(t)
	t.Setenv("SIMO_RECALL_VECTOR", "1")
	for _, body := range []string{"青", "ultramarine pigment"} {
		if _, err := m.Submit(t.Context(), corememory.Candidate{Scope: "global", Content: body}); err != nil {
			t.Fatal(err)
		}
	}
	status := memoryJSON(t, m, "POST", "/api/maintenance/memory/rebuild", "", 200)
	if got := status["vectors"].(map[string]any)["documents"]; got != 1.0 {
		t.Fatal(got)
	}
	for _, query := range []string{"单", "无关字句"} {
		hits, err := m.SearchVector(t.Context(), query, 4)
		if err != nil || len(hits) != 0 {
			t.Fatal(query, hits, err)
		}
	}
	memorySQL(t, m, `UPDATE recall_vectors SET vector_json='invalid' WHERE kind='memory'`)
	result := memoryJSON(t, m, "GET", "/api/memory/recall?q=ultramarine", "", 200)
	if !containsJSON(result["warnings"].([]any), "vector_unavailable") || len(result["items"].([]any)) != 1 {
		t.Fatal(result)
	}
	memoryJSON(t, m, "POST", "/api/maintenance/memory/rebuild", "", 200)
	memorySQL(t, m, `DROP TABLE memory_fts_v3`)
	result = memoryJSON(t, m, "GET", "/api/memory/recall?q=ultramarine", "", 200)
	if !containsJSON(result["warnings"].([]any), "fts_unavailable") || len(result["items"].([]any)) != 1 {
		t.Fatal(result)
	}
}
