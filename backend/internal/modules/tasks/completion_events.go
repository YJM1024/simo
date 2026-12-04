package tasks

import (
	"context"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func taskCompletionEntries(m *Module, ctx context.Context, task coretask.Task, text string) []eventlog.Entry {
	return []eventlog.Entry{
		{Type: eventlog.TypeMessageCreated, Payload: map[string]any{
			"id": task.EndMessageID, "messageId": task.EndMessageID, "sessionId": task.SessionID,
			"role": "agent", "text": text, "category": "progress",
			"taskId": task.ID, "workflowId": task.WorkflowID, "at": task.UpdatedAt, "status": "done",
		}},
		{Type: eventlog.TypeTaskUpdated, Payload: m.taskEventV2(ctx, task, []string{"endMessageId"})},
	}
}
