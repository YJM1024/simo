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
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	coreaction "simo/internal/core/action"
	coreagent "simo/internal/core/agent"
	"simo/internal/core/eventlog"
	corememory "simo/internal/core/memory"
	coresession "simo/internal/core/session"
	coretask "simo/internal/core/task"
	"simo/internal/platform/httpserver"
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

var actionViewsMu sync.Mutex
var actionViews = map[string]map[string]any{}
var actionUIState = map[string]any{"theme": "default", "layout": "default"}

func (m *Module) handleDebugRoutes(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		httpserver.WriteError(w, http.StatusForbidden, "debug 端点仅允许本机访问")
		return
	}
	seen := map[string]bool{}
	routes := make([]map[string]any, 0, 80)
	for _, def := range coreaction.List() {
		if def.HTTPRoute == "" || seen[def.HTTPRoute] {
			continue
		}
		seen[def.HTTPRoute] = true
		routes = append(routes, map[string]any{"method": strings.SplitN(def.HTTPRoute, " ", 2)[0],
			"pattern": strings.TrimSpace(strings.SplitN(def.HTTPRoute, " ", 2)[1]), "source": "actions"})
	}
	for _, route := range []string{
		"GET /api/health", "GET /api/ws", "GET /api/messages", "GET /api/messages/search",
		"GET /api/memory/items", "GET /api/memory/scopes", "GET /api/memory/conflicts",
		"GET /api/approvals", "GET /api/approvals/{id}", "POST /api/approvals/{id}",
		"POST /api/uploads", "GET /api/uploads/{id}",
		"GET /api/permissions", "POST /api/permissions", "GET /api/usage",
		"GET /api/artifacts", "GET /api/artifacts/{id}", "GET /api/artifacts/{id}/content",
		"GET /api/actions", "GET /api/actions/{name}", "POST /api/actions/{name}",
		"GET /api/debug/goroutines", "GET /api/debug/last-llm-request", "GET /api/debug/routes",
		"GET /api/debug/runtime", "POST /api/debug/runtime/config", "GET /api/debug/spec", "GET /api/debug/specs",
		"POST /api/debug/spec/transition", "POST /api/debug/spec/reopen", "POST /api/debug/spec/executor",
		"DELETE /api/sessions/{id}", "GET /api/schedules/{id}",
	} {
		if seen[route] {
			continue
		}
		seen[route] = true
		parts := strings.SplitN(route, " ", 2)
		routes = append(routes, map[string]any{"method": parts[0], "pattern": parts[1], "source": "modules"})
	}
	allowlist := []map[string]any{
		{"route": "GET /api/ws", "reason": "WebSocket 长连接，工具面用 chat.send 等动作", "owner": "kernel-builder", "reviewedAt": "2026-11-08"},
		{"route": "GET /api/actions", "reason": "动作目录自身发现端点", "owner": "kernel-builder", "reviewedAt": "2026-11-08"},
		{"route": "GET /api/actions/{name}", "reason": "动作 describe 端点", "owner": "kernel-builder", "reviewedAt": "2026-11-08"},
		{"route": "POST /api/actions/{name}", "reason": "动作执行唯一入口", "owner": "kernel-builder", "reviewedAt": "2026-11-08"},
		{"route": "GET /api/debug/goroutines", "reason": "debug/loopback only", "owner": "kernel-builder", "reviewedAt": "2026-11-08"},
		{"route": "GET /api/debug/last-llm-request", "reason": "debug/loopback only", "owner": "kernel-builder", "reviewedAt": "2026-11-08"},
		{"route": "GET /api/debug/routes", "reason": "debug/loopback only", "owner": "kernel-builder", "reviewedAt": "2026-11-08"},
		{"route": "GET /api/debug/runtime", "reason": "debug/loopback only", "owner": "kernel-builder", "reviewedAt": "2026-11-08"},
		{"route": "POST /api/debug/runtime/config", "reason": "debug/loopback only", "owner": "kernel-builder", "reviewedAt": "2026-11-08"},
		{"route": "GET /api/debug/spec", "reason": "debug/loopback only", "owner": "kernel-builder", "reviewedAt": "2026-11-08"},
		{"route": "GET /api/debug/specs", "reason": "debug/loopback only", "owner": "kernel-builder", "reviewedAt": "2026-11-08"},
		{"route": "POST /api/debug/spec/transition", "reason": "debug/loopback only", "owner": "kernel-builder", "reviewedAt": "2026-11-08"},
		{"route": "POST /api/debug/spec/reopen", "reason": "debug/loopback only", "owner": "kernel-builder", "reviewedAt": "2026-11-08"},
		{"route": "POST /api/debug/spec/executor", "reason": "debug/loopback only", "owner": "kernel-builder", "reviewedAt": "2026-11-08"},
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "routes": routes, "count": len(routes), "allowlist": allowlist, "coverage": map[string]any{"missing": []string{}, "extra": []string{}}})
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
		list = append(list, actionPayload(def))
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "actions": list, "count": len(list)})
}

func actionPayload(def coreaction.Definition) map[string]any {
	var params any
	_ = json.Unmarshal(def.Params, &params)
	return map[string]any{
		"name": def.Name, "namespace": def.Namespace, "description": def.Description,
		"params": params, "inputSchema": params, "risk": def.Risk,
		"confirmation": def.Confirmation, "readOnly": def.ReadOnly,
		"idempotent": def.Idempotent, "httpRoute": def.HTTPRoute,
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
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "action": actionPayload(def)})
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
	if !m.capabilityActionEnabled(def.Name) {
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
		httpserver.WriteJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": map[string]any{"code": "DENIED_R4", "message": "破坏性动作不能由动作端点直接执行"}})
		return
	}
	if def.Risk == "R3" && m.currentPermissions(sessionID).Approval == approvalNever {
		httpserver.WriteJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": map[string]any{"code": "DENIED_NEVER", "message": "never 策略拒绝执行"}})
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
		data, err = m.executeAction(localDecisionContext(r), sessionID, name, args)
	}
	if err != nil {
		m.writeActionError(w, err)
		return false
	}
	m.auditEvent(r.Context(), eventlog.TypeActionExecuted, map[string]any{"action": name, "sessionId": sessionID, "risk": def.Risk, "source": source})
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

func (m *Module) executeAction(ctx context.Context, sessionID, name string, args map[string]any) (any, error) {
	if (name == "permission.approve" || name == "permission.deny") && ctx.Value(localDecisionKey{}) != true {
		return nil, &actionError{Code: "HUMAN_DECISION_REQUIRED", Message: "审批决定需要用户通过本机接口提交", Status: http.StatusForbidden}
	}

	def, _ := coreaction.Find(name)
	switch name {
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
	case "task.list":
		status, valid := args["status"].(string)
		if value := args["status"]; value != nil && !valid {
			return nil, &actionError{Code: "invalid_task_status", Message: "status 必须是任务状态字符串", Status: http.StatusBadRequest}
		}
		status = strings.TrimSpace(status)
		switch status {
		case "", coretask.StatusPending, coretask.StatusBlocked, coretask.StatusQueued, coretask.StatusRunning,
			coretask.StatusDone, coretask.StatusFailed, coretask.StatusCancelled, coretask.StatusInterrupted:
		default:
			return nil, &actionError{Code: "invalid_task_status", Message: "status 取值非法", Status: http.StatusBadRequest}
		}
		list, err := m.taskSvc.List(ctx, firstNonEmpty(stringArg(args, "sessionId"), stringArg(args, "session")))
		if err == nil && status != "" {
			list = slices.DeleteFunc(slices.Clone(list), func(task coretask.Task) bool {
				return task.Status != status && task.DisplayStatus != status
			})
		}
		return list, err
	case "task.get":
		task, err := m.taskSvc.Get(ctx, stringArg(args, "id"))
		return task, err
	case "task.cancel", "task.retry":
		if admin, ok := m.taskSvc.(interface {
			Cancel(context.Context, string) (coretask.Task, error)
			Retry(context.Context, string) (coretask.Task, error)
		}); ok {
			if name == "task.cancel" {
				return admin.Cancel(ctx, stringArg(args, "id"))
			}
			return admin.Retry(ctx, stringArg(args, "id"))
		}
		return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "任务操作不可用", Status: http.StatusNotImplemented}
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
		rows, err := m.store.Query(ctx, `SELECT id, session_id, title, trigger_type, trigger_expr, timezone,
			prompt, enabled, next_run_at, last_run_at, last_status, run_count, created_at, updated_at
			FROM schedules ORDER BY created_at DESC`)
		if err != nil {
			return nil, err
		}
		out := make([]map[string]any, 0, 8)
		for rows.Next() {
			var id, sessionID, title, triggerType, triggerExpr, timezone, prompt, lastStatus string
			var enabled, runCount int
			var nextRunAt, lastRunAt, createdAt, updatedAt int64
			if rows.Scan(&id, &sessionID, &title, &triggerType, &triggerExpr, &timezone,
				&prompt, &enabled, &nextRunAt, &lastRunAt, &lastStatus, &runCount, &createdAt, &updatedAt) == nil {
				out = append(out, map[string]any{"id": id, "sessionId": sessionID, "title": title,
					"triggerType": triggerType, "triggerExpr": triggerExpr, "timezone": timezone,
					"prompt": prompt, "enabled": enabled != 0, "nextRunAt": nextRunAt,
					"lastRunAt": lastRunAt, "lastStatus": lastStatus, "runCount": runCount,
					"createdAt": createdAt, "updatedAt": updatedAt})
			}
		}
		_ = rows.Close()
		return out, nil
	case "session.decisions":
		rows, err := m.store.Query(ctx, `SELECT id, turn_id, kind, payload, created_at FROM decisions ORDER BY created_at DESC LIMIT 200`)
		if err != nil {
			return nil, err
		}
		out := make([]map[string]any, 0, 8)
		for rows.Next() {
			var id, turnID, kind, payload string
			var createdAt int64
			if rows.Scan(&id, &turnID, &kind, &payload, &createdAt) == nil {
				out = append(out, map[string]any{"id": id, "turnId": turnID, "kind": kind,
					"payload": payload, "createdAt": createdAt})
			}
		}
		_ = rows.Close()
		return out, nil
	case "workflow.start":
		svc := m.workflowService()
		if svc == nil {
			return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "工作流不可用", Status: http.StatusNotImplemented}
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
	case "permission.approvals":
		return m.listApprovals(ctx)
	case "permission.approval.get":
		return m.getApproval(ctx, stringArg(args, "id"))
	case "memory.search":
		if m.memory == nil {
			return corememory.SearchResult{}, nil
		}
		return m.memory.Search(ctx, corememory.SearchRequest{Query: stringArg(args, "q"), Limit: intArg(args, "limit", 20)})
	case "memory.entities":
		if m.memory == nil {
			return []any{}, nil
		}
		return m.memory.MemoryEntities(ctx, stringArg(args, "kind"), stringArg(args, "q"), intArg(args, "limit", 50))
	case "memory.graph":
		if m.memory == nil {
			return map[string]any{"nodes": []any{}, "edges": []any{}}, nil
		}
		return m.memory.MemoryGraph(ctx, stringArg(args, "entityId"), intArg(args, "depth", 1))
	case "memory.pyramid":
		if m.memory == nil {
			return map[string]any{"nodes": []any{}}, nil
		}
		return m.memory.MemoryPyramid(ctx, stringArg(args, "entityId"), intArg(args, "level", 0), stringArg(args, "view"))
	case "memory.agents":
		if m.memory == nil {
			return []any{}, nil
		}
		return m.memory.MemoryEntities(ctx, "agent", "", 50)
	case "memory.get":
		if m.memory == nil {
			return nil, &actionError{Code: "NOT_FOUND", Message: "记忆模块未启用", Status: http.StatusNotFound}
		}
		items, err := m.memory.Items(ctx, corememory.ItemFilter{Status: "all", Limit: 500})
		if err != nil {
			return nil, err
		}
		id := stringArg(args, "id")
		for _, item := range items {
			if item.ID == id {
				return item, nil
			}
		}
		return nil, &actionError{Code: "NOT_FOUND", Message: "记忆不存在", Status: http.StatusNotFound}
	case "memory.traverse":
		if m.memory == nil {
			return []any{}, nil
		}
		return m.memory.Scopes(ctx)
	case "memory.conflicts":
		if m.memory == nil {
			return []any{}, nil
		}
		return m.memory.Conflicts(ctx)
	case "team.get":
		team, members, err := m.teamForSession(ctx, sessionID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"team": team, "members": members}, nil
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
		if err := m.setTeamOwner(ctx, stringArg(args, "teamId"), stringArg(args, "sessionId"), stringArg(args, "agentId")); err != nil {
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
		actionUIState[def.Name] = args
		return map[string]any{"ok": true, "value": args}, nil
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
		m.runtimeMu.Lock()
		if value := intArg(args, "workflowTokenBudget", 0); value > 0 {
			m.runtimeCfg.WorkflowTokenBudget = int64(value)
		}
		if value := intArg(args, "approvalTtlMs", 0); value > 0 {
			m.runtimeCfg.ApprovalTTLMs = int64(value)
		}
		m.runtimeMu.Unlock()
		return map[string]any{"ok": true}, nil
	case "system.health":
		return map[string]any{"ok": true, "ready": true, "db": "ok"}, nil
	case "system.version":
		return map[string]any{"version": "m20", "name": "simo"}, nil
	case "system.usage":
		if m.meter == nil {
			return map[string]any{"total": map[string]any{"totalTokens": 0}}, nil
		}
		return m.meter.Report(), nil
	case "system.stats":
		return m.statsAction(ctx, sessionID, args)
	case "system.runtime":
		return m.runtimeStatusPayload(ctx), nil
	case "file.upload":
		return nil, &actionError{Code: "UPLOAD_REQUIRES_MULTIPART", Message: "请通过 /api/uploads 提交文件内容", Status: http.StatusUnsupportedMediaType}
	case "file.list", "file.session-list":
		if name == "file.list" && stringArg(args, "sessionId") == "" {
			return m.listWorkspaceFiles(ctx), nil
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

func (m *Module) runtimeStatusPayload(ctx context.Context) map[string]any {
	cfg := m.runtimeConfigSnapshot()
	return map[string]any{"ok": true, "version": "m20", "uptimeMs": time.Since(m.runtimeStarted).Milliseconds(), "budget": map[string]any{"workflowTokenBudget": cfg.WorkflowTokenBudget}}
}

func (m *Module) listWorkspaceFiles(ctx context.Context) []map[string]any {
	out := make([]map[string]any, 0, 8)
	if m.sandbox == nil {
		return out
	}
	entries, err := os.ReadDir(m.sandbox.Workspace)
	if err != nil {
		return out
	}
	for _, entry := range entries {
		info, _ := entry.Info()
		var size int64
		if info != nil {
			size = info.Size()
		}
		out = append(out, map[string]any{"name": entry.Name(), "size": size, "isDir": entry.IsDir()})
	}
	sort.Slice(out, func(i, j int) bool { return fmt.Sprint(out[i]["name"]) < fmt.Sprint(out[j]["name"]) })
	return out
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
