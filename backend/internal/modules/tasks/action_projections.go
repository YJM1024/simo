package tasks

import (
	"context"
	"strings"
	"time"

	coretask "simo/internal/core/task"
)

// TaskGraphForAction exposes the existing graph contract without making the
// chat module depend on the tasks package's private graph types.
func (m *Module) TaskGraphForAction(ctx context.Context, sessionID, batchID string) (map[string]any, error) {
	graph, err := m.TaskGraph(ctx, strings.TrimSpace(sessionID), strings.TrimSpace(batchID))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"ok": true, "nodes": graph.Nodes, "edges": graph.Edges,
		"layers": graph.Layers, "total": graph.Total,
	}, nil
}

func (m *Module) WorkflowMembersForSession(ctx context.Context, sessionID, workflowID string) (map[string]any, error) {
	wf, err := m.GetWorkflow(ctx, strings.TrimSpace(workflowID))
	if err != nil {
		return nil, err
	}
	if wf.SessionID != strings.TrimSpace(sessionID) {
		return nil, errTaskNotFound()
	}
	return m.WorkflowMembersForAction(ctx, workflowID)
}

// TeamBoardForAction shares the legacy /api/team read model with the scoped
// team.board action so the two entry points cannot drift.
func (m *Module) TeamBoardForAction(ctx context.Context, sessionID string) (map[string]any, error) {
	sessionID = strings.TrimSpace(sessionID)
	list, err := m.List(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	members := make([]map[string]any, 0, len(list))
	for _, task := range list {
		taskCopy := task
		decorateTask(&taskCopy)
		stateReason := taskCopy.StateReason
		if stateReason == "" && taskCopy.Status == coretask.StatusFailed {
			stateReason = "执行失败，请在成员会话查看详情"
		}
		members = append(members, map[string]any{
			"agentId": taskCopy.ExecutorAgentID, "ownerAgentId": taskCopy.ExecutorAgentID,
			"name": taskCopy.Title, "role": "task",
			"status": taskCopy.Status, "progress": taskCopy.Progress,
			"stateReason": stateReason, "taskId": taskCopy.ID,
			"workflowId": taskCopy.WorkflowID, "sessionId": taskCopy.SessionID,
			"attempt": taskCopy.Attempt,
		})
	}
	warnings := make([]map[string]string, 0, 1)
	addWarning := func(code, message string) {
		for _, warning := range warnings {
			if warning["code"] == code {
				return
			}
		}
		warnings = append(warnings, map[string]string{"code": code, "message": message})
	}
	if sessionID != "" {
		rows, err := m.store.Query(ctx, `SELECT id,title,owner_agent_id,created_at FROM sessions
			WHERE parent_id=? ORDER BY created_at ASC`, sessionID)
		if err != nil {
			addWarning("child_projection_unavailable", "部分子会话成员暂不可读取，请刷新重试")
		} else {
			for rows.Next() {
				var id, title, owner string
				var createdAt int64
				if err := rows.Scan(&id, &title, &owner, &createdAt); err != nil {
					addWarning("child_projection_incomplete", "部分子会话成员暂不可读取，请刷新重试")
					continue
				}
				if owner == "" {
					owner = "simo"
				}
				members = append(members, map[string]any{
					"agentId": owner, "ownerAgentId": owner, "name": title, "role": "session",
					"status": "active", "progress": 0, "stateReason": "", "sessionId": id,
					"createdAt": createdAt,
				})
			}
			if err := rows.Err(); err != nil {
				addWarning("child_projection_incomplete", "部分子会话成员暂不可读取，请刷新重试")
			}
			if err := rows.Close(); err != nil {
				addWarning("child_projection_incomplete", "部分子会话成员暂不可读取，请刷新重试")
			}
		}
	}
	return map[string]any{"ok": true, "members": members, "total": len(members),
		"partial": len(warnings) > 0, "warnings": warnings,
		"globalConcurrency":   envPositiveInt("SIMO_MAX_CONCURRENCY", 3),
		"workflowConcurrency": envPositiveInt("SIMO_WORKFLOW_CONCURRENCY", 3)}, nil
}

func (m *Module) CreateTaskPlanForAction(ctx context.Context, sessionID string, input coretask.TaskPlanInput) (map[string]any, error) {
	result, err := m.CreateTaskPlan(ctx, sessionID, input)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"ok": true, "complexity": result.Complexity.Complexity,
		"classification":       result.Complexity,
		"plan":                 result.Plan,
		"requiresConfirmation": result.Plan != nil,
	}
	if result.Plan != nil {
		payload["planId"] = result.Plan.ID
		payload["taskCount"] = result.Plan.TaskCount
		payload["childSessionCount"] = result.Plan.ChildSessionCount
		payload["planMessageId"] = result.Plan.PlanMessageID
	}
	return payload, nil
}

func (m *Module) ConvTaskPageForAction(ctx context.Context, sessionID, mode, batchID, before string, status []string, limit int) (map[string]any, error) {
	filter := ListFilter{Mode: strings.TrimSpace(mode), BatchID: strings.TrimSpace(batchID), Before: strings.TrimSpace(before), Status: status, Limit: limit}
	tasks, hasMore, nextBefore, err := m.ListConvTasks(ctx, sessionID, filter)
	if err != nil {
		return nil, err
	}
	counts, err := m.sessionTaskCounts(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	total, err := m.CountConvTasks(ctx, sessionID, filter)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "tasks": tasks, "counts": counts, "total": total,
		"hasMore": hasMore, "nextBefore": nextBefore}, nil
}

func (m *Module) ConvTaskDetailForAction(ctx context.Context, sessionID, taskID string, traceLimit, traceBefore int) (map[string]any, error) {
	detail, err := m.ConvTaskDetail(ctx, sessionID, taskID, traceLimit, traceBefore)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "task": detail.Task, "steps": detail.Steps,
		"currentStepId": detail.CurrentStepID, "traces": detail.Traces,
		"tracesHasMore": detail.TracesHasMore, "deliverables": detail.Deliverables,
		"context": detail.Context, "budget": detail.Budget}, nil
}

func (m *Module) ConvTaskCancelForAction(ctx context.Context, sessionID, taskID, scope string) (map[string]any, error) {
	task, cancelled, changed, err := m.cancelScopeForSession(ctx, sessionID, taskID, scope, time.Now().Add(5*time.Second))
	if err != nil {
		return nil, err
	}
	if cancelled == nil {
		cancelled = []string{}
	}
	return map[string]any{"ok": true, "task": task, "cancelled": cancelled, "changed": changed}, nil
}

func (m *Module) ConvTaskRetryForAction(ctx context.Context, sessionID, taskID string) (map[string]any, error) {
	if _, err := m.ConvTaskDetail(ctx, sessionID, taskID, 1, 0); err != nil {
		return nil, err
	}
	task, attempt, reset, err := m.RetryConv(ctx, taskID)
	if err != nil {
		return nil, err
	}
	m.decorateTask(ctx, &task)
	return map[string]any{"ok": true, "task": task, "attempt": attempt, "resetStepCount": reset}, nil
}

func (m *Module) ConvTaskResumeForAction(ctx context.Context, sessionID, taskID, reason string) (map[string]any, error) {
	if _, err := m.ConvTaskDetail(ctx, sessionID, taskID, 1, 0); err != nil {
		return nil, err
	}
	task, stepID, err := m.ResumeConv(ctx, taskID, reason)
	if err != nil {
		return nil, err
	}
	m.decorateTask(ctx, &task)
	return map[string]any{"ok": true, "task": task, "resumedStepId": stepID}, nil
}
