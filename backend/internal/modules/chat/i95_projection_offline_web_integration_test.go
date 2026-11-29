package chat

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionOfflineWebTaskReadsReviewedSearchResultAfterTwoApprovals(t *testing.T) {
	const query = "公开发票复核示例"
	const selected = "https://example.com/result/2"
	const summary = "已查阅离线示例的第二条结果，确认这里只是公开资料模型。"
	model := llm.NewMockWithScripts(
		llm.MockScript{ToolCalls: []llm.ToolCall{{ID: "search-approved", Type: "function", Function: llm.FunctionCall{
			Name: "web_search", Arguments: `{"query":"公开发票复核示例","count":25}`,
		}}}},
		llm.MockScript{ToolCalls: []llm.ToolCall{{ID: "fetch-approved", Type: "function", Function: llm.FunctionCall{
			Name: "web_fetch", Arguments: `{"url":"https://example.com/result/2"}`,
		}}}},
		llm.MockScript{Deltas: []string{summary}},
	)
	site := newFollowupSite(t, model)
	site.chat.mockMode = true
	var resolutions atomic.Int32
	site.chat.webResolver = webResolveFunc(func(_ context.Context, host string) ([]net.IPAddr, error) {
		if host != "example.com" {
			t.Errorf("offline fixture attempted to resolve an unplanned host: %s", host)
		}
		resolutions.Add(1)
		// The real resolver validation receives a documentation IP. The native
		// offline provider then fulfills the request without opening a socket.
		return []net.IPAddr{{IP: net.ParseIP("198.51.100.9")}}, nil
	})
	site.tasks.SetExecutor(site.chat)
	site.tasks.StartDelay = 0
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	base := "/api/sessions/" + site.work + "/tasks"
	accepted := fiveHTTP(t, mux, "POST", base, map[string]string{
		"mode": "react", "title": "离线核对公开网页样例", "payload": "通过经批准的搜索与网页读取核对第二项模拟文档",
	}, http.StatusCreated)
	id := stringArg(sol30Object(t, i95ChatItems(t, accepted["tasks"], 1)[0]), "id")
	taskPath := base + "/" + id
	approve := func(tool string, requests int) (string, map[string]any) {
		t.Helper()
		pending := waitI95ToolTask(t, site, id, func(task coretask.Task) bool {
			return task.WaitingReason == "confirmation" && len(model.Requests()) == requests
		})
		approval := i95ApprovalIDForTaskAttempt(t, site, id, pending.Attempt)
		path := "/api/approvals/" + approval
		stored := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, http.StatusOK)["approval"])
		if approval == "" || stored["status"] != "pending" || stored["tool"] != tool {
			t.Fatalf("model operation was not held under its own approval: %v", stored)
		}
		result := fiveHTTP(t, mux, "POST", path+"?sessionId="+site.work, map[string]string{"decision": "allow_once"}, http.StatusOK)
		var payload map[string]any
		if err := json.Unmarshal([]byte(stringArg(result, "result")), &payload); err != nil || result["status"] != "approved" {
			t.Fatalf("approved offline operation did not produce a durable structured receipt: %+v (%v)", result, err)
		}
		return approval, payload
	}
	resume := func() {
		t.Helper()
		fiveHTTP(t, mux, "POST", taskPath+"/confirmation", map[string]string{"decision": "confirm"}, http.StatusOK)
	}
	searchID, search := approve("web_search", 1)
	rows := i95ChatItems(t, search["results"], 10)
	if search["source"] != "mock" || search["query"] != query ||
		sol30Object(t, rows[1])["url"] != selected || !strings.Contains(stringArg(sol30Object(t, rows[9]), "snippet"), query) || resolutions.Load() != 0 {
		t.Fatalf("offline approval returned an incorrect ordered search receipt: %v", search)
	}
	resume()
	fetchID, fetch := approve("web_fetch", 2)
	if searchID == fetchID || fetch["status"] != float64(200) || fetch["url"] != selected || fetch["domain"] != "example.com" ||
		!strings.Contains(stringArg(fetch, "text"), "公开页面正文") || resolutions.Load() == 0 {
		t.Fatalf("offline document receipt did not refer to the selected item: %v", fetch)
	}
	resume()
	finished := waitI95ToolTask(t, site, id, func(task coretask.Task) bool { return task.EndMessageID != "" })
	requests := model.Requests()
	if finished.Status != coretask.StatusDone || finished.Summary != summary || len(requests) != 3 {
		t.Fatalf("official task did not complete from approved offline results: %+v", finished)
	}
	var foundSearch, foundFetch bool
	for _, message := range requests[2].Messages {
		if message.Role == "tool" {
			foundSearch = foundSearch || (message.ToolCallID == searchID && strings.Contains(message.Content, `"source":"mock"`))
			foundFetch = foundFetch || (message.ToolCallID == fetchID && strings.Contains(message.Content, "公开页面正文"))
		}
	}
	if !foundSearch || !foundFetch {
		t.Fatalf("final model did not receive both approved outcomes in the same task: %v", requests[2].Messages)
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM approvals WHERE task_id=? AND status='approved' AND dispatch_state='done'", 2, id)
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM task_artifacts WHERE task_id=? AND delivery_kind='user_delivery'", 0, id)
}
