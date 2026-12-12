package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	coretask "simo/internal/core/task"
	"simo/internal/platform/clock"
	"simo/internal/platform/llm"
)

type taskApprovalKey struct{}
type taskApprovalOwner struct {
	ID      string
	Attempt int
}

func migrateTaskApprovals(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		"ALTER TABLE approvals ADD COLUMN task_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE approvals ADD COLUMN task_attempt INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE approvals ADD COLUMN dispatch_state TEXT NOT NULL DEFAULT ''",
		"CREATE UNIQUE INDEX idx_approvals_pending_task ON approvals(session_id,task_id,task_attempt) WHERE task_id<>'' AND status='pending'",
		"CREATE INDEX idx_approvals_task ON approvals(session_id, task_id, task_attempt) WHERE task_id<>''",
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	// Old task confirmations wrote indistinguishable session grants. Remove only
	// those attributable to this bug, preserving matching explicit approvals.
	type grant struct{ session, tool, key string }
	automatic, explicit := map[grant]bool{}, map[grant]bool{}
	rows, err := tx.QueryContext(ctx, `SELECT session_id,tool,args,decided_by FROM approvals
		WHERE status='approved' AND (decision='allow_session' OR (decided_by='action' AND decision='allow'))`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var session, tool, raw, actor string
		if err := rows.Scan(&session, &tool, &raw, &actor); err != nil {
			rows.Close()
			return err
		}
		args := map[string]any{}
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			continue
		}
		tool = canonicalToolName(tool)
		g := grant{session, tool, approvalGrantKey(tool, args)}
		if actor == "task_confirmation" {
			automatic[g] = true
		} else {
			explicit[g] = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for g := range automatic {
		if explicit[g] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM approval_grants WHERE session_id=? AND tool=? AND grant_key=?`, g.session, g.tool, g.key); err != nil {
			return err
		}
	}
	return nil
}

// DecideTaskApproval shares the transaction that leaves the task's confirmation state.
// Historical unbound approvals stay available for their own explicit decision.
func (m *Module) DecideTaskApproval(ctx context.Context, tx *sql.Tx, task coretask.Task, confirm, allowToolDecision bool) (bool, error) {
	// A direct human decision may already be dispatching this operation. Leave
	// the wait intact until its result can safely be replayed by the task.
	var executing bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM approvals WHERE session_id=? AND task_id=? AND task_attempt=? AND dispatch_state='executing')`, task.SessionID, task.ID, task.Attempt).Scan(&executing); err != nil || executing {
		return false, err
	}
	now := clock.NowUnixMilli()
	if confirm && !allowToolDecision {
		var pending bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM approvals WHERE session_id=? AND task_id=? AND task_attempt=? AND status='pending' AND (expires_at=0 OR expires_at>?))`, task.SessionID, task.ID, task.Attempt, now).Scan(&pending)
		if err != nil || pending {
			return false, err
		}
	}
	status, decision, state := "denied", "deny", "done"
	if confirm {
		status, decision, state = "approved", "allow_once", "ready"
	}
	_, err := tx.ExecContext(ctx, `UPDATE approvals SET status=?, decision=?, dispatch_state=?, decided_at=?, decided_by='task_confirmation'
		WHERE task_id=? AND session_id=? AND task_attempt=? AND status='pending'
		AND (expires_at=0 OR expires_at>?)`, status, decision, state, now, task.ID, task.SessionID, task.Attempt, now)
	return err == nil, err
}

// CanResumeToolConfirmation recognizes a durable checkpoint with a known
// outbox state. An operation claimed before an interruption stays unresolved.
func (m *Module) CanResumeToolConfirmation(ctx context.Context, task coretask.Task) (bool, error) {
	var resumable bool
	err := m.store.QueryRow(ctx, `SELECT EXISTS(
			SELECT 1 FROM approvals WHERE task_id=? AND session_id=? AND task_attempt=?
			AND decided_by IN ('user','action') AND status='approved' AND dispatch_state IN ('ready','done')
		) AND NOT EXISTS(
			SELECT 1 FROM approvals WHERE task_id=? AND session_id=? AND task_attempt=?
			AND (status='pending' OR dispatch_state='executing')
		) AND EXISTS(
			SELECT 1 FROM runtime_checkpoints WHERE scope='task_execution' AND ref_id=? AND attempt=?
		)`, task.ID, task.SessionID, task.Attempt, task.ID, task.SessionID, task.Attempt, task.ID, task.Attempt).Scan(&resumable)
	return resumable, err
}

func (m *Module) resumeTaskTools(ctx context.Context, task coretask.Task, onAction func(string, string)) ([]llm.Message, error) {
	if m.store == nil {
		return nil, nil
	}
	rows, err := m.store.Query(ctx, `SELECT id,tool,args,sandbox,status,result,dispatch_state,decided_by FROM approvals
		WHERE session_id=? AND task_id=? AND task_attempt=? AND status IN ('approved','denied')
		ORDER BY created_at,id`, task.SessionID, task.ID, task.Attempt)
	if err != nil {
		return nil, err
	}
	type operation struct{ id, tool, raw, sandbox, status, result, state, actor string }
	var operations []operation
	for rows.Next() {
		var op operation
		if err := rows.Scan(&op.id, &op.tool, &op.raw, &op.sandbox, &op.status, &op.result, &op.state, &op.actor); err != nil {
			rows.Close()
			return nil, err
		}
		operations = append(operations, op)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	var history []llm.Message
	for _, op := range operations {
		canonical := canonicalToolName(op.tool)
		if op.state == "executing" {
			return nil, errors.New("之前的审批执行结果尚未确认，已停止自动重试")
		}
		if op.state == "ready" {
			err := m.store.Write(ctx, func(tx *sql.Tx) error {
				res, err := tx.ExecContext(ctx, `UPDATE approvals SET dispatch_state='executing' WHERE id=? AND dispatch_state='ready' AND status='approved'`, op.id)
				if err != nil {
					return err
				}
				count, err := res.RowsAffected()
				if err == nil && count != 1 {
					return errors.New("审批已被另一个执行器领取")
				}
				return err
			})
			if err != nil {
				return nil, err
			}
			args := map[string]any{}
			if err := json.Unmarshal([]byte(op.raw), &args); err != nil {
				return nil, err
			}
			op.result = m.runApprovedTool(withUserDelivery(ctx), op.tool, args, op.sandbox, task.SessionID)
			if err := m.finishApproval(context.WithoutCancel(ctx), op.id, op.result); err != nil {
				return nil, err
			}
			op.state = "done"
			if onAction != nil && !strings.HasPrefix(op.result, "Error:") {
				onAction(canonical, "工具 "+canonical+" 调用成功")
			}
		}
		if op.status == "denied" {
			op.result = "denied by user"
		}
		if op.status == "approved" && op.state == "done" && (op.actor == "user" || op.actor == "action") {
			receipt := Approval{ID: op.id, Tool: op.tool, SessionID: task.SessionID}
			m.appendApprovalReport(context.WithoutCancel(ctx), receipt, op.status, op.result)
		}
		call := llm.ToolCall{ID: op.id, Type: "function", Function: llm.FunctionCall{Name: op.tool, Arguments: op.raw}}
		history = append(history, llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{call}}, llm.Message{Role: "tool", ToolCallID: op.id, Content: op.result})
		if op.status == "approved" && isFileGenerator(canonical) && strings.HasPrefix(strings.TrimSpace(op.result), "Error:") {
			return nil, fmt.Errorf("文件生成失败: %s", op.result)
		}
	}
	return history, nil
}

func (m *Module) finishApproval(ctx context.Context, id, result string) error {
	return m.store.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE approvals SET result=?,dispatch_state='done' WHERE id=? AND dispatch_state='executing'`, result, id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err == nil && n != 1 {
			return fmt.Errorf("审批 %s 不在执行中", id)
		}
		return err
	})
}
