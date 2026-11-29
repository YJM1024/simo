package memory

import (
	"net/http"
	"path/filepath"
	"reflect"
	"testing"

	corememory "simo/internal/core/memory"
	"simo/internal/platform/sqlite"
)

func TestIntegrationI95TextRetractionKeepsTheTargetAndOtherWriteDomainsSeparate(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const common = "彩色签收单张贴南墙"
	const otherScope = "domain:session-other"
	original := contractSubmit(t, m, corememory.Candidate{Scope: "global", Content: common, Key: "signed-copy",
		Refs: []string{"raw:original"}, CanonicalRefs: []string{"original-canonical"}}, "accepted")
	neighbor := contractSubmit(t, m, corememory.Candidate{Scope: otherScope, Content: common, Key: "neighbor-copy"}, "accepted")
	otherOwner := contractSubmit(t, m, corememory.Candidate{Scope: "global", Content: common, Key: "review-copy", OwnerAgent: "reviewer"}, "accepted")
	sensitive := contractSubmit(t, m, corememory.Candidate{Scope: "global", Content: common, Key: "private-copy", Sensitivity: "sensitive"}, "accepted")
	recent := contractSubmit(t, m, corememory.Candidate{Scope: "global", Content: "纸质登记原件放在资料柜", Key: "recent-copy"}, "accepted")
	path := "/api/memory/items/" + original.ID
	before := i95MemoryRequest(t, server, http.MethodGet, path, "", 200)
	keep := func(item corememory.Item) {
		t.Helper()
		if count := memoryScalar[int](t, m, `SELECT count(*) FROM memories WHERE id=? AND status='active' AND version=?`, item.ID, item.Version); count != 1 {
			t.Fatalf("retraction changed an unselected item %s", item.ID)
		}
	}
	ignore := func(request corememory.Candidate) {
		t.Helper()
		request.Mode = "retract"
		if result, err := m.Submit(t.Context(), request); err != nil || result.Outcome != "ignored" || result.Item.ID != "" {
			t.Fatalf("missing or unauthorized retraction returned success: %+v for %+v / %v", result, request, err)
		}
	}
	for _, unavailable := range []corememory.Candidate{
		{Scope: "global", TargetID: neighbor.ID},
		{Scope: "global", TargetID: otherOwner.ID},
		{Scope: "global", TargetID: sensitive.ID},
		{Scope: "global", Key: otherOwner.Key},
		{Scope: "global", Key: sensitive.Key},
		{Scope: "domain:session-empty", Content: common},
		{Scope: "global", Content: "没有这条事实"},
		{Scope: "global", Content: " 	"},
	} {
		ignore(unavailable)
	}
	for _, item := range []corememory.Item{original, neighbor, otherOwner, sensitive, recent} {
		keep(item)
	}
	memorySQL(t, m, `UPDATE memories SET content='未对齐的旧投影' WHERE id=?`, original.ID)
	ignore(corememory.Candidate{Scope: "global", Content: common})
	keep(original)
	memorySQL(t, m, `UPDATE memories SET content=? WHERE id=?`, common, original.ID)
	retracted := contractSubmit(t, m, corememory.Candidate{Mode: "retract", Scope: "global", Content: " " + common + " "}, "retracted")
	if retracted.ID != original.ID || retracted.Version != 2 || !reflect.DeepEqual(retracted.Refs, original.Refs) {
		t.Fatalf("text selection replaced the wrong memory or rewrote its raw source: %+v", retracted)
	}
	ignore(corememory.Candidate{Scope: "global", Content: common})
	ignore(corememory.Candidate{Scope: "global", TargetID: original.ID, Key: recent.Key})
	after := i95MemoryRequest(t, server, http.MethodGet, path, "", 200)
	if status := after["item"].(map[string]any)["status"]; status != "retracted" ||
		!reflect.DeepEqual(after["canonicalRefs"], before["canonicalRefs"]) || len(after["history"].([]any)) != 1 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_fts_v3 WHERE memory_id=?`, original.ID) != 0 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM entity_facts WHERE active_memory_id=?`, original.ID) != 0 {
		t.Fatalf("retraction or retry detached canonical evidence, changed history, or retained an active pointer: %#v", after)
	}
	for _, item := range []corememory.Item{neighbor, otherOwner, sensitive, recent} {
		keep(item)
	}
	if explicit := contractSubmit(t, m, corememory.Candidate{Mode: "retract", Scope: otherScope, TargetID: neighbor.ID,
		Key: recent.Key, Content: recent.Content}, "retracted"); explicit.ID != neighbor.ID {
		t.Fatalf("authorized explicit ID lost precedence over secondary selectors: %+v", explicit)
	}
	if keyed := contractSubmit(t, m, corememory.Candidate{Mode: "retract", Scope: "global", Key: otherOwner.Key,
		OwnerAgent: "agent:reviewer"}, "retracted"); keyed.ID != otherOwner.ID {
		t.Fatalf("authorized structured key did not find its existing owner: %+v", keyed)
	}
	keep(recent)
}

func TestIntegrationI95AmbiguousRetractionDoesNotChooseAmongSameScopeFacts(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const scope = "domain:session-decisions"
	const text = "周六关闭签到窗口"
	left := contractSubmit(t, m, corememory.Candidate{Scope: scope, Key: "west", Content: text,
		EntityRefs: []string{"west-entrance"}}, "accepted")
	right := contractSubmit(t, m, corememory.Candidate{Scope: scope, Key: "east", Content: text,
		EntityRefs: []string{"east-entrance"}}, "accepted")
	request := corememory.Candidate{Mode: "retract", Scope: scope, Content: text}
	for range 2 {
		got, err := m.Submit(t.Context(), request)
		if err != nil || got.Outcome != "ignored" || got.Item.ID != "" {
			t.Fatalf("ambiguous text selected one of two labeled facts: %+v / %v", got, err)
		}
	}
	for _, item := range []corememory.Item{left, right} {
		saved := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items/"+item.ID, "", 200)
		if active := saved["item"].(map[string]any); active["status"] != "active" || active["version"] != float64(1) ||
			len(saved["history"].([]any)) != 0 || memoryScalar[int](t, m, `SELECT count(*) FROM memory_fts_v3 WHERE memory_id=?`, item.ID) != 1 {
			t.Fatalf("ambiguous retraction changed an independently sourced fact: %#v", saved)
		}
	}
}

func TestIntegrationI95TextRetractionPreservesUpgradedLegacyReferences(t *testing.T) {
	t.Setenv("SIMO_MEMORY_V3", "off")
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "archived.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	steps := migrations()
	if err := db.Migrate(t.Context(), "memory", steps[:1]); err != nil {
		t.Fatal(err)
	}
	m := testModuleOn(t, db)
	memorySQL(t, m, `INSERT INTO memory_items(id,kind,scope,key,content,source,authority,confidence,status,version,importance,refs,created_at,updated_at)
		VALUES('old-target','fact','domain:legacy','memo','在旧库保存的签收日期','user','user_confirmed',0.9,'active',2,6,'["legacy-document"]',1,2),
		('old-recent','fact','domain:legacy','separate','当前年度的交付表','user','user_confirmed',0.9,'active',1,6,'[]',3,4)`)
	if err := db.Migrate(t.Context(), "memory", steps); err != nil {
		t.Fatal(err)
	}
	got := contractSubmit(t, m, corememory.Candidate{Mode: "retract", Scope: "domain:legacy", Content: "在旧库保存的签收日期"}, "retracted")
	if got.ID != "old-target" || got.Version != 3 || !reflect.DeepEqual(got.Refs, []string{"legacy-document"}) ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_item_history WHERE item_id='old-target' AND version=2 AND refs='["legacy-document"]'`) != 1 {
		t.Fatalf("retraction lost a migrated legacy record or changed its original reference: %+v", got)
	}
	server := i95MemoryServer(t, m)
	current := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items?scope=domain%3Alegacy", "", 200)
	if items := current["items"].([]any); len(items) != 1 || items[0].(map[string]any)["id"] != "old-recent" {
		t.Fatalf("compatibility reader lost a more recent unrelated item or exposed a retracted one: %#v", current)
	}
}
