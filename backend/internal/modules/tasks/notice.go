package tasks

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

// PRD-TASK-003：任务开始/结束各写一条 category=progress 的 agent 消息。
// 开始消息与 queued→running 的状态迁移同事务，CAS 保证同一 attempt 只写一条；
// 结束消息以 tasks.end_message_id 为空作为 CAS 条件，保证一次终态只写一条。
// 两条消息都不写 batch_id：批量汇总卡的位置不变，任务卡与它们并存。

func (m *Module) beginTaskNotice(ctx context.Context, task *coretask.Task, progress int) bool {
	if task.Status == coretask.StatusRunning {
		// 预算/确认恢复走的是 running→running，不是新 attempt，不重复写开始消息。
		return true
	}
	if task.Status != coretask.StatusQueued && task.Status != coretask.StatusPending {
		return false
	}
	now := time.Now().UnixMilli()
	if task.ReportMessageID != "" {
		// A checkpointed mock attempt can be queued after a restart. Its
		// existing receipt still belongs to this attempt, even before dispatch.
		err := m.store.Write(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `UPDATE tasks SET status=?, progress=MAX(progress,?), updated_at=?
				WHERE id=? AND attempt=? AND status IN ('queued','pending') AND waiting_reason='' AND report_message_id=?
				AND (workflow_id='' OR (tasks.status='queued' AND EXISTS(SELECT 1 FROM workflows WHERE id=tasks.workflow_id AND status='running')))
				RETURNING progress, started_at`, coretask.StatusRunning, progress, now,
				task.ID, task.Attempt, task.ReportMessageID).Scan(&progress, &task.StartedAt)
		})
		if err != nil {
			return false
		}
		task.Status, task.Progress, task.UpdatedAt = coretask.StatusRunning, progress, now
		return true
	}
	messageID := "msg-" + randomHex(8)
	text := "任务开始：" + task.Title
	written := false
	err := m.store.Write(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE tasks SET status=?, progress=?, report_message_id=?,
			started_at=CASE WHEN started_at=0 THEN ? ELSE started_at END, updated_at=?
			WHERE id=? AND attempt=? AND status IN ('queued', 'pending') AND waiting_reason=''
			AND (workflow_id='' OR (tasks.status='queued' AND EXISTS(SELECT 1 FROM workflows WHERE id=tasks.workflow_id AND status='running')))`,
			string(coretask.StatusRunning), progress, messageID, now, now, task.ID, task.Attempt)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return nil
		}
		if err := insertTaskNoticeTx(ctx, tx, messageID, *task, text, now); err != nil {
			return err
		}
		written = true
		return nil
	})
	if err != nil {
		m.log.Warn("写任务开始消息失败", "err", err, "taskId", task.ID)
		return false
	}
	if !written {
		// 状态已被取消或另一次 attempt 推进，调用方不应继续执行。
		return false
	}
	task.Status = coretask.StatusRunning
	task.Progress = progress
	task.ReportMessageID = messageID
	if task.StartedAt == 0 {
		task.StartedAt = now
	}
	task.UpdatedAt = now
	m.emit(ctx, eventlog.TypeMessageCreated, map[string]any{
		"id": messageID, "messageId": messageID, "sessionId": task.SessionID,
		"role": "agent", "text": text, "category": "progress",
		"taskId": task.ID, "workflowId": task.WorkflowID, "at": now, "status": "done",
	})
	return true
}

// finalizeTask serves callers that already persisted a terminal state.
func (m *Module) finalizeTask(ctx context.Context, task *coretask.Task) {
	if task == nil || !isTerminalStatus(task.Status) || task.EndMessageID != "" {
		return
	}
	var text string
	err := m.store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		text, err = finishTaskNoticeTx(ctx, tx, task)
		return err
	})
	if err != nil {
		m.log.Warn("写任务结束消息失败", "err", err, "taskId", task.ID)
		return
	}
	m.publishTaskCompletion(ctx, *task, text)
}

// The executor and user decisions call this inside the terminal state transaction.
// Readers only see a finished task once its single notice is available.
func finishTaskNoticeTx(ctx context.Context, tx *sql.Tx, task *coretask.Task) (string, error) {
	files, err := readTaskDeliverables(ctx, task.ID, tx.QueryContext)
	if err != nil {
		return "", err
	}
	text := endTaskNoticeText(*task, files)
	at := time.Now().UnixMilli()
	id := "msg-" + randomHex(8)
	result, err := tx.ExecContext(ctx, `UPDATE tasks SET end_message_id=?, updated_at=?
		WHERE id=? AND attempt=? AND status=? AND end_message_id=''`, id, at, task.ID, task.Attempt, task.Status)
	if err != nil {
		return "", err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected == 0 {
		return "", err
	}
	if err := insertTaskNoticeTx(ctx, tx, id, *task, text, at); err != nil {
		return "", err
	}
	task.EndMessageID = id
	task.UpdatedAt = at
	return text, nil
}

func (m *Module) publishTaskCompletion(ctx context.Context, task coretask.Task, text string) {
	m.publishTaskCompletionMode(ctx, task, text, true)
}

func (m *Module) publishTaskCompletionMode(ctx context.Context, task coretask.Task, text string, wakeQueues bool) {
	if text == "" {
		if wakeQueues {
			m.scheduleWaitingWorkflows(ctx, task.WorkflowID)
		}
		return
	}
	entries := []eventlog.Entry{{Type: eventlog.TypeMessageCreated, Payload: map[string]any{
		"id": task.EndMessageID, "messageId": task.EndMessageID, "sessionId": task.SessionID,
		"role": "agent", "text": text, "category": "progress",
		"taskId": task.ID, "workflowId": task.WorkflowID, "at": task.UpdatedAt, "status": "done",
	}}, {Type: eventlog.TypeTaskUpdated, Payload: m.taskEventV2(ctx, task, []string{"endMessageId"})}}
	if batched, ok := m.events.(batchTaskEvents); ok {
		if _, err := batched.AppendWith(ctx, entries, nil); err != nil {
			m.log.Error("写任务完成事件失败", "err", err, "taskId", task.ID)
		}
	} else {
		for _, entry := range entries {
			m.emit(ctx, entry.Type, entry.Payload)
		}
	}
	if wakeQueues {
		m.scheduleWaitingWorkflows(ctx, task.WorkflowID)
	}
}

func insertTaskNoticeTx(ctx context.Context, tx *sql.Tx, messageID string, task coretask.Task, text string, at int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO messages
		(id, session_id, role, text, at, status, task_id, workflow_id, tool, approval_id, category, reply_to_id, finished_at, internal, batch_id)
		VALUES (?, ?, 'agent', ?, ?, 'done', ?, ?, '', '', 'progress', '', ?, 0, '')`,
		messageID, task.SessionID, text, at, task.ID, task.WorkflowID, at)
	return err
}

func endTaskNoticeText(task coretask.Task, artifacts []DeliverableFile) string {
	conclusion := strings.TrimSpace(task.Summary)
	if conclusion == "" {
		conclusion = "任务已" + terminalStatusLabel(task.Status)
	}
	names := make([]string, 0, len(artifacts))
	for _, artifact := range artifacts {
		if strings.TrimSpace(artifact.Name) != "" {
			names = append(names, artifact.Name)
		}
	}
	var b strings.Builder
	b.WriteString("任务结束：")
	b.WriteString(task.Title)
	b.WriteString("\n状态：")
	b.WriteString(terminalStatusLabel(task.Status))
	b.WriteString("\n结论：")
	b.WriteString(conclusion)
	b.WriteString("\n产物：")
	if len(names) == 0 {
		b.WriteString("无")
	} else {
		b.WriteString(strings.Join(names, "、"))
	}
	return b.String()
}

func terminalStatusLabel(status string) string {
	switch status {
	case coretask.StatusDone:
		return "已完成"
	case coretask.StatusFailed:
		return "失败"
	case coretask.StatusCancelled:
		return "已取消"
	case coretask.StatusInterrupted:
		return "已中断"
	default:
		return status
	}
}
