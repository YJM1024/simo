package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	coreaction "simo/internal/core/action"
	coreagent "simo/internal/core/agent"
	"simo/internal/core/eventlog"
	coresession "simo/internal/core/session"
	"simo/internal/platform/httpserver"
	platformsystem "simo/internal/platform/system"
)

type actionError struct {
	Code    string
	Message string
	Status  int
}

func (e *actionError) Error() string { return e.Message }

type sessionActionAdmin interface {
	SetPinned(ctx context.Context, id string, pinned bool) (coresession.Session, error)
	SetOwner(ctx context.Context, id, agentID string) (coresession.Session, error)
	Archive(ctx context.Context, id string) (coresession.Session, error)
	Unarchive(ctx context.Context, id string) (coresession.Session, error)
}

var actionIndexMu sync.Mutex
var actionIndexCache string

// actionIndexText 返回紧凑动作索引（硬上限 800 字符），完整 Schema 用
// actions_describe 按需获取，执行用 actions_invoke。
func (m *Module) actionIndexText() string {
	actionIndexMu.Lock()
	defer actionIndexMu.Unlock()
	if actionIndexCache != "" {
		return actionIndexCache
	}
	index := `[actions] actions_describe 查参数，actions_invoke 执行；其余动作用 actions 列表发现。
需要用户选择/确认/填表时优先 actions_invoke chat.send_card（必须带 fallbackText），不要只发纯文本。
session: list/get/create; chat: send/list; task: list/get; workflow: list/get; schedule: list; memory: search; file: list; system: health`
	if len([]rune(index)) > 800 {
		index = string([]rune(index)[:800])
	}
	actionIndexCache = index
	return actionIndexCache
}

func (m *Module) handleActionList(w http.ResponseWriter, r *http.Request) {
	defs := coreaction.List()
	list := make([]map[string]any, 0, len(defs))
	for _, def := range defs {
		list = append(list, m.publicActionPayload(def))
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "actions": list, "count": len(list)})
}

// Global availability reflects the runtime catalog. Session permissions and
// approvals remain private to the invocation and are checked again there.
func (m *Module) publicActionPayload(def coreaction.Definition) map[string]any {
	out := actionPayload(def)
	if def.Risk == "R3" && def.DirectRestriction() == "" {
		out["policyRefusalReceipt"] = true
	}
	if def.DirectRestriction() == "" && !m.capabilityActionEnabled(def.Name) {
		out["available"], out["reason"] = false, "动作能力已禁用或不可用"
	} else if def.DirectRestriction() == "" {
		// Only catalog metadata changes when an optional service isn't installed.
		// Existing calls keep their wire contracts (including legacy empty lists).
		switch {
		case def.Namespace == "memory" && m.memory == nil:
			out["available"], out["reason"] = false, "记忆模块未启用"
		case m.taskSvc == nil && dependsOnTaskService(def):
			out["available"], out["reason"] = false, "任务模块未启用"
		}
	}
	return out
}

func dependsOnTaskService(def coreaction.Definition) bool {
	switch def.Name {
	case "session.tasks", "session.task.get", "session.task.cancel", "session.task.retry",
		"session.followups", "session.deliverables", "file.deliverables", "team.board":
		return true
	}
	return def.Namespace == "task" || def.Namespace == "workflow"
}

func actionPayload(def coreaction.Definition) map[string]any {
	var params any
	_ = json.Unmarshal(def.Params, &params)
	return map[string]any{
		"name": def.Name, "namespace": def.Namespace, "description": def.Description,
		"available": def.DirectRestriction() == "", "reason": def.DirectRestriction(),
		"refusalReceipt": def.Risk == "R4" || def.Risk == "R5",
		"params":         params, "inputSchema": params, "risk": def.Risk,
		"confirmation": def.Confirmation, "readOnly": def.ReadOnly,
		"idempotent": def.Idempotent, "httpRoute": def.HTTPRoute, "httpAliases": def.EquivalentRoutes(),
		"toolName": coreaction.ToolName(def.Name),
	}
}

func (m *Module) handleActionDescribe(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		name = strings.TrimPrefix(r.URL.Path, "/api/actions/")
	}
	def, ok := coreaction.Find(name)
	if !ok {
		httpserver.WriteErrorCode(w, http.StatusNotFound, "UNKNOWN_ACTION", "未知动作")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "action": m.publicActionPayload(def)})
}

func (m *Module) handleActionExecute(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		name = strings.TrimPrefix(r.URL.Path, "/api/actions/")
	}
	def, ok := coreaction.Find(name)
	if !ok {
		httpserver.WriteJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": map[string]any{"code": "UNKNOWN_ACTION", "message": "未知动作"}})
		return
	}
	if def.Disabled {
		httpserver.WriteJSON(w, http.StatusBadRequest, map[string]any{"ok": false,
			"error": map[string]any{"code": "edit_disabled", "message": "消息编辑/修改已禁用"}})
		return
	}
	if def.DirectRestriction() == "" && !m.capabilityActionEnabled(def.Name) {
		httpserver.WriteErrorCode(w, http.StatusForbidden, "capability_disabled", "动作能力已禁用")
		return
	}
	args := map[string]any{}
	if r.Body != nil {
		raw, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if readErr != nil {
			status := http.StatusBadRequest
			var tooLarge *http.MaxBytesError
			if errors.As(readErr, &tooLarge) {
				status = http.StatusRequestEntityTooLarge
			}
			httpserver.WriteJSON(w, status, map[string]any{"ok": false, "error": map[string]any{"code": "INVALID_ACTION_ARGS", "message": "无法读取动作参数或参数过大"}})
			return
		}
		if len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &args); err != nil {
				httpserver.WriteJSON(w, http.StatusBadRequest, map[string]any{"ok": false,
					"error": map[string]any{"code": "INVALID_ACTION_ARGS", "message": "动作参数不是合法 JSON: " + err.Error()}})
				return
			}
		}
	}
	sessionID := stringArg(args, "sessionId")
	if sessionID == "" {
		sessionID = stringArg(args, "session")
	}
	if sessionID == "" {
		sessionID = defaultSessionID
	}
	source := any("http")
	viewPageID := ""
	if origin, ok := args["source"].(map[string]any); ok && stringArg(origin, "kind") == "view" {
		if err := m.checkViewAction(r.Context(), sessionID, name, args, origin); err != nil {
			m.writeViewError(w, err)
			return
		}
		viewPageID = stringArg(origin, "pageId")
		source = map[string]any{"kind": "view", "pageId": stringArg(origin, "pageId"), "blockId": stringArg(origin, "blockId"), "actionId": stringArg(origin, "actionId")}
	}
	dryRun := boolArg(args, "dryRun") || boolArg(args, "dry_run")
	if dryRun && name != "ui.set_view" && name != "ui.view.rollback" {
		httpserver.WriteJSON(w, http.StatusOK, map[string]any{
			"ok": true, "dryRun": true, "action": name,
			"data": map[string]any{"wouldDo": "将执行 " + name, "risk": def.Risk, "args": args},
		})
		return
	}
	if def.Risk == "R4" || def.Risk == "R5" {
		if m.events == nil {
			httpserver.WriteErrorCode(w, http.StatusServiceUnavailable, "DENIED_R4_AUDIT_UNAVAILABLE", "动作已拒绝，但拒绝审计当前不可用")
			return
		}
		if _, err := m.events.Append(r.Context(), eventlog.TypeActionExecuted, map[string]any{
			"action": name, "risk": def.Risk, "sessionId": sessionID,
			"decision": "deny", "reason": "DENIED_R4",
		}); err != nil {
			httpserver.WriteErrorCode(w, http.StatusServiceUnavailable, "DENIED_R4_AUDIT_UNAVAILABLE", "动作已拒绝，但拒绝审计未能持久保存")
			return
		}
		httpserver.WriteJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": map[string]any{"code": "DENIED_R4", "message": "破坏性动作不能由动作端点直接执行"}})
		return
	}
	if def.Risk == "R3" && m.currentPermissions(sessionID).Approval == approvalNever {
		m.writePolicyDenial(w, r, def, sessionID)
		return
	}
	run := func(response http.ResponseWriter) bool {
		return m.executeAllowedHTTPAction(response, r, def, sessionID, args, source, viewPageID)
	}
	if viewPageID != "" && !def.ReadOnly && !dryRun {
		m.runViewWriteOnce(w, r, sessionID, viewPageID, name, args, run)
		return
	}
	run(w)
}

// executeAllowedHTTPAction reports whether approval failed before insertion and the action may be retried.
func (m *Module) executeAllowedHTTPAction(w http.ResponseWriter, r *http.Request, def coreaction.Definition, sessionID string, args map[string]any, source any, viewPageID string) bool {
	name := def.Name
	if def.Risk == "R3" {
		_, explicitKey := args["idempotencyKey"]
		if viewPageID == "" || explicitKey {
			return m.executeKeyedApprovalAction(w, r, def, sessionID, args, source, viewPageID != "")
		}
		if m.hasSessionGrant(r.Context(), sessionID, coreaction.ToolName(name), args) {
			data, err := m.executeAction(localDecisionContext(r), sessionID, name, args)
			if err != nil {
				m.writeActionError(w, err)
				return false
			}
			m.auditEvent(r.Context(), eventlog.TypeActionExecuted, map[string]any{"action": name, "sessionId": sessionID, "risk": def.Risk, "source": source})
			httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "action": name, "data": data})
			return false
		}
		approval, err := m.createApproval(r.Context(), sessionID, coreaction.ToolName(name), args, def.Risk, m.currentPermissions(sessionID).Sandbox)
		if err != nil {
			message := "暂时无法保存审批，请在审批列表核对"
			var writeErr *approvalWriteError
			retry := errors.As(err, &writeErr) && !writeErr.inserted
			if retry {
				message = "暂时无法保存审批，请稍后重试"
			}
			httpserver.WriteJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": map[string]any{"code": "APPROVAL_UNAVAILABLE", "message": message, "risk": def.Risk}})
			return retry
		}
		httpserver.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": map[string]any{"code": "APPROVAL_REQUIRED", "message": "该动作需要审批", "risk": def.Risk, "approvalId": approval.ID}})
		return false
	}
	var data any
	var err error
	if viewPageID != "" && def.ReadOnly {
		data, err = m.viewData(r.Context(), sessionID, viewPageID, map[string]any{"action": name, "args": args})
		if err != nil {
			m.writeViewError(w, err)
			return false
		}
	} else {
		ctx := localDecisionContext(r)
		if viewPageID != "" {
			ctx = context.WithValue(ctx, validatedViewAction{}, true)
		}
		data, err = m.executeAction(ctx, sessionID, name, args)
	}
	if err != nil {
		m.writeActionError(w, err)
		return false
	}
	audit := map[string]any{"action": name, "sessionId": sessionID, "risk": def.Risk, "source": source}
	if _, explicit := args["idempotencyKey"]; explicit {
		_, replayed := data.(actionReplay)
		audit["replay"] = replayed
	}
	m.auditEvent(r.Context(), eventlog.TypeActionExecuted, audit)
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "action": name, "data": data})
	return false
}

func (m *Module) writeActionError(w http.ResponseWriter, err error) {
	var actionErr *actionError
	if errors.As(err, &actionErr) {
		status := actionErr.Status
		if status == 0 {
			status = http.StatusBadRequest
		}
		httpserver.WriteJSON(w, status, map[string]any{"ok": false, "error": map[string]any{"code": actionErr.Code, "message": actionErr.Message}})
		return
	}
	httpserver.WriteJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": map[string]any{"code": "ACTION_INTERNAL", "message": err.Error()}})
}

// Approval decisions are only accepted on a local request made by the user.
type localDecisionKey struct{}

func localDecisionContext(r *http.Request) context.Context {
	return context.WithValue(r.Context(), localDecisionKey{}, (httpserver.IsLoopbackRequest(r) || httpserver.IsOperator(r)))
}

func (m *Module) dispatchAction(ctx context.Context, sessionID, name string, args map[string]any) (any, error) {
	if name == "schedule.list" || name == "session.decisions" {
		for _, key := range []string{"sessionId", "session"} {
			if _, given := args[key]; given && (sessionID == "" || stringArg(args, key) != sessionID) {
				return nil, scheduleActionNotFound()
			}
		}
	}
	switch name {
	case "session.move", "chat.search":
		definition, _ := coreaction.Find(name)
		return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: definition.DirectRestriction(), Status: http.StatusNotImplemented}
	case "session.overview.get", "session.overview.refresh", "chat.retract", "ui.card.get", "ui.card.versions", "session.children", "chat.history", "session.followups":
		return m.executeConversationAction(ctx, sessionID, name, args)
	case "memory.search", "memory.timeline", "memory.canonical", "agent.persona", "memory.agent-memory", "memory.entity.get", "memory.list":
		return m.executeMemoryAction(ctx, sessionID, name, args)
	case "file.upload-get", "file.upload-meta", "session.files", "file.deliverables", "session.deliverables":
		return m.executeFilesAction(ctx, sessionID, name, args)
	case "schedule.get", "schedule.update", "schedule.delete", "schedule.run-now", "task.runtime", "workflow.runtime",
		"task.list", "task.get", "task.cancel", "task.retry",
		"session.tasks", "session.task.get", "session.task.cancel", "session.task.retry",
		"task.graph", "task.plan.list", "task.plan.get", "task.plan.propose", "task.create", "task.resume", "workflow.members":
		return m.executeScheduleAction(ctx, sessionID, name, args)
	case "session.list":
		list, err := m.sessions.List(ctx)
		if err != nil {
			return nil, err
		}
		query := strings.ToLower(strings.TrimSpace(stringArg(args, "q")))
		pinned := boolArg(args, "pinned")
		filtered := make([]any, 0, len(list))
		for _, session := range list {
			if query != "" && !strings.Contains(strings.ToLower(session.Title), query) {
				continue
			}
			if pinned && !session.Pinned {
				continue
			}
			filtered = append(filtered, session)
		}
		return filtered, nil
	case "session.tree":
		tree, err := m.sessions.Tree(ctx)
		return tree, err
	case "session.get":
		id := stringArg(args, "id")
		if id == "" {
			id = sessionID
		}
		return m.sessions.Get(ctx, id)
	case "session.create":
		parent := stringArg(args, "parentId")
		if parent == "" {
			parent = defaultSessionID
		}
		return m.sessions.Create(ctx, parent, stringArg(args, "title"))
	case "session.rename":
		return m.sessions.Rename(ctx, stringArg(args, "id"), stringArg(args, "title"))
	case "session.pin", "session.unpin":
		return m.sessionPin(ctx, actionID(args, sessionID), name == "session.pin")
	case "session.archive", "session.unarchive":
		if admin, ok := m.sessions.(sessionActionAdmin); ok {
			if name == "session.archive" {
				return admin.Archive(ctx, actionID(args, sessionID))
			}
			return admin.Unarchive(ctx, actionID(args, sessionID))
		}
		return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "会话归档需由会话 API 执行", Status: http.StatusNotImplemented}
	case "session.owner.get":
		return m.sessionOwnerPayload(ctx, actionID(args, sessionID))
	case "session.owner.set", "agent.set-owner":
		return m.sessionOwnerSet(ctx, actionID(args, sessionID), stringArg(args, "agentId"))
	case "agent.list":
		return coreagent.List(), nil
	case "agent.get":
		item, ok := coreagent.Find(stringArg(args, "id"))
		if !ok {
			return nil, &actionError{Code: "UNKNOWN_AGENT", Message: "未知智能体", Status: http.StatusNotFound}
		}
		return item, nil
	case "schedule.create":
		input, err := scheduleInputForAction(sessionID, args)
		if err != nil {
			return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: err.Error(), Status: http.StatusBadRequest}
		}
		schedule, err := m.createSchedule(ctx, input)
		switch {
		case errors.Is(err, errScheduleInvalid):
			return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: err.Error(), Status: http.StatusBadRequest}
		case errors.Is(err, coresession.ErrNotFound):
			return nil, &actionError{Code: "session_not_found", Message: "会话不存在", Status: http.StatusNotFound}
		case errors.Is(err, coresession.ErrArchived):
			return nil, &actionError{Code: "session_archived", Message: "会话已归档（只读）", Status: http.StatusConflict}
		}
		return schedule, err
	case "schedule.list":
		list, err := m.listSchedulesInScope(ctx, sessionID)
		if err != nil {
			return nil, &actionError{Status: http.StatusInternalServerError, Code: "ACTION_INTERNAL", Message: "读取定时任务失败"}
		}
		out := make([]map[string]any, 0, len(list))
		for _, item := range list {
			out = append(out, map[string]any{"id": item.ID, "sessionId": item.SessionID, "title": item.Title,
				"triggerType": item.Trigger.Type, "triggerExpr": item.Trigger.Expr, "timezone": item.Trigger.Timezone,
				"prompt": item.Prompt, "enabled": item.Enabled, "nextRunAt": item.NextRunAt, "lastRunAt": item.LastRunAt,
				"lastStatus": item.LastStatus, "runCount": item.RunCount, "createdAt": item.CreatedAt, "updatedAt": item.UpdatedAt})
		}
		return out, nil
	case "session.decisions":
		list, err := m.readDecisionHistory(ctx, sessionID, false)
		if err != nil {
			return nil, &actionError{Status: http.StatusInternalServerError, Code: "ACTION_INTERNAL", Message: "读取决策失败"}
		}
		return list, nil
	case "workflow.start":
		svc := m.workflowService()
		if svc == nil {
			return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: workflowUnavailableMessage, Status: http.StatusNotImplemented}
		}
		input, err := workflowActionInput(sessionID, args)
		if err != nil {
			return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: err.Error(), Status: http.StatusBadRequest}
		}
		return svc.CreateWorkflow(ctx, input)
	case "workflow.list":
		if svc, ok := m.workflowService(), true; ok && svc != nil {
			return svc.ListWorkflows(ctx, sessionID)
		}
		return []any{}, nil
	case "workflow.get", "workflow.pause", "workflow.resume", "workflow.cancel":
		svc := m.workflowService()
		if svc == nil {
			return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "工作流不可用", Status: http.StatusNotImplemented}
		}
		switch name {
		case "workflow.get":
			return svc.GetWorkflow(ctx, stringArg(args, "id"))
		case "workflow.pause":
			return svc.PauseWorkflow(ctx, stringArg(args, "id"))
		case "workflow.resume":
			return svc.ResumeWorkflow(ctx, stringArg(args, "id"))
		default:
			return svc.CancelWorkflow(ctx, stringArg(args, "id"))
		}
	case "chat.correct":
		return nil, &actionError{Code: "edit_disabled", Message: "消息编辑/修改已禁用", Status: http.StatusBadRequest}
	case "chat.send", "chat.reply":
		text := stringArg(args, "text")
		replyTo := stringArg(args, "replyToMessageId")
		message, err := m.startTurn(ctx, sessionID, text, ClassRefine, nil, replyTo)
		if err != nil {
			return nil, err
		}
		return map[string]any{"messageId": message.ID}, nil
	case "chat.list":
		return m.listMessages(ctx, sessionID)
	case "permission.approvals", "permission.approval.get":
		return m.operatorApprovalRead(ctx, sessionID, name, args)
	case "memory.entities", "memory.agents", "memory.graph", "memory.pyramid", "memory.traverse", "memory.conflicts":
		return m.executeLegacyMemoryReadAction(ctx, sessionID, name, args)
	case "memory.get":
		return m.executeMemoryGetAction(ctx, sessionID, args)
	case "team.board":
		return m.executeTeamBoardAction(ctx, sessionID)
	case "team.get":
		return m.executeTeamReadAction(ctx, sessionID, args)
	case "team.create":
		if templateID := stringArg(args, "templateId"); templateID != "" {
			team, teamMembers, err := m.createTeamFromTemplate(ctx, sessionID, templateID)
			if err != nil {
				return nil, err
			}
			return map[string]any{"team": team, "members": teamMembers}, nil
		}
		members := anyMapList(args["members"])
		team, teamMembers, err := m.createTeam(ctx, sessionID, stringArg(args, "name"), members)
		if err != nil {
			return nil, err
		}
		return map[string]any{"team": team, "members": teamMembers}, nil
	case "team.tasks.dispatch":
		return m.dispatchTeamTasks(ctx, sessionID, stringArg(args, "teamId"), stringArg(args, "clientMutationId"),
			stringArg(args, "goal"), mapSliceArg(args, "assignments"))
	case "team.template.upsert":
		return m.upsertTeamTemplate(ctx, args)
	case "team.template.get":
		return m.templateView(ctx, stringArg(args, "id"))
	case "team.owner.set":
		if err := m.setTeamOwnerForCaller(ctx, sessionID, stringArg(args, "teamId"), stringArg(args, "sessionId"), stringArg(args, "agentId")); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	case "team.trigger.create":
		return m.createTeamTrigger(ctx, stringArg(args, "teamId"), stringArg(args, "fromMemberId"),
			stringArg(args, "toSessionId"), stringArg(args, "content"), stringArg(args, "idempotencyKey"))
	case "team.trigger.fire":
		return m.fireTeamTrigger(ctx, stringArg(args, "id"), stringArg(args, "artifactId"), stringArg(args, "summary"))
	case "team.deliverables":
		return m.teamDeliverables(ctx, stringArg(args, "id"))
	case "team.triggers":
		return m.teamTriggers(ctx, stringArg(args, "id"))
	case "team.message.send":
		fromSessionID := stringArg(args, "fromSessionId")
		// MCP/session tools execute with a server-established session context.
		// Only the authenticated single operator may orchestrate messages on
		// behalf of another team member from the UI/API.
		if ctx.Value(localDecisionKey{}) != true && fromSessionID != sessionID {
			return nil, &actionError{Code: "TEAM_ACCESS_DENIED", Message: "会话工具只能以当前会话身份发送团队消息", Status: http.StatusForbidden}
		}
		return m.sendTeamMessage(ctx, stringArg(args, "teamId"), stringArg(args, "fromSessionId"),
			stringArg(args, "toSessionId"), stringArg(args, "content"), stringArg(args, "idempotencyKey"))
	case "team.messages":
		teamID := stringArg(args, "id")
		if err := m.requireTeamReader(ctx, teamID, sessionID); err != nil {
			return nil, err
		}
		rows, err := m.store.Query(ctx, `SELECT id,from_session_id,to_session_id,kind,payload_json,status,created_at
			FROM team_messages WHERE team_id=? ORDER BY created_at ASC LIMIT 200`, teamID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := make([]map[string]any, 0, 8)
		for rows.Next() {
			var id, from, to, kind, payload, statusValue string
			var createdAt int64
			if rows.Scan(&id, &from, &to, &kind, &payload, &statusValue, &createdAt) == nil {
				out = append(out, map[string]any{"id": id, "fromSessionId": from, "toSessionId": to,
					"kind": kind, "payload": json.RawMessage(payload), "status": statusValue, "createdAt": createdAt})
			}
		}
		return out, nil
	case "permission.get":
		return m.permissionPayload(sessionID), nil
	case "permission.set":
		if err := m.permissionSet(sessionID, args); err != nil {
			return nil, err
		}
		return m.permissionPayload(sessionID), nil
	case "permission.approve", "permission.deny":
		decision := "allow_once"
		if name == "permission.deny" {
			decision = "deny"
		} else if stringArg(args, "decision") == "allow_session" {
			decision = "allow_session"
		}
		approval, err := m.resolveApproval(context.WithoutCancel(ctx), stringArg(args, "id"), decision, "action", sessionID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"approvalId": approval.ID, "decision": decision, "status": approval.Status, "result": approval.Result}, nil
	case "chat.send_card":
		result, err := m.sendCard(ctx, sessionID, args)
		if err != nil {
			return nil, cardErrorToActionError(err)
		}
		return result, nil
	case "ui.update_card":
		card, err := m.updateCard(ctx, stringArg(args, "cardId"), args)
		if err != nil {
			return nil, cardErrorToActionError(err)
		}
		return card, nil
	case "ui.theme.set", "ui.layout.set", "ui.panel.toggle", "ui.open":
		return m.executeUIAction(ctx, sessionID, name, args)
	case "ui.set_view", "ui.view.rollback":
		if name == "ui.view.rollback" {
			if stringArg(args, "mode") == "" {
				args["mode"] = "rollback"
			}
		}
		result, err := m.uiSetView(ctx, sessionID, args)
		if err != nil {
			return nil, viewActionError(err)
		}
		return result, nil
	case "ui.list_views", "ui.view.versions", "ui.view.version":
		return m.executeViewReadAction(ctx, sessionID, name, args)
	case "ui.get_view":
		result, err := m.uiGetView(ctx, sessionID, args)
		if err != nil {
			return nil, viewActionError(err)
		}
		return result, nil
	case "ui.delete_view":
		result, err := m.uiDeleteView(ctx, sessionID, args)
		if err != nil {
			return nil, viewActionError(err)
		}
		return result, nil
	case "config.get":
		cfg := m.runtimeConfigSnapshot()
		return map[string]any{"stallWarnMs": cfg.StallWarnMs, "stallPauseMs": cfg.StallPauseMs, "workflowTokenBudget": cfg.WorkflowTokenBudget, "approvalTtlMs": cfg.ApprovalTTLMs}, nil
	case "config.set":
		return m.updateRuntimeSettings(args)
	case "system.metrics":
		scope := sessionID
		if ctx.Value(localDecisionKey{}) == true {
			scope = ""
		} else if scope == "" {
			scope = defaultSessionID
		}
		result, err := m.workbenchMetrics(ctx, scope, stringArg(args, "range"), stringArg(args, "window"), stringArg(args, "tz"), stringArg(args, "timezone"))
		if err != nil {
			return nil, err
		}
		return result, nil
	case "system.health":
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		var report httpserver.HealthReport
		if m.healthProbe != nil {
			report = m.healthProbe(ctx)
		} else if m.store != nil {
			// Standalone module users do not have an application registry.
			var one int
			report.Ready = m.store.QueryRow(ctx, "SELECT 1").Scan(&one) == nil && one == 1
			report.DB = "ok"
		}
		if !report.Ready {
			return nil, &actionError{Code: "SYSTEM_NOT_READY", Status: http.StatusServiceUnavailable, Message: "服务尚未就绪"}
		}
		return map[string]any{"ok": true, "ready": report.Ready, "db": report.DB}, nil
	case "system.version":
		return map[string]any{"version": platformsystem.Version, "name": "simo"}, nil
	case "system.usage":
		if m.meter == nil {
			return map[string]any{"total": map[string]any{"totalTokens": 0}}, nil
		}
		return m.meter.Report(), nil
	case "system.stats":
		return m.statsAction(ctx, sessionID, args)
	case "system.runtime":
		return m.runtimeStatusPayload(ctx)
	case "file.upload":
		return nil, &actionError{Code: "UPLOAD_REQUIRES_MULTIPART", Message: "请通过 /api/uploads 提交文件内容", Status: http.StatusUnsupportedMediaType}
	case "file.list", "file.session-list":
		if name == "file.list" && stringArg(args, "sessionId") == "" {
			return m.listWorkspaceFiles(ctx)
		}
		if id := stringArg(args, "id"); name == "file.session-list" && id != "" && id != sessionID {
			return nil, viewActionError(viewDenied())
		}
		return m.listSessionFiles(ctx, sessionID, stringArg(args, "kind"))
	case "file.get", "file.preview", "file.download":
		files, err := m.listSessionFiles(ctx, sessionID, "")
		if err != nil {
			return nil, err
		}
		id := stringArg(args, "id")
		for _, f := range files {
			rawID := strings.TrimPrefix(strings.TrimPrefix(f.ID, "file-upload-"), "file-artifact-")
			if id != f.ID && id != rawID {
				continue
			}
			if name == "file.get" {
				return f, nil
			}
			url := f.PreviewURL
			if name == "file.download" {
				url = f.DownloadURL
			}
			return map[string]any{"file": f, "url": url}, nil
		}
		return nil, &actionError{Code: "FILE_NOT_FOUND", Message: "本会话没有该文件", Status: http.StatusNotFound}
	}
	return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "动作尚未实现: " + name, Status: http.StatusNotImplemented}
}

func (m *Module) sessionPin(ctx context.Context, id string, pinned bool) (any, error) {
	if svc, ok := m.sessions.(sessionActionAdmin); ok {
		return svc.SetPinned(ctx, id, pinned)
	}
	return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "置顶不可用", Status: http.StatusNotImplemented}
}

func (m *Module) sessionOwnerPayload(ctx context.Context, id string) (any, error) {
	session, err := m.sessions.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return map[string]any{"sessionId": session.ID, "ownerAgentId": session.OwnerAgentID}, nil
}

func (m *Module) sessionOwnerSet(ctx context.Context, id, agentID string) (any, error) {
	if svc, ok := m.sessions.(sessionActionAdmin); ok {
		return svc.SetOwner(ctx, id, agentID)
	}
	return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "负责人不可用", Status: http.StatusNotImplemented}
}

func (m *Module) permissionPayload(sessionID string) map[string]any {
	settings := m.currentPermissions(sessionID)
	return map[string]any{"sessionId": sessionID, "sandbox": settings.Sandbox, "approval": settings.Approval}
}

func (m *Module) permissionSet(sessionID string, args map[string]any) error {
	settings := m.currentPermissions(sessionID)
	if value := stringArg(args, "sandbox"); value != "" {
		if !validSandboxMode(value) {
			return &actionError{Code: "invalid_sandbox", Status: http.StatusBadRequest, Message: "沙盒模式无效"}
		}
		if value == sandboxFullAccess && settings.Sandbox != value && !boolArg(args, "confirm") && !boolArg(args, "ack") {
			return &actionError{Code: "confirmation_required", Status: http.StatusBadRequest, Message: "完整访问需要用户确认"}
		}
		settings.Sandbox = value
	}
	if value := stringArg(args, "approval"); value != "" {
		if !validApprovalMode(value) {
			return &actionError{Code: "invalid_approval", Status: http.StatusBadRequest, Message: "审批策略无效"}
		}
		settings.Approval = value
	}
	m.perms.set(sessionID, settings)
	return nil
}

func (m *Module) statsAction(ctx context.Context, sessionID string, args map[string]any) (any, error) {
	query := url.Values{"sessionId": []string{sessionID}}
	for _, key := range []string{"from", "to", "metric", "granularity"} {
		if value := stringArg(args, key); value != "" {
			query.Set(key, value)
		}
	}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/stats?"+query.Encode(), nil).WithContext(ctx)
	m.handleStats(recorder, request)
	var payload map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		return nil, err
	}
	if recorder.Code != http.StatusOK {
		return nil, &actionError{Code: "STATS_UNAVAILABLE", Status: recorder.Code, Message: "读取统计失败"}
	}
	return payload, nil
}

func (m *Module) listWorkspaceFiles(ctx context.Context) ([]map[string]any, error) {
	out := make([]map[string]any, 0, 8)
	if m.sandbox == nil {
		return out, nil
	}
	unavailable := &actionError{Code: "WORKSPACE_UNAVAILABLE", Status: http.StatusInternalServerError, Message: "无法读取工作区文件，请检查存储和权限后重试"}
	// Windows can report a missing search path for ReadDir on an ordinary
	// file. Only a genuinely absent root means no workspace was created.
	root := m.sandbox.Workspace
	info, err := os.Stat(root)
	if errors.Is(err, os.ErrNotExist) {
		if _, linkErr := os.Lstat(root); errors.Is(linkErr, os.ErrNotExist) {
			return out, nil
		}
	}
	if err != nil || !info.IsDir() {
		return nil, unavailable
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, unavailable
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return nil, unavailable
		}
		size := info.Size()
		out = append(out, map[string]any{"name": entry.Name(), "size": size, "isDir": entry.IsDir()})
	}
	sort.Slice(out, func(i, j int) bool { return fmt.Sprint(out[i]["name"]) < fmt.Sprint(out[j]["name"]) })
	return out, nil
}

func mustJSONMap(raw string) map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func anyMapList(value any) []map[string]any {
	out := make([]map[string]any, 0, 4)
	switch list := value.(type) {
	case []any:
		for _, item := range list {
			if record, ok := item.(map[string]any); ok {
				out = append(out, record)
			}
		}
	case []map[string]any:
		out = append(out, list...)
	}
	return out
}

func actionID(args map[string]any, sessionID string) string {
	if id := stringArg(args, "id"); id != "" {
		return id
	}
	if sessionID != "" {
		return sessionID
	}
	return defaultSessionID
}
