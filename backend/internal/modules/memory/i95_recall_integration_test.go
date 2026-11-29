package memory

import (
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	corememory "simo/internal/core/memory"
)

func TestIntegrationI95RecallCapsR2FrontierAndPreservesCitedPathBetweenExistingSeeds(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_RECALL_R2", "1")
	t.Setenv("SIMO_RECALL_VECTOR", "0")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	seed := `{"entities":[{"id":"a","name":"Warehouse A","aliases":["RouteKey"]},{"id":"b","name":"Warehouse B","aliases":["RouteKey"]},
		{"id":"c","name":"Warehouse C"},{"id":"d","name":"Warehouse D"}],
		"relations":[{"id":"01-ab","from_entity":"a","to_entity":"b","rel_type":"related","source_item":"proof-ab","source_version":1,"confidence":0.9},
		{"id":"02-ba","from_entity":"b","to_entity":"a","rel_type":"related","source_item":"proof-ba","source_version":1,"confidence":0.9},
		{"id":"03-bc","from_entity":"b","to_entity":"c","rel_type":"related","source_item":"proof-ba","source_version":1,"confidence":0.8},
		{"id":"04-ca","from_entity":"c","to_entity":"a","rel_type":"related","source_item":"proof-ba","source_version":1,"confidence":0.8},
		{"id":"05-ad","from_entity":"a","to_entity":"d","rel_type":"related","source_item":"proof-ab","source_version":1,"confidence":0.3}],
		"memoryItems":[{"id":"proof-ab","content":"RouteKey exact reference"},{"id":"proof-ba","content":"Related source"}]}`
	i95MemoryRequest(t, server, http.MethodPost, "/api/debug/recall/seed", seed, 200)
	const endpoint = "/api/debug/recall"
	query := func(perLayer int) map[string]any {
		t.Helper()
		return i95MemoryRequest(t, server, http.MethodPost, endpoint, fmt.Sprintf(`{"query":"RouteKey","trace":"full","budget":{"maxHop":2,"maxPerLayer":%d}}`, perLayer), 200)
	}
	limited := query(1)
	paths := limited["paths"].([]any)
	if len(paths) != 1 || !reflect.DeepEqual(paths[0].(map[string]any)["entities"], []any{"b", "a"}) ||
		!reflect.DeepEqual(paths[0].(map[string]any)["cite"], []any{"[mem:proof-ba@1]"}) {
		t.Fatalf("R2 tie order or already-visited cited route was lost: %#v", limited)
	}
	tight := i95MemoryRequest(t, server, http.MethodPost, endpoint,
		`{"query":"RouteKey","trace":"full","budget":{"maxHop":2,"maxEdges":1,"maxPerLayer":10}}`, 200)
	tightPaths := tight["paths"].([]any)
	if len(tightPaths) != 1 || !reflect.DeepEqual(tightPaths[0].(map[string]any)["entities"], []any{"a", "b"}) ||
		!reflect.DeepEqual(tightPaths[0].(map[string]any)["cite"], []any{"[mem:proof-ab@1]"}) ||
		tight["budgetReport"].(map[string]any)["edgeVisits"] != float64(1) || !containsJSON(tight["warnings"].([]any), "edge_budget") {
		t.Fatalf("a second matching frontier seed consumed the first seed's maximum edge budget: %#v", tight)
	}
	fields := []string{"RouteKey"}
	for i := range 39 {
		fields = append(fields, fmt.Sprintf("contextfield%02d", i))
	}
	longQuery := i95MemoryRequest(t, server, http.MethodPost, endpoint, fmt.Sprintf(`{"query":%q}`, strings.Join(fields, " ")), 200)
	if evidence := longQuery["items"].([]any); len(evidence) != 1 || evidence[0].(map[string]any)["itemId"] != "proof-ab" {
		t.Fatalf("an expanded user query crowded out its leading exact evidence: %#v", longQuery)
	}
	memorySQL(t, m, `UPDATE recall_edges SET confidence='bad historic score' WHERE edge_id='05-ad' AND direction='forward'`)
	expanded := query(10)
	paths = expanded["paths"].([]any)
	if len(paths) != 3 || strings.Contains(mustJSON(paths), `"entities":["b","c","a"]`) || strings.Contains(mustJSON(paths), `"to":"d"`) {
		t.Fatalf("R2 repeated a visited cycle or accepted an unreadable edge: %#v", paths)
	}
	memorySQL(t, m, `ALTER TABLE recall_edges RENAME TO held_recall_edges`)
	degraded := query(10)
	if !containsJSON(degraded["warnings"].([]any), "graph_degraded") || len(degraded["paths"].([]any)) != 0 ||
		len(degraded["items"].([]any)) != 1 || degraded["items"].([]any)[0].(map[string]any)["itemId"] != "proof-ab" {
		t.Fatalf("one graph failure took down usable keyword evidence: %#v", degraded)
	}
	memorySQL(t, m, `ALTER TABLE held_recall_edges RENAME TO recall_edges`)
	if got := query(10); len(got["paths"].([]any)) != 3 || containsJSON(got["warnings"].([]any), "graph_degraded") {
		t.Fatalf("graph route did not recover after rebuilding the source: %#v", got)
	}
	memorySQL(t, m, `UPDATE recall_edges SET confidence=0.1 WHERE edge_id='05-ad' AND direction='forward'`)
	memorySQL(t, m, `UPDATE entities SET sensitivity='sensitive',owner_agent='agent:private' WHERE id='c'`)
	memorySQL(t, m, `UPDATE recall_edges SET source_version=999 WHERE edge_id='02-ba' AND direction='forward'`)
	qualified := query(10)
	if paths := qualified["paths"].([]any); len(paths) != 1 ||
		!reflect.DeepEqual(paths[0].(map[string]any)["entities"], []any{"a", "b"}) ||
		!reflect.DeepEqual(paths[0].(map[string]any)["cite"], []any{"[mem:proof-ab@1]"}) ||
		strings.Contains(mustJSON(qualified["entities"]), `"entityId":"c"`) {
		t.Fatalf("qualified graph emitted a private endpoint, weak edge, or unavailable source version: %#v", qualified)
	}
}

func TestIntegrationI95RecallGivesBoundedVectorTraceAndNeverRewritesLongStoredContent(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_RECALL_VECTOR", "1")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const marker = "receipt-calibration"
	for i := 1; i <= 22; i++ {
		candidate := corememory.Candidate{Scope: fmt.Sprintf("domain:scope-%02d", i), Content: marker, OwnerAgent: "agent:vector-owner", Sensitivity: "sensitive"}
		contractSubmit(t, m, candidate, "accepted")
	}
	long := marker + " " + strings.Repeat("账", 850)
	large := contractSubmit(t, m, corememory.Candidate{Content: long}, "accepted")
	contractSubmit(t, m, corememory.Candidate{Content: "unrelated appendix"}, "accepted")
	i95MemoryRequest(t, server, http.MethodPost, "/api/debug/recall/rebuild", `{}`, 200)
	got := i95MemoryRequest(t, server, http.MethodGet, "/api/debug/recall?q="+url.QueryEscape(marker)+"&agentId=agent:vector-owner&trace=full", "", 200)
	trace := got["trace"].(map[string]any)
	var exhaustive []any
	for _, path := range trace["paths"].([]any) {
		entry := path.(map[string]any)
		if entry["name"] == "vector" {
			exhaustive = entry["candidates"].([]any)
			break
		}
	}
	if len(exhaustive) != 20 {
		t.Fatalf("vector trace exceeded its candidate cap or lost ranking: %#v", trace)
	}
	var previous string
	var previousScore float64
	for _, candidate := range exhaustive {
		item := candidate.(map[string]any)
		id := item["itemId"].(string)
		score := item["score"].(float64)
		if id == "" || previous != "" && (score > previousScore || score == previousScore && id < previous) {
			t.Fatalf("same-score vector IDs have unstable ordering: %#v", exhaustive)
		}
		previous, previousScore = id, score
	}
	contextual := "/api/memory/recall?q=" + url.QueryEscape(marker) + "&sessionId=visible&trace=full"
	scoped := i95MemoryRequest(t, server, http.MethodGet, contextual, "", 200)
	items := scoped["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["itemId"] != large.ID {
		t.Fatalf("scoped recall leaked unrelated domain vectors: %#v", scoped)
	}
	text := items[0].(map[string]any)["content"].(string)
	if utf8.RuneCountInString(text) != 799 || !strings.HasSuffix(text, "…") ||
		memoryScalar[string](t, m, `SELECT content FROM memories WHERE id=?`, large.ID) != long {
		t.Fatalf("long recall truncated storage instead of just the response: %d chars", utf8.RuneCountInString(text))
	}
}

func TestIntegrationI95RecallSeparatesPrivateEntitiesAuditFailureAndUnreadableProjection(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_RECALL_VECTOR", "0")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const marker = "Receiptagent"
	seed := `{"entities":[{"id":"public-a","name":"Receiptagent","aliases":[" ","inbound clerk"]},{"id":"public-b","name":"Receiptagent"},
		{"id":"private-entity","name":"Receiptagent","aliases":["inbound clerk"]},{"id":"malformed-rank","name":"Receiptagent"}],
		"memoryItems":[{"id":"a-v3-only","content":"Receiptagent v3 historical fixture","entityRefs":["public-a"]}]}`
	i95MemoryRequest(t, server, http.MethodPost, "/api/debug/recall/seed", seed, 200)
	memorySQL(t, m, `UPDATE entities SET sensitivity='sensitive',owner_agent='agent:other' WHERE id='private-entity'`)
	memorySQL(t, m, `UPDATE recall_aliases SET weight='invalid saved rank' WHERE entity_id='malformed-rank'`)
	item := contractSubmit(t, m, corememory.Candidate{Content: marker + " storage v1", Scope: "global", EntityRefs: []string{"public-b", "private-entity"}}, "accepted")
	endpoint := "/api/debug/recall"
	full := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"query":"Receiptagent","trace":"full","budget":{"maxEntities":1}}`, 200)
	if rows := full["entities"].([]any); len(rows) != 1 || strings.Contains(mustJSON(full), "private-entity") {
		t.Fatalf("scope filter or entity cap did not hold in the trace: %#v", full)
	}
	for _, hit := range full["items"].([]any) {
		if refs := mustJSON(hit.(map[string]any)["entityRefs"]); strings.Contains(refs, "private-entity") {
			t.Fatalf("private entity leaked through an otherwise visible memory binding: %#v", hit)
		}
	}
	// Only the read port specific to a conversation writes the recall audit. A write
	// failure must not suppress the published user evidence.
	memorySQL(t, m, `CREATE TRIGGER reject_audit BEFORE INSERT ON events WHEN NEW.type='memory.recall' BEGIN SELECT RAISE(ABORT,'fixture log unavailable'); END`)
	legacy, err := m.Search(t.Context(), corememory.SearchRequest{Query: marker, SessionID: "main", Limit: 1})
	if err != nil || len(legacy.Items) != 1 || legacy.Items[0].ID != item.ID || memoryScalar[int](t, m, `SELECT count(*) FROM events WHERE type='memory.recall'`) != 0 {
		t.Fatalf("recall audit fault either suppressed real evidence or leaked a log: %+v, %v", legacy, err)
	}
	memorySQL(t, m, `DROP TRIGGER reject_audit`)
	// A partially migrated V3-only row is valid public evidence, but the compatibility
	// chat projection safely skips that row and still finds the mirrored item.
	memorySQL(t, m, `UPDATE memories SET legacy_scope='global' WHERE id='a-v3-only'`)
	byAlias := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"query":"查询 inbound clerk 所负责的签收记录"}`, 200)
	aliases := byAlias["entities"].([]any)
	if len(aliases) != 1 || aliases[0].(map[string]any)["entityId"] != "public-a" ||
		aliases[0].(map[string]any)["why"] != "alias_or_name" ||
		!strings.Contains(mustJSON(byAlias["items"]), "a-v3-only") || strings.Contains(mustJSON(byAlias), "private-entity") {
		t.Fatalf("partial alias did not return just the visible entity and its source: %#v", byAlias)
	}
	legacy, err = m.Search(t.Context(), corememory.SearchRequest{Query: marker, SessionID: "main", Limit: 1})
	if err != nil || len(legacy.Items) != 1 || legacy.Items[0].ID != item.ID {
		t.Fatalf("compatibility read failed after seeing V3-only evidence: %+v, %v", legacy, err)
	}
	memorySQL(t, m, `ALTER TABLE entities RENAME COLUMN sensitivity TO held_visibility`)
	for _, route := range []struct{ verb, path, body string }{
		{http.MethodPost, endpoint, `{"query":"Receiptagent"}`},
		{http.MethodGet, "/api/memory/recall?q=Receiptagent", ""},
	} {
		blocked := i95MemoryRequest(t, server, route.verb, route.path, route.body, 500)
		if blocked["ok"] != false || blocked["entities"] != nil || blocked["items"] != nil {
			t.Fatalf("unavailable visibility projection published protected memory: %#v", blocked)
		}
	}
	memorySQL(t, m, `ALTER TABLE entities RENAME COLUMN held_visibility TO sensitivity`)
	memorySQL(t, m, `INSERT INTO entities(id,kind,name,canonical_name,status,created_at,updated_at)
		VALUES(NULL,'concept','unidentified historical entity','unidentified historical entity','archived',1,1)`)
	if blocked := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"query":"Receiptagent"}`, 500); blocked["ok"] != false || blocked["items"] != nil {
		t.Fatalf("an unidentified visibility row was treated as fully authorized: %#v", blocked)
	}
	memorySQL(t, m, `DELETE FROM entities WHERE id IS NULL`)
	memorySQL(t, m, `ALTER TABLE memories RENAME COLUMN importance TO held_importance`)
	failed := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"query":"Receiptagent"}`, 500)
	if failed["ok"] != false || failed["items"] != nil {
		t.Fatalf("incomplete final projection returned partial recall: %#v", failed)
	}
	memorySQL(t, m, `ALTER TABLE memories RENAME COLUMN held_importance TO importance`)
	if recovered := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"query":"Receiptagent"}`, 200); len(recovered["items"].([]any)) < 2 {
		t.Fatalf("recovering the projection lost valid evidence: %#v", recovered)
	}
}

func TestIntegrationI95VectorRecallFindsAPublicEntityWithATypoAndHidesPrivateAliases(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_RECALL_VECTOR", "1")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const seed = `{"entities":[{"id":"terminal","name":"Transshipment Terminal"},
		{"id":"private-terminal","name":"Transshipment Terminal","aliases":["Berth 4"]}]}`
	i95MemoryRequest(t, server, http.MethodPost, "/api/debug/recall/seed", seed, 200)
	memorySQL(t, m, `UPDATE entities SET sensitivity='sensitive',owner_agent='agent:third-party' WHERE id='private-terminal'`)
	const query = "transshippment termnal"
	endpoint := "/api/debug/recall?q=" + url.QueryEscape(query)
	got := i95MemoryRequest(t, server, http.MethodGet, endpoint, "", 200)
	entities := got["entities"].([]any)
	if len(entities) != 1 || entities[0].(map[string]any)["entityId"] != "terminal" ||
		entities[0].(map[string]any)["why"] != "vector" || entities[0].(map[string]any)["name"] != "Transshipment Terminal" ||
		!containsJSON(got["warnings"].([]any), "vector_used") || strings.Contains(mustJSON(got), "private-terminal") {
		t.Fatalf("fuzzy recall returned wrong provenance, private metadata, or no entity: %#v", got)
	}
	t.Setenv("SIMO_RECALL_VECTOR", "0")
	if exactOnly := i95MemoryRequest(t, server, http.MethodGet, endpoint, "", 200); len(exactOnly["entities"].([]any)) != 0 {
		t.Fatalf("typo unexpectedly matched the exact index: %#v", exactOnly)
	}
	bad := i95MemoryRequest(t, server, http.MethodPost, "/api/debug/recall", `{"query":"`+strings.Repeat("码", 2001)+`"}`, 400)
	if bad["error"] != "query 超过 2000 字符" || bad["items"] != nil {
		t.Fatalf("oversized multilingual query did not return validation failure: %#v", bad)
	}
}

func TestIntegrationI95VectorVisibilityFailureKeepsOnlyAuthorizedLexicalEvidence(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_RECALL_VECTOR", "1")
	t.Setenv("SIMO_RECALL_R2", "0")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const seed = `{"memoryItems":[{"id":"literal-citation","content":"calibratnn checked source"},
		{"id":"vector-guess","content":"calibration historical record"}]}`
	i95MemoryRequest(t, server, http.MethodPost, "/api/debug/recall/seed", seed, 200)
	const body = `{"query":"calibratnn","trace":"full"}`
	const endpoint = "/api/debug/recall"
	before := i95MemoryRequest(t, server, http.MethodPost, endpoint, body, 200)
	if len(before["items"].([]any)) != 2 || !containsJSON(before["warnings"].([]any), "vector_used") ||
		!strings.Contains(mustJSON(before["items"]), "vector-guess") {
		t.Fatalf("healthy fuzzy and literal sources did not both match: %#v", before)
	}
	memorySQL(t, m, `ALTER TABLE memories RENAME COLUMN sensitivity TO retained_sensitivity;
		ALTER TABLE memories ADD COLUMN sensitivity TEXT GENERATED ALWAYS AS (
			CASE WHEN id='vector-guess' THEN json_extract('unreadable privacy label','$.sensitivity') ELSE retained_sensitivity END
		) VIRTUAL`)
	degraded := i95MemoryRequest(t, server, http.MethodPost, endpoint, body, 200)
	items := degraded["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["itemId"] != "literal-citation" ||
		!containsJSON(degraded["warnings"].([]any), "vector_unavailable") || strings.Contains(mustJSON(degraded), "vector-guess") {
		t.Fatalf("vector authorization failure leaked a citation or suppressed independently authorized evidence: %#v", degraded)
	}
	memorySQL(t, m, `ALTER TABLE memories DROP COLUMN sensitivity; ALTER TABLE memories RENAME COLUMN retained_sensitivity TO sensitivity`)
	if restored := i95MemoryRequest(t, server, http.MethodPost, endpoint, body, 200); !reflect.DeepEqual(restored["items"], before["items"]) {
		t.Fatalf("recovered visibility changed source records or rankings: %#v", restored)
	}
	memorySQL(t, m, `INSERT INTO memories(id,type,content,source,authority,confidence,status,created_at,updated_at)
		VALUES(NULL,'semantic','z unreadable archive reference','conversation','inferred',0.5,'active',1,1)`)
	short := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"query":"z"}`, 200)
	if len(short["items"].([]any)) != 0 || len(short["paths"].([]any)) != 0 ||
		!containsJSON(short["warnings"].([]any), "fts_unavailable") {
		t.Fatalf("an unidentified lexical hit became a usable pointer or a silent empty search: %#v", short)
	}
	memorySQL(t, m, `DELETE FROM memories WHERE id IS NULL`)
	if empty := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"query":"z"}`, 200); len(empty["items"].([]any)) != 0 ||
		containsJSON(empty["warnings"].([]any), "fts_unavailable") {
		t.Fatalf("removing the malformed source did not restore the ordinary empty search: %#v", empty)
	}
}

func TestIntegrationI95RecallDisambiguatesOnlyWhenEnabledAndNeverInventsSource(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_RECALL_R2", "1")
	t.Setenv("SIMO_RECALL_VECTOR", "0")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	i95MemoryRequest(t, server, http.MethodPost, "/api/debug/recall/seed",
		`{"entities":[{"id":"harbor-north","name":"Northern Terminal","aliases":["dispatch hub"]},
		{"id":"harbor-south","name":"Southern Terminal","aliases":["dispatch hub"]}]}`, 200)
	const endpoint = "/api/debug/recall"
	const req = `{"query":"dispatch hub","trace":"full","budget":{"maxHop":2}}`
	asked := i95MemoryRequest(t, server, http.MethodPost, endpoint, req, 200)
	ask, _ := asked["ask"].(map[string]any)
	trace := asked["trace"].(map[string]any)
	steps, _ := trace["steps"].([]any)
	if len(asked["items"].([]any)) != 0 || len(asked["entities"].([]any)) != 2 ||
		ask["kind"] != "ambiguous" || ask["once"] != true || len(steps) != 3 ||
		steps[2].(map[string]any)["op"] != "lower_threshold" || !containsJSON(asked["warnings"].([]any), "no_hit") {
		t.Fatalf("entity-only match invented evidence or omitted one bounded clarification: %#v", asked)
	}
	optedOut := i95MemoryRequest(t, server, http.MethodPost, endpoint,
		`{"query":"dispatch hub","trace":"full","allowAgentic":false}`, 200)
	if optedOut["ask"] != nil || len(optedOut["items"].([]any)) != 0 || len(optedOut["entities"].([]any)) != 2 {
		t.Fatalf("agentic opt-out changed evidence or sent an unwanted question: %#v", optedOut)
	}
	t.Setenv("SIMO_RECALL_R2", "0")
	r1 := i95MemoryRequest(t, server, http.MethodPost, endpoint, req, 200)
	r1Trace := r1["trace"].(map[string]any)
	plan := r1Trace["queryPlan"].(map[string]any)
	cost := r1["budgetReport"].(map[string]any)["returned"].(map[string]any)
	if r1["ask"] != nil || len(r1["items"].([]any)) != 0 ||
		plan["hopLimit"] != float64(1) || cost["steps"] != float64(0) || !containsJSON(r1["warnings"].([]any), "hop_capped") ||
		r1Trace["steps"] != nil {
		t.Fatalf("R1 switch left R2 paths or follow-up prompts enabled: %#v", r1)
	}
	t.Setenv("SIMO_RECALL_R2", "1")
	empty := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"query":"未出现的编号","trace":"full"}`, 200)
	if empty["ask"].(map[string]any)["kind"] != "missing_entity_or_relation" || len(empty["entities"].([]any)) != 0 ||
		!containsJSON(empty["warnings"].([]any), "no_semantic_path") {
		t.Fatalf("valid empty search returned an invented entity or lost an explainable no-hit: %#v", empty)
	}
}

func TestIntegrationI95ContextBudgetTrimsResponseWithoutChangingCitedStorage(t *testing.T) {
	t.Setenv("SIMO_RECALL_VECTOR", "0")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const query = "batch-slip"
	const session = "context"
	const scope = "domain:session-" + session
	const full = query + " 仅接受签章后的纸质清单和页码索引"
	high := contractSubmit(t, m, corememory.Candidate{Scope: scope, Content: full, Importance: 10}, "accepted")
	low := contractSubmit(t, m, corememory.Candidate{Scope: scope, Content: query, Importance: 1}, "accepted")
	empty, err := m.Search(t.Context(), corememory.SearchRequest{SessionID: session, Query: "　"})
	if err != nil || len(empty.Items) != 0 || empty.Query != "" || memoryScalar[int](t, m, `SELECT count(*) FROM events WHERE type='memory.recall'`) != 0 {
		t.Fatalf("text-free conversation created an unnecessary recall or audit: %+v / %v", empty, err)
	}
	const maxChars = 22
	req := corememory.SearchRequest{SessionID: session, Limit: 2, MaxChars: maxChars, Query: "签章后"}
	trimmed, err := m.Search(t.Context(), req)
	if err != nil || len(trimmed.Items) != 1 || trimmed.Items[0].ID != high.ID ||
		trimmed.Items[0].Content != string([]rune(full)[:maxChars]) ||
		!reflect.DeepEqual(trimmed.Items[0].Cite, []string{"[mem:" + high.ID + "@1]"}) {
		t.Fatalf("contextual budget detached its citation or returned more text than requested: %+v / %v", trimmed, err)
	}
	req.Query, req.MaxChars = query, 100
	complete, err := m.Search(t.Context(), req)
	contents := map[string]string{}
	for _, item := range complete.Items {
		contents[item.ID] = item.Content
	}
	if err != nil || len(complete.Items) != 2 || contents[low.ID] != query || contents[high.ID] != full {
		t.Fatalf("independent request could not recover the full cited set: %+v / %v", complete, err)
	}
	req.Limit = 1
	limited, err := m.Search(t.Context(), req)
	if err != nil || len(limited.Items) != 1 || limited.Items[0].ID != complete.Items[0].ID {
		t.Fatalf("item count budget lost the first ranked result: %+v / %v", limited, err)
	}
	memorySQL(t, m, `UPDATE memory_items SET version='unreadable historical version' WHERE id=?`, complete.Items[0].ID)
	if rejected, err := m.Search(t.Context(), req); err == nil || len(rejected.Items) != 0 {
		t.Fatalf("legacy row failure returned an apparently complete context: %+v / %v", rejected, err)
	}
	memorySQL(t, m, `UPDATE memory_items SET version=1 WHERE id=?`, complete.Items[0].ID)
	detail := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items/"+high.ID, "", 200)
	if detail["item"].(map[string]any)["content"] != full {
		t.Fatalf("context budget permanently clipped the authoritative item: %#v", detail)
	}
}

func TestIntegrationI95ContextualKeywordLimitIsAppliedAfterScopeAndDisputeFiltering(t *testing.T) {
	t.Setenv("SIMO_RECALL_VECTOR", "0")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const query = "货架交付回执"
	const scope = "domain:session-warehouse"
	active := corememory.Candidate{Scope: scope, FactKey: "warehouse|receipt", EntityRefs: []string{"ent-warehouse-receipt"},
		Content: query + "保存在原始清单", Importance: 1}
	visible := contractSubmit(t, m, active, "accepted")
	active.Content = query + "保存在备用档案"
	alternative := contractSubmit(t, m, active, "disputed")
	// Restored V3 rows may have no mirror. Their documents still compete in the
	// index, and an unscoped limit would consume the window before the user's item.
	memorySQL(t, m, `WITH RECURSIVE archived(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM archived WHERE n<70)
		INSERT INTO memories(id,type,sub_type,owner_agent,assertion,content,source,authority,confidence,status,importance,legacy_scope,created_at,updated_at)
		SELECT printf('restored-%02d',n),'semantic','fact','agent:simo','fact',?,'conversation','inferred',0.8,'active',10,
			'domain:session-neighbor',n,n FROM archived`, query)
	memorySQL(t, m, `INSERT INTO memory_fts_v3(memory_id,content) SELECT id,content FROM memories WHERE legacy_scope='domain:session-neighbor'`)
	if n := memoryScalar[int](t, m, `SELECT count(*) FROM memory_fts_v3 JOIN memories ON id=memory_id WHERE legacy_scope='domain:session-neighbor'`); n != 70 {
		t.Fatalf("fixture did not exceed the raw keyword candidate window: %d", n)
	}
	req := corememory.SearchRequest{Query: query, SessionID: "warehouse", Limit: 8}
	cited, err := m.Search(t.Context(), req)
	if err != nil || len(cited.Items) != 1 || cited.Items[0].ID != visible.ID ||
		!reflect.DeepEqual(cited.Items[0].Cite, []string{"[mem:" + visible.ID + "@1]"}) {
		t.Fatalf("out-of-scope or disputed records displaced the in-scope citation: %+v / %v", cited, err)
	}
	related := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items?scope="+url.QueryEscape(scope)+"&type=semantic&includeDisputed=1", "", 200)
	if related["total"] != float64(2) || !strings.Contains(mustJSON(related["items"]), alternative.ID) ||
		strings.Contains(mustJSON(related["items"]), "restored-") {
		t.Fatalf("authorized detailed reader either lost the dispute or exposed the adjacent workspace: %#v", related)
	}
}
