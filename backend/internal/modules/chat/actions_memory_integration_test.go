package chat

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	corememory "simo/internal/core/memory"
	"simo/internal/core/module"
	"simo/internal/core/store"
	"simo/internal/modules/memory"
	"simo/internal/modules/sessions"
	"simo/internal/modules/tasks"
	"simo/internal/platform/httpserver"
	"simo/internal/platform/sqlite"
	"simo/internal/platform/workspace"
)

func memoryActionsSite(t *testing.T) (*store.Store, *Module, *http.ServeMux) {
	t.Helper()
	ctx := t.Context()
	home := t.TempDir()
	db, err := sqlite.Open(filepath.Join(home, "simo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	sandbox, err := workspace.New(home, filepath.Join(home, "workspace"), filepath.Join(home, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(db)
	events := eventlog.New(st)
	taskModule := tasks.New(st, events, slog.Default(), sandbox)
	sessionModule := sessions.New(st, slog.Default(), sessions.Options{Workspace: sandbox, Tasks: taskModule})
	memoryModule := memory.New(st, events, slog.Default())
	chatModule := New(st, events, nil, taskModule, nil, sandbox, nil, Options{Sessions: sessionModule, Memory: memoryModule})
	if err := db.Migrate(ctx, "core/eventlog", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	modules := []module.Module{sessionModule, taskModule, memoryModule, chatModule}
	for _, mod := range modules {
		if err := db.Migrate(ctx, mod.ID(), mod.Migrations()); err != nil {
			t.Fatalf("migrate %s: %v", mod.ID(), err)
		}
	}
	mux := http.NewServeMux()
	for _, mod := range modules {
		mod.Register(mux)
	}
	return st, chatModule, mux
}

func TestIntegrationI95MemorySearchActionKeepsToolReadsInsideCurrentSession(t *testing.T) {
	_, chatModule, mux := memoryActionsSite(t)
	ctx := t.Context()
	red := i95ChatSession(t, mux, "main", "Red memory scope")
	blue := i95ChatSession(t, mux, "main", "Blue memory scope")
	fiveHTTP(t, mux, http.MethodPut, "/api/sessions/"+red+"/owner", map[string]any{"agentId": "reviewer"}, http.StatusOK)
	fiveHTTP(t, mux, http.MethodPut, "/api/sessions/"+blue+"/owner", map[string]any{"agentId": "builder"}, http.StatusOK)

	redItem, err := chatModule.memory.Submit(ctx, corememory.Candidate{
		Kind: "fact", Scope: "domain:session-" + red, OwnerAgent: "reviewer", Content: "cobalt-red-needle confidential red delivery code",
	})
	if err != nil {
		t.Fatal(err)
	}
	blueItem, err := chatModule.memory.Submit(ctx, corememory.Candidate{
		Kind: "fact", Scope: "domain:session-" + blue, OwnerAgent: "builder", Content: "cobalt-blue-needle confidential blue delivery code",
	})
	if err != nil {
		t.Fatal(err)
	}
	globalItem, err := chatModule.memory.Submit(ctx, corememory.Candidate{Kind: "fact", Scope: "global", Content: "cobalt-shared-needle public delivery code"})
	if err != nil {
		t.Fatal(err)
	}

	search := func(sessionID, query, requestedScope string) []corememory.Item {
		t.Helper()
		value, err := chatModule.executeAction(ctx, sessionID, "memory.search", map[string]any{
			"q": query, "scope": requestedScope, "limit": 8,
		})
		if err != nil {
			t.Fatalf("memory.search for %s: %v", sessionID, err)
		}
		return value.(corememory.SearchResult).Items
	}
	contains := func(items []corememory.Item, id string) bool {
		for _, item := range items {
			if item.ID == id {
				return true
			}
		}
		return false
	}
	redResult := search(red, "cobalt-red-needle", "domain:session-"+blue)
	if !contains(redResult, redItem.Item.ID) || contains(redResult, blueItem.Item.ID) {
		t.Fatalf("red session search did not stay inside its own session despite a foreign scope argument: %+v", redResult)
	}
	blueResult := search(blue, "cobalt-blue-needle", "domain:session-"+red)
	if !contains(blueResult, blueItem.Item.ID) || contains(blueResult, redItem.Item.ID) {
		t.Fatalf("blue session search did not stay inside its own session despite a foreign scope argument: %+v", blueResult)
	}
	sharedRed := search(red, "cobalt-shared-needle", "domain:session-"+blue)
	sharedBlue := search(blue, "cobalt-shared-needle", "domain:session-"+red)
	if !contains(sharedRed, globalItem.Item.ID) || !contains(sharedBlue, globalItem.Item.ID) {
		t.Fatalf("session scoping incorrectly hid the globally visible item: red=%+v blue=%+v", sharedRed, sharedBlue)
	}

	// The loopback operator keeps the existing browser search contract: an
	// explicit range may read another session's stored item.
	operator := fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.search", map[string]any{
		"q": "cobalt-blue-needle", "scope": "domain:session-" + blue, "limit": 8,
	}, http.StatusOK)
	operatorData := operator["data"].(map[string]any)
	operatorItems := operatorData["items"].([]any)
	if len(operatorItems) == 0 || sol30Object(t, operatorItems[0])["id"] != blueItem.Item.ID {
		t.Fatalf("local operator search lost explicit scope access: %v", operatorData)
	}
}

func TestIntegrationI95MemoryGetReadsPastListWindowAndFiltersRelatedRows(t *testing.T) {
	st, chatModule, mux := memoryActionsSite(t)
	ctx := t.Context()
	current := i95ChatSession(t, mux, "main", "Memory detail current")
	sibling := i95ChatSession(t, mux, "main", "Memory detail sibling")
	fiveHTTP(t, mux, http.MethodPut, "/api/sessions/"+current+"/owner", map[string]any{"agentId": "reviewer"}, http.StatusOK)
	// Put the requested ID at the oldest end of a 501-row result set. A list
	// based implementation capped at 500 must miss it; primary-key detail must
	// still return it.
	i95ChatExec(t, chatModule, `INSERT INTO memories(id,type,owner_agent,assertion,content,canonical_refs_json,raw_refs_json,source,authority,confidence,status,legacy_scope,created_at,updated_at)
		SELECT 'bulk-'||x,'semantic','agent:reviewer','fact','bulk record '||x,'[]','[]','user','user_confirmed',1,'active','global',x,x FROM (WITH RECURSIVE seq(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM seq WHERE x<500) SELECT x FROM seq)`)
	i95ChatExec(t, chatModule, `INSERT INTO memories(id,type,owner_agent,assertion,content,canonical_refs_json,raw_refs_json,source,authority,confidence,status,legacy_scope,created_at,updated_at)
		VALUES('memory-get-target','semantic','agent:reviewer','fact','keyed target','["canonical-current","canonical-sibling"]','[]','user','user_confirmed',1,'active','global',1,1),
		('private-sibling','semantic','agent:reviewer','fact','sibling private','[]','[]','user','user_confirmed',1,'active','domain:session-`+sibling+`',1,1)`)
	i95ChatExec(t, chatModule, `INSERT INTO memory_item_history(item_id,kind,scope,content,source,authority,confidence,status,version,created_at,updated_at)
		VALUES('memory-get-target','semantic','global','previous value','user','user_confirmed',1,'active',1,1,1)`)
	i95ChatExec(t, chatModule, `INSERT INTO attribution(memory_id,attributed_to,stance,confidence,source,created_at)
		VALUES('memory-get-target','reviewer','supports',0.9,'user',1)`)
	i95ChatExec(t, chatModule, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at) VALUES
		('raw-current','`+current+`','user','current source','complete',1),('raw-sibling','`+sibling+`','user','sibling source','complete',1)`)
	i95ChatExec(t, chatModule, `INSERT INTO canonical_units(id,canonical_key,canonical_text,raw_refs_json,created_at) VALUES
		('canonical-current','current','Current','["raw-current"]',1),('canonical-sibling','sibling','Sibling','["raw-sibling"]',1)`)
	i95ChatExec(t, chatModule, `UPDATE memories SET conflict_with_json='["private-sibling"]' WHERE id='memory-get-target'`)
	i95ChatExec(t, chatModule, `INSERT INTO conflicts(id,type,memory_a,memory_b,status,reason,created_at,updated_at) VALUES
		('visible-conflict','semantic','memory-get-target','bulk-1','open','visible',1,1),
		('hidden-conflict','semantic','memory-get-target','private-sibling','open','hidden',2,2)`)

	operator := fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.get", map[string]any{"id": "memory-get-target"}, http.StatusOK)
	operatorDetail := sol30Object(t, operator["data"])
	if operatorDetail["id"] != "memory-get-target" || operatorDetail["scope"] != "global" ||
		len(i95ChatItems(t, operatorDetail["history"], 1)) != 1 || len(i95ChatItems(t, operatorDetail["conflicts"], 2)) != 2 {
		t.Fatalf("operator detail lost legacy projection: %#v", operatorDetail)
	}
	nativeDetail := fiveHTTP(t, mux, http.MethodGet, "/api/memory/items/memory-get-target", nil, http.StatusOK)
	for _, key := range []string{"item", "history", "canonicalRefs", "attribution", "conflicts"} {
		if !reflect.DeepEqual(operatorDetail[key], nativeDetail[key]) {
			t.Fatalf("memory.get diverged from primary detail route at %s: action=%#v route=%#v", key, operatorDetail[key], nativeDetail[key])
		}
	}
	tool, err := chatModule.executeAction(ctx, current, "memory.get", map[string]any{"id": "memory-get-target"})
	if err != nil {
		t.Fatal(err)
	}
	toolDetail := tool.(map[string]any)
	item := toolDetail["item"].(map[string]any)
	if toolDetail["id"] != "memory-get-target" || toolDetail["scope"] != "global" ||
		!reflect.DeepEqual(item["canonicalRefs"], []string{"canonical-current"}) ||
		!reflect.DeepEqual(item["conflictsWith"], []string{}) || len(toolDetail["conflicts"].([]map[string]any)) != 1 ||
		toolDetail["conflicts"].([]map[string]any)[0]["id"] != "visible-conflict" {
		t.Fatalf("tool detail exposed or lost related rows: %#v", toolDetail)
	}
	if _, err := chatModule.executeAction(ctx, current, "memory.get", map[string]any{"id": "private-sibling"}); err == nil {
		t.Fatal("current session read sibling-only memory")
	}
	missing := fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.get", map[string]any{"id": "missing-memory"}, http.StatusNotFound)
	if stringArg(sol30Object(t, missing["error"]), "code") != "NOT_FOUND" {
		t.Fatalf("missing memory error = %v", missing)
	}
	var count int
	if err := st.QueryRow(ctx, `SELECT count(*) FROM memories WHERE id LIKE 'bulk-%'`).Scan(&count); err != nil || count != 500 {
		t.Fatalf("seeded only %d rows: %v", count, err)
	}
}

func TestIntegrationI95LegacyMemoryReadsHonorSessionVisibility(t *testing.T) {
	_, chatModule, mux := memoryActionsSite(t)
	ctx := t.Context()
	current := i95ChatSession(t, mux, "main", "Legacy memory current")
	sibling := i95ChatSession(t, mux, "main", "Legacy memory sibling")
	fiveHTTP(t, mux, http.MethodPut, "/api/sessions/"+current+"/owner", map[string]any{"agentId": "reviewer"}, http.StatusOK)
	fiveHTTP(t, mux, http.MethodPut, "/api/sessions/"+sibling+"/owner", map[string]any{"agentId": "builder"}, http.StatusOK)
	global, err := chatModule.memory.Submit(ctx, corememory.Candidate{Kind: corememory.KindFact, Scope: "global", OwnerAgent: "reviewer", Key: "legacy-public", Content: "shared reference"})
	if err != nil {
		t.Fatal(err)
	}
	private, err := chatModule.memory.Submit(ctx, corememory.Candidate{Kind: corememory.KindFact, Scope: "domain:session-" + sibling, OwnerAgent: "builder", Key: "legacy-private", Content: "sibling only reference"})
	if err != nil {
		t.Fatal(err)
	}
	for _, entity := range []struct{ id, kind, owner, sensitivity string }{
		{"legacy-root", "project", "agent:reviewer", "normal"},
		{"legacy-shared", "project", "", "normal"},
		{"legacy-private", "project", "agent:builder", "normal"},
		{"legacy-sensitive-owner", "project", "agent:reviewer", "sensitive"},
		{"legacy-agent-current", "agent", "agent:reviewer", "normal"},
		{"legacy-agent-shared", "agent", "", "normal"},
		{"legacy-agent-sibling", "agent", "agent:builder", "normal"},
		{"legacy-agent-sensitive", "agent", "agent:reviewer", "sensitive"},
	} {
		i95ChatExec(t, chatModule, `INSERT INTO entities(id,kind,name,canonical_name,owner_agent,sensitivity,status,created_at,updated_at)
			VALUES(?, ?, ?, ?, ?, ?, 'active', 1, 1)`, entity.id, entity.kind, entity.id, entity.id, entity.owner, entity.sensitivity)
	}
	i95ChatExec(t, chatModule, `INSERT INTO memory_entities(memory_id,entity_id,role) VALUES(?, 'legacy-root', 'subject'),(?, 'legacy-shared', 'subject'),(?, 'legacy-private', 'subject'),(?, 'legacy-agent-shared', 'subject')`, global.Item.ID, global.Item.ID, private.Item.ID, global.Item.ID)
	i95ChatExec(t, chatModule, `INSERT INTO entity_relations(id,from_entity,to_entity,rel_type,source,confidence,valid_from,created_at)
		VALUES('edge-private','legacy-root','legacy-private','related','test',0.9,1,1),('edge-shared','legacy-root','legacy-shared','related','test',0.9,1,1),('edge-sensitive','legacy-root','legacy-sensitive-owner','related','test',0.9,1,1)`)
	i95ChatExec(t, chatModule, `INSERT INTO pyramid_nodes(id,entity_id,level,view,text,coverage,status,created_at)
		VALUES('pyramid-private','legacy-private',0,'what_happened','private material',1,'active',1),('pyramid-root','legacy-root',0,'what_happened','shared summary',1,'active',1)`)
	_, err = chatModule.memory.Submit(ctx, corememory.Candidate{Kind: corememory.KindFact, Scope: "domain:session-" + current, OwnerAgent: "reviewer", Key: "current-conflict", Content: "current approved value"})
	if err != nil {
		t.Fatal(err)
	}
	conflicted, err := chatModule.memory.Submit(ctx, corememory.Candidate{Kind: corememory.KindFact, Scope: "domain:session-" + current, OwnerAgent: "reviewer", Key: "current-conflict", Content: "current alternative value"})
	if err != nil || conflicted.Outcome != "disputed" {
		t.Fatalf("expected current-session conflict, got %+v (%v)", conflicted, err)
	}
	_, err = chatModule.memory.Submit(ctx, corememory.Candidate{Kind: corememory.KindFact, Scope: "domain:session-" + sibling, OwnerAgent: "builder", Key: "sibling-conflict", Content: "sibling approved value"})
	if err != nil {
		t.Fatal(err)
	}
	siblingConflict, err := chatModule.memory.Submit(ctx, corememory.Candidate{Kind: corememory.KindFact, Scope: "domain:session-" + sibling, OwnerAgent: "builder", Key: "sibling-conflict", Content: "sibling alternative value"})
	if err != nil || siblingConflict.Outcome != "disputed" {
		t.Fatalf("expected sibling conflict fixture, got %+v (%v)", siblingConflict, err)
	}

	entities, err := chatModule.executeAction(ctx, current, "memory.entities", map[string]any{"kind": "project", "limit": 20})
	if err != nil {
		t.Fatal(err)
	}
	entityRows := entities.([]map[string]any)
	entityIDs := map[string]bool{}
	for _, row := range entityRows {
		entityIDs[stringArg(row, "id")] = true
	}
	if !entityIDs["legacy-root"] || !entityIDs["legacy-shared"] || entityIDs["legacy-private"] || entityIDs["legacy-sensitive-owner"] {
		t.Fatalf("entity projection did not enforce current visibility: %#v", entityRows)
	}
	agentPayload := fiveCall(t, chatModule, current, "actions_invoke", map[string]any{
		"name": "memory.agents", "args": map[string]any{"q": "legacy-agent", "limit": 20},
	})
	var agentRows []map[string]any
	if err := json.Unmarshal([]byte(agentPayload), &agentRows); err != nil {
		t.Fatalf("decode model memory.agents tool result %q: %v", agentPayload, err)
	}
	agentIDs := map[string]bool{}
	for _, row := range agentRows {
		agentIDs[stringArg(row, "id")] = true
	}
	if !agentIDs["legacy-agent-current"] || !agentIDs["legacy-agent-shared"] || agentIDs["legacy-agent-sibling"] || agentIDs["legacy-agent-sensitive"] {
		t.Fatalf("session-scoped agent list did not preserve shared entries while hiding sibling/sensitive records: %#v", agentRows)
	}
	currentDetail := fiveCall(t, chatModule, current, "actions_invoke", map[string]any{
		"name": "memory.entity.get", "args": map[string]any{"id": "legacy-agent-current"},
	})
	var detail map[string]any
	if err := json.Unmarshal([]byte(currentDetail), &detail); err != nil {
		t.Fatalf("visible current-owner agent did not resolve to its readable detail: %q (%v)", currentDetail, err)
	}
	entity, _ := detail["entity"].(map[string]any)
	if entity["id"] != "legacy-agent-current" || entity["ownerAgent"] != "agent:reviewer" {
		t.Fatalf("visible current-owner agent detail has the wrong entity: %q", currentDetail)
	}
	foreignDetail := fiveCall(t, chatModule, current, "actions_invoke", map[string]any{
		"name": "memory.entity.get", "args": map[string]any{"id": "legacy-agent-sibling"},
	})
	if !strings.Contains(foreignDetail, "不存在") || strings.Contains(foreignDetail, "legacy-agent-sibling") || strings.Contains(foreignDetail, "sibling only reference") {
		t.Fatalf("invisible sibling agent detail was not hidden as a generic miss: %q", foreignDetail)
	}
	operatorAgents := fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.agents", map[string]any{"q": "legacy-agent"}, http.StatusOK)["data"].([]any)
	publicAgents := fiveHTTP(t, mux, http.MethodGet, "/api/memory/agents", nil, http.StatusOK)["agents"].([]any)
	operatorIDs, publicIDs := map[string]bool{}, map[string]bool{}
	for _, row := range operatorAgents {
		operatorIDs[stringArg(sol30Object(t, row), "id")] = true
	}
	for _, row := range publicAgents {
		publicIDs[stringArg(sol30Object(t, row), "entityId")] = true
	}
	if !operatorIDs["legacy-agent-sibling"] || !operatorIDs["legacy-agent-sensitive"] || !publicIDs["legacy-agent-sibling"] || !publicIDs["legacy-agent-sensitive"] {
		t.Fatalf("local operator agent list lost its management scope: action=%#v route=%#v", operatorIDs, publicIDs)
	}
	graphValue, err := chatModule.executeAction(ctx, current, "memory.graph", map[string]any{"entityId": "legacy-root", "depth": 1})
	if err != nil {
		t.Fatal(err)
	}
	graph := graphValue.(map[string]any)
	graphNodes := graph["nodes"].([]map[string]any)
	graphEdges := graph["edges"].([]map[string]any)
	graphIDs := map[string]bool{}
	for _, row := range graphNodes {
		graphIDs[stringArg(row, "id")] = true
	}
	if !graphIDs["legacy-root"] || !graphIDs["legacy-shared"] || graphIDs["legacy-private"] || graphIDs["legacy-sensitive-owner"] || len(graphEdges) != 1 || graphEdges[0]["id"] != "edge-shared" {
		t.Fatalf("graph leaked an invisible endpoint/edge: %#v", graph)
	}
	pyramidValue, err := chatModule.executeAction(ctx, current, "memory.pyramid", map[string]any{"entityId": "legacy-private", "level": 0})
	if err != nil || len(pyramidValue.(map[string]any)["nodes"].([]map[string]any)) != 0 {
		t.Fatalf("private pyramid was readable: %#v %v", pyramidValue, err)
	}
	traverseValue, err := chatModule.executeAction(ctx, current, "memory.traverse", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range traverseValue.([]corememory.ScopeInfo) {
		if row.Scope == "domain:session-"+sibling {
			t.Fatalf("traverse leaked an invisible scope/count: %#v", row)
		}
	}
	conflictsValue, err := chatModule.executeAction(ctx, current, "memory.conflicts", nil)
	if err != nil {
		t.Fatal(err)
	}
	conflicts := conflictsValue.([]corememory.Conflict)
	if len(conflicts) != 1 || conflicts[0].Items[0].ID == "" || conflicts[0].Items[0].Scope != "domain:session-"+current {
		t.Fatalf("conflict projection leaked sibling data or lost current conflict: %#v", conflicts)
	}
}

func TestIntegrationI95MemoryAgentEntityAndListActionsRespectSessionVisibility(t *testing.T) {
	_, chatModule, mux := memoryActionsSite(t)
	ctx := t.Context()
	red := i95ChatSession(t, mux, "main", "Red memory scope")
	blue := i95ChatSession(t, mux, "main", "Blue memory scope")
	fiveHTTP(t, mux, http.MethodPut, "/api/sessions/"+red+"/owner", map[string]any{"agentId": "reviewer"}, http.StatusOK)
	fiveHTTP(t, mux, http.MethodPut, "/api/sessions/"+blue+"/owner", map[string]any{"agentId": "builder"}, http.StatusOK)
	redItem, err := chatModule.memory.Submit(ctx, corememory.Candidate{Type: "semantic", Scope: "domain:session-" + red,
		OwnerAgent: "agent:reviewer", Content: "violet-red-private memory item", EntityRefs: []string{"entity-red"}})
	if err != nil {
		t.Fatal(err)
	}
	blueItem, err := chatModule.memory.Submit(ctx, corememory.Candidate{Type: "semantic", Scope: "domain:session-" + blue,
		OwnerAgent: "agent:builder", Content: "violet-blue-private memory item", EntityRefs: []string{"entity-blue"}})
	if err != nil {
		t.Fatal(err)
	}
	sharedBuilderItem, err := chatModule.memory.Submit(ctx, corememory.Candidate{Type: "semantic", Scope: "global",
		OwnerAgent: "agent:builder", Content: "violet-shared-public builder memory"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chatModule.memory.Submit(ctx, corememory.Candidate{Type: "semantic", Scope: "domain:session-" + blue,
		OwnerAgent: "agent:reviewer", Sensitivity: "sensitive", Content: "violet-sensitive-sibling memory"}); err != nil {
		t.Fatal(err)
	}

	// Local operator actions retain full equivalence with the corresponding
	// read-only HTTP projections.
	operatorAgent := fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.agent-memory", map[string]any{"id": "reviewer", "limit": 20}, http.StatusOK)
	operatorAgentRoute := fiveHTTP(t, mux, http.MethodGet, "/api/memory/agents/reviewer/memory?limit=20", nil, http.StatusOK)
	if !reflect.DeepEqual(operatorAgent["data"], operatorAgentRoute) {
		t.Fatalf("agent-memory action diverged from the public route: action=%v route=%v", operatorAgent["data"], operatorAgentRoute)
	}
	operatorEntity := fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.entity.get", map[string]any{"id": "entity-red"}, http.StatusOK)
	operatorEntityRoute := fiveHTTP(t, mux, http.MethodGet, "/api/memory/entities/entity-red", nil, http.StatusOK)
	if !reflect.DeepEqual(operatorEntity["data"], operatorEntityRoute) {
		t.Fatalf("entity action diverged from the public route: action=%v route=%v", operatorEntity["data"], operatorEntityRoute)
	}
	operatorList := fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.list", map[string]any{"scope": "domain:session-" + red, "status": "active", "limit": 20}, http.StatusOK)
	operatorListRoute := fiveHTTP(t, mux, http.MethodGet, "/api/memory/items?scope=domain:session-"+red+"&status=active&limit=20", nil, http.StatusOK)
	if !reflect.DeepEqual(operatorList["data"], operatorListRoute) {
		t.Fatalf("memory.list action diverged from the public route: action=%v route=%v", operatorList["data"], operatorListRoute)
	}

	// Tool actions cannot use an explicit sibling ID or scope to widen what the
	// current conversation can read, even if the same operator owns both roles.
	redAgent, err := chatModule.executeAction(ctx, red, "memory.agent-memory", map[string]any{"id": "reviewer", "limit": 20})
	if err != nil {
		t.Fatal(err)
	}
	redAgentItems := redAgent.(map[string]any)["items"].([]map[string]any)
	if len(redAgentItems) != 1 || redAgentItems[0]["id"] != redItem.Item.ID {
		t.Fatalf("tool agent-memory escaped current session visibility: %v", redAgent)
	}
	builderMemory, err := chatModule.executeMemoryAction(ctx, red, "memory.agent-memory", map[string]any{"id": "builder"})
	if err != nil {
		t.Fatal(err)
	}
	builderRows := builderMemory.(map[string]any)["items"].([]map[string]any)
	if len(builderRows) != 1 || builderRows[0]["id"] != sharedBuilderItem.Item.ID || builderRows[0]["id"] == blueItem.Item.ID {
		t.Fatalf("agent id selector widened the current session readset or hid a shared public row: %v", builderMemory)
	}
	redEntity, err := chatModule.executeMemoryAction(ctx, red, "memory.entity.get", map[string]any{"id": "entity-red"})
	if err != nil || redEntity.(map[string]any)["entity"].(map[string]any)["id"] != "entity-red" {
		t.Fatalf("current session entity read failed: value=%v err=%v", redEntity, err)
	}
	foreignEntity, err := chatModule.executeMemoryAction(ctx, red, "memory.entity.get", map[string]any{"id": "entity-blue"})
	var actionErr *actionError
	if foreignEntity != nil || !errors.As(err, &actionErr) || actionErr.Status != http.StatusNotFound {
		t.Fatalf("tool read of foreign entity was not hidden: value=%v err=%v", foreignEntity, err)
	}
	redList, err := chatModule.executeAction(ctx, red, "memory.list", map[string]any{
		"q": "violet", "scope": "domain:session-" + blue, "status": "active", "limit": 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	rows := redList.(map[string]any)["items"].([]corememory.Item)
	for _, item := range rows {
		if item.ID == blueItem.Item.ID {
			t.Fatalf("memory.list used an injected foreign scope: %v", rows)
		}
	}
	_, err = chatModule.executeAction(ctx, red, "agent.persona", map[string]any{"id": blue, "agentId": "reviewer"})
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusForbidden {
		t.Fatalf("tool changed a sibling session owner: %v", err)
	}
	blueOwner := fiveHTTP(t, mux, http.MethodGet, "/api/sessions/"+blue+"/owner", nil, http.StatusOK)
	if blueOwner["ownerAgentId"] != "builder" {
		t.Fatalf("refused tool owner mutation changed the sibling session: %v", blueOwner)
	}
}

func TestIntegrationI95MemoryCanonicalAndTimelineActionsHideSiblingSessionRows(t *testing.T) {
	st, chatModule, mux := memoryActionsSite(t)
	red := i95ChatSession(t, mux, "main", "Red source")
	blue := i95ChatSession(t, mux, "main", "Blue source")
	fiveHTTP(t, mux, http.MethodPut, "/api/sessions/"+red+"/owner", map[string]any{"agentId": "reviewer"}, http.StatusOK)
	fiveHTTP(t, mux, http.MethodPut, "/api/sessions/"+blue+"/owner", map[string]any{"agentId": "reviewer"}, http.StatusOK)
	ctx := t.Context()
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		for _, row := range []struct{ raw, session, canonical, content string }{
			{"raw-red", red, "canonical-red", "red-only provenance"},
			{"raw-blue", blue, "canonical-blue", "blue-only provenance"},
		} {
			if _, err := tx.ExecContext(ctx, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at) VALUES(?,?,'user',?,'done',1)`, row.raw, row.session, row.content); err != nil {
				return err
			}
			rawRefs, err := json.Marshal([]string{row.raw})
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO canonical_units(id,canonical_key,canonical_text,raw_refs_json,frame_json,status,canonicalizer_version,created_at) VALUES(?,?,?,?,'{}','ok','v3',1)`, row.canonical, row.canonical, row.content, string(rawRefs)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO mentions(id,canonical_id,raw_id,entity_id,mention_text,role,resolved,confidence,created_at) VALUES(?,?,?,'entity-source',?,'subject',1,0.9,1)`, "mention-"+row.raw, row.canonical, row.raw, row.content); err != nil {
				return err
			}
		}
		for _, row := range []struct{ key, scope, predicate string }{
			{"fact-red", "domain:session-" + red, "red_fact"},
			{"fact-blue", "domain:session-" + blue, "blue_fact"},
		} {
			if _, err := tx.ExecContext(ctx, `INSERT INTO entity_facts(fact_key,subject_entity,predicate,qualifier_json,active_memory_id,active_since,disputed_memory_ids_json,updated_at,legacy_scope,owner_agent,sensitivity) VALUES(?,'entity-source',?,'{}','',1,'[]',1,?,'agent:reviewer','sensitive')`, row.key, row.predicate, row.scope); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	redCanonical, err := chatModule.executeAction(ctx, red, "memory.canonical", map[string]any{"id": "canonical-red"})
	if err != nil {
		t.Fatal(err)
	}
	if got := redCanonical.(map[string]any)["canonical"].(map[string]any)["text"]; got != "red-only provenance" {
		t.Fatalf("red session got an unexpected canonical row: %v", redCanonical)
	}
	foreignCanonical, err := chatModule.executeAction(ctx, red, "memory.canonical", map[string]any{"id": "canonical-blue"})
	var actionErr *actionError
	if foreignCanonical != nil || !errors.As(err, &actionErr) || actionErr.Status != http.StatusNotFound {
		t.Fatalf("sibling canonical provenance was readable: value=%v err=%v", foreignCanonical, err)
	}
	redTimeline, err := chatModule.executeAction(ctx, red, "memory.timeline", map[string]any{"id": "entity-source"})
	if err != nil {
		t.Fatal(err)
	}
	facts := redTimeline.(map[string]any)["facts"].([]map[string]any)
	if len(facts) != 1 || facts[0]["factKey"] != "fact-red" {
		t.Fatalf("timeline exposed another session fact with same owner: %v", redTimeline)
	}
}

func TestIntegrationI95MemoryActionsUsePublicRoutesAndPersistOwner(t *testing.T) {
	st, chatModule, mux := memoryActionsSite(t)
	ctx := t.Context()
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO canonical_units(id,canonical_key,canonical_text,raw_refs_json,frame_json,status,canonicalizer_version,created_at)
			VALUES('canon-action','supplier','Supplier is Northwind','["raw-private"]','{"kind":"fact"}','ok','v3',10)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO mentions(id,canonical_id,raw_id,entity_id,mention_text,role,resolved,confidence,created_at)
			VALUES('mention-action','canon-action','raw-private','supplier-1','Northwind','subject',1,0.95,10)`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO entity_facts(fact_key,subject_entity,predicate,qualifier_json,active_memory_id,active_since,disputed_memory_ids_json,updated_at)
			VALUES('supplier-city','supplier-1','located_in','{"city":"Oslo"}','memory-action',10,'[]',10)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	canonical := fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.canonical", map[string]any{"id": "canon-action"}, http.StatusOK)
	canonicalData := sol30Object(t, canonical["data"])
	canonicalRoute := fiveHTTP(t, mux, http.MethodGet, "/api/memory/canonical/canon-action", nil, http.StatusOK)
	if !reflect.DeepEqual(canonicalData, canonicalRoute) {
		t.Fatalf("canonical action diverged from its public read projection: action=%v route=%v", canonicalData, canonicalRoute)
	}
	canonicalItem := sol30Object(t, canonicalData["canonical"])
	if canonicalItem["text"] != "Supplier is Northwind" || len(canonicalData["mentions"].([]any)) != 1 {
		t.Fatalf("canonical action omitted its durable provenance: %v", canonicalData)
	}
	timeline := fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.timeline", map[string]any{"id": "supplier-1"}, http.StatusOK)
	timelineData := sol30Object(t, timeline["data"])
	timelineRoute := fiveHTTP(t, mux, http.MethodGet, "/api/memory/entities/supplier-1/timeline", nil, http.StatusOK)
	if !reflect.DeepEqual(timelineData, timelineRoute) {
		t.Fatalf("timeline action diverged from its public read projection: action=%v route=%v", timelineData, timelineRoute)
	}
	facts := timelineData["facts"].([]any)
	if len(facts) != 1 || sol30Object(t, facts[0])["activeMemoryId"] != "memory-action" {
		t.Fatalf("timeline action did not project persisted fact: %v", timelineData)
	}

	missing := fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.canonical", map[string]any{"id": "not-present"}, http.StatusNotFound)
	if sol30Object(t, missing["error"])["code"] != "not_found" {
		t.Fatalf("missing canonical response = %v", missing)
	}
	invalid := fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.timeline", map[string]any{}, http.StatusBadRequest)
	if sol30Object(t, invalid["error"])["code"] != "INVALID_ACTION_ARGS" {
		t.Fatalf("missing entity id response = %v", invalid)
	}
	invalid = fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.canonical", map[string]any{}, http.StatusBadRequest)
	if sol30Object(t, invalid["error"])["code"] != "INVALID_ACTION_ARGS" {
		t.Fatalf("missing canonical id response = %v", invalid)
	}
	chatModule.memory = nil
	disabled := fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.timeline", map[string]any{"id": "supplier-1"}, http.StatusNotFound)
	if sol30Object(t, disabled["error"])["code"] != "NOT_FOUND" {
		t.Fatalf("disabled memory module response = %v", disabled)
	}
	chatModule.memory = memory.New(nil, nil, slog.Default())

	directOwner := fiveHTTP(t, mux, http.MethodPut, "/api/sessions/main/owner", map[string]any{"agentId": "researcher"}, http.StatusOK)
	if directOwner["ownerAgentId"] != "researcher" {
		t.Fatalf("direct owner route failed before action equivalence: %v", directOwner)
	}
	updated := fiveHTTP(t, mux, http.MethodPost, "/api/actions/agent.persona", map[string]any{"agentId": "reviewer"}, http.StatusOK)
	if sol30Object(t, updated["data"])["ownerAgentId"] != "reviewer" {
		t.Fatalf("persona action returned unexpected owner: %v", updated)
	}
	owner := fiveHTTP(t, mux, http.MethodGet, "/api/sessions/main/owner", nil, http.StatusOK)
	if owner["ownerAgentId"] != "reviewer" {
		t.Fatalf("owner route did not read persisted action change: %v", owner)
	}
	denied := fiveHTTP(t, mux, http.MethodPost, "/api/actions/agent.persona", map[string]any{"agentId": "retired-agent"}, http.StatusBadRequest)
	if sol30Object(t, denied["error"])["code"] != "INVALID_ACTION_ARGS" {
		t.Fatalf("unknown owner was not refused: %v", denied)
	}
	owner = fiveHTTP(t, mux, http.MethodGet, "/api/sessions/main/owner", nil, http.StatusOK)
	if owner["ownerAgentId"] != "reviewer" {
		t.Fatalf("refused owner mutation changed durable state: %v", owner)
	}
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DROP TABLE entity_facts`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	brokenTimeline := fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.timeline", map[string]any{"id": "supplier-1"}, http.StatusInternalServerError)
	if sol30Object(t, brokenTimeline["error"])["code"] != "ACTION_INTERNAL" {
		t.Fatalf("timeline storage failure response = %v", brokenTimeline)
	}
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DROP TABLE mentions`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	brokenCanonical := fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.canonical", map[string]any{"id": "canon-action"}, http.StatusInternalServerError)
	if sol30Object(t, brokenCanonical["error"])["code"] != "ACTION_INTERNAL" {
		t.Fatalf("canonical attribution failure response = %v", brokenCanonical)
	}
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DROP TABLE canonical_units`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	brokenCanonical = fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.canonical", map[string]any{"id": "canon-action"}, http.StatusInternalServerError)
	if sol30Object(t, brokenCanonical["error"])["code"] != "ACTION_INTERNAL" {
		t.Fatalf("canonical storage failure response = %v", brokenCanonical)
	}

	missingSession := fiveHTTP(t, mux, http.MethodPost, "/api/actions/agent.persona", map[string]any{"id": "missing-session", "agentId": "reviewer"}, http.StatusNotFound)
	if sol30Object(t, missingSession["error"])["code"] != "session_not_found" {
		t.Fatalf("missing owner session response = %v", missingSession)
	}
	archivedSession := i95ChatSession(t, mux, "main", "Archived owner target")
	fiveHTTP(t, mux, http.MethodPost, "/api/actions/session.archive", map[string]any{"id": archivedSession}, http.StatusOK)
	archivedOwner := fiveHTTP(t, mux, http.MethodPost, "/api/actions/agent.persona", map[string]any{"id": archivedSession, "agentId": "reviewer"}, http.StatusConflict)
	if sol30Object(t, archivedOwner["error"])["code"] != "session_archived" {
		t.Fatalf("archived owner change response = %v", archivedOwner)
	}

	// The action uses the same local single-user operator boundary as the
	// underlying APIs; a remote origin cannot use the action endpoint to read it.
	req := httptest.NewRequest(http.MethodPost, "/api/actions/memory.canonical", strings.NewReader(`{"id":"canon-action"}`))
	req.RemoteAddr = "203.0.113.42:40000"
	req.Header.Set("Origin", "https://untrusted.example")
	response := httptest.NewRecorder()
	httpserver.ProtectOperator(mux, "").ServeHTTP(response, req)
	if response.Code == http.StatusOK {
		t.Fatal("non-local origin read canonical provenance")
	}
}
