package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"simo/internal/platform/httpserver"
)

func (m *Module) registerV3(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/memory/items/{id}", m.handleItemGetV3)
	mux.HandleFunc("GET /api/memory/entities", m.handleEntitiesV3)
	mux.HandleFunc("GET /api/memory/entities/{id}", m.handleEntityGetV3)
	mux.HandleFunc("GET /api/memory/entities/{id}/timeline", m.handleEntityTimelineV3)
	mux.HandleFunc("GET /api/memory/graph", m.handleGraphV3)
	mux.HandleFunc("GET /api/memory/pyramid", m.handlePyramidV3)
	mux.HandleFunc("GET /api/memory/canonical/{id}", m.handleCanonicalV3)
	mux.HandleFunc("GET /api/memory/agents", m.handleAgentsV3)
	mux.HandleFunc("GET /api/memory/agents/{id}/memory", m.handleAgentMemoryV3)
}

func (m *Module) listV3(ctx context.Context, r *http.Request, id string) ([]map[string]any, int, error) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	itemType := strings.TrimSpace(r.URL.Query().Get("type"))
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if status == "" {
		status = "active"
	}
	includeDisputed := r.URL.Query().Get("includeDisputed") == "true" || r.URL.Query().Get("includeDisputed") == "1"
	entityID := strings.TrimSpace(r.URL.Query().Get("entityId"))
	layer := strings.TrimSpace(r.URL.Query().Get("layer"))
	limit := atoiDefault(r.URL.Query().Get("limit"), 20)
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	offset := atoiDefault(r.URL.Query().Get("offset"), 0)
	where := []string{"1=1"}
	args := []any{}
	if raw := r.URL.Query().Get("asOf"); raw != "" {
		if asOf, err := strconv.ParseInt(raw, 10, 64); err == nil {
			where = append(where, "m.valid_from<=? AND (m.valid_until=0 OR m.valid_until>?)")
			args = append(args, asOf, asOf)
		}
	}
	if q != "" {
		where = append(where, "m.content LIKE ?")
		args = append(args, "%"+q+"%")
	}
	if condition, values := scopePredicate("m.legacy_scope", splitScopes(r.URL.Query().Get("scope"))); condition != "" {
		where = append(where, "("+condition+")")
		args = append(args, values...)
	}
	if subType := strings.TrimSpace(r.URL.Query().Get("subType")); subType != "" {
		where = append(where, "m.sub_type=?")
		args = append(args, subType)
	}
	if itemType != "" {
		where = append(where, "m.type = ?")
		args = append(args, itemType)
	}
	if status != "all" {
		if status == "active" && includeDisputed {
			where = append(where, "m.status IN ('active','disputed')")
		} else {
			where = append(where, "m.status = ?")
			args = append(args, status)
		}
	}
	if layer != "" {
		where = append(where, "m.layer = ?")
		args = append(args, atoiDefault(layer, 0))
	}
	if entityID != "" {
		where = append(where, "m.id IN (SELECT memory_id FROM memory_entities WHERE entity_id = ?)")
		args = append(args, entityID)
	}
	if id != "" {
		where = []string{"m.id=?"}
		args = []any{id}
		limit = 1
		offset = 0
	}
	countQuery := `SELECT COUNT(*) FROM memories m WHERE ` + strings.Join(where, " AND ")
	var total int
	if err := m.store.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	order := "m.updated_at DESC,m.id ASC"
	switch r.URL.Query().Get("sort") {
	case "layer":
		order = "m.layer,m.updated_at DESC,m.id ASC"
	case "score":
		order = "m.importance DESC,m.strength DESC,m.updated_at DESC,m.id ASC"
	}
	rows, err := m.store.Query(ctx, `SELECT m.id,m.type,m.sub_type,m.owner_agent,m.assertion,
		m.attributed_to,m.fact_key,m.content,m.canonical_refs_json,m.source,m.authority,m.confidence,
		m.status,m.version,m.layer,m.importance,m.strength,m.valid_from,m.valid_until,m.legacy_kind,
		m.legacy_scope,m.conflict_with_json,m.raw_refs_json,m.created_at,m.updated_at
		FROM memories m WHERE `+strings.Join(where, " AND ")+` ORDER BY `+order+` LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0, limit)
	ids := make([]string, 0, limit)
	for rows.Next() {
		var id, typ, subType, owner, assertion, attributedTo, factKey, content, canonicalRefs, source, authority, statusValue, legacyKind, legacyScope, conflictJSON, rawRefs string
		var confidence, strength float64
		var version, layer, importance, validFrom, validUntil int
		var createdAt, updatedAt int64
		if err := rows.Scan(&id, &typ, &subType, &owner, &assertion, &attributedTo, &factKey, &content,
			&canonicalRefs, &source, &authority, &confidence, &statusValue, &version, &layer,
			&importance, &strength, &validFrom, &validUntil, &legacyKind, &legacyScope,
			&conflictJSON, &rawRefs, &createdAt, &updatedAt); err != nil {
			return nil, 0, err
		}
		item := map[string]any{
			"id": id, "type": typ, "subType": subType, "ownerAgent": owner,
			"assertion": assertion, "attributedTo": attributedTo, "factKey": factKey,
			"content": content, "source": source, "authority": authority, "confidence": confidence,
			"status": statusValue, "version": version, "layer": layer, "importance": importance,
			"strength": int(strength), "validFrom": validFrom, "validUntil": validUntil,
			"kind": legacyKind, "scope": legacyScope, "createdAt": createdAt, "updatedAt": updatedAt,
			"rawRefs": decodeStringArray(rawRefs), "canonicalRefs": decodeStringArray(canonicalRefs), "conflictsWith": decodeStringArray(conflictJSON),
		}
		out = append(out, item)
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if err := rows.Close(); err != nil {
		return nil, 0, err
	}
	if len(ids) > 0 {
		placeholders := make([]string, len(ids))
		argsRefs := make([]any, len(ids))
		for i, id := range ids {
			placeholders[i] = "?"
			argsRefs[i] = id
		}
		refMap := map[string][]string{}
		refRows, err := m.store.Query(ctx, `SELECT memory_id,entity_id FROM memory_entities
			WHERE memory_id IN (`+strings.Join(placeholders, ",")+`) ORDER BY memory_id,entity_id`, argsRefs...)
		if err != nil {
			return nil, 0, err
		}
		defer refRows.Close()
		for refRows.Next() {
			var memoryID, entityID string
			if err := refRows.Scan(&memoryID, &entityID); err != nil {
				return nil, 0, err
			}
			refMap[memoryID] = append(refMap[memoryID], entityID)
		}
		if err := refRows.Err(); err != nil {
			return nil, 0, err
		}
		for _, item := range out {
			if id, ok := item["id"].(string); ok {
				refs := refMap[id]
				if refs == nil {
					refs = []string{}
				}
				item["entityRefs"] = refs
			}
		}
	}
	return out, total, nil
}

func (m *Module) handleItemsV3IfNeeded(w http.ResponseWriter, r *http.Request) bool {
	keys := []string{"type", "subType", "entityId", "layer", "asOf", "includeDisputed", "sort", "offset"}
	needed := false
	for _, key := range keys {
		if r.URL.Query().Get(key) != "" {
			needed = true
			break
		}
	}
	if !needed {
		return false
	}
	items, total, err := m.listV3(r.Context(), r, "")
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取记忆条目失败")
		return true
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "items": items, "total": total,
		"query": map[string]any{"q": r.URL.Query().Get("q")}})
	return true
}

func (m *Module) handleItemGetV3(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	items, _, err := m.listV3(r.Context(), r, id)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取记忆失败")
		return
	}
	if len(items) == 0 {
		httpserver.WriteErrorCode(w, http.StatusNotFound, "not_found", "记忆不存在")
		return
	}
	item := items[0]
	history, err := m.readObjects(r.Context(), `SELECT version,content,status,created_at AS createdAt FROM memory_item_history WHERE item_id=? ORDER BY version`, id)
	if err != nil {
		httpserver.WriteError(w, 500, "读取记忆历史失败")
		return
	}
	attribution, err := m.readObjects(r.Context(), `SELECT attributed_to AS attributedTo,stance,confidence,source FROM attribution WHERE memory_id=? ORDER BY created_at,id`, id)
	if err != nil {
		httpserver.WriteError(w, 500, "读取记忆归属失败")
		return
	}
	conflicts, err := m.readObjects(r.Context(), `SELECT id,type,memory_a AS memoryA,memory_b AS memoryB,status,reason,created_at AS createdAt FROM conflicts WHERE memory_a=? OR memory_b=? ORDER BY created_at,id`, id, id)
	if err != nil {
		httpserver.WriteError(w, 500, "读取记忆争议失败")
		return
	}
	httpserver.WriteJSON(w, 200, map[string]any{"ok": true, "item": item, "history": history, "canonicalRefs": item["canonicalRefs"], "attribution": attribution, "conflicts": conflicts})
}

// Queries select the exact public fields using SQL aliases.
func (m *Module) readObjects(ctx context.Context, query string, args ...any) ([]map[string]any, error) {
	rows, err := m.store.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	result := []map[string]any{}
	values := make([]any, len(cols))
	dest := make([]any, len(cols))
	for i := range cols {
		dest[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		record := make(map[string]any, len(cols))
		for i, name := range cols {
			record[name] = values[i]
		}
		result = append(result, record)
	}
	return result, rows.Err()
}

func (m *Module) handleEntitiesV3(w http.ResponseWriter, r *http.Request) {
	where := []string{"1=1"}
	args := []any{}
	if kind := strings.TrimSpace(r.URL.Query().Get("kind")); kind != "" {
		where = append(where, "kind=?")
		args = append(args, kind)
	}
	if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" {
		where = append(where, "(name LIKE ? OR canonical_name LIKE ?)")
		args = append(args, "%"+q+"%", "%"+q+"%")
	}
	if owner := strings.TrimSpace(r.URL.Query().Get("ownerAgent")); owner != "" {
		where = append(where, "owner_agent=?")
		args = append(args, owner)
	}
	limit := atoiDefault(r.URL.Query().Get("limit"), 20)
	if limit < 1 || limit > 100 {
		limit = 20
	}
	if r.URL.Query().Get("includeArchived") != "true" {
		where = append(where, "status='active'")
	}
	whereSQL := strings.Join(where, " AND ")
	offset := max(0, atoiDefault(r.URL.Query().Get("offset"), 0))
	var total int
	if err := m.store.QueryRow(r.Context(), "SELECT COUNT(*) FROM entities WHERE "+whereSQL, args...).Scan(&total); err != nil {
		httpserver.WriteError(w, 500, "读取实体失败")
		return
	}
	entities, err := m.readObjects(r.Context(), "SELECT "+entityFields+" FROM entities WHERE "+whereSQL+" ORDER BY updated_at DESC,id LIMIT ? OFFSET ?", append(args, limit, offset)...)
	if err != nil {
		httpserver.WriteError(w, 500, "读取实体失败")
		return
	}
	httpserver.WriteJSON(w, 200, map[string]any{"ok": true, "entities": entities, "total": total})
}

const entityFields = "id,kind,name,canonical_name AS canonicalName,owner_agent AS ownerAgent,status,created_at AS createdAt,updated_at AS updatedAt"

func (m *Module) handleEntityGetV3(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	entities, err := m.readObjects(r.Context(), "SELECT "+entityFields+" FROM entities WHERE id=?", id)
	if err != nil {
		httpserver.WriteError(w, 500, "读取实体失败")
		return
	}
	if len(entities) == 0 {
		httpserver.WriteErrorCode(w, 404, "not_found", "实体不存在")
		return
	}
	relations, err := m.readObjects(r.Context(), `SELECT from_entity AS "from",to_entity AS "to",rel_type AS relType,source,confidence,valid_from AS validFrom,valid_to AS validTo
		FROM entity_relations WHERE from_entity=? OR to_entity=? ORDER BY id`, id, id)
	if err != nil {
		httpserver.WriteError(w, 500, "读取实体关系失败")
		return
	}
	counts := map[string]int64{}
	grouped, err := m.readObjects(r.Context(), `SELECT m.type,COUNT(DISTINCT m.id) AS n FROM memories m JOIN memory_entities e ON m.id=e.memory_id WHERE e.entity_id=? AND m.status<>'retracted' GROUP BY m.type`, id)
	if err != nil {
		httpserver.WriteError(w, 500, "读取实体条目数失败")
		return
	}
	for _, row := range grouped {
		counts[row["type"].(string)] = row["n"].(int64)
	}
	recent, err := m.readObjects(r.Context(), `SELECT m.id,m.type,m.content,m.version,m.status,m.updated_at AS updatedAt FROM memories m WHERE m.id IN (SELECT memory_id FROM memory_entities WHERE entity_id=?) AND m.status<>'retracted' ORDER BY m.updated_at DESC,m.id LIMIT 20`, id)
	if err != nil {
		httpserver.WriteError(w, 500, "读取实体最近记忆失败")
		return
	}
	httpserver.WriteJSON(w, 200, map[string]any{"ok": true, "entity": entities[0], "relations": relations, "memoryCounts": counts, "recent": recent})
}

func (m *Module) handleGraphV3(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	graph, err := m.readGraph(r.Context(), strings.TrimSpace(q.Get("entityId")), atoiDefault(q.Get("depth"), 1), atoiDefault(q.Get("limitNodes"), 50), splitScopes(q.Get("relTypes")))
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取实体关系图失败")
		return
	}
	graph["ok"] = true
	httpserver.WriteJSON(w, http.StatusOK, graph)
}

func (m *Module) handleEntityTimelineV3(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	facts := make([]map[string]any, 0, 8)
	rows, err := m.store.Query(r.Context(), `SELECT fact_key,predicate,qualifier_json,active_memory_id,active_since,
		disputed_memory_ids_json FROM entity_facts WHERE subject_entity=? ORDER BY active_since ASC`, id)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取实体时间线失败")
		return
	}
	defer rows.Close()
	for rows.Next() {
		var factKey, predicate, qualifier, activeMemory, disputed string
		var activeSince int64
		if err := rows.Scan(&factKey, &predicate, &qualifier, &activeMemory, &activeSince, &disputed); err != nil {
			httpserver.WriteError(w, http.StatusInternalServerError, "读取实体时间线失败")
			return
		}
		facts = append(facts, map[string]any{"factKey": factKey, "predicate": predicate,
			"qualifier": qualifier, "activeMemoryId": activeMemory, "activeSince": activeSince,
			"disputedMemoryIds": decodeStringArray(disputed)})
	}
	if rows.Err() != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取实体时间线失败")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "facts": facts, "events": []any{}})
}

func (m *Module) handlePyramidV3(w http.ResponseWriter, r *http.Request) {
	entityID := strings.TrimSpace(r.URL.Query().Get("entityId"))
	view := strings.TrimSpace(r.URL.Query().Get("view"))
	if view == "" {
		view = "what_happened"
	}
	level := atoiDefault(r.URL.Query().Get("level"), 0)
	nodes := make([]map[string]any, 0, 8)
	query := `SELECT id,entity_id,level,view,text,coverage,status,created_at FROM pyramid_nodes WHERE level=? AND view=? AND status='active'`
	args := []any{level, view}
	if entityID != "" {
		query += " AND entity_id=?"
		args = append(args, entityID)
	}
	query += " ORDER BY created_at DESC,id"
	if entityID == "" {
		query += " LIMIT 20"
	}
	rows, err := m.store.Query(r.Context(), query, args...)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取记忆金字塔失败")
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, entity, viewValue, text, statusValue string
		var nodeLevel int
		var coverage float64
		var createdAt int64
		if err := rows.Scan(&id, &entity, &nodeLevel, &viewValue, &text, &coverage, &statusValue, &createdAt); err != nil {
			httpserver.WriteError(w, http.StatusInternalServerError, "读取记忆金字塔失败")
			return
		}
		nodes = append(nodes, map[string]any{"id": id, "entityId": entity, "level": nodeLevel, "view": viewValue, "text": text, "coverage": coverage, "status": statusValue, "createdAt": createdAt})
	}
	if rows.Err() != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取记忆金字塔失败")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "view": view, "level": level, "nodes": nodes})
}

func (m *Module) handleCanonicalV3(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var canonicalID, key, text, rawRefs, frame, statusValue, version string
	var createdAt int64
	if err := m.store.QueryRow(r.Context(), `SELECT id,canonical_key,canonical_text,raw_refs_json,frame_json,status,canonicalizer_version,created_at
		FROM canonical_units WHERE id=?`, id).Scan(&canonicalID, &key, &text, &rawRefs, &frame, &statusValue, &version, &createdAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httpserver.WriteErrorCode(w, http.StatusNotFound, "not_found", "canonical 不存在")
		} else {
			httpserver.WriteError(w, 500, "读取记忆来源失败")
		}
		return
	}
	mentions, err := m.readObjects(r.Context(), `SELECT id,entity_id AS entityId,mention_text AS mentionText,role,resolved,confidence FROM mentions WHERE canonical_id=? ORDER BY id`, id)
	if err != nil {
		httpserver.WriteError(w, 500, "读取来源实体引用失败")
		return
	}
	for _, mention := range mentions {
		mention["resolved"] = mention["resolved"] != int64(0)
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "canonical": map[string]any{
		"id": canonicalID, "canonicalKey": key, "text": text, "rawRefs": decodeStringArray(rawRefs),
		"frame": frame, "status": statusValue, "canonicalizerVersion": version, "createdAt": createdAt},
		"rawRefs": decodeStringArray(rawRefs), "mentions": mentions})
}

func (m *Module) handleAgentsV3(w http.ResponseWriter, r *http.Request) {
	agents, err := m.readObjects(r.Context(), `SELECT CASE WHEN owner_agent LIKE 'agent:%' THEN substr(owner_agent,7) ELSE owner_agent END AS id,
		e.id AS entityId,name,owner_agent AS ownerAgent,status,(SELECT COUNT(*) FROM memories m WHERE m.owner_agent IN(e.owner_agent,CASE WHEN e.owner_agent LIKE 'agent:%' THEN substr(e.owner_agent,7) ELSE 'agent:'||e.owner_agent END) AND m.status<>'retracted') AS memoryCount FROM entities e WHERE kind='agent' ORDER BY e.id`)
	if err != nil {
		httpserver.WriteError(w, 500, "读取记忆智能体失败")
		return
	}
	httpserver.WriteJSON(w, 200, map[string]any{"ok": true, "agents": agents})
}

func (m *Module) handleAgentMemoryV3(w http.ResponseWriter, r *http.Request) {
	agent := "agent:" + strings.TrimPrefix(strings.TrimSpace(r.PathValue("id")), "agent:")
	limit := atoiDefault(r.URL.Query().Get("limit"), 20)
	if limit < 1 || limit > 100 {
		limit = 20
	}
	items, err := m.readObjects(r.Context(), `SELECT id,type,sub_type AS subType,owner_agent AS ownerAgent,assertion,fact_key AS factKey,content,status,layer,importance,
		valid_from AS validFrom,valid_until AS validUntil,source,authority,created_at AS createdAt,updated_at AS updatedAt FROM memories
		WHERE owner_agent IN(?,?) AND status<>'retracted' ORDER BY updated_at DESC,id LIMIT ?`, agent, strings.TrimPrefix(agent, "agent:"), limit)
	if err != nil {
		httpserver.WriteError(w, 500, "读取智能体记忆失败")
		return
	}
	httpserver.WriteJSON(w, 200, map[string]any{"ok": true, "items": items})
}

func decodeStringArray(raw string) []string {
	out := []string{}
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func atoiDefault(raw string, fallback int) int {
	if value, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
		return value
	}
	return fallback
}
