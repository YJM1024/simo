package memory

import (
	"context"
	"strings"
)

func (m *Module) MemoryEntities(ctx context.Context, kind, query string, limit int) ([]map[string]any, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	where := []string{"1=1"}
	args := []any{}
	if kind != "" {
		where = append(where, "kind=?")
		args = append(args, kind)
	}
	if query != "" {
		where = append(where, "(name LIKE ? OR canonical_name LIKE ?)")
		args = append(args, "%"+query+"%", "%"+query+"%")
	}
	return m.readObjects(ctx, `SELECT id,kind,name,canonical_name AS canonicalName,owner_agent AS ownerAgent,status FROM entities
		WHERE `+strings.Join(where, " AND ")+` ORDER BY updated_at DESC LIMIT ?`, append(args, limit)...)
}

func (m *Module) MemoryGraph(ctx context.Context, entityID string, depth int) (map[string]any, error) {
	return m.readGraph(ctx, entityID, depth, 50, nil)
}

func (m *Module) MemoryPyramid(ctx context.Context, entityID string, level int, view string) (map[string]any, error) {
	if view == "" {
		view = "what_happened"
	}
	nodes, err := m.readObjects(ctx, `SELECT id,level,view,text,coverage,status FROM pyramid_nodes
		WHERE entity_id=? AND level=? AND view=? AND status='active' ORDER BY created_at DESC`, entityID, level, view)
	if err != nil {
		return nil, err
	}
	for _, node := range nodes {
		if n, ok := node["level"].(int64); ok {
			node["level"] = int(n)
		}
	}
	return map[string]any{"view": view, "level": level, "nodes": nodes}, nil
}

func (m *Module) AgentMemory(ctx context.Context, agentID string, limit int) ([]map[string]any, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	name := strings.TrimPrefix(agentID, "agent:")
	items, err := m.readObjects(ctx, `SELECT id,type,content,status,importance FROM memories
		WHERE owner_agent IN (?,?) AND status<>'retracted' ORDER BY updated_at DESC LIMIT ?`, "agent:"+name, name, limit)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if n, ok := item["importance"].(int64); ok {
			item["importance"] = int(n)
		}
	}
	return items, nil
}
