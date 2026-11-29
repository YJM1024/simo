package memory

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	corememory "simo/internal/core/memory"
)

func i95MemoryServer(t *testing.T, m *Module) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	m.Register(mux)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func i95MemoryRequest(t *testing.T, server *httptest.Server, method, path, body string, status int) map[string]any {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/json")
	response, err := server.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != status {
		t.Fatalf("%s %s = %d, want %d: %s / %v", method, path, response.StatusCode, status, raw, err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("could not decode %s: %s / %v", path, raw, err)
	}
	return out
}

func TestIntegrationI95MemoryRollbackPreservesHistoryAndIndexAcrossLateWriteFailures(t *testing.T) {
	for _, failure := range []struct{ table, operation string }{
		{"memory_item_history", "INSERT"}, {"memory_items", "UPDATE"}, {"canonical_units", "INSERT"}, {"memories", "INSERT"},
		{"memory_entities", "INSERT"}, {"entity_facts", "INSERT"}, {"pyramid_nodes", "INSERT"}, {"pyramid_sources", "INSERT"}, {"memory_candidates", "INSERT"},
	} {
		t.Run(failure.table, func(t *testing.T) {
			m := newTestMemory(t)
			server := i95MemoryServer(t, m)
			candidate := corememory.Candidate{
				Mode: "replace", Scope: "domain:inspection", Key: "reference", Content: "出库须核查净重", Refs: []string{"doc:original"},
				CanonicalRefs: []string{"can-original"}, EntityRefs: []string{"ent-inspection"},
			}
			original := contractSubmit(t, m, candidate, "accepted")
			path := "/api/memory/items/" + original.ID
			before := i95MemoryRequest(t, server, http.MethodGet, path, "", http.StatusOK)
			memorySQL(t, m, fmt.Sprintf(`CREATE TRIGGER stop_fixture_write BEFORE %s ON %s BEGIN SELECT RAISE(ABORT,'controlled memory transaction failure'); END`, failure.operation, failure.table))
			candidate.Refs = []string{"doc:updated"}
			candidate.CanonicalRefs = []string{"can-update"}
			failed, err := m.Submit(t.Context(), candidate)
			if err == nil || !strings.Contains(err.Error(), "controlled memory transaction failure") || failed.Item.ID != "" || failed.Outcome != "" {
				t.Fatalf("failed write produced a receipt: %+v, %v", failed, err)
			}
			if after := i95MemoryRequest(t, server, http.MethodGet, path, "", http.StatusOK); !reflect.DeepEqual(before, after) {
				t.Fatalf("rollback exposed a different memory or history: before %#v, after %#v", before, after)
			}
			if count := memoryScalar[int](t, m, `SELECT count(*) FROM memory_candidates WHERE item_id=?`, original.ID); count != 1 ||
				memoryScalar[int](t, m, `SELECT count(*) FROM canonical_units WHERE id='can-update'`) != 0 ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memory_fts_v3 WHERE memory_id=?`, original.ID) != 1 {
				t.Fatalf("failed write changed candidate, canonical records, or index: %d candidates", count)
			}
			memorySQL(t, m, `DROP TRIGGER stop_fixture_write`)
			retried := contractSubmit(t, m, candidate, "merged")
			fresh := i95MemoryRequest(t, server, http.MethodGet, path, "", http.StatusOK)
			if retried.ID != original.ID || retried.Version != original.Version+1 || len(fresh["history"].([]any)) != 1 ||
				!reflect.DeepEqual(fresh["canonicalRefs"], []any{"can-update"}) {
				t.Fatalf("successful retry did not publish exactly one next version: %+v, %#v", retried, fresh)
			}
		})
	}
}

func TestIntegrationI95LegacyRepeatPreservesItsSnapshotUntilTheWholeMergeCommits(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	base := corememory.Candidate{Scope: "domain:inspection", Key: "boxes", Content: "入库须核对数量", Importance: 4, Confidence: 0.4}
	item := contractSubmit(t, m, base, "accepted")
	lookup := "/api/memory/items/" + item.ID
	before := i95MemoryRequest(t, server, http.MethodGet, lookup, "", 200)
	reassert := base
	reassert.Importance, reassert.Confidence = 9, 0.9
	for _, fault := range []struct{ operation, table string }{
		{"INSERT", "memory_item_history"},
		{"UPDATE", "memory_items"},
	} {
		t.Run(fault.table, func(t *testing.T) {
			memorySQL(t, m, fmt.Sprintf(`CREATE TRIGGER reject_legacy_merge BEFORE %s ON %s
				BEGIN SELECT RAISE(ABORT,'inspection archive unavailable'); END`, fault.operation, fault.table))
			receipt, err := m.Submit(t.Context(), reassert)
			if err == nil || !strings.Contains(err.Error(), "inspection archive unavailable") || receipt.Item.ID != "" {
				t.Fatalf("legacy merge reported an uncommitted write: %+v / %v", receipt, err)
			}
			if got := i95MemoryRequest(t, server, http.MethodGet, lookup, "", 200); !reflect.DeepEqual(got, before) ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memory_candidates WHERE item_id=?`, item.ID) != 1 {
				t.Fatalf("failed merge changed published evidence or recorded its receipt: %#v", got)
			}
			memorySQL(t, m, `DROP TRIGGER reject_legacy_merge`)
		})
	}
	merged := contractSubmit(t, m, reassert, "merged")
	if merged.ID != item.ID || merged.Version != 2 || merged.Confidence != 0.9 || merged.Importance != 9 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_item_history WHERE item_id=? AND version=1 AND confidence=0.4`, item.ID) != 1 {
		t.Fatalf("repaired merge replaced the prior snapshot or assigned a different identity: %+v", merged)
	}
}

func TestIntegrationI95PreferenceEvidenceRemainsSearchableIfItsReplacementIndexCannotCommit(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_RECALL_VECTOR", "0")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	original := corememory.Candidate{Mode: "replace", Kind: "preference", Scope: "global", Key: "delivery-marker",
		Content: "我喜欢石榴色报告", Refs: []string{"old:signoff"}}
	memorySQL(t, m, `CREATE TRIGGER refuse_initial_preference BEFORE INSERT ON memory_items
		BEGIN SELECT RAISE(ABORT,'initial preference receipt unavailable'); END`)
	if failed, err := m.Submit(t.Context(), original); err == nil || !strings.Contains(err.Error(), "initial preference receipt unavailable") ||
		failed.Item.ID != "" || memoryScalar[int](t, m, `SELECT count(*) FROM memories`) != 0 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_candidates`) != 0 {
		t.Fatalf("a preference with no prior value was partly created after its first write failed: %+v / %v", failed, err)
	}
	memorySQL(t, m, `DROP TRIGGER refuse_initial_preference`)
	item := contractSubmit(t, m, original, "accepted")
	detail := "/api/memory/items/" + item.ID
	before := i95MemoryRequest(t, server, http.MethodGet, detail, "", 200)
	const priorQuery = `{"query":"石榴色"}`
	const newQuery = `{"query":"蓝灰交付"}`
	recall := func(query string) []any {
		t.Helper()
		return i95MemoryRequest(t, server, http.MethodPost, "/api/debug/recall", query, 200)["items"].([]any)
	}
	if hits := recall(priorQuery); len(hits) != 1 || hits[0].(map[string]any)["itemId"] != item.ID {
		t.Fatalf("original preferred format is not indexed: %#v", hits)
	}
	memorySQL(t, m, `ALTER TABLE memory_fts_v3 RENAME TO retained_memory_index;
		CREATE VIEW memory_fts_v3 AS SELECT memory_id,content FROM retained_memory_index;
		CREATE TRIGGER clear_old_item_index INSTEAD OF DELETE ON memory_fts_v3 BEGIN
			DELETE FROM retained_memory_index WHERE memory_id=OLD.memory_id;
		END;
		CREATE TRIGGER refuse_replacement_index INSTEAD OF INSERT ON memory_fts_v3 BEGIN
			SELECT RAISE(ABORT,'recovery needs original search pointer');
		END`)
	newValue := original
	newValue.Content, newValue.Refs = "我喜欢蓝灰交付便签", []string{"new:signoff"}
	if failed, err := m.Submit(t.Context(), newValue); err == nil || !strings.Contains(err.Error(), "recovery needs original search pointer") ||
		failed.Item.ID != "" || memoryScalar[string](t, m, `SELECT content FROM retained_memory_index WHERE memory_id=?`, item.ID) != original.Content {
		t.Fatalf("a failed index insertion replaced the old search evidence or returned success: %+v / %v", failed, err)
	}
	memorySQL(t, m, `DROP VIEW memory_fts_v3; ALTER TABLE retained_memory_index RENAME TO memory_fts_v3`)
	if got := i95MemoryRequest(t, server, http.MethodGet, detail, "", 200); !reflect.DeepEqual(got, before) {
		t.Fatalf("failure changed the prior detail, version, or evidence: %#v", got)
	}
	if hits := recall(priorQuery); len(hits) != 1 || hits[0].(map[string]any)["itemId"] != item.ID || len(recall(newQuery)) != 0 {
		t.Fatalf("rollback exposed uncommitted content or disconnected the prior search entry: %#v", hits)
	}
	memorySQL(t, m, `CREATE TRIGGER unavailable_replacement_row AFTER UPDATE ON memories WHEN NEW.content='我喜欢蓝灰交付便签'
		BEGIN DELETE FROM memories WHERE id=NEW.id; END`)
	if failed, err := m.Submit(t.Context(), newValue); err == nil || failed.Item.ID != "" ||
		memoryScalar[string](t, m, `SELECT content FROM memory_fts_v3 WHERE memory_id=?`, item.ID) != original.Content {
		t.Fatalf("a replacement missing its bucket identity overwrote the old evidence: %+v / %v", failed, err)
	}
	memorySQL(t, m, `DROP TRIGGER unavailable_replacement_row`)
	if got := i95MemoryRequest(t, server, http.MethodGet, detail, "", 200); !reflect.DeepEqual(got, before) {
		t.Fatalf("failure to build the new summary changed the old version: %#v", got)
	}
	merged := contractSubmit(t, m, newValue, "merged")
	if hits := recall(newQuery); merged.ID != item.ID || merged.Version != 2 || len(hits) != 1 ||
		hits[0].(map[string]any)["itemId"] != item.ID || hits[0].(map[string]any)["content"] != newValue.Content || len(recall(priorQuery)) != 0 {
		t.Fatalf("successful retry did not index the same memory's new evidence exactly once: %+v / %#v", merged, hits)
	}
}

func TestIntegrationI95MemoryV3FiltersAndReportsDerivedReadFailure(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const scope, entity = "domain:warehouse", "ent-warehouse"
	base := corememory.Candidate{Kind: "fact", Scope: scope, Content: "仓库验收温度", FactKey: "warehouse|temperature", EntityRefs: []string{entity}}
	older := contractSubmit(t, m, base, "accepted")
	base.Content = "仓库验收低温"
	alternative := contractSubmit(t, m, base, "disputed")
	base.Content, base.FactKey, base.Importance = "仓库验收湿度", "warehouse|humidity", 10
	newer := contractSubmit(t, m, base, "accepted")
	base.Content, base.Scope = "仓库验收外部资料", "domain:private"
	contractSubmit(t, m, base, "accepted")
	memorySQL(t, m, `UPDATE memories SET valid_from=10, valid_until=30, sub_type='inspection' WHERE id=?`, older.ID)
	memorySQL(t, m, `UPDATE memories SET valid_from=10, sub_type='inspection' WHERE id=?`, alternative.ID)
	memorySQL(t, m, `UPDATE memories SET valid_from=40, sub_type='inspection' WHERE id=?`, newer.ID)
	query := "/api/memory/items?type=semantic&scope=" + url.QueryEscape(scope) + "&entityId=" + entity + "&subType=inspection&layer=1"
	got := i95MemoryRequest(t, server, http.MethodGet, query+"&asOf=20&includeDisputed=1&limit=1000&sort=layer", "", http.StatusOK)
	items := got["items"].([]any)
	statuses := map[string]any{}
	for _, row := range items {
		item := row.(map[string]any)
		statuses[item["id"].(string)] = item["status"]
	}
	if !reflect.DeepEqual(statuses, map[string]any{older.ID: "active", alternative.ID: "disputed"}) || got["total"] != float64(2) {
		t.Fatalf("as-of filtered scope, type and status combined incorrectly: %#v", got)
	}
	got = i95MemoryRequest(t, server, http.MethodGet, query+"&asOf=bad&sort=score&limit=-1", "", http.StatusOK)
	items = got["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["id"] != newer.ID {
		t.Fatalf("score order or default page size returned wrong source: %#v", got)
	}
	ranked := query + "&sort=score"
	beforeCursor := i95MemoryRequest(t, server, http.MethodGet, ranked, "", 200)
	memorySQL(t, m, `ALTER TABLE memories RENAME COLUMN content TO retained_content;
		CREATE INDEX restored_rank_order ON memories(legacy_scope,type,status,sub_type,layer,importance DESC,strength DESC,updated_at DESC,id);
		ALTER TABLE memories ADD COLUMN content TEXT GENERATED ALWAYS AS (
			CASE WHEN retained_content='仓库验收温度' THEN json_extract(retained_content,'$.content')
			ELSE retained_content END
		) VIRTUAL`)
	failedCursor := i95MemoryRequest(t, server, http.MethodGet, ranked, "", 500)
	if failedCursor["items"] != nil || failedCursor["total"] != nil || failedCursor["error"] != "读取记忆条目失败" {
		t.Fatalf("the second ranked row failed but the first row escaped as a complete filtered page: %#v", failedCursor)
	}
	memorySQL(t, m, `ALTER TABLE memories DROP COLUMN content; ALTER TABLE memories RENAME COLUMN retained_content TO content`)
	if healthy := i95MemoryRequest(t, server, http.MethodGet, ranked, "", 200); !reflect.DeepEqual(healthy, beforeCursor) {
		t.Fatalf("recovering the ranked page changed evidence or sort order: %#v", healthy)
	}
	scoped := "/api/memory/items?type=semantic&scope=" + url.QueryEscape(scope)
	beforeBindings := i95MemoryRequest(t, server, http.MethodGet, scoped, "", 200)
	memorySQL(t, m, `ALTER TABLE memory_entities RENAME TO retained_memory_bindings;
		CREATE VIEW memory_entities AS SELECT memory_id,role,source,
			CASE WHEN memory_id='`+older.ID+`' THEN NULL ELSE entity_id END AS entity_id
		FROM retained_memory_bindings`)
	brokenBindings := i95MemoryRequest(t, server, http.MethodGet, scoped, "", 500)
	if brokenBindings["items"] != nil || brokenBindings["total"] != nil || brokenBindings["error"] != "读取记忆条目失败" {
		t.Fatalf("the page published evidence without a valid entity binding: %#v", brokenBindings)
	}
	memorySQL(t, m, `DROP VIEW memory_entities; ALTER TABLE retained_memory_bindings RENAME TO memory_entities`)
	if healthy := i95MemoryRequest(t, server, http.MethodGet, scoped, "", 200); !reflect.DeepEqual(healthy, beforeBindings) {
		t.Fatalf("recovering late bindings altered the scoped memory result: %#v", healthy)
	}
	got = i95MemoryRequest(t, server, http.MethodGet, query+"&asOf=35", "", http.StatusOK)
	if got["total"] != float64(0) || len(got["items"].([]any)) != 0 {
		t.Fatalf("expired or future item leaked into snapshot: %#v", got)
	}
	detail := "/api/memory/items/" + older.ID
	for _, source := range []string{"memory_item_history", "attribution", "conflicts"} {
		memorySQL(t, m, `ALTER TABLE `+source+` RENAME TO fixture_unavailable`)
		failed := i95MemoryRequest(t, server, http.MethodGet, detail, "", http.StatusInternalServerError)
		if failed["ok"] != false || failed["item"] != nil {
			t.Fatalf("missing %s was presented as a successful partial item: %#v", source, failed)
		}
		memorySQL(t, m, `ALTER TABLE fixture_unavailable RENAME TO `+source)
		if recovered := i95MemoryRequest(t, server, http.MethodGet, detail, "", http.StatusOK); recovered["item"].(map[string]any)["id"] != older.ID {
			t.Fatalf("detail did not recover the same persisted ID: %#v", recovered)
		}
	}
	const timeline = "/api/memory/entities/" + entity + "/timeline"
	memorySQL(t, m, `UPDATE entity_facts SET active_since='unreadable' WHERE active_memory_id=?`, older.ID)
	failed := i95MemoryRequest(t, server, http.MethodGet, timeline, "", http.StatusInternalServerError)
	if failed["ok"] != false || failed["facts"] != nil {
		t.Fatalf("malformed stored timeline falsely returned facts: %#v", failed)
	}
	memorySQL(t, m, `UPDATE entity_facts SET active_since=11 WHERE active_memory_id=?`, older.ID)
	if got := i95MemoryRequest(t, server, http.MethodGet, timeline, "", http.StatusOK); len(got["facts"].([]any)) != 3 {
		t.Fatalf("timeline did not recover scoped fact history: %#v", got)
	}
}

func TestIntegrationI95StructuredDisputeRetriesWithoutReplacingEvidence(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const timeline = "/api/memory/entities/ent-schedule/timeline"
	base := corememory.Candidate{Scope: "domain:warehouse", FactKey: "warehouse|receiving-window",
		EntityRefs: []string{"ent-schedule"}, Content: "北仓周二签收", Refs: []string{"dispatch:first"}}
	confirmed := contractSubmit(t, m, base, "accepted")
	alternative := base
	alternative.Content = "北仓周四签收"
	alternative.Refs = []string{"dispatch:second"}
	firstTimeline := i95MemoryRequest(t, server, http.MethodGet, timeline, "", 200)
	firstList := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/conflicts", "", 200)
	for _, failure := range []struct{ table, condition string }{
		{"memory_items", "NEW.content='北仓周四签收'"},
		{"memories", "NEW.fact_key='warehouse|receiving-window'"},
		{"memory_conflicts", "NEW.item_a<>''"},
	} {
		t.Run(failure.table, func(t *testing.T) {
			memorySQL(t, m, fmt.Sprintf(`CREATE TRIGGER reject_structured_dispute BEFORE INSERT ON %s WHEN %s
				BEGIN SELECT RAISE(ABORT,'dispute evidence temporarily unavailable'); END`, failure.table, failure.condition))
			got, err := m.Submit(t.Context(), alternative)
			if err == nil || !strings.Contains(err.Error(), "dispute evidence temporarily unavailable") || got.Item.ID != "" || got.ConflictID != "" {
				t.Fatalf("failed dispute published a receipt: %+v / %v", got, err)
			}
			if !reflect.DeepEqual(i95MemoryRequest(t, server, http.MethodGet, timeline, "", 200), firstTimeline) ||
				!reflect.DeepEqual(i95MemoryRequest(t, server, http.MethodGet, "/api/memory/conflicts", "", 200), firstList) ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memory_candidates WHERE fact_key='warehouse|receiving-window'`) != 1 ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memory_items WHERE content='北仓周四签收'`) != 0 {
				t.Fatal("failed dispute changed visible evidence, conflict records, or candidate identity")
			}
			memorySQL(t, m, `DROP TRIGGER reject_structured_dispute`)
		})
	}
	disputed, err := m.Submit(t.Context(), alternative)
	if err != nil || disputed.Outcome != "disputed" || disputed.ConflictID == "" || disputed.Item.ID == confirmed.ID {
		t.Fatalf("repaired persistence did not expose both values: %+v / %v", disputed, err)
	}
	alternative.Refs = []string{"dispatch:third"}
	priorDispute := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items/"+disputed.Item.ID, "", 200)
	memorySQL(t, m, `ALTER TABLE conflicts RENAME COLUMN status TO retained_status`)
	if failed, err := m.Submit(t.Context(), alternative); err == nil || !strings.Contains(err.Error(), "v.status") ||
		failed.Item.ID != "" || failed.ConflictID != "" || memoryScalar[int](t, m, `SELECT count(*) FROM memory_candidates WHERE fact_key='warehouse|receiving-window'`) != 2 {
		t.Fatalf("unreadable dispute state was treated as no matching dispute: %+v / %v", failed, err)
	}
	memorySQL(t, m, `ALTER TABLE conflicts RENAME COLUMN retained_status TO status`)
	memorySQL(t, m, `UPDATE memory_items SET version='unreadable disputed version' WHERE id=?`, disputed.Item.ID)
	if failed, err := m.Submit(t.Context(), alternative); err == nil || !strings.Contains(err.Error(), "unreadable disputed version") ||
		failed.Item.ID != "" || failed.ConflictID != "" || memoryScalar[int](t, m, `SELECT count(*) FROM memory_candidates WHERE fact_key='warehouse|receiving-window'`) != 2 {
		t.Fatalf("unreadable matched alternative became a new assertion: %+v / %v", failed, err)
	}
	memorySQL(t, m, `UPDATE memory_items SET version=? WHERE id=?`, disputed.Item.Version, disputed.Item.ID)
	if restored := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items/"+disputed.Item.ID, "", 200); !reflect.DeepEqual(restored, priorDispute) {
		t.Fatalf("retryable dispute read failure changed existing sources or review state: %#v", restored)
	}
	merged, err := m.Submit(t.Context(), alternative)
	if err != nil || merged.ConflictID != disputed.ConflictID || merged.Item.ID != disputed.Item.ID ||
		!reflect.DeepEqual(merged.Item.Refs, []string{"dispatch:second", "dispatch:third"}) ||
		memoryScalar[int](t, m, `SELECT count(*) FROM entity_facts WHERE active_memory_id=?`, confirmed.ID) != 1 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_conflicts WHERE item_a=? AND item_b=?`, confirmed.ID, disputed.Item.ID) != 1 {
		t.Fatalf("second confirming source replaced identity, the active value, or the open dispute: %+v / %v", merged, err)
	}
}

func TestIntegrationI95TimelineRejectsARealCursorFailureAfterReadingAValidFact(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const entity = "ent-manifest"
	candidate := corememory.Candidate{Scope: "domain:manifest", Content: "备用交付清单已签收", EntityRefs: []string{entity}, FactKey: "shipment|backup"}
	first := contractSubmit(t, m, candidate, "accepted")
	candidate.Content, candidate.FactKey = "主交付清单已签收", "shipment|main"
	second := contractSubmit(t, m, candidate, "accepted")
	memorySQL(t, m, `UPDATE entity_facts SET active_since=1 WHERE active_memory_id=?`, first.ID)
	memorySQL(t, m, `UPDATE entity_facts SET active_since=2 WHERE active_memory_id=?`, second.ID)
	const path = "/api/memory/entities/" + entity + "/timeline"
	before := i95MemoryRequest(t, server, http.MethodGet, path, "", 200)
	if len(before["facts"].([]any)) != 2 {
		t.Fatalf("fixture did not store both cited facts: %#v", before)
	}
	// A restored SQL view may read from persisted JSON materialized by an older
	// reporter. Leave the second row's contents invalid to exercise SQLite step.
	memorySQL(t, m, `ALTER TABLE entity_facts RENAME TO retained_entity_facts;
		CREATE INDEX timeline_probe_order ON retained_entity_facts(subject_entity,active_since);
		CREATE VIEW entity_facts AS SELECT fact_key,subject_entity,predicate,
			json_extract(qualifier_json,'$') AS qualifier_json,active_memory_id,
			active_since,disputed_memory_ids_json FROM retained_entity_facts`)
	memorySQL(t, m, `UPDATE retained_entity_facts SET qualifier_json='damaged-json' WHERE active_memory_id=?`, second.ID)
	rows, err := m.store.Query(t.Context(), `SELECT qualifier_json FROM entity_facts WHERE subject_entity=? ORDER BY active_since`, entity)
	if err != nil {
		t.Fatal(err)
	}
	if !rows.Next() || rows.Next() || rows.Err() == nil {
		rows.Close()
		t.Fatal("SQLite cursor did not actually read a first row before encountering the second-row error")
	}
	rows.Close()
	failure := i95MemoryRequest(t, server, http.MethodGet, path, "", 500)
	if failure["error"] != "读取实体时间线失败" || failure["facts"] != nil {
		t.Fatalf("scan-time SQLite error returned an apparently complete timeline: %#v", failure)
	}
	memorySQL(t, m, `DROP VIEW entity_facts; ALTER TABLE retained_entity_facts RENAME TO entity_facts`)
	memorySQL(t, m, `UPDATE entity_facts SET qualifier_json='{}' WHERE active_memory_id=?`, second.ID)
	if after := i95MemoryRequest(t, server, http.MethodGet, path, "", 200); !reflect.DeepEqual(after, before) {
		t.Fatalf("once restored the real timeline changed identity, date, or evidence: %#v / %#v", before, after)
	}
}

func TestIntegrationI95StructuredFactAdoptionKeepsItsOldDisputeAndCanRetryAtEachWrite(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const subject = "ent-report-due"
	legacy := corememory.Candidate{Scope: "domain:reports", Key: "delivery-date", Content: "交付日期为周一", EntityRefs: []string{subject},
		Refs: []string{"raw:old-calendar"}}
	item := contractSubmit(t, m, legacy, "accepted")
	explicit := legacy
	explicit.FactKey, explicit.Refs = "reports|delivery", []string{"raw:confirmed-calendar"}
	const timeline = "/api/memory/entities/" + subject + "/timeline"
	initial := i95MemoryRequest(t, server, http.MethodGet, timeline, "", 200)
	for _, stage := range []struct{ event, table, when string }{
		{"UPDATE OF fact_key", "memories", "NEW.fact_key='reports|delivery'"},
		{"INSERT", "entity_facts", "NEW.fact_key='reports|delivery'"},
		{"DELETE", "entity_facts", "OLD.fact_key LIKE 'legacy|%'"},
	} {
		t.Run(stage.event+" "+stage.table, func(t *testing.T) {
			memorySQL(t, m, fmt.Sprintf(`CREATE TRIGGER stop_fact_adoption BEFORE %s ON %s WHEN %s
				BEGIN SELECT RAISE(ABORT,'legacy fact conversion unavailable'); END`, stage.event, stage.table, stage.when))
			if result, err := m.Submit(t.Context(), explicit); err == nil || !strings.Contains(err.Error(), "legacy fact conversion unavailable") ||
				result.Item.ID != "" || result.ConflictID != "" {
				t.Fatalf("failure in legacy slot conversion returned a published receipt: %+v / %v", result, err)
			}
			if got := i95MemoryRequest(t, server, http.MethodGet, timeline, "", 200); !reflect.DeepEqual(got, initial) ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memory_candidates WHERE item_id=?`, item.ID) != 1 {
				t.Fatalf("failed slot adoption changed previous evidence or created a new candidate: %#v", got)
			}
			memorySQL(t, m, `DROP TRIGGER stop_fact_adoption`)
		})
	}
	memorySQL(t, m, `UPDATE entity_facts SET disputed_memory_ids_json='["existing-review"]' WHERE active_memory_id=?`, item.ID)
	merged := contractSubmit(t, m, explicit, "merged")
	detail := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items/"+item.ID, "", 200)
	if merged.ID != item.ID || !reflect.DeepEqual(merged.Refs, []string{"raw:old-calendar", "raw:confirmed-calendar"}) ||
		len(detail["canonicalRefs"].([]any)) != 2 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM entity_facts WHERE fact_key='reports|delivery' AND active_memory_id=?`, item.ID) != 1 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM entity_facts WHERE fact_key LIKE 'legacy|%' AND active_memory_id='' AND disputed_memory_ids_json='["existing-review"]'`) != 1 {
		t.Fatalf("successful retry detached canonical evidence, replaced identity, or erased review history: %+v / %#v", merged, detail)
	}
	active := i95MemoryRequest(t, server, http.MethodGet, timeline, "", 200)
	retract := corememory.Candidate{Scope: item.Scope, TargetID: item.ID, Mode: "retract"}
	for _, fault := range []struct{ setup, restore string }{
		{`CREATE TRIGGER reject_removal BEFORE INSERT ON memory_item_history BEGIN SELECT RAISE(ABORT,'history unavailable'); END`, `DROP TRIGGER reject_removal`},
		{`CREATE TRIGGER reject_removal BEFORE UPDATE OF active_memory_id ON entity_facts BEGIN SELECT RAISE(ABORT,'timeline unavailable'); END`, `DROP TRIGGER reject_removal`},
		{`ALTER TABLE memory_fts_v3 RENAME TO retained_fts`, `ALTER TABLE retained_fts RENAME TO memory_fts_v3`},
	} {
		memorySQL(t, m, fault.setup)
		if result, err := m.Submit(t.Context(), retract); err == nil || result.Item.ID != "" {
			t.Fatalf("incomplete retraction published a durable result: %+v / %v", result, err)
		}
		if got := i95MemoryRequest(t, server, http.MethodGet, timeline, "", 200); !reflect.DeepEqual(got, active) ||
			!reflect.DeepEqual(i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items/"+item.ID, "", 200), detail) {
			t.Fatalf("failed retraction removed evidence before its index and history were committed: %#v", got)
		}
		memorySQL(t, m, fault.restore)
	}
	retired := contractSubmit(t, m, retract, "retracted")
	if retired.ID != item.ID || memoryScalar[int](t, m, `SELECT count(*) FROM entity_facts WHERE active_memory_id=?`, item.ID) != 0 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_fts_v3 WHERE memory_id=?`, item.ID) != 0 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_item_history WHERE item_id=? AND version=1`, item.ID) != 1 {
		t.Fatalf("retraction retry did not keep original history and retire both active indexes: %+v", retired)
	}
}

func TestIntegrationI95OpinionWriteCommitsAttributionAndEntityEvidenceTogether(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const entity = "ent-approved-report"
	candidate := corememory.Candidate{Scope: "domain:procurement", Content: "本报告应当采用双签收，我认为可以先试行",
		Assertion: "opinion", AttributedTo: "reviewer", EntityRefs: []string{entity, ""}, Refs: []string{"raw:review-notes"}}
	const list = "/api/memory/items?type=semantic&scope=domain%3Aprocurement"
	for _, checkpoint := range []string{"attribution", "entities"} {
		memorySQL(t, m, `CREATE TRIGGER refuse_opinion BEFORE INSERT ON `+checkpoint+
			` BEGIN SELECT RAISE(ABORT,'report write projection unavailable'); END`)
		if result, err := m.Submit(t.Context(), candidate); err == nil || !strings.Contains(err.Error(), "report write projection unavailable") ||
			result.Item.ID != "" || result.Outcome != "" {
			t.Fatalf("failed opinion wrote an accepted-looking receipt: %+v / %v", result, err)
		}
		if got := i95MemoryRequest(t, server, http.MethodGet, list, "", 200); got["total"] != float64(0) ||
			memoryScalar[int](t, m, `SELECT count(*) FROM memory_candidates`) != 0 ||
			memoryScalar[int](t, m, `SELECT count(*) FROM canonical_units`) != 0 {
			t.Fatalf("failed opinion materialized a partial source or unowned memory: %#v", got)
		}
		memorySQL(t, m, `DROP TRIGGER refuse_opinion`)
	}
	item := contractSubmit(t, m, candidate, "accepted")
	result := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items/"+item.ID, "", 200)
	attribution := result["attribution"].([]any)
	if result["item"].(map[string]any)["assertion"] != "opinion" || len(attribution) != 1 ||
		attribution[0].(map[string]any)["attributedTo"] != "reviewer" ||
		!reflect.DeepEqual(result["item"].(map[string]any)["entityRefs"], []any{entity}) ||
		memoryScalar[int](t, m, `SELECT count(*) FROM entity_facts WHERE active_memory_id=?`, item.ID) != 0 {
		t.Fatalf("successful retry lost attribution or produced a factual inference from an opinion: %#v", result)
	}
}

func TestIntegrationI95MemoryOwnershipSwitchRollsBackWhenGraphEdgeCannotPersist(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	c := corememory.Candidate{Kind: "progress", Scope: "task:handoff", Key: "task:handoff", Content: "交接材料已归档", OwnerAgent: "agent:first"}
	current := contractSubmit(t, m, c, "accepted")
	const entity = "ent-task-handoff"
	originalRelation := memoryScalar[string](t, m, `SELECT id FROM entity_relations WHERE from_entity=? AND to_entity='ent-agent-first' AND valid_to=0`, entity)
	c.OwnerAgent = "agent:second"
	for _, stage := range []string{
		`INSERT ON entities WHEN NEW.id='ent-task-handoff'`,
		`INSERT ON entities WHEN NEW.id='ent-agent-second'`,
		`UPDATE ON entity_relations WHEN NEW.valid_to>0`,
		`UPDATE ON recall_edges WHEN NEW.valid_to>0`,
		`INSERT ON entity_relations WHEN NEW.to_entity='ent-agent-second'`,
		`INSERT ON recall_edges WHEN NEW.direction='reverse' AND NEW.src_entity='ent-agent-second'`,
	} {
		memorySQL(t, m, `CREATE TRIGGER reject_ownership BEFORE `+stage+` BEGIN SELECT RAISE(ABORT,'fixture ownership write failed'); END`)
		failed, err := m.Submit(t.Context(), c)
		if err == nil || !strings.Contains(err.Error(), "fixture ownership write failed") || failed.Item.ID != "" {
			t.Fatalf("ownership failure at %s produced receipt: %+v, %v", stage, failed, err)
		}
		if got := memoryScalar[int](t, m, `SELECT count(*) FROM recall_edges WHERE edge_id=? AND valid_to=0`, originalRelation); got != 2 ||
			memoryScalar[int](t, m, `SELECT count(*) FROM entity_relations WHERE to_entity='ent-agent-second'`) != 0 {
			t.Fatalf("old owner or its cited edges were closed by failed switch at %s: %d", stage, got)
		}
		oldDetail := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items/"+current.ID, "", 200)
		if oldDetail["item"].(map[string]any)["ownerAgent"] != "agent:first" || len(oldDetail["history"].([]any)) != 0 {
			t.Fatalf("failed switch at %s changed the persisted item: %#v", stage, oldDetail)
		}
		memorySQL(t, m, `DROP TRIGGER reject_ownership`)
	}
	updated := contractSubmit(t, m, c, "merged")
	if updated.ID != current.ID || updated.Version != current.Version+1 || memoryScalar[int](t, m, `SELECT count(*) FROM recall_edges WHERE edge_id=? AND valid_to=0`, originalRelation) != 0 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM recall_edges WHERE source_item=? AND source_version=? AND valid_to=0`, updated.ID, updated.Version) != 2 {
		t.Fatalf("successful owner switch did not preserve paired, versioned relation: %+v", updated)
	}
}
