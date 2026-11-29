package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ToolsWebApprovalAndProviderResults(t *testing.T) {
	search := llm.ToolCall{ID: "catalog-search", Type: "function", Function: llm.FunctionCall{
		Name: "web_search", Arguments: `{"query":"supplier audit","count":2}`,
	}}
	fetch := llm.ToolCall{ID: "public-report", Type: "function", Function: llm.FunctionCall{
		Name: "web_fetch", Arguments: `{"url":"https://reports.example.test/review","max_bytes":160}`,
	}}
	plainReport := llm.ToolCall{ID: "plain-report", Type: "function", Function: llm.FunctionCall{
		Name: "web_fetch", Arguments: `{"url":"https://reports.example.test/summary.txt"}`,
	}}
	model := llm.NewMockWithScripts(
		llm.MockScript{ToolCalls: []llm.ToolCall{search, fetch}},
		llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n等待批准读取公开资料"}},
		llm.MockScript{ToolCalls: []llm.ToolCall{search, fetch}},
		llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已核对两条供应商资料及原报告"}},
		llm.MockScript{ToolCalls: []llm.ToolCall{plainReport}},
		llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n报告暂时无法读取"}},
		llm.MockScript{ToolCalls: []llm.ToolCall{plainReport}},
		llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已读取恢复后的文本报告"}},
	)
	site := newFollowupSite(t, model)
	site.chat.taskSvc = nil
	mux := http.NewServeMux()
	site.chat.Register(mux)

	var requests, lookups []string
	site.chat.webResolver = webResolveFunc(func(ctx context.Context, host string) ([]net.IPAddr, error) {
		lookups = append(lookups, host)
		if _, hasDeadline := ctx.Deadline(); !hasDeadline || host != "reports.example.test" {
			return nil, errors.New("unexpected resolver input")
		}
		return []net.IPAddr{{IP: net.ParseIP("192.0.2.91")}}, nil
	})
	searchAttempts := 0
	plainAttempts := 0
	const reportText = "Recent review: 12 < 17\nCitations: A & B\n"
	sol30SetToolTransport(t, func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.URL.Hostname()+req.URL.Path)
		body := func(status int, contentType, text string) (*http.Response, error) {
			return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(strings.NewReader(text))}, nil
		}
		switch host := req.URL.Hostname(); host {
		case "html.duckduckgo.com":
			if req.URL.Query().Get("q") != "supplier audit" {
				t.Errorf("search query = %q", req.URL.RawQuery)
			}
			searchAttempts++
			if searchAttempts == 1 {
				return body(503, "text/plain", "primary fixture unavailable")
			}
			return body(200, "text/html", `<a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Freports.example.test%2Freview%3Fx%3D1%26y%3D2">Supplier &amp; Audit</a>
<a class="result__snippet">New audit notes.</a>
<a class="result__a" href="https://reports.example.test/period">Current Period</a>
<a class="result__snippet">Second source</a>
<a class="result__a" href="https://reports.example.test/not-selected">Third result</a>`)
		case "www.bing.com":
			if req.URL.Query().Get("q") != "supplier audit" {
				t.Errorf("fallback query = %q", req.URL.RawQuery)
			}
			return body(200, "text/html", `<li class="b_algo"><p>Without a searchable link</p></li>
<li class="b_algo"><h2><a href="https://reports.example.test/review?x=1&amp;y=2"><b>Supplier &amp; Audit</b></a></h2><p>Approved public material.</p></li>
<li class="b_algo"><h2><a href="https://reports.example.test/period">Current Period</a></h2><p>Second source</p></li>
<li class="b_algo"><h2><a href="https://reports.example.test/unused">Outside requested count</a></h2></li>`)
		case "reports.example.test":
			if !strings.Contains(req.Header.Get("Accept"), "text/html") {
				t.Errorf("unexpected fetch: %s headers=%v", req.URL, req.Header)
			}
			if req.URL.Path == "/review" {
				return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"/public-review"}}, Body: http.NoBody}, nil
			}
			if req.URL.Path == "/summary.txt" {
				plainAttempts++
				if plainAttempts == 1 {
					return &http.Response{
						StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/plain; charset=utf-8"}},
						Body: io.NopCloser(io.MultiReader(strings.NewReader("incomplete report"), i95FailedWebBody{})),
					}, nil
				}
				return body(http.StatusOK, "text/plain; charset=utf-8", reportText)
			}
			if req.URL.Path != "/public-review" {
				return nil, errors.New("no public report at " + req.URL.Path)
			}
			return body(200, "text/html; charset=utf-8", `<style>discard style</style><script>discard script</script><p>Quarterly &amp; annual.</p><br><b>Supplier A</b>`+strings.Repeat(" x", 64))
		default:
			return nil, errors.New("no network fixture for " + host)
		}
	})

	loopHTTP(t, site, map[string]any{"sessionId": site.work, "text": "查询供应商的公开审计资料"}, http.StatusAccepted)
	if reply := loopLast(t, site, site.work); reply.Status != StatusDone || reply.Text != "等待批准读取公开资料" {
		t.Fatalf("unapproved turn displayed the wrong receipt: %+v", reply)
	}
	if len(requests) != 0 {
		t.Fatalf("uncleared web activity before the decision: %v", requests)
	}

	list := fiveHTTP(t, mux, "GET", "/api/approvals?sessionId="+url.QueryEscape(site.work), nil, http.StatusOK)
	pending := list["approvals"].([]any)
	if len(pending) != 2 {
		t.Fatalf("wanted separate approval for each operation: %v", list)
	}
	toolResults := make(map[string]map[string]any)
	for _, raw := range pending {
		request := raw.(map[string]any)
		tool, id := request["tool"].(string), request["id"].(string)
		if request["status"] != "pending" {
			t.Fatalf("invalid approval scope: %v", request)
		}
		route := "/api/approvals/" + id
		before := len(requests)
		fiveHTTP(t, mux, "POST", route+"?sessionId=main", map[string]string{"decision": "allow_session"}, http.StatusNotFound)
		if len(requests) != before {
			t.Fatal("out-of-scope approval dispatched a request")
		}
		approved := fiveHTTP(t, mux, "POST", route+"?sessionId="+url.QueryEscape(site.work), map[string]string{"decision": "allow_session"}, http.StatusOK)
		if approved["status"] != "approved" {
			t.Fatalf("wrong approval state: %v", approved)
		}
		toolResults[tool] = sol30ToolResult(t, approved["result"].(string))
		before = len(requests)
		fiveHTTP(t, mux, "POST", route+"?sessionId="+url.QueryEscape(site.work), map[string]string{"decision": "allow_session"}, http.StatusConflict)
		if len(requests) != before {
			t.Fatalf("decision replay refetched %s", tool)
		}
	}

	wantResults := []webSearchResult{
		{Title: "Supplier & Audit", URL: "https://reports.example.test/review?x=1&y=2", Snippet: "Approved public material."},
		{Title: "Current Period", URL: "https://reports.example.test/period", Snippet: "Second source"},
	}
	searchOut := toolResults["web_search"]
	got, _ := json.Marshal(searchOut["results"])
	want, _ := json.Marshal(wantResults)
	var normalized []webSearchResult
	if err := json.Unmarshal(got, &normalized); err != nil || !reflect.DeepEqual(normalized, wantResults) || searchOut["source"] != "bing" {
		t.Fatalf("wrong public results %s, want %s: %v", got, want, err)
	}
	text, _ := toolResults["web_fetch"]["text"].(string)
	if toolResults["web_fetch"]["truncated"] != true || toolResults["web_fetch"]["bytes"] != float64(160) ||
		!strings.Contains(text, "Quarterly & annual.") || !strings.Contains(text, "Supplier A") || strings.Contains(text, "discard") {
		t.Fatalf("wrong scoped fetch: %v", toolResults["web_fetch"])
	}

	loopHTTP(t, site, map[string]any{"sessionId": site.work, "text": "再次核对之前批准的资料"}, http.StatusAccepted)
	if reply := loopLast(t, site, site.work); reply.Status != StatusDone || reply.Text != "已核对两条供应商资料及原报告" {
		t.Fatalf("granted reply did not persist: %+v", reply)
	}
	all := model.Requests()
	if len(all) != 4 {
		t.Fatalf("model requests = %d, want two turns with tool results", len(all))
	}
	delivered := map[string]string{}
	for _, message := range all[3].Messages {
		if message.Role == "tool" {
			delivered[message.ToolCallID] = message.Content
		}
	}
	searchDelivered := sol30ToolResult(t, delivered[search.ID])
	deliveredResults := searchDelivered["results"].([]any)
	if searchDelivered["source"] != "duckduckgo" || len(deliveredResults) != 2 ||
		deliveredResults[0].(map[string]any)["url"] != wantResults[0].URL ||
		deliveredResults[0].(map[string]any)["snippet"] != "New audit notes." ||
		sol30ToolResult(t, delivered[fetch.ID])["text"] != text {
		t.Fatalf("caller received unexpected evidence: %v", delivered)
	}
	if len(requests) != 7 ||
		!reflect.DeepEqual(requests[len(requests)-3:], []string{"html.duckduckgo.com/html/", "reports.example.test/review", "reports.example.test/public-review"}) {
		t.Fatalf("second approved turn did not use current primary results and the redirected public path: %v", requests)
	}
	if len(lookups) != 4 || !reflect.DeepEqual(lookups, []string{"reports.example.test", "reports.example.test", "reports.example.test", "reports.example.test"}) {
		t.Fatalf("both admitted fetches must resolve the original URL and the redirect: %v", lookups)
	}
	if count := site.scalar(t, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=? AND json_extract(payload,'$.decision')='allow' AND json_extract(payload,'$.tool') IN ('web_search','web_fetch')",
		eventlog.TypeToolCall, site.work); count != 2 {
		t.Fatalf("granted tool audit count = %d", count)
	}

	for _, attempt := range []struct {
		text, receipt string
	}{
		{"核对文本版报告", "报告暂时无法读取"},
		{"再次核对文本版报告", "已读取恢复后的文本报告"},
	} {
		loopHTTP(t, site, map[string]any{"sessionId": site.work, "text": attempt.text}, http.StatusAccepted)
		if reply := loopLast(t, site, site.work); reply.Status != StatusDone || reply.Text != attempt.receipt {
			t.Fatalf("wrong receipt for %q: %+v", attempt.text, reply)
		}
	}
	all = model.Requests()
	if len(all) != 8 || plainAttempts != 2 {
		t.Fatalf("stored same-host grant failed to reach the provider for both requests: model=%d provider=%d", len(all), plainAttempts)
	}
	lastTool := func(request llm.ChatRequest) string {
		for i := len(request.Messages) - 1; i >= 0; i-- {
			message := request.Messages[i]
			if message.Role == "tool" && message.ToolCallID == plainReport.ID {
				return message.Content
			}
		}
		t.Fatal("text report did not reach the model")
		return ""
	}
	if content := lastTool(all[5]); !strings.Contains(content, "code=network_error") || strings.Contains(content, "incomplete report") {
		t.Fatalf("failed body leaked partial contents or returned the wrong error: %q", content)
	}
	if output := sol30ToolResult(t, lastTool(all[7])); output["text"] != reportText || output["truncated"] != false || output["bytes"] != float64(len(reportText)) {
		t.Fatalf("retry did not deliver exact plain text: %v", output)
	}
}

type i95FailedWebBody struct{}

func (i95FailedWebBody) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestIntegrationI95ToolsPublicSearchRetriesFallbackAfterAnUnreadableResponse(t *testing.T) {
	search := llm.ToolCall{ID: "publication-query", Type: "function", Function: llm.FunctionCall{
		Name: "web_search", Arguments: `{"query":"quarterly public inventory","count":12}`,
	}}
	model := llm.NewMockWithScripts(
		llm.MockScript{ToolCalls: []llm.ToolCall{search}},
		llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n正在等待搜索许可。"}},
		llm.MockScript{ToolCalls: []llm.ToolCall{search}},
		llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已整理可读取的公开资料。"}},
	)
	site := newFollowupSite(t, model)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	var requests []string
	var candidates strings.Builder
	for i := 1; i <= 12; i++ {
		fmt.Fprintf(&candidates, `<li class="b_algo"><h2><a href="https://inventory.example.test/r%d">Inventory %d</a></h2></li>`, i, i)
	}
	fixture := func(html string) *http.Response {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(html))}
	}
	sol30SetToolTransport(t, func(request *http.Request) (*http.Response, error) {
		provider := request.URL.Hostname()
		requests = append(requests, provider)
		if request.URL.Query().Get("q") != "quarterly public inventory" {
			return nil, errors.New("unexpected search phrase")
		}
		switch provider {
		case "html.duckduckgo.com":
			return fixture("<main>no indexed records for this publication</main>"), nil
		case "www.bing.com":
			if len(requests) == 2 {
				return nil, io.ErrUnexpectedEOF
			}
			return fixture(candidates.String()), nil
		default:
			return nil, errors.New("no external connections from this fixture")
		}
	})
	loopHTTP(t, site, map[string]any{"sessionId": site.work, "text": "是否可以查询公开季度库存？"}, 202)
	loopLast(t, site, site.work)
	list := "/api/approvals?sessionId=" + site.work
	approvals := fiveHTTP(t, mux, "GET", list, nil, 200)["approvals"].([]any)
	if len(approvals) != 1 || len(requests) != 0 {
		t.Fatalf("search ran before human approval: approvals=%v requests=%v", approvals, requests)
	}
	id := approvals[0].(map[string]any)["id"].(string)
	response := fiveHTTP(t, mux, "POST", "/api/approvals/"+id+"?sessionId="+site.work, map[string]string{"decision": "allow_session"}, 200)
	if response["status"] != "approved" || !strings.Contains(response["result"].(string), "code=network_error") {
		t.Fatalf("fallback transport failure returned a fabricated result: %v", response)
	}
	loopHTTP(t, site, map[string]any{"sessionId": site.work, "text": "现在是否可以重新查询同一份库存？"}, 202)
	if last := loopLast(t, site, site.work); last.Status != StatusDone || last.Text != "已整理可读取的公开资料。" {
		t.Fatalf("recovered results did not reach conversation: %+v", last)
	}
	if !reflect.DeepEqual(requests, []string{"html.duckduckgo.com", "www.bing.com", "html.duckduckgo.com", "www.bing.com"}) {
		t.Fatalf("the empty primary must try a fallback on both requests: %v", requests)
	}
	calls := model.Requests()
	if len(calls) != 4 || len(fiveHTTP(t, mux, "GET", list, nil, 200)["approvals"].([]any)) != 1 {
		t.Fatalf("recovery did not reuse the same scoped search permission: calls=%d", len(calls))
	}
	for _, msg := range calls[3].Messages {
		if msg.Role != "tool" || msg.ToolCallID != search.ID {
			continue
		}
		result := sol30ToolResult(t, msg.Content)
		rows := result["results"].([]any)
		if result["source"] != "bing" || len(rows) != 10 || rows[0].(map[string]any)["title"] != "Inventory 1" || rows[9].(map[string]any)["url"] != "https://inventory.example.test/r10" {
			t.Fatalf("retried search did not deliver the supported number of ordered sources: %v", result)
		}
		return
	}
	t.Fatal("the model did not receive the recovered tool results")
}
