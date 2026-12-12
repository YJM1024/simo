package chat

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os/exec"
	"slices"
	"strconv"
	"testing"
	"time"

	coreaction "simo/internal/core/action"
)

func TestUnitActionRouteInventoryTracksAllRegistrarSources(t *testing.T) {
	// Detect an added registration even when the author forgot to regenerate.
	cmd := exec.CommandContext(t.Context(), "go", "run", "action_routes_generate.go", "-check")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("registry source mismatch: %v\n%s", err, out)
	}
	for _, item := range routeAllowlist {
		if _, err := time.Parse(time.DateOnly, item.ReviewedAt); err != nil || !slices.Contains(registeredRoutePatterns, item.Route) {
			t.Fatalf("stale exemption: %+v", item)
		}
	}
}

func TestUnitActionRouteDifferencesAndOptionalModuleIsolation(t *testing.T) {
	registry := http.NewServeMux()
	handler := func(http.ResponseWriter, *http.Request) { t.Fatal("inventory probe reached a business handler") }
	registry.HandleFunc("GET /api/new/{value}", handler)
	registry.HandleFunc("POST /api/duplicate", handler)
	registry.HandleFunc("GET /api/agents", handler)
	registry.HandleFunc("GET /api/actions", handler)
	registry.HandleFunc("/api/", handler)
	live := livePatterns(registry, []string{"GET /api/new/{value}", "POST /api/duplicate", "GET /api/agents", "GET /api/actions", "GET /api/gone"})
	if len(live) != 4 || slices.Contains(live, "GET /api/gone") {
		t.Fatalf("fallback counted as registered route: %v", live)
	}
	routes, diff := compareRoutes(live, []coreaction.Definition{
		{Name: "agent.list", HTTPRoute: "GET /api/agents"}, {Name: "agent.get", HTTPRoute: "GET /api/agents"},
		{Name: "first", HTTPRoute: "POST /api/duplicate"}, {Name: "second", HTTPRoute: "POST /api/duplicate"},
		{Name: "old", HTTPRoute: "GET /api/gone"},
	}, []routeExemption{{"GET /api/actions", "discovery", "action", "2026-12-12"}, {"GET /api/removed", "legacy", "action", "2026-12-12"}})
	if !slices.Equal(diff.Missing, []string{"GET /api/new/{value}"}) || !slices.Equal(diff.Extra, []string{"GET /api/gone"}) ||
		!slices.Equal(diff.Stale, []string{"GET /api/removed"}) || len(diff.Duplicates) != 1 || routes[2].Action != "agent.list" || !slices.Equal(routes[2].Aliases, []string{"agent.get"}) {
		t.Fatalf("bad route audit: %+v / %+v", routes, diff)
	}
}

func TestUnitActionRouteEveryPublishedOperationHasOneToolAndDispatcherCase(t *testing.T) {
	source, err := parser.ParseFile(token.NewFileSet(), "actions.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	handlers := map[string]bool{}
	for _, decl := range source.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "dispatchAction" {
			continue
		}
		for _, statement := range fn.Body.List {
			dispatch, ok := statement.(*ast.SwitchStmt)
			if !ok {
				continue
			}
			id, ok := dispatch.Tag.(*ast.Ident)
			if !ok || id.Name != "name" {
				continue
			}
			for _, branch := range dispatch.Body.List {
				for _, label := range branch.(*ast.CaseClause).List {
					if key, ok := label.(*ast.BasicLit); ok {
						name, err := strconv.Unquote(key.Value)
						if err != nil {
							t.Fatal(err)
						}
						handlers[name] = true
					}
				}
			}
		}
	}
	names := map[string]bool{}
	for _, d := range coreaction.List() {
		tool := coreaction.ToolName(d.Name)
		recovered, found := coreaction.FindByTool(tool)
		if names[d.Name] || !found || recovered.Name != d.Name || !json.Valid(d.Params) {
			t.Errorf("invalid or ambiguous action: %s / %s", d.Name, tool)
		}
		names[d.Name] = true
		if d.DirectRestriction() == "" && !handlers[d.Name] {
			t.Errorf("missing dispatch case: %s", d.Name)
		}
	}
}
