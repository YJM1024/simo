package chat

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionOfflineRoutingKeepsSimilarTitlesAndStoredContextDistinct(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "1")
	site := newFollowupSite(t, llm.NewMock())
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.sessions.Register(mux)
	site.tasks.Register(mux)
	receivable := i95RouteCreateChild(t, mux, "月末发票应收")
	payable := i95RouteCreateChild(t, mux, "月末发票应付")
	label := i95RouteCreateChild(t, mux, "乙")
	accept := func(input map[string]string) string {
		t.Helper()
		out := fiveHTTP(t, mux, "POST", "/api/chat", input, http.StatusAccepted)
		site.chat.wg.Wait()
		return stringArg(out, "messageId")
	}
	accept(map[string]string{"sessionId": payable, "text": "热成像校准单的批准批次标记是 HQ-11。"})
	fiveHTTP(t, mux, "POST", "/api/sessions/"+receivable+"/tasks", map[string]string{
		"mode": "plan", "title": "旋转阀逐级预紧", "payload": "对这批发票核对附加数据",
	}, http.StatusCreated)
	overview := sol30Object(t, fiveHTTP(t, mux, "POST", "/api/sessions/"+receivable+"/overview/refresh", nil, http.StatusOK)["overview"])
	if !strings.Contains(stringArg(overview, "current"), "旋转阀逐级预紧") {
		t.Fatalf("public overview did not persist the task context used for classification: %v", overview)
	}
	var recordedID, recordedText string
	for _, scenario := range []struct{ text, child string }{
		{"月末发票应付的审核现在可以打开吗？", payable},
		{"发票热成像校准单的批次有哪些？", payable},
		{"发票旋转阀预紧表什么时候可查？", receivable},
		{"乙", label},
	} {
		id := accept(map[string]string{"text": scenario.text})
		row := i95RouteMessage(t, mux, scenario.child, id)
		if row["sessionId"] != scenario.child || row["text"] != scenario.text || row["routedFrom"] != "main" || row["routedTo"] != scenario.child {
			t.Fatalf("root classifier did not select the owning stored branch for %q: %v", scenario.text, row)
		}
		if scenario.child == receivable {
			recordedID, recordedText = id, scenario.text
		}
	}
	if n := site.scalar(t, "SELECT COUNT(*) FROM sessions WHERE parent_id='main'"); n != 4 {
		t.Fatalf("distinct follow-up questions unexpectedly created branches: %d", n)
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM events WHERE type=?", 4, eventlog.TypeMessageRouted)
	i95ChatExec(t, site.chat, "ALTER TABLE message_routes RENAME TO retained_named_routes")
	if visible := i95RouteMessage(t, mux, receivable, recordedID); visible["text"] != recordedText || visible["sessionId"] != receivable || visible["routedTo"] != nil {
		t.Fatalf("unreadable advisory route details hid or changed the committed conversation: %v", visible)
	}
	i95ChatExec(t, site.chat, "ALTER TABLE retained_named_routes RENAME TO message_routes")
	if route := i95RouteMessage(t, mux, receivable, recordedID); route["routedFrom"] != "main" || route["routedTo"] != receivable || route["text"] != recordedText {
		t.Fatalf("restored persisted routing details do not match the original message: %v", route)
	}
	// A failure to commit route metadata must also roll back the message. The
	// same client mutation id can be retried against the restored transaction.
	i95ChatExec(t, site.chat, `CREATE TRIGGER no_named_route_commit BEFORE INSERT ON message_routes
		WHEN NEW.to_session_id='`+receivable+`' BEGIN SELECT RAISE(ABORT,'route receipt unavailable'); END`)
	const retryText = "月末发票应收还需要哪些资料？"
	input := map[string]string{"text": retryText, "clientMutationId": "same-named-route-after-storage-recovery"}
	failed := fiveHTTP(t, mux, "POST", "/api/chat", input, http.StatusInternalServerError)
	if failed["messageId"] != nil || failed["error"] == nil {
		t.Fatalf("failed route advertised an accepted message: %v", failed)
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM messages WHERE text=?", 0, retryText)
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM events WHERE type=?", 4, eventlog.TypeMessageRouted)
	i95ChatExec(t, site.chat, "DROP TRIGGER no_named_route_commit")
	if row := i95RouteMessage(t, mux, receivable, accept(input)); row["text"] != retryText || row["routedTo"] != receivable {
		t.Fatalf("recovery did not accept the same client retry into its wanted child: %v", row)
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM events WHERE type=?", 5, eventlog.TypeMessageRouted)

}

func TestIntegrationI95ProjectionOfflineExplicitLongTitleCreatesOneReadableBranch(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "1")
	site := newFollowupSite(t, llm.NewMock())
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.sessions.Register(mux)
	long := strings.Repeat("蓝色光谱", 17)
	short := string([]rune(long)[:20])
	text := "建立子会话 名称是「" + long + "」"
	input := map[string]string{"text": text, "clientMutationId": "open-named-optics-analysis"}
	first := fiveHTTP(t, mux, "POST", "/api/chat", input, http.StatusAccepted)
	site.chat.wg.Wait()
	var child string
	if err := site.store.QueryRow(t.Context(), "SELECT id FROM sessions WHERE title=? AND parent_id='main'", short).Scan(&child); err != nil || child == "" {
		t.Fatalf("explicitly named offline request did not create its bounded presentation title: %q (%v)", child, err)
	}
	id := stringArg(first, "messageId")
	if row := i95RouteMessage(t, mux, child, id); row["text"] != text || row["routedTo"] != child {
		t.Fatalf("bounded child title truncated the actual user content or lost its route: %v", row)
	}
	if again := fiveHTTP(t, mux, "POST", "/api/chat", input, http.StatusAccepted); again["messageId"] != id || again["idempotent"] != true {
		t.Fatalf("the same command did not return the already-created branch: %v", again)
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM sessions WHERE title=? AND parent_id='main'", 1, short)
}

func TestIntegrationI95ProjectionNativeRouteRequiresConfidenceBeforeUsingStoredCandidateContext(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "1")
	t.Setenv("SIMO_AUTO_ROUTE_CONFIDENCE", "0.6")
	const prior = "冷链压敏标签的阈值是 ZX-44。"
	var classifications atomic.Int32
	var target atomic.Value
	provider := i95DecisionModel(t, func(w http.ResponseWriter, request llm.ChatRequest) {
		if strings.Contains(request.Messages[0].Content, "你是消息路由器") {
			call := classifications.Add(1)
			if call == 1 {
				if user := request.Messages[1].Content; !strings.Contains(user, "（无）") || strings.Contains(user, "- id=") {
					t.Errorf("archived workflow appeared as a possible child in fresh routing context: %q", user)
				}
				i95DecisionText(w, `{"route":"main","confidence":0.9}`)
				return
			}
			if !strings.Contains(request.Messages[1].Content, prior) || !strings.Contains(request.Messages[1].Content, "条码到货核验") ||
				!strings.Contains(request.Messages[1].Content, "条码到货复核") {
				t.Errorf("model did not receive both actual candidates and relevant persisted context: %+v", request.Messages)
			}
			result := map[string]any{"route": "existing:" + target.Load().(string)}
			if call > 2 {
				result["confidence"] = 0.83
			}
			data, _ := json.Marshal(result)
			i95DecisionText(w, string(data))
			return
		}
		if strings.Contains(request.Messages[0].Content, "判断用户消息是否已引出") {
			i95DecisionText(w, "{}")
			return
		}
		i95DecisionText(w, "@@CATEGORY: consultation\n已记录当前问题。")
	})
	site := newFollowupSite(t, provider)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.sessions.Register(mux)
	fiveHTTP(t, mux, "POST", "/api/sessions/"+site.work+"/archive", nil, http.StatusOK)
	const fresh = "今天可以在这里问一个问题吗？"
	opened := fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"text": fresh}, http.StatusAccepted)
	site.chat.wg.Wait()
	if row := i95RouteMessage(t, mux, "main", stringArg(opened, "messageId")); row["text"] != fresh || row["routedTo"] != nil {
		t.Fatalf("an empty active child catalogue moved a normal root conversation: %v", row)
	}

	first := i95RouteCreateChild(t, mux, "条码到货核验")
	i95RouteCreateChild(t, mux, "条码到货复核")
	target.Store(first)
	fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": first, "text": prior}, http.StatusAccepted)
	site.chat.wg.Wait()
	for i, scope := range []string{"main", first} {
		text := []string{"冷链标签这一项需要从哪里查询？", "ZX-44 的冷链标签已记录在哪里？"}[i]
		result := fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"text": text}, http.StatusAccepted)
		site.chat.wg.Wait()
		message := i95RouteMessage(t, mux, scope, stringArg(result, "messageId"))
		if message["text"] != text || message["sessionId"] != scope || (scope != "main" && message["routedTo"] != scope) || (scope == "main" && message["routedTo"] != nil) {
			t.Fatalf("classifier confidence did not control durable ownership: %v", message)
		}
	}
	if classifications.Load() != 3 {
		t.Fatalf("explicitly scoped history or previews unexpectedly entered classification: %d", classifications.Load())
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM events WHERE type=?", 1, eventlog.TypeMessageRouted)
}

func i95RouteCreateChild(t *testing.T, mux *http.ServeMux, title string) string {
	t.Helper()
	created := fiveHTTP(t, mux, "POST", "/api/sessions", map[string]any{"parentId": "main", "draft": false, "title": title}, http.StatusCreated)
	return stringArg(sol30Object(t, created["session"]), "id")
}

func i95RouteMessage(t *testing.T, mux *http.ServeMux, scope, id string) map[string]any {
	t.Helper()
	list := fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+scope, nil, http.StatusOK)["messages"].([]any)
	for _, raw := range list {
		candidate := sol30Object(t, raw)
		if candidate["id"] == id {
			return candidate
		}
	}
	t.Fatalf("committed message %s is unavailable in owning conversation %s: %v", id, scope, list)
	return nil
}
