package httpserver_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/platform/httpserver"
)

func TestIntegrationNativeStaticDistributionServesAssetsAndReportsMissingIndex(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "assets"), 0755); err != nil {
		t.Fatal(err)
	}
	const markup = `<!doctype html><title>订单工作台</title><link rel="stylesheet" href="/assets/workspace.css">`
	const css = `main { color: #16374a; }`
	index := filepath.Join(dir, "index.html")
	if err := os.WriteFile(index, []byte(markup), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "workspace.css"), []byte(css), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(httpserver.NewHandler(nil, os.DirFS(dir)))
	t.Cleanup(server.Close)
	read := func(method, path string, wantCode int, wantType, wantContent string) {
		t.Helper()
		request, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		reply, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer reply.Body.Close()
		data, err := io.ReadAll(reply.Body)
		if err != nil || reply.StatusCode != wantCode || !strings.HasPrefix(reply.Header.Get("Content-Type"), wantType) ||
			!strings.Contains(string(data), wantContent) || (method == "HEAD" && len(data) != 0) {
			t.Fatalf("%s %s returned %d / %q / %s; %v", method, path, reply.StatusCode, reply.Header.Get("Content-Type"), data, err)
		}
	}
	read("GET", "/assets/workspace.css", 200, "text/css", css)
	read("HEAD", "/assets/workspace.css", 200, "text/css", "")
	read("GET", "/sessions/main/ledger", 200, "text/html", markup)
	read("POST", "/sessions/main/ledger", 404, "text/plain", "404 page not found")
	read("GET", "/api/unregistered", 404, "application/json", `"code":"not_found"`)
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	read("GET", "/sessions/main/ledger", 404, "text/plain", "404 page not found")
	read("GET", "/assets/workspace.css", 200, "text/css", css)
}
