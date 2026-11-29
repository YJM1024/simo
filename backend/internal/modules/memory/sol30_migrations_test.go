package memory

import (
	"errors"
	"regexp"
	"testing"

	"simo/internal/platform/sqlite"
)

func TestUnitSol30MemoryUpgradeBackfillsOnlyProcessedSources(t *testing.T) {
	var upgrade sqlite.Migration
	for _, step := range (&Module{}).Migrations() {
		if step.Version == 7 {
			upgrade = step
			break
		}
	}
	if upgrade.Up == nil {
		t.Fatal("missing legacy provenance and consolidation identity migration")
	}
	for _, tc := range []struct {
		name          string
		failOnDeindex bool
	}{
		{name: "backfills finished batches"},
		{name: "index failure is returned before backfill", failOnDeindex: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, mock := sol30MockTx(t)
			const deindex = "DELETE FROM memory_fts_v3 WHERE memory_id IN (SELECT id FROM memories WHERE status='retracted')"
			sol30Exec(mock, "WHERE canonical_missing=1 AND raw_refs_json='[]' AND EXISTS")
			sol30Exec(mock, "WHERE EXISTS (SELECT 1 FROM memory_items i WHERE i.id=memories.id AND i.status IN ('disputed','retracted'))")
			if tc.failOnDeindex {
				failed := errors.New("FTS index unavailable")
				mock.ExpectExec(regexp.QuoteMeta(deindex)).WillReturnError(failed)
				if err := upgrade.Up(t.Context(), tx); !errors.Is(err, failed) {
					t.Fatalf("legacy upgrade failure %v", err)
				}
				return
			}

			sol30Exec(mock, deindex)
			sol30Exec(mock, "UPDATE pyramid_nodes SET status='stale'")
			sol30Exec(mock, "CREATE INDEX IF NOT EXISTS idx_memory_entity_lookup ON memory_entities(entity_id,memory_id)")
			sol30Exec(mock, "CREATE INDEX IF NOT EXISTS idx_memory_scope_status ON memories(legacy_scope,status)")
			sol30Exec(mock, "CREATE INDEX IF NOT EXISTS idx_pyramid_generation ON pyramid_nodes(config_version,status)")
			sol30Exec(mock, "CREATE TABLE memory_consolidated_messages (message_id TEXT PRIMARY KEY,job_id TEXT NOT NULL)")
			sol30Exec(mock, "INSERT OR IGNORE INTO memory_consolidated_messages(message_id,job_id) SELECT src.value,j.id FROM memory_consolidation_jobs j,json_each(j.source_json) src WHERE j.status IN ('done','partial')")
			if err := upgrade.Up(t.Context(), tx); err != nil {
				t.Fatalf("legacy consolidation upgrade: %v", err)
			}
		})
	}
}
