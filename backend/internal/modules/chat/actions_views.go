package chat

import (
	"context"
	"net/http"
	"strings"
)

func (m *Module) executeViewReadAction(ctx context.Context, sessionID, name string, args map[string]any) (any, error) {
	id := strings.TrimSpace(stringArg(args, "pageId"))
	if name != "ui.list_views" && id == "" {
		return nil, &actionError{Code: "INVALID_ACTION_ARGS", Status: http.StatusBadRequest, Message: "pageId 不能为空"}
	}
	var data map[string]any
	var err error
	switch name {
	case "ui.list_views":
		data, err = m.listViewPages(ctx, sessionID)
	case "ui.view.versions":
		data, err = m.listViewVersions(ctx, sessionID, id)
	case "ui.view.version":
		version := intArg(args, "version", 0)
		raw, number := args["version"].(float64)
		if version < 1 || (number && raw != float64(version)) {
			return nil, &actionError{Code: "INVALID_ACTION_ARGS", Status: http.StatusBadRequest, Message: "version 必须是正整数"}
		}
		data, err = m.readViewVersion(ctx, sessionID, id, version)
	}
	return data, viewActionError(err)
}
