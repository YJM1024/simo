package memory

import (
	"context"
	"net/http"
	"reflect"
	"slices"
	"testing"

	corememory "simo/internal/core/memory"
)

func contractGet(t *testing.T, m *Module, path string) map[string]any {
	t.Helper()
	w, body := memoryRequest(t, m, http.MethodGet, path, "")
	if w.Code != http.StatusOK || body["ok"] != true {
		t.Fatalf("GET %s returned %d: %v", path, w.Code, body)
	}
	return body
}

func contractRows(t *testing.T, obj map[string]any, field string) []map[string]any {
	t.Helper()
	list, ok := obj[field].([]any)
	if !ok {
		t.Fatalf("expected array %q in %v", field, obj)
	}
	rows := make([]map[string]any, 0, len(list))
	for _, entry := range list {
		row, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("expected object in %s, got %v", field, entry)
		}
		rows = append(rows, row)
	}
	return rows
}

// Covers: AC-MEM-001-01, AC-MEM-002-01
func TestIntegrationMemoryOpinionProvenanceAcrossReads(t *testing.T) {
	m := newTestMemory(t)
	c := corememory.Candidate{Content: "桂花香气适合秋茶", Type: "semantic", Assertion: "opinion", AttributedTo: "品鉴人", OwnerAgent: "agent:review", Scope: "domain:tasting", Refs: []string{"message-first"}, EntityRefs: []string{"ent-tasting"}}
	item := contractSubmit(t, m, c, "accepted")
	detail := contractGet(t, m, "/api/memory/items/"+item.ID)
	value := detail["item"].(map[string]any)
	if value["content"] != c.Content || value["assertion"] != "opinion" || value["ownerAgent"] != c.OwnerAgent || value["attributedTo"] != c.AttributedTo {
		t.Fatalf("detail %v", value)
	}
	attribution := contractRows(t, detail, "attribution")
	if len(attribution) != 1 || attribution[0]["attributedTo"] != c.AttributedTo {
		t.Fatalf("attribution %v", attribution)
	}
	refs, ok := detail["canonicalRefs"].([]any)
	if !ok || len(refs) != 1 {
		t.Fatalf("canonical refs %v", refs)
	}
	canonical := contractGet(t, m, "/api/memory/canonical/"+refs[0].(string))["canonical"].(map[string]any)
	if canonical["id"] != refs[0] || !reflect.DeepEqual(canonical["rawRefs"], []any{"message-first"}) {
		t.Fatalf("canonical %v", canonical)
	}
	resp := contractGet(t, m, "/api/memory/items?type=semantic&entityId=ent-tasting&scope=domain:tasting&limit=1")
	rows := contractRows(t, resp, "items")
	if resp["total"] != float64(1) || len(rows) != 1 || rows[0]["id"] != item.ID || rows[0]["attributedTo"] != c.AttributedTo {
		t.Fatalf("list %+v", resp)
	}
	for _, agent := range []string{"review", "another"} {
		svc, err := m.AgentMemory(t.Context(), agent, 0)
		if err != nil {
			t.Fatal(err)
		}
		r := contractRows(t, contractGet(t, m, "/api/memory/agents/"+agent+"/memory"), "items")
		if agent == "review" {
			if len(svc) != 1 || len(r) != 1 || svc[0]["id"] != item.ID || r[0]["id"] != item.ID {
				t.Fatalf("owner %s service=%v http=%v", agent, svc, r)
			}
		} else if len(svc) != 0 || len(r) != 0 {
			t.Fatalf("other agent unexpectedly saw %v / %v", svc, r)
		}
	}
}

// Covers: AC-MEM-001-01, AC-MEM-001-02, AC-MEM-002-01
func TestIntegrationMemoryEntityPyramidAndTimeline(t *testing.T) {
	m := newTestMemory(t)
	c := corememory.Candidate{Content: "东馆收藏展九月开放", Scope: "domain:museum", FactKey: "museum|opens", EntityRefs: []string{"ent-museum"}, OwnerAgent: "agent:guide"}
	item := contractSubmit(t, m, c, "accepted")
	entities, err := m.MemoryEntities(t.Context(), "domain", "ent-museum", 5)
	if err != nil || len(entities) != 1 || entities[0]["id"] != "ent-museum" {
		t.Fatalf("entity service %v %v", entities, err)
	}
	list := contractRows(t, contractGet(t, m, "/api/memory/entities?kind=domain&q=museum&ownerAgent=agent:guide"), "entities")
	if len(list) != 1 || list[0]["id"] != "ent-museum" {
		t.Fatalf("entity list %v", list)
	}
	detail := contractGet(t, m, "/api/memory/entities/ent-museum")
	if detail["memoryCounts"].(map[string]any)["semantic"] != float64(1) {
		t.Fatalf("counts %v", detail)
	}
	facts := contractRows(t, contractGet(t, m, "/api/memory/entities/ent-museum/timeline"), "facts")
	if len(facts) != 1 || facts[0]["factKey"] != c.FactKey || facts[0]["activeMemoryId"] != item.ID {
		t.Fatalf("timeline %v", facts)
	}
	pyramid, err := m.MemoryPyramid(t.Context(), "ent-museum", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	nodes := pyramid["nodes"].([]map[string]any)
	if len(nodes) != 1 || nodes[0]["text"] != c.Content || nodes[0]["view"] != "what_happened" {
		t.Fatalf("service pyramid %v", pyramid)
	}
	httpNodes := contractRows(t, contractGet(t, m, "/api/memory/pyramid?entityId=ent-museum&level=0"), "nodes")
	if len(httpNodes) != 1 || nodes[0]["id"] != httpNodes[0]["id"] {
		t.Fatalf("HTTP pyramid %v", httpNodes)
	}
}

// Covers: AC-MEM-001-01, AC-MEM-001-02, AC-MEM-002-02
func TestIntegrationMemoryPagingRetainsScopeAndLookup(t *testing.T) {
	m := newTestMemory(t)
	c := corememory.Candidate{Type: "semantic", Scope: "task:collection"}
	var want []string
	for _, txt := range []string{"玉器征集", "铜器征集", "陶器征集"} {
		c.Content = txt
		want = append(want, contractSubmit(t, m, c, "accepted").ID)
	}
	c.Scope = "task:restoration"
	c.Content = "壁画修复"
	contractSubmit(t, m, c, "accepted")
	var got []string
	for _, offset := range []string{"0", "1", "2"} {
		body := contractGet(t, m, "/api/memory/items?scope=task:collection&type=semantic&limit=1&offset="+offset)
		rows := contractRows(t, body, "items")
		if len(rows) != 1 || body["total"] != float64(3) {
			t.Fatalf("page %s %v", offset, body)
		}
		r := rows[0]
		got = append(got, r["id"].(string))
		d := contractGet(t, m, "/api/memory/items/"+r["id"].(string))["item"].(map[string]any)
		for _, key := range []string{"id", "scope", "type", "content", "ownerAgent", "version", "status", "canonicalRefs"} {
			if !reflect.DeepEqual(r[key], d[key]) {
				t.Fatalf("page %s %s: list=%v detail=%v", offset, key, r[key], d[key])
			}
		}
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("pages %v, want %v", got, want)
	}
	for _, path := range []string{"items/absent", "entities/absent", "canonical/absent"} {
		w, obj := memoryRequest(t, m, "GET", "/api/memory/"+path, "")
		if w.Code != 404 || obj["ok"] != false {
			t.Errorf("missing %s returned %d %v", path, w.Code, obj)
		}
	}
}

// Covers: AC-MEM-003-01, AC-MEM-002-01
func TestIntegrationMemoryRetractingOpinionKeepsOriginalSource(t *testing.T) {
	m := newTestMemory(t)
	c := corememory.Candidate{Scope: "domain:tasting", Content: "夏季宜用白茶", Type: "semantic", Assertion: "opinion", AttributedTo: "主品评员", OwnerAgent: "agent:tea", EntityRefs: []string{"ent-drink"}, Refs: []string{"msg-review"}}
	item := contractSubmit(t, m, c, "accepted")
	initial := contractGet(t, m, "/api/memory/items/"+item.ID)
	contractSubmit(t, m, corememory.Candidate{Scope: c.Scope, TargetID: item.ID, Mode: "retract", OwnerAgent: c.OwnerAgent}, "retracted")
	final := contractGet(t, m, "/api/memory/items/"+item.ID)
	a, b := initial["item"].(map[string]any), final["item"].(map[string]any)
	if b["status"] != "retracted" {
		t.Fatalf("status after retract: %v", b["status"])
	}
	for _, field := range []string{"ownerAgent", "assertion", "attributedTo", "entityRefs", "canonicalRefs", "factKey", "content"} {
		if !reflect.DeepEqual(a[field], b[field]) {
			t.Errorf("lost original %s on retraction: %v -> %v", field, a[field], b[field])
		}
	}
	if !reflect.DeepEqual(initial["attribution"], final["attribution"]) {
		t.Error("original provenance changed on retract")
	}
	active := contractRows(t, contractGet(t, m, "/api/memory/agents/tea/memory"), "items")
	if len(active) != 0 {
		t.Fatalf("retracted memory visible in active agent memory: %v", active)
	}
}

// Covers: AC-MEM-002-01, AC-MEM-002-02
func TestIntegrationMemoryScopedEntityOwnershipHasProvenance(t *testing.T) {
	m := newTestMemory(t)
	c := corememory.Candidate{Content: "门票改为上午九时发放", Scope: "domain:session-branch-east", OwnerAgent: "agent:guide", Refs: []string{"msg-opening"}}
	item := contractSubmit(t, m, c, "accepted")
	item = contractSubmit(t, m, c, "merged")
	entities, err := m.MemoryEntities(t.Context(), "conversation", "branch-east", 10)
	if err != nil || len(entities) != 1 || entities[0]["ownerAgent"] != c.OwnerAgent {
		t.Fatalf("conversation projection %v, %v", entities, err)
	}
	entity := entities[0]["id"].(string)
	body := contractGet(t, m, "/api/memory/graph?entityId="+entity)
	edges := contractRows(t, body, "edges")
	if len(edges) != 1 || edges[0]["from"] != entity || edges[0]["relType"] != "owned_by" {
		t.Fatalf("owned_by projection %v", edges)
	}
	var source string
	var version int
	err = m.store.QueryRow(t.Context(), `SELECT json_extract(attrs_json,'$.sourceItem'),json_extract(attrs_json,'$.sourceVersion') FROM entity_relations WHERE from_entity=? AND to_entity=? AND rel_type='owned_by'`, entity, edges[0]["to"]).Scan(&source, &version)
	if err != nil || source != item.ID || version != item.Version {
		t.Fatalf("relation provenance %q@%d vs %q@%d: %v", source, version, item.ID, item.Version, err)
	}
	c.Scope = "global"
	c.Content = "通用购票须知"
	contractSubmit(t, m, c, "accepted")
	global := contractRows(t, contractGet(t, m, "/api/memory/graph?entityId=ent-global"), "edges")
	for _, edge := range global {
		if edge["relType"] == "owned_by" {
			t.Errorf("global was assigned an owner: %v", edge)
		}
	}
}

// Covers: AC-MEM-001-01, AC-MEM-003-01
func TestIntegrationMemoryLegacyReadersKeepCountsAndDisputes(t *testing.T) {
	m := newTestMemory(t)
	c := corememory.Candidate{Kind: "fact", Scope: "domain:gallery", Key: "branch", Content: "南馆开放"}
	original := contractSubmit(t, m, c, "accepted")
	rows := contractRows(t, contractGet(t, m, "/api/memory?q=南馆&scope=domain:gallery"), "items")
	if len(rows) != 1 || rows[0]["id"] != original.ID {
		t.Fatalf("search did not return exact item %v", rows)
	}
	c.Content = "北馆开放"
	conflicting := contractSubmit(t, m, c, "disputed")
	c.Scope = "task:unrelated"
	c.Key = ""
	c.Content = "另行修改海报"
	extra := contractSubmit(t, m, c, "accepted")
	contractSubmit(t, m, corememory.Candidate{Mode: "retract", Scope: c.Scope, TargetID: extra.ID}, "retracted")
	scopes := contractRows(t, contractGet(t, m, "/api/memory/scopes"), "scopes")
	if len(scopes) != 1 || scopes[0]["scope"] != "domain:gallery" || scopes[0]["count"] != float64(2) {
		t.Fatalf("visible scope counts: %v", scopes)
	}
	pairs := contractRows(t, contractGet(t, m, "/api/memory/conflicts"), "conflicts")
	if len(pairs) != 1 || pairs[0]["scope"] != "domain:gallery" || pairs[0]["reason"] != "semantic" {
		t.Fatalf("conflict projection: %v", pairs)
	}
	members := contractRows(t, pairs[0], "items")
	seen := map[string]bool{}
	for _, row := range members {
		id, ok := row["id"].(string)
		if !ok || row["status"] != "disputed" {
			t.Fatalf("invalid conflict member %v", row)
		}
		seen[id] = true
	}
	if len(seen) != 2 || !seen[original.ID] || !seen[conflicting.ID] {
		t.Fatalf("conflict failed to preserve both facts: %v", seen)
	}
}

// Covers: AC-MEM-001-01, AC-MEM-002-02
func TestIntegrationMemoryReadersDistinguishUnavailableDatabase(t *testing.T) {
	m := newTestMemory(t)
	c := corememory.Candidate{OwnerAgent: "guide", Scope: "domain:archive", Content: "历史油画已登记"}
	item := contractSubmit(t, m, c, "accepted")
	for _, alias := range []string{"guide", "agent:guide"} {
		rows, err := m.AgentMemory(t.Context(), alias, 10)
		if err != nil || len(rows) != 1 || rows[0]["id"] != item.ID {
			t.Fatalf("legacy agent %s: %v %v", alias, rows, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.MemoryEntities(ctx, "", "", 10); err == nil {
		t.Error("entity read returned success on canceled query")
	}
	if _, err := m.MemoryPyramid(ctx, "ent-domain-archive", 0, ""); err == nil {
		t.Error("pyramid returned success on canceled query")
	}
	if _, err := m.AgentMemory(ctx, "guide", 10); err == nil {
		t.Error("agent memory returned success on canceled query")
	}
}
