package tasks

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	coretask "simo/internal/core/task"
)

type sessionTaskExecutor interface {
	TaskExecutorOverride(context.Context, string) (string, error)
}

type taskExecutorSelectionKey struct{}

type taskExecutorSelection struct {
	taskID, executor string
	err              error
}

func envPositiveInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	if value > 32 {
		value = 32
	}
	return value
}

func configuredExecutorAgentID() string {
	value := strings.TrimSpace(os.Getenv("SIMO_TASK_EXECUTOR"))
	if value == "" {
		return "agent:task-npc"
	}
	if strings.HasPrefix(value, "agent:") {
		return value
	}
	return "agent:" + value
}

// Resolve copies of task rows. Persisting an inherited value would turn a
// session default into an explicit task override.
func (m *Module) resolveTaskExecutor(ctx context.Context, task coretask.Task) (string, error) {
	if selection, ok := ctx.Value(taskExecutorSelectionKey{}).(taskExecutorSelection); ok && selection.taskID == task.ID {
		return selection.executor, selection.err
	}
	if task.ExecutorAgentID != "" {
		return task.ExecutorAgentID, nil
	}
	if sessions, ok := m.sessions.(sessionTaskExecutor); ok {
		executor, err := sessions.TaskExecutorOverride(ctx, task.SessionID)
		if err != nil {
			return "", fmt.Errorf("读取会话任务执行者失败: %w", err)
		}
		if executor != "" {
			return executor, nil
		}
	}
	return configuredExecutorAgentID(), nil
}

// Older projections still render a deployment default if a Spec read is
// unavailable. Dispatch uses the strict resolver and fails before model I/O.
func (m *Module) taskExecutor(ctx context.Context, task coretask.Task) string {
	executor, err := m.resolveTaskExecutor(ctx, task)
	if err != nil {
		m.log.Warn("读取会话任务执行者失败", "sessionId", task.SessionID, "err", err)
		return configuredExecutorAgentID()
	}
	return executor
}

func (m *Module) assignTaskExecutors(ctx context.Context, tasks []coretask.Task) {
	bySession := make(map[string]string)
	for i := range tasks {
		if tasks[i].ExecutorAgentID != "" {
			continue
		}
		sessionID := tasks[i].SessionID
		executor, ok := bySession[sessionID]
		if !ok {
			executor = m.taskExecutor(ctx, tasks[i])
			bySession[sessionID] = executor
		}
		tasks[i].ExecutorAgentID = executor
	}
}

func (m *Module) decorateTask(ctx context.Context, task *coretask.Task) {
	task.ExecutorAgentID = m.taskExecutor(ctx, *task)
	decorateTask(task)
}

func decorateWorkflow(workflow *coretask.Workflow) {
	if workflow == nil {
		return
	}
	if workflow.StateReason != "" {
		return
	}
	queued := 0
	for i := range workflow.Tasks {
		decorateTask(&workflow.Tasks[i])
		if workflow.Tasks[i].Status == coretask.StatusPending || workflow.Tasks[i].Status == coretask.StatusQueued {
			queued++
		}
	}
	switch workflow.Status {
	case "paused":
		workflow.StateReason = firstNonEmptyWorkflow(workflow.Summary, "工作流已暂停")
	case "running":
		if queued > 0 {
			workflow.StateReason = "运行中：存在排队/待调度任务，受并发上限约束"
		}
	}
}

func firstNonEmptyWorkflow(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func decorateTask(task *coretask.Task) {
	if task == nil {
		return
	}
	task.DisplayStatus = displayStatus(task.Status)
	if task.ExecutorAgentID == "" {
		task.ExecutorAgentID = configuredExecutorAgentID()
	}
	if task.StateReason != "" {
		return
	}
	switch task.Status {
	case "queued":
		task.StateReason = "排队中：达到并发上限，等待执行槽位"
	case "pending":
		task.StateReason = "等待调度：并发槽位或前置依赖未满足"
	case "paused":
		task.StateReason = "已暂停"
	case "blocked":
		task.StateReason = "被阻塞：需要人工处理"
	}
}
