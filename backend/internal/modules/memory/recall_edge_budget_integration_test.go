package memory

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestIntegrationRecallHonorsExactEdgeBudgetInBothModes(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_RECALL_VECTOR", "0")
	m := newTestMemory(t)
	memoryJSON(t, m, http.MethodPost, "/api/debug/recall/seed", `{
		"entities":[{"id":"root","name":"BudgetRoot"},{"id":"first","name":"First"},{"id":"second","name":"Second"}],
		"relations":[{"id":"edge-first","from_entity":"root","to_entity":"first","rel_type":"related","source_item":"proof-first","source_version":1,"confidence":0.95},
			{"id":"edge-second","from_entity":"root","to_entity":"second","rel_type":"related","source_item":"proof-second","source_version":1,"confidence":0.8}],
		"memoryItems":[{"id":"proof-first","content":"Source for the first edge"},{"id":"proof-second","content":"Source for the second edge"}]
	}`, http.StatusOK)
	for _, mode := range []string{"r1", "r2"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("SIMO_RECALL_R2", mode)
			for _, cap := range []int{1, 2} {
				receipt := memoryJSON(t, m, http.MethodPost, "/api/debug/recall", fmt.Sprintf(`{"query":"BudgetRoot","trace":"full","budget":{"maxHop":1,"maxEdges":%d}}`, cap), http.StatusOK)
				paths := receipt["paths"].([]any)
				warnings := receipt["warnings"].([]any)
				if receipt["budgetReport"].(map[string]any)["edgeVisits"] != float64(cap) || len(paths) != cap || containsJSON(warnings, "edge_budget") != (cap == 1) {
					t.Fatalf("expected %d usable edges and exact truncation status: %#v", cap, receipt)
				}
				if cap == 1 && strings.Contains(mustJSON(paths), "proof-second") {
					t.Fatalf("the truncated edge leaked into the returned paths: %#v", paths)
				}
			}
		})
	}
}
