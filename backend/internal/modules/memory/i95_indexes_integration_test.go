package memory

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	corememory "simo/internal/core/memory"
)

func TestIntegrationI95MemoryRebuildKeepsCompleteGenerationAcrossIndexWriteFailures(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const endpoint = "/api/debug/recall/rebuild"
	seed := `{"entities":[{"id":"warehouse","name":"仓库"},{"id":"driver","name":"司机"}],
		"relations":[{"id":"link","from_entity":"warehouse","to_entity":"driver","rel_type":"related","source_item":"shipment","source_version":1}],
		"memoryItems":[{"id":"shipment","content":"旧交付清单","entityRefs":["warehouse"]}]}`
	i95MemoryRequest(t, server, http.MethodPost, "/api/debug/recall/seed", seed, http.StatusOK)
	contractSubmit(t, m, corememory.Candidate{Content: "旧签收证据", EntityRefs: []string{"driver"}}, "accepted")
	i95MemoryRequest(t, server, http.MethodPost, endpoint, `{}`, http.StatusOK)
	memorySQL(t, m, `UPDATE recall_meta SET updated_at=42 WHERE key='rebuilt_at'`)
	memorySQL(t, m, `UPDATE memories SET content='新交付清单' WHERE id='shipment'`)
	oldVector := memoryScalar[string](t, m, `SELECT vector_json FROM recall_vectors WHERE kind='memory' AND ref_id='shipment'`)
	assertOldGeneration := func(t *testing.T) {
		t.Helper()
		if stamp := memoryScalar[int](t, m, `SELECT updated_at FROM recall_meta WHERE key='rebuilt_at'`); stamp != 42 ||
			memoryScalar[string](t, m, `SELECT vector_json FROM recall_vectors WHERE kind='memory' AND ref_id='shipment'`) != oldVector ||
			memoryScalar[string](t, m, `SELECT content FROM memory_fts_v3 WHERE memory_id='shipment'`) != "旧交付清单" ||
			memoryScalar[int](t, m, `SELECT count(*) FROM recall_edges WHERE edge_id='link' AND source_item='shipment' AND source_version=1`) != 2 {
			t.Fatalf("failed rebuild modified an existing index generation, stamp %d", stamp)
		}
	}
	for _, table := range []string{"recall_aliases", "recall_edges", "pyramid_nodes", "recall_vector_terms", "recall_meta"} {
		t.Run(table, func(t *testing.T) {
			memorySQL(t, m, fmt.Sprintf(`CREATE TRIGGER stop_rebuild BEFORE INSERT ON %s BEGIN SELECT RAISE(ABORT,'protected generation'); END`, table))
			failed := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{}`, http.StatusInternalServerError)
			if failed["ok"] != false || failed["vectors"] != nil || failed["rebuilt"] != nil {
				t.Fatalf("partial generation was published: %#v", failed)
			}
			assertOldGeneration(t)
			memorySQL(t, m, `DROP TRIGGER stop_rebuild`)
		})
	}
	for _, stage := range []struct{ table, column string }{
		{"entities", "aliases_json"}, {"memory_entities", "memory_id"}, {"pyramid_nodes", "config_version"},
		{"entity_relations", "id"},
	} {
		t.Run(stage.table+" read unavailable", func(t *testing.T) {
			memorySQL(t, m, fmt.Sprintf(`ALTER TABLE %s RENAME COLUMN %s TO unavailable_generation`, stage.table, stage.column))
			got := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{}`, 500)
			if got["ok"] != false || got["rebuilt"] != nil {
				t.Fatalf("failed reader published a new generation: %#v", got)
			}
			memorySQL(t, m, fmt.Sprintf(`ALTER TABLE %s RENAME COLUMN unavailable_generation TO %s`, stage.table, stage.column))
			assertOldGeneration(t)
		})
	}
	{
		// A relation may have been archived after the last index generation.
		// Its unreadable legacy provenance must block maintenance before publishing.
		memorySQL(t, m, `INSERT INTO entity_relations(id,from_entity,to_entity,rel_type,source,confidence,valid_from,valid_to,created_at)
			VALUES('unindexed-tail','warehouse','driver','cooperative','canonical',0.8,1,0,1);
			ALTER TABLE entity_relations RENAME TO retained_relation_archive;
			CREATE VIEW entity_relations AS SELECT * FROM retained_relation_archive
			WHERE CASE WHEN id='unindexed-tail' THEN json_extract('unreadable legacy relation','$.verified') ELSE 1 END`)
		failed := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{}`, 500)
		if failed["ok"] != false || failed["rebuilt"] != nil || failed["edges"] != nil {
			t.Fatalf("malformed unindexed relation was reported as a successful edge census: %#v", failed)
		}
		memorySQL(t, m, `DROP VIEW entity_relations; ALTER TABLE retained_relation_archive RENAME TO entity_relations`)
		if memoryScalar[int](t, m, `SELECT count(*) FROM entity_relations WHERE id='unindexed-tail'`) != 1 ||
			memoryScalar[int](t, m, `SELECT count(*) FROM recall_edges WHERE edge_id='unindexed-tail'`) != 0 {
			t.Fatal("failed rebuild modified the newly archived source or indexed it only partially")
		}
		assertOldGeneration(t)
	}
	for _, fault := range []struct{ name, unreadable string }{
		{"unsigned identity", "NULL"},
		{"malformed canonical metadata", "json_extract('damaged stored alias','$.name')"},
	} {
		t.Run(fault.name, func(t *testing.T) {
			memorySQL(t, m, `ALTER TABLE entities RENAME TO retained_entities`)
			memorySQL(t, m, fmt.Sprintf(`CREATE VIEW entities AS SELECT id,status,canonical_name,aliases_json,
				CASE WHEN id='warehouse' THEN %s ELSE name END AS name FROM retained_entities`, fault.unreadable))
			failed := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{}`, 500)
			if failed["ok"] != false || failed["rebuilt"] != nil || failed["vectors"] != nil {
				t.Fatalf("unreadable entity data published a partial index: %#v", failed)
			}
			memorySQL(t, m, `DROP VIEW entities; ALTER TABLE retained_entities RENAME TO entities`)
			assertOldGeneration(t)
		})
	}
	t.Run("text index refuses new content after deleting old generation", func(t *testing.T) {
		memorySQL(t, m, `ALTER TABLE recall_entity_fts RENAME TO retained_entity_fts`)
		memorySQL(t, m, `CREATE VIEW recall_entity_fts AS SELECT entity_id,name,aliases FROM retained_entity_fts;
			CREATE TRIGGER clear_entity_fts INSTEAD OF DELETE ON recall_entity_fts BEGIN
				DELETE FROM retained_entity_fts WHERE entity_id=OLD.entity_id;
			END;
			CREATE TRIGGER reject_entity_fts INSTEAD OF INSERT ON recall_entity_fts BEGIN
				SELECT RAISE(ABORT,'entity text index volume unavailable');
			END`)
		failed := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{}`, 500)
		if failed["ok"] != false || failed["rebuilt"] != nil ||
			memoryScalar[int](t, m, `SELECT count(*) FROM retained_entity_fts WHERE entity_id IN ('driver','warehouse')`) != 2 {
			t.Fatalf("rebuild removed active text search evidence before commit: %#v", failed)
		}
		memorySQL(t, m, `DROP VIEW recall_entity_fts; ALTER TABLE retained_entity_fts RENAME TO recall_entity_fts`)
		assertOldGeneration(t)
	})
	const pyramid = "/api/memory/pyramid?entityId=ent-global&view=what_is&level=4"
	previousSummary := i95MemoryRequest(t, server, http.MethodGet, pyramid, "", 200)
	if len(previousSummary["nodes"].([]any)) != 1 {
		t.Fatalf("fixture did not publish a summary generation: %#v", previousSummary)
	}
	memorySQL(t, m, `ALTER TABLE entities RENAME COLUMN kind TO retained_kind;
		ALTER TABLE entities ADD COLUMN kind TEXT GENERATED ALWAYS AS (
			CASE WHEN id='driver' THEN json_extract('unreadable source category','$.kind') ELSE retained_kind END
		) VIRTUAL`)
	if failed := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{}`, 500); failed["rebuilt"] != nil || failed["vectors"] != nil {
		t.Fatalf("a partially readable bucket produced a published generation: %#v", failed)
	}
	memorySQL(t, m, `ALTER TABLE entities DROP COLUMN kind; ALTER TABLE entities RENAME COLUMN retained_kind TO kind`)
	if current := i95MemoryRequest(t, server, http.MethodGet, pyramid, "", 200); !reflect.DeepEqual(current, previousSummary) {
		t.Fatalf("source category failure replaced a published summary: %#v", current)
	}
	assertOldGeneration(t)
	for _, fault := range []struct{ name, unreadable string }{
		{"missing prior node identity", "NULL"},
		{"unreadable prior node identity", "json_extract('damaged summary identity','$.id')"},
	} {
		t.Run(fault.name, func(t *testing.T) {
			memorySQL(t, m, `ALTER TABLE pyramid_nodes RENAME TO prior_pyramid_nodes`)
			memorySQL(t, m, fmt.Sprintf(`CREATE VIEW pyramid_nodes AS SELECT config_version,status,
				CASE WHEN id=(SELECT id FROM prior_pyramid_nodes
					WHERE config_version LIKE 'sources:v1:0:%%' ORDER BY config_version DESC,id DESC LIMIT 1)
					THEN %s ELSE id END AS id
				FROM prior_pyramid_nodes INDEXED BY idx_pyramid_generation`, fault.unreadable))
			failed := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{}`, 500)
			if failed["ok"] != false || failed["vectors"] != nil || failed["rebuilt"] != nil {
				t.Fatalf("unreadable prior summary identity acknowledged a partial rebuild: %#v", failed)
			}
			memorySQL(t, m, `DROP VIEW pyramid_nodes; ALTER TABLE prior_pyramid_nodes RENAME TO pyramid_nodes`)
			if current := i95MemoryRequest(t, server, http.MethodGet, pyramid, "", 200); !reflect.DeepEqual(current, previousSummary) {
				t.Fatalf("maintenance rewrote committed citation nodes despite failure: %#v", current)
			}
			assertOldGeneration(t)
		})
	}
	memorySQL(t, m, `CREATE TABLE rebuild_registry(id INTEGER PRIMARY KEY);
		CREATE TABLE rebuild_guard(id INTEGER REFERENCES rebuild_registry(id) DEFERRABLE INITIALLY DEFERRED);
		CREATE TRIGGER stop_rebuild_commit AFTER INSERT ON recall_meta WHEN NEW.key='rebuilt_at'
		BEGIN INSERT INTO rebuild_guard VALUES(1); END`)
	if fail := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{}`, 500); fail["rebuilt"] != nil || fail["vectors"] != nil {
		t.Fatalf("failed commit acknowledged an unpublished generation: %#v", fail)
	}
	assertOldGeneration(t)
	if guards := memoryScalar[int](t, m, `SELECT count(*) FROM rebuild_guard`); guards != 0 {
		t.Fatalf("uncommitted rebuild left %d deferred rows", guards)
	}
	memorySQL(t, m, `DROP TRIGGER stop_rebuild_commit`)
	got := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{}`, http.StatusOK)
	if got["rebuilt"] != true || memoryScalar[int](t, m, `SELECT updated_at FROM recall_meta WHERE key='rebuilt_at'`) <= 42 ||
		memoryScalar[string](t, m, `SELECT content FROM memory_fts_v3 WHERE memory_id='shipment'`) != "新交付清单" {
		t.Fatalf("successful rebuild did not commit the new generation: %#v", got)
	}
}

func TestIntegrationI95SeedRollsBackEachLinkAndKeptIndexesRespondAfterRecovery(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	for _, failure := range []struct{ table, operation, condition string }{
		{"entities", "INSERT", "NEW.id='right'"}, {"recall_aliases", "INSERT", "NEW.alias='provided alias'"},
		{"entity_relations", "INSERT", "NEW.id='edge'"}, {"recall_edges", "INSERT", "NEW.direction='forward'"},
		{"memory_entities", "INSERT", "NEW.entity_id='right'"}, {"memory_entities", "INSERT", "NEW.entity_id='right-staging'"},
		{"memory_entities", "DELETE", "OLD.memory_id='old'"},
	} {
		t.Run(failure.operation+" "+failure.table+" "+failure.condition, func(t *testing.T) {
			m := newTestMemory(t)
			server := i95MemoryServer(t, m)
			const endpoint = "/api/debug/recall/seed"
			i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"entities":[{"id":"left","name":"Original"}],"memoryItems":[{"id":"old","content":"原交付表","entityRefs":["left"]}]}`, 200)
			memorySQL(t, m, fmt.Sprintf(`CREATE TRIGGER reject_import BEFORE %s ON %s WHEN %s BEGIN SELECT RAISE(ABORT,'controlled import failure'); END`, failure.operation, failure.table, failure.condition))
			const payload = `{"entities":[{"id":"left","name":"Changed","aliases":["Provided Alias",""]},{"id":"right","name":"Neighbor"},{"id":"right-staging","name":"Other reference"},{"id":""}],
				"relations":[{"id":"edge","from_entity":"left","to_entity":"right","rel_type":"related","source_item":"replacement","source_version":1}],
				"memory_items":[{"id":"old","content":"原交付表加注","version":2,"entityRefs":["left"]},
					{"id":"replacement","content":"新版交付表","entityRefs":["right-staging"],"entity_refs":["right"]},{}]}`
			failed := i95MemoryRequest(t, server, http.MethodPost, endpoint, payload, 500)
			if failed["ok"] != false || !strings.Contains(fmt.Sprint(failed["error"]), "controlled import failure") || failed["vectors"] != nil {
				t.Fatalf("broken import reported success: %#v", failed)
			}
			if name := memoryScalar[string](t, m, `SELECT name FROM entities WHERE id='left'`); name != "Original" ||
				memoryScalar[int](t, m, `SELECT count(*) FROM entity_relations WHERE id='edge'`) != 0 ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memories WHERE id='replacement'`) != 0 ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memories WHERE id='old' AND version=1 AND content='原交付表'`) != 1 ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memory_entities WHERE memory_id='old' AND entity_id='left'`) != 1 ||
				memoryScalar[int](t, m, `SELECT count(*) FROM recall_vectors WHERE ref_id='old'`) != 1 {
				t.Fatalf("broken import changed existing evidence or vectors: original entity %q", name)
			}
			memorySQL(t, m, `DROP TRIGGER reject_import`)
			before := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{`, 400)
			if before["ok"] != false || before["vectors"] != nil {
				t.Fatalf("invalid JSON did not return an invalid import receipt: %#v", before)
			}
			got := i95MemoryRequest(t, server, http.MethodPost, endpoint, payload, 200)
			if got["ok"] != true || got["vectors"] == nil ||
				memoryScalar[int](t, m, `SELECT count(*) FROM recall_edges WHERE edge_id='edge' AND source_item='replacement'`) != 2 ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memory_entities WHERE entity_id='right' AND memory_id='replacement'`) != 1 {
				t.Fatalf("successful retry omitted bindings or cited edge pair: %#v", got)
			}
		})
	}
}

func TestIntegrationI95SeedRollsBackFTSReplacementAcrossBothIndexSources(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	for _, stage := range []struct{ table, key, field, id, original string }{
		{"recall_entity_fts", "entity_id", "name", "depot", "Original Depot"},
		{"memory_fts_v3", "memory_id", "content", "manifest", "original dispatch certificate"},
	} {
		t.Run(stage.table, func(t *testing.T) {
			m := newTestMemory(t)
			server := i95MemoryServer(t, m)
			const route = "/api/debug/recall/seed"
			const first = `{"entities":[{"id":"depot","name":"Original Depot"}],
				"memoryItems":[{"id":"manifest","content":"original dispatch certificate","entityRefs":["depot"]}]}`
			const replacement = `{"entities":[{"id":"depot","name":"Revised Depot"}],
				"memoryItems":[{"id":"manifest","content":"revised dispatch certificate","entityRefs":["depot"]}]}`
			i95MemoryRequest(t, server, http.MethodPost, route, first, 200)
			oldVector := memoryScalar[string](t, m, `SELECT vector_json FROM recall_vectors WHERE ref_id='manifest'`)
			memorySQL(t, m, `ALTER TABLE `+stage.table+` RENAME TO prior_fts`)
			i95MemoryRequest(t, server, http.MethodPost, route, replacement, 500)
			memorySQL(t, m, `CREATE VIEW `+stage.table+` AS SELECT * FROM prior_fts`)
			memorySQL(t, m, fmt.Sprintf(`CREATE TRIGGER permit_index_delete INSTEAD OF DELETE ON %s
				BEGIN DELETE FROM prior_fts WHERE %s=OLD.%s; END`, stage.table, stage.key, stage.key))
			memorySQL(t, m, `CREATE TRIGGER stop_index_insert INSTEAD OF INSERT ON `+stage.table+
				` BEGIN SELECT RAISE(ABORT,'replacement index is read-only'); END`)
			failed := i95MemoryRequest(t, server, http.MethodPost, route, replacement, 500)
			if failed["vectors"] != nil || !strings.Contains(mustJSON(failed["error"]), "replacement index is read-only") ||
				memoryScalar[string](t, m, `SELECT content FROM memories WHERE id='manifest'`) != "original dispatch certificate" ||
				memoryScalar[string](t, m, `SELECT name FROM entities WHERE id='depot'`) != "Original Depot" ||
				memoryScalar[string](t, m, `SELECT vector_json FROM recall_vectors WHERE ref_id='manifest'`) != oldVector ||
				memoryScalar[string](t, m, fmt.Sprintf("SELECT %s FROM prior_fts WHERE %s=?", stage.field, stage.key), stage.id) != stage.original {
				t.Fatalf("rejected import changed old testimony, alias or index: %#v", failed)
			}
			memorySQL(t, m, `DROP VIEW `+stage.table+`; ALTER TABLE prior_fts RENAME TO `+stage.table)
			i95MemoryRequest(t, server, http.MethodPost, route, replacement, 200)
			if result := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/recall?q=revised+dispatch+certificate", "", 200); len(result["items"].([]any)) != 1 ||
				result["items"].([]any)[0].(map[string]any)["content"] != "revised dispatch certificate" {
				t.Fatalf("successful retry did not publish the replacement's indexed evidence: %#v", result)
			}
		})
	}
}

func TestIntegrationI95ShortHistoricalSeedRemainsReadableWithAValidEmptyVectorIndex(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_RECALL_VECTOR", "1")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const seed = "/api/debug/recall/seed"
	report := i95MemoryRequest(t, server, http.MethodPost, seed, `{"memoryItems":[{"id":"short-legacy","content":"签"}]}`, 200)
	vectors, ok := report["vectors"].(map[string]any)
	if !ok || vectors["documents"] != float64(0) || vectors["terms"] != float64(0) || report["warnings"] != nil {
		t.Fatalf("unembeddable single character was reported as an import or rebuild error: %#v", report)
	}
	item := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items/short-legacy", "", 200)["item"].(map[string]any)
	if item["content"] != "签" || !reflect.DeepEqual(item["entityRefs"], []any{}) {
		t.Fatalf("historical item without entity bindings returned a null or fabricated entity list: %#v", item)
	}
	exact := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/recall?q=签", "", 200)
	if choices := exact["items"].([]any); len(choices) != 1 || choices[0].(map[string]any)["itemId"] != "short-legacy" {
		t.Fatalf("working lexical recall suppressed evidence that could not form any vector terms: %#v", exact)
	}
	modern := i95MemoryRequest(t, server, http.MethodPost, seed,
		`{"memoryItems":[{"id":"readable-legacy","content":"签收凭证原件"}]}`, 200)
	if modern["vectors"].(map[string]any)["documents"] != float64(1) ||
		memoryScalar[int](t, m, `SELECT count(*) FROM recall_vectors WHERE ref_id='short-legacy'`) != 0 {
		t.Fatalf("populating the vector index created embeddings that the short legacy item could not support: %#v", modern)
	}
}

func TestIntegrationI95SeedPreservesTheCommittedImportDuringVectorOutage(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_RECALL_VECTOR", "1")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const endpoint = "/api/debug/recall/seed"
	const recall = "/api/memory/recall?q=transshipment&trace=full"
	const summary = "/api/memory/maintenance"
	i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"memoryItems":[{"id":"original","content":"manifest first version"}]}`, 200)
	oldVector := memoryScalar[string](t, m, `SELECT vector_json FROM recall_vectors WHERE ref_id='original'`)
	const payload = `{"entities":[{"id":"terminal","name":"Terminal","aliases":["Receiving Dock"]}],
		"memoryItems":[{"id":"replacement","content":"transshipment paperwork","entityRefs":["terminal"]},
			{"id":"retired","content":"obsolete transshipment paperwork","status":"retracted"}]}`
	for _, stage := range []struct{ table, when string }{
		{"recall_aliases", "NEW.alias='terminal'"},
		{"memories", "NEW.id='replacement'"},
		{"memory_item_entities", "NEW.item_id='replacement'"},
	} {
		t.Run(stage.table, func(t *testing.T) {
			memorySQL(t, m, fmt.Sprintf(`CREATE TRIGGER break_seed BEFORE INSERT ON %s WHEN %s BEGIN SELECT RAISE(ABORT, 'import stage unavailable'); END`, stage.table, stage.when))
			failed := i95MemoryRequest(t, server, http.MethodPost, endpoint, payload, 500)
			if failed["ok"] != false || !strings.Contains(fmt.Sprint(failed["error"]), "import stage unavailable") {
				t.Fatalf("failed base import returned the wrong receipt: %#v", failed)
			}
			if memoryScalar[int](t, m, `SELECT count(*) FROM entities WHERE id='terminal'`) != 0 ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memories WHERE id IN ('replacement','retired')`) != 0 ||
				memoryScalar[string](t, m, `SELECT vector_json FROM recall_vectors WHERE ref_id='original'`) != oldVector {
				t.Fatal("partially failed seed committed side effects or touched the prior vector generation")
			}
			memorySQL(t, m, `DROP TRIGGER break_seed`)
		})
	}
	// A rejected deletion must not hide the already-readable index generation,
	// even though ordinary lexical evidence is committed before vector refresh.
	memorySQL(t, m, `CREATE TRIGGER retain_vector_generation BEFORE DELETE ON recall_vectors
		BEGIN SELECT RAISE(ABORT,'prior vector generation is locked'); END`)
	deleteRefused := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{}`, 200)
	if deleteRefused["ok"] != true || !reflect.DeepEqual(deleteRefused["warnings"], []any{"vector_unavailable"}) ||
		deleteRefused["vectors"] != nil || memoryScalar[string](t, m, `SELECT vector_json FROM recall_vectors WHERE ref_id='original'`) != oldVector {
		t.Fatalf("refused vector deletion erased the only complete prior generation: %#v", deleteRefused)
	}
	memorySQL(t, m, `DROP TRIGGER retain_vector_generation`)
	memorySQL(t, m, `CREATE TRIGGER stop_vector_seed BEFORE INSERT ON recall_vectors WHEN NEW.ref_id='replacement' BEGIN SELECT RAISE(ABORT, 'vector storage unavailable'); END`)
	degraded := i95MemoryRequest(t, server, http.MethodPost, endpoint, payload, 200)
	got := i95MemoryRequest(t, server, http.MethodGet, recall, "", 200)
	if degraded["ok"] != true || degraded["vectors"] != nil || !reflect.DeepEqual(degraded["warnings"], []any{"vector_unavailable"}) ||
		!strings.Contains(mustJSON(got["items"]), "transshipment paperwork") || strings.Contains(mustJSON(got["items"]), "obsolete transshipment") ||
		memoryScalar[string](t, m, `SELECT vector_json FROM recall_vectors WHERE ref_id='original'`) != oldVector ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_item_entities WHERE item_id='replacement' AND item_version=1 AND entity_id='terminal'`) != 1 {
		t.Fatalf("degraded import did not distinguish committed data and preserved vectors: seed %#v, recall %#v", degraded, got)
	}
	memorySQL(t, m, `DROP TRIGGER stop_vector_seed`)
	repaired := i95MemoryRequest(t, server, http.MethodPost, endpoint, payload, 200)
	if repaired["vectors"] == nil || repaired["warnings"] != nil ||
		memoryScalar[int](t, m, `SELECT count(*) FROM recall_vectors WHERE ref_id='replacement'`) != 1 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_entities WHERE memory_id='replacement' AND entity_id='terminal'`) != 1 {
		t.Fatalf("reseed did not restore vectors idempotently: %#v", repaired)
	}
	status := i95MemoryRequest(t, server, http.MethodGet, summary, "", 200)
	for _, held := range []string{"memories", "entities", "recall_vector_terms"} {
		memorySQL(t, m, `ALTER TABLE `+held+` RENAME TO unavailable_vector_input`)
		rebuild := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{}`, 200)
		if rebuild["ok"] != true || rebuild["vectors"] != nil || !reflect.DeepEqual(rebuild["warnings"], []any{"vector_unavailable"}) ||
			memoryScalar[int](t, m, `SELECT count(*) FROM recall_vectors WHERE ref_id='replacement'`) != 1 {
			t.Fatalf("%s outage erased prior vectors or returned a valid empty index: %#v", held, rebuild)
		}
		memorySQL(t, m, `ALTER TABLE unavailable_vector_input RENAME TO `+held)
	}
	for _, bad := range []struct{ table, insert string }{
		{"memories", `INSERT INTO memories(id,type,content,source,authority,confidence,status,created_at,updated_at)
			VALUES(NULL,'semantic','historic row without an ID','conversation','inferred',0.5,'active',3,3)`},
		{"entities", `INSERT INTO entities(id,kind,entity_class,name,canonical_name,status,created_at,updated_at)
			VALUES(NULL,'concept','semantic','unnamed archive','unnamed archive','active',3,3)`},
	} {
		memorySQL(t, m, bad.insert)
		rebuild := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{}`, 200)
		if rebuild["ok"] != true || rebuild["vectors"] != nil || !reflect.DeepEqual(rebuild["warnings"], []any{"vector_unavailable"}) ||
			memoryScalar[int](t, m, `SELECT count(*) FROM recall_vectors WHERE ref_id='replacement'`) != 1 {
			t.Fatalf("an unidentified historical row produced a false partial vector rebuild: %#v", rebuild)
		}
		memorySQL(t, m, `DELETE FROM `+bad.table+` WHERE id IS NULL`)
	}
	memorySQL(t, m, `ALTER TABLE memories RENAME COLUMN content TO retained_content;
		ALTER TABLE memories ADD COLUMN content TEXT GENERATED ALWAYS AS (
			CASE WHEN id='replacement' THEN json_extract('damaged legacy vector source','$.text') ELSE retained_content END
		) VIRTUAL`)
	if failed := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{}`, 200); failed["ok"] != true ||
		failed["vectors"] != nil || !reflect.DeepEqual(failed["warnings"], []any{"vector_unavailable"}) ||
		memoryScalar[int](t, m, `SELECT count(*) FROM recall_vectors WHERE ref_id='replacement'`) != 1 {
		t.Fatalf("native vector source cursor published a partial new generation: %#v", failed)
	}
	memorySQL(t, m, `ALTER TABLE memories DROP COLUMN content; ALTER TABLE memories RENAME COLUMN retained_content TO content`)
	memorySQL(t, m, `ALTER TABLE recall_meta RENAME TO delayed_index_meta`)
	if fail := i95MemoryRequest(t, server, http.MethodGet, summary, "", 500); fail["ok"] != false || fail["items"] != nil {
		t.Fatalf("maintenance reported an incomplete generation: %#v", fail)
	}
	memorySQL(t, m, `ALTER TABLE delayed_index_meta RENAME TO recall_meta`)
	if got := i95MemoryRequest(t, server, http.MethodGet, summary, "", 200); !reflect.DeepEqual(got, status) {
		t.Fatalf("recovered maintenance status changed generation: before %#v, after %#v", status, got)
	}
}

func TestIntegrationI95RecallDegradesOnInvalidVectorRowsAndRestoresRealRanking(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_RECALL_VECTOR", "1")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	marker := "calibration"
	unrelated := contractSubmit(t, m, corememory.Candidate{Content: "物流原件审计清单", Scope: "global"}, "accepted")
	for _, c := range []corememory.Candidate{
		{Content: marker + " anchor", Scope: "global", EntityRefs: []string{"ent-anchor"}},
		{Content: marker + " sibling", Scope: "domain:session-other", Sensitivity: "sensitive", OwnerAgent: "agent:other", EntityRefs: []string{"ent-hidden"}},
	} {
		contractSubmit(t, m, c, "accepted")
	}
	i95MemoryRequest(t, server, http.MethodPost, "/api/debug/recall/rebuild", `{}`, 200)
	uri := "/api/memory/recall?q=" + marker + "&sessionId=mine&agentId=agent:simo&trace=full"
	check := func(expectVector bool) {
		t.Helper()
		result := i95MemoryRequest(t, server, http.MethodGet, uri, "", 200)
		warnings := result["warnings"].([]any)
		items := result["items"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["content"] != marker+" anchor" || containsJSON(warnings, "vector_used") != expectVector || containsJSON(warnings, "vector_unavailable") == expectVector {
			t.Fatalf("vector availability or scope changed keyword fallback: %#v", result)
		}
	}
	check(true)
	memorySQL(t, m, `ALTER TABLE recall_vectors RENAME TO retained_vector_documents`)
	memorySQL(t, m, fmt.Sprintf(`CREATE VIEW recall_vectors AS SELECT kind,ref_id,norm,
		CASE WHEN ref_id='%s' THEN json_extract('damaged vector document','$.body') ELSE vector_json END AS vector_json
		FROM retained_vector_documents`, unrelated.ID))
	check(false)
	memorySQL(t, m, `DROP VIEW recall_vectors; ALTER TABLE retained_vector_documents RENAME TO recall_vectors`)
	check(true)
	memorySQL(t, m, `ALTER TABLE recall_vector_terms RENAME TO retained_vector_terms;
		CREATE VIEW recall_vector_terms AS SELECT term,
			CASE WHEN term='2:ca' THEN json_extract('damaged vector dictionary','$.df') ELSE df END AS df
		FROM retained_vector_terms`)
	check(false)
	memorySQL(t, m, `DROP VIEW recall_vector_terms; ALTER TABLE retained_vector_terms RENAME TO recall_vector_terms`)
	check(true)
	for _, corruption := range []string{
		`UPDATE recall_vector_terms SET df='bad count' WHERE term='2:ca'`,
		`UPDATE recall_vectors SET norm='bad magnitude'`,
		`UPDATE recall_vectors SET vector_json='broken persisted document'`,
		`DELETE FROM recall_vectors`,
	} {
		memorySQL(t, m, corruption)
		check(false)
		i95MemoryRequest(t, server, http.MethodPost, "/api/debug/recall/rebuild", `{}`, 200)
		check(true)
	}
	for _, unavailable := range []struct{ table, column string }{
		{"recall_vector_terms", "term"}, {"recall_vectors", "vector_json"},
	} {
		memorySQL(t, m, fmt.Sprintf(`ALTER TABLE %s RENAME COLUMN %s TO vector_unavailable`, unavailable.table, unavailable.column))
		check(false)
		memorySQL(t, m, fmt.Sprintf(`ALTER TABLE %s RENAME COLUMN vector_unavailable TO %s`, unavailable.table, unavailable.column))
		check(true)
	}
	// A non-matching query has a valid empty result while the index remains healthy.
	miss := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/recall?q=佐佐&sessionId=mine", "", 200)
	if !reflect.DeepEqual(miss["items"], []any{}) || containsJSON(miss["warnings"].([]any), "vector_unavailable") {
		t.Fatalf("valid empty query is indistinguishable from a corrupt index: %#v", miss)
	}
}
