package httpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"
)

func TestUnitSol30HTTPReadinessMapsProbeAndBoundsItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		probes := 0
		h := NewHandler(nil, nil, func(ctx context.Context) HealthReport {
			probes++
			deadline, present := ctx.Deadline()
			if !present || deadline.Sub(time.Now()) != 2*time.Second {
				t.Fatalf("readiness dependency deadline is %v, present=%v", deadline, present)
			}
			if probes == 1 {
				return HealthReport{DB: "offline", Error: "storage initializing"}
			}
			return HealthReport{Ready: true, DB: "ok", Modules: []string{"sessions"}}
		})
		for _, status := range []int{http.StatusServiceUnavailable, http.StatusOK} {
			res := httptest.NewRecorder()
			h.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/health", nil))
			var payload healthPayload
			if res.Code != status || json.Unmarshal(res.Body.Bytes(), &payload) != nil || payload.Checks == nil || payload.Time != time.Now().UnixMilli() {
				t.Fatalf("health response = %d %s", res.Code, res.Body.String())
			}
			if ready := status == http.StatusOK; payload.OK != ready || payload.Ready != ready {
				t.Errorf("readiness disagrees with status %d: %+v", status, payload)
			}
			if status == http.StatusServiceUnavailable {
				if payload.Checks.DB != "offline" || payload.Error != "storage initializing" {
					t.Errorf("unready probe lost details: %+v", payload)
				}
			} else if payload.Checks.DB != "ok" || len(payload.Checks.Modules) != 1 || payload.Checks.Modules[0] != "sessions" || payload.Error != "" {
				t.Errorf("ready probe retained stale state: %+v", payload)
			}
		}
		if probes != 2 {
			t.Fatalf("expected fresh readiness on every request, got %d probes", probes)
		}
	})
}

func TestUnitSol30HTTPBodyAndDeadlinePoliciesDistinguishUploadAndSocket(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mux := http.NewServeMux()
		var contextSeen context.Context
		check := func(want time.Duration, limited bool) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				contextSeen = r.Context()
				deadline, present := r.Context().Deadline()
				if present != (want > 0) || (present && deadline.Sub(time.Now()) != want) {
					t.Fatalf("%s deadline=%v present=%v", r.URL.Path, deadline, present)
				}
				n, err := io.Copy(io.Discard, r.Body)
				if limited {
					if !IsBodyTooLarge(fmt.Errorf("wrapped: %w", err)) || n != MaxRequestBodyBytes {
						t.Errorf("body bytes=%d error=%v, want typed size error at %d", n, err, MaxRequestBodyBytes)
					}
					WriteError(w, http.StatusRequestEntityTooLarge, "too much input")
					return
				}
				if err != nil || n != MaxRequestBodyBytes+1 {
					t.Errorf("%s wrongly inherited body cap: bytes=%d err=%v", r.URL.Path, n, err)
				}
				w.WriteHeader(http.StatusNoContent)
			}
		}
		mux.HandleFunc("POST /api/items", check(RequestTimeout, true))
		mux.HandleFunc("POST /api/uploads/workspace", check(120*time.Second, false))
		mux.HandleFunc("POST /api/ws", check(0, false))
		h := NewHandler(mux, nil)
		body := strings.Repeat("a", int(MaxRequestBodyBytes)+1)
		for _, tc := range []struct {
			path string
			code int
		}{{"/api/items", 413}, {"/api/uploads/workspace", 204}, {"/api/ws", 204}} {
			res := httptest.NewRecorder()
			h.ServeHTTP(res, httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(body)))
			if res.Code != tc.code || (tc.code == 413 && !strings.Contains(res.Body.String(), `"code":"body_too_large"`)) {
				t.Fatalf("%s returned %d %s", tc.path, res.Code, res.Body.String())
			}
			if (tc.path != "/api/ws") != errors.Is(contextSeen.Err(), context.Canceled) {
				t.Errorf("%s cancellation after serving = %v", tc.path, contextSeen.Err())
			}
		}
		if IsBodyTooLarge(io.ErrUnexpectedEOF) || IsBodyTooLarge(nil) {
			t.Fatal("ordinary input failure reported as body limit")
		}
	})
}

func TestUnitSol30HTTPAssetsAndPanicKeepTheirOwnResponseContracts(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/panic", func(http.ResponseWriter, *http.Request) { panic("synthetic-private-cause") })
	h := NewHandler(mux, fstest.MapFS{
		"index.html": {Data: []byte("<main>Home</main>")},
		"site.css":   {Data: []byte("main {color: red}")},
	})
	for _, tc := range []struct {
		method, path, content string
		status                int
	}{
		{http.MethodGet, "/site.css", "main {color: red}", 200},
		{http.MethodGet, "/api/panic", `"code":"internal"`, 500},
		{http.MethodPost, "/workspace", "404 page not found", 404},
	} {
		res := httptest.NewRecorder()
		h.ServeHTTP(res, httptest.NewRequest(tc.method, tc.path, nil))
		if res.Code != tc.status || !strings.Contains(res.Body.String(), tc.content) || strings.Contains(res.Body.String(), "synthetic-private-cause") {
			t.Errorf("%s %s returned %d %s", tc.method, tc.path, res.Code, res.Body.String())
		}
	}
	for _, tc := range []struct {
		name   string
		h      http.Handler
		status int
		text   string
	}{
		{"unbuilt application", NewHandler(nil, nil), 503, "前端资源未构建"},
		{"missing fallback HTML", NewHandler(nil, fstest.MapFS{}), 404, "404 page not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := httptest.NewRecorder()
			tc.h.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/workspace", nil))
			if res.Code != tc.status || !strings.Contains(res.Body.String(), tc.text) {
				t.Fatalf("response = %d %s", res.Code, res.Body.String())
			}
		})
	}
}

func TestUnitSol30HTTPErrorEnvelopeRetainsCodeForUploadAndRegularClients(t *testing.T) {
	for status, code := range map[int]string{
		400: "bad_request", 403: "forbidden", 404: "not_found", 409: "conflict", 413: "body_too_large",
		415: "unsupported_media_type", 503: "unavailable", 500: "internal",
	} {
		res := httptest.NewRecorder()
		WriteError(res, status, "client-visible message")
		var payload struct {
			OK    bool   `json:"ok"`
			Code  string `json:"code"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil || res.Code != status || payload.OK || payload.Code != code || payload.Error != "client-visible message" {
			t.Errorf("HTTP %d response = %d %s", status, res.Code, res.Body.String())
		}
	}
	for code, want := range map[string]string{"": "unsupported_media_type", "upload_rejected": "upload_rejected"} {
		res := httptest.NewRecorder()
		WriteStructuredError(res, http.StatusUnsupportedMediaType, code, "unsupported sample")
		var payload struct {
			OK      bool   `json:"ok"`
			Code    string `json:"code"`
			Message string `json:"message"`
			Error   struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil || res.Code != 415 || payload.OK || payload.Code != want || payload.Error.Code != want || payload.Message != "unsupported sample" || payload.Error.Message != payload.Message {
			t.Fatalf("upload code %q response = %d %s", code, res.Code, res.Body.String())
		}
	}
}

func TestUnitSol30HTTPAccessLogReportsStatusAndFiltersPrivateRequestData(t *testing.T) {
	var output bytes.Buffer
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/sessions/{id}/items", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, "conflict")
	})
	mux.HandleFunc("GET /implicit", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })
	mux.HandleFunc("GET /empty", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("GET /api/ws", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h := NewHandlerWithOptions(mux, nil, Options{AccessLog: true, Logger: slog.New(slog.NewJSONHandler(&output, nil))})
	post := httptest.NewRequest(http.MethodPost, "/api/sessions/path-session/items?status=active&mode=read%20only&limit=25&batchId=abc&before=start&traceLimit=10&token=hidden-token&sessionId=query-session", strings.NewReader("hidden-body"))
	post.Header.Set("Authorization", "Bearer hidden-key")
	post.Header.Set("X-Session-Id", " id 中文 "+strings.Repeat("z", 100))
	requests := []*http.Request{
		post,
		httptest.NewRequest(http.MethodGet, "/implicit?sessionId=query-session", nil),
		httptest.NewRequest(http.MethodGet, "/empty", nil),
		httptest.NewRequest(http.MethodGet, "/api/ws", nil),
	}
	for _, req := range requests {
		h.ServeHTTP(httptest.NewRecorder(), req)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 3 || strings.Contains(output.String(), "hidden-") || strings.Contains(output.String(), "中文") {
		t.Fatalf("access logging included sensitive input or logged the socket: %s", output.String())
	}
	for i, want := range []struct {
		status            int
		method, scope, qs string
	}{
		{409, http.MethodPost, "id____" + strings.Repeat("z", 58), "status=active&mode=read_only&limit=25&before=start&traceLimit=10&batchId=abc"},
		{200, http.MethodGet, "query-session", ""},
		{200, http.MethodGet, "-", ""},
	} {
		var row struct {
			Status  int    `json:"status"`
			Method  string `json:"method"`
			Scope   string `json:"session_id"`
			Query   string `json:"query"`
			Message string `json:"msg"`
		}
		if err := json.Unmarshal([]byte(lines[i]), &row); err != nil || row.Status != want.status || row.Method != want.method || row.Scope != want.scope || row.Query != want.qs || row.Message != "http_access" {
			t.Errorf("access record %d = %+v, want %+v", i, row, want)
		}
	}
	pathScope := httptest.NewRequest(http.MethodGet, "/api/sessions/path-session/items?sessionId=other", nil)
	if got := requestSessionID(pathScope); got != "path-session" {
		t.Fatalf("query overrode selected session path: %q", got)
	}
}

type sol30UpgradeWriter struct {
	http.ResponseWriter
	buf *bufio.ReadWriter
	err error
}

func (w sol30UpgradeWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) { return nil, w.buf, w.err }

func TestUnitSol30HTTPLoggingWriterPreservesOptionalWriterCapabilities(t *testing.T) {
	rec := httptest.NewRecorder()
	w := &accessLogWriter{ResponseWriter: rec}
	if w.Unwrap() != rec {
		t.Fatal("response controller cannot unwrap logger")
	}
	w.Flush()
	if !rec.Flushed {
		t.Fatal("stream flush did not reach underlying writer")
	}
	if _, _, err := w.Hijack(); !errors.Is(err, http.ErrNotSupported) {
		t.Errorf("non-upgradable connection returned %v", err)
	}
	cause := errors.New("stub connection decided not to upgrade")
	buffer := &bufio.ReadWriter{}
	w = &accessLogWriter{ResponseWriter: sol30UpgradeWriter{ResponseWriter: rec, buf: buffer, err: cause}}
	w.Flush()
	if _, got, err := w.Hijack(); got != buffer || !errors.Is(err, cause) {
		t.Fatalf("wrapper changed upgrade buffer/error: %p %v", got, err)
	}
}

func TestUnitSol30HTTPImmediatePeerAndWebSocketValidation(t *testing.T) {
	for address, local := range map[string]bool{"127.0.0.1:8070": true, "[::1]:8070": true, " ::1 ": true, "192.0.2.5:8070": false, "not-an-ip": false} {
		r := httptest.NewRequest(http.MethodGet, "/api/local", nil)
		r.RemoteAddr = address
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		if got := IsLoopbackRequest(r); got != local {
			t.Errorf("peer %q is local=%v, want %v", address, got, local)
		}
	}
	res := httptest.NewRecorder()
	if ws, err := AcceptWS(res, httptest.NewRequest(http.MethodGet, "/api/ws", nil)); ws != nil || err == nil || res.Code != http.StatusUpgradeRequired {
		t.Fatalf("request without upgrade headers returned connection=%v error=%v status=%d", ws, err, res.Code)
	}
	if err := (&WSConn{}).WriteJSON(t.Context(), math.Inf(1)); err == nil || !strings.Contains(err.Error(), "序列化 WS 帧失败") {
		t.Fatalf("bad JSON entered the socket write path: %v", err)
	}
}
