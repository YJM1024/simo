package httpserver_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"simo/internal/platform/httpserver"
)

func TestIntegrationI95ProjectionMissingFrontEndDoesNotHideServiceStatus(t *testing.T) {
	check := func(url string, client *http.Client, path string, status int, contains string) {
		t.Helper()
		resp, err := client.Get(url + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status || !strings.Contains(string(body), contains) {
			t.Fatalf("%s status=%d body=%q err=%v, want %d with %q", path, resp.StatusCode, body, err, status, contains)
		}
	}
	missing := httptest.NewServer(httpserver.NewHandler(nil, nil))
	t.Cleanup(missing.Close)
	check(missing.URL, missing.Client(), "/", 503, `"code":"unavailable"`)
	check(missing.URL, missing.Client(), "/workbench", 503, "前端资源未构建")
	check(missing.URL, missing.Client(), "/api/health", 200, `"ready":true`)
	check(missing.URL, missing.Client(), "/api/no-route", 404, `"code":"not_found"`)
	missing.Close()

	const installedIndex = "<!doctype html><title>司墨已经就绪</title>"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(installedIndex), 0600); err != nil {
		t.Fatal(err)
	}
	rebuilt := httptest.NewServer(httpserver.NewHandler(nil, os.DirFS(dir)))
	t.Cleanup(rebuilt.Close)
	check(rebuilt.URL, rebuilt.Client(), "/", 200, installedIndex)
	check(rebuilt.URL, rebuilt.Client(), "/api/health", 200, `"ready":true`)
}

func TestIntegrationI95ProjectionServiceRecoversFromHandlerFailureAndKeepsStreamingWithAccessLogs(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/source/unavailable", func(http.ResponseWriter, *http.Request) {
		panic("internal upstream details")
	})
	mux.HandleFunc("GET /api/source/idle", func(http.ResponseWriter, *http.Request) {})
	next := make(chan struct{})
	defer close(next)
	mux.HandleFunc("GET /api/source/export", func(w http.ResponseWriter, req *http.Request) {
		deadline := http.NewResponseController(w)
		if err := deadline.SetWriteDeadline(time.Now().Add(4 * time.Second)); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintln(w, "first verified batch")
		if err := deadline.Flush(); err != nil {
			t.Error(err)
			return
		}
		select {
		case <-next:
		case <-req.Context().Done():
			return
		}
		fmt.Fprintln(w, "second verified batch")
	})

	logs := make(chan map[string]any, 8)
	logger := slog.New(slog.NewJSONHandler(i95ProjectionHTTPLog{records: logs}, nil))
	server := httptest.NewServer(httpserver.NewHandlerWithOptions(mux, nil, httpserver.Options{AccessLog: true, Logger: logger}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	get := func(path string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		reply, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = reply.Body.Close() })
		return reply
	}

	failed := get("/api/source/unavailable?api_key=private-metadata")
	failure, err := io.ReadAll(failed.Body)
	if err != nil || failed.StatusCode != 500 || !strings.Contains(string(failure), `"code":"internal"`) ||
		strings.Contains(string(failure), "internal upstream details") {
		t.Fatalf("failed request did not preserve a safe HTTP error: %d %q (%v)", failed.StatusCode, failure, err)
	}
	idle := get("/api/source/idle")
	if payload, err := io.ReadAll(idle.Body); idle.StatusCode != 200 || len(payload) != 0 || err != nil {
		t.Fatalf("idle service request changed status or body after recovery: %d %q (%v)", idle.StatusCode, payload, err)
	}
	stream := get("/api/source/export?limit=2&token=private-metadata")
	reader := bufio.NewReader(stream.Body)
	if first, err := reader.ReadString('\n'); stream.StatusCode != 200 || err != nil || first != "first verified batch\n" {
		t.Fatalf("client could not observe first chunk before export completed: %d %q (%v)", stream.StatusCode, first, err)
	}
	select {
	case next <- struct{}{}:
	case <-ctx.Done():
		t.Fatal("stream did not retain its active response")
	}
	more, err := io.ReadAll(reader)
	if err != nil || string(more) != "second verified batch\n" {
		t.Fatalf("client could not finish the same export: %q (%v)", more, err)
	}

	expected := map[string]float64{"/api/source/unavailable": 500, "/api/source/idle": 200, "/api/source/export": 200}
	for len(expected) > 0 {
		select {
		case record := <-logs:
			path := record["path"].(string)
			if code, ok := expected[path]; !ok || record["status"] != code {
				t.Fatalf("unexpected access receipt: %v", record)
			}
			if strings.Contains(fmt.Sprint(record), "private-metadata") || strings.Contains(fmt.Sprint(record), "internal upstream details") ||
				(path == "/api/source/export" && record["query"] != "limit=2") {
				t.Fatalf("access receipt exposed private data or lost the pagination filter: %v", record)
			}
			delete(expected, path)
		case <-ctx.Done():
			t.Fatalf("missing expected HTTP access receipts: %v", expected)
		}
	}
}

type i95ProjectionHTTPLog struct {
	records chan<- map[string]any
}

func (log i95ProjectionHTTPLog) Write(line []byte) (int, error) {
	var entry map[string]any
	if err := json.Unmarshal(line, &entry); err != nil {
		return 0, err
	}
	log.records <- entry
	return len(line), nil
}
