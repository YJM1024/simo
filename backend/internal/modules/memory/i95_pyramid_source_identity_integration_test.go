package memory

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	corememory "simo/internal/core/memory"
)

func TestIntegrationI95IndexMaintenanceKeepsSummariesWhenLegacyRowIdentityIsMissing(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	item := contractSubmit(t, m, corememory.Candidate{Scope: "domain:historical-order",
		Content: "原始签收表已经登记", Refs: []string{"paper-receipt"}}, "accepted")
	const rebuild = "/api/maintenance/memory/rebuild"
	const state = "/api/memory/maintenance"
	const summaries = "/api/memory/pyramid?entityId=ent-global&view=what_is&level=4"
	i95MemoryRequest(t, server, http.MethodPost, rebuild, "{}", 200)
	prior := i95MemoryRequest(t, server, http.MethodGet, state, "", 200)
	nodes := i95MemoryRequest(t, server, http.MethodGet, summaries, "", 200)
	if prior["indexedItems"] != float64(1) || len(nodes["nodes"].([]any)) == 0 ||
		!strings.Contains(mustJSON(nodes["nodes"]), "[mem:"+item.ID+"@1]") {
		t.Fatalf("fixture did not create an indexed and cited generation: %#v / %#v", prior, nodes)
	}
	// A retained reader can still expose content and lifecycle state without a
	// usable row identity. This is different from a missing table or column.
	memorySQL(t, m, `ALTER TABLE memories RENAME TO retained_memory_sources;
		CREATE VIEW memories AS SELECT NULL AS rowid, id,content,status FROM retained_memory_sources`)
	if got := memoryScalar[int](t, m, `SELECT count(*) FROM memories WHERE rowid IS NULL AND id=?`, item.ID); got != 1 {
		t.Fatalf("import fixture did not retain the original source with its missing row identity: %d", got)
	}
	failure := i95MemoryRequest(t, server, http.MethodPost, rebuild, "{}", 500)
	if failure["ok"] != false || failure["rebuilt"] != nil ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_fts_v3 WHERE memory_id=? AND content=?`, item.ID, item.Content) != 1 {
		t.Fatalf("missing bucket identity committed a replacement index or claimed success: %#v", failure)
	}
	memorySQL(t, m, `DROP VIEW memories; ALTER TABLE retained_memory_sources RENAME TO memories`)
	if after := i95MemoryRequest(t, server, http.MethodGet, state, "", 200); !reflect.DeepEqual(after, prior) {
		t.Fatalf("failed rebuild changed the published index generation: before %#v / after %#v", prior, after)
	}
	if after := i95MemoryRequest(t, server, http.MethodGet, summaries, "", 200); !reflect.DeepEqual(after, nodes) {
		t.Fatalf("failed rebuild rewrote the committed citation or summary identity: %#v", after)
	}
	if retried := i95MemoryRequest(t, server, http.MethodPost, rebuild, "{}", 200); retried["rebuilt"] != true {
		t.Fatalf("restoring the row identity did not permit rebuilding: %#v", retried)
	}
}
