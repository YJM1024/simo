package memory

import (
	"database/sql"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"

	corememory "simo/internal/core/memory"
)

func TestUnitPyramidLevelAndView(t *testing.T) {
	for _, c := range []struct {
		kind, id string
		want     int
	}{{"conversation", "C", 1}, {"domain", "ent-domain-session-p", 1}, {"project", "p", 2}, {"task", "t", 2}, {"domain", "ent-task-t", 2}, {"domain", "d", 3}, {"domain", "ent-global", 4}, {"agent", "agent", 0}} {
		if got := pyramidLevel(c.kind, c.id); got != c.want {
			t.Errorf("%+v got %d", c, got)
		}
	}
	for typ, views := range map[string][]string{"working": {"what_happened", "current_state"}, "norm": {"what_happened", "current_state", "what_should"}, "semantic": {"what_happened", "current_state", "what_is"}, "procedural": {"what_happened", "current_state", "how_to"}} {
		if got := sourceViews(typ); !reflect.DeepEqual(got, views) {
			t.Errorf("%s: %v", typ, got)
		}
	}
}

func TestIntegrationPyramidCitationsScopeAndRebuild(t *testing.T) {
	m := newTestMemory(t)
	for _, c := range []struct {
		scope string
		level int
	}{{"domain:session-iris", 1}, {"task:iris", 2}, {"domain:iris", 3}, {"global", 4}} {
		src, err := m.Submit(t.Context(), corememory.Candidate{Scope: c.scope, Content: fmt.Sprintf("Do not exceed %d units on 2026-11-28", c.level)})
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			memoryJSON(t, m, "POST", "/api/maintenance/memory/rebuild", "", 200)
		}
		path := fmt.Sprintf("/api/memory/pyramid?entityId=%s&level=%d&view=what_is", url.QueryEscape(entityIDForScope(c.scope)), c.level)
		resp := memoryJSON(t, m, "GET", path, "", 200)
		nodes := resp["nodes"].([]any)
		if len(nodes) != 1 {
			t.Fatalf("%s => %v", path, nodes)
		}
		node := nodes[0].(map[string]any)
		if !strings.Contains(node["text"].(string), src.Item.Content+" [mem:"+src.Item.ID+"@1]") || node["coverage"] != 1.0 {
			t.Fatal(node)
		}
		if memoryScalar[int](t, m, `SELECT count(*) FROM pyramid_sources WHERE node_id=? AND source_id=? AND source_version=1`, node["id"], src.Item.ID) != 1 {
			t.Fatal("source mapping missing or duplicated")
		}
	}
	private, err := m.Submit(t.Context(), corememory.Candidate{Scope: "domain:session-iris", Sensitivity: "sensitive", OwnerAgent: "agent:iris", Content: "Internal per-session draft"})
	if err != nil {
		t.Fatal(err)
	}
	memoryJSON(t, m, "POST", "/api/maintenance/memory/rebuild", "", 200)
	if got := memoryScalar[int](t, m, `SELECT count(*) FROM pyramid_nodes n JOIN pyramid_sources s ON n.id=s.node_id WHERE n.level=4 AND s.source_id=?`, private.Item.ID); got != 0 {
		t.Fatalf("private source added to global summary %d", got)
	}
	if err := m.store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE memories SET status='retracted' WHERE legacy_scope='task:iris'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	memoryJSON(t, m, "POST", "/api/maintenance/memory/rebuild", "", 200)
	if got := memoryJSON(t, m, "GET", "/api/memory/pyramid?entityId=ent-task-iris&level=2&view=what_is", "", 200)["nodes"].([]any); len(got) != 0 {
		t.Fatal("retracted source returned", got)
	}
	if len(memoryJSON(t, m, "GET", "/api/memory/pyramid?entityId=missing&level=4", "", 200)["nodes"].([]any)) != 0 {
		t.Fatal("another entity was returned")
	}
}
