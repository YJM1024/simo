package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	coretask "simo/internal/core/task"
)

// TurnRecord 是 turns 表投影（M2 最小）。
type TurnRecord struct {
	ID        string
	SessionID string
	Status    string
	StartedAt int64
	EndedAt   int64
}

// DecisionRecord 是 decisions 表投影。
type DecisionRecord struct {
	ID        string
	TurnID    string
	Kind      string
	Payload   string
	CreatedAt int64
}

// listMessages 按 sessionId 过滤消息；未知 sessionId 返回空列表（不返回全量）。
func (m *Module) listMessages(ctx context.Context, sessionID string) ([]Message, error) {
	rows, err := m.store.Query(ctx,
		`SELECT id, session_id, role, text, at, status, task_id, workflow_id, tool, approval_id, category, reply_to_id, batch_id, reasoning_content, sequence
		   FROM messages WHERE session_id = ? AND internal = 0 ORDER BY at ASC, sequence ASC`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("查询消息失败: %w", err)
	}
	defer rows.Close()

	out := make([]Message, 0, 16)
	for rows.Next() {
		var msg Message
		if err := rows.Scan(&msg.ID, &msg.SessionID, &msg.Role, &msg.Text, &msg.At, &msg.Status, &msg.TaskID, &msg.WorkflowID, &msg.Tool, &msg.ApprovalID, &msg.Category, &msg.ReplyToID, &msg.BatchID, &msg.ReasoningContent, &msg.Sequence); err != nil {
			return nil, fmt.Errorf("扫描消息失败: %w", err)
		}
		out = append(out, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历消息失败: %w", err)
	}
	_ = rows.Close()
	if err := m.attachUploads(ctx, out); err != nil {
		return nil, err
	}
	if err := m.attachTaskCounts(ctx, out); err != nil {
		return nil, err
	}
	if err := m.attachTaskPlans(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// listMessagesPage 按 before 消息 id 向前分页；limit 缺省 30（M11）。
func (m *Module) listMessagesPage(ctx context.Context, sessionIDs []string, before string, limit int) ([]Message, bool, error) {
	if len(sessionIDs) == 0 {
		return []Message{}, false, nil
	}
	if limit <= 0 {
		limit = 30
	}
	if limit > 200 {
		limit = 200
	}
	placeholders := make([]string, len(sessionIDs))
	args := make([]any, 0, len(sessionIDs)+2)
	for i, id := range sessionIDs {
		placeholders[i] = "?"
		args = append(args, id)
	}
	query := `SELECT id, session_id, role, text, at, status, task_id, workflow_id, tool, approval_id, category, reply_to_id,
		batch_id, sequence FROM messages WHERE session_id IN (` + strings.Join(placeholders, ",") + `) AND internal = 0`
	if before != "" {
		var beforeAt, beforeSequence int64
		if err := m.store.QueryRow(ctx, `SELECT at, sequence FROM messages WHERE id = ?`, before).Scan(&beforeAt, &beforeSequence); err != nil {
			if err == sql.ErrNoRows {
				return []Message{}, false, nil
			}
			return nil, false, err
		}
		query += ` AND (at, sequence) < (?, ?)`
		args = append(args, beforeAt, beforeSequence)
	}
	query += ` ORDER BY at DESC, sequence DESC LIMIT ?`
	args = append(args, limit+1)
	rows, err := m.store.Query(ctx, query, args...)
	if err != nil {
		return nil, false, fmt.Errorf("分页查询消息失败: %w", err)
	}
	out := make([]Message, 0, limit+1)
	for rows.Next() {
		var msg Message
		if err := rows.Scan(&msg.ID, &msg.SessionID, &msg.Role, &msg.Text, &msg.At, &msg.Status,
			&msg.TaskID, &msg.WorkflowID, &msg.Tool, &msg.ApprovalID, &msg.Category, &msg.ReplyToID, &msg.BatchID, &msg.Sequence); err != nil {
			_ = rows.Close()
			return nil, false, fmt.Errorf("扫描分页消息失败: %w", err)
		}
		out = append(out, msg)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, false, fmt.Errorf("遍历分页消息失败: %w", err)
	}
	_ = rows.Close()
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	if err := m.attachUploads(ctx, out); err != nil {
		return nil, false, err
	}
	if err := m.attachTaskCounts(ctx, out); err != nil {
		return nil, false, err
	}
	if err := m.attachTaskPlans(ctx, out); err != nil {
		return nil, false, err
	}
	return out, hasMore, nil
}

// listMessagesForSessions 按多个会话取消息并按时间排序（M4 主窗口聚合）。
func (m *Module) listMessagesForSessions(ctx context.Context, sessionIDs []string) ([]Message, error) {
	if len(sessionIDs) == 0 {
		return []Message{}, nil
	}
	placeholders := make([]string, len(sessionIDs))
	args := make([]any, 0, len(sessionIDs))
	for i, id := range sessionIDs {
		placeholders[i] = "?"
		args = append(args, id)
	}
	query := `SELECT id, session_id, role, text, at, status, task_id, workflow_id, tool, approval_id, category, reply_to_id, batch_id, sequence FROM messages
		WHERE session_id IN (` + strings.Join(placeholders, ",") + `) AND internal = 0
		ORDER BY at ASC, sequence ASC`
	rows, err := m.store.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("聚合查询消息失败: %w", err)
	}
	defer rows.Close()
	out := make([]Message, 0, 16)
	for rows.Next() {
		var msg Message
		if err := rows.Scan(&msg.ID, &msg.SessionID, &msg.Role, &msg.Text, &msg.At, &msg.Status, &msg.TaskID, &msg.WorkflowID, &msg.Tool, &msg.ApprovalID, &msg.Category, &msg.ReplyToID, &msg.BatchID, &msg.Sequence); err != nil {
			return nil, fmt.Errorf("扫描聚合消息失败: %w", err)
		}
		out = append(out, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历聚合消息失败: %w", err)
	}
	_ = rows.Close()
	if err := m.attachUploads(ctx, out); err != nil {
		return nil, err
	}
	if err := m.attachTaskCounts(ctx, out); err != nil {
		return nil, err
	}
	if err := m.attachTaskPlans(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// attachTaskCounts 按 batch_id 一次性批量补齐批次任务数（task_batches.task_count），
// 避免逐条消息查询造成的 N+1。只有带 batch_id 的任务卡片消息会被查询；
// 没有任务卡片的普通消息列表不发起任何额外查询。
func (m *Module) attachTaskCounts(ctx context.Context, messages []Message) error {
	if len(messages) == 0 {
		return nil
	}
	ids := make([]string, 0, 4)
	seen := make(map[string]struct{}, 4)
	for i := range messages {
		id := messages[i].BatchID
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := m.store.Query(ctx,
		`SELECT id, task_count FROM task_batches WHERE id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return fmt.Errorf("查询批次任务数失败: %w", err)
	}
	defer rows.Close()
	counts := make(map[string]int, len(ids))
	for rows.Next() {
		var id string
		var count int
		if err := rows.Scan(&id, &count); err != nil {
			return fmt.Errorf("扫描批次任务数失败: %w", err)
		}
		counts[id] = count
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("遍历批次任务数失败: %w", err)
	}
	for i := range messages {
		if n, ok := counts[messages[i].BatchID]; ok && n > 0 {
			messages[i].TaskCount = n
		}
	}
	return nil
}

// attachTaskPlans 只对 category=confirmation 的消息批量补方案投影（PRD-TASK-004）。
// 普通消息列表不发起额外查询。
func (m *Module) attachTaskPlans(ctx context.Context, messages []Message) error {
	ids := make([]string, 0, 2)
	for i := range messages {
		if messages[i].Category == "confirmation" {
			ids = append(ids, messages[i].ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := m.store.Query(ctx, `SELECT id, session_id, complexity, status, plan_message_id,
		plan_steps_json, child_session_ids, task_ids_json, request_text, task_count, child_session_count,
		attempt, created_at, decided_at, expires_at, rejected_reason
		FROM task_plans WHERE plan_message_id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return fmt.Errorf("查询任务方案失败: %w", err)
	}
	defer rows.Close()
	byMessage := make(map[string]*coretask.TaskPlan, len(ids))
	for rows.Next() {
		var plan coretask.TaskPlan
		var stepsJSON, childJSON, taskJSON string
		if err := rows.Scan(&plan.ID, &plan.SessionID, &plan.Complexity, &plan.Status, &plan.PlanMessageID,
			&stepsJSON, &childJSON, &taskJSON, &plan.RequestText, &plan.TaskCount, &plan.ChildSessionCount,
			&plan.Attempt, &plan.CreatedAt, &plan.DecidedAt, &plan.ExpiresAt, &plan.RejectedReason); err != nil {
			return fmt.Errorf("扫描任务方案失败: %w", err)
		}
		_ = json.Unmarshal([]byte(stepsJSON), &plan.PlanSteps)
		_ = json.Unmarshal([]byte(childJSON), &plan.ChildSessionIDs)
		_ = json.Unmarshal([]byte(taskJSON), &plan.TaskIDs)
		if plan.PlanSteps == nil {
			plan.PlanSteps = []string{}
		}
		if plan.ChildSessionIDs == nil {
			plan.ChildSessionIDs = []string{}
		}
		if plan.TaskIDs == nil {
			plan.TaskIDs = []string{}
		}
		copied := plan
		byMessage[plan.PlanMessageID] = &copied
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("遍历任务方案失败: %w", err)
	}
	for i := range messages {
		if plan, ok := byMessage[messages[i].ID]; ok {
			messages[i].TaskPlan = plan
		}
	}
	return nil
}

func (m *Module) sessionTitle(ctx context.Context, id string) string {
	if m.sessions == nil || strings.TrimSpace(id) == "" {
		return ""
	}
	session, err := m.sessions.Get(ctx, id)
	if err != nil {
		return ""
	}
	return session.Title
}

func (m *Module) sessionTitles(ctx context.Context, ids []string) map[string]string {
	out := make(map[string]string, len(ids))
	if m.sessions == nil {
		return out
	}
	for _, id := range ids {
		if _, ok := out[id]; ok {
			continue
		}
		if session, err := m.sessions.Get(ctx, id); err == nil {
			out[id] = session.Title
		}
	}
	return out
}

func (m *Module) createMessage(ctx context.Context, msg Message) error {
	return m.store.Write(ctx, func(tx *sql.Tx) error { return insertMessage(ctx, tx, msg) })
}

func insertMessage(ctx context.Context, tx *sql.Tx, msg Message) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO messages(id, session_id, role, text, at, status, task_id, workflow_id, tool, approval_id, category, reply_to_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		msg.ID, msg.SessionID, msg.Role, msg.Text, msg.At, msg.Status, msg.TaskID, msg.WorkflowID, msg.Tool, msg.ApprovalID, msg.Category, msg.ReplyToID)
	return err
}

func (m *Module) appendMessageText(ctx context.Context, id, delta string) error {
	return m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE messages SET text = text || ? WHERE id = ?`, delta, id)
		return err
	})
}

func (m *Module) setMessageStatus(ctx context.Context, id, status string) error {
	return m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE messages SET status = ? WHERE id = ?`, status, id)
		return err
	})
}

// setMessageReasoning 持久化本回合的思考原文：下一回合和重启后的历史重放都要把它
// 原样回传给上游，字段缺失会被拒绝整轮请求。
func (m *Module) setMessageReasoning(ctx context.Context, id, reasoning string) error {
	return m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE messages SET reasoning_content = ? WHERE id = ?`, reasoning, id)
		return err
	})
}

// history 返回会话消息（给模型端口；不含当前占位回复）。
func (m *Module) history(ctx context.Context, sessionID string) ([]Message, error) {
	return m.listMessages(ctx, sessionID)
}

// retractMessage 撤回未完成回复：状态 retracted，正文清空（原文在事件日志/审计里）。
func (m *Module) retractMessage(ctx context.Context, id string) error {
	return m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE messages SET text = '', status = ? WHERE id = ?`, StatusRetracted, id)
		return err
	})
}

func insertTurn(ctx context.Context, tx *sql.Tx, turn TurnRecord) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO turns(id, session_id, status, started_at, ended_at)
		VALUES (?, ?, ?, ?, ?)`, turn.ID, turn.SessionID, turn.Status, turn.StartedAt, turn.EndedAt)
	return err
}

func (m *Module) endTurn(ctx context.Context, id, status string, endedAt int64) error {
	return m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE turns SET status = ?, ended_at = ? WHERE id = ?`, status, endedAt, id)
		return err
	})
}

func (m *Module) createDecision(ctx context.Context, decision DecisionRecord) error {
	return m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO decisions(id, turn_id, kind, payload, created_at)
			VALUES (?, ?, ?, ?, ?)`, decision.ID, decision.TurnID, decision.Kind, decision.Payload, decision.CreatedAt)
		return err
	})
}
