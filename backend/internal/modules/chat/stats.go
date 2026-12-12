package chat

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"simo/internal/platform/httpserver"
)

type statsBucket struct {
	Start            int64  `json:"start"`
	End              int64  `json:"end"`
	Label            string `json:"label"`
	Value            int64  `json:"value"`
	Messages         int64  `json:"messages"`
	Tokens           int64  `json:"tokens"`
	Tasks            int64  `json:"tasks"`
	PromptTokens     int64  `json:"promptTokens"`
	CompletionTokens int64  `json:"completionTokens"`
	ReasoningTokens  int64  `json:"reasoningTokens"`
}

type statsSession struct {
	SessionID        string `json:"sessionId"`
	SessionTitle     string `json:"sessionTitle,omitempty"`
	Messages         int64  `json:"messages"`
	Tokens           int64  `json:"tokens"`
	Tasks            int64  `json:"tasks"`
	PromptTokens     int64  `json:"promptTokens"`
	CompletionTokens int64  `json:"completionTokens"`
	ReasoningTokens  int64  `json:"reasoningTokens"`
}

func (m *Module) handleStats(w http.ResponseWriter, r *http.Request) {
	metric := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("metric")))
	if metric == "" {
		metric = "messages"
	}
	if metric != "messages" && metric != "tokens" && metric != "tasks" {
		httpserver.WriteError(w, http.StatusBadRequest, "metric 只支持 messages|tokens|tasks")
		return
	}
	granularity := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("granularity")))
	if granularity == "" {
		granularity = "day"
	}
	if granularity != "day" && granularity != "week" && granularity != "month" {
		httpserver.WriteError(w, http.StatusBadRequest, "granularity 只支持 day|week|month")
		return
	}
	now := time.Now()
	to := now
	if raw := strings.TrimSpace(r.URL.Query().Get("to")); raw != "" {
		parsed, err := parseStatsTime(raw, true)
		if err != nil {
			httpserver.WriteError(w, http.StatusBadRequest, "to 时间非法")
			return
		}
		to = parsed
	}
	from := to.AddDate(0, 0, -30)
	if raw := strings.TrimSpace(r.URL.Query().Get("from")); raw != "" {
		parsed, err := parseStatsTime(raw, false)
		if err != nil {
			httpserver.WriteError(w, http.StatusBadRequest, "from 时间非法")
			return
		}
		if parsed.After(to) {
			httpserver.WriteError(w, http.StatusBadRequest, "from 不能晚于 to")
			return
		}
		from = parsed
	}
	sessionFilter := strings.TrimSpace(r.URL.Query().Get("sessionId"))
	if from.After(to) {
		httpserver.WriteError(w, http.StatusBadRequest, "from 不能晚于 to")
		return
	}

	buckets := buildStatsBuckets(from, to, granularity)
	if len(buckets) == 1000 && buckets[len(buckets)-1].End < to.UnixMilli() {
		httpserver.WriteError(w, http.StatusBadRequest, "时间区间超过 1000 个统计分组")
		return
	}
	bucketIndex := make(map[int64]int, len(buckets))
	for i := range buckets {
		bucketIndex[buckets[i].Start] = i
	}
	sessions := make(map[string]*statsSession)
	ensureSession := func(id string) *statsSession {
		if item, ok := sessions[id]; ok {
			return item
		}
		item := &statsSession{SessionID: id}
		sessions[id] = item
		return item
	}
	addMessage := func(sessionID string, at int64) {
		ensureSession(sessionID).Messages++
		if idx, ok := bucketIndex[bucketStart(time.UnixMilli(at), granularity).UnixMilli()]; ok {
			buckets[idx].Messages++
		}
	}
	addTask := func(sessionID string, at int64) {
		ensureSession(sessionID).Tasks++
		if idx, ok := bucketIndex[bucketStart(time.UnixMilli(at), granularity).UnixMilli()]; ok {
			buckets[idx].Tasks++
		}
	}
	addTokens := func(sessionID string, at int64, prompt, completion, reasoning, total int64) {
		item := ensureSession(sessionID)
		item.PromptTokens += prompt
		item.CompletionTokens += completion
		item.ReasoningTokens += reasoning
		item.Tokens += total
		if idx, ok := bucketIndex[bucketStart(time.UnixMilli(at), granularity).UnixMilli()]; ok {
			buckets[idx].PromptTokens += prompt
			buckets[idx].CompletionTokens += completion
			buckets[idx].ReasoningTokens += reasoning
			buckets[idx].Tokens += total
		}
	}

	fromMS := from.UnixMilli()
	toMS := to.UnixMilli()
	// Consume and close each cursor before looking up associated resources. The
	// application uses a single SQLite connection for both projections and lookups.
	for _, series := range []struct {
		query string
		add   func(string, int64)
	}{
		{`SELECT session_id,at FROM messages WHERE at BETWEEN ? AND ? AND internal=0 AND role IN ('user','agent')`, addMessage},
		{`SELECT session_id,created_at FROM tasks WHERE created_at BETWEEN ? AND ?`, addTask},
	} {
		query := series.query
		args := []any{fromMS, toMS}
		if sessionFilter != "" {
			query += " AND session_id=?"
			args = append(args, sessionFilter)
		}
		rows, err := m.store.Query(r.Context(), query, args...)
		if err != nil {
			httpserver.WriteError(w, http.StatusInternalServerError, "读取统计失败")
			return
		}
		for rows.Next() {
			var id string
			var at int64
			if err = rows.Scan(&id, &at); err != nil {
				break
			}
			series.add(id, at)
		}
		rowErr := rows.Err()
		closeErr := rows.Close()
		if err != nil || rowErr != nil || closeErr != nil {
			httpserver.WriteError(w, http.StatusInternalServerError, "读取统计失败")
			return
		}
	}
	seen := map[string]bool{}
	samples, err := m.queryUsageSamples(r.Context(), fromMS, toMS, seen)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取用量失败")
		return
	}
	turns, err := m.queryMetricTurns(r.Context(), fromMS, toMS)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取历史用量失败")
		return
	}
	for _, sample := range workbenchTokenSamples(samples, turns, seen) {
		if sessionFilter != "" && sample.sessionID != sessionFilter {
			continue
		}
		addTokens(sample.sessionID, sample.at, sample.prompt, sample.completion, sample.reasoning, sample.total)
	}

	bySession := make([]statsSession, 0, len(sessions))
	for _, item := range sessions {
		item.SessionTitle = m.sessionTitle(r.Context(), item.SessionID)
		bySession = append(bySession, *item)
	}
	sort.Slice(bySession, func(i, j int) bool { return bySession[i].SessionID < bySession[j].SessionID })
	totals := statsSession{}
	for i := range buckets {
		switch metric {
		case "messages":
			buckets[i].Value = buckets[i].Messages
		case "tasks":
			buckets[i].Value = buckets[i].Tasks
		case "tokens":
			buckets[i].Value = buckets[i].Tokens
		}
	}
	for _, item := range bySession {
		totals.Messages += item.Messages
		totals.Tokens += item.Tokens
		totals.Tasks += item.Tasks
		totals.PromptTokens += item.PromptTokens
		totals.CompletionTokens += item.CompletionTokens
		totals.ReasoningTokens += item.ReasoningTokens
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{
		"ok": true, "metric": metric, "granularity": granularity,
		"from": from.UnixMilli(), "to": to.UnixMilli(),
		"buckets": buckets, "bySession": bySession, "totals": totals,
	})
}

func parseStatsTime(raw string, endOfDay bool) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if value, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return time.UnixMilli(value), nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if parsed, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
			return parsed, nil
		}
	}
	if parsed, err := time.ParseInLocation("2006-01-02", raw, time.Local); err == nil {
		if endOfDay {
			return parsed.AddDate(0, 0, 1).Add(-time.Millisecond), nil
		}
		return parsed, nil
	}
	return time.Time{}, fmt.Errorf("非法时间")
}

func bucketStart(t time.Time, granularity string) time.Time {
	t = t.In(time.Local)
	switch granularity {
	case "week":
		offset := (int(t.Weekday()) + 6) % 7
		return time.Date(t.Year(), t.Month(), t.Day()-offset, 0, 0, 0, 0, time.Local)
	case "month":
		return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.Local)
	default:
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
	}
}

func nextBucket(t time.Time, granularity string) time.Time {
	switch granularity {
	case "week":
		return t.AddDate(0, 0, 7)
	case "month":
		return t.AddDate(0, 1, 0)
	default:
		return t.AddDate(0, 0, 1)
	}
}

func buildStatsBuckets(from, to time.Time, granularity string) []statsBucket {
	start := bucketStart(from, granularity)
	end := to.In(time.Local)
	out := make([]statsBucket, 0, 16)
	for i := 0; i < 1000; i++ {
		next := nextBucket(start, granularity)
		if start.After(end) {
			break
		}
		out = append(out, statsBucket{
			Start: start.UnixMilli(), End: next.Add(-time.Millisecond).UnixMilli(),
			Label: statsLabel(start, granularity),
		})
		start = next
	}
	return out
}

func statsLabel(t time.Time, granularity string) string {
	switch granularity {
	case "month":
		return t.Format("2006-01")
	case "week":
		return t.Format("2006-01-02") + " 周"
	default:
		return t.Format("2006-01-02")
	}
}
