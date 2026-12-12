package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	coreagent "simo/internal/core/agent"
	corememory "simo/internal/core/memory"
	coresession "simo/internal/core/session"
)

// executeMemoryAction implements the M20 read/owner actions whose data lives
// in the memory and session stores. The SQL here deliberately mirrors the
// corresponding public memory projections so action callers get the same
// result shape and error boundaries.
func (m *Module) executeMemoryAction(ctx context.Context, sessionID, name string, args map[string]any) (any, error) {
	switch name {
	case "memory.search":
		if m.memory == nil {
			return corememory.SearchResult{}, nil
		}
		req := corememory.SearchRequest{
			Query: stringArg(args, "q"),
			Limit: intArg(args, "limit", 20), MaxChars: intArg(args, "maxChars", 0),
		}
		// A model/tool action is scoped to the session running that turn. Only
		// an authenticated local operator keeps the historical unscoped search
		// behavior of the public browser endpoint.
		if ctx.Value(localDecisionKey{}) != true {
			req.SessionID = firstNonEmpty(strings.TrimSpace(sessionID), defaultSessionID)
			req.AgentID = m.sessionOwnerAgentID(ctx, req.SessionID)
			// The memory service expands this session context with its global,
			// session, agent and task scopes. Never let model supplied scope names
			// widen that allowlist to a sibling session or arbitrary domain. Keep
			// the explicit scopes too, so pre-v3 service configurations still fail
			// closed instead of falling back to an unscoped search.
			req.Scopes = []string{"global", "domain:session-" + req.SessionID,
				"domain:agent-" + canonicalAgentID(req.AgentID)}
		} else {
			req.Scopes = memoryActionScopes(stringArg(args, "scope"))
		}
		return m.memory.Search(ctx, req)

	case "memory.timeline":
		id := strings.TrimSpace(stringArg(args, "id"))
		if id == "" {
			return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "id 为必填项", Status: http.StatusBadRequest}
		}
		if m.memory == nil || m.store == nil {
			return nil, &actionError{Code: "NOT_FOUND", Message: "记忆模块未启用", Status: http.StatusNotFound}
		}
		query := `SELECT fact_key,predicate,qualifier_json,active_memory_id,active_since,
			disputed_memory_ids_json FROM entity_facts WHERE subject_entity=?`
		queryArgs := []any{id}
		if ctx.Value(localDecisionKey{}) != true {
			sessionID = firstNonEmpty(strings.TrimSpace(sessionID), defaultSessionID)
			owner := m.sessionOwnerAgentID(ctx, sessionID)
			factVisible, factArgs := memoryFactVisibilitySQL("entity_facts", sessionID, owner)
			query += ` AND ` + factVisible
			queryArgs = append(queryArgs, factArgs...)
		}
		query += ` ORDER BY active_since ASC`
		rows, err := m.store.Query(ctx, query, queryArgs...)
		if err != nil {
			return nil, memoryActionInternal("读取实体时间线失败")
		}
		defer rows.Close()
		facts := make([]map[string]any, 0, 8)
		for rows.Next() {
			var factKey, predicate, qualifier, activeMemory, disputed string
			var activeSince int64
			if err := rows.Scan(&factKey, &predicate, &qualifier, &activeMemory, &activeSince, &disputed); err != nil {
				return nil, memoryActionInternal("读取实体时间线失败")
			}
			facts = append(facts, map[string]any{
				"factKey": factKey, "predicate": predicate, "qualifier": qualifier,
				"activeMemoryId": activeMemory, "activeSince": activeSince,
				"disputedMemoryIds": memoryActionStringArray(disputed),
			})
		}
		if err := rows.Err(); err != nil {
			return nil, memoryActionInternal("读取实体时间线失败")
		}
		return map[string]any{"ok": true, "facts": facts, "events": []any{}}, nil

	case "memory.agent-memory":
		id := strings.TrimSpace(stringArg(args, "id"))
		if id == "" {
			return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "id 为必填项", Status: http.StatusBadRequest}
		}
		if m.memory == nil {
			return nil, &actionError{Code: "NOT_FOUND", Message: "记忆模块未启用", Status: http.StatusNotFound}
		}
		limit := intArg(args, "limit", 20)
		if limit < 1 || limit > 100 {
			limit = 20
		}
		if ctx.Value(localDecisionKey{}) == true {
			if m.store == nil {
				return nil, &actionError{Code: "NOT_FOUND", Message: "记忆模块未启用", Status: http.StatusNotFound}
			}
			owner := canonicalAgentID(id)
			items, err := readActionRows(ctx, m.store, `SELECT id,type,sub_type AS subType,owner_agent AS ownerAgent,assertion,fact_key AS factKey,content,status,layer,importance,
				valid_from AS validFrom,valid_until AS validUntil,source,authority,created_at AS createdAt,updated_at AS updatedAt FROM memories
				WHERE owner_agent IN(?,?) AND status<>'retracted' ORDER BY updated_at DESC,id LIMIT ?`, "agent:"+owner, owner, limit)
			if err != nil {
				return nil, memoryActionInternal("读取智能体记忆失败")
			}
			return map[string]any{"ok": true, "items": items}, nil
		}
		sessionID = firstNonEmpty(strings.TrimSpace(sessionID), defaultSessionID)
		owner := m.sessionOwnerAgentID(ctx, sessionID)
		items, err := m.memory.Items(ctx, corememory.ItemFilter{
			Status: "all", Limit: limit, SessionID: sessionID, AgentID: owner, OwnerAgent: id,
		})
		if err != nil {
			return nil, memoryActionInternal("读取智能体记忆失败")
		}
		allowed, err := m.visibleMemoryIDs(ctx, items, sessionID, owner)
		if err != nil {
			return nil, memoryActionInternal("核验智能体记忆范围失败")
		}
		visible := make([]map[string]any, 0, limit)
		for _, item := range items {
			if canonicalAgentID(item.OwnerAgent) != canonicalAgentID(id) || !allowed[item.ID] || item.Status == "retracted" {
				continue
			}
			visible = append(visible, agentMemoryProjection(item))
			if len(visible) == limit {
				break
			}
		}
		return map[string]any{"ok": true, "items": visible}, nil

	case "memory.entity.get":
		id := strings.TrimSpace(stringArg(args, "id"))
		if id == "" {
			return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "id 为必填项", Status: http.StatusBadRequest}
		}
		if m.memory == nil || m.store == nil {
			return nil, &actionError{Code: "NOT_FOUND", Message: "记忆模块未启用", Status: http.StatusNotFound}
		}
		local := ctx.Value(localDecisionKey{}) == true
		if !local {
			sessionID = firstNonEmpty(strings.TrimSpace(sessionID), defaultSessionID)
		}
		entity, err := m.readActionEntity(ctx, id, sessionID, local)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, &actionError{Code: "not_found", Message: "实体不存在或当前会话不可见", Status: http.StatusNotFound}
			}
			return nil, memoryActionInternal("读取实体失败")
		}
		return entity, nil

	case "memory.list":
		if m.memory == nil {
			return nil, &actionError{Code: "NOT_FOUND", Message: "记忆模块未启用", Status: http.StatusNotFound}
		}
		operator := ctx.Value(localDecisionKey{}) == true
		if !operator {
			sessionID = firstNonEmpty(strings.TrimSpace(sessionID), defaultSessionID)
		}
		query := strings.TrimSpace(stringArg(args, "q"))
		requestedScopes := memoryActionScopes(stringArg(args, "scope"))
		status := strings.TrimSpace(stringArg(args, "status"))
		if status == "" {
			status = "active"
		}
		limit := intArg(args, "limit", 100)
		if limit < 1 || limit > 500 {
			limit = 100
		}
		filter := corememory.ItemFilter{Status: status, Scopes: strings.Join(requestedScopes, ","), Query: query, Limit: limit}
		if !operator {
			filter.SessionID = sessionID
			filter.AgentID = m.sessionOwnerAgentID(ctx, sessionID)
		}
		items, err := m.memory.Items(ctx, filter)
		if err != nil {
			return nil, memoryActionInternal("读取记忆条目失败")
		}
		allowed := map[string]bool{}
		if !operator {
			var err error
			allowed, err = m.visibleMemoryIDs(ctx, items, sessionID, filter.AgentID)
			if err != nil {
				return nil, memoryActionInternal("核验记忆条目范围失败")
			}
		}
		filtered := make([]corememory.Item, 0, limit)
		for _, item := range items {
			if status != "all" && item.Status != status {
				continue
			}
			if query != "" && !strings.Contains(strings.ToLower(item.Content), strings.ToLower(query)) {
				continue
			}
			if len(requestedScopes) > 0 && !memoryScopeMatches(item.Scope, requestedScopes) {
				continue
			}
			if !operator && !allowed[item.ID] {
				continue
			}
			filtered = append(filtered, item)
			if len(filtered) == limit {
				break
			}
		}
		return map[string]any{"ok": true, "items": filtered, "total": len(filtered),
			"query": map[string]any{"q": query, "scope": stringArg(args, "scope"), "status": status, "limit": limit}}, nil

	case "memory.canonical":
		id := strings.TrimSpace(stringArg(args, "id"))
		if id == "" {
			return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "id 为必填项", Status: http.StatusBadRequest}
		}
		if m.memory == nil || m.store == nil {
			return nil, &actionError{Code: "NOT_FOUND", Message: "记忆模块未启用", Status: http.StatusNotFound}
		}
		var canonicalID, key, text, rawRefs, frame, status, version string
		var createdAt int64
		canonicalQuery := `SELECT id,canonical_key,canonical_text,raw_refs_json,frame_json,status,canonicalizer_version,created_at
			FROM canonical_units WHERE id=?`
		canonicalArgs := []any{id}
		if ctx.Value(localDecisionKey{}) != true {
			sessionID = firstNonEmpty(strings.TrimSpace(sessionID), defaultSessionID)
			canonicalQuery += ` AND EXISTS (SELECT 1 FROM json_each(canonical_units.raw_refs_json) rr
				JOIN raw_messages rm ON rm.id=rr.value WHERE rm.session_id=?)`
			canonicalArgs = append(canonicalArgs, sessionID)
		}
		err := m.store.QueryRow(ctx, canonicalQuery, canonicalArgs...).Scan(&canonicalID, &key, &text, &rawRefs, &frame, &status, &version, &createdAt)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, &actionError{Code: "not_found", Message: "canonical 不存在", Status: http.StatusNotFound}
		}
		if err != nil {
			return nil, memoryActionInternal("读取记忆来源失败")
		}
		mentionQuery := `SELECT id,entity_id AS entityId,mention_text AS mentionText,role,resolved,confidence
			FROM mentions WHERE canonical_id=?`
		mentionArgs := []any{id}
		if ctx.Value(localDecisionKey{}) != true {
			mentionQuery += ` AND EXISTS (SELECT 1 FROM raw_messages rm WHERE rm.id=mentions.raw_id AND rm.session_id=?)`
			mentionArgs = append(mentionArgs, sessionID)
		}
		mentionQuery += ` ORDER BY id`
		mentions, err := readActionRows(ctx, m.store, mentionQuery, mentionArgs...)
		if err != nil {
			return nil, memoryActionInternal("读取来源实体引用失败")
		}
		for _, mention := range mentions {
			mention["resolved"] = mention["resolved"] != int64(0)
		}
		refs := memoryActionStringArray(rawRefs)
		return map[string]any{
			"ok": true,
			"canonical": map[string]any{"id": canonicalID, "canonicalKey": key, "text": text,
				"rawRefs": refs, "frame": frame, "status": status,
				"canonicalizerVersion": version, "createdAt": createdAt},
			"rawRefs": refs, "mentions": mentions,
		}, nil

	case "agent.persona":
		id := actionID(args, sessionID)
		if ctx.Value(localDecisionKey{}) != true && strings.TrimSpace(id) != strings.TrimSpace(sessionID) {
			return nil, &actionError{Code: "TEAM_ACCESS_DENIED", Message: "会话工具只能调整当前会话负责人", Status: http.StatusForbidden}
		}
		agentID := strings.TrimSpace(stringArg(args, "agentId"))
		if agentID == "" {
			return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "agentId 为必填项", Status: http.StatusBadRequest}
		}
		if !coreagent.Exists(agentID) && !strings.HasPrefix(agentID, "agent:") {
			return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "agentId 不是已知负责人", Status: http.StatusBadRequest}
		}
		admin, ok := m.sessions.(sessionActionAdmin)
		if !ok {
			return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "负责人不可用", Status: http.StatusNotImplemented}
		}
		session, err := admin.SetOwner(ctx, id, agentID)
		if err != nil {
			return nil, sessionOwnerActionError(err)
		}
		return session, nil
	default:
		return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "记忆动作尚未实现: " + name, Status: http.StatusNotImplemented}
	}
}

// executeMemoryGetAction returns a v3 memory item by its primary key. The
// public detail endpoint is key based (not bounded by the list page size), so
// the action must not search the first 500 list results. Non-operator callers
// are checked against the same session/sensitivity visibility rule used by
// memory.search; a missing and an invisible ID have the same response.
func (m *Module) executeMemoryGetAction(ctx context.Context, sessionID string, args map[string]any) (any, error) {
	id := strings.TrimSpace(stringArg(args, "id"))
	if id == "" {
		return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "id 为必填项", Status: http.StatusBadRequest}
	}
	if m.memory == nil || m.store == nil {
		return nil, &actionError{Code: "NOT_FOUND", Message: "记忆模块未启用", Status: http.StatusNotFound}
	}
	operator := ctx.Value(localDecisionKey{}) == true
	query := `SELECT m.id,m.type,m.sub_type AS subType,m.owner_agent AS ownerAgent,m.assertion,m.attributed_to AS attributedTo,
		m.fact_key AS factKey,m.content,m.canonical_refs_json AS canonicalRefs,m.source,m.authority,m.confidence,m.status,m.version,
		m.layer,m.importance,m.strength,m.valid_from AS validFrom,m.valid_until AS validUntil,m.legacy_kind AS kind,
		m.legacy_scope AS scope,m.conflict_with_json AS conflictsWith,m.raw_refs_json AS rawRefs,m.created_at AS createdAt,m.updated_at AS updatedAt
		FROM memories m WHERE m.id=?`
	queryArgs := []any{id}
	if !operator {
		sessionID = firstNonEmpty(strings.TrimSpace(sessionID), defaultSessionID)
		visibility, visibilityArgs := memoryVisibilitySQL("m", sessionID, m.sessionOwnerAgentID(ctx, sessionID))
		query += ` AND ` + visibility
		queryArgs = append(queryArgs, visibilityArgs...)
	}
	items, err := readActionRows(ctx, m.store, query, queryArgs...)
	if err != nil {
		return nil, memoryActionInternal("读取记忆失败")
	}
	if len(items) == 0 {
		return nil, &actionError{Code: "NOT_FOUND", Message: "记忆不存在", Status: http.StatusNotFound}
	}
	item := items[0]
	canonicalRefs := memoryActionStringArray(stringArg(item, "canonicalRefs"))
	item["rawRefs"] = memoryActionStringArray(stringArg(item, "rawRefs"))
	conflictsWith := memoryActionStringArray(stringArg(item, "conflictsWith"))
	if !operator {
		var err error
		canonicalRefs, err = m.visibleCanonicalIDs(ctx, canonicalRefs, sessionID)
		if err != nil {
			return nil, memoryActionInternal("读取记忆来源失败")
		}
		conflictsWith, err = m.visibleMemoryRefIDs(ctx, conflictsWith, sessionID)
		if err != nil {
			return nil, memoryActionInternal("读取记忆争议失败")
		}
	}
	item["canonicalRefs"] = canonicalRefs
	item["conflictsWith"] = conflictsWith
	entityRows, err := readActionRows(ctx, m.store, `SELECT entity_id AS entityId FROM memory_entities WHERE memory_id=? ORDER BY entity_id`, id)
	if err != nil {
		return nil, memoryActionInternal("读取记忆实体引用失败")
	}
	entityRefs := make([]string, 0, len(entityRows))
	for _, row := range entityRows {
		entityID := stringArg(row, "entityId")
		if !operator {
			if _, err := m.readActionEntity(ctx, entityID, sessionID, false); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				return nil, memoryActionInternal("核验记忆实体引用范围失败")
			}
		}
		entityRefs = append(entityRefs, entityID)
	}
	item["entityRefs"] = entityRefs

	history, err := readActionRows(ctx, m.store, `SELECT version,content,status,created_at AS createdAt FROM memory_item_history WHERE item_id=? ORDER BY version`, id)
	if err != nil {
		return nil, memoryActionInternal("读取记忆历史失败")
	}
	attrs, err := readActionRows(ctx, m.store, `SELECT attributed_to AS attributedTo,stance,confidence,source FROM attribution WHERE memory_id=? ORDER BY created_at,id`, id)
	if err != nil {
		return nil, memoryActionInternal("读取记忆归属失败")
	}
	conflictQuery := `SELECT id,type,memory_a AS memoryA,memory_b AS memoryB,status,reason,created_at AS createdAt FROM conflicts WHERE (memory_a=? OR memory_b=?)`
	conflictArgs := []any{id, id}
	if !operator {
		visibility, visibilityArgs := memoryVisibilitySQL("other", sessionID, m.sessionOwnerAgentID(ctx, sessionID))
		conflictQuery += ` AND EXISTS (SELECT 1 FROM memories other WHERE other.id=CASE WHEN conflicts.memory_a=? THEN conflicts.memory_b ELSE conflicts.memory_a END AND ` + visibility + `)`
		conflictArgs = append(conflictArgs, id)
		conflictArgs = append(conflictArgs, visibilityArgs...)
	}
	conflictQuery += ` ORDER BY created_at,id`
	conflicts, err := readActionRows(ctx, m.store, conflictQuery, conflictArgs...)
	if err != nil {
		return nil, memoryActionInternal("读取记忆争议失败")
	}
	return map[string]any{"ok": true, "id": item["id"], "scope": item["scope"], "item": item,
		"history": history, "canonicalRefs": item["canonicalRefs"], "attribution": attrs, "conflicts": conflicts}, nil
}

// executeLegacyMemoryReadAction keeps the older read action names available
// while applying the current session visibility boundary to model callers.
// Local operators continue to use the established management projections.
func (m *Module) executeLegacyMemoryReadAction(ctx context.Context, sessionID, name string, args map[string]any) (any, error) {
	if m.memory == nil {
		switch name {
		case "memory.entities", "memory.agents", "memory.traverse", "memory.conflicts":
			return []any{}, nil
		case "memory.graph":
			return map[string]any{"nodes": []any{}, "edges": []any{}}, nil
		case "memory.pyramid":
			return map[string]any{"nodes": []any{}}, nil
		}
	}
	if ctx.Value(localDecisionKey{}) == true {
		switch name {
		case "memory.entities":
			value, err := m.memory.MemoryEntities(ctx, stringArg(args, "kind"), stringArg(args, "q"), intArg(args, "limit", 50))
			if err != nil {
				return nil, memoryActionInternal("读取实体列表失败")
			}
			return value, nil
		case "memory.graph":
			value, err := m.memory.MemoryGraph(ctx, stringArg(args, "entityId"), intArg(args, "depth", 1))
			if err != nil {
				return nil, memoryActionInternal("读取实体图失败")
			}
			return value, nil
		case "memory.pyramid":
			value, err := m.memory.MemoryPyramid(ctx, stringArg(args, "entityId"), intArg(args, "level", 0), stringArg(args, "view"))
			if err != nil {
				return nil, memoryActionInternal("读取记忆金字塔失败")
			}
			return value, nil
		case "memory.agents":
			value, err := m.memory.MemoryEntities(ctx, "agent", "", 50)
			if err != nil {
				return nil, memoryActionInternal("读取智能体实体失败")
			}
			return value, nil
		case "memory.traverse":
			value, err := m.memory.Scopes(ctx)
			if err != nil {
				return nil, memoryActionInternal("读取记忆范围失败")
			}
			return value, nil
		case "memory.conflicts":
			value, err := m.memory.Conflicts(ctx)
			if err != nil {
				return nil, memoryActionInternal("读取记忆冲突失败")
			}
			return value, nil
		}
	}
	sessionID = firstNonEmpty(strings.TrimSpace(sessionID), defaultSessionID)
	owner := m.sessionOwnerAgentID(ctx, sessionID)
	switch name {
	case "memory.entities", "memory.agents":
		if m.store == nil {
			return nil, memoryActionInternal("记忆读取不可用")
		}
		kind := strings.TrimSpace(stringArg(args, "kind"))
		if name == "memory.agents" {
			kind = "agent"
		}
		query := strings.TrimSpace(stringArg(args, "q"))
		limit := intArg(args, "limit", 50)
		if limit < 1 || limit > 100 {
			limit = 50
		}
		where := []string{"e.status='active'", "((e.sensitivity<>'sensitive' AND e.owner_agent IN(?,?)) OR EXISTS(SELECT 1 FROM memory_entities me JOIN memories m ON m.id=me.memory_id WHERE me.entity_id=e.id AND "}
		ownerAliases := memoryOwnerAliases(owner)
		visibility, visibilityArgs := memoryVisibilitySQL("m", sessionID, owner)
		where[1] += visibility + "))"
		queryArgs := append([]any{}, ownerAliases...)
		queryArgs = append(queryArgs, visibilityArgs...)
		if kind != "" {
			where = append(where, "e.kind=?")
			queryArgs = append(queryArgs, kind)
		}
		if query != "" {
			where = append(where, "(e.name LIKE ? OR e.canonical_name LIKE ?)")
			queryArgs = append(queryArgs, "%"+query+"%", "%"+query+"%")
		}
		queryArgs = append(queryArgs, limit)
		rows, err := readActionRows(ctx, m.store, `SELECT e.id,e.kind,e.name,e.canonical_name AS canonicalName,e.owner_agent AS ownerAgent,e.status FROM entities e WHERE `+
			strings.Join(where, " AND ")+` ORDER BY e.updated_at DESC LIMIT ?`, queryArgs...)
		if err != nil {
			return nil, memoryActionInternal("读取实体列表失败")
		}
		return rows, nil
	case "memory.graph":
		if m.store == nil {
			return map[string]any{"nodes": []any{}, "edges": []any{}}, nil
		}
		root := strings.TrimSpace(stringArg(args, "entityId"))
		if root == "" {
			return map[string]any{"nodes": []any{}, "edges": []any{}}, nil
		}
		if _, err := m.readActionEntity(ctx, root, sessionID, false); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return map[string]any{"nodes": []map[string]any{}, "edges": []map[string]any{}}, nil
			}
			return nil, memoryActionInternal("读取实体图失败")
		}
		graph, err := m.memory.MemoryGraph(ctx, root, intArg(args, "depth", 1))
		if err != nil {
			return nil, memoryActionInternal("读取实体图失败")
		}
		nodes, nodesOK := graph["nodes"].([]map[string]any)
		edges, edgesOK := graph["edges"].([]map[string]any)
		if !nodesOK || !edgesOK {
			return nil, memoryActionInternal("实体图投影格式无效")
		}
		visible := map[string]bool{}
		filteredNodes := make([]map[string]any, 0, len(nodes))
		for _, node := range nodes {
			id := stringArg(node, "id")
			if _, err := m.readActionEntity(ctx, id, sessionID, false); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				return nil, memoryActionInternal("核验实体图范围失败")
			}
			visible[id] = true
			filteredNodes = append(filteredNodes, node)
		}
		filteredEdges := make([]map[string]any, 0, len(edges))
		for _, edge := range edges {
			if visible[stringArg(edge, "from")] && visible[stringArg(edge, "to")] {
				filteredEdges = append(filteredEdges, edge)
			}
		}
		graph["nodes"], graph["edges"] = filteredNodes, filteredEdges
		return graph, nil
	case "memory.pyramid":
		if m.store == nil {
			return map[string]any{"nodes": []any{}}, nil
		}
		entityID := strings.TrimSpace(stringArg(args, "entityId"))
		level, view := intArg(args, "level", 0), stringArg(args, "view")
		if view == "" {
			view = "what_happened"
		}
		if _, err := m.readActionEntity(ctx, entityID, sessionID, false); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return map[string]any{"view": view, "level": level, "nodes": []map[string]any{}}, nil
			}
			return nil, memoryActionInternal("核验金字塔范围失败")
		}
		// An entity can span sessions. Check the entire node in one snapshot
		// against the source versions and the exact ordered text written by
		// refreshPyramidBucket. This also catches a missing link in a summary.
		visibility, visibilityArgs := memoryVisibilitySQL("m", sessionID, owner)
		params := append([]any{entityID, level, view}, visibilityArgs...)
		nodes, err := readActionRows(ctx, m.store, `SELECT p.id,p.level,p.view,p.text,p.coverage,p.status FROM pyramid_nodes p
			JOIN pyramid_sources s ON s.node_id=p.id
			LEFT JOIN memories m ON s.source_kind='memory' AND m.id=s.source_id AND m.version=s.source_version
			WHERE p.entity_id=? AND p.level=? AND p.view=? AND p.status='active'
			GROUP BY p.id
			HAVING COUNT(*)=COUNT(CASE WHEN `+visibility+` THEN 1 END)
			AND p.text=CASE WHEN p.level=0 AND COUNT(*)=1 THEN MAX(m.content)
				WHEN p.level>0 THEN group_concat(
				(CASE WHEN m.status='disputed' THEN '（有争议）' ELSE '' END) || m.content ||
					' [mem:' || m.id || '@' || m.version || ']', char(10) ORDER BY m.rowid) END
			ORDER BY p.created_at DESC`, params...)
		if err != nil {
			return nil, memoryActionInternal("核验记忆金字塔来源失败")
		}
		return map[string]any{"view": view, "level": level, "nodes": nodes}, nil
	case "memory.traverse":
		if m.store == nil {
			return []corememory.ScopeInfo{}, nil
		}
		visibility, visibilityArgs := memoryVisibilitySQL("m", sessionID, owner)
		rows, err := readActionRows(ctx, m.store, `SELECT m.legacy_scope AS scope,COUNT(*) AS count FROM memories m WHERE `+visibility+
			` GROUP BY m.legacy_scope ORDER BY m.legacy_scope`, visibilityArgs...)
		if err != nil {
			return nil, memoryActionInternal("读取记忆范围失败")
		}
		out := make([]corememory.ScopeInfo, 0, len(rows))
		for _, row := range rows {
			count, _ := row["count"].(int64)
			out = append(out, corememory.ScopeInfo{Scope: stringArg(row, "scope"), Count: int(count)})
		}
		return out, nil
	case "memory.conflicts":
		if m.store == nil {
			return nil, memoryActionInternal("记忆读取不可用")
		}
		conflicts, err := m.memory.Conflicts(ctx)
		if err != nil {
			return nil, memoryActionInternal("读取记忆冲突失败")
		}
		visible := make([]corememory.Conflict, 0, len(conflicts))
		for _, conflict := range conflicts {
			if len(conflict.Items) != 2 {
				continue
			}
			ids := []string{conflict.Items[0].ID, conflict.Items[1].ID}
			readable, err := m.visibleMemoryRefIDs(ctx, ids, sessionID)
			if err != nil {
				return nil, memoryActionInternal("核验记忆冲突范围失败")
			}
			if len(readable) == 2 {
				visible = append(visible, conflict)
			}
		}
		return visible, nil
	default:
		return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "记忆动作尚未实现: " + name, Status: http.StatusNotImplemented}
	}
}

func (m *Module) visibleMemoryRefIDs(ctx context.Context, ids []string, sessionID string) ([]string, error) {
	if len(ids) == 0 {
		return []string{}, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, 0, len(ids)+5)
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, id)
	}
	visibility, visibilityArgs := memoryVisibilitySQL("m", sessionID, m.sessionOwnerAgentID(ctx, sessionID))
	args = append(args, visibilityArgs...)
	rows, err := readActionRows(ctx, m.store, `SELECT m.id FROM memories m WHERE m.id IN (`+strings.Join(placeholders, ",")+") AND "+visibility, args...)
	if err != nil {
		return nil, err
	}
	visible := make(map[string]bool, len(rows))
	for _, row := range rows {
		visible[stringArg(row, "id")] = true
	}
	filtered := make([]string, 0, len(visible))
	for _, id := range ids {
		if visible[id] {
			filtered = append(filtered, id)
		}
	}
	return filtered, nil
}

func (m *Module) visibleCanonicalIDs(ctx context.Context, ids []string, sessionID string) ([]string, error) {
	if len(ids) == 0 {
		return []string{}, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, 0, len(ids)+1)
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, id)
	}
	args = append(args, sessionID)
	rows, err := readActionRows(ctx, m.store, `SELECT c.id FROM canonical_units c WHERE c.id IN (`+strings.Join(placeholders, ",")+
		`) AND EXISTS(SELECT 1 FROM json_each(c.raw_refs_json) rr JOIN raw_messages rm ON rm.id=rr.value WHERE rm.session_id=?)`, args...)
	if err != nil {
		return nil, err
	}
	visible := make(map[string]bool, len(rows))
	for _, row := range rows {
		visible[stringArg(row, "id")] = true
	}
	filtered := make([]string, 0, len(visible))
	for _, id := range ids {
		if visible[id] {
			filtered = append(filtered, id)
		}
	}
	return filtered, nil
}

func memoryActionScopes(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if scope := strings.TrimSpace(part); scope != "" {
			out = append(out, scope)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func canonicalAgentID(id string) string {
	return strings.TrimPrefix(strings.TrimSpace(id), "agent:")
}

func memoryOwnerAliases(ownerID string) []any {
	bare := canonicalAgentID(ownerID)
	return []any{bare, "agent:" + bare}
}

func memoryVisibilitySQL(alias, sessionID, ownerID string) (string, []any) {
	// Keep aligned with memory.recallVisibility: explicit readable scopes plus
	// the owner/session exception for sensitive records.
	sessionScope := "domain:session-" + sessionID
	bareOwner := canonicalAgentID(ownerID)
	return alias + `.status IN('active','disputed') AND ` + alias + `.legacy_scope IN ('global',?,?) AND
		(` + alias + `.sensitivity<>'sensitive' OR (` + alias + `.owner_agent IN(?,?) AND
		(` + alias + `.legacy_scope NOT LIKE 'domain:session-%' OR ` + alias + `.legacy_scope=?)))`,
		[]any{sessionScope, "domain:agent-" + bareOwner, bareOwner, "agent:" + bareOwner, sessionScope}
}

func memoryFactVisibilitySQL(alias, sessionID, ownerID string) (string, []any) {
	sessionScope := "domain:session-" + sessionID
	bareOwner := canonicalAgentID(ownerID)
	return alias + `.legacy_scope IN ('global',?,?) AND (` + alias + `.sensitivity<>'sensitive' OR
		(` + alias + `.owner_agent IN(?,?) AND (` + alias + `.legacy_scope NOT LIKE 'domain:session-%' OR ` + alias + `.legacy_scope=?)))`,
		[]any{sessionScope, "domain:agent-" + bareOwner, bareOwner, "agent:" + bareOwner, sessionScope}
}

func memoryScopeMatches(scope string, requested []string) bool {
	for _, candidate := range requested {
		if candidate == "domain:" || candidate == "task:" {
			if strings.HasPrefix(scope, candidate) {
				return true
			}
		} else if scope == candidate {
			return true
		}
	}
	return false
}

func agentMemoryProjection(item corememory.Item) map[string]any {
	return map[string]any{
		"id": item.ID, "type": item.Type, "subType": item.SubType, "ownerAgent": item.OwnerAgent,
		"assertion": item.Assertion, "factKey": item.FactKey, "content": item.Content,
		"status": item.Status, "layer": item.Layer, "importance": item.Importance,
		"validFrom": item.ValidFrom, "validUntil": item.ValidUntil, "source": item.Source,
		"authority": item.Authority, "createdAt": item.CreatedAt, "updatedAt": item.UpdatedAt,
	}
}

func (m *Module) visibleMemoryIDs(ctx context.Context, items []corememory.Item, sessionID, ownerID string) (map[string]bool, error) {
	visible := make(map[string]bool, len(items))
	if len(items) == 0 {
		return visible, nil
	}
	placeholders := make([]string, len(items))
	args := make([]any, 0, len(items)+5)
	for i, item := range items {
		placeholders[i] = "?"
		args = append(args, item.ID)
	}
	visibility, visibilityArgs := memoryVisibilitySQL("m", sessionID, ownerID)
	args = append(args, visibilityArgs...)
	rows, err := readActionRows(ctx, m.store, `SELECT m.id FROM memories m WHERE m.id IN (`+
		strings.Join(placeholders, ",")+") AND "+visibility, args...)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if id, ok := row["id"].(string); ok {
			visible[id] = true
		}
	}
	return visible, nil
}

func (m *Module) readActionEntity(ctx context.Context, id, sessionID string, operator bool) (map[string]any, error) {
	const fields = `id,kind,name,canonical_name AS canonicalName,owner_agent AS ownerAgent,status,created_at AS createdAt,updated_at AS updatedAt`
	query := `SELECT ` + fields + ` FROM entities e WHERE e.id=?`
	args := []any{id}
	visibility := ""
	if !operator {
		owner := m.sessionOwnerAgentID(ctx, sessionID)
		ownerAliases := memoryOwnerAliases(owner)
		memoryVisible, memoryArgs := memoryVisibilitySQL("m", sessionID, owner)
		visibility = `e.status='active' AND ((e.sensitivity<>'sensitive' AND e.owner_agent IN (?,?)) OR EXISTS (
			SELECT 1 FROM memory_entities me JOIN memories m ON m.id=me.memory_id
			WHERE me.entity_id=e.id AND ` + memoryVisible + `))`
		query += ` AND ` + visibility
		args = append(args, ownerAliases...)
		args = append(args, memoryArgs...)
	}
	entities, err := readActionRows(ctx, m.store, query, args...)
	if err != nil {
		return nil, err
	}
	if len(entities) == 0 {
		return nil, sql.ErrNoRows
	}
	queryVisibility := "1=1"
	visibleArgs := []any{id, id}
	if !operator {
		owner := m.sessionOwnerAgentID(ctx, sessionID)
		memoryVisible, memoryArgs := memoryVisibilitySQL("ov", sessionID, owner)
		queryVisibility = `EXISTS (SELECT 1 FROM entities other WHERE other.id=CASE WHEN er.from_entity=? THEN er.to_entity ELSE er.from_entity END
			AND other.status='active' AND ((other.sensitivity<>'sensitive' AND other.owner_agent IN (?,?)) OR EXISTS (SELECT 1 FROM memory_entities om JOIN memories ov ON ov.id=om.memory_id
				WHERE om.entity_id=other.id AND ` + memoryVisible + `)))`
		visibleArgs = append([]any{id, id, id}, memoryOwnerAliases(owner)...)
		visibleArgs = append(visibleArgs, memoryArgs...)
	}
	relations, err := readActionRows(ctx, m.store, `SELECT er.from_entity AS "from",er.to_entity AS "to",er.rel_type AS relType,er.source,er.confidence,er.valid_from AS validFrom,er.valid_to AS validTo
		FROM entity_relations er WHERE (er.from_entity=? OR er.to_entity=?) AND `+queryVisibility+` ORDER BY er.id`, visibleArgs...)
	if err != nil {
		return nil, err
	}
	countQuery := `SELECT mem.type,COUNT(DISTINCT mem.id) AS n FROM memories mem JOIN memory_entities me ON mem.id=me.memory_id WHERE me.entity_id=? AND mem.status<>'retracted'`
	countArgs := []any{id}
	if !operator {
		owner := m.sessionOwnerAgentID(ctx, sessionID)
		memoryVisible, memoryArgs := memoryVisibilitySQL("mem", sessionID, owner)
		countQuery += ` AND ` + memoryVisible
		countArgs = append(countArgs, memoryArgs...)
	}
	countQuery += ` GROUP BY mem.type`
	grouped, err := readActionRows(ctx, m.store, countQuery, countArgs...)
	if err != nil {
		return nil, err
	}
	counts := map[string]int64{}
	for _, row := range grouped {
		if typ, ok := row["type"].(string); ok {
			if n, ok := row["n"].(int64); ok {
				counts[typ] = n
			}
		}
	}
	recentQuery := `SELECT mem.id,mem.type,mem.content,mem.version,mem.status,mem.updated_at AS updatedAt FROM memories mem
		WHERE mem.id IN (SELECT me.memory_id FROM memory_entities me WHERE me.entity_id=?) AND mem.status<>'retracted'`
	recentArgs := []any{id}
	if !operator {
		owner := m.sessionOwnerAgentID(ctx, sessionID)
		memoryVisible, memoryArgs := memoryVisibilitySQL("mem", sessionID, owner)
		recentQuery += ` AND ` + memoryVisible
		recentArgs = append(recentArgs, memoryArgs...)
	}
	recentQuery += ` ORDER BY mem.updated_at DESC,mem.id LIMIT 20`
	recent, err := readActionRows(ctx, m.store, recentQuery, recentArgs...)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "entity": entities[0], "relations": relations, "memoryCounts": counts, "recent": recent}, nil
}

func memoryActionInternal(message string) *actionError {
	return &actionError{Code: "ACTION_INTERNAL", Message: message, Status: http.StatusInternalServerError}
}

func memoryActionStringArray(raw string) []string {
	var values []string
	if err := json.Unmarshal([]byte(raw), &values); err != nil || values == nil {
		return []string{}
	}
	return values
}

func readActionRows(ctx context.Context, store chatStore, query string, args ...any) ([]map[string]any, error) {
	rows, err := store.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	result := make([]map[string]any, 0)
	for rows.Next() {
		values := make([]any, len(columns))
		dest := make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		item := make(map[string]any, len(columns))
		for i, column := range columns {
			if raw, ok := values[i].([]byte); ok {
				item[column] = string(raw)
			} else {
				item[column] = values[i]
			}
		}
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func sessionOwnerActionError(err error) error {
	switch {
	case errors.Is(err, coresession.ErrNotFound):
		return &actionError{Code: "session_not_found", Message: "会话不存在", Status: http.StatusNotFound}
	case errors.Is(err, coresession.ErrArchived):
		return &actionError{Code: "session_archived", Message: "会话已归档（只读）", Status: http.StatusConflict}
	case strings.Contains(err.Error(), "会话参数非法"), strings.Contains(err.Error(), "未知 agentId"):
		return &actionError{Code: "INVALID_ACTION_ARGS", Message: "agentId 或会话参数非法", Status: http.StatusBadRequest}
	default:
		return memoryActionInternal("更新会话负责人失败")
	}
}
