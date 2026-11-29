package memory

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// This driver records schema commands and can fail a chosen operation. The
// migration integration suite exercises DDL and legacy row transforms in SQLite.
type sol95SchemaRecorder struct {
	statements []string
	failAt     string
	err        error
}

type sol95SchemaConnection struct{ *sol95SchemaRecorder }

func (r *sol95SchemaRecorder) Connect(context.Context) (driver.Conn, error) {
	return sol95SchemaConnection{r}, nil
}
func (r *sol95SchemaRecorder) Driver() driver.Driver { return r }
func (r *sol95SchemaRecorder) Open(string) (driver.Conn, error) {
	return sol95SchemaConnection{r}, nil
}
func (c sol95SchemaConnection) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepared statement in migration")
}
func (c sol95SchemaConnection) Close() error              { return nil }
func (c sol95SchemaConnection) Begin() (driver.Tx, error) { return c, nil }
func (c sol95SchemaConnection) Commit() error             { return nil }
func (c sol95SchemaConnection) Rollback() error           { return nil }
func (c sol95SchemaConnection) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	stmt := strings.Join(strings.Fields(query), " ")
	c.statements = append(c.statements, stmt)
	if c.failAt != "" && strings.Contains(stmt, c.failAt) {
		return nil, c.err
	}
	return driver.RowsAffected(1), nil
}

func (r *sol95SchemaRecorder) position(parts ...string) int {
	return slices.IndexFunc(r.statements, func(stmt string) bool {
		for _, part := range parts {
			if !strings.Contains(stmt, part) {
				return false
			}
		}
		return true
	})
}

func sol95MigrationTx(t *testing.T, recorder *sol95SchemaRecorder) *sql.Tx {
	t.Helper()
	db := sql.OpenDB(recorder)
	t.Cleanup(func() { _ = db.Close() })
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	return tx
}

func TestUnitSol95MemoryMigrationsDeclareCorePersistenceAndBackfillContracts(t *testing.T) {
	changes := (&Module{}).Migrations()
	var versions []int
	records := make(map[int]*sol95SchemaRecorder)
	for _, change := range changes {
		versions = append(versions, change.Version)
		recorder := &sol95SchemaRecorder{}
		tx := sol95MigrationTx(t, recorder)
		if err := change.Up(t.Context(), tx); err != nil {
			t.Fatalf("migration v%d: %v", change.Version, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit v%d: %v", change.Version, err)
		}
		records[change.Version] = recorder
	}
	if len(versions) < 8 || !reflect.DeepEqual(versions[:8], []int{1, 2, 3, 4, 5, 6, 7, 8}) {
		t.Fatalf("installed schema versions %v", versions)
	}
	for _, tc := range []struct {
		version   int
		invariant string
		parts     []string
	}{
		{1, "legacy search uses trigram with an item identity", []string{"CREATE VIRTUAL TABLE IF NOT EXISTS memory_fts", "item_id UNINDEXED", "tokenize='trigram'"}},
		{1, "version history remains queryable", []string{"CREATE INDEX IF NOT EXISTS idx_memory_history_item", "item_id, version"}},
		{2, "only active semantic facts participate in uniqueness", []string{"CREATE UNIQUE INDEX IF NOT EXISTS idx_memories_fact_unique", "type='semantic' AND status='active' AND fact_key<>''"}},
		{2, "canonical-missing provenance identifies migrated records", []string{"INSERT OR IGNORE INTO memories", "canonical_missing", "FROM memory_items"}},
		{2, "known disputes survive the upgrade", []string{"INSERT OR IGNORE INTO conflicts", "item_a,item_b,'open'", "FROM memory_conflicts"}},
		{2, "retracted data stays outside the upgraded FTS", []string{"INSERT OR IGNORE INTO memory_fts_v3", "FROM memory_items WHERE status<>'retracted'"}},
		{3, "mentions distinguish source versions", []string{"CREATE TABLE IF NOT EXISTS memory_item_entities", "PRIMARY KEY(item_id, item_version, entity_id, role)"}},
		{3, "both graph directions may cite the same relation", []string{"CREATE TABLE IF NOT EXISTS recall_edges", "source_version", "PRIMARY KEY(edge_id, direction)"}},
		{4, "rename only the default agent", []string{"UPDATE entities SET name='司墨'", "WHERE id='ent-agent-simo'"}},
		{5, "consolidation protects job identity", []string{"CREATE TABLE IF NOT EXISTS memory_consolidation_jobs", "idempotency_key TEXT NOT NULL UNIQUE"}},
		{5, "consolidation audit keeps source references", []string{"CREATE TABLE IF NOT EXISTS memory_writeback_audit", "target TEXT", "source_json TEXT"}},
		{6, "vector identity includes document kind", []string{"CREATE TABLE IF NOT EXISTS recall_vectors", "PRIMARY KEY(kind, ref_id)"}},
		{6, "term document frequency is persisted", []string{"CREATE TABLE IF NOT EXISTS recall_vector_terms", "term TEXT PRIMARY KEY", "df INTEGER"}},
		{8, "active facts are unique only in the same write scope and subject", []string{"CREATE UNIQUE INDEX idx_memories_fact_unique", "fact_key,fact_subject,legacy_scope,owner_agent,sensitivity", "assertion='fact' AND status='active'"}},
		{8, "an assertion retry has one durable receipt", []string{"CREATE UNIQUE INDEX idx_memory_candidate_key", "candidate_key<>''"}},
	} {
		if records[tc.version].position(tc.parts...) < 0 {
			t.Errorf("migration v%d missing invariant %q", tc.version, tc.invariant)
		}
	}
	v2 := records[2]
	entities := v2.position("INSERT OR IGNORE INTO entities", "FROM memory_items WHERE scope<>''")
	memory := v2.position("INSERT OR IGNORE INTO memories")
	bindings := v2.position("INSERT OR IGNORE INTO memory_entities", "'primary', 'migration'")
	if !(0 <= entities && entities < memory && memory < bindings) {
		t.Fatalf("v2 backfill prerequisites out of order: entity %d, memory %d, binding %d", entities, memory, bindings)
	}
}

func TestUnitSol95MemoryMigrationPropagatesFailureWithoutLaterCommands(t *testing.T) {
	changes := (&Module{}).Migrations()
	for _, tc := range []struct {
		version int
		at      string
	}{
		{1, "CREATE INDEX IF NOT EXISTS idx_memory_scope_status"},
		{2, "CREATE UNIQUE INDEX IF NOT EXISTS idx_memories_fact_unique"},
		{2, "scope, scope, 0, 0 FROM memory_items"},
		{2, "INSERT OR IGNORE INTO memories("},
		{2, "INSERT OR IGNORE INTO memory_entities(memory_id,entity_id"},
		{2, "INSERT OR IGNORE INTO conflicts(id,type,memory_a"},
		{3, "CREATE TABLE IF NOT EXISTS recall_relation_registry"},
		{5, "CREATE TABLE IF NOT EXISTS memory_writeback_audit"},
		{6, "CREATE INDEX IF NOT EXISTS idx_recall_vectors_kind"},
	} {
		t.Run(tc.at, func(t *testing.T) {
			rec := &sol95SchemaRecorder{failAt: tc.at, err: errors.New("fixture migration blocked")}
			tx := sol95MigrationTx(t, rec)
			err := changes[tc.version-1].Up(t.Context(), tx)
			if !errors.Is(err, rec.err) || len(rec.statements) == 0 || !strings.Contains(rec.statements[len(rec.statements)-1], tc.at) {
				t.Fatalf("migration v%d did not stop on %q (err %v, count %d)", tc.version, tc.at, err, len(rec.statements))
			}
		})
	}
}
