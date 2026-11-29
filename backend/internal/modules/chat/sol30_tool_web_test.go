package chat

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

type sol30RoundTripFunc func(*http.Request) (*http.Response, error)

func (f sol30RoundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func sol30SetToolTransport(t *testing.T, transport sol30RoundTripFunc) {
	t.Helper()
	original := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = original })
}

func sol30ToolResult(t *testing.T, text string) map[string]any {
	t.Helper()
	var result map[string]any
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatalf("tool returned %q: %v", text, err)
	}
	return result
}

func TestUnitSol30WebFetchRefusesInvalidOrPrivateDestinations(t *testing.T) {
	var calls int
	sol30SetToolTransport(t, func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("unexpected HTTP call")
	})
	m := &Module{}
	for _, tc := range []struct{ url, code string }{
		{"", "bad_arguments"},
		{"not-a-url", "bad_arguments"},
		{"ftp://192.0.2.9/demo", "unsupported_scheme"},
		{"https://test-user@192.0.2.9/demo", "ssrf_denied"},
		{"http://localhost/demo", "ssrf_denied"},
		{"http://127.0.0.1/demo", "ssrf_denied"},
		{"http://[::1]/demo", "ssrf_denied"},
		{"http://192.168.1.10/demo", "ssrf_denied"},
	} {
		t.Run(tc.url, func(t *testing.T) {
			output := m.runTool(t.Context(), "owner", "web_fetch", map[string]any{"url": tc.url}, sandboxWorkspaceWrite)
			if !strings.Contains(output, "code="+tc.code) {
				t.Fatalf("fetch of %q returned %q, want %s", tc.url, output, tc.code)
			}
		})
	}
	if calls != 0 {
		t.Fatalf("rejected destinations made %d transport calls", calls)
	}
}

func TestUnitSol30WebFetchFormatsContentAndRechecksRedirects(t *testing.T) {
	var requested []string
	sol30SetToolTransport(t, func(r *http.Request) (*http.Response, error) {
		target := r.URL.String()
		requested = append(requested, target)
		if r.Method != "GET" || r.Header.Get("Accept") == "" {
			t.Fatalf("fetch request lost method or accepted content types: %s %v", r.Method, r.Header)
		}
		response := &http.Response{StatusCode: 200, Header: make(http.Header)}
		switch r.URL.Path {
		case "/article":
			response.Header.Set("Content-Type", "text/html")
			response.Body = io.NopCloser(strings.NewReader(`<p>Price &amp; terms</p><script>ignore()</script><style>unneeded</style><p>Reviewed</p>`))
		case "/plain":
			response.Header.Set("Content-Type", "text/plain; charset=utf-8")
			response.Body = io.NopCloser(strings.NewReader(`Report <draft> / more data`))
		case "/redirect":
			response.StatusCode = 302
			response.Header.Set("Location", "http://127.0.0.1/denied")
			response.Body = http.NoBody
		case "/network-error":
			return nil, errors.New("offline")
		default:
			t.Fatalf("unexpected target %q", target)
		}
		return response, nil
	})
	m := &Module{}
	fetch := func(path string, limit int) string {
		return m.runTool(t.Context(), "owner", "web_fetch", map[string]any{
			"url": "http://192.0.2.9" + path, "max_bytes": limit,
		}, sandboxWorkspaceWrite)
	}
	html := sol30ToolResult(t, fetch("/article", 4096))
	if html["status"] != float64(200) || html["domain"] != "192.0.2.9" || html["truncated"] != false ||
		html["text"] != "Price & terms\n Reviewed" {
		t.Fatalf("HTML preview retained script/style or lost text: %v", html)
	}
	plain := sol30ToolResult(t, fetch("/plain", 14))
	if plain["text"] != "Report <draft>" || plain["truncated"] != true || plain["bytes"] != float64(14) {
		t.Fatalf("plain text preview should preserve literal tags and truncation metadata: %v", plain)
	}
	if output := fetch("/redirect", 4096); !strings.Contains(output, "code=ssrf_denied") {
		t.Fatalf("redirect policy = %q", output)
	}
	if output := fetch("/network-error", 4096); !strings.Contains(output, "code=network_error") || !strings.Contains(output, "offline") {
		t.Fatalf("transport failure = %q", output)
	}
	expected := []string{"http://192.0.2.9/article", "http://192.0.2.9/plain",
		"http://192.0.2.9/redirect", "http://192.0.2.9/network-error"}
	if !reflect.DeepEqual(requested, expected) {
		t.Fatalf("redirect dispatched an unapproved request: %v", requested)
	}
}

func TestUnitSol30WebSearchUsesFallbackProvidersInOrder(t *testing.T) {
	const query = "报价 核查"
	for _, tc := range []struct {
		label, source, link, title string
		duckCode, bingCode         int
	}{
		{"first provider result", "duckduckgo", "https://example.test/quote", "Verified quotes", 200, 0},
		{"fall back on upstream failure", "bing", "https://example.test/details", "Price details", 503, 200},
		{"both providers unavailable", "", "", "", 503, 502},
	} {
		t.Run(tc.label, func(t *testing.T) {
			var domains []string
			sol30SetToolTransport(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.Query().Get("q") != query || r.Header.Get("Accept-Language") == "" {
					t.Fatalf("search provider got incorrect query or locale: %s, %v", r.URL, r.Header)
				}
				domains = append(domains, r.URL.Hostname())
				switch r.URL.Hostname() {
				case "html.duckduckgo.com":
					return &http.Response{StatusCode: tc.duckCode, Body: io.NopCloser(strings.NewReader(
						`<a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.test%2Fquote"><b>Verified</b> quotes</a>` +
							`<a class="result__snippet">First &amp; verified</a>` +
							`<a class="result__a" href="https://example.test/another">Second result</a>`,
					))}, nil
				case "www.bing.com":
					return &http.Response{StatusCode: tc.bingCode, Body: io.NopCloser(strings.NewReader(
						`<li class="b_algo"><h2><a href="https://example.test/details">Price details</a></h2><p>Price &amp; terms</p></li>`,
					))}, nil
				default:
					t.Fatalf("unexpected search provider: %s", r.URL.Hostname())
					return nil, errors.New("unexpected search provider")
				}
			})
			m := &Module{}
			out := m.runTool(t.Context(), "owner", "web_search", map[string]any{"query": "  " + query + " ", "count": 1}, sandboxWorkspaceWrite)
			expectedDomains := []string{"html.duckduckgo.com"}
			if tc.bingCode != 0 {
				expectedDomains = append(expectedDomains, "www.bing.com")
			}
			if !reflect.DeepEqual(domains, expectedDomains) {
				t.Fatalf("provider order = %v, want %v", domains, expectedDomains)
			}
			if tc.source == "" {
				if !strings.Contains(out, "code=network_error") || !strings.Contains(out, "HTTP 502") {
					t.Fatalf("failed provider lookup = %q", out)
				}
				return
			}
			payload := sol30ToolResult(t, out)
			results := payload["results"].([]any)
			if payload["source"] != tc.source || payload["query"] != query || len(results) != 1 {
				t.Fatalf("provider output = %v", payload)
			}
			result := sol30Object(t, results[0])
			if result["title"] != tc.title || result["url"] != tc.link ||
				!strings.Contains(result["snippet"].(string), "&") {
				t.Fatalf("result text or original link lost: %v", result)
			}
		})
	}
}
