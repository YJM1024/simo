package chat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

type webResolveFunc func(context.Context, string) ([]net.IPAddr, error)

func (f webResolveFunc) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	return f(ctx, host)
}

func TestUnitSol95WebFetchFailsClosedOnUnusableDNS(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		addresses  []net.IPAddr
		err        error
	}{
		{"lookup failed", "network_error", nil, errors.New("resolver offline")},
		{"private address in answer set", "ssrf_denied", []net.IPAddr{{IP: net.ParseIP("192.0.2.9")}, {IP: net.ParseIP("10.0.0.8")}}, nil},
		{"invalid address in answer set", "ssrf_denied", []net.IPAddr{{IP: nil}}, nil},
		{"non-private addresses admitted by policy", "", []net.IPAddr{{IP: net.ParseIP("192.0.2.9")}, {IP: net.ParseIP("2001:db8::9")}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const host = "annual.example.test"
			var resolved []string
			m := &Module{webResolver: webResolveFunc(func(ctx context.Context, name string) ([]net.IPAddr, error) {
				resolved = append(resolved, name)
				deadline, ok := ctx.Deadline()
				if !ok || deadline.IsZero() {
					t.Error("domain lookup lacked cancellation deadline")
				}
				return tc.addresses, tc.err
			})}
			var requests []string
			sol30SetToolTransport(t, func(req *http.Request) (*http.Response, error) {
				requests = append(requests, req.URL.String())
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/plain"}},
					Body: io.NopCloser(strings.NewReader("Quarterly summary"))}, nil
			})
			const target = "https://Annual.Example.Test/summary"
			result := m.runTool(t.Context(), "owner", "web_fetch", map[string]any{"url": target}, sandboxReadOnly)
			if !reflect.DeepEqual(resolved, []string{host}) {
				t.Fatalf("normalized resolver host = %v", resolved)
			}
			if tc.code != "" {
				if len(requests) != 0 || !strings.Contains(result, "code="+tc.code) {
					t.Fatalf("unusable resolution fetched a response: %q, requests=%v", result, requests)
				}
				return
			}
			out := sol30ToolResult(t, result)
			if !reflect.DeepEqual(requests, []string{target}) || out["text"] != "Quarterly summary" || out["truncated"] != false {
				t.Fatalf("admitted hostname lost request or text: %v, requests=%v", out, requests)
			}
		})
	}
}

type failingWebBody struct {
	closed bool
}

func (b *failingWebBody) Read([]byte) (int, error) { return 0, errors.New("upstream cut short") }
func (b *failingWebBody) Close() error {
	b.closed = true
	return nil
}

func TestUnitSol95WebFetchFollowsBoundedRedirectsAndPropagatesReadFailure(t *testing.T) {
	var paths []string
	broken := &failingWebBody{}
	sol30SetToolTransport(t, func(req *http.Request) (*http.Response, error) {
		paths = append(paths, req.URL.Path)
		response := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/plain"}}}
		switch req.URL.Path {
		case "/forward":
			response.StatusCode, response.Body = 302, http.NoBody
			response.Header.Set("Location", "/report")
		case "/report":
			response.Body = io.NopCloser(strings.NewReader("Review complete"))
		case "/bad-body":
			response.Body = broken
		default:
			response.StatusCode, response.Body = 302, http.NoBody
			response.Header.Set("Location", fmt.Sprintf("/hop-%d", len(paths)))
		}
		return response, nil
	})
	m := &Module{}
	fetch := func(path string) string {
		return m.runTool(t.Context(), "owner", "web_fetch", map[string]any{"url": "http://192.0.2.9" + path}, sandboxReadOnly)
	}
	if out := sol30ToolResult(t, fetch("/forward")); out["text"] != "Review complete" ||
		!reflect.DeepEqual(paths, []string{"/forward", "/report"}) {
		t.Fatalf("validated redirect did not retrieve report: %v, path=%v", out, paths)
	}
	if out := fetch("/bad-body"); !strings.Contains(out, "code=network_error") ||
		!strings.Contains(out, "upstream cut short") || !broken.closed {
		t.Fatalf("failed response body = %q, closed=%v", out, broken.closed)
	}
	paths = nil
	if out := fetch("/hop-0"); !strings.Contains(out, "code=network_error") ||
		!strings.Contains(out, "重定向过多") || !reflect.DeepEqual(paths, []string{"/hop-0", "/hop-1", "/hop-2", "/hop-3", "/hop-4"}) {
		t.Fatalf("redirect limit = %q, path=%v", out, paths)
	}
}

func TestUnitSol95SearchBoundsCountAndSkipsUnavailableProviders(t *testing.T) {
	m := &Module{mockMode: true}
	for _, tc := range []struct{ requested, want int }{{-2, 5}, {90, 10}} {
		out := sol30ToolResult(t, m.runTool(t.Context(), "owner", "web_search", map[string]any{
			"query": "  supplier review  ", "count": tc.requested,
		}, sandboxReadOnly))
		result := out["results"].([]any)
		if out["source"] != "mock" || out["query"] != "supplier review" || len(result) != tc.want ||
			sol30Object(t, result[tc.want-1])["title"] != fmt.Sprintf("supplier review 的搜索结果 %d", tc.want) {
			t.Fatalf("mock search count and query normalization = %v", out)
		}
	}
	if out := m.runTool(t.Context(), "owner", "web_search", map[string]any{"query": " "}, sandboxReadOnly); !strings.Contains(out, "code=bad_arguments") {
		t.Fatalf("empty search query = %q", out)
	}

	var hosts []string
	sol30SetToolTransport(t, func(req *http.Request) (*http.Response, error) {
		host := req.URL.Hostname()
		hosts = append(hosts, host)
		if host == "html.duckduckgo.com" {
			return nil, errors.New("first provider disconnected")
		}
		body := `<li class="b_algo"><p>No searchable link</p></li>` +
			`<li class="b_algo"><h2><a href="https://example.test/review">Annual review</a></h2></li>` +
			`<li class="b_algo"><h2><a href="https://example.test/later">Later</a></h2></li>`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	m.mockMode = false
	out := sol30ToolResult(t, m.runTool(t.Context(), "owner", "web_search", map[string]any{
		"query": "annual review", "count": 1,
	}, sandboxReadOnly))
	want := []any{map[string]any{"title": "Annual review", "url": "https://example.test/review", "snippet": ""}}
	if out["source"] != "bing" || !reflect.DeepEqual(out["results"], want) ||
		!reflect.DeepEqual(hosts, []string{"html.duckduckgo.com", "www.bing.com"}) {
		t.Fatalf("search fallback lost first valid result or count: %v, hosts=%v", out, hosts)
	}
}

func TestUnitSol95WebFetchOfflineModeNeverConnectsAndPreservesAudit(t *testing.T) {
	f := unitLoop(t)
	f.m.mockMode = true
	sol30SetToolTransport(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("offline fetch attempted network")
		return nil, errors.New("offline")
	})
	const target = "https://192.0.2.9/quote"
	f.sql.ExpectQuery("SELECT 1 FROM approval_grants").WithArgs("owner", "web_fetch", "host:192.0.2.9", "host:192.0.2.9", sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"ok"}).AddRow(1))
	body := sol30JSON(t, map[string]any{"url": target})
	content := sol30ToolResult(t, sol30CallTool(t, f.m, "owner", "web_fetch", body))
	if content["domain"] != "192.0.2.9" || content["url"] != target || content["status"] != float64(200) ||
		content["truncated"] != false || stringArg(content, "text") == "" {
		t.Fatalf("offline response lost transport-independent payload: %v", content)
	}
	audit := sol30ToolAudit(t, f, "web_fetch", "owner", "allow", "R2", sandboxWorkspaceWrite)
	if audit["url"] != target || audit["domain"] != "192.0.2.9" {
		t.Fatalf("missing source attribution in fetch audit: %v", audit)
	}
}

func TestUnitSol95WebSearchUsesFallbackWhenPrimaryHasOnlyAdvertising(t *testing.T) {
	var providers []string
	sol30SetToolTransport(t, func(r *http.Request) (*http.Response, error) {
		host := r.URL.Hostname()
		providers = append(providers, host)
		body := `<a class="result__a" href="https://duckduckgo.com/y.js?advertisement">Sponsored result</a>`
		if host == "www.bing.com" {
			body = `<li class="b_algo"><h2><a href="https://example.test/review">&amp; Review</a></h2></li>`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	m := &Module{}
	out := sol30ToolResult(t, m.toolWebSearch(t.Context(), map[string]any{"query": "Review"}))
	want := []any{map[string]any{"title": "& Review", "url": "https://example.test/review", "snippet": ""}}
	if !reflect.DeepEqual(providers, []string{"html.duckduckgo.com", "www.bing.com"}) ||
		out["source"] != "bing" || !reflect.DeepEqual(out["results"], want) {
		t.Fatalf("provider fallback returned advertising or lost organic results: %v, providers=%v", out, providers)
	}
}
