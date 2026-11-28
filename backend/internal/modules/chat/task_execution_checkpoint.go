package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	coretask "simo/internal/core/task"
	"simo/internal/platform/clock"
	"simo/internal/platform/llm"
)

// Keep completed model/tool turns private to the attempt. User-facing task
// checkpoints expose metadata only, and retry starts with a different key.
type taskExecutionCheckpoint struct {
	Messages   []llm.Message `json:"messages"`
	NextStep   int           `json:"nextStep"`
	LastSource int64         `json:"lastSource"`
}

func (m *Module) loadExecutionCheckpoint(ctx context.Context, task coretask.Task) (taskExecutionCheckpoint, error) {
	var state taskExecutionCheckpoint
	if m.store == nil || task.ID == "" {
		return state, nil
	}
	var raw string
	err := m.store.QueryRow(ctx, `SELECT state_json FROM runtime_checkpoints WHERE scope='task_execution'
		AND ref_id=? AND attempt=?`, task.ID, task.Attempt).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	err = json.Unmarshal([]byte(raw), &state)
	return state, err
}

func (m *Module) saveExecutionCheckpoint(ctx context.Context, task coretask.Task, state taskExecutionCheckpoint) error {
	if m.store == nil || task.ID == "" {
		return nil
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	now := clock.NowUnixMilli()
	return m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO runtime_checkpoints (id,scope,ref_id,attempt,at,state_json,reason,created_at)
			SELECT ?,'task_execution',?,?,?,?,'等待续跑',?
			WHERE EXISTS (SELECT 1 FROM tasks WHERE id=? AND session_id=? AND attempt=? AND status='running')
			ON CONFLICT(id) DO UPDATE SET state_json=excluded.state_json,at=excluded.at`,
			fmt.Sprintf("run-%s-%d", task.ID, task.Attempt), task.ID, task.Attempt, now, string(raw), now, task.ID, task.SessionID, task.Attempt)
		return err
	})
}

// A paused call may be part of a group. A provider must only receive function
// calls for which we have results. The pending one is supplied by approval replay.
func completedTaskMessages(messages []llm.Message) []llm.Message {
	out := make([]llm.Message, 0, len(messages))
	for i := 0; i < len(messages); i++ {
		msg := messages[i]
		if msg.Role != "assistant" || len(msg.ToolCalls) == 0 {
			if msg.Role != "tool" {
				out = append(out, msg)
			}
			continue
		}
		end := i + 1
		for end < len(messages) && messages[end].Role == "tool" {
			end++
		}
		answered := make(map[string]bool, end-i-1)
		for _, reply := range messages[i+1 : end] {
			answered[reply.ToolCallID] = true
		}
		calls := make([]llm.ToolCall, 0, len(answered))
		for _, call := range msg.ToolCalls {
			if answered[call.ID] {
				calls = append(calls, call)
			}
		}
		if len(calls) > 0 {
			msg.ToolCalls = calls
			out = append(out, msg)
			out = append(out, messages[i+1:end]...)
		}
		i = end - 1
	}
	return out
}

// Approval receipts have stable IDs. Most already appear in the checkpoint
// after a second pause. Append only newly decided operations in arrival order.
func appendApprovalHistory(messages, approvals []llm.Message) []llm.Message {
	seen := make(map[string]bool)
	for _, msg := range messages {
		if msg.Role == "tool" {
			seen[msg.ToolCallID] = true
		}
	}
	for i := 0; i+1 < len(approvals); i += 2 {
		reply := approvals[i+1]
		if !seen[reply.ToolCallID] {
			messages = append(messages, approvals[i], reply)
		}
	}
	return messages
}
