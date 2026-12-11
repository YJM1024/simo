package chat

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/platform/httpserver"
)

// messagePosition matches the timestamp and row order used by the durable read cursor.
type messagePosition struct {
	At    int64 `json:"at"`
	Order int64 `json:"order"`
}

type sessionReadEvent struct {
	SessionID string           `json:"sessionId"`
	Position  *messagePosition `json:"position,omitempty"`
}

// markSessionRead 把会话游标推进到该会话当前最新消息。
//
// 语义（与判定口径一致）：游标取"最新一条可见消息的位置 (at, rowid)"，未读判定是"存在位置更晚的
// agent 消息"。无消息时没有可推进的断点，不写游标；只有游标真正前进才广播
// session_read，所以重复调用既不改状态也不制造事件风暴。
func (m *Module) markSessionRead(ctx context.Context, sessionID string) (*messagePosition, error) {
	var messageID string
	var position messagePosition
	err := m.store.QueryRow(ctx,
		`SELECT id, at, rowid FROM messages WHERE session_id = ? AND internal = 0 ORDER BY at DESC, rowid DESC LIMIT 1`,
		sessionID).Scan(&messageID, &position.At, &position.Order)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取会话最新消息失败: %w", err)
	}
	changed, err := m.markReadAt(ctx, sessionID, position.At, messageID)
	if err != nil {
		return nil, err
	}
	if changed && m.events != nil {
		_, _ = m.events.Append(ctx, eventlog.TypeSessionRead, sessionReadEvent{SessionID: sessionID, Position: &position})
	}
	return &position, nil
}

// markReadAt 是游标推进原语：按 (at, rowid) 单调推进（同一毫秒内按写入顺序，两者均相同才是重放），返回游标是否真的前进。
// 比较与写入放在同一条 UPSERT 里，避免"先读后写"的 TOCTOU。
func (m *Module) markReadAt(ctx context.Context, sessionID string, at int64, messageID string) (bool, error) {
	changed := false
	err := m.store.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO session_read_cursors(
				session_id, last_read_at, last_read_message_id, updated_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(session_id) DO UPDATE SET
				last_read_at = excluded.last_read_at,
				last_read_message_id = excluded.last_read_message_id,
				updated_at = excluded.updated_at
			WHERE EXISTS (SELECT 1 FROM messages WHERE id = session_read_cursors.last_read_message_id AND internal = 1)
			   OR excluded.last_read_at > session_read_cursors.last_read_at
			   OR (excluded.last_read_at = session_read_cursors.last_read_at
			       AND (SELECT rowid FROM messages WHERE id = excluded.last_read_message_id)
			         > COALESCE((SELECT rowid FROM messages WHERE id = session_read_cursors.last_read_message_id), 0))`,
			sessionID, at, messageID, time.Now().UTC().Format(time.RFC3339Nano))
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		changed = n > 0
		return nil
	})
	if err != nil {
		return false, err
	}
	return changed, nil
}

// 列表和即时未读事件共用同一游标口径。旧库缺少消息 ID 时沿用时间游标。
// 曾指向内部消息的旧游标以该行写入位置为界，下次标记时替换为可见消息。
const unreadMessagePredicate = `NOT EXISTS (
	SELECT 1 FROM session_read_cursors c
	LEFT JOIN messages last_read ON last_read.id = c.last_read_message_id
	WHERE c.session_id = m.session_id AND (
		(last_read.internal = 1 AND last_read.rowid >= m.rowid)
		OR (COALESCE(last_read.internal, 0) = 0 AND (
			c.last_read_at > m.at OR (c.last_read_at = m.at AND
				(last_read.rowid IS NULL OR last_read.rowid >= m.rowid))
		))
	)
)`

// UnreadSessionIDs 返回有未读的会话 id 集合（供会话列表/树投影 hasUnread）。
//
// 判定：存在一条可见的 agent 消息晚于该会话游标即未读；没有游标时任意 agent 消息
// 即未读。只看 agent 侧（role=agent）且 internal=0，用户自己发的消息永不产生未读。
func (m *Module) UnreadSessionIDs(ctx context.Context) (map[string]bool, error) {
	rows, err := m.store.Query(ctx, `SELECT s.id FROM sessions s
		WHERE EXISTS (
			SELECT 1 FROM messages m
			WHERE m.session_id = s.id AND m.role = ? AND m.internal = 0
			  AND `+unreadMessagePredicate+`
		)`, RoleAgent)
	if err != nil {
		return nil, fmt.Errorf("查询未读会话失败: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]bool, 8)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// handleSessionRead 实现 POST /api/sessions/{id}/read：把游标推进到该会话当前最新消息。
// 主会话同样适用（主会话只是不可归档，未读照常）；幂等，重复调用返回同样的信封。
func (m *Module) handleSessionRead(w http.ResponseWriter, r *http.Request) {
	sessionID := strings.TrimSpace(r.PathValue("id"))
	if sessionID == "" || !validPathSegment(sessionID) {
		httpserver.WriteError(w, http.StatusBadRequest, "sessionId 非法")
		return
	}
	if m.sessions != nil {
		if _, err := m.sessions.Get(r.Context(), sessionID); err != nil {
			httpserver.WriteError(w, http.StatusNotFound, "会话不存在")
			return
		}
	}
	position, err := m.markSessionRead(r.Context(), sessionID)
	if err != nil {
		m.log.Error("标记会话已读失败", "err", err, "sessionId", sessionID)
		httpserver.WriteError(w, http.StatusInternalServerError, "标记已读失败")
		return
	}
	response := map[string]any{"ok": true, "sessionId": sessionID, "hasUnread": false}
	if position != nil {
		response["position"] = position
	}
	httpserver.WriteJSON(w, http.StatusOK, response)
}
