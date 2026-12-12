package tasks

import (
	"context"
	"errors"

	coresession "simo/internal/core/session"
)

// ActionDeliverables is the scope-checked projection used by read-only file
// actions. Global results require an explicit operator authorization from the
// trusted chat boundary; an empty session ID alone never grants global access.
func (m *Module) ActionDeliverables(ctx context.Context, sessionID, taskID string, limit, offset int, operatorGlobal bool) (any, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		return nil, newConvError(400, "invalid_task_limit", "limit 必须在 1..100")
	}
	if offset < 0 {
		return nil, newConvError(400, "invalid_task_offset", "offset 必须是大于等于 0 的整数")
	}
	if sessionID == "" {
		if !operatorGlobal {
			return nil, newConvError(403, "forbidden", "全局交付物仅允许已授权的操作员读取")
		}
		items, total, err := m.ListUserDeliverables(ctx, limit, offset)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"ok": true, "deliverables": items, "total": total,
			"limit": limit, "offset": offset, "hasMore": offset+len(items) < total,
		}, nil
	}
	if m.sessions != nil {
		if _, err := m.sessions.Get(ctx, sessionID); err != nil {
			if errors.Is(err, coresession.ErrNotFound) {
				return nil, newConvError(404, "task_not_found", "会话不存在")
			}
			return nil, err
		}
	}
	if offset != 0 {
		return nil, newConvError(400, "invalid_task_offset", "会话交付物不支持 offset")
	}
	result, err := m.SessionDeliverables(ctx, sessionID, taskID, limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"ok": true, "groups": result.Groups, "total": result.Total,
		"fileCount": result.FileCount, "hasMore": result.HasMore,
	}, nil
}
