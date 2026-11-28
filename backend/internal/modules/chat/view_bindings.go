package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"simo/internal/core/action"
	"simo/internal/core/eventlog"
	corememory "simo/internal/core/memory"
)

var viewSelector = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\z`)
var viewSelectSegment = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)(?:\[([0-9]+)\])?\z`)

// Scope is established by the stored page, never by resource IDs supplied in the descriptor.
func (m *Module) viewData(ctx context.Context, owner, pageID string, data map[string]any) (any, error) {
	if err := m.validateViewBinding(ctx, owner, data); err != nil {
		return nil, err
	}
	name := stringArg(data, "action")
	args := map[string]any{}
	if raw, ok := data["args"].(map[string]any); ok {
		for key, v := range raw {
			switch v {
			case "$session":
				args[key] = owner
			case "$page":
				args[key] = pageID
			default:
				args[key] = v
			}
		}
	}
	args["sessionId"] = owner
	var result any
	var err error
	switch name {
	case "file.list":
		result, err = m.listSessionFiles(ctx, owner, stringArg(args, "kind"))
	case "task.list", "task.get":
		if m.taskSvc == nil {
			return nil, fmt.Errorf("任务服务不可用")
		}
		if name == "task.list" {
			result, err = m.executeAction(ctx, owner, name, args)
			break
		}
		id := stringArg(args, "id")
		if id == "" {
			id = stringArg(args, "taskId")
		}
		item, getErr := m.taskSvc.Get(ctx, id)
		if getErr != nil {
			return nil, getErr
		}
		if item.SessionID != owner {
			return nil, viewDenied()
		}
		result = item
	case "workflow.get", "workflow.list":
		svc := m.workflowService()
		if svc == nil {
			return nil, fmt.Errorf("工作流服务不可用")
		}
		if name == "workflow.list" {
			result, err = svc.ListWorkflows(ctx, owner)
			break
		}
		id := stringArg(args, "id")
		if id == "" {
			id = stringArg(args, "workflowId")
		}
		item, getErr := svc.GetWorkflow(ctx, id)
		if getErr != nil {
			return nil, getErr
		}
		if item.SessionID != owner {
			return nil, viewDenied()
		}
		result = item
	case "session.owner.get", "session.get":
		if id := stringArg(args, "id"); id != "" && id != owner {
			return nil, viewDenied()
		}
		if m.sessions == nil {
			return nil, fmt.Errorf("会话服务不可用")
		}
		args["id"] = owner
		result, err = m.executeAction(ctx, owner, name, args)
	case "memory.search":
		if m.memory == nil {
			return nil, fmt.Errorf("记忆服务不可用")
		}
		scopes := []string{corememory.ScopeGlobal}
		if m.taskSvc != nil {
			tasks, getErr := m.taskSvc.List(ctx, owner)
			if getErr != nil {
				return nil, getErr
			}
			for _, t := range tasks {
				scopes = append(scopes, "task:"+t.ID)
			}
		}
		result, err = m.memory.Search(ctx, corememory.SearchRequest{Scopes: scopes, Query: stringArg(args, "q"), Limit: intArg(args, "limit", 20)})
	case "chat.list":
		result, _, err = m.listMessagesPage(ctx, []string{owner}, "", intArg(args, "limit", 200))
	case "agent.list", "agent.get", "ui.get_view", "permission.get", "system.version", "system.stats", "file.get", "file.preview", "file.download", "file.session-list":
		result, err = m.executeAction(ctx, owner, name, args)
	default:
		// Generic catalog actions may expose global resources. Only adapters that
		// enforce this page's data scope are eligible for render-time resolution.
		return nil, viewDenied()
	}
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	var normalized any
	if err := json.Unmarshal(raw, &normalized); err != nil {
		return nil, err
	}
	if name == "task.list" {
		statuses, _ := args["status"].([]any)
		if len(statuses) > 0 {
			allowed := make(map[string]bool)
			for _, value := range statuses {
				if status, ok := value.(string); ok {
					allowed[status] = true
				}
			}
			items, _ := normalized.([]any)
			filtered := make([]any, 0, len(items))
			for _, v := range items {
				item, _ := v.(map[string]any)
				if allowed[stringArg(item, "status")] {
					filtered = append(filtered, v)
				}
			}
			normalized = filtered
		}
	}
	return projectViewData(normalized, stringArg(data, "select"), data["fields"])
}

func viewDenied() error {
	return newViewError("VIEW_CROSS_SESSION_DENIED", "此视图无权读取该数据", http.StatusForbidden)
}

func projectViewData(value any, path string, rawFields any) (any, error) {
	if path != "" {
		if array, ok := value.([]any); ok {
			value = map[string]any{"items": array}
		}
		for _, segment := range strings.Split(path, ".") {
			parts := viewSelectSegment.FindStringSubmatch(segment)
			if parts == nil {
				return nil, newViewError("VIEW_BINDING_INVALID", "select 只支持字段与数字下标", http.StatusBadRequest)
			}
			object, _ := value.(map[string]any)
			value = object[parts[1]]
			if parts[2] != "" {
				items, _ := value.([]any)
				n, err := strconv.Atoi(parts[2])
				if err != nil || n >= len(items) {
					value = nil
				} else {
					value = items[n]
				}
			}
		}
	}
	if rawFields == nil {
		return value, nil
	}
	raw, ok := rawFields.([]any)
	if !ok {
		return nil, newViewError("VIEW_BINDING_INVALID", "fields 必须是字段名数组", http.StatusBadRequest)
	}
	names := make([]string, 0, len(raw))
	for _, key := range raw {
		field, ok := key.(string)
		if !ok || !viewSelector.MatchString(field) {
			return nil, newViewError("VIEW_BINDING_INVALID", "fields 含有非法字段名", http.StatusBadRequest)
		}
		names = append(names, field)
	}
	project := func(value any) any {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		filtered := make(map[string]any, len(names))
		for _, key := range names {
			if v, ok := object[key]; ok {
				filtered[key] = v
			}
		}
		return filtered
	}
	if items, ok := value.([]any); ok {
		out := make([]any, 0, len(items))
		for _, item := range items {
			out = append(out, project(item))
		}
		return out, nil
	}
	return project(value), nil
}

func (m *Module) resolveViewBinding(ctx context.Context, owner, pageID string, block map[string]any) map[string]any {
	binding := map[string]any{"blockId": stringArg(block, "id"), "type": stringArg(block, "type"), "status": "not_bound"}
	data, ok := block["data"].(map[string]any)
	if !ok {
		return binding
	}
	name := stringArg(data, "action")
	binding["action"] = name
	value, err := m.viewData(ctx, owner, pageID, data)
	if err == nil {
		if items, ok := value.([]any); ok {
			limit := 200
			switch stringArg(block, "type") {
			case "kanban":
				limit = 500
			case "dag", "timeline":
				limit = 100
			}
			if len(items) > limit {
				value = items[:limit]
			}
		}
		binding["status"] = "ready"
		binding["data"] = value
		return binding
	}
	eventType := eventlog.TypeViewBindingFailed
	binding["status"] = "failed"
	binding["message"] = "数据暂时不可用"
	if e, ok := err.(*viewValidationError); ok && e.Status == http.StatusForbidden {
		eventType = eventlog.TypeViewBindingDenied
		binding["status"] = "denied"
		binding["message"] = e.Message
	}
	if m.events != nil {
		_, _ = m.events.Append(ctx, eventType, map[string]any{"pageId": pageID, "sessionId": owner, "blockId": stringArg(block, "id"), "action": name, "status": binding["status"]})
	}
	return binding
}

func (m *Module) checkViewAction(ctx context.Context, sessionID, name string, args, source map[string]any) error {
	schema, owner, _, _, err := m.loadViewPage(ctx, stringArg(source, "pageId"))
	if err != nil {
		return err
	}
	if owner != sessionID {
		return viewDenied()
	}
	blocks, _ := schema["blocks"].([]any)
	block := findViewBlock(blocks, stringArg(source, "blockId"))
	actions, _ := block["actions"].([]any)
	match := findViewBlock(actions, stringArg(source, "actionId"))
	if match == nil || stringArg(match, "action") != name {
		return newViewError("VIEW_ACTION_NOT_ALLOWED", "视图没有声明该动作", http.StatusForbidden)
	}
	def, ok := action.Find(name)
	if !ok || def.Disabled {
		return newViewError("VIEW_ACTION_NOT_ALLOWED", "动作不可用", http.StatusBadRequest)
	}
	// For row actions enforce ownership even when the action accepts global identifiers.
	switch {
	case strings.HasPrefix(name, "task."):
		if name == "task.list" {
			break
		}
		id := stringArg(args, "id")
		if id == "" {
			id = stringArg(args, "taskId")
		}
		if m.taskSvc == nil {
			return viewDenied()
		}
		task, err := m.taskSvc.Get(ctx, id)
		if err != nil || task.SessionID != owner {
			return viewDenied()
		}
		args["id"] = id
	case strings.HasPrefix(name, "workflow."):
		if name == "workflow.list" || name == "workflow.start" {
			break
		}
		id := stringArg(args, "id")
		if id == "" {
			id = stringArg(args, "workflowId")
		}
		svc := m.workflowService()
		if svc == nil {
			return viewDenied()
		}
		item, err := svc.GetWorkflow(ctx, id)
		if err != nil || item.SessionID != owner {
			return viewDenied()
		}
		args["id"] = id
	case strings.HasPrefix(name, "session."), name == "agent.set-owner":
		for _, key := range []string{"id", "parentId"} {
			if id := stringArg(args, key); id != "" && id != owner {
				return viewDenied()
			}
		}
		if name == "session.create" {
			args["parentId"] = owner
		}
	}
	return nil
}
