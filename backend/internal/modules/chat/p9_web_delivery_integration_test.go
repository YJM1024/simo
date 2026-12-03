package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"simo/internal/platform/llm"
)

func TestIntegrationP9WebApprovalBoundsResponseBytesAndUsesAnIndependentSearchFallback(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	site.chat.mockMode = false
	site.chat.webResolver = webResolveFunc(func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	})
	const visible = "public reference"
	const protected = "omitted after the cutoff"
	const prefix = "<p>" + visible + "</p><script>do not output</script>"
	htmlPage := prefix + strings.Repeat(" ", 180) + "<p>" + protected + "</p>"
	var targets []string
	sol30SetToolTransport(t, func(request *http.Request) (*http.Response, error) {
		targets = append(targets, request.URL.Hostname()+request.URL.Path)
		if request.URL.User != nil || request.Header.Get("Authorization") != "" {
			return nil, fmt.Errorf("transport received credentials on a public request")
		}
		response := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html; charset=utf-8"}}}
		switch request.URL.Hostname() + request.URL.Path {
		case "public.fixture.test/bounded":
			response.Body = io.NopCloser(strings.NewReader(htmlPage))
		case "public.fixture.test/interrupted":
			response.Body = io.NopCloser(io.MultiReader(strings.NewReader("uncommitted fragment"), p9BrokenBody{io.ErrUnexpectedEOF}))
		case "html.duckduckgo.com/html/":
			response.Body = io.NopCloser(strings.NewReader(strings.Repeat("x", maxFetchBytes+1)))
		case "www.bing.com/search":
			if request.URL.Query().Get("q") != "public ledger" {
				return nil, fmt.Errorf("fallback lost the approved query")
			}
			response.Body = io.NopCloser(strings.NewReader(
				`<li class="b_algo"><h2><a href="http://127.0.0.1/private">hidden result</a></h2></li>` +
					`<li class="b_algo"><h2><a href="https://example.test/reference">Verified public reference</a></h2><p>Published ledger</p></li>`))
		default:
			return nil, fmt.Errorf("unexpected public tool request to %s", request.URL)
		}
		return response, nil
	})
	mux := http.NewServeMux()
	site.chat.Register(mux)
	approve := func(tool string, arguments map[string]any) string {
		t.Helper()
		reservation := p9Request(t, mux, "POST", "/api/capabilities/"+tool+"/run", map[string]any{
			"sessionId": site.work, "arguments": arguments,
		}, 202)
		return fmt.Sprint(p9Request(t, mux, "POST", "/api/approvals/"+reservation["approvalId"].(string),
			map[string]string{"decision": "allow_once"}, 200)["result"])
	}
	if reply := approve("web_fetch", map[string]any{"url": "https://username:fixture-secret@public.fixture.test/bounded"}); !strings.Contains(reply, "ssrf_denied") || len(targets) != 0 || strings.Contains(reply, "fixture-secret") {
		t.Fatalf("credential-bearing URL reached the transport or exposed credentials: %q %v", reply, targets)
	}
	payload := approve("web_fetch", map[string]any{"url": "https://public.fixture.test/bounded", "max_bytes": 128})
	var limited struct {
		Text      string
		Bytes     int
		Truncated bool
	}
	if err := json.Unmarshal([]byte(payload), &limited); err != nil || !limited.Truncated || limited.Bytes != 128 || limited.Text != visible {
		t.Fatalf("bounded web response published raw scripts or content past its limit: %s (%v)", payload, err)
	}
	if reply := approve("web_fetch", map[string]any{"url": "https://public.fixture.test/interrupted"}); !strings.Contains(reply, "network_error") || strings.Contains(reply, "uncommitted fragment") {
		t.Fatalf("short failed HTTP body was presented as retrieved content: %q", reply)
	}
	ready := approve("web_search", map[string]any{"query": "public ledger", "count": 1})
	var search struct {
		Source  string
		Results []webSearchResult
	}
	if err := json.Unmarshal([]byte(ready), &search); err != nil || search.Source != "bing" || len(search.Results) != 1 ||
		search.Results[0].URL != "https://example.test/reference" || search.Results[0].Snippet != "Published ledger" ||
		len(targets) != 4 || targets[2] != "html.duckduckgo.com/html/" || targets[3] != "www.bing.com/search" {
		t.Fatalf("oversized primary search lost the valid fallback or admitted a private link: %+v (%v), HTTP=%v", search, err, targets)
	}
}
