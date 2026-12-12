package chat

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	corememory "simo/internal/core/memory"
)

func TestIntegrationI95MemoryToolFiltersBeforeLimitingTheVisiblePage(t *testing.T) {
	_, m, mux := memoryActionsSite(t)
	owner := i95ChatSession(t, mux, "main", "Pending deliveries")
	sibling := i95ChatSession(t, mux, "main", "Separate project")
	fiveHTTP(t, mux, "PUT", "/api/sessions/"+owner+"/owner", map[string]any{"agentId": "reviewer"}, 200)
	scope := "domain:session-" + owner
	item, err := m.memory.Submit(t.Context(), corememory.Candidate{Kind: "fact", Scope: scope, OwnerAgent: "reviewer", Content: "Quartz project deadline accepted"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.memory.Submit(t.Context(), corememory.Candidate{Kind: "fact", Scope: "global", OwnerAgent: "builder", Content: "Public calendar"})
	if err != nil {
		t.Fatal(err)
	}
	tool := func(t *testing.T, name string, args map[string]any) string {
		t.Helper()
		return fiveCall(t, m, owner, "actions_invoke", map[string]any{"name": name, "args": args})
	}
	wantSingle := func(t *testing.T, name string, args map[string]any) {
		t.Helper()
		raw := tool(t, name, args)
		var got struct{ Items []struct{ ID string } }
		if err := json.Unmarshal([]byte(raw), &got); err != nil || len(got.Items) != 1 || got.Items[0].ID != item.Item.ID {
			t.Errorf("%s %v did not return just the current project: %.300s", name, args, raw)
		}
	}
	args := map[string]any{"scope": scope, "status": "active", "limit": 1}
	check := func(t *testing.T) {
		expected := fiveHTTP(t, mux, "GET", "/api/memory/items?scope="+scope+"&status=active&limit=1", nil, 200)
		if sol30Object(t, i95ChatItems(t, expected["items"], 1)[0])["id"] != item.Item.ID {
			t.Fatal(expected)
		}
		actual := fiveHTTP(t, mux, "POST", "/api/actions/memory.list", args, 200)["data"]
		if !reflect.DeepEqual(expected, actual) {
			t.Errorf("operator list=%v want native page=%v", actual, expected)
		}
		wantSingle(t, "memory.list", args)
		wantSingle(t, "memory.list", map[string]any{"q": "QUARTZ", "limit": 1})
		wantSingle(t, "memory.agent-memory", map[string]any{"id": "reviewer", "limit": 1})
		wantSingle(t, "memory.search", map[string]any{"q": "Quartz", "limit": 1})
	}
	t.Run("current records", check)
	// Model imported private history in both the legacy list and v3 visibility index.
	i95ChatExec(t, m, `INSERT INTO memory_items(id,kind,scope,content,source,authority,confidence,status,version,importance,refs,created_at,updated_at)
 SELECT 'private-'||n,'fact',?,'Quartz unrelated project '||n,'user','user_confirmed',1,'active',1,1,'[]',?,?+n
 FROM (WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<501) SELECT n FROM seq)`, "domain:session-"+sibling, item.Item.UpdatedAt, item.Item.UpdatedAt)
	i95ChatExec(t, m, `INSERT INTO memories(id,type,owner_agent,assertion,content,canonical_refs_json,raw_refs_json,source,authority,confidence,status,legacy_scope,created_at,updated_at)
 SELECT id,'semantic','agent:reviewer','fact',content,'[]','[]',source,authority,confidence,status,scope,created_at,updated_at FROM memory_items WHERE id LIKE 'private-%'`)
	t.Run("after unrelated history import", check)
	// An unavailable list source must not be mistaken for a valid empty page.
	i95ChatExec(t, m, "ALTER TABLE memory_items RENAME TO memory_items_offline")
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"memory.list", args},
		{"memory.agent-memory", map[string]any{"id": "reviewer"}},
	} {
		failure := tool(t, tc.name, tc.args)
		if !strings.HasPrefix(failure, "Error:") || strings.Contains(failure, "memory_items") || strings.Contains(failure, "Quartz") {
			t.Fatalf("unavailable source gave a partial or unfiltered %s: %q", tc.name, failure)
		}
	}
	response := fiveHTTP(t, mux, "POST", "/api/actions/memory.list", args, 500)
	sol30ErrorCode(t, response, "ACTION_INTERNAL")
	i95ChatExec(t, m, "ALTER TABLE memory_items_offline RENAME TO memory_items")
	t.Run("after storage repair", check)
	wantSingle(t, "memory.list", map[string]any{"scope": "domain:", "limit": 0})
	wantSingle(t, "memory.agent-memory", map[string]any{"id": "reviewer", "limit": 0})
}
