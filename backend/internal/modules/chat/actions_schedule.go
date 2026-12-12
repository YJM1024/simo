package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	coretask "simo/internal/core/task"
)

// executeScheduleAction implements the action equivalents of existing schedule
// and runtime reads/writes. The caller must have applied the action's existing
// approval/replay policy before invoking this method.
func (m *Module) executeScheduleAction(ctx context.Context, sessionID, name string, args map[string]any) (any, error) {
	sessionID = strings.TrimSpace(sessionID)
	id := strings.TrimSpace(stringArg(args, "id"))
	switch name {
	case "task.list":
		targetSession := actionSessionTarget(sessionID, firstNonEmpty(stringArg(args, "sessionId"), stringArg(args, "session")))
		if targetSession == "!forbidden" {
			return nil, scheduleActionNotFound()
		}
		if m.taskSvc == nil {
			return nil, actionUnsupported("任务服务不可用")
		}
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
		list, err := m.taskSvc.List(ctx, targetSession)
		if err == nil && status != "" {
			filtered := make([]coretask.Task, 0, len(list))
			for _, task := range list {
				if task.Status == status || task.DisplayStatus == status {
					filtered = append(filtered, task)
				}
			}
			list = filtered
		}
		if err != nil {
			return nil, taskActionError(err)
		}
		return list, nil

	case "task.get", "task.cancel", "task.retry":
		if m.taskSvc == nil {
			return nil, actionUnsupported("任务服务不可用")
		}
		taskID := actionTaskID(args)
		if taskID == "" {
			return nil, invalidActionArgs()
		}
		targetSession := actionSessionTarget(sessionID, stringArg(args, "sessionId"))
		if targetSession == "!forbidden" {
			return nil, scheduleActionNotFound()
		}
		if targetSession != "" {
			task, err := m.taskSvc.Get(ctx, taskID)
			if err != nil || task.SessionID != targetSession {
				return nil, scheduleActionNotFound()
			}
		}
		switch name {
		case "task.get":
			task, err := m.taskSvc.Get(ctx, taskID)
			if err != nil {
				return nil, taskActionError(err)
			}
			return task, nil
		case "task.cancel", "task.retry":
			admin, ok := m.taskSvc.(interface {
				Cancel(context.Context, string) (coretask.Task, error)
				Retry(context.Context, string) (coretask.Task, error)
			})
			if !ok {
				return nil, actionUnsupported("任务操作不可用")
			}
			if name == "task.cancel" {
				task, err := admin.Cancel(ctx, taskID)
				if err != nil {
					return nil, taskActionError(err)
				}
				return task, nil
			}
			task, err := admin.Retry(ctx, taskID)
			if err != nil {
				return nil, taskActionError(err)
			}
			return task, nil
		}
		return nil, actionUnsupported("任务操作不可用")

	case "session.tasks":
		if strings.TrimSpace(stringArg(args, "sessionId")) == "" {
			return nil, invalidActionArgs()
		}
		targetSession, err := requiredActionSession(sessionID, stringArg(args, "sessionId"))
		if err != nil {
			return nil, err
		}
		limit, err := actionIntArg(args, "limit")
		if err != nil || limit != 0 && (limit < 1 || limit > 100) {
			return nil, &actionError{Code: "invalid_task_limit", Message: "limit 必须在 1..100", Status: http.StatusBadRequest}
		}
		status := stringArg(args, "status")
		statuses := []string(nil)
		if strings.TrimSpace(status) != "" {
			statuses = strings.Split(status, ",")
		}
		reader, ok := m.taskSvc.(interface {
			ConvTaskPageForAction(context.Context, string, string, string, string, []string, int) (map[string]any, error)
		})
		if !ok {
			return nil, actionUnsupported("会话任务列表暂不可用")
		}
		result, err := reader.ConvTaskPageForAction(ctx, targetSession, stringArg(args, "mode"), stringArg(args, "batchId"), stringArg(args, "before"), statuses, limit)
		if err != nil {
			return nil, taskActionError(err)
		}
		return result, nil

	case "session.task.get":
		if strings.TrimSpace(stringArg(args, "sessionId")) == "" || strings.TrimSpace(stringArg(args, "taskId")) == "" {
			return nil, invalidActionArgs()
		}
		targetSession, err := requiredActionSession(sessionID, stringArg(args, "sessionId"))
		if err != nil {
			return nil, err
		}
		traceLimit, err := actionIntArg(args, "traceLimit")
		if err != nil || traceLimit != 0 && (traceLimit < 1 || traceLimit > 500) {
			return nil, &actionError{Code: "invalid_task_limit", Message: "traceLimit 必须在 1..500", Status: http.StatusBadRequest}
		}
		traceBefore, err := actionIntArg(args, "traceBefore")
		if err != nil || traceBefore < 0 {
			return nil, &actionError{Code: "invalid_task_limit", Message: "traceBefore 非法", Status: http.StatusBadRequest}
		}
		reader, ok := m.taskSvc.(interface {
			ConvTaskDetailForAction(context.Context, string, string, int, int) (map[string]any, error)
		})
		if !ok {
			return nil, actionUnsupported("会话任务详情暂不可用")
		}
		result, err := reader.ConvTaskDetailForAction(ctx, targetSession, stringArg(args, "taskId"), traceLimit, traceBefore)
		if err != nil {
			return nil, taskActionError(err)
		}
		return result, nil
	case "session.task.cancel":
		if strings.TrimSpace(stringArg(args, "sessionId")) == "" || strings.TrimSpace(stringArg(args, "taskId")) == "" {
			return nil, invalidActionArgs()
		}
		targetSession, err := requiredActionSession(sessionID, stringArg(args, "sessionId"))
		if err != nil {
			return nil, err
		}
		scope := stringArg(args, "scope")
		if scope != "" && scope != "self" && scope != "chain" {
			return nil, &actionError{Code: "invalid_argument", Message: "scope 只能是 self 或 chain", Status: http.StatusBadRequest}
		}
		canceler, ok := m.taskSvc.(interface {
			ConvTaskCancelForAction(context.Context, string, string, string) (map[string]any, error)
		})
		if !ok {
			return nil, actionUnsupported("会话任务取消暂不可用")
		}
		result, err := canceler.ConvTaskCancelForAction(ctx, targetSession, stringArg(args, "taskId"), scope)
		if err != nil {
			return nil, taskActionError(err)
		}
		return result, nil
	case "session.task.retry":
		if strings.TrimSpace(stringArg(args, "sessionId")) == "" || strings.TrimSpace(stringArg(args, "taskId")) == "" {
			return nil, invalidActionArgs()
		}
		targetSession, err := requiredActionSession(sessionID, stringArg(args, "sessionId"))
		if err != nil {
			return nil, err
		}
		retrier, ok := m.taskSvc.(interface {
			ConvTaskRetryForAction(context.Context, string, string) (map[string]any, error)
		})
		if !ok {
			return nil, actionUnsupported("会话任务重试暂不可用")
		}
		result, err := retrier.ConvTaskRetryForAction(ctx, targetSession, stringArg(args, "taskId"))
		if err != nil {
			return nil, taskActionError(err)
		}
		return result, nil

	case "task.graph":
		if strings.TrimSpace(stringArg(args, "sessionId")) == "" {
			return nil, invalidActionArgs()
		}
		targetSession, err := requiredActionSession(sessionID, stringArg(args, "sessionId"))
		if err != nil {
			return nil, err
		}
		graphSvc, ok := m.taskSvc.(interface {
			TaskGraphForAction(context.Context, string, string) (map[string]any, error)
		})
		if !ok {
			return nil, actionUnsupported("任务依赖图不可用")
		}
		graph, err := graphSvc.TaskGraphForAction(ctx, targetSession, stringArg(args, "batchId"))
		if err != nil {
			return nil, taskActionError(err)
		}
		return graph, nil

	case "task.plan.list":
		targetSession, err := requiredActionSession(sessionID, stringArg(args, "sessionId"))
		if err != nil {
			return nil, err
		}
		plans, ok := m.taskSvc.(interface {
			ListTaskPlans(context.Context, string) ([]coretask.TaskPlan, error)
		})
		if !ok {
			return nil, actionUnsupported("任务方案读取不可用")
		}
		items, err := plans.ListTaskPlans(ctx, targetSession)
		if err != nil {
			return nil, taskActionError(err)
		}
		return map[string]any{"ok": true, "plans": items}, nil

	case "task.plan.get":
		targetSession, err := requiredActionSession(sessionID, stringArg(args, "sessionId"))
		if err != nil {
			return nil, err
		}
		plans, ok := m.taskSvc.(interface {
			GetTaskPlan(context.Context, string, string) (coretask.TaskPlan, error)
		})
		if !ok {
			return nil, actionUnsupported("任务方案读取不可用")
		}
		plan, err := plans.GetTaskPlan(ctx, targetSession, stringArg(args, "planId"))
		if err != nil {
			return nil, taskActionError(err)
		}
		return map[string]any{"ok": true, "plan": plan}, nil

	case "task.plan.propose":
		targetSession, err := requiredActionSession(sessionID, stringArg(args, "sessionId"))
		if err != nil {
			return nil, err
		}
		var input coretask.TaskPlanInput
		if err := decodeActionArgs(args, &input); err != nil {
			return nil, invalidActionArgs()
		}
		if strings.TrimSpace(input.RequestText) == "" {
			return nil, invalidActionArgs()
		}
		creator, ok := m.taskSvc.(interface {
			CreateTaskPlanForAction(context.Context, string, coretask.TaskPlanInput) (map[string]any, error)
		})
		if !ok {
			return nil, actionUnsupported("任务方案判定不可用")
		}
		payload, err := creator.CreateTaskPlanForAction(ctx, targetSession, input)
		if err != nil {
			return nil, taskActionError(err)
		}
		return payload, nil

	case "task.create":
		targetSession, err := requiredActionSession(sessionID, stringArg(args, "sessionId"))
		if err != nil {
			return nil, err
		}
		creator, ok := m.taskSvc.(coretask.BatchCreator)
		if !ok {
			return nil, actionUnsupported("任务创建不可用")
		}
		var input coretask.BatchCreateInput
		if err := decodeActionArgs(args, &input); err != nil {
			return nil, invalidActionArgs()
		}
		created, err := creator.CreateBatch(ctx, targetSession, input)
		if err != nil {
			return nil, taskActionError(err)
		}
		return created, nil

	case "task.resume":
		targetSession, err := requiredActionSession(sessionID, stringArg(args, "sessionId"))
		if err != nil {
			return nil, err
		}
		resumer, ok := m.taskSvc.(interface {
			ConvTaskResumeForAction(context.Context, string, string, string) (map[string]any, error)
		})
		if !ok {
			return nil, actionUnsupported("任务恢复不可用")
		}
		result, err := resumer.ConvTaskResumeForAction(ctx, targetSession, actionTaskID(args), stringArg(args, "reason"))
		if err != nil {
			return nil, taskActionError(err)
		}
		return result, nil

	case "workflow.members":
		workflowID := strings.TrimSpace(stringArg(args, "id"))
		if workflowID == "" {
			return nil, invalidActionArgs()
		}
		members, ok := m.taskSvc.(interface {
			WorkflowMembersForSession(context.Context, string, string) (map[string]any, error)
		})
		if !ok {
			return nil, actionUnsupported("工作流成员不可用")
		}
		targetSession, err := requiredActionSession(sessionID, stringArg(args, "sessionId"))
		if err != nil {
			return nil, err
		}
		payload, err := members.WorkflowMembersForSession(ctx, targetSession, workflowID)
		if err != nil {
			return nil, taskActionError(err)
		}
		return payload, nil

	case "schedule.get":
		schedule, err := m.getSchedule(ctx, id)
		if err != nil {
			return nil, scheduleActionError(err)
		}
		if schedule.SessionID != sessionID {
			return nil, scheduleActionNotFound()
		}
		normalizeScheduleView(&schedule)
		return schedule, nil

	case "schedule.update":
		schedule, err := m.getSchedule(ctx, id)
		if err != nil {
			return nil, scheduleActionError(err)
		}
		if schedule.SessionID != sessionID {
			return nil, scheduleActionNotFound()
		}
		input, err := scheduleInputForAction(sessionID, args)
		if err != nil {
			return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: err.Error(), Status: http.StatusBadRequest}
		}
		updated, err := m.updateSchedule(ctx, id, input)
		if err != nil {
			return nil, scheduleActionError(err)
		}
		return updated, nil

	case "schedule.delete":
		schedule, err := m.getSchedule(ctx, id)
		if err != nil {
			return nil, scheduleActionError(err)
		}
		if schedule.SessionID != sessionID {
			return nil, scheduleActionNotFound()
		}
		if err := m.store.Write(ctx, func(tx *sql.Tx) error {
			result, err := tx.ExecContext(ctx, `DELETE FROM schedules WHERE id = ? AND session_id = ?`, id, sessionID)
			if err != nil {
				return err
			}
			deleted, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if deleted != 1 {
				return errScheduleNotFound
			}
			return nil
		}); err != nil {
			if errors.Is(err, errScheduleNotFound) {
				return nil, scheduleActionNotFound()
			}
			return nil, &actionError{Code: "ACTION_INTERNAL", Message: "删除定时任务失败", Status: http.StatusInternalServerError}
		}
		return map[string]any{"ok": true}, nil

	case "schedule.run-now":
		schedule, err := m.getSchedule(ctx, id)
		if err != nil {
			return nil, scheduleActionError(err)
		}
		if schedule.SessionID != sessionID {
			return nil, scheduleActionNotFound()
		}
		if err := m.fireSchedule(schedule, m.scheduleClock().Now().UnixMilli(), true); err != nil {
			return nil, &actionError{Code: "SCHEDULE_UNAVAILABLE", Message: "暂时无法运行定时任务，请稍后重试", Status: http.StatusServiceUnavailable}
		}
		return map[string]any{"ok": true, "scheduleId": schedule.ID}, nil

	case "task.runtime":
		if m.taskSvc == nil {
			return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "任务运行时不可用", Status: http.StatusNotImplemented}
		}
		task, err := m.taskSvc.Get(ctx, id)
		if err != nil {
			if actionTaskNotFound(err) {
				return nil, scheduleActionNotFound()
			}
			return nil, &actionError{Code: "ACTION_INTERNAL", Message: "读取任务运行时失败", Status: http.StatusInternalServerError}
		}
		if task.SessionID != sessionID {
			return nil, scheduleActionNotFound()
		}
		checkpoint := m.latestCheckpoint(ctx, "task", task.ID)
		return buildTaskRuntimeWithBudget(task, checkpoint, m.runtimeNow().UnixMilli(), runtimeTaskBudget(m.taskSvc, task)), nil

	case "workflow.runtime":
		svc := m.workflowService()
		if svc == nil {
			return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "工作流运行时不可用", Status: http.StatusNotImplemented}
		}
		workflow, err := svc.GetWorkflow(ctx, id)
		if err != nil {
			if actionTaskNotFound(err) {
				return nil, scheduleActionNotFound()
			}
			return nil, &actionError{Code: "ACTION_INTERNAL", Message: "读取工作流运行时失败", Status: http.StatusInternalServerError}
		}
		if workflow.SessionID != sessionID {
			return nil, scheduleActionNotFound()
		}
		return m.workflowRuntimeProjection(ctx, workflow), nil
	default:
		return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "此动作不可用", Status: http.StatusNotImplemented}
	}
}

func actionTaskNotFound(err error) bool {
	return errors.Is(err, sql.ErrNoRows) || (err != nil && strings.TrimSpace(err.Error()) == "任务不存在")
}

func scheduleActionNotFound() error {
	return &actionError{Code: "NOT_FOUND", Message: "资源不存在", Status: http.StatusNotFound}
}

func scheduleActionError(err error) error {
	switch {
	case errors.Is(err, errScheduleNotFound):
		return &actionError{Code: "NOT_FOUND", Message: "定时任务不存在", Status: http.StatusNotFound}
	case errors.Is(err, errScheduleInvalid):
		return &actionError{Code: "INVALID_ACTION_ARGS", Message: err.Error(), Status: http.StatusBadRequest}
	default:
		return &actionError{Code: "ACTION_INTERNAL", Message: "定时任务操作失败", Status: http.StatusInternalServerError}
	}
}

func requireActionSession(sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return &actionError{Code: "session_not_found", Message: "会话不存在", Status: http.StatusNotFound}
	}
	return nil
}

func actionSessionTarget(currentSessionID, requestedSessionID string) string {
	currentSessionID = strings.TrimSpace(currentSessionID)
	requestedSessionID = strings.TrimSpace(requestedSessionID)
	if currentSessionID != "" {
		if requestedSessionID != "" && requestedSessionID != currentSessionID {
			return "!forbidden"
		}
		return currentSessionID
	}
	return requestedSessionID
}

func requiredActionSession(currentSessionID, requestedSessionID string) (string, error) {
	target := actionSessionTarget(currentSessionID, requestedSessionID)
	if target == "!forbidden" {
		return "", scheduleActionNotFound()
	}
	if err := requireActionSession(target); err != nil {
		return "", err
	}
	return target, nil
}

func actionIntArg(args map[string]any, key string) (int, error) {
	value, exists := args[key]
	if !exists || value == nil || strings.TrimSpace(fmt.Sprint(value)) == "" {
		return 0, nil
	}
	return strconv.Atoi(strings.TrimSpace(fmt.Sprint(value)))
}

func decodeActionArgs(args map[string]any, target any) error {
	data, err := json.Marshal(args)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}

func invalidActionArgs() error {
	return &actionError{Code: "INVALID_ACTION_ARGS", Message: "动作参数无效", Status: http.StatusBadRequest}
}

func actionUnsupported(message string) error {
	return &actionError{Code: "ACTION_UNSUPPORTED", Message: message, Status: http.StatusNotImplemented}
}

func actionTaskID(args map[string]any) string {
	if id := strings.TrimSpace(stringArg(args, "taskId")); id != "" {
		return id
	}
	return strings.TrimSpace(stringArg(args, "id"))
}

type taskDomainActionError interface {
	error
	HTTPStatus() int
	ErrorCode() string
	PublicMessage() string
}

func taskActionError(err error) error {
	if err == nil {
		return nil
	}
	var domain taskDomainActionError
	if errors.As(err, &domain) {
		return &actionError{Code: domain.ErrorCode(), Message: domain.PublicMessage(), Status: domain.HTTPStatus()}
	}
	if actionTaskNotFound(err) {
		return scheduleActionNotFound()
	}
	return &actionError{Code: "ACTION_INTERNAL", Message: "任务操作失败", Status: http.StatusInternalServerError}
}
