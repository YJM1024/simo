package memory

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"time"

	"simo/internal/platform/httpserver"
)

func (m *Module) registerMaintenance(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/memory/recall", m.handleDebugRecall)
	mux.HandleFunc("GET /api/memory/consolidation", m.handleDebugConsolidationStatus)
	mux.HandleFunc("GET /api/memory/maintenance", m.handleMaintenanceStatus)
	protection := http.NewCrossOriginProtection()
	mux.Handle("POST /api/maintenance/memory/rebuild", protection.Handler(http.HandlerFunc(m.handleDebugRecallRebuild)))
	mux.Handle("POST /api/maintenance/memory/consolidate", protection.Handler(http.HandlerFunc(m.handleDebugConsolidate)))
}

func (m *Module) handleMaintenanceStatus(w http.ResponseWriter, r *http.Request) {
	if !isLoopback(r) {
		httpserver.WriteError(w, http.StatusForbidden, "仅允许本机查看记忆维护状态")
		return
	}
	var version, legacyItems, items, indexed, missing, unmigrated, vectors int
	var rebuilt int64
	err := m.store.QueryRow(r.Context(), `SELECT
		(SELECT COALESCE(MAX(version),0) FROM schema_migrations WHERE module='memory'),
		(SELECT COUNT(*) FROM memory_items),
		(SELECT COUNT(*) FROM memories),
		(SELECT COUNT(DISTINCT memory_id) FROM memory_fts_v3),
		(SELECT COUNT(*) FROM (SELECT id,content FROM memories WHERE status<>'retracted' EXCEPT SELECT memory_id,content FROM memory_fts_v3)),
		(SELECT COUNT(*) FROM memory_items i LEFT JOIN memories m ON m.id=i.id WHERE m.id IS NULL),
		(SELECT COUNT(*) FROM recall_vectors),
		COALESCE((SELECT updated_at FROM recall_meta WHERE key='rebuilt_at'),0)`).Scan(
		&version, &legacyItems, &items, &indexed, &missing, &unmigrated, &vectors, &rebuilt)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取记忆索引状态失败")
		return
	}
	model := "v3"
	if !m.v3Read {
		model = "legacy"
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "schemaVersion": version, "readModel": model,
		"legacyItems": legacyItems, "items": items, "indexedItems": indexed, "missingItems": missing, "unmigratedItems": unmigrated, "lastRebuiltAt": rebuilt,
		"vectorEnabled": vectorRecallEnabled(), "vectorDocuments": vectors})
}

type indexResult struct {
	OK       bool              `json:"ok"`
	Rebuilt  bool              `json:"rebuilt"`
	Entities int               `json:"entities"`
	Edges    int               `json:"edges"`
	Vectors  vectorRecallStats `json:"vectors"`
}

// Rebuild derived indexes from the same snapshot as ordinary submissions. If any
// index fails, readers keep the previous complete generation, including its timestamp.
func (m *Module) rebuildIndexes(ctx context.Context) (indexResult, error) {
	var result indexResult
	now := time.Now().UnixMilli()
	err := m.store.Write(ctx, func(tx *sql.Tx) error {
		for _, stmt := range []string{
			`DELETE FROM memory_fts`,
			`INSERT INTO memory_fts(item_id,content) SELECT id,content FROM memory_items WHERE status<>'retracted'`,
			`DELETE FROM memory_fts_v3`,
			`INSERT INTO memory_fts_v3(memory_id,content) SELECT id,content FROM memories WHERE status<>'retracted'`,
			`DELETE FROM recall_aliases`, `DELETE FROM recall_entity_fts`,
			`DELETE FROM recall_edges WHERE NOT EXISTS (SELECT 1 FROM entity_relations r WHERE r.id=recall_edges.edge_id)`,
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT id,name,canonical_name,aliases_json FROM entities WHERE status='active' ORDER BY id`)
		if err != nil {
			return err
		}
		type entity struct{ id, name, canonical, aliases string }
		var entities []entity
		for rows.Next() {
			var e entity
			if err := rows.Scan(&e.id, &e.name, &e.canonical, &e.aliases); err != nil {
				rows.Close()
				return err
			}
			entities = append(entities, e)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, e := range entities {
			aliases := append([]string{e.canonical, e.name}, decodeStringArray(e.aliases)...)
			for _, alias := range aliases {
				if err := insertRecallAlias(tx, ctx, e.id, alias, now); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO recall_entity_fts(entity_id,name,aliases) VALUES(?,?,?)`, e.id, e.canonical, strings.Join(aliases, " ")); err != nil {
				return err
			}
		}
		result.Entities = len(entities)
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM entity_relations`).Scan(&result.Edges); err != nil {
			return err
		}
		for _, direction := range []string{"forward", "reverse"} {
			_, err := tx.ExecContext(ctx, `INSERT INTO recall_edges(edge_id,direction,src_entity,rel_type,dst_entity,source_item,source_version,confidence,valid_from,valid_to)
				SELECT id,?,CASE WHEN ?='forward' THEN from_entity ELSE to_entity END,rel_type,
				CASE WHEN ?='forward' THEN to_entity ELSE from_entity END,COALESCE(json_extract(attrs_json,'$.sourceItem'),''),COALESCE(json_extract(attrs_json,'$.sourceVersion'),0),confidence,valid_from,valid_to
				FROM entity_relations WHERE true
				ON CONFLICT(edge_id,direction) DO UPDATE SET src_entity=excluded.src_entity,dst_entity=excluded.dst_entity,rel_type=excluded.rel_type,
				source_item=COALESCE(NULLIF(excluded.source_item,''),recall_edges.source_item),source_version=COALESCE(NULLIF(excluded.source_version,0),recall_edges.source_version),
				confidence=excluded.confidence,valid_from=excluded.valid_from,valid_to=excluded.valid_to`, direction, direction, direction)
			if err != nil {
				return err
			}
		}
		if err := rebuildMemoryPyramid(ctx, tx, now); err != nil {
			return err
		}
		result.Vectors, err = rebuildRecallVectorsTx(ctx, tx)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO recall_meta(key,value,updated_at) VALUES('rebuilt_at',?,?)`, now, now)
		return err
	})
	if err != nil {
		return indexResult{}, err
	}
	result.OK, result.Rebuilt = true, true
	return result, nil
}
