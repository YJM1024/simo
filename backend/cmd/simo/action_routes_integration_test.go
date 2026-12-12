package main

import "testing"

func TestIntegrationActionRoutesReflectBoundModulesAndMappedHTTPAliases(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "")
	site := i95OpenSite(t, i95IsolatedConfig(t, "-debug"))
	type endpoint struct{ Method, Pattern, Source, Action string }
	type diff struct{ Missing, Extra, Duplicates, StaleAllowlist []string }
	result := i95Decode[struct {
		OK       bool
		Count    int
		Routes   []endpoint
		Coverage diff
	}](t, i95HTTP(t, site, "GET", "/api/debug/routes", nil, 200))
	seen := map[string]endpoint{}
	for _, r := range result.Routes {
		key := r.Method + " " + r.Pattern
		if _, exists := seen[key]; exists || r.Source == "" {
			t.Fatalf("invalid registered route: %+v", r)
		}
		seen[key] = r
	}
	for route, action := range map[string]string{
		"GET /api/teams/{id}":                "team.get",
		"GET /api/teams/{id}/members":        "team.get",
		"GET /api/team":                      "team.board",
		"GET /api/sessions/{id}/tasks/graph": "task.graph",
		"POST /api/sessions/{id}/tasks":      "task.create",
		"GET /api/sessions/{id}/tasks":       "session.tasks",
		"GET /api/workflows/{id}/members":    "workflow.members",
		"GET /api/deliverables":              "file.deliverables",
		"GET /api/sessions":                  "session.list",
		"GET /api/metrics":                   "system.metrics",
		"GET /api/metrics/dashboard":         "system.metrics",
		"GET /api/views":                     "ui.list_views",
		"GET /api/views/{id}":                "ui.get_view",
		"GET /api/views/{id}/versions":       "ui.view.versions",
		"GET /api/views/{id}/versions/{v}":   "ui.view.version",
	} {
		if r := seen[route]; r.Source != "actions" || r.Action != action {
			t.Fatalf("%s mapped to %+v, expected %s", route, r, action)
		}
	}
	for _, route := range []string{"POST /api/actions/{name}/refusal", "GET /api/debug/routes", "GET /api/ui/state", "GET /api/memory/maintenance", "GET /api/system/backups"} {
		if r := seen[route]; r.Source != "modules" || r.Action != "" {
			t.Fatalf("special route %s: %+v", route, r)
		}
	}
	c := result.Coverage
	t.Logf("%d actual handlers, %+v", result.Count, c)
	if result.Count != len(seen) || len(c.Extra)+len(c.Duplicates)+len(c.StaleAllowlist) > 0 || !result.OK || len(c.Missing) != 0 {
		t.Fatalf("inconsistent registration inventory: %+v", c)
	}
}

func TestIntegrationActionRouteInventoryDistinguishesOptionalMemoryDiagnostics(t *testing.T) {
	for _, debug := range []string{"", "1"} {
		t.Run("SIMO_DEBUG="+debug, func(t *testing.T) {
			t.Setenv("SIMO_DEBUG", debug)
			f := i95OpenSite(t, i95IsolatedConfig(t, "-debug"))
			got := i95Decode[struct {
				OK             bool
				Routes         []struct{ Method, Pattern string }
				InactiveRoutes []string
				Allowlist      []struct{ Route, Reason string }
			}](t, i95HTTP(t, f, "GET", "/api/debug/routes", nil, 200))
			const pattern = "/api/debug/recall"
			found, exempt, inactive := false, false, false
			for _, r := range got.Routes {
				if r.Method == "GET" && r.Pattern == pattern {
					found = true
				}
			}
			for _, r := range got.Allowlist {
				if r.Route == "GET "+pattern && r.Reason != "" {
					exempt = true
				}
			}
			for _, r := range got.InactiveRoutes {
				if r == "GET "+pattern {
					inactive = true
				}
			}
			if !got.OK || found != (debug == "1") || found != exempt || inactive == found {
				t.Fatalf("optional diagnostics miscounted: %v / %v / %v", found, exempt, inactive)
			}
		})
	}
}
