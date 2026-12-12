package chat

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

// Approval parameters belong to the local operator. Preserve the original
// unfiltered inbox only when the operator didn't select a session.
func (m *Module) operatorApprovalRead(ctx context.Context, sessionID, name string, args map[string]any) (any, error) {
	if ctx.Value(localDecisionKey{}) != true {
		return nil, &actionError{Status: http.StatusForbidden, Code: "OPERATOR_REQUIRED", Message: "仅本机操作员可以读取审批记录"}
	}
	selected := ""
	for _, selector := range []string{"sessionId", "session"} {
		if _, ok := args[selector]; ok {
			if strings.TrimSpace(sessionID) == "" || stringArg(args, selector) != sessionID {
				return nil, &actionError{Status: http.StatusBadRequest, Code: "INVALID_ACTION_ARGS", Message: "请指定一致的会话"}
			}
			selected = sessionID
		}
	}
	unavailable := &actionError{Status: http.StatusServiceUnavailable, Code: "APPROVAL_UNAVAILABLE", Message: "暂时无法读取审批记录"}
	if name == "permission.approvals" {
		rows, err := m.listApprovalsForSession(ctx, selected)
		if err != nil {
			return nil, unavailable
		}
		return rows, nil
	}
	row, err := m.getApproval(ctx, strings.TrimSpace(stringArg(args, "id")))
	if errors.Is(err, errApprovalNotFound) || err == nil && selected != "" && row.SessionID != selected {
		return nil, &actionError{Status: http.StatusNotFound, Code: "APPROVAL_NOT_FOUND", Message: "审批不存在"}
	}
	if err != nil {
		return nil, unavailable
	}
	return row, nil
}
