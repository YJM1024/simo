package chat

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	coresession "simo/internal/core/session"
	coretask "simo/internal/core/task"
)

type sessionOverviewActions interface {
	OverviewForAction(context.Context, string, bool) (any, error)
}

type sessionChildrenAction interface {
	ChildrenForAction(context.Context, string) (map[string]any, error)
}

type sessionFollowupsAction interface {
	FollowupsForAction(context.Context, string) ([]coretask.Followup, error)
}

func (m *Module) executeConversationAction(ctx context.Context, sessionID, name string, args map[string]any) (any, error) {
	id := strings.TrimSpace(stringArg(args, "id"))
	switch name {
	case "session.overview.get", "session.overview.refresh", "session.children", "session.followups", "chat.history":
		if sessionID == "" || id != sessionID {
			return nil, &actionError{Code: "NOT_FOUND", Message: "会话不存在", Status: http.StatusNotFound}
		}
	}
	switch name {
	case "session.overview.get", "session.overview.refresh":
		sessions, ok := m.sessions.(sessionOverviewActions)
		if !ok {
			return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "当前未启用会话概览", Status: http.StatusNotImplemented}
		}
		overview, err := sessions.OverviewForAction(ctx, id, name == "session.overview.refresh")
		if errors.Is(err, coresession.ErrNotFound) {
			return nil, &actionError{Code: "NOT_FOUND", Message: "会话不存在", Status: http.StatusNotFound}
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"overview": overview}, nil
	case "session.children":
		sessions, ok := m.sessions.(sessionChildrenAction)
		if !ok {
			return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "当前未启用子会话查询", Status: http.StatusNotImplemented}
		}
		result, err := sessions.ChildrenForAction(ctx, id)
		if errors.Is(err, coresession.ErrNotFound) {
			return nil, &actionError{Code: "NOT_FOUND", Message: "会话不存在", Status: http.StatusNotFound}
		}
		return result, err
	case "chat.history":
		result, err := m.readSessionHistory(ctx, id, stringArg(args, "scope"))
		if err != nil {
			return nil, err
		}
		return result, nil
	case "session.followups":
		return m.readFollowupsAction(ctx, id)
	case "ui.card.get", "ui.card.versions":
		return m.readCardAction(ctx, sessionID, id, name == "ui.card.versions")
	case "chat.retract":
		return m.retractActiveReplyAction(ctx, sessionID, id)
	default:
		return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "此会话动作不可用", Status: http.StatusNotImplemented}
	}
}

func (m *Module) readFollowupsAction(ctx context.Context, id string) (any, error) {
	tasks, ok := m.taskSvc.(sessionFollowupsAction)
	if !ok {
		return nil, &actionError{Code: "ACTION_UNSUPPORTED", Message: "当前未启用跟进查询", Status: http.StatusNotImplemented}
	}
	if m.sessions != nil {
		if _, err := m.sessions.Get(ctx, id); err != nil {
			return nil, &actionError{Code: "task_not_found", Message: "会话不存在", Status: http.StatusNotFound}
		}
	}
	items, err := tasks.FollowupsForAction(ctx, id)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "followups": items}, nil
}

func (m *Module) readCardAction(ctx context.Context, sessionID, id string, versions bool) (any, error) {
	if sessionID == "" || id == "" {
		return nil, &actionError{Code: "CARD_NOT_FOUND", Message: "卡片不存在", Status: http.StatusNotFound}
	}
	card, err := m.readCard(ctx, id, sessionID)
	if err != nil {
		return nil, cardErrorToActionError(err)
	}
	if versions {
		history, err := m.readCardVersions(ctx, card.ID)
		if err != nil {
			return nil, err
		}
		return history, nil
	}
	if card.expired(time.Now().UnixMilli()) {
		card.Status = "expired"
	}
	return map[string]any{"ok": true, "card": card, "id": card.ID, "version": card.Version, "status": card.Status}, nil
}

func (m *Module) retractActiveReplyAction(ctx context.Context, sessionID, replyID string) (any, error) {
	if replyID == "" || m.findActive(sessionID, replyID) == nil {
		return nil, &actionError{Code: "NOT_FOUND", Message: "没有找到当前会话中指定的在途回复", Status: http.StatusNotFound}
	}
	if err := m.correct(ctx, sessionID, "", replyID, ""); err != nil {
		return nil, err
	}
	var status string
	if err := m.store.QueryRow(ctx, `SELECT status FROM messages WHERE id=? AND session_id=?`, replyID, sessionID).Scan(&status); err != nil {
		return nil, err
	}
	if status != StatusRetracted {
		return nil, &actionError{Code: "ACTION_TARGET_CHANGED", Message: "指定回复已经结束或正在停止", Status: http.StatusConflict}
	}
	return map[string]any{"id": replyID, "sessionId": sessionID, "status": status}, nil
}
