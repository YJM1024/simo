package memory

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	corememory "simo/internal/core/memory"
)

// column is selected by the calling query; scopes are always bound parameters.
func scopePredicate(column string, scopes []string) (string, []any) {
	var parts []string
	var args []any
	for _, scope := range scopes {
		scope = strings.TrimSpace(scope)
		if scope == "" {
			continue
		}
		if scope == "domain:" || scope == "task:" {
			parts = append(parts, column+" LIKE ?")
			args = append(args, scope+"%")
		} else {
			parts = append(parts, column+"=?")
			args = append(args, scope)
		}
	}
	return strings.Join(parts, " OR "), args
}

func (m *Module) searchContext(ctx context.Context, req corememory.SearchRequest) (corememory.SearchResult, error) {
	session := strings.TrimSpace(req.SessionID)
	agent := firstNonEmpty(req.AgentID, "agent:simo")
	scopes := normalizeScopes(req.Scopes)
	if len(req.Scopes) == 0 {
		scopes = []string{corememory.ScopeGlobal}
	}
	scopes = appendUniqueStrings(scopes, "domain:session-"+session, "domain:agent-"+strings.TrimPrefix(agent, "agent:"))
	if task := strings.TrimSpace(req.TaskID); task != "" {
		scopes = appendUniqueStrings(scopes, "task:"+task)
	}
	maxChars := req.MaxChars
	if maxChars <= 0 {
		maxChars = defaultMaxChars
	}
	limit := req.Limit
	if limit <= 0 || limit > 8 {
		limit = 8
	}
	out := corememory.SearchResult{Items: []corememory.Item{}, Query: strings.TrimSpace(req.Query), Scopes: scopes, Budget: maxChars}
	if out.Query == "" {
		return out, nil
	}
	agentic := false
	got := m.recall(ctx, RecallRequest{Query: out.Query, SessionID: session, AgentID: agent, TaskID: req.TaskID, readScopes: scopes,
		AllowAgentic: &agentic, IncludeDisputed: false, RequireCite: true, Trace: "off", Budget: map[string]any{"tokenBudget": float64(maxChars)}})
	if !got.OK {
		return out, errors.New("读取会话记忆失败")
	}
	remaining := maxChars
	for _, hit := range got.Items {
		if len(out.Items) >= limit || remaining <= 0 {
			break
		}
		item, err := m.getItem(ctx, hit.ItemID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return out, err
		}
		// The contextual projection only supplies the text fitting the caller's
		// budget. The persistent item remains complete for future drill-down.
		runes := []rune(hit.Content)
		if len(runes) > remaining {
			runes = runes[:remaining]
		}
		item.Content = string(runes)
		item.Cite = []string{hit.Cite}
		out.Items = append(out.Items, item)
		remaining -= len(runes)
	}
	m.enrichV3(ctx, out.Items)
	return out, nil
}
