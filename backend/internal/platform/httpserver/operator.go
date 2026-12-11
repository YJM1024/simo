package httpserver

import (
	"context"
	"crypto/subtle"
	"net"
	"net/http"
	"net/url"
	"strings"
)

type authenticatedOperator struct{}

// ProtectOperator applies single-operator authentication to the production
// listener. A non-loopback peer needs the configured token. Health stays usable
// by local process supervisors and container probes.
func ProtectOperator(next http.Handler, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		if !sameOriginRequest(r) {
			WriteErrorCode(w, http.StatusForbidden, "origin_denied", "仅允许同源访问")
			return
		}
		if localOperator(r) || r.URL.Path == "/api/health" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			next.ServeHTTP(w, r)
			return
		}
		if token == "" {
			WriteErrorCode(w, http.StatusForbidden, "local_only", "仅允许本机访问")
			return
		}
		supplied := ""
		if value, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); found {
			supplied = value
		}
		if user, password, ok := r.BasicAuth(); ok && user == "simo" {
			supplied = password
		}
		if subtle.ConstantTimeCompare([]byte(supplied), []byte(token)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="Simo", charset="UTF-8"`)
			WriteErrorCode(w, http.StatusUnauthorized, "operator_auth_required", "需要本机操作员凭据")
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), authenticatedOperator{}, true))
		next.ServeHTTP(w, r)
	})
}

// RequireOperator protects maintenance routes even when called without the
// production listener wrapper.
func RequireOperator(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !sameOriginRequest(r) || !IsOperator(r) {
			WriteErrorCode(w, http.StatusForbidden, "local_only", "仅允许本机操作员访问")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next(w, r)
	}
}

func IsOperator(r *http.Request) bool {
	return r.Context().Value(authenticatedOperator{}) == true || localOperator(r)
}

func localOperator(r *http.Request) bool {
	if !IsLoopbackRequest(r) || r.Header.Get("Forwarded") != "" ||
		r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != "" ||
		r.Header.Get("X-Forwarded-Host") != "" {
		return false
	}
	host := r.Host
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		host = parsed
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
}

func sameOriginRequest(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	address, err := url.Parse(origin)
	if err != nil || address.User != nil || address.Path != "" || address.RawQuery != "" || address.Fragment != "" {
		return false
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return address.Scheme == scheme && strings.EqualFold(address.Host, r.Host)
}
