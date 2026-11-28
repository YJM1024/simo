package memory

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// Bound the amount of source material read and rewritten for one memory change.
// Each node can be traced back to source rows and retains their exact words.
const pyramidBucketSize = 16

type pyramidGroup struct {
	entity, view string
	level        int
}
type pyramidSource struct {
	id, content, status string
	version             int
}

func pyramidLevel(kind, entity string) int {
	switch {
	case entity == "ent-global":
		return 4
	case kind == "conversation" || strings.HasPrefix(entity, "ent-domain-session-"):
		return 1
	case kind == "task" || kind == "project" || strings.HasPrefix(entity, "ent-task-"):
		return 2
	case kind == "domain":
		return 3
	default:
		return 0
	}
}

func sourceViews(typ string) []string {
	views := []string{"what_happened", "current_state"}
	switch typ {
	case "semantic":
		return append(views, "what_is")
	case "norm":
		return append(views, "what_should")
	case "procedural":
		return append(views, "how_to")
	}
	return views
}

func refreshMemoryPyramid(ctx context.Context, tx *sql.Tx, itemID string, now int64) error {
	var bucket int64
	if err := tx.QueryRowContext(ctx, `SELECT (rowid-1)/? FROM memories WHERE id=?`, pyramidBucketSize, itemID).Scan(&bucket); err != nil {
		return err
	}
	return refreshPyramidBucket(ctx, tx, bucket, now)
}

func rebuildMemoryPyramid(ctx context.Context, tx *sql.Tx, now int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT (rowid-1)/? FROM memories ORDER BY 1`, pyramidBucketSize)
	if err != nil {
		return err
	}
	var buckets []int64
	for rows.Next() {
		var bucket int64
		if err := rows.Scan(&bucket); err != nil {
			rows.Close()
			return err
		}
		buckets = append(buckets, bucket)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, bucket := range buckets {
		if err := refreshPyramidBucket(ctx, tx, bucket, now); err != nil {
			return err
		}
	}
	return nil
}

func refreshPyramidBucket(ctx context.Context, tx *sql.Tx, bucket, now int64) error {
	start := bucket*pyramidBucketSize + 1
	rows, err := tx.QueryContext(ctx, `SELECT m.id,m.version,m.content,m.type,m.status,m.sensitivity,
		COALESCE(me.entity_id,''),COALESCE(e.kind,'') FROM memories m
		LEFT JOIN memory_entities me ON me.memory_id=m.id AND me.role='primary'
		LEFT JOIN entities e ON e.id=me.entity_id WHERE m.rowid>=? AND m.rowid<? AND m.status IN('active','disputed')
		ORDER BY m.rowid,me.entity_id`, start, start+pyramidBucketSize)
	if err != nil {
		return err
	}
	groups := map[pyramidGroup][]pyramidSource{}
	var globalID string
	for rows.Next() {
		var src pyramidSource
		var typ, sensitivity, entity, kind string
		if err := rows.Scan(&src.id, &src.version, &src.content, &typ, &src.status, &sensitivity, &entity, &kind); err != nil {
			rows.Close()
			return err
		}
		views := sourceViews(typ)
		level := pyramidLevel(kind, entity)
		for _, view := range views {
			if level > 0 && level < 4 {
				group := pyramidGroup{entity, view, level}
				groups[group] = append(groups[group], src)
			}
			if sensitivity != "sensitive" && globalID != src.id {
				group := pyramidGroup{"ent-global", view, 4}
				groups[group] = append(groups[group], src)
			}
		}
		globalID = src.id
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(groups) > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO entities(id,name,canonical_name,kind,created_at,updated_at) VALUES('ent-global','全局','全局','domain',?,?)`, now, now); err != nil {
			return err
		}
	}
	prefix := fmt.Sprintf("sources:v1:%d:", bucket)
	// Preserve unaffected nodes' timestamps, and mark formerly present groups stale.
	existing := map[string]string{}
	rows, err = tx.QueryContext(ctx, `SELECT id,config_version FROM pyramid_nodes WHERE config_version>=? AND config_version<? AND status='active'`, prefix, prefix+"\uffff")
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, version string
		if err := rows.Scan(&id, &version); err != nil {
			rows.Close()
			return err
		}
		existing[id] = version
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for g, sources := range groups {
		id := "pyr-summary-" + shortHash(fmt.Sprintf("%d/%s/%d/%s", bucket, g.entity, g.level, g.view))
		var lines, identity []string
		for _, src := range sources {
			cite := fmt.Sprintf("[mem:%s@%d]", src.id, src.version)
			line := src.content
			if src.status == "disputed" {
				line = "（有争议）" + line
			}
			lines = append(lines, line+" "+cite)
			identity = append(identity, cite+":"+src.status+":"+contentHash(src.content))
		}
		version := prefix + contentHash(strings.Join(identity, "\n"))
		old := existing[id]
		delete(existing, id)
		if old == version {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO pyramid_nodes(id,entity_id,level,view,text,coverage,status,config_version,created_at,invalid_at)
			VALUES(?,?,?,?,?,1,'active',?,?,0) ON CONFLICT(id) DO UPDATE SET text=excluded.text,status='active',config_version=excluded.config_version,created_at=excluded.created_at,invalid_at=0`,
			id, g.entity, g.level, g.view, strings.Join(lines, "\n"), version, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM pyramid_sources WHERE node_id=?`, id); err != nil {
			return err
		}
		for _, src := range sources {
			if _, err := tx.ExecContext(ctx, `INSERT INTO pyramid_sources(node_id,source_kind,source_id,source_version) VALUES(?,'memory',?,?)`, id, src.id, src.version); err != nil {
				return err
			}
		}
	}
	for id := range existing {
		if _, err := tx.ExecContext(ctx, `UPDATE pyramid_nodes SET status='stale',invalid_at=? WHERE id=?`, now, id); err != nil {
			return err
		}
	}
	return nil
}
