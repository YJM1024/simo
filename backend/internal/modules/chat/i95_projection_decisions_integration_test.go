package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionRouteRecoversAfterModelAndSessionWriteFailures(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "1")
	t.Setenv("SIMO_AUTO_ROUTE_CONFIDENCE", "invalid")
	const longTitle = "四月供应商核对独立项目计划与验收补充说明"
	wantTitle := string([]rune(longTitle)[:20])
	var routeCalls atomic.Int32
	model := i95DecisionModel(t, func(w http.ResponseWriter, request llm.ChatRequest) {
		switch {
		case strings.Contains(request.Messages[0].Content, "你是消息路由器"):
			switch routeCalls.Add(1) {
			case 1:
				http.Error(w, "route temporarily unavailable", http.StatusServiceUnavailable)
			case 2:
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: unreadable event\n\n")
			default:
				i95DecisionText(w, `{"route":"new:「`+longTitle+`」","confidence":0.84}`)
			}
		case strings.Contains(request.Messages[0].Content, "判断用户消息是否已引出"):
			i95DecisionText(w, "{}")
		default:
			i95DecisionText(w, "@@CATEGORY: consultation\n已记录本轮核对")
		}
	})
	site := newFollowupSite(t, model)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.sessions.Register(mux)
	send := func(text, mutation string) map[string]any {
		t.Helper()
		response := fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"text": text, "clientMutationId": mutation}, 202)
		site.chat.wg.Wait()
		return response
	}
	read := func(scope, id string) map[string]any {
		t.Helper()
		rows := fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+scope, nil, 200)["messages"].([]any)
		for _, raw := range rows {
			message := raw.(map[string]any)
			if message["id"] == id {
				return message
			}
		}
		t.Fatalf("message %s missing from scope %s", id, scope)
		return nil
	}
	assertMain := func(text, mutation string) {
		t.Helper()
		out := send(text, mutation)
		message := read("main", out["messageId"].(string))
		if message["text"] != text || message["routedTo"] != nil {
			t.Fatalf("failed route left incorrect attribution: %v", message)
		}
		if last := loopLast(t, site, "main"); last.Status != StatusDone || last.Text != "已记录本轮核对" {
			t.Fatalf("route failure stopped the current conversation: %+v", last)
		}
		if count := site.scalar(t, "SELECT COUNT(*) FROM sessions WHERE title=?", wantTitle); count != 0 {
			t.Fatalf("failed classification or creation left %d child sessions", count)
		}
	}
	assertMain("四月核对的时间是什么？", "route-http-outage")
	assertMain("四月核对现在是否可以查看？", "route-stream-outage")
	i95ChatExec(t, site.chat, "CREATE TRIGGER route_storage_unavailable BEFORE INSERT ON sessions WHEN NEW.title='"+wantTitle+"' BEGIN SELECT RAISE(ABORT,'session catalog unavailable'); END")
	assertMain("四月核对能否采用独立整理？", "route-write-outage")
	i95ChatExec(t, site.chat, "DROP TRIGGER route_storage_unavailable")

	const resumedText = "四月核对能否重新分开整理？"
	result := send(resumedText, "route-recovered")
	var child string
	if err := site.store.QueryRow(t.Context(), "SELECT id FROM sessions WHERE parent_id='main' AND title=?", wantTitle).Scan(&child); err != nil {
		t.Fatal(err)
	}
	row := read(child, result["messageId"].(string))
	if row["text"] != resumedText || row["routedFrom"] != "main" || row["routedTo"] != child {
		t.Fatalf("after recovery chat did not attribute the original message to the new child: %v", row)
	}
	if last := loopLast(t, site, child); last.SessionID != child || last.Text != "已记录本轮核对" {
		t.Fatalf("the generated reply did not stay in the routed child: %+v", last)
	}
	replay := send(resumedText, "route-recovered")
	if replay["messageId"] != result["messageId"] || replay["idempotent"] != true || routeCalls.Load() != 4 {
		t.Fatalf("request replay rerouted or duplicated the message: first=%v replay=%v routing calls=%d", result, replay, routeCalls.Load())
	}
	if count := site.scalar(t, "SELECT COUNT(*) FROM events WHERE type=?", eventlog.TypeMessageRouted); count != 1 {
		t.Fatalf("routing history contains %d events, want only the successful route", count)
	}
}

func i95DecisionModel(t *testing.T, reply func(http.ResponseWriter, llm.ChatRequest)) llm.Provider {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request llm.ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) == 0 || r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
			t.Errorf("invalid model request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		reply(w, request)
	}))
	t.Cleanup(server.Close)
	model, err := llm.NewDeepSeek(llm.DeepSeekConfig{BaseURL: server.URL, APIKey: "local-test", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return model
}

func TestIntegrationI95ProjectionCancelledRoutingLeavesNoTurnAndCanBeResent(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "1")
	classificationStarted := make(chan struct{})
	upstreamCancelled := make(chan struct{})
	stop := make(chan struct{})
	defer close(stop)
	var classifications atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request llm.ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) == 0 {
			t.Errorf("invalid local model request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if strings.Contains(request.Messages[0].Content, "你是消息路由器") {
			if classifications.Add(1) == 1 {
				close(classificationStarted)
				select {
				case <-r.Context().Done():
					close(upstreamCancelled)
				case <-stop:
				}
				return
			}
			i95DecisionText(w, `{"route":"new:四月收货","confidence":0.98}`)
			return
		}
		i95DecisionText(w, "@@CATEGORY: consultation\n已记录四月收货。")
	}))
	t.Cleanup(server.Close)
	model, err := llm.NewDeepSeek(llm.DeepSeekConfig{BaseURL: server.URL, APIKey: "local-test", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	site := newFollowupSite(t, model)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	muxBody := `{"text":"可以整理四月收货吗？","clientMutationId":"cancelled-route-command"}`
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	completed := make(chan struct{})
	go func() {
		defer close(completed)
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/chat", strings.NewReader(muxBody))
		mux.ServeHTTP(httptest.NewRecorder(), req)
	}()
	wait := func(ch <-chan struct{}, label string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatal(label)
		}
	}
	wait(classificationStarted, "routing did not reach the model")
	cancel()
	wait(upstreamCancelled, "the router left an in-flight model request after cancellation")
	wait(completed, "the original chat request did not return after cancellation")
	if messages := site.scalar(t, "SELECT COUNT(*) FROM messages"); messages != 0 {
		t.Fatalf("cancelled route persisted %d messages", messages)
	}
	if sessions := site.scalar(t, "SELECT COUNT(*) FROM sessions WHERE title='四月收货'"); sessions != 0 {
		t.Fatalf("cancelled route created %d children", sessions)
	}
	response := fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{
		"text": "可以整理四月收货吗？", "clientMutationId": "cancelled-route-command",
	}, 202)
	site.chat.wg.Wait()
	var scope string
	if err := site.store.QueryRow(t.Context(), "SELECT session_id FROM messages WHERE id=?", response["messageId"]).Scan(&scope); err != nil || scope == "main" || scope == "" {
		t.Fatalf("resending the cancelled request did not persist in the routed child: scope=%q (%v)", scope, err)
	}
	if response["idempotent"] == true || classifications.Load() != 2 || loopLast(t, site, scope).Text != "已记录四月收货。" {
		t.Fatalf("resending did not complete one fresh routed conversation: %v, calls=%d", response, classifications.Load())
	}
}

func i95DecisionText(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	content, _ := json.Marshal(text)
	fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\ndata: [DONE]\n\n", content)
}

func TestIntegrationI95ProjectionFollowupProviderRecoveryRespectsDecisionHistory(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "0")
	const title = "发票核验"
	const grant = "我授权你在子会话跟进。"
	const ordinaryReply = "已记下本会话的发票线索。"
	const modelDecision = `{"issueKey":"发票金额","title":"发票核验","summary":"使用本期发票的价格核对入账。"}`
	var ownerCalls atomic.Int32
	model := i95DecisionModel(t, func(w http.ResponseWriter, request llm.ChatRequest) {
		if !strings.Contains(request.Messages[0].Content, "判断用户消息是否已引出") {
			i95DecisionText(w, "@@CATEGORY: consultation\n"+ordinaryReply)
			return
		}
		switch ownerCalls.Add(1) {
		case 1:
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: incomplete model frame\n\n")
		case 2:
			i95DecisionText(w, strings.Repeat("x", 16001))
		case 3:
			i95DecisionText(w, "```json\n"+modelDecision+"\n```")
		default:
			decision := modelDecision
			if strings.Contains(request.Messages[1].Content, grant) {
				decision = strings.TrimSuffix(decision, "}") + `,"grantQuote":"` + grant + `"}`
			}
			i95DecisionText(w, decision)
		}
	})
	site := newFollowupSite(t, model)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	send := func(text, reply string) string {
		t.Helper()
		out := fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": site.work, "text": text}, 202)
		site.chat.wg.Wait()
		id := out["messageId"].(string)
		visible := fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+site.work, nil, 200)["messages"].([]any)
		seenInput := false
		for _, raw := range visible {
			item := raw.(map[string]any)
			if item["id"] == id {
				seenInput = true
			}
			if seenInput && item["role"] == RoleAgent && item["status"] == StatusDone && strings.Contains(item["text"].(string), reply) {
				return id
			}
		}
		t.Fatalf("chat did not acknowledge %q correctly: %+v", text, visible)
		return ""
	}
	base := "/api/sessions/" + site.work
	followups := func(scope string) []any {
		t.Helper()
		return fiveHTTP(t, mux, "GET", "/api/sessions/"+scope+"/followups", nil, 200)["followups"].([]any)
	}
	send("本期发票价格还需要复核，对吗？", ordinaryReply)
	send("这条发票价格线索是否已记录？", ordinaryReply)
	if rows := followups(site.work); len(rows) != 0 {
		t.Fatalf("unreadable model output left partial handoffs: %v", rows)
	}
	i95ChatExec(t, site.chat, "ALTER TABLE session_followups RENAME TO temporarily_unavailable_handoffs")
	send("这一条线索在原会话的状态是什么？", ordinaryReply)
	if calls := ownerCalls.Load(); calls != 2 {
		t.Fatalf("model was asked to choose a destination from an unavailable catalogue: %d calls", calls)
	}
	i95ChatExec(t, site.chat, "ALTER TABLE temporarily_unavailable_handoffs RENAME TO session_followups")

	first := send("发票金额的线索已有，能否先核验？", "待确认跟进事项："+title)
	pending := followups(site.work)
	if len(pending) != 1 {
		t.Fatalf("first complete model response should produce one proposal: %v", pending)
	}
	proposal := pending[0].(map[string]any)
	planID, _ := proposal["planId"].(string)
	if planID == "" || proposal["status"] != "pending" || proposal["sourceMessageId"] != first {
		t.Fatalf("wrong owner or source for proposal: %v", proposal)
	}
	path := base + "/task-plans/" + planID
	rejected := fiveHTTP(t, mux, "POST", path+"/reject", map[string]string{"reason": "稍后决定"}, 200)["plan"].(map[string]any)
	if rejected["status"] != "rejected" {
		t.Fatalf("reject did not durably refuse the proposal: %v", rejected)
	}
	send("发票核验有一个更新，先记录可以吗？", "该跟进事项已被拒绝："+title)
	fiveHTTP(t, mux, "POST", path+"/confirm", nil, 409)
	if sessions := site.scalar(t, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", site.work); sessions != 0 {
		t.Fatalf("an unapproved update created %d child sessions", sessions)
	}
	if tasks := site.scalar(t, "SELECT COUNT(*) FROM tasks"); tasks != 0 {
		t.Fatalf("the rejected plan started %d tasks", tasks)
	}

	authorizedSource := send(grant+"请核对发票金额。", "已交给子会话跟进："+title)
	var selected map[string]any
	for _, row := range followups(site.work) {
		if item := row.(map[string]any); item["sourceMessageId"] == authorizedSource {
			selected = item
		}
	}
	child, _ := selected["childSessionId"].(string)
	task, _ := selected["taskId"].(string)
	if selected["status"] != "active" || child == "" || task == "" {
		t.Fatalf("fresh explicit authorization did not create an independently readable child: %v", selected)
	}
	message := fiveHTTP(t, mux, "GET", "/api/sessions/"+child+"/tasks/"+task, nil, 200)["task"].(map[string]any)
	if message["id"] != task || message["sessionId"] != child || message["title"] != title {
		t.Fatalf("follow-up handoff did not reach the owning child task: %v", message)
	}
	if onChild := followups(child); len(onChild) != 1 || onChild[0].(map[string]any)["sourceMessageId"] != authorizedSource {
		t.Fatalf("child history lost authorization provenance: %v", onChild)
	}
	if onRoot := followups("main"); len(onRoot) != 0 {
		t.Fatalf("a child owner's work leaked to the root history: %v", onRoot)
	}
}

func TestIntegrationI95ProjectionChatWorkflowCancellationStaysVisibleInItsConversation(t *testing.T) {
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n下次再开始。"}})
	site := newFollowupSite(t, model)
	if err := site.chat.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := site.chat.Stop(ctx); err != nil {
			t.Error(err)
		}
	})
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	const request = "可以怎样把供应商交付审查拆成多个任务？"
	input := map[string]string{"sessionId": site.work, "text": request, "clientMutationId": "scheduled-workflow"}
	accepted := fiveHTTP(t, mux, "POST", "/api/chat", input, 202)
	site.chat.wg.Wait()
	workflows := fiveHTTP(t, mux, "GET", "/api/workflows?sessionId="+site.work, nil, 200)["workflows"].([]any)
	if len(workflows) != 1 {
		t.Fatalf("chat did not create one owned workflow: %v", workflows)
	}
	flow := workflows[0].(map[string]any)
	id := flow["id"].(string)
	path := "/api/workflows/" + id
	if flow["sessionId"] != site.work || flow["status"] != "running" || !strings.Contains(loopLast(t, site, site.work).Text, id) {
		t.Fatalf("chat did not show the planned workflow in the owning session: %v", flow)
	}
	fiveHTTP(t, mux, "POST", path+"/pause", nil, 200)
	for _, action := range []string{"cancel", "cancel", "resume"} {
		stopped := fiveHTTP(t, mux, "POST", path+"/"+action, nil, 200)["workflow"].(map[string]any)
		if stopped["id"] != id || stopped["status"] != "cancelled" {
			t.Fatalf("workflow %s replaced a recorded cancellation: %v", action, stopped)
		}
	}
	members := fiveHTTP(t, mux, "GET", path+"/members", nil, 200)["members"].([]any)
	if len(members) != 3 {
		t.Fatalf("cancellation lost the workflow plan and member history: %v", members)
	}
	for _, raw := range members {
		member := raw.(map[string]any)
		if member["sessionId"] != site.work || member["workflowId"] != id || member["status"] != "cancelled" || member["attempt"] != float64(1) {
			t.Fatalf("cancelled workflow started a new member attempt or escaped session: %v", member)
		}
	}
	replay := fiveHTTP(t, mux, "POST", "/api/chat", input, 202)
	if replay["messageId"] != accepted["messageId"] || replay["idempotent"] != true {
		t.Fatalf("resubmission recreated cancelled work: %v", replay)
	}
	if count := site.scalar(t, "SELECT COUNT(*) FROM workflows WHERE session_id=?", site.work); count != 1 {
		t.Fatalf("workflow replay created %d records", count)
	}
	if foreign := fiveHTTP(t, mux, "GET", "/api/workflows?sessionId=main", nil, 200)["workflows"].([]any); len(foreign) != 0 {
		t.Fatalf("child workflow leaked to root view: %v", foreign)
	}
	const cancellation = "工作流已取消，未完成任务不再启动。"
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && site.scalar(t, "SELECT COUNT(*) FROM messages WHERE session_id=? AND workflow_id=? AND text=?", site.work, id, cancellation) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	visible := fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+site.work, nil, 200)["messages"].([]any)
	notices := 0
	for _, raw := range visible {
		message := raw.(map[string]any)
		if message["workflowId"] == id && message["text"] == cancellation {
			notices++
		}
	}
	if notices != 1 || len(model.Requests()) != 0 {
		t.Fatalf("workflow cancellation did not settle one visible notice: notices=%d model=%d", notices, len(model.Requests()))
	}
}

func TestIntegrationI95ProjectionOfflineChatCreatesAndReusesNaturallyNamedChildren(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "1")
	reply := llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已记录。"}}
	site := newFollowupSite(t, llm.NewMockWithScripts(reply, reply, reply))
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.sessions.Register(mux)
	assigned := map[string]string{}
	for _, scenario := range []struct{ input, title string }{
		{"建立子会话 名称是「矿物抽样」", "矿物抽样"},
		{"我有个需求：「配送时效」", "配送时效"},
		{"可以继续说说配送时效吗？", "配送时效"},
	} {
		accepted := fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"text": scenario.input}, 202)
		site.chat.wg.Wait()
		id := accepted["messageId"].(string)
		var child, title string
		if err := site.store.QueryRow(t.Context(), `SELECT s.id,s.title FROM messages m JOIN sessions s ON s.id=m.session_id
			WHERE m.id=? AND s.parent_id='main'`, id).Scan(&child, &title); err != nil || title != scenario.title {
			t.Fatalf("offline input %q assigned to %q (%v), wanted %q", scenario.input, title, err, scenario.title)
		}
		if previous, seen := assigned[title]; seen && previous != child {
			t.Fatalf("offline follow-up created a second conversation for %q", title)
		}
		assigned[title] = child
		messages := fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+child, nil, 200)["messages"].([]any)
		var owned bool
		for _, raw := range messages {
			msg := raw.(map[string]any)
			if msg["id"] == id && msg["routedFrom"] == "main" && msg["routedTo"] == child && msg["text"] == scenario.input {
				owned = true
			}
		}
		if !owned {
			t.Fatalf("offline route did not survive reload: %v", messages)
		}
	}
	if len(assigned) != 2 || site.scalar(t, "SELECT COUNT(*) FROM sessions WHERE parent_id='main'") != 3 ||
		site.scalar(t, "SELECT COUNT(*) FROM messages WHERE session_id='main'") != 0 {
		t.Fatalf("offline routing lost the generated child or duplicated a source in main: %v", assigned)
	}
}
