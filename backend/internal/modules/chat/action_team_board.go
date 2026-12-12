package chat

import (
	"context"
	"net/http"
	"strings"
)

type teamBoardActionReader interface {
	TeamBoardForAction(context.Context, string) (map[string]any, error)
}

// executeTeamBoardAction preserves the read-only /api/team taskboard projection,
// but derives its session from the server-established turn context.
func (m *Module) executeTeamBoardAction(ctx context.Context, sessionID string) (any, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "当前会话不可用", Status: http.StatusBadRequest}
	}
	if m.sessions != nil {
		if _, err := m.sessions.Get(ctx, sessionID); err != nil {
			return nil, sessionOwnerActionError(err)
		}
	}
	reader, ok := m.taskSvc.(teamBoardActionReader)
	if !ok {
		return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "任务板不可用", Status: http.StatusNotImplemented}
	}
	board, err := reader.TeamBoardForAction(ctx, sessionID)
	if err != nil {
		return nil, &actionError{Code: "ACTION_INTERNAL", Message: "读取任务板失败", Status: http.StatusInternalServerError}
	}
	return board, nil
}
