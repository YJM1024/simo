package memory

import (
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	corememory "simo/internal/core/memory"
	"simo/internal/platform/sqlite"
)

func TestIntegrationStructuredFactMergesTwoAuthorizedSourcesAndPublishesOneDispute(t *testing.T) {
	m := newTestMemory(t)
	first := corememory.Candidate{Scope: "domain:shared-project", Key: "source-one", FactKey: "project|code|{}",
		Content: "项目代号为蓝鹭", OwnerAgent: "guide", EntityRefs: []string{"ent-project"}, Refs: []string{"raw:one", "session:one"}, CanonicalRefs: []string{"can-one"}}
	second := first
	second.Key, second.OwnerAgent = "source-two", "agent:guide"
	second.Refs, second.CanonicalRefs = []string{"raw:two", "session:two"}, []string{"can-two"}
	created, err := m.Submit(t.Context(), first)
	if err != nil || created.Outcome != "accepted" || created.Item.Status != "active" {
		t.Fatalf("first assertion: %+v, %v", created, err)
	}
	assertConcurrentReceipt := func(candidate corememory.Candidate, outcome, status string) corememory.SubmitResult {
		t.Helper()
		type receipt struct {
			value corememory.SubmitResult
			err   error
		}
		const attempts = 6
		ch := make(chan receipt, attempts)
		var wg sync.WaitGroup
		for range attempts {
			wg.Go(func() {
				value, err := m.Submit(t.Context(), candidate)
				ch <- receipt{value, err}
			})
		}
		wg.Wait()
		close(ch)
		var original corememory.SubmitResult
		for attempt := range ch {
			if attempt.err != nil || attempt.value.Outcome != outcome || attempt.value.Item.Status != status {
				t.Fatalf("concurrent receipt: %+v, %v", attempt.value, attempt.err)
			}
			if original.Item.ID == "" {
				original = attempt.value
			}
			if attempt.value.Item.ID != original.Item.ID || attempt.value.ConflictID != original.ConflictID || attempt.value.Item.Version != original.Item.Version {
				t.Fatalf("replayed receipt: %+v, original %+v", attempt.value, original)
			}
		}
		return original
	}
	merged := assertConcurrentReceipt(second, "merged", "active")
	wantRefs := []string{"raw:one", "session:one", "raw:two", "session:two"}
	if merged.Item.ID != created.Item.ID || merged.Item.Version != created.Item.Version || merged.Item.Strength != 1 || !reflect.DeepEqual(merged.Item.Refs, wantRefs) {
		t.Fatalf("same fact should merge provenance once: %+v", merged)
	}
	legacy := memoryJSON(t, m, http.MethodGet, "/api/memory/items?scope=domain%3Ashared-project", "", 200)["items"].([]any)
	if len(legacy) != 1 || !reflect.DeepEqual(legacy[0].(map[string]any)["refs"], []any{"raw:one", "session:one", "raw:two", "session:two"}) {
		t.Fatalf("legacy reads should include both sources: %#v", legacy)
	}
	detail := memoryJSON(t, m, http.MethodGet, "/api/memory/items/"+created.Item.ID, "", 200)
	if !reflect.DeepEqual(detail["canonicalRefs"], []any{"can-one", "can-two"}) || detail["item"].(map[string]any)["factKey"] != first.FactKey {
		t.Fatalf("V3 should preserve both canonical references and public fact key: %#v", detail)
	}
	if refs := memoryScalar[string](t, m, `SELECT raw_refs_json FROM memories WHERE id=?`, created.Item.ID); refs != mustJSON(wantRefs) {
		t.Fatalf("V3 raw provenance: %s", refs)
	}

	different := second
	different.Content, different.Refs, different.CanonicalRefs = "项目代号为墨池", []string{"raw:conflict"}, []string{"can-conflict"}
	disputed := assertConcurrentReceipt(different, "disputed", "disputed")
	if disputed.Item.ID == created.Item.ID || disputed.ConflictID == "" || !reflect.DeepEqual(disputed.Item.ConflictWith, []string{created.Item.ID}) {
		t.Fatalf("different value should have a linked dispute: %+v", disputed)
	}
	legacyPairs := memoryJSON(t, m, http.MethodGet, "/api/memory/conflicts", "", 200)["conflicts"].([]any)
	if len(legacyPairs) != 1 || legacyPairs[0].(map[string]any)["id"] != disputed.ConflictID {
		t.Fatalf("legacy conflict should match the submitted receipt: %#v", legacyPairs)
	}
	detail = memoryJSON(t, m, http.MethodGet, "/api/memory/items/"+disputed.Item.ID, "", 200)
	if conflicts := detail["conflicts"].([]any); len(conflicts) != 1 || conflicts[0].(map[string]any)["id"] != disputed.ConflictID || detail["item"].(map[string]any)["status"] != "disputed" {
		t.Fatalf("V3 conflict should match legacy and the receipt: %#v", detail)
	}
	if count := memoryScalar[int](t, m, `SELECT count(*) FROM memory_candidates WHERE fact_key=?`, first.FactKey); count != 3 {
		t.Fatalf("Retries must not append receipts: %d", count)
	}
	otherEvidence := different
	otherEvidence.Refs, otherEvidence.CanonicalRefs = []string{"raw:confirmation"}, []string{"can-confirmation"}
	confirmedDispute, err := m.Submit(t.Context(), otherEvidence)
	if err != nil || confirmedDispute.Item.ID != disputed.Item.ID || confirmedDispute.ConflictID != disputed.ConflictID ||
		!reflect.DeepEqual(confirmedDispute.Item.Refs, []string{"raw:conflict", "raw:confirmation"}) {
		t.Fatalf("additional evidence should keep the same disputed alternative: %+v, %v", confirmedDispute, err)
	}

	different.Content, different.Refs, different.CanonicalRefs = "项目代号为赤隼", []string{"raw:other"}, []string{"can-other"}
	other, err := m.Submit(t.Context(), different)
	if err != nil || other.Outcome != "disputed" {
		t.Fatalf("second proposed value: %+v, %v", other, err)
	}
	timeline := memoryJSON(t, m, http.MethodGet, "/api/memory/entities/ent-project/timeline", "", 200)["facts"].([]any)
	if len(timeline) != 1 || timeline[0].(map[string]any)["activeMemoryId"] != created.Item.ID || !reflect.DeepEqual(
		timeline[0].(map[string]any)["disputedMemoryIds"], []any{disputed.Item.ID, other.Item.ID}) {
		t.Fatalf("timeline must retain one active fact and every disputed alternative: %#v", timeline)
	}
}

func TestIntegrationFactSlotsKeepPrivateSessionsOwnersAndSubjectsSeparate(t *testing.T) {
	m := newTestMemory(t)
	candidate := corememory.Candidate{Scope: "domain:session-red", Key: "location", FactKey: "project|location", Content: "同一事实 红屋 私有", OwnerAgent: "agent:keeper",
		Sensitivity: "sensitive", EntityRefs: []string{"ent-project"}, Refs: []string{"raw:red"}}
	red, err := m.Submit(t.Context(), candidate)
	if err != nil || red.Outcome != "accepted" {
		t.Fatalf("red: %+v, %v", red, err)
	}
	variants := []corememory.Candidate{candidate, candidate, candidate, candidate}
	variants[0].Scope, variants[0].Content, variants[0].Refs = "domain:session-blue", "同一事实 蓝屋 私有", []string{"raw:blue"}
	variants[1].OwnerAgent, variants[1].Content, variants[1].Refs = "agent:other", "同一事实 其他所有者 私有", []string{"raw:other"}
	variants[2].EntityRefs, variants[2].Content, variants[2].Refs = []string{"ent-other-project"}, "同一事实 其他项目 私有", []string{"raw:project"}
	variants[3].Sensitivity, variants[3].Content, variants[3].Refs = "normal", "同一事实 普通记录", []string{"raw:normal"}
	seen := map[string]bool{red.Item.ID: true}
	for _, variant := range variants {
		got, err := m.Submit(t.Context(), variant)
		if err != nil || got.Outcome != "accepted" || got.Item.Status != "active" || len(got.Item.ConflictWith) != 0 || seen[got.Item.ID] {
			t.Fatalf("isolated assertion linked another scope: %+v, %v", got, err)
		}
		seen[got.Item.ID] = true
	}
	if count := memoryScalar[int](t, m, `SELECT count(*) FROM conflicts`); count != 0 {
		t.Fatalf("unrelated writes created %d conflicts", count)
	}
	got, err := m.Search(t.Context(), corememory.SearchRequest{SessionID: "red", AgentID: "agent:keeper", Query: "同一事实"})
	if err != nil {
		t.Fatal(err)
	}
	contents := []string{}
	for _, item := range got.Items {
		contents = append(contents, item.Content)
	}
	joined := strings.Join(contents, "|")
	if !strings.Contains(joined, "红屋") || strings.Contains(joined, "蓝屋") || strings.Contains(joined, "其他所有者") {
		t.Fatalf("scoped recall exposed unauthorized evidence: %#v", contents)
	}
}

func TestIntegrationFactSlotUpgradePreservesEvidenceAndRepairsOnlyAutomaticDisputes(t *testing.T) {
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "previous.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(t.Context(), "memory", migrations()[:7]); err != nil {
		t.Fatal(err)
	}
	m := testModuleOn(t, db)
	const subject, key = "ent-project", "project|code|{}"
	for _, old := range []struct{ id, scope, value, status, conflict string }{
		{"red", "domain:session-red", "红屋私有 识别样本", "active", `[]`},
		{"red-alternative", "domain:session-red", "红屋争议 识别样本", "disputed", `["red"]`},
		{"blue", "domain:session-blue", "蓝屋私有 识别样本", "disputed", `["red"]`},
	} {
		memorySQL(t, m, `INSERT INTO memory_items(id,kind,scope,key,content,source,authority,confidence,status,version,importance,refs,created_at,updated_at)
			VALUES(?,'fact',?,? ,?,'user','user_confirmed',1,'active',2,5,?,7,9)`, old.id, old.scope, "legacy-"+old.id, old.value, mustJSON([]string{"raw:" + old.id}))
		memorySQL(t, m, `INSERT INTO memories(id,type,owner_agent,assertion,fact_key,content,canonical_refs_json,raw_refs_json,source,authority,confidence,
			status,version,valid_from,sensitivity,legacy_kind,legacy_scope,conflict_with_json,created_at,updated_at)
			VALUES(?,'semantic','agent:keeper','fact',?,?,?,?,'user','user_confirmed',1,?,2,7,'sensitive','fact',?,?,7,9)`, old.id, key, old.value,
			mustJSON([]string{"can-" + old.id}), mustJSON([]string{"raw:" + old.id}), old.status, old.scope, old.conflict)
		memorySQL(t, m, `INSERT INTO memory_fts_v3(memory_id,content) VALUES(?,?)`, old.id, old.value)
		memorySQL(t, m, `INSERT INTO memory_entities(memory_id,entity_id,role) VALUES(?,?,'primary')`, old.id, subject)
	}
	memorySQL(t, m, `INSERT INTO entity_facts VALUES(?,?,'code','{"existing":true}','red',7,'["red-alternative","blue"]',9)`, key, subject)
	for _, record := range []struct{ id, a, b, status, reason string }{
		{"legacy-auto-red", "red", "red-alternative", "open", "同 factKey 不同值"},
		{"conf-red-alternative-red", "red-alternative", "red", "open", "legacy conflict"},
		{"invalid-cross", "red", "blue", "open", "同 factKey 不同值"},
		{"conf-blue-red", "blue", "red", "open", "legacy conflict"},
		{"closed-history", "red", "blue", "resolved", "同 factKey 不同值"},
	} {
		memorySQL(t, m, `INSERT INTO conflicts(id,type,memory_a,memory_b,status,reason,created_at,updated_at) VALUES(?,'fact_contradiction',?,?,?,?,7,9)`,
			record.id, record.a, record.b, record.status, record.reason)
	}
	memorySQL(t, m, `INSERT INTO memory_candidates(id,op,kind,scope,content,source,authority,confidence,status,item_id,created_at)
		VALUES('old-receipt','add','fact','domain:session-red','红屋争议','user','user_confirmed',1,'accepted','red-alternative',7)`)

	if err := db.Migrate(t.Context(), "memory", m.Migrations()); err != nil {
		t.Fatal(err)
	}
	if got := memoryScalar[string](t, m, `SELECT status||':'||conflict_id FROM memory_candidates WHERE id='old-receipt'`); got != "disputed:legacy-auto-red" {
		t.Fatalf("upgraded legacy receipt did not reuse the V3 conflict ID: %s", got)
	}
	if got := memoryScalar[string](t, m, `SELECT status FROM memory_items WHERE id='red-alternative'`); got != "disputed" {
		t.Fatalf("legacy status disagrees with V3: %s", got)
	}
	if got := memoryScalar[string](t, m, `SELECT status||':'||conflict_with_json FROM memories WHERE id='blue'`); got != "active:[]" {
		t.Fatalf("blue slot still references an unrelated private memory: %s", got)
	}
	if got := memoryScalar[int](t, m, `SELECT count(*) FROM conflicts WHERE id IN ('legacy-auto-red','closed-history')`); got != 2 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM conflicts`) != 2 {
		t.Fatalf("the migration must preserve both valid dispute IDs and remove only obsolete automatic links: %d", got)
	}
	if got := memoryScalar[string](t, m, `SELECT predicate||':'||qualifier_json||':'||active_memory_id||':'||disputed_memory_ids_json FROM entity_facts WHERE legacy_scope='domain:session-red'`); got != `code:{"existing":true}:red:["red-alternative"]` {
		t.Fatalf("red timeline lost its provenance or gained an unrelated slot: %s", got)
	}
	if got := memoryScalar[string](t, m, `SELECT active_memory_id||':'||disputed_memory_ids_json FROM entity_facts WHERE legacy_scope='domain:session-blue'`); got != "blue:[]" {
		t.Fatalf("blue timeline inherited an unrelated dispute: %s", got)
	}
	merged, err := m.Submit(t.Context(), corememory.Candidate{Scope: "domain:session-blue", OwnerAgent: "agent:keeper", Sensitivity: "sensitive",
		EntityRefs: []string{subject}, FactKey: key, Content: "蓝屋私有 识别样本", Refs: []string{"raw:new-blue"}, CanonicalRefs: []string{"can-new-blue"}})
	if err != nil || merged.Outcome != "merged" || merged.Item.ID != "blue" || merged.Item.Version != 2 ||
		!reflect.DeepEqual(merged.Item.Refs, []string{"raw:blue", "raw:new-blue"}) {
		t.Fatalf("upgraded fact did not retain ID, source, and version: %+v, %v", merged, err)
	}
	got, err := m.Search(t.Context(), corememory.SearchRequest{SessionID: "blue", AgentID: "keeper", Query: "识别样本"})
	if err != nil || len(got.Items) != 1 || got.Items[0].ID != "blue" {
		t.Fatalf("scoped recall crossed historical private write scopes: %+v, %v", got, err)
	}
	replayed, err := m.Submit(t.Context(), corememory.Candidate{Scope: "domain:session-red", OwnerAgent: "agent:keeper", Sensitivity: "sensitive", EntityRefs: []string{subject},
		FactKey: key, Content: "红屋争议 识别样本", Refs: []string{"raw:red-alternative"}, CanonicalRefs: []string{"can-red-alternative"}})
	if err != nil || replayed.Outcome != "disputed" || replayed.Item.ID != "red-alternative" || replayed.ConflictID != "legacy-auto-red" || replayed.Item.Strength != 0 {
		t.Fatalf("replay should reuse the migrated disputed fact and original conflict ID: %+v, %v", replayed, err)
	}
}

func TestIntegrationFactAssertionAdoptsLegacyKeyAndRollsBackFailedDispute(t *testing.T) {
	m := newTestMemory(t)
	legacy := corememory.Candidate{Scope: "domain:project", Key: "delivery", Content: "交付日期是周一", EntityRefs: []string{"ent-project"},
		Refs: []string{"raw:legacy"}}
	old, err := m.Submit(t.Context(), legacy)
	if err != nil || old.Outcome != "accepted" {
		t.Fatalf("legacy creation: %+v, %v", old, err)
	}
	explicit := legacy
	explicit.FactKey, explicit.Content, explicit.Refs = "project|delivery", "交付日期是周二", []string{"raw:new"}
	memorySQL(t, m, `CREATE TRIGGER reject_fact_conflict BEFORE INSERT ON conflicts BEGIN SELECT RAISE(ABORT,'controlled conflict failure'); END`)
	failed, err := m.Submit(t.Context(), explicit)
	if err == nil || !strings.Contains(err.Error(), "controlled conflict failure") || failed.Item.ID != "" || failed.Outcome != "" || failed.ConflictID != "" {
		t.Fatalf("uncommitted dispute returned a success receipt: %+v, %v", failed, err)
	}
	if count := memoryScalar[int](t, m, `SELECT count(*) FROM memory_items`); count != 1 ||
		memoryScalar[string](t, m, `SELECT fact_key FROM memories WHERE id=?`, old.Item.ID) != "legacy|"+contentHash(legacy.Content) ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_conflicts`) != 0 {
		t.Fatalf("new dispute or legacy slot adoption survived rollback: %d legacy items", count)
	}
	memorySQL(t, m, `DROP TRIGGER reject_fact_conflict`)
	disputed, err := m.Submit(t.Context(), explicit)
	if err != nil || disputed.Outcome != "disputed" || disputed.ConflictID == "" || !reflect.DeepEqual(disputed.Item.ConflictWith, []string{old.Item.ID}) {
		t.Fatalf("retry should adopt legacy active ID and create its dispute: %+v, %v", disputed, err)
	}
	timeline := memoryJSON(t, m, http.MethodGet, "/api/memory/entities/ent-project/timeline", "", 200)["facts"].([]any)
	if len(timeline) != 1 || timeline[0].(map[string]any)["factKey"] != explicit.FactKey || timeline[0].(map[string]any)["activeMemoryId"] != old.Item.ID {
		t.Fatalf("legacy migration left a duplicate or disconnected slot: %#v", timeline)
	}
}
