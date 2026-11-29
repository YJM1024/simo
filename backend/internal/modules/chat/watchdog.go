package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/platform/clock"
)

const (
	defaultStreamIdleTimeout = 120 * time.Second
	defaultTurnTotalTimeout  = 10 * time.Minute
)

func envDurationMs(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return fallback
	}
	return time.Duration(value) * time.Millisecond
}

func streamIdleTimeout() time.Duration {
	return envDurationMs("SIMO_STREAM_IDLE_TIMEOUT_MS", defaultStreamIdleTimeout)
}

func turnTotalTimeout() time.Duration {
	return envDurationMs("SIMO_TURN_TIMEOUT_MS", defaultTurnTotalTimeout)
}

// recoverStaleStreaming 修复历史遗留的 streaming 消息（服务启动时没有活跃 turn）。
func (m *Module) recoverStaleStreaming(ctx context.Context) {
	rows, err := m.store.Query(ctx, `SELECT id,session_id FROM messages WHERE status='streaming' ORDER BY rowid ASC`)
	if err != nil {
		return
	}
	type staleReply struct{ id, session string }
	ids := make([]staleReply, 0, 8)
	for rows.Next() {
		var reply staleReply
		if rows.Scan(&reply.id, &reply.session) == nil {
			ids = append(ids, reply)
		}
	}
	_ = rows.Close()
	if len(ids) == 0 {
		return
	}
	m.mu.Lock()
	active := make(map[string]bool, len(m.active))
	for id := range m.active {
		active[id] = true
	}
	m.mu.Unlock()
	now := clock.NowUnixMilli()
	recovered := 0
	for _, reply := range ids {
		id := reply.id
		if active[id] {
			continue
		}
		reason := "服务重启时检测到未完成的回复，已自动标记为失败。"
		payload := donePayload{ID: id, SessionID: reply.session, Status: StatusFailed, Reason: "instance_restarted_streaming_recovered"}
		committed, err := m.commitReplyFailure(ctx, payload, func(tx *sql.Tx) error {
			result, err := tx.ExecContext(ctx, `UPDATE messages SET status='failed', finished_at=?,
				text=CASE WHEN trim(text)='' THEN ? ELSE text || ? END
				WHERE id=? AND status='streaming'`,
				now, reason, "\n\n["+reason+"]", id)
			if err != nil {
				return err
			}
			return requireStreamingReply(result)
		})
		if err != nil || !committed {
			continue
		}
		recovered++
		m.insertRecoveryAction(ctx, "message", id, "streaming_recovered", map[string]any{
			"reason": "instance restarted while streaming",
		})
	}
	if recovered > 0 {
		if m.events != nil {
			if _, err := m.events.Append(ctx, eventlog.TypeStatus, statusPayload{State: "idle"}); err != nil {
				m.log.Warn("写 status(idle) 失败", "err", err)
			}
		}
		m.log.Warn("已恢复遗留 streaming 消息", "count", recovered)
	}
}

// checkTurnWatchdog 由 runtime ticker 每秒调用；超时后先取消再落 failed。
func (m *Module) checkTurnWatchdog() {
	m.checkTurnWatchdogAt(clock.NowUnixMilli())
}

func (m *Module) checkTurnWatchdogAt(now int64) {
	m.retryTimedOutTurns()
	idleLimit := streamIdleTimeout()
	totalLimit := turnTotalTimeout()
	m.mu.Lock()
	active := make([]*activeTurn, 0, len(m.active))
	for _, turn := range m.active {
		active = append(active, turn)
	}
	m.mu.Unlock()
	for _, turn := range active {
		if turn == nil || turn.timeout() != "" {
			continue
		}
		last := turn.lastActivity.Load()
		started := turn.StartedAt
		reason := ""
		if started > 0 && now-started > totalLimit.Milliseconds() {
			reason = "reply_total_timeout"
		} else if last > 0 && now-last > idleLimit.Milliseconds() {
			reason = "reply_idle_timeout"
		}
		if reason == "" {
			continue
		}
		if !turn.setTimeoutReason(reason) {
			continue
		}
		turn.cancel()
		go m.failTimedOut(turn, reason)
	}
}

var errReplyNoLongerStreaming = errors.New("reply no longer streaming")

func requireStreamingReply(result sql.Result) error {
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return errReplyNoLongerStreaming
	}
	return err
}

func (m *Module) commitReplyFailure(ctx context.Context, payload donePayload, write func(*sql.Tx) error) (bool, error) {
	var err error
	if m.events == nil {
		err = m.store.Write(ctx, write)
	} else {
		durable, commitErr := m.events.AppendWith(ctx, []eventlog.Entry{
			{Type: eventlog.TypeReplyDone, Payload: payload},
			{Type: eventlog.TypeMessageDone, Payload: payload},
		}, write)
		if len(durable) > 0 {
			return true, nil
		}
		err = commitErr
	}
	if errors.Is(err, errReplyNoLongerStreaming) {
		return false, nil
	}
	return err == nil, err
}

// A failed write remains eligible after the reply goroutine exits. The next
// runtime tick can commit its terminal state without restarting the model.
func (m *Module) retryTimedOutTurns() {
	m.mu.Lock()
	pending := make([]*activeTurn, 0, len(m.pendingTimeouts))
	for _, turn := range m.pendingTimeouts {
		pending = append(pending, turn)
	}
	m.mu.Unlock()
	for _, turn := range pending {
		m.failTimedOut(turn, turn.timeout())
	}
}

func (m *Module) failTimedOut(active *activeTurn, reason string) {
	if active == nil || reason == "" || !active.timeoutCommitMu.TryLock() {
		return
	}
	defer active.timeoutCommitMu.Unlock()
	if active.timeoutCommitted {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	label := "回复超时：长时间没有新内容，已自动中止。"
	if reason == "reply_total_timeout" {
		label = "回复超时：本轮总时长超过上限，已自动中止。"
	} else if reason == "instance_restarted_streaming_recovered" {
		label = "服务重启时检测到未完成的回复，已自动标记为失败。"
	}
	payload := donePayload{ID: active.ReplyID, SessionID: active.SessionID, Status: StatusFailed, Reason: reason}
	committed, err := m.commitReplyFailure(ctx, payload, func(tx *sql.Tx) error {
		var text string
		err := tx.QueryRowContext(ctx, `SELECT text FROM messages WHERE id=? AND status='streaming'`, active.ReplyID).Scan(&text)
		if errors.Is(err, sql.ErrNoRows) {
			return errReplyNoLongerStreaming
		}
		if err != nil {
			return err
		}
		if strings.TrimSpace(text) == "" {
			text = label + " 你可以重新发送消息。"
		} else {
			text = strings.TrimRight(text, " \n") + "\n\n[" + label + "]"
		}
		now := clock.NowUnixMilli()
		result, err := tx.ExecContext(ctx, `UPDATE messages SET status='failed',text=?,finished_at=?
			WHERE id=? AND status='streaming'`, text, now, active.ReplyID)
		if err != nil {
			return err
		}
		if err := requireStreamingReply(result); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE turns SET status=?, ended_at=? WHERE id=? AND status='running'`,
			"timeout", now, active.ID); err != nil {
			return err
		}
		detail, _ := json.Marshal(map[string]string{"reason": reason, "text": label})
		_, err = tx.ExecContext(ctx, `INSERT INTO recovery_actions(id, at, scope, ref_id, action, detail_json, event_seq)
			VALUES (?, ?, 'message', ?, 'streaming_timeout', ?, 0)`, newID("rec"), m.runtimeNow().UnixMilli(), active.ReplyID, string(detail))
		return err
	})
	m.mu.Lock()
	if err != nil {
		if m.pendingTimeouts == nil {
			m.pendingTimeouts = make(map[string]*activeTurn)
		}
		m.pendingTimeouts[active.ReplyID] = active
	} else {
		delete(m.pendingTimeouts, active.ReplyID)
		active.timeoutCommitted = true
	}
	m.mu.Unlock()
	if err != nil {
		m.log.Warn("保存回复超时失败，将等待重试", "replyId", active.ReplyID, "err", err)
	} else if committed {
		m.recordTurnMetrics(active, "timeout")
		m.log.Warn("回复超时已中止", "replyId", active.ReplyID, "reason", reason)
	}
}

func (m *Module) attachFinishedAt(ctx context.Context, messages []Message) {
	if len(messages) == 0 {
		return
	}
	ids := cardMessageIDs(messages)
	if len(ids) == 0 {
		return
	}
	byID := map[string]int64{}
	for _, chunk := range chunkStrings(ids, 80) {
		placeholders := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, id := range chunk {
			placeholders[i] = "?"
			args[i] = id
		}
		rows, err := m.store.Query(ctx, `SELECT id,finished_at FROM messages
			WHERE id IN (`+strings.Join(placeholders, ",")+`)`, args...)
		if err != nil {
			continue
		}
		for rows.Next() {
			var id string
			var finishedAt int64
			if rows.Scan(&id, &finishedAt) == nil {
				byID[id] = finishedAt
			}
		}
		_ = rows.Close()
	}
	for i := range messages {
		messages[i].FinishedAt = byID[messages[i].ID]
	}
}
