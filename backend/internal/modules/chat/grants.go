package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"strings"
)

// approvalGrantKey 是本会话允许的"工具 + 参数前缀"匹配键。
func approvalGrantKey(tool string, args map[string]any) string {
	if strings.TrimSpace(tool) == "" {
		return ""
	}
	scope := func(prefix, value string) string {
		if strings.TrimSpace(value) == "" {
			return ""
		}
		return prefix + value
	}
	switch tool {
	case "write", "edit":
		path := stringArg(args, "file_path")
		if _, present := args["file_path"]; !present {
			path = stringArg(args, "path")
		}
		return scope("path:", normalizeWorkspaceToolPath(path))
	case "pwsh":
		return scope("command:", strings.TrimSpace(stringArg(args, "command")))
	case "web_fetch":
		return scope("host:", urlHostKey(stringArg(args, "url")))
	case "web_search":
		return scope("query:", strings.TrimSpace(stringArg(args, "query")))
	default:
		raw, _ := json.Marshal(args)
		return scope("args:", string(raw))
	}
}

func addSessionGrantTx(ctx context.Context, tx *sql.Tx, sessionID, tool, key string, now int64) error {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(tool) == "" || key == "" {
		return &actionError{Code: "GRANT_SCOPE_REQUIRED", Message: "请指定授权范围，或改用仅允许一次", Status: http.StatusBadRequest}
	}
	ttl := sessionGrantLifetime()
	if ttl == 0 || now <= 0 || now > math.MaxInt64-ttl {
		return &actionError{Code: "GRANT_TTL_INVALID", Message: "会话授权有效期配置无效，请改用仅允许一次或联系管理员", Status: http.StatusServiceUnavailable}
	}
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO approval_grants(id,session_id,tool,grant_key,created_at,expires_at) VALUES (?,?,?,?,?,?)`,
		newID("grant"), sessionID, tool, key, now, now+ttl)
	return err
}

func (m *Module) hasSessionGrant(ctx context.Context, sessionID, tool string, args map[string]any) bool {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || sessionGrantLifetime() == 0 {
		return false
	}
	key := approvalGrantKey(tool, args)
	if key == "" {
		return false
	}
	// Grant keys are literal prefixes. SQL LIKE also treats punctuation in a
	// filename as wildcards and folds ASCII case. Keep existing keys verbatim.
	now := m.runtimeNow().UnixMilli()
	var one int
	err := m.store.QueryRow(ctx, `SELECT 1 FROM approval_grants
		WHERE session_id = ? AND tool = ? AND instr(grant_key, ':') > 1
		AND trim(substr(grant_key, instr(grant_key, ':')+1)) <> ''
		AND (grant_key = ? OR instr(?, grant_key) = 1)
		AND created_at>0 AND created_at<=? AND expires_at>? LIMIT 1`,
		sessionID, tool, key, key, now, now).Scan(&one)
	return err == nil && one == 1
}
