package sessions

import (
	"database/sql"
	"errors"
	"net/http"

	"simo/internal/platform/httpserver"
)

// Supplement a projection whose group exceeds the 50-row first page. Task creation time
// and ID use the same stable ascending order as the initial projection.
func (m *Module) handleSpecTaskPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sessionID := r.PathValue("id")
	if _, err := m.Get(ctx, sessionID); err != nil {
		httpserver.WriteError(w, http.StatusNotFound, "会话不存在")
		return
	}
	state := r.PathValue("state")
	var predicate string
	switch state {
	case "done", "running":
		predicate = "t.status = ?"
	case "pending":
		predicate = "t.status IN (?, 'queued', 'blocked')"
	default:
		httpserver.WriteError(w, http.StatusBadRequest, "未知任务分组")
		return
	}
	after := r.URL.Query().Get("after")
	args := []any{sessionID, state}
	if after != "" {
		var at int64
		if err := m.store.QueryRow(ctx, "SELECT created_at FROM tasks WHERE session_id=? AND id=?", sessionID, after).Scan(&at); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				httpserver.WriteError(w, http.StatusBadRequest, "分页位置已失效，请重新展开分组")
			} else {
				httpserver.WriteError(w, http.StatusInternalServerError, "读取任务位置失败")
			}
			return
		}
		predicate += " AND (t.created_at, t.id) > (?, ?)"
		args = append(args, at, after)
	}
	args = append(args, maxSpecTaskLimit+1)
	rows, err := m.store.Query(ctx, `SELECT t.id, t.title, t.updated_at, coalesce((
		SELECT msg.id FROM messages msg WHERE msg.session_id=t.session_id AND msg.task_id=t.id AND msg.internal=0
		ORDER BY msg.at, msg.rowid LIMIT 1), '')
		FROM tasks t WHERE t.session_id=? AND `+predicate+` ORDER BY t.created_at, t.id LIMIT ?`, args...)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取任务分组失败")
		return
	}
	defer rows.Close()
	items := make([]specTaskView, 0, maxSpecTaskLimit)
	var nextAfter string
	for rows.Next() {
		if len(items) == maxSpecTaskLimit {
			nextAfter = items[len(items)-1].ID
			break
		}
		item := specTaskView{State: state}
		if err := rows.Scan(&item.ID, &item.Title, &item.UpdatedAt, &item.MessageID); err != nil {
			httpserver.WriteError(w, http.StatusInternalServerError, "读取任务分组失败")
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取任务分组失败")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "nextAfter": nextAfter})
}
