package chat

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	corememory "simo/internal/core/memory"
)

func TestIntegrationMemoryToolReadsRecoverAfterProjectionStorageIsRepaired(t *testing.T) {
	_, m, mux := memoryActionsSite(t)
	session := i95ChatSession(t, mux, "main", "Monthly release review")
	fiveHTTP(t, mux, "PUT", "/api/sessions/"+session+"/owner", map[string]any{"agentId": "reviewer"}, 200)
	i95ChatExec(t, m, `INSERT INTO entities(id,kind,name,canonical_name,owner_agent,status,created_at,updated_at)
 VALUES('project-visible','project','Delivery','Delivery','agent:reviewer','active',1,1)`)
	scope := "domain:session-" + session
	for i, content := range []string{"Release board approved", "Release board postponed"} {
		receipt, err := m.memory.Submit(t.Context(), corememory.Candidate{
			Kind: "fact", Scope: scope, OwnerAgent: "reviewer", Key: "board-status", Content: content, EntityRefs: []string{"project-visible"},
		})
		if err != nil || (i == 1 && receipt.Outcome != "disputed") {
			t.Fatal(receipt, err)
		}
	}
	graph := map[string]any{"entityId": "project-visible", "depth": 1}
	summary := map[string]any{"entityId": "project-visible", "level": 0}
	tool := func(name string, args map[string]any) string {
		t.Helper()
		return fiveCall(t, m, session, "actions_invoke", map[string]any{"name": "memory." + name, "args": args})
	}
	for _, tc := range []struct {
		table, name, want   string
		args                map[string]any
		operator, assistant bool
	}{
		{"entities", "entities", "project-visible", map[string]any{"kind": "project", "limit": 0}, true, true},
		{"entities", "agents", "", map[string]any{}, true, true},
		{"entities", "entity.get", "project-visible", map[string]any{"id": "project-visible"}, true, true},
		{"memory_entities", "entity.get", "project-visible", map[string]any{"id": "project-visible"}, true, true},
		{"entity_relations", "graph", "project-visible", graph, true, true},
		{"entities", "pyramid", "Release board", summary, false, true},
		{"pyramid_nodes", "pyramid", "Release board", summary, false, true},
		{"memory_items", "traverse", scope, map[string]any{}, true, false},
		{"memories", "traverse", scope, map[string]any{}, false, true},
		{"memory_conflicts", "conflicts", "Release board", map[string]any{}, true, true},
		{"memories", "conflicts", "Release board", map[string]any{}, false, true},
		{"memories", "agent-memory", "Release board", map[string]any{"id": "reviewer"}, true, true},
	} {
		t.Run(tc.table+"-"+tc.name, func(t *testing.T) {
			title := "memory." + tc.name
			op := func(status int) map[string]any {
				return fiveHTTP(t, mux, "POST", "/api/actions/"+title, tc.args, status)
			}
			before := op(200)["data"]
			current := tool(tc.name, tc.args)
			if !json.Valid([]byte(current)) || !strings.Contains(current, tc.want) {
				t.Fatalf("initial tool projection: %s", current)
			}
			i95ChatExec(t, m, "ALTER TABLE "+tc.table+" RENAME TO stored_"+tc.table)
			if tc.operator {
				response := op(500)
				sol30ErrorCode(t, response, "ACTION_INTERNAL")
				if response["data"] != nil || strings.Contains(sol30JSON(t, response), tc.table) {
					t.Fatalf("operator returned storage details or partial rows: %v", response)
				}
			}
			if tc.assistant {
				result := tool(tc.name, tc.args)
				if !strings.HasPrefix(result, "Error:") || strings.Contains(result, tc.table) || strings.Contains(result, "Release board") {
					t.Fatalf("tool returned storage details or partial rows: %s", result)
				}
			}
			i95ChatExec(t, m, "ALTER TABLE stored_"+tc.table+" RENAME TO "+tc.table)
			if got := op(200)["data"]; !reflect.DeepEqual(got, before) {
				t.Fatalf("operator read changed after repair: %v / %v", got, before)
			}
			if got := tool(tc.name, tc.args); got != current {
				t.Fatalf("tool read changed after repair: %s / %s", got, current)
			}
		})
	}
}

func TestIntegrationMemoryPyramidBindsEverySourceToTheCurrentReader(t *testing.T) {
	_, m, mux := memoryActionsSite(t)
	current := i95ChatSession(t, mux, "main", "Project planning")
	other := i95ChatSession(t, mux, "main", "Independent signoff")
	for _, sid := range []string{current, other} {
		fiveHTTP(t, mux, "PUT", "/api/sessions/"+sid+"/owner", map[string]any{"agentId": "reviewer"}, 200)
	}
	const project = "review-project"
	i95ChatExec(t, m, `INSERT INTO entities(id,kind,name,canonical_name,owner_agent,status,created_at,updated_at)
 VALUES(?,'project','Schedule','Schedule','agent:reviewer','active',1,1)`, project)
	submit := func(sid, content string) string {
		t.Helper()
		r, err := m.memory.Submit(t.Context(), corememory.Candidate{Kind: "fact", Scope: "domain:session-" + sid, OwnerAgent: "reviewer", Content: content, EntityRefs: []string{project}})
		if err != nil || r.Outcome != "accepted" {
			t.Fatal(r, err)
		}
		return r.Item.ID
	}
	query := func(level int) map[string]any {
		return map[string]any{"entityId": project, "level": level, "view": "what_happened"}
	}
	read := func(sid string, level int) string {
		t.Helper()
		return fiveCall(t, m, sid, "actions_invoke", map[string]any{"name": "memory.pyramid", "args": query(level)})
	}
	const first = "Board meeting on Monday"
	const second = "Materials review on Thursday"
	firstID := submit(current, first)
	if got := read(current, 2); !strings.Contains(got, first) || !strings.Contains(got, firstID) {
		t.Fatal("own project summary absent", got)
	}
	otherID := submit(other, second)
	full := fiveHTTP(t, mux, "POST", "/api/actions/memory.pyramid", query(2), 200)["data"]
	if raw := sol30JSON(t, full); !strings.Contains(raw, first) || !strings.Contains(raw, second) {
		t.Fatal("operator must retain the complete project", raw)
	}
	for _, row := range []struct{ session, want, excluded, ref string }{
		{current, first, second, otherID}, {other, second, first, firstID},
	} {
		leaf := read(row.session, 0)
		aggregate := read(row.session, 2)
		if !strings.Contains(leaf, row.want) || strings.Contains(leaf, row.excluded) || strings.Contains(leaf, row.ref) {
			t.Errorf("reader did not get exactly their own source: %s", leaf)
		}
		var grouped struct{ Nodes []any }
		if err := json.Unmarshal([]byte(aggregate), &grouped); err != nil || len(grouped.Nodes) != 0 || strings.Contains(aggregate, row.excluded) || strings.Contains(aggregate, row.ref) {
			t.Errorf("mixed project summary should be withheld: %s", aggregate)
		}
	}
	// A version mismatch or an incomplete reference set cannot certify the old text.
	i95ChatExec(t, m, "UPDATE pyramid_sources SET source_version=source_version+1 WHERE source_id=?", firstID)
	if got := read(current, 0); !json.Valid([]byte(got)) || strings.Contains(got, first) {
		t.Fatal("stale leaf", got)
	}
	i95ChatExec(t, m, "UPDATE pyramid_sources SET source_version=source_version-1 WHERE source_id=?", firstID)
	i95ChatExec(t, m, "CREATE TABLE intact_sources AS SELECT * FROM pyramid_sources WHERE source_id=?", otherID)
	i95ChatExec(t, m, "DELETE FROM pyramid_sources WHERE source_id=?", otherID)
	if got := read(current, 2); !json.Valid([]byte(got)) || strings.Contains(got, second) || strings.Contains(got, otherID) {
		t.Fatal("incomplete summary", got)
	}
	i95ChatExec(t, m, "INSERT INTO pyramid_sources SELECT * FROM intact_sources")
	i95ChatExec(t, m, "ALTER TABLE pyramid_sources RENAME TO stored_sources")
	if got := read(current, 0); !strings.HasPrefix(got, "Error:") || strings.Contains(got, first) || strings.Contains(got, second) || strings.Contains(got, "pyramid_sources") {
		t.Fatalf("storage failure returned a projection or diagnostic: %s", got)
	}
	i95ChatExec(t, m, "ALTER TABLE stored_sources RENAME TO pyramid_sources")
	if got := read(current, 0); !strings.Contains(got, first) || strings.Contains(got, second) {
		t.Fatal("repair did not restore authorized content", got)
	}
}
