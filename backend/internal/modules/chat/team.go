package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	coreagent "simo/internal/core/agent"
	"simo/internal/core/eventlog"
	coresession "simo/internal/core/session"
	coretask "simo/internal/core/task"
	"simo/internal/platform/httpserver"
)

func (m *Module) registerTeamHTTP(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/sessions/{id}/team", m.handleSessionTeam)
	mux.HandleFunc("GET /api/teams/{id}", m.handleTeamGet)
	mux.HandleFunc("GET /api/teams/{id}/members", m.handleTeamMembers)
	mux.HandleFunc("GET /api/teams/{id}/messages", m.handleTeamMessages)
	mux.HandleFunc("GET /api/teams/{id}/deliverables", m.handleTeamDeliverables)
	mux.HandleFunc("GET /api/teams/{id}/triggers", m.handleTeamTriggers)
}

func (m *Module) teamForSession(ctx context.Context, sessionID string) (map[string]any, []map[string]any, error) {
	var teamID, name, lead string
	var statusValue string
	var createdAt, updatedAt int64
	err := m.store.QueryRow(ctx, `SELECT id,name,lead_session_id,status,created_at,updated_at FROM teams
		WHERE lead_session_id=? OR id IN (SELECT team_id FROM team_members WHERE session_id=?) LIMIT 1`,
		sessionID, sessionID).Scan(&teamID, &name, &lead, &statusValue, &createdAt, &updatedAt)
	if err == sql.ErrNoRows {
		return nil, []map[string]any{}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	members, err := m.teamMembers(ctx, teamID)
	if err != nil {
		return nil, nil, err
	}
	return map[string]any{"id": teamID, "name": name, "leadSessionId": lead,
		"status": statusValue, "createdAt": createdAt, "updatedAt": updatedAt}, members, nil
}

func (m *Module) teamMembers(ctx context.Context, teamID string) ([]map[string]any, error) {
	rows, err := m.store.Query(ctx, `SELECT m.id,m.session_id,m.role_key,m.role_type,m.agent_id,m.status,m.created_at,
		COALESCE(s.title,'') FROM team_members m LEFT JOIN sessions s ON s.id=m.session_id
		WHERE m.team_id=? ORDER BY m.created_at ASC`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0, 8)
	for rows.Next() {
		var id, sessionID, roleKey, roleType, agentID, statusValue, title string
		var createdAt int64
		if err := rows.Scan(&id, &sessionID, &roleKey, &roleType, &agentID, &statusValue, &createdAt, &title); err != nil {
			return nil, err
		} else {
			name := title
			if strings.TrimSpace(name) == "" {
				if agent, ok := coreagent.Find(strings.TrimPrefix(agentID, "agent:")); ok {
					name = agent.Name
				}
			}
			out = append(out, map[string]any{"id": id, "sessionId": sessionID, "roleKey": roleKey,
				"roleType": roleType, "agentId": agentID, "name": name, "status": statusValue,
				"createdAt": createdAt})
		}
	}
	return out, rows.Err()
}

func (m *Module) handleSessionTeam(w http.ResponseWriter, r *http.Request) {
	team, members, err := m.teamForSession(r.Context(), strings.TrimSpace(r.PathValue("id")))
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取团队失败")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "team": team, "members": members})
}

func (m *Module) handleTeamGet(w http.ResponseWriter, r *http.Request) {
	teamID := strings.TrimSpace(r.PathValue("id"))
	var name, lead, statusValue string
	var templateID string
	var templateVersion int64
	var createdAt, updatedAt int64
	if err := m.store.QueryRow(r.Context(), `SELECT name,lead_session_id,status,created_at,updated_at,template_id,template_version
		FROM teams WHERE id=?`, teamID).
		Scan(&name, &lead, &statusValue, &createdAt, &updatedAt, &templateID, &templateVersion); err != nil {
		httpserver.WriteErrorCode(w, http.StatusNotFound, "team_not_found", "团队不存在")
		return
	}
	members, err := m.teamMembers(r.Context(), teamID)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取团队成员失败")
		return
	}
	var template any
	if templateID != "" {
		template, _ = m.templateView(r.Context(), templateID)
	}
	deliverables, err := m.teamDeliverables(r.Context(), teamID)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取团队交付物失败")
		return
	}
	triggers, err := m.teamTriggers(r.Context(), teamID)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取团队触发器失败")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "team": map[string]any{
		"id": teamID, "name": name, "leadSessionId": lead, "status": statusValue,
		"templateId": templateID, "templateVersion": templateVersion,
		"createdAt": createdAt, "updatedAt": updatedAt}, "template": template, "members": members,
		"deliverables": deliverables, "triggers": triggers})
}

func (m *Module) handleTeamMembers(w http.ResponseWriter, r *http.Request) {
	teamID := strings.TrimSpace(r.PathValue("id"))
	members, err := m.teamMembers(r.Context(), teamID)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取团队成员失败")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "members": members, "total": len(members)})
}

func (m *Module) handleTeamMessages(w http.ResponseWriter, r *http.Request) {
	teamID := strings.TrimSpace(r.PathValue("id"))
	sessionID := strings.TrimSpace(r.URL.Query().Get("sessionId"))
	if err := m.requireTeamReader(r.Context(), teamID, sessionID); err != nil {
		var actionErr *actionError
		if errors.As(err, &actionErr) {
			httpserver.WriteErrorCode(w, actionErr.Status, actionErr.Code, actionErr.Message)
		} else {
			httpserver.WriteError(w, http.StatusInternalServerError, "读取团队消息权限失败")
		}
		return
	}
	rows, err := m.store.Query(r.Context(), `SELECT id,team_id,from_session_id,to_session_id,kind,
		payload_json,status,correlation_id,created_at,delivered_at FROM team_messages
		WHERE team_id=? ORDER BY created_at ASC LIMIT 200`, teamID)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取内部消息失败")
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0, 16)
	for rows.Next() {
		var id, tid, from, to, kind, payload, statusValue, correlation string
		var createdAt, deliveredAt int64
		if rows.Scan(&id, &tid, &from, &to, &kind, &payload, &statusValue, &correlation, &createdAt, &deliveredAt) == nil {
			out = append(out, map[string]any{"id": id, "teamId": tid, "fromSessionId": from,
				"toSessionId": to, "kind": kind, "payload": json.RawMessage(payload),
				"status": statusValue, "correlationId": correlation, "createdAt": createdAt,
				"deliveredAt": deliveredAt})
		}
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "messages": out, "total": len(out)})
}

func (m *Module) requireTeamReader(ctx context.Context, teamID, sessionID string) error {
	teamID, sessionID = strings.TrimSpace(teamID), strings.TrimSpace(sessionID)
	if teamID == "" || sessionID == "" {
		return &actionError{Code: "TEAM_ACCESS_DENIED", Message: "当前会话无权读取此团队消息", Status: http.StatusForbidden}
	}
	var allowed int
	if err := m.store.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM teams t JOIN sessions caller ON caller.id=? WHERE t.id=? AND
		(t.lead_session_id=caller.id OR EXISTS(SELECT 1 FROM team_members m WHERE m.team_id=t.id AND m.session_id=caller.id AND m.status='active')))`,
		sessionID, teamID).Scan(&allowed); err != nil {
		return err
	}
	if allowed == 0 {
		return &actionError{Code: "TEAM_ACCESS_DENIED", Message: "当前会话无权读取此团队消息", Status: http.StatusForbidden}
	}
	return nil
}

func (m *Module) createTeam(ctx context.Context, leadSessionID, name string, members []map[string]any) (map[string]any, []map[string]any, error) {
	leadSessionID = strings.TrimSpace(leadSessionID)
	if leadSessionID == "" {
		leadSessionID = defaultSessionID
	}
	if strings.TrimSpace(name) == "" {
		name = "团队"
	}
	if err := m.ensureTeamLead(ctx, leadSessionID); err != nil {
		return nil, nil, err
	}
	type pendingMember struct {
		id, roleKey, agentID, title string
	}
	prepared := make([]pendingMember, 0, len(members))
	children := make([]coresession.ChildCreation, 0, len(members))
	for _, member := range members {
		memberName := firstNonEmptyString(stringArg(member, "name"), stringArg(member, "title"), "成员")
		roleKey := firstNonEmptyString(stringArg(member, "roleKey"), stringArg(member, "role"), "member")
		agentID := firstNonEmptyString(stringArg(member, "agentId"), coreagent.DefaultID)
		if !strings.HasPrefix(agentID, "agent:") {
			agentID = "agent:" + agentID
		}
		prepared = append(prepared, pendingMember{id: newID("member"), roleKey: roleKey, agentID: agentID, title: memberName})
		children = append(children, coresession.ChildCreation{Title: memberName, OwnerAgentID: strings.TrimPrefix(agentID, "agent:")})
	}
	creator, ok := m.sessions.(coresession.AtomicChildCreator)
	if !ok {
		return nil, nil, fmt.Errorf("会话服务不支持团队的原子创建")
	}
	now := time.Now().UnixMilli()
	teamID := newID("team")
	createdSessions, err := creator.CreateChildrenWith(ctx, leadSessionID, children, func(tx *sql.Tx, sessions []coresession.Session) error {
		if len(sessions) != len(prepared) {
			return fmt.Errorf("团队成员会话数量不匹配")
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO teams(id,name,lead_session_id,status,created_at,updated_at)
			VALUES (?,?,?, 'active', ?, ?)`, teamID, name, leadSessionID, now, now)
		if err != nil {
			return err
		}
		for i, member := range prepared {
			if _, err := tx.ExecContext(ctx, `INSERT INTO team_members(id,team_id,session_id,role_key,role_type,agent_id,status,created_at)
				VALUES (?,?,?,?, 'generic', ?, 'active', ?)`, member.id, teamID, sessions[i].ID,
				member.roleKey, member.agentID, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	teamMembers := make([]map[string]any, 0, len(prepared))
	for i, member := range prepared {
		teamMembers = append(teamMembers, map[string]any{"id": member.id, "sessionId": createdSessions[i].ID,
			"roleKey": member.roleKey, "roleType": "generic", "agentId": member.agentID,
			"name": member.title, "status": "active", "createdAt": now})
		m.emitInternal(ctx, "team.member.added", map[string]any{"teamId": teamID, "sessionId": createdSessions[i].ID, "agentId": member.agentID})
	}
	m.emitInternal(ctx, "team.created", map[string]any{"teamId": teamID, "leadSessionId": leadSessionID, "sessionId": leadSessionID})
	return map[string]any{"id": teamID, "name": name, "leadSessionId": leadSessionID, "status": "active", "createdAt": now, "updatedAt": now}, teamMembers, nil
}

func (m *Module) ensureTeamLead(ctx context.Context, leadSessionID string) error {
	// A freshly created UI conversation can still be a lazy session draft.
	// Materialize it before creating the team so child sessions have a real
	// persisted parent instead of silently failing and leaving an empty team.
	if drafts, ok := m.sessions.(coresession.DraftService); ok {
		if drafts.IsDraft(ctx, leadSessionID) {
			if _, found, err := drafts.MaterializeDraft(ctx, leadSessionID); err != nil {
				return fmt.Errorf("物化团队负责人会话失败: %w", err)
			} else if !found {
				return fmt.Errorf("团队负责人会话不存在")
			}
		} else if _, err := m.sessions.Get(ctx, leadSessionID); err != nil {
			return fmt.Errorf("团队负责人会话不存在: %w", err)
		}
	}
	return nil
}

func (m *Module) dispatchTeamTasks(ctx context.Context, callerSessionID, teamID, mutationID, goal string, rawAssignments []map[string]any) (any, error) {
	teamID, callerSessionID = strings.TrimSpace(teamID), strings.TrimSpace(callerSessionID)
	mutationID, goal = strings.TrimSpace(mutationID), strings.TrimSpace(goal)
	if teamID == "" || callerSessionID == "" || mutationID == "" || goal == "" {
		return nil, &actionError{Code: "INVALID_TEAM_TASK_BATCH", Message: "团队、目标与幂等编号均为必填项", Status: http.StatusBadRequest}
	}
	if len(rawAssignments) < 2 || len(rawAssignments) > 3 {
		return nil, &actionError{Code: "INVALID_TEAM_TASK_BATCH", Message: "一次并行派发需要选择 2 到 3 名团队成员", Status: http.StatusBadRequest}
	}
	var leadSessionID, teamStatus string
	if err := m.store.QueryRow(ctx, `SELECT lead_session_id,status FROM teams WHERE id=?`, teamID).Scan(&leadSessionID, &teamStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, &actionError{Code: "TEAM_NOT_FOUND", Message: "团队不存在", Status: http.StatusNotFound}
		}
		return nil, err
	}
	if teamStatus != "active" || leadSessionID != callerSessionID {
		return nil, &actionError{Code: "TEAM_ACCESS_DENIED", Message: "只有当前团队负责人会话可以并行派发任务", Status: http.StatusForbidden}
	}
	creator, ok := m.taskSvc.(coretask.TeamBatchCreator)
	if !ok {
		return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "当前任务服务不支持团队批量派发", Status: http.StatusNotImplemented}
	}
	assignments := make([]coretask.TeamTaskAssignment, 0, len(rawAssignments))
	seen := make(map[string]bool, len(rawAssignments))
	for _, raw := range rawAssignments {
		memberID := strings.TrimSpace(stringArg(raw, "memberId"))
		if memberID == "" || seen[memberID] {
			return nil, &actionError{Code: "INVALID_TEAM_TASK_BATCH", Message: "团队成员选择无效或重复", Status: http.StatusBadRequest}
		}
		seen[memberID] = true
		var sessionID, roleKey, memberTitle, executorAgentID string
		var archived int
		err := m.store.QueryRow(ctx, `SELECT m.session_id,m.role_key,COALESCE(s.title,''),s.archived,m.agent_id
			FROM team_members m JOIN sessions s ON s.id=m.session_id JOIN teams t ON t.id=m.team_id
			WHERE m.id=? AND m.team_id=? AND m.status='active' AND t.status='active'`, memberID, teamID).
			Scan(&sessionID, &roleKey, &memberTitle, &archived, &executorAgentID)
		if errors.Is(err, sql.ErrNoRows) || archived != 0 {
			return nil, &actionError{Code: "TEAM_ACCESS_DENIED", Message: "任务只能分派给当前团队的有效成员会话", Status: http.StatusForbidden}
		}
		if err != nil {
			return nil, err
		}
		title := firstNonEmptyString(stringArg(raw, "title"), memberTitle+"任务")
		roleGoal := firstNonEmptyString(roleKey, memberTitle) + "：" + goal
		assignments = append(assignments, coretask.TeamTaskAssignment{
			MemberID: memberID, SessionID: sessionID, ExecutorAgentID: executorAgentID, Title: title, Goal: roleGoal,
		})
	}
	result, err := creator.CreateTeamBatch(ctx, coretask.TeamBatchCreateInput{
		TeamID: teamID, SessionID: callerSessionID, ClientMutationID: mutationID,
		Goal: goal, Assignments: assignments,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"teamId": teamID, "batchId": result.BatchID, "messageId": result.MessageID,
		"tasks": result.Tasks, "idempotent": result.Idempotent,
	}, nil
}

func (m *Module) sendTeamMessage(ctx context.Context, teamID, fromSessionID, toSessionID, content, idempotencyKey string) (map[string]any, error) {
	teamID = strings.TrimSpace(teamID)
	fromSessionID = strings.TrimSpace(fromSessionID)
	toSessionID = strings.TrimSpace(toSessionID)
	content = strings.TrimSpace(content)
	if teamID == "" || fromSessionID == "" || toSessionID == "" || content == "" {
		return nil, fmt.Errorf("teamId/from/to/content 不能为空")
	}
	var memberCount int
	_ = m.store.QueryRow(ctx, `SELECT COUNT(DISTINCT session_id) FROM team_members
		WHERE team_id=? AND status='active' AND session_id IN (?,?)`, teamID, fromSessionID, toSessionID).Scan(&memberCount)
	if memberCount < 2 {
		return nil, &actionError{Code: "TEAM_ACCESS_DENIED", Message: "内部消息仅允许有效团队成员之间发送", Status: http.StatusForbidden}
	}
	if idempotencyKey == "" {
		idempotencyKey = "teammsg:" + teamID + ":" + fromSessionID + ":" + toSessionID + ":" + contentHashString(content)
	}
	now := time.Now().UnixMilli()
	messageID := newID("tmsg")
	payload, _ := json.Marshal(map[string]any{"content": content})
	status := "delivered"
	duplicate := errors.New("team message already delivered")
	write := func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `INSERT INTO team_messages(
			id,team_id,from_session_id,to_session_id,kind,payload_json,status,correlation_id,idempotency_key,created_at,delivered_at)
			VALUES (?,?,?,?, 'direct', ?, 'delivered', ?, ?, ?, ?)
			ON CONFLICT(idempotency_key) DO NOTHING`,
			messageID, teamID, fromSessionID, toSessionID, string(payload), messageID, idempotencyKey, now, now)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err == nil && affected == 0 {
			return duplicate
		}
		return err
	}
	var err error
	if m.events == nil {
		err = m.store.Write(ctx, write)
	} else {
		entries := []eventlog.Entry{{Type: eventlog.TypeTeamMessageDelivered, Payload: map[string]any{
			"teamId": teamID, "messageId": messageID, "fromSessionId": fromSessionID,
			"toSessionId": toSessionID, "sessionId": toSessionID,
		}}}
		durable, commitErr := m.events.AppendWith(ctx, entries, write)
		if len(durable) == 0 {
			err = commitErr
		}
	}
	if errors.Is(err, duplicate) {
		err = m.store.QueryRow(ctx, `SELECT id, created_at, status FROM team_messages WHERE idempotency_key=?
			AND team_id=? AND from_session_id=? AND to_session_id=? AND kind='direct' AND payload_json=?`,
			idempotencyKey, teamID, fromSessionID, toSessionID, string(payload)).Scan(&messageID, &now, &status)
		if errors.Is(err, sql.ErrNoRows) {
			err = &actionError{Code: "TEAM_MESSAGE_REQUEST_CONFLICT", Message: "投递标识已用于其他请求", Status: http.StatusConflict}
		}
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": messageID, "teamId": teamID, "fromSessionId": fromSessionID,
		"toSessionId": toSessionID, "content": content, "status": status, "createdAt": now}, nil
}

func contentHashString(text string) string {
	// 稳定短键即可；避免依赖 chat 外部的 hash 工具。
	var h uint64 = 1469598103934665603
	for _, b := range []byte(text) {
		h ^= uint64(b)
		h *= 1099511628211
	}
	return fmt.Sprintf("%x", h)
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func (m *Module) createMockTeam(ctx context.Context, leadSessionID string) string {
	team, members, err := m.createTeam(ctx, leadSessionID, "演示团队", []map[string]any{
		{"name": "研究员", "role": "researcher", "agentId": "researcher"},
		{"name": "工程师", "role": "builder", "agentId": "builder"},
	})
	if err != nil || len(members) < 2 {
		return "团队创建失败，请稍后重试。"
	}
	teamID, _ := team["id"].(string)
	fromSession, _ := members[0]["sessionId"].(string)
	toSession, _ := members[1]["sessionId"].(string)
	_, _ = m.sendTeamMessage(ctx, teamID, fromSession, toSession, "请确认交付物标准。", "")
	return "已创建演示团队并路由内部消息；成员可各自查看会话，主窗口只保留团队摘要。"
}

func (m *Module) upsertTeamTemplate(ctx context.Context, args map[string]any) (map[string]any, error) {
	name := firstNonEmptyString(stringArg(args, "name"), "团队模板")
	templateID := stringArg(args, "templateId")
	now := time.Now().UnixMilli()
	if templateID == "" {
		templateID = newID("team-tpl")
	}
	version := 1
	var existingVersion int
	if err := m.store.QueryRow(ctx, `SELECT version FROM team_templates WHERE id=?`, templateID).Scan(&existingVersion); err == nil {
		version = existingVersion + 1
	}
	inherits := stringArg(args, "inheritsFrom")
	if inherits != "" {
		var depth int
		_ = m.store.QueryRow(ctx, `SELECT COUNT(*) FROM team_templates WHERE id=?`, inherits).Scan(&depth)
		if depth == 0 {
			return nil, fmt.Errorf("父模板不存在")
		}
		if inherits == templateID {
			return nil, fmt.Errorf("模板继承环")
		}
		if _, err := m.templateViewDepth(ctx, inherits, 1); err != nil {
			return nil, fmt.Errorf("父模板不能用于继承: %w", err)
		}
	}
	roles := anyMapList(args["roles"])
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO team_templates(id,name,version,inherits_from,base_persona,status,created_at,updated_at)
			VALUES (?,?,?,?, 'simo','active',?,?)
			ON CONFLICT(id) DO UPDATE SET name=excluded.name,version=excluded.version,inherits_from=excluded.inherits_from,updated_at=excluded.updated_at`,
			templateID, name, version, inherits, now, now)
		if err != nil {
			return err
		}
		_, _ = tx.ExecContext(ctx, `DELETE FROM team_template_roles WHERE template_id=?`, templateID)
		for index, role := range roles {
			roleKey := firstNonEmptyString(stringArg(role, "roleKey"), stringArg(role, "role"), fmt.Sprintf("role%d", index+1))
			roleType := firstNonEmptyString(stringArg(role, "roleType"), "generic")
			title := firstNonEmptyString(stringArg(role, "title"), stringArg(role, "name"), roleKey)
			agentID := firstNonEmptyString(stringArg(role, "agentId"), "")
			tools, _ := json.Marshal(role["tools"])
			inputs, _ := json.Marshal(role["inputs"])
			outputs, _ := json.Marshal(role["outputs"])
			if _, err := tx.ExecContext(ctx, `INSERT INTO team_template_roles(id,template_id,role_key,title,role_type,agent_id,
				persona_override,tools_json,model,responsibilities,inputs_json,outputs_json,inherits_from,order_index)
				VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				newID("tplrole"), templateID, roleKey, title, roleType, agentID,
				stringArg(role, "personaOverride"), string(tools), stringArg(role, "model"),
				stringArg(role, "responsibilities"), string(inputs), string(outputs), stringArg(role, "inheritsFrom"), index); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	m.emitInternal(ctx, "team.template.applied", map[string]any{"templateId": templateID, "version": version,
		"sessionId": stringArg(args, "sessionId")})
	return m.templateView(ctx, templateID)
}

func (m *Module) templateView(ctx context.Context, templateID string) (map[string]any, error) {
	return m.templateViewDepth(ctx, templateID, 0)
}

func (m *Module) templateViewDepth(ctx context.Context, templateID string, depth int) (map[string]any, error) {
	if depth > 3 {
		return nil, fmt.Errorf("模板继承超过 3 层")
	}
	var id, name, inherits, basePersona, statusValue string
	var version int
	var createdAt, updatedAt int64
	if err := m.store.QueryRow(ctx, `SELECT id,name,version,inherits_from,base_persona,status,created_at,updated_at
		FROM team_templates WHERE id=?`, templateID).Scan(&id, &name, &version, &inherits, &basePersona, &statusValue, &createdAt, &updatedAt); err != nil {
		return nil, err
	}
	rows, err := m.store.Query(ctx, `SELECT role_key,title,role_type,agent_id,persona_override,tools_json,model,
		responsibilities,inputs_json,outputs_json,inherits_from,order_index FROM team_template_roles
		WHERE template_id=? ORDER BY order_index ASC`, templateID)
	if err != nil {
		return nil, err
	}
	roles := make([]map[string]any, 0, 8)
	for rows.Next() {
		var roleKey, title, roleType, agentID, persona, tools, model, responsibilities, inputs, outputs, inheritsRole string
		var orderIndex int
		if err := rows.Scan(&roleKey, &title, &roleType, &agentID, &persona, &tools, &model,
			&responsibilities, &inputs, &outputs, &inheritsRole, &orderIndex); err != nil {
			_ = rows.Close()
			return nil, err
		}
		roles = append(roles, map[string]any{"roleKey": roleKey, "title": title, "roleType": roleType,
			"agentId": agentID, "personaOverride": persona, "tools": json.RawMessage(tools), "model": model,
			"responsibilities": responsibilities, "inputs": json.RawMessage(inputs),
			"outputs": json.RawMessage(outputs), "inheritsFrom": inheritsRole, "orderIndex": orderIndex})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	merged, incomplete, err := m.mergedTemplateRoles(ctx, inherits, roles, depth)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "name": name, "version": version, "inheritsFrom": inherits,
		"basePersona": basePersona, "status": statusValue, "createdAt": createdAt,
		"updatedAt": updatedAt, "roles": merged, "inheritanceIncomplete": incomplete}, nil
}

func (m *Module) mergedTemplateRoles(ctx context.Context, inherits string, own []map[string]any, depth int) ([]map[string]any, bool, error) {
	ownKeys := map[string]bool{}
	for _, role := range own {
		ownKeys[stringArg(role, "roleKey")] = true
	}
	merged := append([]map[string]any{}, own...)
	if strings.TrimSpace(inherits) == "" {
		return merged, false, nil
	}
	parent, err := m.templateViewDepth(ctx, inherits, depth+1)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return merged, true, nil
		}
		return nil, false, err
	}
	incomplete, _ := parent["inheritanceIncomplete"].(bool)
	if parentRoles, ok := parent["roles"].([]map[string]any); ok {
		for _, role := range parentRoles {
			if ownKeys[stringArg(role, "roleKey")] {
				continue
			}
			role["inheritedFrom"] = inherits
			merged = append(merged, role)
		}
	}
	return merged, incomplete, nil
}

func (m *Module) createTeamFromTemplate(ctx context.Context, leadSessionID, templateID string) (map[string]any, []map[string]any, error) {
	template, err := m.templateView(ctx, templateID)
	if err != nil {
		return nil, nil, err
	}
	if incomplete, _ := template["inheritanceIncomplete"].(bool); incomplete {
		return nil, nil, &actionError{Code: "TEAM_TEMPLATE_INCOMPLETE", Message: "团队模板继承不完整，请恢复父模板后重试", Status: http.StatusConflict}
	}
	roles, _ := template["roles"].([]map[string]any)
	leadSessionID = strings.TrimSpace(leadSessionID)
	if leadSessionID == "" {
		leadSessionID = defaultSessionID
	}
	if err := m.ensureTeamLead(ctx, leadSessionID); err != nil {
		return nil, nil, err
	}
	teamID := newID("team")
	now := time.Now().UnixMilli()
	type pendingMember struct {
		id, roleKey, roleType, agentID, title string
	}
	prepared := make([]pendingMember, 0, len(roles))
	children := make([]coresession.ChildCreation, 0, len(roles))
	for _, role := range roles {
		roleKey := stringArg(role, "roleKey")
		title := firstNonEmptyString(stringArg(role, "title"), roleKey)
		roleType := firstNonEmptyString(stringArg(role, "roleType"), "generic")
		agentID := stringArg(role, "agentId")
		if agentID == "" {
			agentID = roleKey
		}
		if roleType == "template" {
			agentID = "agent:" + roleKey + "-" + strings.TrimPrefix(teamID, "team-")
		} else if !strings.HasPrefix(agentID, "agent:") {
			agentID = "agent:" + agentID
		}
		prepared = append(prepared, pendingMember{id: newID("member"), roleKey: roleKey,
			roleType: roleType, agentID: agentID, title: title})
		ownerAgentID := strings.TrimPrefix(agentID, "agent:")
		if roleType == "template" {
			ownerAgentID = agentID
		}
		children = append(children, coresession.ChildCreation{Title: title, OwnerAgentID: ownerAgentID})
	}
	creator, ok := m.sessions.(coresession.AtomicChildCreator)
	if !ok {
		return nil, nil, fmt.Errorf("会话服务不支持团队模板的原子创建")
	}
	createdSessions, err := creator.CreateChildrenWith(ctx, leadSessionID, children, func(tx *sql.Tx, sessions []coresession.Session) error {
		if len(sessions) != len(prepared) {
			return fmt.Errorf("模板成员会话数量不匹配")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO teams(id,name,lead_session_id,status,created_at,updated_at,template_id,template_version)
			VALUES (?,?,?, 'active', ?, ?, ?, ?)`, teamID, stringArg(template, "name"), leadSessionID,
			now, now, templateID, intArg(template, "version", 1)); err != nil {
			return err
		}
		for i, member := range prepared {
			if _, err := tx.ExecContext(ctx, `INSERT INTO team_members(id,team_id,session_id,role_key,role_type,agent_id,status,created_at)
				VALUES (?,?,?,?,?,?, 'active', ?)`, member.id, teamID, sessions[i].ID, member.roleKey,
				member.roleType, member.agentID, now); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO team_member_roles(team_id,member_id,template_id,role_key,persona_version)
				VALUES (?,?,?,?, 'v1')`, teamID, member.id, templateID, member.roleKey); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("原子创建模板团队失败: %w", err)
	}
	team := map[string]any{"id": teamID, "name": stringArg(template, "name"), "leadSessionId": leadSessionID,
		"status": "active", "createdAt": now, "updatedAt": now, "templateId": templateID,
		"templateVersion": intArg(template, "version", 1)}
	teamMembers := make([]map[string]any, 0, len(prepared))
	m.emitInternal(ctx, "team.created", map[string]any{"teamId": teamID, "leadSessionId": leadSessionID, "sessionId": leadSessionID})
	for i, member := range prepared {
		name := member.title
		if strings.TrimSpace(name) == "" {
			if agent, ok := coreagent.Find(strings.TrimPrefix(member.agentID, "agent:")); ok {
				name = agent.Name
			}
		}
		teamMembers = append(teamMembers, map[string]any{"id": member.id, "sessionId": createdSessions[i].ID,
			"roleKey": member.roleKey, "roleType": member.roleType, "agentId": member.agentID,
			"name": name, "status": "active", "createdAt": now})
		m.emitInternal(ctx, "team.member.added", map[string]any{"teamId": teamID, "sessionId": createdSessions[i].ID,
			"agentId": member.agentID, "roleType": member.roleType})
	}
	return team, teamMembers, nil
}

// setTeamOwnerForCaller changes a member's owner and team projection together.
// A model/tool caller is authorized by its real current session, which must be
// the team's lead session; a requested target session never establishes caller
// identity. Local operator requests retain the public management capability.
func (m *Module) setTeamOwnerForCaller(ctx context.Context, callerSessionID, teamID, sessionID, agentID string) error {
	teamID = strings.TrimSpace(teamID)
	callerSessionID = strings.TrimSpace(callerSessionID)
	sessionID = strings.TrimSpace(sessionID)
	agentID = strings.TrimPrefix(strings.TrimSpace(agentID), "agent:")
	if agentID == "" {
		agentID = coreagent.DefaultID
	}
	if !coreagent.Exists(agentID) {
		return fmt.Errorf("未知 agentId")
	}
	if teamID == "" || sessionID == "" {
		return fmt.Errorf("团队和成员会话不能为空")
	}
	if m.events == nil {
		return fmt.Errorf("团队负责人事件服务不可用")
	}

	memberAgent := "agent:" + agentID
	unchanged := errors.New("team owner already matches")
	entries := []eventlog.Entry{{Type: eventlog.TypeTeamOwnerChanged, Payload: map[string]any{
		"teamId": teamID, "sessionId": sessionID, "agentId": memberAgent,
	}}}
	durable, err := m.events.AppendWith(ctx, entries, func(tx *sql.Tx) error {
		if ctx.Value(localDecisionKey{}) != true {
			var leadSessionID string
			if err := tx.QueryRowContext(ctx, `SELECT t.lead_session_id FROM teams t JOIN sessions caller ON caller.id=? AND caller.archived=0
				WHERE t.id=? AND t.status='active'`, callerSessionID, teamID).Scan(&leadSessionID); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return &actionError{Code: "TEAM_ACCESS_DENIED", Message: "只能由团队负责人更新成员负责人", Status: http.StatusForbidden}
				}
				return fmt.Errorf("读取团队负责人失败: %w", err)
			}
			if callerSessionID == "" || callerSessionID != leadSessionID {
				return &actionError{Code: "TEAM_ACCESS_DENIED", Message: "只能由团队负责人更新成员负责人", Status: http.StatusForbidden}
			}
		}
		var teamStatus, memberStatus, ownerAgent, currentMemberAgent string
		var archived int
		err := tx.QueryRowContext(ctx, `SELECT t.status,m.status,s.archived,s.owner_agent_id,m.agent_id
			FROM teams t JOIN team_members m ON m.team_id=t.id JOIN sessions s ON s.id=m.session_id
			WHERE t.id=? AND s.id=?`, teamID, sessionID).
			Scan(&teamStatus, &memberStatus, &archived, &ownerAgent, &currentMemberAgent)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("成员不存在或已退出团队")
		}
		if err != nil {
			return fmt.Errorf("读取团队成员负责人失败: %w", err)
		}
		if teamStatus != "active" || memberStatus != "active" {
			return fmt.Errorf("成员不存在或已退出团队")
		}
		if archived != 0 {
			return coresession.ErrArchived
		}
		if ownerAgent == agentID && currentMemberAgent == memberAgent {
			return unchanged
		}
		result, err := tx.ExecContext(ctx, `UPDATE sessions SET owner_agent_id=? WHERE id=? AND archived=0`, agentID, sessionID)
		if err != nil {
			return fmt.Errorf("更新成员会话负责人失败: %w", err)
		}
		if changed, err := result.RowsAffected(); err != nil {
			return err
		} else if changed != 1 {
			return fmt.Errorf("成员会话不存在或已归档")
		}
		result, err = tx.ExecContext(ctx, `UPDATE team_members SET agent_id=? WHERE team_id=? AND session_id=? AND status='active'`,
			memberAgent, teamID, sessionID)
		if err != nil {
			return fmt.Errorf("更新团队成员负责人失败: %w", err)
		}
		if changed, err := result.RowsAffected(); err != nil {
			return err
		} else if changed != 1 {
			return fmt.Errorf("成员不存在或已退出团队")
		}
		return nil
	})
	if len(durable) > 0 || errors.Is(err, unchanged) {
		return nil
	}
	return err
}

type teamTrigger struct {
	id, team, from, to, status string
	retries, maxRetries        int
}

type teamMemberLookup func(context.Context, string, ...any) *sql.Row

// Older triggers contain either a member ID or a session ID. Resolve both
// forms inside the owning team, with a direct member ID taking precedence.
func teamTriggerMember(ctx context.Context, query teamMemberLookup, teamID, ref string) (string, bool, error) {
	var sessionID string
	var archived bool
	err := query(ctx, `SELECT m.session_id, s.archived
		FROM team_members m JOIN sessions s ON s.id=m.session_id
		JOIN teams t ON t.id=m.team_id AND t.status='active'
		WHERE m.team_id=? AND m.status='active' AND (m.id=? OR m.session_id=?)
		ORDER BY CASE WHEN m.id=? THEN 0 ELSE 1 END LIMIT 1`, teamID, ref, ref, ref).Scan(&sessionID, &archived)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, &actionError{Code: "TEAM_TRIGGER_MEMBER_DENIED", Message: "投递要求同一团队的有效成员", Status: http.StatusForbidden}
	}
	return sessionID, archived, err
}

func teamTriggerTarget(ctx context.Context, query teamMemberLookup, trigger teamTrigger) (string, bool, error) {
	_, archived, err := teamTriggerMember(ctx, query, trigger.team, trigger.from)
	if err != nil {
		return "", false, err
	}
	if archived {
		return "", false, &actionError{Code: "TEAM_TRIGGER_MEMBER_DENIED", Message: "来源成员会话已归档", Status: http.StatusForbidden}
	}
	return teamTriggerMember(ctx, query, trigger.team, trigger.to)
}

func (m *Module) createTeamTrigger(ctx context.Context, teamID, fromMember, toMember, content, idempotencyKey string) (map[string]any, error) {
	trigger := teamTrigger{id: newID("trigger"), team: strings.TrimSpace(teamID), from: strings.TrimSpace(fromMember), to: strings.TrimSpace(toMember)}
	if idempotencyKey == "" {
		idempotencyKey = "trigger:" + trigger.team + ":" + trigger.from + ":" + trigger.to + ":" + contentHashString(content)
	}
	now := time.Now().UnixMilli()
	action, _ := json.Marshal(map[string]any{"content": content})
	var actualID string
	err := m.store.Write(ctx, func(tx *sql.Tx) error {
		_, archived, err := teamTriggerTarget(ctx, tx.QueryRowContext, trigger)
		if err != nil {
			return err
		}
		if archived {
			return &actionError{Code: "TEAM_TRIGGER_TARGET_ARCHIVED", Message: "目标会话已归档，请先恢复", Status: http.StatusConflict}
		}
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO team_triggers(id,team_id,from_member_id,to_member_id,on_event,
			condition_json,action_json,status,retry_count,max_retries,idempotency_key,created_at,updated_at)
			VALUES (?,?,?,?, 'deliverable_ready','{}',?,'active',0,2,?,?,?)`,
			trigger.id, trigger.team, trigger.from, trigger.to, string(action), idempotencyKey, now, now)
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT id FROM team_triggers WHERE idempotency_key=? AND team_id=?
			AND from_member_id=? AND to_member_id=? AND action_json=?`, idempotencyKey, trigger.team, trigger.from, trigger.to, string(action)).Scan(&actualID)
		if errors.Is(err, sql.ErrNoRows) {
			return &actionError{Code: "TEAM_TRIGGER_REQUEST_CONFLICT", Message: "投递标识已用于其他请求", Status: http.StatusConflict}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": actualID, "teamId": trigger.team, "fromMemberId": trigger.from,
		"toMemberId": trigger.to, "status": "active", "maxRetries": 2}, nil
}

func (m *Module) readTeamTrigger(ctx context.Context, id string) (teamTrigger, error) {
	trigger := teamTrigger{id: id}
	err := m.store.QueryRow(ctx, `SELECT team_id,from_member_id,to_member_id,status,retry_count,max_retries
		FROM team_triggers WHERE id=?`, id).Scan(&trigger.team, &trigger.from, &trigger.to, &trigger.status, &trigger.retries, &trigger.maxRetries)
	if errors.Is(err, sql.ErrNoRows) {
		err = &actionError{Code: "TEAM_TRIGGER_NOT_FOUND", Message: "触发器不存在", Status: http.StatusNotFound}
	}
	return trigger, err
}

var errTeamTriggerClaimLost = errors.New("team trigger claim lost")

func (t teamTrigger) updateAttempt(ctx context.Context, tx *sql.Tx, status string, now int64) error {
	res, err := tx.ExecContext(ctx, `UPDATE team_triggers SET status=?,retry_count=retry_count+1,updated_at=?
		WHERE id=? AND team_id=? AND from_member_id=? AND to_member_id=?
		AND status=? AND retry_count=? AND retry_count<max_retries`, status, now, t.id, t.team, t.from, t.to, t.status, t.retries)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		err = errTeamTriggerClaimLost
	}
	return err
}

func (m *Module) fireTeamTrigger(ctx context.Context, triggerID, artifactID, summary string) (map[string]any, error) {
	trigger, err := m.readTeamTrigger(ctx, triggerID)
	if err != nil {
		return nil, err
	}
	if trigger.status == "fired" {
		return replayTeamTrigger(triggerID), nil
	}
	if trigger.retries >= trigger.maxRetries {
		return nil, &actionError{Code: "TEAM_TRIGGER_RETRIES_EXHAUSTED", Message: "触发器重试已达上限", Status: http.StatusConflict}
	}
	toSession, archived, err := teamTriggerTarget(ctx, m.store.QueryRow, trigger)
	if err != nil {
		return nil, err
	}
	if archived {
		return m.rejectTeamTrigger(ctx, trigger, toSession, "目标会话已归档，请先恢复")
	}

	deliverableID := newID("deliv")
	write := func(ctx context.Context, tx *sql.Tx, turn TurnRecord) error {
		currentTarget, archived, err := teamTriggerTarget(ctx, tx.QueryRowContext, trigger)
		if err != nil {
			return err
		}
		if currentTarget != toSession || turn.SessionID != toSession || archived {
			return &actionError{Code: "TEAM_TRIGGER_TARGET_CHANGED", Message: "投递目标已变更或归档", Status: http.StatusConflict}
		}
		if err := trigger.updateAttempt(ctx, tx, "fired", turn.StartedAt); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO team_deliverables(id,team_id,from_member_id,to_member_id,kind,
			artifact_id,ref_path,summary,status,created_at) VALUES (?,?,?,?, 'artifact', ?, '', ?, 'ready', ?)`,
			deliverableID, trigger.team, trigger.from, trigger.to, artifactID, summary, turn.StartedAt)
		return err
	}
	_, err = m.startTurnInternalWithAdmission(ctx, toSession, "团队触发："+firstNonEmptyString(summary, "上游交付物已就绪"), ClassRefine, nil, "", write)
	if err != nil {
		if errors.Is(err, errTeamTriggerClaimLost) {
			return m.teamTriggerAfterClaimLost(ctx, triggerID)
		}
		var refusal *requestError
		if errors.As(err, &refusal) {
			return m.rejectTeamTrigger(ctx, trigger, toSession, refusal.message)
		}
		return nil, err
	}

	m.emitInternal(ctx, "team.deliverable.ready", map[string]any{
		"teamId": trigger.team, "deliverableId": deliverableID, "artifactId": artifactID,
		"fromMemberId": trigger.from, "toMemberId": trigger.to, "sessionId": toSession,
	})
	m.emitInternal(ctx, "team.trigger.fired", map[string]any{
		"triggerId": trigger.id, "teamId": trigger.team, "deliverableId": deliverableID,
		"fromMemberId": trigger.from, "toMemberId": trigger.to, "toSessionId": toSession,
		"sessionId": toSession, "started": true, "startError": "",
	})
	return map[string]any{"id": trigger.id, "status": "fired", "deliverableId": deliverableID,
		"started": true, "idempotent": false}, nil
}

func (m *Module) rejectTeamTrigger(ctx context.Context, trigger teamTrigger, toSession, reason string) (map[string]any, error) {
	err := m.store.Write(ctx, func(tx *sql.Tx) error {
		currentTarget, _, err := teamTriggerTarget(ctx, tx.QueryRowContext, trigger)
		if err != nil {
			return err
		}
		if currentTarget != toSession {
			return &actionError{Code: "TEAM_TRIGGER_TARGET_CHANGED", Message: "投递目标已变更", Status: http.StatusConflict}
		}
		return trigger.updateAttempt(ctx, tx, "failed", time.Now().UnixMilli())
	})
	if errors.Is(err, errTeamTriggerClaimLost) {
		return m.teamTriggerAfterClaimLost(ctx, trigger.id)
	}
	if err != nil {
		return nil, err
	}
	m.emitInternal(ctx, "team.trigger.failed", map[string]any{
		"triggerId": trigger.id, "teamId": trigger.team, "toSessionId": toSession,
		"sessionId": toSession, "reason": reason,
	})
	return nil, &actionError{Code: "TEAM_TRIGGER_FAILED", Message: reason, Status: http.StatusConflict}
}

func (m *Module) teamTriggerAfterClaimLost(ctx context.Context, triggerID string) (map[string]any, error) {
	trigger, err := m.readTeamTrigger(ctx, triggerID)
	if err != nil {
		return nil, err
	}
	if trigger.status == "fired" {
		return replayTeamTrigger(triggerID), nil
	}
	return nil, &actionError{Code: "TEAM_TRIGGER_STATE_CHANGED", Message: "投递状态已变更，请刷新后重试", Status: http.StatusConflict}
}

func replayTeamTrigger(id string) map[string]any {
	return map[string]any{"id": id, "status": "fired", "idempotent": true}
}

func (m *Module) handleTeamDeliverables(w http.ResponseWriter, r *http.Request) {
	deliverables, err := m.teamDeliverables(r.Context(), strings.TrimSpace(r.PathValue("id")))
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取团队交付物失败")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "deliverables": deliverables})
}

func (m *Module) handleTeamTriggers(w http.ResponseWriter, r *http.Request) {
	triggers, err := m.teamTriggers(r.Context(), strings.TrimSpace(r.PathValue("id")))
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取团队触发器失败")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "triggers": triggers})
}

func (m *Module) teamDeliverables(ctx context.Context, teamID string) ([]map[string]any, error) {
	out := make([]map[string]any, 0, 8)
	rows, err := m.store.Query(ctx, `SELECT id,from_member_id,to_member_id,kind,artifact_id,ref_path,summary,status,created_at
		FROM team_deliverables WHERE team_id=? ORDER BY created_at DESC LIMIT 100`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, from, to, kind, artifactID, refPath, summary, statusValue string
		var createdAt int64
		if err := rows.Scan(&id, &from, &to, &kind, &artifactID, &refPath, &summary, &statusValue, &createdAt); err != nil {
			return nil, err
		} else {
			out = append(out, map[string]any{"id": id, "fromMemberId": from, "toMemberId": to,
				"kind": kind, "artifactId": artifactID, "refPath": refPath, "summary": summary,
				"status": statusValue, "createdAt": createdAt})
		}
	}
	return out, rows.Err()
}

func (m *Module) teamTriggers(ctx context.Context, teamID string) ([]map[string]any, error) {
	out := make([]map[string]any, 0, 8)
	rows, err := m.store.Query(ctx, `SELECT id,from_member_id,to_member_id,on_event,status,retry_count,max_retries,idempotency_key,created_at
		FROM team_triggers WHERE team_id=? ORDER BY created_at DESC LIMIT 100`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, from, to, onEvent, statusValue, idempotencyKey string
		var retryCount, maxRetries int
		var createdAt int64
		if err := rows.Scan(&id, &from, &to, &onEvent, &statusValue, &retryCount, &maxRetries, &idempotencyKey, &createdAt); err != nil {
			return nil, err
		} else {
			out = append(out, map[string]any{"id": id, "fromMemberId": from, "toMemberId": to,
				"onEvent": onEvent, "status": statusValue, "retryCount": retryCount,
				"maxRetries": maxRetries, "idempotencyKey": idempotencyKey, "createdAt": createdAt})
		}
	}
	return out, rows.Err()
}

var _ coresession.Session
