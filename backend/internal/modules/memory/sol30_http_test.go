package memory

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	coresession "simo/internal/core/session"
	"simo/internal/core/store"
	"simo/internal/platform/sqlite"
)

func TestUnitSol30MemoryMaintenanceRejectsRemoteAndCrossOrigin(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "off")
	mux := http.NewServeMux()
	(&Module{}).Register(mux)

	for _, tc := range []struct {
		method, path, remote, origin, fetchSite string
	}{
		{"GET", "/api/memory/maintenance", "192.0.2.4:1234", "", ""},
		{"GET", "/api/memory/recall?q=known", "192.0.2.4:1234", "", ""},
		{"GET", "/api/memory/consolidation", "[2001:db8::1]:1234", "", ""},
		{"GET", "/api/debug/memory/consolidation", "[2001:db8::1]:1234", "", ""},
		{"POST", "/api/debug/memory/consolidate", "192.0.2.4:1234", "", ""},
		{"POST", "/api/debug/recall/seed", "192.0.2.4:1234", "", ""},
		{"POST", "/api/debug/recall/rebuild", "192.0.2.4:1234", "", ""},
		{"POST", "/api/maintenance/memory/consolidate", "127.0.0.1:1234", "http://other.test", "cross-site"},
		{"POST", "/api/maintenance/memory/rebuild", "127.0.0.1:1234", "http://other.test", "cross-site"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "http://localhost:8080"+tc.path, strings.NewReader("{"))
			req.RemoteAddr = tc.remote
			// A spoofed HTTP header cannot turn a remote connection into localhost.
			req.Header.Set("X-Forwarded-For", "127.0.0.1")
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
				req.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != http.StatusForbidden {
				t.Fatalf("request from %q origin %q got HTTP %d %s", tc.remote, tc.origin, w.Code, w.Body.String())
			}
		})
	}
	t.Run("same-origin IPv6 loopback reaches the feature switch", func(t *testing.T) {
		req := httptest.NewRequest("POST", "http://localhost:8080/api/maintenance/memory/consolidate", strings.NewReader(`{"sessionId":"project"}`))
		req.RemoteAddr = "[::1]:1234"
		req.Header.Set("Origin", "http://localhost:8080")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "记忆巩固已关闭") {
			t.Fatalf("disabled consolidation got HTTP %d %s", w.Code, w.Body.String())
		}
	})
}

func TestUnitSol30PublicConsolidationResolvesOwnerAndRedactsLookupFailure(t *testing.T) {
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "on")
	m := &Module{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	var sessions []string
	m.SetSessionLookup(func(_ context.Context, id string) (coresession.Session, error) {
		sessions = append(sessions, id)
		return coresession.Session{}, errors.New("backend connection details")
	})
	mux := http.NewServeMux()
	m.Register(mux)
	r := httptest.NewRequest("POST", "http://localhost/api/maintenance/memory/consolidate",
		strings.NewReader(`{"sessionId":"  ","agentId":"agent:override","trigger":"schedule","force":true}`))
	r.RemoteAddr = "127.0.0.1"
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusInternalServerError || !reflect.DeepEqual(sessions, []string{"main"}) {
		t.Fatalf("public consolidation used sessions %v, produced HTTP %d %s", sessions, w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "backend connection details") || !strings.Contains(w.Body.String(), "巩固记忆失败") {
		t.Fatalf("public error %#v", w.Body.String())
	}
}

func TestUnitSol30DebugWritesSurfaceUnavailableTransaction(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "off")
	m := &Module{
		store: store.New(new(sqlite.DB)),
		log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	m.SetSessionLookup(func(_ context.Context, id string) (coresession.Session, error) {
		t.Fatalf("explicit debug owner unexpectedly looked up session %q", id)
		return coresession.Session{}, nil
	})
	for _, tc := range []struct{ path, input, message string }{
		{"/api/debug/recall/seed", `{"memory_items":[{"id":"sample","content":"内容"}]}`, "数据库未打开"},
		{"/api/debug/recall/rebuild", "{}", "重建记忆索引失败"},
		{"/api/debug/memory/consolidate", `{"agentId":"agent:debug","maxMessages":204}`, "巩固记忆失败"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w, body := memoryRequest(t, m, "POST", tc.path, tc.input)
			if w.Code != http.StatusInternalServerError || body["ok"] != false || !strings.Contains(w.Body.String(), tc.message) {
				t.Fatalf("write with unavailable transaction returned HTTP %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestUnitSol30GraphRequestRejectsInvalidRootAndBounds(t *testing.T) {
	m := &Module{}
	for _, suffix := range []string{
		"?entityId=++",
		"?entityId=known&depth=0&limitNodes=4",
		"?entityId=known&depth=3",
		"?entityId=known&limitNodes=0",
		"?entityId=known&depth=2&limitNodes=101",
	} {
		t.Run(suffix, func(t *testing.T) {
			w, body := memoryRequest(t, m, "GET", "/api/memory/graph"+suffix, "")
			empty := []any{}
			if w.Code != http.StatusOK || body["ok"] != true || !reflect.DeepEqual(body["nodes"], empty) || !reflect.DeepEqual(body["edges"], empty) {
				t.Fatalf("out-of-range graph returned HTTP %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestUnitSol30MemoryQueryWithInvalidScopeReturnsEmptyFeed(t *testing.T) {
	params := url.Values{"q": {"water"}, "scope": {"outside, wrong"}, "limit": {"six"}}
	w, _ := memoryRequest(t, &Module{}, "GET", "/api/memory/items?"+params.Encode(), "")
	var got struct {
		OK    bool  `json:"ok"`
		Total int   `json:"total"`
		Items []any `json:"items"`
	}
	err := json.Unmarshal(w.Body.Bytes(), &got)
	if err != nil || w.Code != http.StatusOK || !got.OK || got.Total != 0 || got.Items == nil || len(got.Items) != 0 {
		t.Fatalf("out-of-scope memory query returned HTTP %d %s (%v)", w.Code, w.Body.String(), err)
	}
}

func TestUnitSol30ConsolidationRejectsOversizedJSONBeforeLookup(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	payload := `{"sessionId":"` + strings.Repeat("甲", (1<<20)/3+1) + `"}`
	w, body := memoryRequest(t, &Module{}, "POST", "/api/debug/memory/consolidate", payload)
	detail, ok := body["error"].(map[string]any)
	if w.Code != http.StatusBadRequest || body["ok"] != false || !ok || detail["code"] != "invalid_argument" {
		t.Fatalf("oversized consolidation returned HTTP %d %s", w.Code, w.Body.String())
	}
}
