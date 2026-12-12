package chat

import (
	"context"
	"net/http"
	"strings"
)

// executeTeamReadAction is the session-scoped counterpart of
// GET /api/sessions/{id}/team. Optional IDs constrain the request; they never
// establish a caller's identity or select an unrelated team's data.
func (m *Module) executeTeamReadAction(ctx context.Context, sessionID string, args map[string]any) (any, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, &actionError{Code: "INVALID_ACTION_ARGS", Message: "当前会话不可用", Status: http.StatusBadRequest}
	}
	for _, key := range []string{"id", "sessionId"} {
		requested := strings.TrimSpace(stringArg(args, key))
		if requested != "" && requested != sessionID {
			return nil, &actionError{Code: "TEAM_ACCESS_DENIED", Message: "只能读取当前会话所属团队", Status: http.StatusForbidden}
		}
	}
	team, members, err := m.teamForSession(ctx, sessionID)
	if err != nil {
		return nil, &actionError{Code: "ACTION_INTERNAL", Message: "读取团队失败", Status: http.StatusInternalServerError}
	}
	teamID := ""
	if team != nil {
		teamID = stringArg(team, "id")
	}
	if requested := strings.TrimSpace(stringArg(args, "teamId")); requested != "" && requested != teamID {
		return nil, &actionError{Code: "TEAM_ACCESS_DENIED", Message: "只能读取当前会话所属团队", Status: http.StatusForbidden}
	}
	if strings.TrimSpace(stringArg(args, "teamId")) != "" {
		var templateID string
		var templateVersion int64
		if err := m.store.QueryRow(ctx, `SELECT template_id,template_version FROM teams WHERE id=?`, teamID).Scan(&templateID, &templateVersion); err != nil {
			return nil, &actionError{Code: "ACTION_INTERNAL", Message: "读取团队失败", Status: http.StatusInternalServerError}
		}
		var template any
		if templateID != "" {
			// The HTTP projection historically omits a template read error while
			// preserving the rest of the team projection.
			template, _ = m.templateView(ctx, templateID)
		}
		deliverables, err := m.teamDeliverables(ctx, teamID)
		if err != nil {
			return nil, &actionError{Code: "ACTION_INTERNAL", Message: "读取团队交付物失败", Status: http.StatusInternalServerError}
		}
		triggers, err := m.teamTriggers(ctx, teamID)
		if err != nil {
			return nil, &actionError{Code: "ACTION_INTERNAL", Message: "读取团队触发器失败", Status: http.StatusInternalServerError}
		}
		team["templateId"] = templateID
		team["templateVersion"] = templateVersion
		return map[string]any{"ok": true, "team": team, "template": template,
			"members": members, "deliverables": deliverables, "triggers": triggers}, nil
	}
	return map[string]any{"ok": true, "team": team, "members": members}, nil
}
