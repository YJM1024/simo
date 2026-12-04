package chat

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"simo/internal/platform/workspace"
)

func unitP9RefreshCLICatalog(t *testing.T, mux *http.ServeMux, query string) catalogPage {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "http://localhost/api/capabilities/refresh?kind=cli&q="+query, nil)
	request.RemoteAddr = "127.0.0.1:8080"
	reply := httptest.NewRecorder()
	mux.ServeHTTP(reply, request)
	var page catalogPage
	if err := json.Unmarshal(reply.Body.Bytes(), &page); err != nil || reply.Code != http.StatusOK {
		t.Fatalf("capability refresh failed: HTTP %d (%v): %s", reply.Code, err, reply.Body.String())
	}
	return page
}

func TestUnitP9CLICatalogDropsUnavailableWhitelistAndRecoversConfiguredEntry(t *testing.T) {
	home := t.TempDir()
	manifest := filepath.Join(home, "cli.local.json")
	entry := localCLI{ID: "summary-fixture", Command: unitP9Executable(t)}
	unitP9Write(t, filepath.Join(home, "capabilities.local.json"), map[string]bool{"cli_local_summary-fixture": true})
	writeManifest := func(t *testing.T) {
		t.Helper()
		unitP9Write(t, manifest, map[string][]localCLI{"tools": {entry}})
	}
	writeManifest(t)
	m := &Module{capabilities: newCapabilityStore(home, t.TempDir())}
	mux := http.NewServeMux()
	m.registerCapabilities(mux)
	initial := unitP9RefreshCLICatalog(t, mux, entry.ID)
	if len(initial.Nodes) != 1 || initial.Nodes[0].ID != "cli_local_summary-fixture" ||
		initial.Nodes[0].Status != "enabled" || initial.Nodes[0].Version == "" || initial.Problem != "" {
		t.Fatalf("valid allowlist not available: %+v", initial)
	}
	for _, fault := range []struct {
		name    string
		replace func() error
	}{
		{"directory", func() error { return os.Mkdir(manifest, 0o700) }},
		{"oversized file", func() error { return os.WriteFile(manifest, []byte(strings.Repeat(" ", (64<<10)+1)), 0o600) }},
	} {
		t.Run(fault.name, func(t *testing.T) {
			if err := os.Remove(manifest); err != nil {
				t.Fatal(err)
			}
			if err := fault.replace(); err != nil {
				t.Fatal(err)
			}
			unavailable := unitP9RefreshCLICatalog(t, mux, entry.ID)
			if unavailable.Total != 0 || len(unavailable.Nodes) != 0 || unavailable.CatalogRevision <= initial.CatalogRevision ||
				unavailable.Problem != "CLI 白名单应为不超过 64 KiB 的本地文件" {
				t.Fatalf("invalid allowlist kept an executable entry or lost its diagnostic: %+v", unavailable)
			}
			if err := os.Remove(manifest); err != nil {
				t.Fatal(err)
			}
			writeManifest(t)
			recovered := unitP9RefreshCLICatalog(t, mux, entry.ID)
			if recovered.Total != 1 || len(recovered.Nodes) != 1 || recovered.CatalogRevision <= unavailable.CatalogRevision ||
				recovered.Nodes[0].ID != initial.Nodes[0].ID || recovered.Nodes[0].Version != initial.Nodes[0].Version ||
				recovered.Nodes[0].Status != "enabled" || recovered.Problem != "" {
				t.Fatalf("repair did not restore the original allowlist and enablement: %+v", recovered)
			}
		})
	}
}

func TestUnitP9CLICatalogMakesAnInvalidParameterVisibleAndRestoresWorkspaceBinding(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "workspace")
	policy, err := workspace.New(home, root, filepath.Join(home, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "summary.txt")
	if err := os.WriteFile(file, []byte("report"), 0o600); err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(file)
	if err != nil {
		t.Fatal(err)
	}
	const id = "cli_local_workspace-report"
	unitP9Write(t, filepath.Join(home, "capabilities.local.json"), map[string]bool{id: true})
	manifest := filepath.Join(home, "cli.local.json")
	entry := localCLI{ID: "workspace-report", Command: unitP9Executable(t), Args: []string{"{style}", "{source}"},
		Parameters: map[string]cliParameter{"source": {Type: "workspacePath"}}}
	m := &Module{capabilities: newCapabilityStore(home, root), sandbox: policy}
	mux := http.NewServeMux()
	m.registerCapabilities(mux)
	for _, invalid := range []struct {
		name, diagnostic string
		parameter        cliParameter
	}{
		{"unsupported parameter type", "CLI 参数定义无效", cliParameter{Type: "boolean"}},
		{"invalid text choice", "CLI 参数枚举包含非法值", cliParameter{Type: "text", Enum: []string{" leading-space"}}},
	} {
		t.Run(invalid.name, func(t *testing.T) {
			entry.Parameters["style"] = invalid.parameter
			unitP9Write(t, manifest, map[string][]localCLI{"tools": {entry}})
			unitP9RefreshCLICatalog(t, mux, entry.ID)
			got, err := m.catalogDetails(t.Context(), id, "", "", true)
			if err != nil || got.Available || got.Status != "unavailable" || got.Reason != invalid.diagnostic || len(got.Schema) != 0 {
				t.Fatalf("operator received an inaccurate invalid parameter status: %+v (%v)", got, err)
			}
			if _, err := m.catalogDetails(t.Context(), id, "", "main", false); err == nil {
				t.Fatal("an invalid capability remained visible to the model")
			}
		})
	}
	entry.Parameters["style"] = cliParameter{Type: "text", Enum: []string{"preview"}}
	unitP9Write(t, manifest, map[string][]localCLI{"tools": {entry}})
	unitP9RefreshCLICatalog(t, mux, entry.ID)
	ready, err := m.catalogDetails(t.Context(), id, "", "main", false)
	if err != nil || !ready.Available || !ready.Enabled || ready.Status != "enabled" || !json.Valid(ready.Schema) || ready.Reason != "" {
		t.Fatalf("repaired configuration did not publish a usable capability: %+v (%v)", ready, err)
	}
	arguments := map[string]any{"style": "preview", "source": "summary.txt"}
	if args, err := m.localCLIArguments(ready, arguments); err != nil || !slices.Equal(args, []string{"preview", canonical}) {
		t.Fatalf("repaired capability did not bind the existing file: %q (%v)", args, err)
	}
	if args, err := m.localCLIArguments(ready, map[string]any{"style": "preview", "source": "   "}); err == nil || args != nil {
		t.Fatalf("blank input resolved to a workspace path: %q (%v)", args, err)
	}
	displaced := root + "-displaced"
	if err := os.Rename(root, displaced); err != nil {
		t.Fatal(err)
	}
	if args, err := m.localCLIArguments(ready, arguments); !errors.Is(err, os.ErrNotExist) || args != nil {
		t.Fatalf("a displaced workspace still supplied an argument: %q (%v)", args, err)
	}
	if err := os.Rename(displaced, root); err != nil {
		t.Fatal(err)
	}
	if args, err := m.localCLIArguments(ready, arguments); err != nil || !slices.Equal(args, []string{"preview", canonical}) {
		t.Fatalf("returning the workspace did not restore the same file binding: %q (%v)", args, err)
	}
}
