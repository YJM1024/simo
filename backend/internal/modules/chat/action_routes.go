package chat

//go:generate go run action_routes_generate.go

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	coreaction "simo/internal/core/action"
	"simo/internal/platform/httpserver"
)

type routeExemption struct {
	Route      string `json:"route"`
	Reason     string `json:"reason"`
	Owner      string `json:"owner"`
	ReviewedAt string `json:"reviewedAt"`
}

type apiRoute struct {
	Method  string   `json:"method"`
	Pattern string   `json:"pattern"`
	Source  string   `json:"source"`
	Action  string   `json:"action,omitempty"`
	Aliases []string `json:"aliases,omitempty"`
}

type routeDifferences struct {
	Missing    []string `json:"missing"`
	Extra      []string `json:"extra"`
	Duplicates []string `json:"duplicates"`
	Stale      []string `json:"staleAllowlist"`
}

var routeParam = regexp.MustCompile(`\{[^{}]+\}`)

// ServeMux has no enumeration API. Check the generated source registrations
// against the actual bound mux, including optional modules, without running
// any handler. Fallback handlers and redirects do not count as API routes.
func livePatterns(mux *http.ServeMux, patterns []string) []string {
	var out []string
	for _, expected := range patterns {
		method, path, _ := strings.Cut(expected, " ")
		req := &http.Request{Method: method, URL: &url.URL{Path: routeParam.ReplaceAllString(path, "simo-probe")}}
		if _, actual := mux.Handler(req); actual == expected {
			out = append(out, actual)
		}
	}
	return out
}

// These aliases represent existing command variants, not additional owners
// of the underlying HTTP operation. New collisions must be reviewed.
var routeAliases = map[string][]string{
	"GET /api/sessions/{id}/owner":    {"session.get"},
	"PATCH /api/sessions/{id}":        {"session.move"},
	"PUT /api/sessions/{id}/owner":    {"agent.set-owner", "agent.persona"},
	"GET /api/agents":                 {"agent.get"},
	"POST /api/chat":                  {"chat.reply", "chat.correct", "chat.retract"},
	"GET /api/artifacts/{id}/content": {"file.preview"},
	"POST /api/approvals/{id}":        {"permission.deny"},
}

func compareRoutes(patterns []string, definitions []coreaction.Definition, allow []routeExemption) ([]apiRoute, routeDifferences) {
	routes := make([]apiRoute, 0, len(patterns))
	diff := routeDifferences{Missing: []string{}, Extra: []string{}, Duplicates: []string{}, Stale: []string{}}
	registered := make(map[string]bool, len(patterns))
	for _, route := range patterns {
		registered[route] = true
	}
	exempt := make(map[string]bool, len(allow))
	for _, entry := range allow {
		if !registered[entry.Route] || entry.Reason == "" || entry.Owner == "" || entry.ReviewedAt == "" || exempt[entry.Route] {
			diff.Stale = append(diff.Stale, entry.Route)
			continue
		}
		exempt[entry.Route] = true
	}
	byRoute := map[string][]string{}
	for _, def := range definitions {
		for _, pattern := range append([]string{def.HTTPRoute}, def.EquivalentRoutes()...) {
			if _, seen := byRoute[pattern]; !registered[pattern] && !seen {
				diff.Extra = append(diff.Extra, pattern)
			}
			byRoute[pattern] = append(byRoute[pattern], def.Name)
		}
	}
	for _, pattern := range patterns {
		method, path, _ := strings.Cut(pattern, " ")
		entry := apiRoute{Method: method, Pattern: path, Source: "modules"}
		for _, name := range byRoute[pattern] {
			entry.Source = "actions"
			if slices.Contains(routeAliases[pattern], name) || path == "/api/actions/{name}" {
				entry.Aliases = append(entry.Aliases, name)
			} else if entry.Action == "" {
				entry.Action = name
			} else {
				diff.Duplicates = append(diff.Duplicates, pattern+" ("+entry.Action+", "+name+")")
			}
		}
		if entry.Action == "" && !exempt[pattern] {
			diff.Missing = append(diff.Missing, pattern)
		}
		routes = append(routes, entry)
	}
	slices.Sort(diff.Extra)
	return routes, diff
}

func debugRoutes(mux *http.ServeMux) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackRequest(r) {
			httpserver.WriteError(w, http.StatusForbidden, "debug 端点仅允许本机访问")
			return
		}
		patterns := livePatterns(mux, registeredRoutePatterns)
		var active []routeExemption
		disabled := []string{}
		for _, entry := range routeAllowlist {
			// A compiled optional route is not an exemption on a mux where it
			// was never registered. Deleted registrations remain a stale error.
			if slices.Contains(registeredRoutePatterns, entry.Route) && !slices.Contains(patterns, entry.Route) {
				disabled = append(disabled, entry.Route)
				continue
			}
			active = append(active, entry)
		}
		routes, diff := compareRoutes(patterns, coreaction.List(), active)
		ok := len(diff.Missing)+len(diff.Extra)+len(diff.Duplicates)+len(diff.Stale) == 0
		httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": ok, "routes": routes, "count": len(routes), "allowlist": active, "inactiveRoutes": disabled, "coverage": diff})
	}
}
