package memory

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestIntegrationRecallSeedRollsBackAcrossEntityAndMemoryWritesAndCanRetry(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "on")
	m := newTestMemory(t)
	const endpoint = "/api/debug/recall/seed"
	const previous = `{"entities":[{"id":"project","name":"Old Project","aliases":["old alias"]}],
		"memoryItems":[{"id":"mem","content":"old evidence","entityRefs":["project"]}]}`
	const updated = `{"entities":[{"id":"project","name":"New Project","aliases":["new alias"]},{"id":"team","name":"Team"}],
		"relations":[{"id":"rel","from_entity":"project","to_entity":"team","rel_type":"related"}],
		"memoryItems":[{"id":"mem","content":"new evidence","version":2,"entityRefs":["team"]}]}`
	memoryJSON(t, m, http.MethodPost, endpoint, previous, http.StatusOK)
	memorySQL(t, m, `CREATE TRIGGER reject_seed_binding BEFORE INSERT ON memory_item_entities
		WHEN NEW.item_id='mem' AND NEW.item_version=2
		BEGIN SELECT RAISE(ABORT,'controlled binding failure'); END`)

	failed := memoryJSON(t, m, http.MethodPost, endpoint, updated, http.StatusInternalServerError)
	detail, _ := failed["error"].(map[string]any)
	message, _ := detail["message"].(string)
	if failed["ok"] != false || detail["code"] != "internal" || !strings.Contains(message, "controlled binding failure") {
		t.Fatalf("base failure receipt %#v", failed)
	}
	if got := memoryScalar[string](t, m, `SELECT name FROM entities WHERE id='project'`); got != "Old Project" {
		t.Fatalf("upserted entity survived rollback: %q", got)
	}
	if got := memoryScalar[string](t, m, `SELECT name FROM recall_entity_fts WHERE entity_id='project'`); got != "Old Project" {
		t.Fatalf("replaced entity FTS survived rollback: %q", got)
	}
	if got := memoryScalar[int](t, m, `SELECT COUNT(*) FROM recall_aliases WHERE alias='new alias' AND entity_id='project'`); got != 0 {
		t.Fatalf("new alias survived rollback: %d", got)
	}
	if got := memoryScalar[int](t, m, `SELECT COUNT(*) FROM recall_edges WHERE edge_id='rel'`); got != 0 {
		t.Fatalf("new edges survived rollback: %d", got)
	}
	if got := memoryScalar[int](t, m, `SELECT COUNT(*) FROM entity_relations WHERE id='rel'`); got != 0 {
		t.Fatalf("new canonical relation survived rollback: %d", got)
	}
	if got := memoryScalar[string](t, m, `SELECT content FROM memories WHERE id='mem'`); got != "old evidence" {
		t.Fatalf("upserted memory survived rollback: %q", got)
	}
	if got := memoryScalar[string](t, m, `SELECT content FROM memory_fts_v3 WHERE memory_id='mem'`); got != "old evidence" {
		t.Fatalf("replaced memory FTS survived rollback: %q", got)
	}
	if got := memoryScalar[string](t, m, `SELECT entity_id FROM memory_entities WHERE memory_id='mem'`); got != "project" {
		t.Fatalf("prior entity binding was lost: %q", got)
	}

	memorySQL(t, m, `DROP TRIGGER reject_seed_binding`)
	for attempt := 1; attempt <= 2; attempt++ {
		got := memoryJSON(t, m, http.MethodPost, endpoint, updated, http.StatusOK)
		vectors, _ := got["vectors"].(map[string]any)
		if got["ok"] != true || got["warnings"] != nil || vectors["documents"] != float64(3) {
			t.Fatalf("successful retry %d receipt %#v", attempt, got)
		}
	}
	if got := memoryScalar[int](t, m, `SELECT COUNT(*) FROM recall_edges WHERE edge_id='rel'`); got != 2 {
		t.Fatalf("retried relation should have one edge per direction: %d", got)
	}
	if got := memoryScalar[string](t, m, `SELECT entity_id FROM memory_entities WHERE memory_id='mem'`); got != "team" {
		t.Fatalf("retry did not replace the current entity binding: %q", got)
	}
	if got := memoryScalar[int](t, m, `SELECT COUNT(*) FROM memory_item_entities WHERE item_id='mem' AND
		((item_version=1 AND entity_id='project') OR (item_version=2 AND entity_id='team'))`); got != 2 {
		t.Fatalf("retry should preserve the old version and add the new one once: %d", got)
	}
}

func TestIntegrationRecallSeedKeepsImportAndPriorVectorIndexAfterFailedRefresh(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "on")
	m := newTestMemory(t)
	const seedEndpoint = "/api/debug/recall/seed"
	const rebuildEndpoint = "/api/debug/recall/rebuild"
	memoryJSON(t, m, http.MethodPost, seedEndpoint, `{"memoryItems":[{"id":"old","content":"灰鹭"}]}`, http.StatusOK)
	memorySQL(t, m, `CREATE TRIGGER reject_vector_refresh BEFORE INSERT ON recall_vectors
		BEGIN SELECT RAISE(ABORT,'controlled vector refresh failure'); END`)

	const imported = `{"memoryItems":[{"id":"new","content":"蓝鹭"}]}`
	got := memoryJSON(t, m, http.MethodPost, seedEndpoint, imported, http.StatusOK)
	want := map[string]any{"ok": true, "vectors": nil, "warnings": []any{"vector_unavailable"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("successful import with degraded vector refresh: %#v", got)
	}
	if got := memoryScalar[string](t, m, `SELECT content FROM memory_fts_v3 WHERE memory_id='new'`); got != "蓝鹭" {
		t.Fatalf("committed import should be present in FTS: %q", got)
	}
	failed := memoryJSON(t, m, http.MethodPost, rebuildEndpoint, `{}`, http.StatusInternalServerError)
	if failed["ok"] != false || failed["vectors"] != nil {
		t.Fatalf("standalone rebuild should report failure: %#v", failed)
	}
	if got := memoryScalar[string](t, m, `SELECT ref_id FROM recall_vectors WHERE kind='memory'`); got != "old" {
		t.Fatalf("failed refresh should preserve the prior vector document: %q", got)
	}
	if got := memoryScalar[int](t, m, `SELECT COUNT(*) FROM recall_vectors`); got != 1 {
		t.Fatalf("failed refresh should leave only the prior vector document: %d", got)
	}
	if got := memoryScalar[string](t, m, `SELECT term FROM recall_vector_terms`); got != "2:灰鹭" {
		t.Fatalf("failed refresh should preserve prior vector terms: %q", got)
	}

	memorySQL(t, m, `DROP TRIGGER reject_vector_refresh`)
	got = memoryJSON(t, m, http.MethodPost, rebuildEndpoint, `{}`, http.StatusOK)
	vectors, _ := got["vectors"].(map[string]any)
	if got["ok"] != true || vectors["documents"] != float64(2) || vectors["terms"] != float64(2) {
		t.Fatalf("recovered vector build without reimport: %#v", got)
	}
	if got := memoryScalar[int](t, m, `SELECT COUNT(*) FROM recall_vectors WHERE kind='memory' AND ref_id='new'`); got != 1 {
		t.Fatalf("recovered index should contain the new memory vector: %d", got)
	}
}
