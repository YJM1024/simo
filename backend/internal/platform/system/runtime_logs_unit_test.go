package system

import (
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"simo/internal/platform/config"
)

func TestUnitSystemRuntimeLogsRetainTheNewestEntriesAcrossPagesAndRedactSecrets(t *testing.T) {
	s := New(config.Config{}, nil, nil)
	fixture := systemFixture{service: s, mux: http.NewServeMux()}
	s.Register(fixture.mux)
	const route = "/api/system/logs"
	type logPage struct {
		Entries    []runtimeLogEntry
		NextBefore int64
	}
	page := func(query string) logPage {
		t.Helper()
		return decodeSystem[logPage](t, fixture.call(t, http.MethodGet, route+query, nil, http.StatusOK))
	}
	if got := page(""); len(got.Entries) != 0 || got.NextBefore != 0 {
		t.Fatalf("unattached logger reported records: %+v", got)
	}
	for _, bad := range []string{"?limit=101", "?limit=false", "?before=0", "?before=wrong"} {
		fixture.call(t, http.MethodGet, route+bad, nil, http.StatusBadRequest)
	}
	const secret = "event-proof-secret"
	buffer := NewRuntimeLogs(secret, "")
	logger := buffer.Attach(slog.New(slog.NewTextHandler(io.Discard, nil))).With("test", true).WithGroup("operator")
	s.SetRuntimeLogs(buffer)
	for i := 0; i < retainedRuntimeLogs+1; i++ {
		logger.Info("event", "status", "ignored as text")
	}
	logger.Warn(secret+strings.Repeat("签收", 200), "method", "GET", "path", "/"+secret, "status", 403)
	latest := page("?limit=1")
	if len(latest.Entries) != 1 || latest.Entries[0].ID != retainedRuntimeLogs+2 || latest.NextBefore != latest.Entries[0].ID {
		t.Fatalf("missing newest record or cursor: %+v", latest)
	}
	entry := latest.Entries[0]
	if entry.Level != "WARN" || entry.Method != "GET" || entry.Path != "/[redacted]" || entry.Status != 403 ||
		utf8.RuneCountInString(entry.Message) != 300 || !strings.HasPrefix(entry.Message, "[redacted]") {
		t.Fatalf("log attributes were not redacted or bounded: %+v", entry)
	}
	oldest := page("?limit=3&before=5")
	if len(oldest.Entries) != 2 || oldest.Entries[0].ID != 4 || oldest.Entries[1].ID != 3 ||
		oldest.NextBefore != 0 || oldest.Entries[0].Status != 0 {
		t.Fatalf("pagination retained old records or invented status: %+v", oldest)
	}
}
