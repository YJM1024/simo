package chat

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	corememory "simo/internal/core/memory"
)

func TestIntegrationI95MemoryEntityAndPyramidReadsRecoverTheSamePublicRows(t *testing.T) {
	_, chatModule, mux := memoryActionsSite(t)
	ctx := t.Context()
	for _, entity := range []struct{ id, name string }{{"entity-a", "Project A"}, {"entity-b", "Project B"}} {
		i95ChatExec(t, chatModule, `INSERT INTO entities(id,kind,name,canonical_name,owner_agent,sensitivity,status,created_at,updated_at)
			VALUES(?, 'project', ?, ?, 'reviewer', 'normal', 'active', 1, 1)`, entity.id, entity.name, entity.name)
	}
	i95ChatExec(t, chatModule, `INSERT INTO entity_relations(id,from_entity,to_entity,rel_type,source,confidence,valid_from,created_at)
		VALUES('edge-a','entity-a','entity-b','related','user',0.9,1,1)`)
	item, err := chatModule.memory.Submit(ctx, corememory.Candidate{
		Kind: corememory.KindFact, Scope: "global", OwnerAgent: "reviewer", Content: "Project A has an approved delivery plan", EntityRefs: []string{"entity-a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	entityRead := func(status int) map[string]any {
		t.Helper()
		return fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.entity.get", map[string]any{"id": "entity-a"}, status)
	}
	pyramidRead := func(status int) map[string]any {
		t.Helper()
		return fiveHTTP(t, mux, http.MethodPost, "/api/actions/memory.pyramid", map[string]any{"entityId": "entity-a", "level": 0, "view": "what_happened"}, status)
	}

	entityURL := "/api/memory/entities/entity-a"
	pyramidURL := "/api/memory/pyramid?entityId=entity-a&level=0&view=what_happened"
	entityBefore := fiveHTTP(t, mux, http.MethodGet, entityURL, nil, 200)
	// v3 groups by the top-level memory type, not its fact subtype.
	recent := sol30Object(t, i95ChatItems(t, entityBefore["recent"], 1)[0])
	if sol30Object(t, entityBefore["entity"])["id"] != "entity-a" ||
		sol30Object(t, i95ChatItems(t, entityBefore["relations"], 1)[0])["to"] != "entity-b" ||
		sol30Object(t, entityBefore["memoryCounts"])["semantic"] != float64(1) ||
		recent["type"] != "semantic" || recent["id"] != item.Item.ID {
		t.Fatalf("entity snapshot missing its semantic fact or relation: %#v", entityBefore)
	}
	pyramidBefore := fiveHTTP(t, mux, http.MethodGet, pyramidURL, nil, 200)
	node := sol30Object(t, i95ChatItems(t, pyramidBefore["nodes"], 1)[0])
	if node["id"] != "pyr-"+item.Item.ID+"-what_happened" || node["text"] != item.Item.Content || node["entityId"] != "entity-a" {
		t.Fatalf("pyramid snapshot missing the stored summary: %#v", pyramidBefore)
	}
	// The narrower legacy action doesn't expose the REST-only entity and creation metadata.
	pyramidActionBefore := pyramidRead(200)["data"].(map[string]any)
	actionNode := sol30Object(t, i95ChatItems(t, pyramidActionBefore["nodes"], 1)[0])
	for _, key := range []string{"id", "level", "view", "text", "coverage", "status"} {
		if !reflect.DeepEqual(actionNode[key], node[key]) {
			t.Fatalf("pyramid %s differs: %v / %v", key, actionNode, node)
		}
	}
	for _, tc := range []struct {
		table, url     string
		read           func(int) map[string]any
		native, action map[string]any
	}{
		{"entity_relations", entityURL, entityRead, entityBefore, entityBefore},
		{"pyramid_nodes", pyramidURL, pyramidRead, pyramidBefore, pyramidActionBefore},
	} {
		t.Run(tc.table, func(t *testing.T) {
			if got := tc.read(200)["data"]; !reflect.DeepEqual(got, tc.action) {
				t.Fatalf("initial action=%v want=%v", got, tc.action)
			}
			i95ChatExec(t, chatModule, "ALTER TABLE "+tc.table+" RENAME TO offline_"+tc.table)
			failure := tc.read(http.StatusInternalServerError)
			sol30ErrorCode(t, failure, "ACTION_INTERNAL")
			if failure["data"] != nil || strings.Contains(sol30JSON(t, failure), tc.table) {
				t.Fatalf("unexpected partial rows or database details: %v", failure)
			}
			fiveHTTP(t, mux, http.MethodGet, tc.url, nil, 500)
			i95ChatExec(t, chatModule, "ALTER TABLE offline_"+tc.table+" RENAME TO "+tc.table)
			if got := fiveHTTP(t, mux, http.MethodGet, tc.url, nil, 200); !reflect.DeepEqual(got, tc.native) {
				t.Fatalf("recovered GET=%v want=%v", got, tc.native)
			}
			if got := tc.read(200)["data"]; !reflect.DeepEqual(got, tc.action) {
				t.Fatalf("recovered action=%v want=%v", got, tc.action)
			}
		})
	}
}
