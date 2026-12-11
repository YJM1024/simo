package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ApprovedPublicReportsKeepNetworkFailuresSeparatedFromSearchResults(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Review the public filing")
	m.taskSvc = nil
	const reportHost = "filings.example.test"
	const query = "quarterly public filing"
	const report = "Results for the public filing.\nQuarterly total: 17.\n"
	var dnsUnavailable, redirects, moved atomic.Bool
	var resolutions atomic.Int64
	dnsUnavailable.Store(true)
	redirects.Store(true)
	var seenMu sync.Mutex
	var received []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenMu.Lock()
		received = append(received, r.Host+r.URL.Path)
		seenMu.Unlock()
		switch r.Host {
		case reportHost:
			if moved.Load() {
				http.Redirect(w, r, "https://updated-filings.example.test/publication", http.StatusFound)
				return
			}
			if redirects.Load() {
				n, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/filing-"))
				if err != nil {
					http.Error(w, "unknown filing", http.StatusNotFound)
					return
				}
				http.Redirect(w, r, fmt.Sprintf("/filing-%d", n+1), http.StatusFound)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte(report))
		case "html.duckduckgo.com":
			if r.URL.Path != "/html/" || r.URL.Query().Get("q") != query {
				http.Error(w, "invalid test catalogue request", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprint(w, `<a class="result__a" href="https://duckduckgo.com/y.js?fixture=example">Sponsored shortcut</a>`)
			for i := 1; i <= 7; i++ {
				_, _ = fmt.Fprintf(w, `<a class="result__a" href="https://filings.example.test/result-%d">Filing %d</a>`+
					`<div class="result__snippet">Public filing %d.</div>`, i, i, i)
			}
		default:
			http.Error(w, "unmapped fixture request", http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	m.webResolver = webResolveFunc(func(_ context.Context, host string) ([]net.IPAddr, error) {
		resolutions.Add(1)
		if host != reportHost || dnsUnavailable.Load() {
			return nil, errors.New("fixture address unavailable")
		}
		return []net.IPAddr{{IP: net.ParseIP("192.0.2.70")}}, nil
	})
	// Route approved fixture hosts to an actual loopback HTTP service. Unknown
	// origins fail in the test transport without going to DNS or the network.
	sol30SetToolTransport(t, func(req *http.Request) (*http.Response, error) {
		name := req.URL.Hostname()
		if name != reportHost && name != "html.duckduckgo.com" {
			return nil, fmt.Errorf("unmapped fixture origin %s", name)
		}
		local := req.Clone(req.Context())
		local.URL.Scheme, local.URL.Host = "http", server.Listener.Addr().String()
		local.Host = name
		return server.Client().Transport.RoundTrip(local)
	})
	count := func() int {
		seenMu.Lock()
		defer seenMu.Unlock()
		return len(received)
	}
	fetch := []llm.ToolCall{i95ToolScriptCall(t, "download-filing", "web_fetch", map[string]any{"url": "https://" + reportHost + "/filing-0"})}
	search := []llm.ToolCall{i95ToolScriptCall(t, "catalogue", "web_search", map[string]any{"query": " " + query + " ", "count": 0})}
	blank := []llm.ToolCall{i95ToolScriptCall(t, "blank-catalogue", "web_search", map[string]any{"query": " "})}
	const private = "fixture-not-for-audit"
	invalidURLs := []struct{ url, explanation string }{
		{" ", "url 不能为空"}, {"/latest-report", "url 非法"}, {"ftp://" + reportHost + "/latest-report", "只允许 http/https"},
		{"https://viewer:" + private + "@" + reportHost + "/access-token/" + private + "?api_key=" + private, "url 不允许携带认证信息"},
	}
	rounds := [][]llm.ToolCall{fetch, fetch, fetch, fetch, search, blank}
	for _, invalid := range invalidURLs {
		args := map[string]any{"url": invalid.url}
		if strings.Contains(invalid.url, private) {
			args["credential"] = private
		}
		rounds = append(rounds, []llm.ToolCall{i95ToolScriptCall(t, "invalid-filing-url", "web_fetch", args)})
	}
	model := i95ToolTurnScripts(rounds...)
	m.provider = model
	t.Cleanup(m.wg.Wait)
	approve := func(text, call, tool string) string {
		t.Helper()
		before := count()
		asked := i95ReadModelToolTurn(t, m, mux, model, owner, text)[call]
		if !strings.Contains(asked, "PENDING_APPROVAL") || count() != before {
			t.Fatalf("tool %s was not held before approval: %q, requests=%d", tool, asked, count())
		}
		var id string
		if err := m.store.QueryRow(t.Context(), "SELECT id FROM approvals WHERE session_id=? AND tool=? AND status='pending'", owner, tool).Scan(&id); err != nil || !strings.Contains(asked, id) {
			t.Fatalf("no durable approval for tool %s: %q (%v)", tool, asked, err)
		}
		address := "/api/approvals/" + id + "?sessionId=" + owner
		response := fiveHTTP(t, mux, "POST", address, map[string]any{"decision": "allow_once"}, 200)
		result := stringArg(response, "result")
		if response["status"] != "approved" || result == "" {
			t.Fatal(response)
		}
		after := count()
		fiveHTTP(t, mux, "POST", address, map[string]any{"decision": "allow_once"}, 409)
		if count() != after {
			t.Fatal("approval replay performed a second network request")
		}
		return result
	}
	if failure := approve("Retrieve the published filing", "download-filing", "web_fetch"); !strings.Contains(failure, "域名解析失败") || count() != 0 {
		t.Fatalf("unresolved origin reached HTTP or returned the wrong error: %q", failure)
	}
	dnsUnavailable.Store(false)
	moved.Store(true)
	if failure := approve("Follow the filing after its catalogue address changes", "download-filing", "web_fetch"); !strings.Contains(failure, "域名解析失败") || count() != 1 {
		t.Fatalf("the moved public filing returned %q after %d requests", failure, count())
	}
	moved.Store(false)
	if failure := approve("Try the filing host after its address returns", "download-filing", "web_fetch"); !strings.Contains(failure, "重定向过多") || count() != 6 {
		t.Fatalf("redirect exhaustion returned %q after %d requests", failure, count())
	}
	redirects.Store(false)
	retrieved := sol30ToolResult(t, approve("Try the corrected report location", "download-filing", "web_fetch"))
	if retrieved["text"] != report || retrieved["status"] != float64(200) || retrieved["domain"] != reportHost || count() != 7 {
		t.Fatal(retrieved)
	}
	listed := sol30ToolResult(t, approve("Search the public filing catalogue", "catalogue", "web_search"))
	rows := i95ChatItems(t, listed["results"], 5)
	for i, raw := range rows {
		item := sol30Object(t, raw)
		if item["title"] != fmt.Sprintf("Filing %d", i+1) || item["url"] != fmt.Sprintf("https://%s/result-%d", reportHost, i+1) {
			t.Fatal(item)
		}
	}
	if listed["source"] != "duckduckgo" || listed["query"] != query || count() != 8 {
		t.Fatal(listed)
	}
	if failure := approve("Check an unfinished catalogue request", "blank-catalogue", "web_search"); !strings.Contains(failure, "code=bad_arguments") || count() != 8 {
		t.Fatalf("blank search retrieved external results: %q", failure)
	}
	beforeInvalid := resolutions.Load()
	for i, invalid := range invalidURLs {
		message := fmt.Sprintf("Check the incomplete filing reference %d", i+1)
		if failure := approve(message, "invalid-filing-url", "web_fetch"); !strings.Contains(failure, invalid.explanation) || count() != 8 || resolutions.Load() != beforeInvalid {
			t.Fatalf("invalid filing address %q read a network source or returned %q", invalid.url, failure)
		}
	}
	var loggedArgs string
	if err := m.store.QueryRow(t.Context(), `SELECT json_extract(payload, '$.args') FROM events WHERE type=?
		AND json_extract(payload,'$.sessionId')=? AND json_extract(payload,'$.decision')='ask'
		AND json_extract(payload,'$.tool')='web_fetch' ORDER BY id DESC LIMIT 1`, eventlog.TypeToolCall, owner).Scan(&loggedArgs); err != nil {
		t.Fatal(err)
	}
	var logged map[string]string
	if err := json.Unmarshal([]byte(loggedArgs), &logged); err != nil || logged["url"] != "https://"+reportHost ||
		logged["credential"] != "[redacted]" || strings.Contains(loggedArgs, private) {
		t.Fatalf("user's private URL or credential reached the durable audit: %q (%v)", loggedArgs, err)
	}
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM approvals WHERE session_id=? AND status='approved' AND dispatch_state='done'`, len(rounds), owner)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM messages WHERE session_id=? AND approval_id<>'' AND category='progress'`, len(rounds), owner)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?
		AND json_extract(payload,'$.decision')='ask' AND json_extract(payload,'$.tool') IN ('web_fetch','web_search')`, len(rounds), eventlog.TypeToolCall, owner)
}
