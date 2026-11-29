package memory

import (
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	corememory "simo/internal/core/memory"
)

func TestIntegrationI95LegacyMemoryReadFaultsAreDistinctFromEmptyAndUsageIsTransactional(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	top := contractSubmit(t, m, corememory.Candidate{Content: "库房交付清单 上联", Importance: 10}, "accepted")
	other := contractSubmit(t, m, corememory.Candidate{Content: "库房交付清单 下联", Importance: 1}, "accepted")
	find := "/api/memory?q=" + url.QueryEscape("交付清单")
	memorySQL(t, m, fmt.Sprintf(`CREATE TRIGGER reject_usage BEFORE UPDATE OF strength ON memory_items WHEN OLD.id='%s' BEGIN SELECT RAISE(ABORT,'fixture usage write failed'); END`, other.ID))
	got := i95MemoryRequest(t, server, http.MethodGet, find+"&maxChars=200&limit=1000", "", 200)
	if got["total"] != float64(2) || got["items"].([]any)[0].(map[string]any)["id"] != top.ID ||
		memoryScalar[int](t, m, `SELECT COALESCE(SUM(strength),0) FROM memory_items`) != 0 {
		t.Fatalf("failed optional usage commit modified some rows or impaired search: %#v", got)
	}
	memorySQL(t, m, `DROP TRIGGER reject_usage`)
	got = i95MemoryRequest(t, server, http.MethodGet, find+"&maxChars=1", "", 200)
	if got["total"] != float64(1) || got["items"].([]any)[0].(map[string]any)["id"] != top.ID ||
		memoryScalar[int](t, m, `SELECT strength FROM memory_items WHERE id=?`, top.ID) != 1 ||
		memoryScalar[int](t, m, `SELECT strength FROM memory_items WHERE id=?`, other.ID) != 0 {
		t.Fatalf("character budget bumped an unreturned item: %#v", got)
	}
	empty := i95MemoryRequest(t, server, http.MethodGet, "/api/memory?q="+url.QueryEscape("未保存的其他内容")+"&limit=invalid", "", 200)
	if empty["total"] != float64(0) || !reflect.DeepEqual(empty["items"], []any{}) {
		t.Fatalf("valid unknown search result must be an empty list: %#v", empty)
	}
	memorySQL(t, m, `UPDATE memory_items SET version='bad on-disk version' WHERE id=?`, other.ID)
	for _, path := range []string{"/api/memory", find, "/api/memory?q=" + url.QueryEscape("库"), "/api/memory/items"} {
		if fail := i95MemoryRequest(t, server, http.MethodGet, path, "", 500); fail["ok"] != false || fail["items"] != nil {
			t.Fatalf("%s published data before its unreadable record: %#v", path, fail)
		}
	}
	memorySQL(t, m, `UPDATE memory_items SET version=1 WHERE id=?`, other.ID)
	memorySQL(t, m, `ALTER TABLE memory_fts RENAME TO delayed_fts`)
	i95MemoryRequest(t, server, http.MethodGet, find, "", 500)
	memorySQL(t, m, `ALTER TABLE delayed_fts RENAME TO memory_fts`)
	got = i95MemoryRequest(t, server, http.MethodGet, find, "", 200)
	if got["total"] != float64(2) {
		t.Fatalf("recovering FTS did not restore both items: %#v", got)
	}
}

func TestIntegrationI95LegacyQueriesKeepOldReferenceShapeAndBoundLargeWorkspaceLists(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const scope = "domain:records"
	const q = "收件回执"
	first := contractSubmit(t, m, corememory.Candidate{Scope: scope, Content: q + " 查验客户签章", Refs: []string{"original-note"}}, "accepted")
	other := contractSubmit(t, m, corememory.Candidate{Scope: "domain:other", Content: q + " 外部项目"}, "accepted")
	search := "/api/memory/items?q=" + url.QueryEscape(q)
	memorySQL(t, m, `UPDATE memory_items SET refs='invalid old reference list',conflict_with='null' WHERE id=?`, first.ID)
	got := i95MemoryRequest(t, server, http.MethodGet, search+"&scope="+url.QueryEscape(" , "+scope+", "+scope+" "), "", 200)
	if got["total"] != float64(1) {
		t.Fatalf("search did not deduplicate valid requested scopes: %#v", got)
	}
	item := got["items"].([]any)[0].(map[string]any)
	if item["id"] != first.ID || !reflect.DeepEqual(item["refs"], []any{}) {
		t.Fatalf("legacy invalid ref metadata made scoped retrieval unreadable: %#v", item)
	}
	future := time.Now().Add(7 * 24 * time.Hour).UnixMilli()
	memorySQL(t, m, `UPDATE memory_items SET updated_at=?,refs='' WHERE id=?`, future, first.ID)
	futurePage := i95MemoryRequest(t, server, http.MethodGet, search+"&scope="+url.QueryEscape(scope), "", 200)
	futureRows := futurePage["items"].([]any)
	if len(futureRows) != 1 || !reflect.DeepEqual(futureRows[0].(map[string]any)["refs"], []any{}) ||
		futureRows[0].(map[string]any)["score"].(map[string]any)["recency"] != float64(1) ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_items WHERE id=? AND updated_at=?`, first.ID, future) != 1 {
		t.Fatalf("clock-skewed archive read inflated recency or rewrote original metadata: %#v", futurePage)
	}
	invalid := i95MemoryRequest(t, server, http.MethodGet, search+"&scope=not-a-scope", "", 200)
	if invalid["total"] != float64(0) || !reflect.DeepEqual(invalid["items"], []any{}) ||
		memoryScalar[int](t, m, `SELECT strength FROM memory_items WHERE id=?`, other.ID) != 0 {
		t.Fatalf("unknown scope became an unbounded read or touched another workspace: %#v", invalid)
	}
	memorySQL(t, m, `ALTER TABLE memory_items RENAME TO unavailable_legacy_items`)
	for _, uri := range []string{"/api/memory", "/api/memory?q=" + url.QueryEscape("收"), "/api/memory/items", "/api/memory/scopes"} {
		failed := i95MemoryRequest(t, server, http.MethodGet, uri, "", 500)
		if failed["ok"] != false || failed["items"] != nil || failed["scopes"] != nil {
			t.Fatalf("unavailable legacy store was reported as a usable empty archive: %s %#v", uri, failed)
		}
	}
	memorySQL(t, m, `ALTER TABLE unavailable_legacy_items RENAME TO memory_items`)
	const scopesPath = "/api/memory/scopes"
	originalScopes := i95MemoryRequest(t, server, http.MethodGet, scopesPath, "", 200)
	memorySQL(t, m, `ALTER TABLE memory_items RENAME TO retained_scope_items;
		CREATE VIEW memory_items AS SELECT id,status,
			CASE WHEN scope='domain:records' THEN NULL ELSE scope END AS scope
		FROM retained_scope_items`)
	if missingScope := i95MemoryRequest(t, server, http.MethodGet, scopesPath, "", 500); missingScope["scopes"] != nil ||
		missingScope["error"] != "读取记忆作用域失败" {
		t.Fatalf("an unscoped legacy row returned accidental workspace counts: %#v", missingScope)
	}
	memorySQL(t, m, `DROP VIEW memory_items; ALTER TABLE retained_scope_items RENAME TO memory_items`)
	if recovered := i95MemoryRequest(t, server, http.MethodGet, scopesPath, "", 200); !reflect.DeepEqual(recovered, originalScopes) {
		t.Fatalf("restoring scope data changed workspace counts: %#v", recovered)
	}
	memorySQL(t, m, `WITH RECURSIVE backlog(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM backlog WHERE n<501)
		INSERT INTO memory_items(id,kind,scope,content,source,authority,confidence,status,version,importance,created_at,updated_at)
		SELECT printf('legacy-%03d',n),'fact','domain:archive',printf('legacy archived note %d',n),
			'conversation','inferred',0.5,'active',1,5,n,n FROM backlog`)
	page := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items?scope=domain%3Aarchive&limit=501", "", 200)
	rows := page["items"].([]any)
	if page["total"] != float64(500) || len(rows) != 500 || rows[0].(map[string]any)["id"] != "legacy-501" ||
		rows[499].(map[string]any)["id"] != "legacy-002" {
		t.Fatalf("legacy oversized workspace list lost page bounds or deterministic age order: limit=%d total=%v", len(rows), page["total"])
	}
}

func TestIntegrationI95LegacyAuthorityUpgradeKeepsThePriorVersionUntilTheWholeWriteCommits(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	base := corememory.Candidate{Scope: "domain:dispatch", Kind: "fact", Key: "delivery-window", Content: "南库周二签收", Importance: 2, Confidence: 0.3}
	first := contractSubmit(t, m, base, "accepted")
	path := "/api/memory/items?scope=" + url.QueryEscape(base.Scope) + "&status=active"
	invalid := []struct {
		candidate corememory.Candidate
		reason    string
	}{
		{corememory.Candidate{Content: "未注明来源的意见", Assertion: "opinion"}, "观点记忆需要注明归属"},
		{corememory.Candidate{Content: " "}, "记忆候选内容不能为空"},
		{corememory.Candidate{Content: strings.Repeat("字", 2001)}, "超过 2000 字符"},
		{corememory.Candidate{Content: "另一个普通记忆", Scope: "bad scope"}, "无效的记忆作用域"},
		{corememory.Candidate{Content: "拒绝未经定义的写法", Mode: "unrecognized"}, "未知的候选模式"},
	}
	for _, input := range invalid {
		if result, err := m.Submit(t.Context(), input.candidate); err == nil || !strings.Contains(err.Error(), input.reason) || result.Item.ID != "" {
			t.Fatalf("invalid candidate created a receipt: %+v / %v", result, err)
		}
	}
	if count := memoryScalar[int](t, m, `SELECT count(*) FROM memory_candidates`); count != 1 {
		t.Fatalf("invalid submissions wrote candidate records: %d", count)
	}
	improved := base
	improved.Importance, improved.Confidence = 12, 0.9
	merged := contractSubmit(t, m, improved, "merged")
	if merged.ID != first.ID || merged.Version != 2 || merged.Importance != 10 || merged.Confidence != 0.9 {
		t.Fatalf("same content failed to preserve identity and improve bounded ranking: %+v", merged)
	}
	before := i95MemoryRequest(t, server, http.MethodGet, path, "", http.StatusOK)
	confirmed := base
	confirmed.Content, confirmed.Authority = "南库周四签收", corememory.AuthorityUserConfirmed
	for _, stage := range []struct{ table, operation string }{
		{"memory_item_history", "INSERT"}, {"memory_items", "UPDATE"}, {"memory_items", "INSERT"}, {"memory_candidates", "INSERT"},
	} {
		t.Run(stage.table+" "+stage.operation, func(t *testing.T) {
			memorySQL(t, m, fmt.Sprintf(`CREATE TRIGGER reject_authority BEFORE %s ON %s BEGIN SELECT RAISE(ABORT,'confirmation checkpoint unavailable'); END`, stage.operation, stage.table))
			if result, err := m.Submit(t.Context(), confirmed); err == nil || !strings.Contains(err.Error(), "confirmation checkpoint unavailable") || result.Outcome != "" {
				t.Fatalf("failed confirmation returned success or the wrong error: %+v, %v", result, err)
			}
			if after := i95MemoryRequest(t, server, http.MethodGet, path, "", http.StatusOK); !reflect.DeepEqual(after, before) ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memory_item_history WHERE item_id=?`, first.ID) != 1 {
				t.Fatalf("failed confirmation changed active data or history: before %#v, after %#v", before, after)
			}
			memorySQL(t, m, `DROP TRIGGER reject_authority`)
		})
	}
	memorySQL(t, m, `UPDATE memory_items SET version='invalid old version' WHERE id=?`, first.ID)
	if result, err := m.Submit(t.Context(), confirmed); err == nil || result.Item.ID != "" {
		t.Fatalf("potential authority upgrade silently replaced an unreadable record: %+v, %v", result, err)
	}
	memorySQL(t, m, `UPDATE memory_items SET version=2 WHERE id=?`, first.ID)
	winner := contractSubmit(t, m, confirmed, "accepted")
	after := i95MemoryRequest(t, server, http.MethodGet, path, "", http.StatusOK)
	if winner.ID == first.ID || after["total"] != float64(1) || after["items"].([]any)[0].(map[string]any)["id"] != winner.ID ||
		memoryScalar[string](t, m, `SELECT status FROM memory_items WHERE id=?`, first.ID) != "retracted" ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_item_history WHERE item_id=?`, first.ID) != 2 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_conflicts`) != 0 {
		t.Fatalf("successful confirmation lost history or produced a dispute: %+v, %#v", winner, after)
	}
	system := corememory.Candidate{Scope: base.Scope, Kind: "fact", Key: "delivery-floor", Content: "签收登记楼层是一楼", Confidence: 0.4}
	inferred := contractSubmit(t, m, system, "accepted")
	system.Content, system.Authority, system.Confidence = "实地核验签收登记楼层是二楼", corememory.AuthoritySystemVerified, 0.9
	verified := contractSubmit(t, m, system, "accepted")
	lookup := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items/"+verified.ID, "", 200)
	if lookup["item"].(map[string]any)["authority"] != corememory.AuthoritySystemVerified ||
		memoryScalar[string](t, m, `SELECT status FROM memories WHERE id=?`, inferred.ID) != "retracted" ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_item_history WHERE item_id=?`, inferred.ID) != 1 {
		t.Fatalf("system verification did not supersede an inference while preserving the older evidence: %#v", lookup)
	}
}

func TestIntegrationI95MemoryProjectionsReportMissingDerivedStoreAndRecover(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	item := contractSubmit(t, m, corememory.Candidate{Scope: "domain:warehouse", Content: "主库房交付签收凭证", CanonicalRefs: []string{"can-delivery"}, EntityRefs: []string{"ent-depot"}}, "accepted")
	memorySQL(t, m, `INSERT INTO mentions(id,canonical_id,entity_id,mention_text,role,resolved,confidence,created_at) VALUES
		('approved','can-delivery','ent-depot','主库房','subject',1,0.95,1),
		('awaiting','can-delivery','','旧凭证别称','other',0,0.5,2)`)
	const entity = "/api/memory/entities/ent-depot"
	const path = "/api/memory/canonical/can-delivery"
	source := i95MemoryRequest(t, server, http.MethodGet, path, "", 200)
	mentions := source["mentions"].([]any)
	if len(mentions) != 2 || mentions[0].(map[string]any)["resolved"] != true ||
		mentions[0].(map[string]any)["entityId"] != "ent-depot" || mentions[1].(map[string]any)["resolved"] != false {
		t.Fatalf("canonical source collapsed resolved and unresolved historical mentions: %#v", source)
	}
	valid := i95MemoryRequest(t, server, http.MethodGet, entity, "", 200)
	if len(valid["recent"].([]any)) != 1 || valid["recent"].([]any)[0].(map[string]any)["id"] != item.ID {
		t.Fatalf("fixture has no real entity evidence: %#v", valid)
	}
	for _, scenario := range []struct{ table, path, publicKey string }{
		{"entity_relations", entity, "relations"}, {"memory_entities", entity, "recent"},
		{"entity_facts", entity + "/timeline", "facts"}, {"pyramid_nodes", "/api/memory/pyramid?entityId=ent-depot", "nodes"},
		{"mentions", path, "mentions"}, {"canonical_units", path, "item"}, {"entities", "/api/memory/entities", "entities"},
	} {
		t.Run(scenario.table, func(t *testing.T) {
			memorySQL(t, m, `ALTER TABLE `+scenario.table+` RENAME TO held_source`)
			failed := i95MemoryRequest(t, server, http.MethodGet, scenario.path, "", http.StatusInternalServerError)
			if failed["ok"] != false || failed[scenario.publicKey] != nil {
				t.Fatalf("missing source published an empty or partial projection: %#v", failed)
			}
			memorySQL(t, m, `ALTER TABLE held_source RENAME TO `+scenario.table)
			i95MemoryRequest(t, server, http.MethodGet, scenario.path, "", 200)
		})
	}
	if result := i95MemoryRequest(t, server, http.MethodGet, entity, "", 200); !reflect.DeepEqual(result, valid) {
		t.Fatalf("restored indexes changed the actual projection: want %#v, got %#v", valid, result)
	}
	memorySQL(t, m, `UPDATE pyramid_nodes SET coverage='invalid stored score' WHERE entity_id='ent-depot' AND view='what_happened'`)
	i95MemoryRequest(t, server, http.MethodGet, "/api/memory/pyramid?entityId=ent-depot", "", 500)
	memorySQL(t, m, `UPDATE pyramid_nodes SET coverage=1 WHERE entity_id='ent-depot' AND view='what_happened'`)
	i95MemoryRequest(t, server, http.MethodGet, "/api/memory/pyramid?entityId=ent-depot", "", 200)
}

func TestIntegrationI95GraphFailureDoesNotPublishAPartialNeighborhood(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const payload = `{"entities":[{"id":"root","name":"Distribution"},{"id":"north","name":"North Terminal"},{"id":"south","name":"South Terminal"}],
		"relations":[{"id":"edge-north","from_entity":"root","to_entity":"north","rel_type":"related","confidence":0.9},
			{"id":"edge-south","from_entity":"root","to_entity":"south","rel_type":"related","confidence":0.4}]}`
	i95MemoryRequest(t, server, http.MethodPost, "/api/debug/recall/seed", payload, 200)
	const path = "/api/memory/graph?entityId=root&depth=2&relTypes=related"
	before := i95MemoryRequest(t, server, http.MethodGet, path, "", 200)
	if len(before["nodes"].([]any)) != 3 || len(before["edges"].([]any)) != 2 {
		t.Fatalf("graph fixture did not expose the complete neighboring paths: %#v", before)
	}
	memorySQL(t, m, `UPDATE entity_relations SET valid_to='unreadable historical time' WHERE id='edge-south'`)
	failed := i95MemoryRequest(t, server, http.MethodGet, path, "", 500)
	if failed["error"] != "读取实体关系图失败" || failed["nodes"] != nil || failed["edges"] != nil {
		t.Fatalf("reading one malformed relationship returned a partial neighborhood: %#v", failed)
	}
	memorySQL(t, m, `UPDATE entity_relations SET valid_to=0 WHERE id='edge-south'`)
	memorySQL(t, m, `ALTER TABLE entity_relations RENAME TO unavailable_relations`)
	i95MemoryRequest(t, server, http.MethodGet, path, "", 500)
	// Keep the real edges in place while simulating a damaged legacy relation view.
	// SQLite evaluates the expression during query execution and returns a native cursor error.
	memorySQL(t, m, `CREATE INDEX retained_relation_order ON unavailable_relations(confidence DESC,id);
		CREATE VIEW entity_relations AS SELECT id,from_entity,to_entity,rel_type,attrs_json,
		CASE WHEN id='edge-south' THEN json_extract('corrupt relation metadata','$.source') ELSE source END AS source,
		confidence,valid_from,valid_to,created_at FROM unavailable_relations INDEXED BY retained_relation_order`)
	queryFailure := i95MemoryRequest(t, server, http.MethodGet, path, "", 500)
	if queryFailure["error"] != "读取实体关系图失败" || queryFailure["nodes"] != nil || queryFailure["edges"] != nil {
		t.Fatalf("native relation cursor failure exposed incomplete evidence: %#v", queryFailure)
	}
	memorySQL(t, m, `DROP VIEW entity_relations`)
	memorySQL(t, m, `ALTER TABLE unavailable_relations RENAME TO entity_relations`)
	if after := i95MemoryRequest(t, server, http.MethodGet, path, "", 200); !reflect.DeepEqual(after, before) {
		t.Fatalf("recovery changed neighborhood shape or evidence: want %#v, got %#v", before, after)
	}
}

func TestIntegrationI95DerivedReadersDistinguishAnUnavailableProjectionFromAnEmptyFilter(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const entity = "ent-report"
	const scope = "domain:reports"
	item := contractSubmit(t, m, corememory.Candidate{Scope: scope, Kind: "fact",
		Content: "项目报告先校对客户名称", Assertion: "opinion", AttributedTo: "reviewer", EntityRefs: []string{entity}}, "accepted")
	const query = "/api/memory/items?type=semantic&scope=domain%3Areports"
	const entityURI = "/api/memory/entities/" + entity
	original := i95MemoryRequest(t, server, http.MethodGet, query, "", 200)
	legacyURI := "/api/memory/items?scope=domain%3Areports"
	legacy := i95MemoryRequest(t, server, http.MethodGet, legacyURI, "", 200)
	if original["total"] != float64(1) || legacy["total"] != float64(1) ||
		!strings.Contains(mustJSON(legacy), `"attributedTo":"reviewer"`) || !strings.Contains(mustJSON(legacy), `"stance":"assert"`) {
		t.Fatalf("legacy projection failed to retain attributed evidence: %#v", legacy)
	}
	for _, fault := range []struct{ table, missing, route, absentKey string }{
		{"memories", "content", query, "items"},
		{"memory_entities", "memory_id", query, "items"},
		{"memories", "updated_at", entityURI, "recent"},
		{"entities", "canonical_name", "/api/memory/entities", "entities"},
		{"entities", "canonical_name", entityURI, "entity"},
	} {
		t.Run(fault.route+" "+fault.missing, func(t *testing.T) {
			before := i95MemoryRequest(t, server, http.MethodGet, fault.route, "", 200)
			memorySQL(t, m, fmt.Sprintf(`ALTER TABLE %s RENAME COLUMN %s TO held_projection`, fault.table, fault.missing))
			got := i95MemoryRequest(t, server, http.MethodGet, fault.route, "", 500)
			if got["ok"] != false || got[fault.absentKey] != nil {
				t.Fatalf("unavailable projection published partial data: %#v", got)
			}
			memorySQL(t, m, fmt.Sprintf(`ALTER TABLE %s RENAME COLUMN held_projection TO %s`, fault.table, fault.missing))
			if recovered := i95MemoryRequest(t, server, http.MethodGet, fault.route, "", 200); !reflect.DeepEqual(recovered, before) {
				t.Fatalf("restored projection diverged from durable data: before %#v, after %#v", before, recovered)
			}
		})
	}
	memorySQL(t, m, `UPDATE memories SET strength='unreadable historic score' WHERE id=?`, item.ID)
	i95MemoryRequest(t, server, http.MethodGet, query, "", 500)
	memorySQL(t, m, `UPDATE memories SET strength=0 WHERE id=?`, item.ID)
	empty := i95MemoryRequest(t, server, http.MethodGet, query+"&q=unrelated", "", 200)
	if empty["total"] != float64(0) || !reflect.DeepEqual(empty["items"], []any{}) {
		t.Fatalf("valid empty filter was indistinguishable from incomplete projections: %#v", empty)
	}
}

func TestIntegrationI95LegacyPreferenceDisputeAndRetractionRemainAtomicOnLateFaults(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	candidate := corememory.Candidate{Mode: "replace", Kind: "preference", Scope: "domain:drinks", Key: "drink", Content: "我喜欢喝咖啡", Refs: []string{"doc:one"}}
	first := contractSubmit(t, m, candidate, "accepted")
	candidate.Content = "我不喜欢喝咖啡"
	for _, table := range []string{"memory_conflicts", "conflicts"} {
		memorySQL(t, m, fmt.Sprintf(`CREATE TRIGGER reject_dispute BEFORE INSERT ON %s BEGIN SELECT RAISE(ABORT,'agreement checkpoint failed'); END`, table))
		got, err := m.Submit(t.Context(), candidate)
		if err == nil || !strings.Contains(err.Error(), "agreement checkpoint failed") || got.ConflictID != "" ||
			memoryScalar[string](t, m, `SELECT status FROM memories WHERE id=?`, first.ID) != "active" ||
			memoryScalar[int](t, m, `SELECT count(*) FROM memory_item_history WHERE item_id=?`, first.ID) != 0 {
			t.Fatalf("failed contradiction changed active value, history, or receipt: %+v %v", got, err)
		}
		memorySQL(t, m, `DROP TRIGGER reject_dispute`)
	}
	second, err := m.Submit(t.Context(), candidate)
	if err != nil || second.Outcome != "disputed" || second.ConflictID == "" {
		t.Fatalf("valid contradiction produced no real conflict: %+v, %v", second, err)
	}
	const conflictPath = "/api/memory/conflicts"
	before := i95MemoryRequest(t, server, http.MethodGet, conflictPath, "", 200)
	stamp := memoryScalar[int](t, m, `SELECT created_at FROM memory_conflicts WHERE id=?`, second.ConflictID)
	memorySQL(t, m, `UPDATE memory_conflicts SET created_at='unreadable stored conflict date' WHERE id=?`, second.ConflictID)
	if failed := i95MemoryRequest(t, server, http.MethodGet, conflictPath, "", 500); failed["conflicts"] != nil || failed["ok"] != false {
		t.Fatalf("conflict with unreadable metadata was reported as clean: %#v", failed)
	}
	memorySQL(t, m, `UPDATE memory_conflicts SET created_at=? WHERE id=?`, stamp, second.ConflictID)
	memorySQL(t, m, `UPDATE memory_items SET version='bad version' WHERE id=?`, first.ID)
	i95MemoryRequest(t, server, http.MethodGet, conflictPath, "", 500)
	memorySQL(t, m, `UPDATE memory_items SET version=1 WHERE id=?`, first.ID)
	memorySQL(t, m, `UPDATE memory_items SET version='bad version' WHERE id=?`, second.Item.ID)
	i95MemoryRequest(t, server, http.MethodGet, conflictPath, "", 500)
	memorySQL(t, m, `UPDATE memory_items SET version=1 WHERE id=?`, second.Item.ID)
	if restored := i95MemoryRequest(t, server, http.MethodGet, conflictPath, "", 200); !reflect.DeepEqual(before, restored) {
		t.Fatalf("recovered readers lost dispute metadata: want %#v, got %#v", before, restored)
	}
	for _, fixture := range []struct{ table, clause string }{
		{"memories", "BEFORE UPDATE"}, {"pyramid_nodes", "BEFORE UPDATE"},
	} {
		memorySQL(t, m, fmt.Sprintf(`CREATE TRIGGER reject_retract %s ON %s BEGIN SELECT RAISE(ABORT,'retraction transaction denied'); END`, fixture.clause, fixture.table))
		got, err := m.Submit(t.Context(), corememory.Candidate{Mode: "retract", TargetID: second.Item.ID, Scope: candidate.Scope})
		if err == nil || !strings.Contains(err.Error(), "retraction transaction denied") || got.Item.ID != "" ||
			memoryScalar[string](t, m, `SELECT status FROM memory_items WHERE id=?`, second.Item.ID) != "disputed" {
			t.Fatalf("failed retraction changed persisted status: %+v %v", got, err)
		}
		memorySQL(t, m, `DROP TRIGGER reject_retract`)
	}
	retired := contractSubmit(t, m, corememory.Candidate{Mode: "retract", TargetID: second.Item.ID, Scope: candidate.Scope}, "retracted")
	if retired.ID != second.Item.ID || memoryScalar[int](t, m, `SELECT count(*) FROM memory_fts_v3 WHERE memory_id=?`, retired.ID) != 0 {
		t.Fatalf("successful retraction retained derived search evidence: %+v", retired)
	}
}

func TestIntegrationI95ExplicitReplaceRollsBackBothValuesIfTheDisputeCannotCommit(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	original := contractSubmit(t, m, corememory.Candidate{Mode: "replace", Scope: "domain:archive", Key: "delivery-port",
		Content: "交付窗口改到东北港口"}, "accepted")
	next := corememory.Candidate{Mode: "replace", Scope: original.Scope, Key: original.Key,
		TargetID: original.ID, Content: "交付窗口改到西南港口"}
	const conflicts = "/api/memory/conflicts"
	path := "/api/memory/items/" + original.ID
	before := i95MemoryRequest(t, server, http.MethodGet, path, "", 200)
	for _, checkpoint := range []struct{ table, verb string }{
		{"memory_item_history", "INSERT"}, {"memory_items", "UPDATE"}, {"memory_items", "INSERT"},
	} {
		memorySQL(t, m, fmt.Sprintf(`CREATE TRIGGER veto_replacement BEFORE %s ON %s BEGIN SELECT RAISE(ABORT,'cannot commit dispute'); END`, checkpoint.verb, checkpoint.table))
		if result, err := m.Submit(t.Context(), next); err == nil || !strings.Contains(err.Error(), "cannot commit dispute") || result.ConflictID != "" {
			t.Fatalf("failed dispute published its candidate or returned no failure: %+v / %v", result, err)
		}
		if got := i95MemoryRequest(t, server, http.MethodGet, path, "", 200); !reflect.DeepEqual(got, before) ||
			len(i95MemoryRequest(t, server, http.MethodGet, conflicts, "", 200)["conflicts"].([]any)) != 0 {
			t.Fatalf("failed replacement rewrote original data, history, or conflict list: %#v", got)
		}
		memorySQL(t, m, `DROP TRIGGER veto_replacement`)
	}
	memorySQL(t, m, `UPDATE memory_items SET version='unreadable item' WHERE id=?`, original.ID)
	if result, err := m.Submit(t.Context(), next); err == nil || result.Item.ID != "" {
		t.Fatalf("malformed target was treated as a missing replaceable record: %+v / %v", result, err)
	}
	memorySQL(t, m, `UPDATE memory_items SET version=1 WHERE id=?`, original.ID)
	retried, err := m.Submit(t.Context(), next)
	pairs := i95MemoryRequest(t, server, http.MethodGet, conflicts, "", 200)["conflicts"].([]any)
	if err != nil || retried.Outcome != "disputed" || retried.ConflictID == "" || len(pairs) != 1 ||
		!strings.Contains(mustJSON(pairs), original.ID) || !strings.Contains(mustJSON(pairs), retried.Item.ID) ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_item_history WHERE item_id=? AND content=?`, original.ID, original.Content) != 1 {
		t.Fatalf("successful conflict retry lost a disputed value or destination's prior history: %+v / %#v / %v", retried, pairs, err)
	}
	// A third source can be explicitly compared with the same older baseline.
	next.Content = "交付窗口改到中心港口"
	third, err := m.Submit(t.Context(), next)
	pairs = i95MemoryRequest(t, server, http.MethodGet, conflicts, "", 200)["conflicts"].([]any)
	if err != nil || third.Outcome != "disputed" || third.ConflictID == "" || third.ConflictID == retried.ConflictID || len(pairs) != 2 ||
		!strings.Contains(mustJSON(pairs), retried.ConflictID) || !strings.Contains(mustJSON(pairs), third.ConflictID) {
		t.Fatalf("the third source overwrote an open disagreement: %+v / %#v / %v", third, pairs, err)
	}
	initialRefs := i95MemoryRequest(t, server, http.MethodGet, path, "", 200)["item"].(map[string]any)["conflictsWith"]
	if !reflect.DeepEqual(initialRefs, []any{retried.Item.ID, third.Item.ID}) {
		t.Fatalf("the original archive no longer references both disputed values: %#v", initialRefs)
	}
}

func TestIntegrationI95ConflictHistoryDoesNotReturnPartialPairsWhenStoredReasonIsUnreadable(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const path = "/api/memory/conflicts"
	for i, key := range []string{"weight", "volume"} {
		candidate := corememory.Candidate{Scope: "domain:receiving", Key: key, Content: "首先确认一号清单"}
		contractSubmit(t, m, candidate, "accepted")
		candidate.Mode, candidate.Content = "replace", "应使用二号清单"
		disputed, err := m.Submit(t.Context(), candidate)
		if err != nil || disputed.Outcome != "disputed" || disputed.ConflictID == "" {
			t.Fatalf("fixture did not produce a persisted conflict: %+v / %v", disputed, err)
		}
		memorySQL(t, m, `UPDATE memory_conflicts SET created_at=? WHERE id=?`, 200-i, disputed.ConflictID)
	}
	before := i95MemoryRequest(t, server, http.MethodGet, path, "", 200)
	if len(before["conflicts"].([]any)) != 2 {
		t.Fatalf("fixture did not expose both open disputes: %#v", before)
	}
	memorySQL(t, m, `ALTER TABLE memory_conflicts RENAME TO retained_conflicts;
		CREATE INDEX retained_conflict_order ON retained_conflicts(created_at DESC);
		CREATE VIEW memory_conflicts AS SELECT id,item_a,item_b,created_at,
		CASE WHEN created_at=199 THEN json_extract('broken conflict archive','$.reason') ELSE reason END AS reason
		FROM retained_conflicts INDEXED BY retained_conflict_order`)
	broken := i95MemoryRequest(t, server, http.MethodGet, path, "", 500)
	if broken["error"] != "读取冲突失败" || broken["conflicts"] != nil {
		t.Fatalf("partial list of conflicts looked complete: %#v", broken)
	}
	memorySQL(t, m, `DROP VIEW memory_conflicts; ALTER TABLE retained_conflicts RENAME TO memory_conflicts`)
	if recovered := i95MemoryRequest(t, server, http.MethodGet, path, "", 200); !reflect.DeepEqual(recovered, before) {
		t.Fatalf("fixing the reason reader changed stored dispute identities or resolution state: %#v", recovered)
	}
}

func TestIntegrationI95PreferenceRefreshUpdatesOneSlotWithoutDisputeAndPreservesEveryVersion(t *testing.T) {
	for _, mode := range []string{"assert", "replace"} {
		t.Run(mode, func(t *testing.T) {
			m := newTestMemory(t)
			server := i95MemoryServer(t, m)
			base := corememory.Candidate{Mode: mode, Kind: "preference", Scope: "domain:formats", Key: "reports", Content: "我喜欢清单附页码", Confidence: 0.5, Importance: 3}
			item := contractSubmit(t, m, base, "accepted")
			detail := "/api/memory/items/" + item.ID
			before := i95MemoryRequest(t, server, http.MethodGet, detail, "", 200)
			next := base
			next.Content, next.Confidence, next.Importance = "我喜欢清单附索引", 0.95, 8
			for _, stage := range []struct{ table, verb string }{{"memory_item_history", "INSERT"}, {"memory_items", "UPDATE"}} {
				memorySQL(t, m, fmt.Sprintf(`CREATE TRIGGER deny_preference BEFORE %s ON %s BEGIN SELECT RAISE(ABORT,'preference storage unavailable'); END`, stage.verb, stage.table))
				if result, err := m.Submit(t.Context(), next); err == nil || !strings.Contains(err.Error(), "preference storage unavailable") || result.Outcome != "" {
					t.Fatalf("failed preference write returned a receipt: %+v / %v", result, err)
				}
				if after := i95MemoryRequest(t, server, http.MethodGet, detail, "", 200); !reflect.DeepEqual(after, before) {
					t.Fatalf("failed preference mutated the stored slot: before %#v, after %#v", before, after)
				}
				memorySQL(t, m, `DROP TRIGGER deny_preference`)
			}
			memorySQL(t, m, `ALTER TABLE memory_fts RENAME TO unavailable_fts`)
			if result, err := m.Submit(t.Context(), next); err == nil || result.Outcome != "" {
				t.Fatalf("legacy FTS failure did not fail the preference revision: %+v / %v", result, err)
			}
			memorySQL(t, m, `ALTER TABLE unavailable_fts RENAME TO memory_fts`)
			merged := contractSubmit(t, m, next, "merged")
			updated := i95MemoryRequest(t, server, http.MethodGet, detail, "", 200)
			history := updated["history"].([]any)
			if merged.ID != item.ID || merged.Content != next.Content || merged.Version != 2 || merged.Confidence != 0.95 || merged.Importance != 8 ||
				len(history) != 1 || history[0].(map[string]any)["content"] != base.Content ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memory_conflicts`) != 0 ||
				memoryScalar[string](t, m, `SELECT content FROM memory_fts WHERE item_id=?`, item.ID) != next.Content {
				t.Fatalf("preference refresh discarded its previous value, duplicated it, or omitted search indexing: %+v / %#v", merged, updated)
			}
		})
	}
}

func TestIntegrationI95PyramidBucketDoesNotPublishHalfUpdatedSourceAndRetraction(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const query = "/api/memory/pyramid?entityId=ent-global&view=what_is&level=4"
	base := corememory.Candidate{Scope: "domain:warehouse", Content: "货运单保留纸质副本", EntityRefs: []string{"ent-warehouse"}}
	first := contractSubmit(t, m, base, "accepted")
	before := i95MemoryRequest(t, server, http.MethodGet, query, "", 200)
	if nodes := before["nodes"].([]any); len(nodes) != 1 || !strings.Contains(mustJSON(nodes), first.ID+"@1") {
		t.Fatalf("global summary fixture lacks its original cited source: %#v", before)
	}
	for _, stage := range []struct{ event, table, predicate string }{
		{"INSERT", "entities", "NEW.id='ent-global'"},
		{"INSERT", "pyramid_nodes", "NEW.level=4"},
		{"DELETE", "pyramid_sources", "OLD.node_id LIKE 'pyr-summary-%'"},
		{"INSERT", "pyramid_sources", "NEW.node_id LIKE 'pyr-summary-%'"},
	} {
		t.Run(stage.event+" "+stage.table, func(t *testing.T) {
			memorySQL(t, m, fmt.Sprintf(`CREATE TRIGGER reject_bucket BEFORE %s ON %s WHEN %s BEGIN SELECT RAISE(ABORT,'bucket checkpoint failure'); END`, stage.event, stage.table, stage.predicate))
			next := base
			next.Content = "货运单必须带拼箱明细"
			if failed, err := m.Submit(t.Context(), next); err == nil || !strings.Contains(err.Error(), "bucket checkpoint failure") || failed.Item.ID != "" {
				t.Fatalf("bucket failure published a memory receipt: %+v, %v", failed, err)
			}
			if got := i95MemoryRequest(t, server, http.MethodGet, query, "", 200); !reflect.DeepEqual(before, got) || memoryScalar[int](t, m, `SELECT count(*) FROM memories`) != 1 {
				t.Fatalf("bucket rollback changed the published summary or published a partial item: %#v", got)
			}
			memorySQL(t, m, `DROP TRIGGER reject_bucket`)
		})
	}
	memorySQL(t, m, `UPDATE memories SET version='unreadable source version' WHERE id=?`, first.ID)
	if got, err := m.Submit(t.Context(), corememory.Candidate{Content: "同批新的储运清单"}); err == nil || got.Item.ID != "" {
		t.Fatalf("bucket accepted an unreadable persisted source: %+v, %v", got, err)
	}
	memorySQL(t, m, `UPDATE memories SET version=1 WHERE id=?`, first.ID)
	memorySQL(t, m, `CREATE TRIGGER reject_stale BEFORE UPDATE ON pyramid_nodes WHEN NEW.level=4 AND NEW.status='stale' BEGIN SELECT RAISE(ABORT,'bucket stale checkpoint failure'); END`)
	retract := corememory.Candidate{Mode: "retract", Scope: first.Scope, TargetID: first.ID}
	if got, err := m.Submit(t.Context(), retract); err == nil || !strings.Contains(err.Error(), "bucket stale checkpoint failure") || got.Item.ID != "" {
		t.Fatalf("failed stale transition published retraction: %+v, %v", got, err)
	}
	if got := i95MemoryRequest(t, server, http.MethodGet, query, "", 200); !reflect.DeepEqual(got, before) {
		t.Fatalf("failed retraction removed visible evidence: %#v", got)
	}
	memorySQL(t, m, `DROP TRIGGER reject_stale`)
	contractSubmit(t, m, retract, "retracted")
	if got := i95MemoryRequest(t, server, http.MethodGet, query, "", 200); len(got["nodes"].([]any)) != 0 {
		t.Fatalf("summary still cited a retracted source: %#v", got)
	}
}

func TestIntegrationI95PyramidRetractionAfterBucketBoundaryPreservesUnrelatedCitations(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const scope = "task:archive-checks"
	const path = "/api/memory/pyramid?entityId=ent-task-archive-checks&level=2&view=what_should"
	items := make([]corememory.Item, 0, 17)
	for i := 1; i <= 17; i++ {
		item := contractSubmit(t, m, corememory.Candidate{Scope: scope, Type: "norm", OwnerAgent: "agent:reviewer",
			Content: fmt.Sprintf("核对第 %02d 份凭证留档规范", i)}, "accepted")
		items = append(items, item)
	}
	read := func() (map[string]any, map[string]any) {
		t.Helper()
		nodes := i95MemoryRequest(t, server, http.MethodGet, path, "", 200)["nodes"].([]any)
		if len(nodes) != 2 {
			t.Fatalf("real task scope did not project both memory buckets: %#v", nodes)
		}
		first, second := nodes[0].(map[string]any), nodes[1].(map[string]any)
		if strings.Contains(fmt.Sprint(first["text"]), items[16].ID) {
			first, second = second, first
		}
		return first, second
	}
	first, second := read()
	if strings.Count(first["text"].(string), "[mem:") != 16 || strings.Count(second["text"].(string), "[mem:") != 1 ||
		!strings.Contains(first["text"].(string), items[0].ID) || !strings.Contains(second["text"].(string), items[16].ID) {
		t.Fatalf("bucket boundary dropped or repeated a canonical reference: %#v / %#v", first, second)
	}
	memorySQL(t, m, `UPDATE pyramid_nodes SET created_at=12 WHERE id=?`, second["id"])
	_, second = read()
	memorySQL(t, m, `ALTER TABLE pyramid_nodes RENAME TO retained_pyramid_nodes;
		CREATE INDEX retained_bucket_order ON retained_pyramid_nodes(entity_id,level,view,status,created_at DESC,id);
		CREATE VIEW pyramid_nodes AS SELECT id,entity_id,level,view,coverage,status,created_at,
			CASE WHEN created_at=12 THEN json_extract('damaged historical summary','$.text') ELSE text END AS text
		FROM retained_pyramid_nodes INDEXED BY retained_bucket_order`)
	unavailable := i95MemoryRequest(t, server, http.MethodGet, path, "", 500)
	if unavailable["error"] != "读取记忆金字塔失败" || unavailable["nodes"] != nil {
		t.Fatalf("summary API published a partial list of citation buckets: %#v", unavailable)
	}
	memorySQL(t, m, `DROP VIEW pyramid_nodes; ALTER TABLE retained_pyramid_nodes RENAME TO pyramid_nodes`)
	if restoredFirst, restoredSecond := read(); !reflect.DeepEqual(restoredFirst, first) || !reflect.DeepEqual(restoredSecond, second) {
		t.Fatalf("recovering summary rows changed published bucket IDs or evidence: %#v / %#v", restoredFirst, restoredSecond)
	}
	// Project reports could retain rows while losing the original bucket identity.
	// Keep their sources intact and reject the rebuild rather than collapsing two buckets.
	memorySQL(t, m, `ALTER TABLE memories RENAME TO retained_bucket_memory;
		CREATE VIEW memories AS SELECT id,content,status FROM retained_bucket_memory`)
	rebuild := i95MemoryRequest(t, server, http.MethodPost, "/api/maintenance/memory/rebuild", `{}`, 500)
	if rebuild["ok"] != false || rebuild["rebuilt"] != nil || rebuild["vectors"] != nil {
		t.Fatalf("maintenance treated missing legacy row identity as an empty generation: %#v", rebuild)
	}
	memorySQL(t, m, `DROP VIEW memories; ALTER TABLE retained_bucket_memory RENAME TO memories`)
	if restoredFirst, restoredSecond := read(); !reflect.DeepEqual(restoredFirst, first) || !reflect.DeepEqual(restoredSecond, second) {
		t.Fatalf("a failed full rebuild changed published source buckets: %#v / %#v", restoredFirst, restoredSecond)
	}
	contractSubmit(t, m, corememory.Candidate{Mode: "retract", Scope: scope, TargetID: items[0].ID, OwnerAgent: "agent:reviewer"}, "retracted")
	current, unchanged := read()
	if !reflect.DeepEqual(unchanged, second) || current["id"] != first["id"] ||
		strings.Count(current["text"].(string), "[mem:") != 15 ||
		strings.Contains(current["text"].(string), items[0].ID) || !strings.Contains(current["text"].(string), items[15].ID) {
		t.Fatalf("retraction rewrote the next history bucket or retained a retired citation: %#v / %#v", current, unchanged)
	}
}

func TestIntegrationI95StructuredFactRebuildsMissingLegacyProjectionWithoutReplacingIdentity(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	c := corememory.Candidate{Scope: "domain:legacy", FactKey: "shipment|batch", Content: "入库批次为松石", Refs: []string{"raw:original"}}
	original := contractSubmit(t, m, c, "accepted")
	memorySQL(t, m, `DELETE FROM memory_items WHERE id=?`, original.ID)
	memorySQL(t, m, `DELETE FROM memory_fts WHERE item_id=?`, original.ID)
	visible := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items/"+original.ID, "", 200)
	if visible["item"].(map[string]any)["id"] != original.ID {
		t.Fatalf("real V3 item lost identity while legacy projection was missing: %#v", visible)
	}
	c.Refs = []string{"raw:next"}
	memorySQL(t, m, `UPDATE memories SET version='unreadable old record' WHERE id=?`, original.ID)
	if failed, err := m.Submit(t.Context(), c); err == nil || failed.Item.ID != "" || memoryScalar[int](t, m, `SELECT count(*) FROM memory_items WHERE id=?`, original.ID) != 0 {
		t.Fatalf("failed legacy projection recreated a partial record: %+v, %v", failed, err)
	}
	memorySQL(t, m, `UPDATE memories SET version=1 WHERE id=?`, original.ID)
	repaired := contractSubmit(t, m, c, "merged")
	if repaired.ID != original.ID || repaired.Version != original.Version || !reflect.DeepEqual(repaired.Refs, []string{"raw:original", "raw:next"}) ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_items WHERE id=?`, original.ID) != 1 {
		t.Fatalf("migration created a duplicate identity or discarded old refs: %+v", repaired)
	}
	// Audit and graph sources are read by the real transaction. Missing them must not create a second fact.
	for _, table := range []string{"memory_candidates", "memories", "conflicts"} {
		next := c
		next.Content, next.Refs = "入库批次应为天青", []string{"raw:dispute"}
		memorySQL(t, m, `ALTER TABLE `+table+` RENAME TO held_fact_source`)
		if failed, err := m.Submit(t.Context(), next); err == nil || failed.Item.ID != "" || failed.ConflictID != "" {
			t.Fatalf("transaction staged a disputed decision without %s: %+v / %v", table, failed, err)
		}
		memorySQL(t, m, `ALTER TABLE held_fact_source RENAME TO `+table)
		if memoryScalar[int](t, m, `SELECT count(*) FROM memories WHERE fact_key=?`, c.FactKey) != 1 {
			t.Fatalf("failed transaction created another fact with %s unavailable", table)
		}
	}
}
