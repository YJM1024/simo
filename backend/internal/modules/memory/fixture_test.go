package memory

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/core/store"
	"simo/internal/platform/sqlite"
)

func newTestMemory(t *testing.T) *Module { t.Helper(); m, _ := newTestMemoryWithDB(t); return m }
func newTestMemoryWithDB(t *testing.T) (*Module, *sqlite.DB) {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "simo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := db.Migrate(context.Background(), "memory", migrations()); err != nil {
		t.Fatal(err)
	}
	return testModuleOn(t, db), db
}

func testModuleOn(t *testing.T, db *sqlite.DB) *Module {
	t.Helper()
	if err := db.Migrate(context.Background(), "events", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	st := store.New(db)
	ev := eventlog.New(st)
	t.Cleanup(ev.Close)
	return New(st, ev, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func memoryRequest(t *testing.T, m *Module, method, url, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	mux := http.NewServeMux()
	m.Register(mux)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:12345"
	mux.ServeHTTP(w, req)
	var obj map[string]any
	if strings.Contains(w.Header().Get("Content-Type"), "application/json") {
		if err := json.Unmarshal(w.Body.Bytes(), &obj); err != nil {
			t.Fatal(err)
		}
	}
	return w, obj
}
