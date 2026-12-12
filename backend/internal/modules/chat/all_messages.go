package chat

import (
	"context"
	"net/http"
	"strings"

	"simo/internal/platform/httpserver"
)

const maxAllSessionMessages = 50000

// handleSessionMessagesAll 返回会话全部消息（时间正序、不分页）；scope=all 的另一种路径是 /messages/all。
func (m *Module) handleSessionMessagesAll(w http.ResponseWriter, r *http.Request) {
	result, err := m.readSessionHistory(r.Context(), r.PathValue("id"), r.URL.Query().Get("scope"))
	if err != nil {
		if err.Status == http.StatusInternalServerError {
			httpserver.WriteError(w, err.Status, err.Message)
		} else {
			httpserver.WriteJSON(w, err.Status, map[string]any{
				"ok": false, "error": map[string]any{"code": err.Code, "message": err.Message},
			})
		}
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, result)
}

func (m *Module) readSessionHistory(ctx context.Context, sessionID, scope string) (map[string]any, *actionError) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, &actionError{Status: http.StatusBadRequest, Code: "invalid_session", Message: "sessionId 不能为空"}
	}
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope != "" && scope != "all" {
		return nil, &actionError{Status: http.StatusBadRequest, Code: "invalid_scope", Message: "scope 只支持 all"}
	}
	archived := false
	if m.sessions != nil {
		session, err := m.sessions.Get(ctx, sessionID)
		if err != nil {
			return nil, &actionError{Status: http.StatusNotFound, Code: "session_not_found", Message: "会话不存在"}
		}
		archived = session.Archived != 0
	}
	var total int
	if err := m.store.QueryRow(ctx, `SELECT COUNT(*) FROM messages WHERE session_id=? AND internal=0`, sessionID).Scan(&total); err != nil {
		return nil, &actionError{Status: http.StatusInternalServerError, Code: "internal_error", Message: "读取消息失败"}
	}
	if total > maxAllSessionMessages {
		return nil, &actionError{Status: http.StatusRequestEntityTooLarge, Code: "messages_too_many", Message: "消息量超过单次全量上限 50000 条，请按会话拆分或使用分页接口"}
	}
	list, err := m.listMessagesForSessions(ctx, []string{sessionID})
	if err != nil {
		m.log.Error("读取会话全量消息失败", "err", err, "sessionId", sessionID)
		return nil, &actionError{Status: http.StatusInternalServerError, Code: "internal_error", Message: "读取消息失败"}
	}
	titles := m.sessionTitles(ctx, []string{sessionID})
	m.attachSessionPaths(ctx, list)
	m.attachReplySnapshots(ctx, list)
	m.attachAgentIDs(ctx, list)
	m.attachCards(ctx, list)
	m.attachRouteFields(ctx, list)
	m.attachFinishedAt(ctx, list)
	for i := range list {
		list[i].SessionTitle = titles[list[i].SessionID]
	}
	if list == nil {
		list = []Message{}
	}
	return map[string]any{
		"ok": true, "sessionId": sessionID, "scope": "all", "archived": archived,
		"messages": list, "total": len(list), "pagination": false,
	}, nil
}
