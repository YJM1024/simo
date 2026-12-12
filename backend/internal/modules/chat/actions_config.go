package chat

import (
	"net/http"
	"time"
)

// Only the two existing runtime settings are editable. Validate the whole
// request before taking the lock so a rejected pair has no partial effect.
func (m *Module) updateRuntimeSettings(args map[string]any) (any, error) {
	invalid := &actionError{Code: "INVALID_ACTION_ARGS", Status: http.StatusBadRequest, Message: "请指定 workflowTokenBudget 或 approvalTtlMs，并提供正整数"}
	for field := range args {
		switch field {
		case "key", "value", "workflowTokenBudget", "approvalTtlMs":
		case "id", "session", "sessionId", "dry_run", "dryRun", "source", "idempotencyKey":
			// The CLI and the HTTP action transport attach these to the request.
		default:
			return nil, invalid
		}
	}
	budget, hasBudget := args["workflowTokenBudget"]
	ttl, hasTTL := args["approvalTtlMs"]
	key, hasKey := args["key"]
	value, hasValue := args["value"]
	if hasKey || hasValue {
		if !hasKey || !hasValue || hasBudget || hasTTL {
			return nil, invalid
		}
		switch key {
		case "workflowTokenBudget":
			budget, hasBudget = value, true
		case "approvalTtlMs":
			ttl, hasTTL = value, true
		default:
			return nil, invalid
		}
	}
	number := func(raw any) int64 {
		switch v := raw.(type) {
		case int:
			return int64(v)
		case int64:
			return v
		case float64:
			if v == float64(int64(v)) {
				return int64(v)
			}
		}
		return 0
	}
	tokens, ms := number(budget), number(ttl)
	if (!hasBudget && !hasTTL) || (hasBudget && (tokens < 1 || tokens > 1<<53-1)) || (hasTTL && (ms < 1 || ms > int64((1<<63-1)/time.Millisecond))) {
		return nil, invalid
	}
	m.runtimeMu.Lock()
	defer m.runtimeMu.Unlock()
	if hasBudget {
		m.runtimeCfg.WorkflowTokenBudget = tokens
	}
	if hasTTL {
		m.runtimeCfg.ApprovalTTLMs = ms
	}
	return map[string]any{"ok": true}, nil
}
