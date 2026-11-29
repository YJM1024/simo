package memory

import (
	"context"
	"database/sql"
)

func migrateFactSlots(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		`ALTER TABLE memories ADD COLUMN fact_subject TEXT NOT NULL DEFAULT ''`,
		`UPDATE memories AS m SET fact_subject=COALESCE(
			(SELECT f.subject_entity FROM entity_facts f WHERE f.active_memory_id=m.id AND f.subject_entity<>'' LIMIT 1),
			(SELECT e.entity_id FROM memory_entities e WHERE e.memory_id=m.id AND e.role='primary' ORDER BY e.rowid LIMIT 1),
			CASE WHEN legacy_scope<>'' THEN 'ent-'||replace(legacy_scope,':','-') ELSE 'ent-agent-simo' END),
			owner_agent=CASE WHEN trim(owner_agent) IN ('','agent:') THEN 'agent:simo'
				WHEN trim(owner_agent) LIKE 'agent:%' THEN trim(owner_agent) ELSE 'agent:'||trim(owner_agent) END
			WHERE type='semantic' AND assertion='fact' AND fact_key<>''`,
		`DROP INDEX idx_memories_fact_unique`,
		`CREATE UNIQUE INDEX idx_memories_fact_unique ON memories(fact_key,fact_subject,legacy_scope,owner_agent,sensitivity)
			WHERE type='semantic' AND assertion='fact' AND status='active' AND fact_key<>''`,
		`CREATE UNIQUE INDEX idx_memory_candidate_key ON memory_candidates(candidate_key) WHERE candidate_key<>''`,
		// Previous dual writes sometimes created a V3-only dispute against another write scope.
		`CREATE TEMP TABLE fact_scope_repairs AS SELECT DISTINCT b.id AS item_id,a.id AS other_id
			FROM conflicts c JOIN memories a ON a.id=c.memory_a JOIN memories b ON b.id=c.memory_b
			JOIN memory_items i ON i.id=b.id WHERE c.status='open' AND c.reason='同 factKey 不同值' AND b.status='disputed' AND i.status='active'
			AND (a.fact_subject<>b.fact_subject OR a.legacy_scope<>b.legacy_scope OR a.owner_agent<>b.owner_agent OR a.sensitivity<>b.sensitivity)`,
		`DELETE FROM conflicts WHERE status='open' AND EXISTS(SELECT 1 FROM fact_scope_repairs r WHERE
			(memory_a=r.other_id AND memory_b=r.item_id AND reason='同 factKey 不同值') OR
			(id='conf-'||r.item_id||'-'||r.other_id AND memory_a=r.item_id AND memory_b=r.other_id AND reason='legacy conflict'))`,
		`UPDATE memories AS m SET conflict_with_json=(SELECT json_group_array(v.value) FROM
			json_each(CASE WHEN json_valid(m.conflict_with_json) THEN m.conflict_with_json ELSE '[]' END) v
			WHERE NOT EXISTS(SELECT 1 FROM fact_scope_repairs r WHERE r.item_id=m.id AND r.other_id=v.value))
			WHERE EXISTS(SELECT 1 FROM fact_scope_repairs r WHERE r.item_id=m.id)`,
		`WITH eligible AS (
			SELECT m.id,ROW_NUMBER() OVER(PARTITION BY m.fact_key,m.fact_subject,m.legacy_scope,m.owner_agent,m.sensitivity ORDER BY m.created_at,m.id) AS position
			FROM memories m WHERE m.id IN (SELECT item_id FROM fact_scope_repairs)
			AND NOT EXISTS(SELECT 1 FROM memories a WHERE a.type='semantic' AND a.assertion='fact' AND a.status='active'
				AND (a.fact_key,a.fact_subject,a.legacy_scope,a.owner_agent,a.sensitivity)=(m.fact_key,m.fact_subject,m.legacy_scope,m.owner_agent,m.sensitivity)))
			UPDATE memories SET status='active' WHERE id IN(SELECT id FROM eligible WHERE position=1)`,
		// Read models used to disagree for V3-only disputes. Preserve IDs and reuse the original V3 receipt.
		`INSERT OR IGNORE INTO memory_conflicts(id,item_a,item_b,reason,created_at)
			SELECT c.id,c.memory_a,c.memory_b,c.reason,c.created_at FROM conflicts c
			JOIN memory_items a ON a.id=c.memory_a JOIN memory_items b ON b.id=c.memory_b
			JOIN memories am ON am.id=a.id JOIN memories bm ON bm.id=b.id
			WHERE c.status='open' AND c.reason='同 factKey 不同值' AND bm.status='disputed'
			AND (am.fact_subject,am.legacy_scope,am.owner_agent,am.sensitivity)=(bm.fact_subject,bm.legacy_scope,bm.owner_agent,bm.sensitivity)`,
		`DELETE FROM conflicts AS mirror WHERE mirror.status='open' AND mirror.reason='legacy conflict'
			AND mirror.id='conf-'||mirror.memory_a||'-'||mirror.memory_b
			AND EXISTS(SELECT 1 FROM memory_conflicts c WHERE c.item_a=mirror.memory_b AND c.item_b=mirror.memory_a AND c.reason='同 factKey 不同值')`,
		`UPDATE memory_items AS i SET status=m.status,conflict_with=m.conflict_with_json FROM memories m
			WHERE i.id=m.id AND i.status='active' AND m.status='disputed' AND m.type='semantic' AND m.assertion='fact' AND m.fact_key<>''
			AND (EXISTS(SELECT 1 FROM memory_conflicts c WHERE c.item_b=m.id AND c.reason='同 factKey 不同值')
				OR EXISTS(SELECT 1 FROM fact_scope_repairs r WHERE r.item_id=m.id))`,
		`DROP TABLE fact_scope_repairs`,
		`UPDATE memory_candidates AS r SET status='disputed',conflict_id=(SELECT c.id FROM memory_conflicts c WHERE c.item_b=r.item_id AND c.reason='同 factKey 不同值' ORDER BY c.created_at,c.id LIMIT 1)
			WHERE r.status='accepted' AND EXISTS(SELECT 1 FROM memory_conflicts c WHERE c.item_b=r.item_id AND c.reason='同 factKey 不同值')`,
		`ALTER TABLE entity_facts RENAME TO entity_facts_unscoped`,
		`CREATE TABLE entity_facts (
			fact_key TEXT NOT NULL,subject_entity TEXT NOT NULL DEFAULT '',predicate TEXT NOT NULL DEFAULT '',qualifier_json TEXT NOT NULL DEFAULT '{}',
			active_memory_id TEXT NOT NULL DEFAULT '',active_since INTEGER NOT NULL DEFAULT 0,disputed_memory_ids_json TEXT NOT NULL DEFAULT '[]',
			updated_at INTEGER NOT NULL,legacy_scope TEXT NOT NULL DEFAULT '',owner_agent TEXT NOT NULL DEFAULT '',sensitivity TEXT NOT NULL DEFAULT 'normal',
			PRIMARY KEY(fact_key,subject_entity,legacy_scope,owner_agent,sensitivity))`,
		`WITH slots AS (
			SELECT fact_key,fact_subject,legacy_scope,owner_agent,sensitivity,
				COALESCE(MAX(CASE WHEN status='active' THEN id END),'') AS active_id,
				COALESCE(MAX(CASE WHEN status='active' THEN valid_from END),MIN(valid_from)) AS since,
				json_group_array(id) FILTER(WHERE status='disputed') AS disputed,MAX(updated_at) AS updated
			FROM memories WHERE type='semantic' AND assertion='fact' AND fact_key<>'' GROUP BY fact_key,fact_subject,legacy_scope,owner_agent,sensitivity)
			INSERT INTO entity_facts(fact_key,subject_entity,legacy_scope,owner_agent,sensitivity,predicate,qualifier_json,active_memory_id,active_since,disputed_memory_ids_json,updated_at)
			SELECT s.fact_key,s.fact_subject,s.legacy_scope,s.owner_agent,s.sensitivity,COALESCE(f.predicate,'legacy'),COALESCE(f.qualifier_json,'{}'),
				s.active_id,COALESCE(f.active_since,s.since),s.disputed,s.updated FROM slots s LEFT JOIN entity_facts_unscoped f
			ON f.fact_key=s.fact_key AND f.subject_entity=s.fact_subject AND f.active_memory_id<>'' AND f.active_memory_id=s.active_id`,
		`INSERT OR IGNORE INTO entity_facts(fact_key,subject_entity,predicate,qualifier_json,active_memory_id,active_since,disputed_memory_ids_json,updated_at)
			SELECT fact_key,subject_entity,predicate,qualifier_json,active_memory_id,active_since,disputed_memory_ids_json,updated_at
			FROM entity_facts_unscoped f WHERE NOT EXISTS(SELECT 1 FROM memories m WHERE m.fact_key=f.fact_key AND m.type='semantic' AND m.assertion='fact')`,
		`DROP TABLE entity_facts_unscoped`,
		`CREATE INDEX idx_entity_facts_timeline ON entity_facts(subject_entity,active_since)`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}
