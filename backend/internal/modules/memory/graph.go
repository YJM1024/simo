package memory

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// readGraph follows the same relation table as entity detail and keeps both endpoints
// of every returned edge. A second hop only expands nodes accepted at the first hop.
func (m *Module) readGraph(ctx context.Context, root string, depth, limit int, relTypes []string) (map[string]any, error) {
	nodes := []map[string]any{}
	edges := []map[string]any{}
	result := map[string]any{"nodes": nodes, "edges": edges}
	if root == "" || depth < 1 || depth > 2 || limit < 1 || limit > 100 {
		return result, nil
	}
	var name, kind string
	if err := m.store.QueryRow(ctx, `SELECT name,kind FROM entities WHERE id=? AND status='active'`, root).Scan(&name, &kind); err != nil {
		if err == sql.ErrNoRows {
			return result, nil
		}
		return nil, err
	}
	nodes = append(nodes, map[string]any{"id": root, "name": name, "kind": kind})
	seenNodes := map[string]bool{root: true}
	seenEdges := map[string]bool{}
	frontier := []string{root}
	asOf := time.Now().UnixMilli()
	for hop := 0; hop < depth && len(frontier) > 0; hop++ {
		var next []string
		for _, src := range frontier {
			q := `SELECT r.id,r.from_entity,r.to_entity,r.rel_type,r.source,r.confidence,r.valid_from,r.valid_to,e.id,e.name,e.kind
				FROM entity_relations r JOIN entities e ON e.id=CASE WHEN r.from_entity=? THEN r.to_entity ELSE r.from_entity END
				WHERE (r.from_entity=? OR r.to_entity=?) AND e.status='active' AND r.valid_from<=? AND (r.valid_to=0 OR r.valid_to>?)`
			args := []any{src, src, src, asOf, asOf}
			if len(relTypes) > 0 {
				q += " AND r.rel_type IN (" + strings.TrimSuffix(strings.Repeat("?,", len(relTypes)), ",") + ")"
				for _, v := range relTypes {
					args = append(args, v)
				}
			}
			q += " ORDER BY r.confidence DESC,r.id"
			rows, err := m.store.Query(ctx, q, args...)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var id, from, to, rel, source, neighbor, name, kind string
				var confidence float64
				var since, until int64
				if err := rows.Scan(&id, &from, &to, &rel, &source, &confidence, &since, &until, &neighbor, &name, &kind); err != nil {
					rows.Close()
					return nil, err
				}
				if seenEdges[id] {
					continue
				}
				if !seenNodes[neighbor] {
					if len(nodes) >= limit {
						continue
					}
					seenNodes[neighbor] = true
					nodes = append(nodes, map[string]any{"id": neighbor, "name": name, "kind": kind})
					next = append(next, neighbor)
				}
				seenEdges[id] = true
				edges = append(edges, map[string]any{"id": id, "from": from, "to": to, "relType": rel, "source": source, "confidence": confidence, "validFrom": since, "validTo": until})
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return nil, err
			}
			if err := rows.Close(); err != nil {
				return nil, err
			}
		}
		frontier = next
	}
	result["nodes"], result["edges"] = nodes, edges
	return result, nil
}
