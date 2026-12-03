package httpserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUnitOperatorAuthenticatesOnlySameOriginAndExcludesForwardedPeers(t *testing.T) {
	const token = "fixture-operator-token"
	mux := http.NewServeMux()
	mux.HandleFunc("/api/settings/model", RequireOperator(func(w http.ResponseWriter, r *http.Request) {
		if !IsOperator(r) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("authenticated settings route lost its operator boundary")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	for _, tc := range []struct {
		label, url, method, peer, origin, user, bearer string
		configuredToken, forwarded, crossSite          bool
		status                                         int
		code                                           string
	}{
		{"remote health probe", "http://service.test/api/health", "HEAD", "192.0.2.13:3400", "", "", "", false, false, false, 204, ""},
		{"remote health write", "http://service.test/api/health", "POST", "192.0.2.13:3400", "", "", "", false, false, false, 403, "local_only"},
		{"TLS without credentials", "https://service.test/api/settings/model", "GET", "192.0.2.13:3400", "https://SERVICE.test", "", "", true, false, false, 401, "operator_auth_required"},
		{"TLS with bearer", "https://service.test/api/settings/model", "GET", "192.0.2.13:3400", "https://service.test", "", token, true, false, false, 204, ""},
		{"TLS downgrade origin", "https://service.test/api/settings/model", "GET", "192.0.2.13:3400", "http://service.test", "", token, true, false, false, 403, "origin_denied"},
		{"basic auth", "https://service.test/api/settings/model", "GET", "192.0.2.13:3400", "https://service.test", "simo", "", true, false, false, 204, ""},
		{"wrong basic username", "https://service.test/api/settings/model", "GET", "192.0.2.13:3400", "https://service.test", "someone", "", true, false, false, 401, "operator_auth_required"},
		{"IPv6 loopback", "http://[::1]:8787/api/settings/model", "GET", "[::1]:3400", "http://[::1]:8787", "", "", false, false, false, 204, ""},
		{"forwarded loopback", "http://[::1]:8787/api/settings/model", "GET", "[::1]:3400", "http://[::1]:8787", "", "", true, true, false, 401, "operator_auth_required"},
		{"origin user info", "http://127.0.0.1/api/settings/model", "GET", "127.0.0.1:3400", "http://name@127.0.0.1", "", token, true, false, false, 403, "origin_denied"},
		{"origin path", "http://127.0.0.1/api/settings/model", "GET", "127.0.0.1:3400", "http://127.0.0.1/path", "", token, true, false, false, 403, "origin_denied"},
		{"origin query", "http://127.0.0.1/api/settings/model", "GET", "127.0.0.1:3400", "http://127.0.0.1?q=1", "", token, true, false, false, 403, "origin_denied"},
		{"foreign browser context", "http://127.0.0.1/api/settings/model", "GET", "127.0.0.1:3400", "", "", token, true, false, true, 403, "origin_denied"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.url, nil)
			req.RemoteAddr = tc.peer
			req.Header.Set("Origin", tc.origin)
			if tc.forwarded {
				req.Header.Set("X-Real-IP", "192.0.2.13")
			}
			if tc.crossSite {
				req.Header.Set("Sec-Fetch-Site", "cross-site")
			}
			if tc.user != "" {
				req.SetBasicAuth(tc.user, token)
			}
			if tc.bearer != "" {
				req.Header.Set("Authorization", "Bearer "+tc.bearer)
			}
			configured := ""
			if tc.configuredToken {
				configured = token
			}
			out := httptest.NewRecorder()
			ProtectOperator(mux, configured).ServeHTTP(out, req)
			if out.Code != tc.status || !strings.Contains(out.Body.String(), tc.code) || out.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Fatalf("operator boundary status=%d body=%s", out.Code, out.Body)
			}
			if tc.status == http.StatusUnauthorized && !strings.Contains(out.Header().Get("WWW-Authenticate"), `realm="Simo"`) {
				t.Fatalf("authentication challenge missing: %v", out.Header())
			}
		})
	}
}
