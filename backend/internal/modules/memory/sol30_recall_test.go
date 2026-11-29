package memory

import (
	"reflect"
	"testing"
	"time"

	corememory "simo/internal/core/memory"
)

func TestUnitSol30ContextRecallScopesAnEmptyQueryWithoutReadingStorage(t *testing.T) {
	m := &Module{v3Read: true}
	for _, tc := range []struct {
		name   string
		req    corememory.SearchRequest
		scopes []string
		budget int
	}{
		{
			name:   "default global and session mounts",
			req:    corememory.SearchRequest{SessionID: " project "},
			scopes: []string{"global", "domain:session-project", "domain:agent-simo"},
			budget: 1600,
		},
		{
			name: "deduplicated explicit mounts and task",
			req: corememory.SearchRequest{SessionID: "project", AgentID: " agent:keeper ", TaskID: " 23 ",
				Scopes: []string{" bad ", "domain:agent-keeper", "task:", "domain:source", "domain:source"}, Query: "　 ", MaxChars: 80},
			scopes: []string{"domain:agent-keeper", "task:", "domain:source", "domain:session-project", "task:23"},
			budget: 80,
		},
		{
			name:   "explicit invalid scope does not grant global",
			req:    corememory.SearchRequest{SessionID: "project", AgentID: "keeper", Scopes: []string{" bad "}},
			scopes: []string{"domain:session-project", "domain:agent-keeper"},
			budget: 1600,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := m.Search(t.Context(), tc.req)
			if err != nil || !reflect.DeepEqual(got.Scopes, tc.scopes) || got.Query != "" || got.Budget != tc.budget || got.Items == nil || len(got.Items) != 0 {
				t.Fatalf("contextual search %#v, %v", got, err)
			}
		})
	}
}

func TestUnitSol30EmptyRecallGraphRespectsModeAndHopLimits(t *testing.T) {
	m := &Module{}
	for _, tc := range []struct {
		name, mode string
		requested  any
		expected   int
		warnings   []string
	}{
		{"R1 limits traversal", "off", 8, 1, []string{"hop_capped"}},
		{"R2 limits traversal", "on", float64(5), 2, []string{"hop_capped"}},
		{"R2 allows stricter budget", "on", 1, 1, []string{}},
		{"positive fraction cannot make graph depth zero", "on", .5, 1, []string{}},
		{"missing budget uses mode default", "on", nil, 2, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SIMO_RECALL_R2", tc.mode)
			got := m.expandRecallGraph(t.Context(), []string{"", ""}, map[string]float64{}, map[string]string{},
				map[string]any{"maxHop": tc.requested, "maxEdges": .5, "maxPerLayer": .5}, recallVisibility{})
			if got.maxHop != tc.expected || got.edgeVisits != 0 || len(got.paths) != 0 || len(got.edges) != 0 ||
				!reflect.DeepEqual(got.warnings, tc.warnings) || len(got.tracePaths) != 1 || got.tracePaths[0]["ranks"] != 0 {
				t.Fatalf("empty graph for mode %q budget %#v returned %#v", tc.mode, tc.requested, got)
			}
		})
	}
}

func TestUnitSol30AgenticRecallRefinementAndConsent(t *testing.T) {
	t.Setenv("SIMO_RECALL_R2", "on")
	m := &Module{}
	started := time.Now()
	t.Run("caller disables secondary decisions", func(t *testing.T) {
		no := false
		trace := map[string]any{"preserve": true}
		got := m.applyRecallAgentic(t.Context(), &RecallResult{}, trace, RecallRequest{AllowAgentic: &no}, "known", []string{"a", "b"}, started)
		if got.ask != nil || len(got.warnings) > 0 || got.auxCalls != 0 || len(trace) != 1 || trace["preserve"] != true {
			t.Fatalf("disabled refinement changed response %#v, %#v", got, trace)
		}
	})
	for _, tc := range []struct {
		name, op, ask  string
		seeds          []string
		entities, hits int
	}{
		{"ambiguous mention", "rewrite_keywords", "ambiguous", []string{"alice", "alan"}, 0, 0},
		{"known entity without items", "lower_threshold", "missing_entity_or_relation", []string{"alice"}, 1, 0},
		{"keyword hit without entity", "rewrite_keywords", "", nil, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trace := map[string]any{}
			res := RecallResult{Entities: make([]RecallEntity, tc.entities), Items: make([]RecallItem, tc.hits)}
			got := m.applyRecallAgentic(t.Context(), &res, trace, RecallRequest{}, "known", tc.seeds, started)
			if traceStepCount(trace) != 3 || got.auxCalls != 0 {
				t.Fatalf("refinement %#v, trace %#v", got, trace)
			}
			steps := trace["steps"].([]map[string]any)
			if steps[2]["op"] != tc.op || steps[2]["sufficient"] != false || steps[1]["newItems"] != tc.hits {
				t.Fatalf("trace steps %#v", steps)
			}
			if tc.ask == "" {
				if got.ask != nil || len(got.warnings) != 0 || trace["ask"] != nil {
					t.Fatalf("usable keyword hit prompted a question %#v", got)
				}
				return
			}
			ask, ok := got.ask.(map[string]any)
			if !ok || ask["kind"] != tc.ask || ask["once"] != true || ask["question"] == "" ||
				!reflect.DeepEqual(trace["ask"], ask) || !reflect.DeepEqual(got.warnings, []string{"no_hit"}) {
				t.Fatalf("missing evidence produced %#v, trace %#v", got, trace)
			}
		})
	}
}

func TestUnitSol30RecallNormalizesAliasWritesAndSkipsBlankAlias(t *testing.T) {
	tx, mock := sol30MockTx(t)
	sol30Exec(mock, "INSERT OR REPLACE INTO recall_aliases(alias,entity_id,source,weight,updated_at)", "蓝鹭 project", "ent-1", 97)
	if err := insertRecallAlias(tx, t.Context(), "ent-1", "　 蓝鹭　PROJECT\t ", 97); err != nil {
		t.Fatalf("persist alias: %v", err)
	}
	if err := insertRecallAlias(tx, t.Context(), "ent-1", " \t　\n", 98); err != nil {
		t.Fatalf("blank alias: %v", err)
	}
}

func TestUnitSol30EntityOnlyVectorHitsNeedNoMemoryFilter(t *testing.T) {
	input := []VectorHit{{EntityID: "ent-a", Score: .9}, {EntityID: "ent-b", Score: .8}}
	got, err := (&Module{}).visibleVectorHits(t.Context(), recallVisibility{}, input)
	if err != nil || !reflect.DeepEqual(got, input) {
		t.Fatalf("entity-only vector hits %#v, %v", got, err)
	}
}
