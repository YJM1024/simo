package system

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"simo/internal/platform/httpserver"
)

const retainedRuntimeLogs = 400

type runtimeLogEntry struct {
	ID      int64  `json:"id"`
	At      int64  `json:"at"`
	Level   string `json:"level"`
	Message string `json:"message"`
	Method  string `json:"method,omitempty"`
	Path    string `json:"path,omitempty"`
	Status  int64  `json:"status,omitempty"`
}

// RuntimeLogs stores a limited operator-facing projection of real service logs.
// The original handler still owns its console or launcher log output.
type RuntimeLogs struct {
	mu      sync.RWMutex
	entries [retainedRuntimeLogs]runtimeLogEntry
	next    int64
	secrets []string
}

func NewRuntimeLogs(secrets ...string) *RuntimeLogs {
	out := &RuntimeLogs{}
	for _, value := range secrets {
		if value != "" {
			out.secrets = append(out.secrets, value)
		}
	}
	return out
}

func (r *RuntimeLogs) Attach(logger *slog.Logger) *slog.Logger {
	if logger == nil {
		logger = slog.Default()
	}
	return slog.New(runtimeLogHandler{Handler: logger.Handler(), logs: r})
}

type runtimeLogHandler struct {
	slog.Handler
	logs *RuntimeLogs
}

func (h runtimeLogHandler) Handle(ctx context.Context, record slog.Record) error {
	entry := runtimeLogEntry{At: record.Time.UnixMilli(), Level: record.Level.String(), Message: h.logs.clean(record.Message)}
	record.Attrs(func(attr slog.Attr) bool {
		switch attr.Key {
		case "method":
			entry.Method = h.logs.clean(attr.Value.String())
		case "path":
			entry.Path = h.logs.clean(attr.Value.String())
		case "status":
			if attr.Value.Kind() == slog.KindInt64 {
				entry.Status = attr.Value.Int64()
			}
		}
		return true
	})
	h.logs.add(entry)
	return h.Handler.Handle(ctx, record)
}

func (h runtimeLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return runtimeLogHandler{Handler: h.Handler.WithAttrs(attrs), logs: h.logs}
}

func (h runtimeLogHandler) WithGroup(name string) slog.Handler {
	return runtimeLogHandler{Handler: h.Handler.WithGroup(name), logs: h.logs}
}

func (r *RuntimeLogs) clean(text string) string {
	for _, secret := range r.secrets {
		text = strings.ReplaceAll(text, secret, "[redacted]")
	}
	runes := []rune(text)
	if len(runes) > 300 {
		return string(runes[:300])
	}
	return text
}

func (r *RuntimeLogs) add(entry runtimeLogEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next++
	entry.ID = r.next
	r.entries[(r.next-1)%retainedRuntimeLogs] = entry
}

func (r *RuntimeLogs) page(limit int, before int64) ([]runtimeLogEntry, int64) {
	result := make([]runtimeLogEntry, 0, limit)
	if r == nil {
		return result, 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	end := r.next
	if before > 0 {
		end = min(end, before-1)
	}
	oldest := max(1, r.next-retainedRuntimeLogs+1)
	for id := end; id >= oldest; id-- {
		if len(result) == limit {
			return result, result[len(result)-1].ID
		}
		result = append(result, r.entries[(id-1)%retainedRuntimeLogs])
	}
	return result, 0
}

func (s *Service) runtimeLogPage(w http.ResponseWriter, r *http.Request) {
	limit, before := 50, int64(0)
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			httpserver.WriteError(w, http.StatusBadRequest, "limit 必须为 1 至 100")
			return
		}
		limit = parsed
	}
	if raw := r.URL.Query().Get("before"); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed <= 0 {
			httpserver.WriteError(w, http.StatusBadRequest, "before 必须是正整数日志编号")
			return
		}
		before = parsed
	}
	entries, next := s.runtimeLogs.page(limit, before)
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "entries": entries, "nextBefore": next})
}
