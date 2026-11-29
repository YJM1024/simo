package memory

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	corememory "simo/internal/core/memory"
	"simo/internal/platform/sqlite"
)

func TestIntegrationI95MemoryUpgradePreservesTheHistoricalGraphAndPendingSourceAcrossRetries(t *testing.T) {
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "1")
	path := filepath.Join(t.TempDir(), "archive.db")
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	const module = "memory"
	steps := migrations()
	if err := db.Migrate(t.Context(), module, steps[:2]); err != nil {
		t.Fatal(err)
	}
	m := testModuleOn(t, db)
	memorySQL(t, m, `INSERT INTO entities(id,kind,name,canonical_name,created_at,updated_at) VALUES
		('legacy-root','project','旧渠道项目','旧渠道项目',1,2),
		('legacy-leaf','org','旧供货单位','旧供货单位',1,2)`)
	memorySQL(t, m, `INSERT INTO entity_relations(id,from_entity,to_entity,rel_type,source,confidence,valid_from,valid_to,created_at)
		VALUES('legacy-edge','legacy-root','legacy-leaf','related','canonical',0.8,1,0,1)`)
	memorySQL(t, m, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at)
		VALUES('pre-upgrade-source','legacy','user','请记住交付原件保存在旧渠道项目中。','pending',1)`)

	memorySQL(t, m, `CREATE TRIGGER hold_old_entity BEFORE UPDATE ON entities WHEN OLD.id='legacy-root'
		BEGIN SELECT RAISE(ABORT,'old graph fact still in use'); END`)
	if err := db.Migrate(t.Context(), module, steps); err == nil || !strings.Contains(err.Error(), "old graph fact still in use") {
		t.Fatalf("v3 schema reported success without preserving old entity data: %v", err)
	}
	if version, err := db.CurrentVersion(t.Context(), module); err != nil || version != 2 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM pragma_table_info('entities') WHERE name='entity_class'`) != 0 {
		t.Fatalf("v3 failure left a partial entity schema: %d / %v", version, err)
	}
	memorySQL(t, m, `DROP TRIGGER hold_old_entity`)
	memorySQL(t, m, `CREATE TABLE idx_memory_writeback_job(existing_name_collision TEXT)`)
	if err := db.Migrate(t.Context(), module, steps); err == nil {
		t.Fatal("v5 schema accepted a colliding name for its writeback index")
	}
	if version, err := db.CurrentVersion(t.Context(), module); err != nil || version != 4 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM sqlite_master WHERE name='memory_writeback_audit' OR name='memory_consolidation_jobs'`) != 0 {
		t.Fatalf("failed v5 left a partial maintenance schema: %d / %v", version, err)
	}
	memorySQL(t, m, `DROP TABLE idx_memory_writeback_job`)
	memorySQL(t, m, `CREATE TABLE idx_recall_vectors_kind(existing_name_collision TEXT)`)
	if err := db.Migrate(t.Context(), module, steps); err == nil {
		t.Fatal("v6 schema accepted a colliding name for vector index")
	}
	if version, err := db.CurrentVersion(t.Context(), module); err != nil || version != 5 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM sqlite_master WHERE name='recall_vectors'`) != 0 {
		t.Fatalf("failed v6 left a partial vector schema: %d / %v", version, err)
	}
	memorySQL(t, m, `DROP TABLE idx_recall_vectors_kind`)
	if err := db.Migrate(t.Context(), module, steps[:7]); err != nil {
		t.Fatal(err)
	}
	memorySQL(t, m, `INSERT INTO memories(id,type,owner_agent,fact_key,legacy_scope,legacy_kind,content,source,authority,confidence,status,version,created_at,updated_at)
		VALUES('retained-legacy-fact','semantic','reviewer','warehouse|binding','domain:warehouse','fact','验收凭证原件','user','user_confirmed',0.9,'active',2,10,20);
		INSERT INTO entity_facts(fact_key,subject_entity,predicate,active_memory_id,active_since,updated_at)
		VALUES('warehouse|binding','legacy-root','delivery','retained-legacy-fact',10,20)`)
	memorySQL(t, m, `CREATE TRIGGER retain_old_fact_owner BEFORE UPDATE OF owner_agent ON memories WHEN OLD.id='retained-legacy-fact'
		BEGIN SELECT RAISE(ABORT,'old fact security metadata temporarily read-only'); END`)
	if err := db.Migrate(t.Context(), module, steps); err == nil || !strings.Contains(err.Error(), "old fact security metadata temporarily read-only") {
		t.Fatalf("fact-scope migration claimed success while old ownership could not be preserved: %v", err)
	}
	if version, err := db.CurrentVersion(t.Context(), module); err != nil || version != 7 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM pragma_table_info('memories') WHERE name='fact_subject'`) != 0 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memories WHERE id='retained-legacy-fact' AND owner_agent='reviewer' AND version=2`) != 1 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM entity_facts WHERE active_memory_id='retained-legacy-fact' AND subject_entity='legacy-root'`) != 1 {
		t.Fatalf("failed fact version did not restore the previous scope, slot, or version: %d / %v", version, err)
	}
	memorySQL(t, m, `DROP TRIGGER retain_old_fact_owner`)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if err := reopened.Migrate(t.Context(), module, steps); err != nil {
		t.Fatal(err)
	}
	recovered := testModuleOn(t, reopened)
	server := i95MemoryServer(t, recovered)
	preserved := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/entities/legacy-root/timeline", "", 200)
	if rows := preserved["facts"].([]any); len(rows) != 1 || rows[0].(map[string]any)["activeMemoryId"] != "retained-legacy-fact" ||
		rows[0].(map[string]any)["predicate"] != "delivery" ||
		memoryScalar[int](t, recovered, `SELECT count(*) FROM entity_facts WHERE active_memory_id='retained-legacy-fact' AND legacy_scope='domain:warehouse' AND owner_agent='agent:reviewer'`) != 1 {
		t.Fatalf("after recovery the scoped timeline lost its original active evidence: %#v", preserved)
	}
	graph := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/graph?entityId=legacy-root&depth=2", "", 200)
	if len(graph["nodes"].([]any)) != 2 || len(graph["edges"].([]any)) != 1 ||
		!strings.Contains(mustJSON(graph["edges"]), "legacy-edge") ||
		memoryScalar[string](t, recovered, `SELECT entity_class FROM entities WHERE id='legacy-root'`) != "semantic" ||
		memoryScalar[int](t, recovered, `SELECT count(*) FROM recall_edges WHERE edge_id='legacy-edge' AND direction='forward'`) != 1 {
		t.Fatalf("restarted memory lost the relation or altered its identity: %#v", graph)
	}
	job := i95MemoryRequest(t, server, http.MethodPost, "/api/maintenance/memory/consolidate", `{"sessionId":"legacy"}`, 200)["job"].(map[string]any)
	if job["createdCount"] != float64(1) || !containsJSON(job["sourceMessageIds"].([]any), "pre-upgrade-source") ||
		memoryScalar[int](t, recovered, `SELECT count(*) FROM memory_consolidated_messages WHERE message_id='pre-upgrade-source'`) != 1 {
		t.Fatalf("restart did not resume consolidation from the preserved raw source: %#v", job)
	}
}

func TestIntegrationI95LegacyPreferenceBackfillWritesAllProjectionsOrKeepsTheOldArchive(t *testing.T) {
	ctx := t.Context()
	steps := migrations()
	exemplar, err := sqlite.Open(filepath.Join(t.TempDir(), "legacy-v2-schema.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer exemplar.Close()
	if err := exemplar.Migrate(ctx, "memory", steps[:2]); err != nil {
		t.Fatal(err)
	}
	for _, stage := range []struct{ table, predicate string }{
		{"entities", "NEW.id='ent-domain-formatting'"},
		{"memories", "NEW.id='pref-archived'"},
		{"memory_entities", "NEW.memory_id='pref-archived'"},
		{"conflicts", "NEW.id='existing-conflict'"},
	} {
		t.Run(stage.table, func(t *testing.T) {
			db, err := sqlite.Open(filepath.Join(t.TempDir(), "previous-store.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if err := db.Migrate(t.Context(), "memory", steps[:1]); err != nil {
				t.Fatal(err)
			}
			m := testModuleOn(t, db)
			memorySQL(t, m, `INSERT INTO memory_items(id,kind,scope,content,source,authority,confidence,status,version,importance,refs,created_at,updated_at)
				VALUES('pref-archived','preference','domain:formatting','交付清单附带页码','user','user_confirmed',0.9,'active',3,8,'["old-report"]',3,7),
					('other-item','fact','domain:formatting','存放签收单','user','inferred',0.5,'disputed',1,4,'[]',4,4)`)
			memorySQL(t, m, `INSERT INTO memory_conflicts(id,item_a,item_b,reason,created_at)
				VALUES('existing-conflict','pref-archived','other-item','legacy comparison',5)`)
			// Reuse the persisted v2 declaration as an existing recovery checkpoint.
			var schema string
			if err := exemplar.QueryRow(t.Context(), `SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, stage.table).Scan(&schema); err != nil {
				t.Fatal(err)
			}
			memorySQL(t, m, schema)
			memorySQL(t, m, "CREATE TRIGGER refuse_backfill BEFORE INSERT ON "+stage.table+" WHEN "+stage.predicate+
				" BEGIN SELECT RAISE(ABORT,'temporarily read-only recovered table'); END")
			if err := db.Migrate(t.Context(), "memory", steps); err == nil || !strings.Contains(err.Error(), "temporarily read-only recovered table") {
				t.Fatalf("old archive falsely reported a finished backfill: %v", err)
			}
			if version, err := db.CurrentVersion(t.Context(), "memory"); err != nil || version != 1 ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memory_items WHERE id='pref-archived' AND version=3 AND refs='["old-report"]'`) != 1 ||
				memoryScalar[int](t, m, "SELECT count(*) FROM "+stage.table) != 0 {
				t.Fatalf("failed backfill consumed old evidence or published preliminary projections: version %d / %v", version, err)
			}
			memorySQL(t, m, `DROP TRIGGER refuse_backfill`)
			if err := db.Migrate(t.Context(), "memory", steps); err != nil {
				t.Fatal(err)
			}
			server := i95MemoryServer(t, m)
			receipt := i95MemoryRequest(t, server, http.MethodGet,
				"/api/memory/items?type=norm&subType=preference&scope=domain%3Aformatting", "", 200)
			if receipt["total"] != float64(1) || receipt["items"].([]any)[0].(map[string]any)["id"] != "pref-archived" ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memories WHERE id='pref-archived' AND version=3 AND raw_refs_json='["old-report"]'`) != 1 ||
				memoryScalar[int](t, m, `SELECT count(*) FROM conflicts WHERE id='existing-conflict'`) != 1 ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memory_entities WHERE memory_id='pref-archived' AND entity_id='ent-domain-formatting'`) != 1 ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memory_fts_v3 WHERE memory_id='pref-archived'`) != 1 {
				t.Fatalf("recovered v2 backfill lost old preference identification, sources, dispute, or search: %#v", receipt)
			}
		})
	}
}

func TestIntegrationI95LegacyUpgradeRollsBackDDLForAnInterruptedSchemaRestore(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "partially-restored-archive.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	steps := migrations()
	if err := db.Migrate(ctx, "memory", steps[:1]); err != nil {
		t.Fatal(err)
	}
	m := testModuleOn(t, db)
	// An incomplete restore retained an archive and one preexisting projection column,
	// although the recorded database version still precedes that projection.
	memorySQL(t, m, `INSERT INTO memory_items(id,kind,scope,content,source,authority,confidence,status,version,importance,refs,created_at,updated_at)
		VALUES('retained-fact','fact','domain:dispatch','北区收货记录','user','user_confirmed',0.9,'active',2,6,'["old-manifest"]',10,20)`)
	memorySQL(t, m, `ALTER TABLE memory_candidates ADD COLUMN type TEXT NOT NULL DEFAULT ''`)
	if err := db.Migrate(ctx, "memory", steps); err == nil || !strings.Contains(err.Error(), "duplicate column name: type") {
		t.Fatalf("restored schema incorrectly reported a successful upgrade: %v", err)
	}
	if version, err := db.CurrentVersion(ctx, "memory"); err != nil || version != 1 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM pragma_table_info('memory_item_history') WHERE name='type'`) != 0 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name='memories'`) != 0 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_items WHERE id='retained-fact' AND version=2 AND refs='["old-manifest"]'`) != 1 {
		t.Fatalf("incomplete migration changed its durable old schema or source record: version %d / %v", version, err)
	}
	memorySQL(t, m, `ALTER TABLE memory_candidates DROP COLUMN type`)
	if err := db.Migrate(ctx, "memory", steps); err != nil {
		t.Fatal(err)
	}
	server := i95MemoryServer(t, m)
	list := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items?type=semantic&scope=domain%3Adispatch", "", 200)
	items := list["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != "retained-fact" ||
		items[0].(map[string]any)["version"] != float64(2) ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_fts_v3 WHERE memory_id='retained-fact'`) != 1 {
		t.Fatalf("repair did not upgrade and index the original source exactly once: %#v", list)
	}
}

func TestIntegrationI95FiveTypeFiltersAndLegacyReadSwitchShareTheSameDurableItems(t *testing.T) {
	t.Setenv("SIMO_MEMORY_V3", "on")
	m, db := newTestMemoryWithDB(t)
	server := i95MemoryServer(t, m)
	const scope = "domain:catalog"
	expected := map[string]struct {
		id    string
		layer int
	}{}
	for _, kind := range []struct {
		name, label string
		layer       int
	}{
		{"scene", "签收现场", 0}, {"semantic", "签收锚点", 1}, {"norm", "签收规则", 1},
		{"procedural", "签收流程", 2}, {"working", "签收进展", 0},
	} {
		candidate := corememory.Candidate{Scope: scope, Type: kind.name, Content: kind.label}
		if kind.name == "procedural" {
			// Old callers still send Kind alongside an explicit domain fact key.
			candidate.Type, candidate.Kind, candidate.FactKey = "", corememory.KindExperience, "catalog|receiving-procedure"
		}
		item := contractSubmit(t, m, candidate, "accepted")
		expected[kind.name] = struct {
			id    string
			layer int
		}{item.ID, kind.layer}
	}
	contractSubmit(t, m, corememory.Candidate{Scope: "domain:other-catalog", Type: "scene", Content: "独立签收现场"}, "accepted")
	const oldPath = "/api/memory/items?scope=domain%3Acatalog"
	assertTyped := func(t *testing.T, reply map[string]any, typ string) {
		t.Helper()
		rows := reply["items"].([]any)
		want := expected[typ]
		if reply["total"] != float64(1) || len(rows) != 1 || rows[0].(map[string]any)["id"] != want.id ||
			rows[0].(map[string]any)["type"] != typ || rows[0].(map[string]any)["layer"] != float64(want.layer) {
			t.Fatalf("filter or scope returned a different durable item: %s %#v", typ, reply)
		}
	}
	for typ := range expected {
		assertTyped(t, i95MemoryRequest(t, server, http.MethodGet, oldPath+"&type="+typ, "", 200), typ)
	}
	if before := i95MemoryRequest(t, server, http.MethodGet, oldPath, "", 200); before["total"] != float64(5) {
		t.Fatalf("compatibility path lost an item before toggling read model: %#v", before)
	}
	server.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SIMO_MEMORY_V3", "off")
	reopened, err := sqlite.Open(db.Path())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	legacy := testModuleOn(t, reopened)
	fallback := i95MemoryServer(t, legacy)
	if status := i95MemoryRequest(t, fallback, http.MethodGet, "/api/memory/maintenance", "", 200); status["readModel"] != "legacy" {
		t.Fatalf("restarted module ignored desktop compatibility mode: %#v", status)
	}
	legacyList := i95MemoryRequest(t, fallback, http.MethodGet, oldPath, "", 200)
	identities := map[string]bool{}
	for _, row := range legacyList["items"].([]any) {
		item := row.(map[string]any)
		if item["type"] != nil || item["scope"] != scope {
			t.Fatalf("legacy projection added private or V3-only fields: %#v", item)
		}
		identities[fmt.Sprint(item["id"])] = true
	}
	for typ, original := range expected {
		if !identities[original.id] {
			t.Fatalf("legacy restart lost the %s item %s", typ, original.id)
		}
		assertTyped(t, i95MemoryRequest(t, fallback, http.MethodGet, oldPath+"&type="+typ, "", 200), typ)
	}
}
