package sessions

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	coreagent "simo/internal/core/agent"
)

func sol30SessionModule(opts Options) *Module {
	return New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), opts)
}

type sol30SessionError struct {
	OK       bool     `json:"ok"`
	Code     string   `json:"code"`
	Error    string   `json:"error"`
	Blockers []string `json:"blockers"`
}

func sol30Decode[T any](t *testing.T, res *httptest.ResponseRecorder, status int) T {
	t.Helper()
	if res.Code != status {
		t.Fatalf("HTTP %d, want %d: %s", res.Code, status, res.Body.String())
	}
	if got := res.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("Content-Type=%q, want JSON", got)
	}
	var payload T
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatalf("invalid JSON body: %v: %s", err, res.Body.String())
	}
	return payload
}

func TestUnitSol30SessionHTTPRejectsInvalidInputBeforeStorage(t *testing.T) {
	mux := http.NewServeMux()
	sol30SessionModule(Options{Debug: true}).Register(mux)
	oversize := `{"title":"` + strings.Repeat("x", (16<<10)+1) + `"}`
	for _, tc := range []struct {
		name, method, path, body string
		status                   int
		code, message            string
	}{
		{"pinned filter", "GET", "/api/sessions?pinned=recent", "", 400, "bad_request", "pinned 需为 true/false"},
		{"malformed create", "POST", "/api/sessions", `{`, 400, "bad_request", "请求体不是合法 JSON"},
		{"over-limit create", "POST", "/api/sessions", oversize, 413, "body_too_large", "请求体过大"},
		{"malformed rename", "PATCH", "/api/sessions/child", `{"title":[]}`, 400, "bad_request", "请求体不是合法 JSON"},
		{"over-limit rename", "PATCH", "/api/sessions/child", oversize, 413, "body_too_large", "请求体过大"},
		{"blank title", "PATCH", "/api/sessions/child", `{"title":"  "}`, 400, "bad_request", "标题不能为空"},
		{"rename cannot move a session", "PATCH", "/api/sessions/child", `{"title":"合法标题","parentId":"child"}`, 400, "session_parent_immutable", "会话父级不可修改"},
		{"rename cannot detach a session", "PATCH", "/api/sessions/child", `{"title":"合法标题","parentId":null}`, 400, "session_parent_immutable", "会话父级不可修改"},
		{"malformed owner", "PUT", "/api/sessions/child/owner", `{"agentId":13}`, 400, "bad_request", "请求体不是合法 JSON"},
		{"unknown owner", "PUT", "/api/sessions/child/owner", `{"agentId":"unregistered"}`, 400, "bad_request", ""},
		{"blank projection scope", "GET", "/api/sessions/%20/spec-projection", "", 400, "bad_request", "sessionId 不能为空"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := httptest.NewRecorder()
			mux.ServeHTTP(res, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
			body := sol30Decode[sol30SessionError](t, res, tc.status)
			if body.OK || body.Code != tc.code || body.Error == "" || (tc.message != "" && body.Error != tc.message) {
				t.Fatalf("response %+v, want code %q and message %q", body, tc.code, tc.message)
			}
		})
	}
}

func TestUnitSol30SessionHTTPDeleteRequiresHumanConfirmation(t *testing.T) {
	mux := http.NewServeMux()
	sol30SessionModule(Options{}).Register(mux)
	for _, id := range []string{"main", "sub-session"} {
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, httptest.NewRequest("DELETE", "/api/sessions/"+id, nil))
		body := sol30Decode[struct {
			OK    bool `json:"ok"`
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}](t, res, 403)
		if body.OK || body.Error.Code != "R4_CONFIRM_REQUIRED" || body.Error.Message != "删除会话需人工确认" {
			t.Errorf("session %s deletion response = %+v", id, body)
		}
	}
}

func TestUnitSol30SessionDebugCommandsRequireLoopbackAndValidInput(t *testing.T) {
	unavailable := http.NewServeMux()
	sol30SessionModule(Options{}).Register(unavailable)
	debug := http.NewServeMux()
	sol30SessionModule(Options{Debug: true}).Register(debug)
	for _, route := range []struct{ method, path string }{
		{"GET", "/api/debug/spec"}, {"GET", "/api/debug/specs"},
		{"POST", "/api/debug/spec/transition"}, {"POST", "/api/debug/spec/reopen"},
		{"POST", "/api/debug/spec/executor"},
	} {
		t.Run(route.path, func(t *testing.T) {
			req := httptest.NewRequest(route.method, route.path, strings.NewReader("{"))
			req.RemoteAddr = "192.0.2.55:443"
			req.Header.Set("X-Forwarded-For", "127.0.0.1")
			res := httptest.NewRecorder()
			unavailable.ServeHTTP(res, req)
			if res.Code != http.StatusNotFound {
				t.Fatalf("debug path registered by default: %d", res.Code)
			}
			res = httptest.NewRecorder()
			debug.ServeHTTP(res, req)
			if got := sol30Decode[sol30SessionError](t, res, 403); got.OK || got.Error != "debug 端点仅允许本机访问" {
				t.Fatalf("remote response = %+v", got)
			}
			if route.method == "POST" {
				req.RemoteAddr = "[::1]:9317"
				res = httptest.NewRecorder()
				debug.ServeHTTP(res, req)
				if got := sol30Decode[sol30SessionError](t, res, 400); got.OK || got.Error != "请求体不是合法 JSON" {
					t.Fatalf("local malformed response = %+v", got)
				}
			}
		})
	}
	res := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/debug/spec/executor", strings.NewReader(`{"sessionId":"main","agentId":"unknown"}`))
	req.RemoteAddr = "127.0.0.1"
	debug.ServeHTTP(res, req)
	if got := sol30Decode[sol30SessionError](t, res, 400); got.OK || !strings.Contains(got.Error, "未知执行者 unknown") {
		t.Fatalf("invalid executor response = %+v", got)
	}
}

func TestUnitSol30SessionErrorsKeepArchiveAndAccessCodesStable(t *testing.T) {
	m := sol30SessionModule(Options{})
	for _, tc := range []struct {
		err      error
		status   int
		code     string
		message  string
		blockers []string
	}{
		{fmt.Errorf("wrapped: %w", ErrNotFound), 404, "not_found", "会话不存在", nil},
		{ErrArchived, 409, "conflict", "会话已归档（只读）", nil},
		{&ArchiveBlockersError{Blockers: []string{"task:t1 is running"}}, 409, "conflict", "归档被拒绝", nil},
		{ErrSessionProtected, 409, "main_session_protected", "主会话不可归档", []string{"主会话不可归档"}},
		{errors.New("private storage diagnostic"), 500, "internal", "会话操作失败", nil},
	} {
		t.Run(tc.message, func(t *testing.T) {
			res := httptest.NewRecorder()
			m.writeSessionError(res, tc.err)
			body := sol30Decode[sol30SessionError](t, res, tc.status)
			if body.OK || body.Code != tc.code || body.Error != tc.message || !slices.Equal(body.Blockers, tc.blockers) {
				t.Fatalf("error response = %+v, want %#v", body, tc)
			}
		})
	}
}

func TestUnitSol30SessionOwnerProjectionDefaultsAndRecognizesDirectoryEntries(t *testing.T) {
	m := sol30SessionModule(Options{})
	for _, tc := range []struct{ owner, id, name string }{
		{"", coreagent.DefaultID, "司墨"},
		{"reviewer", "reviewer", "审校"},
		{"agent:custom", "agent:custom", ""},
	} {
		t.Run(tc.id, func(t *testing.T) {
			res := httptest.NewRecorder()
			m.writeOwner(res, Session{ID: "scope", OwnerAgentID: tc.owner})
			body := sol30Decode[struct {
				OK           bool            `json:"ok"`
				SessionID    string          `json:"sessionId"`
				OwnerAgentID string          `json:"ownerAgentId"`
				Agent        *coreagent.Info `json:"agent"`
			}](t, res, 200)
			if !body.OK || body.SessionID != "scope" || body.OwnerAgentID != tc.id {
				t.Fatalf("owner scope = %+v", body)
			}
			if tc.name == "" {
				if body.Agent != nil {
					t.Fatalf("invented directory data for unknown owner: %+v", body.Agent)
				}
			} else if body.Agent == nil || body.Agent.ID != tc.id || body.Agent.Name != tc.name {
				t.Fatalf("owner directory metadata = %+v, want %q", body.Agent, tc.name)
			}
		})
	}
}
