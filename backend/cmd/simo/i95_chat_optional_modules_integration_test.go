package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"simo/internal/core/eventlog"
	coresession "simo/internal/core/session"
	"simo/internal/modules/chat"
	"simo/internal/platform/config"
)

func TestIntegrationI95ChatWithOptionalModulesDisabledStillPublishesScopedNativeReplies(t *testing.T) {
	for _, mode := range []struct {
		name, disabled string
		tasks, memory  bool
	}{
		{"without tasks", "tasks", false, true},
		{"without memory", "memory", true, false},
		{"without tasks or memory", "tasks,memory", false, false},
	} {
		t.Run(mode.name, func(t *testing.T) {
			i95VerifyNativeOptionalChat(t, mode.disabled, mode.tasks, mode.memory)
		})
	}
}

func i95VerifyNativeOptionalChat(t *testing.T, disabled string, tasksEnabled, memoryEnabled bool) {
	t.Helper()
	const nativeModel = "local-report-model"
	const otherRequest = "另一个会话的原始报表有什么内容？"
	const planningAnswer = "先讨论核对范围，再确定哪些工作需要安排。"
	const otherAnswer = "原始报表今天已经归档。"
	firstRequest := "请把核对客户资料拆成一个工作流并给出方案。"
	if tasksEnabled {
		firstRequest = "可以查看客户资料的整理记录吗？"
	}
	var requests atomic.Int32
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			i95ModelRequest
			ReasoningEffort string `json:"reasoning_effort"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || len(request.Messages) == 0 {
			t.Errorf("unexpected configured model message: %s %s %v", r.Method, r.URL.Path, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if strings.HasPrefix(request.Messages[0].Content, "判断用户消息是否已引出") {
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"{}"}}]}`, "[DONE]")
			return
		}
		if request.Model != nativeModel || request.ReasoningEffort != "medium" || !request.Stream {
			t.Errorf("incorrect model configuration without optional tasks: model=%q effort=%q stream=%t", request.Model, request.ReasoningEffort, request.Stream)
		}
		requests.Add(1)
		last := request.Messages[len(request.Messages)-1]
		if last.Role != "user" {
			t.Errorf("upstream did not receive the admitted user text: %+v", last)
		}
		var answer string
		switch last.Content {
		case firstRequest:
			answer = planningAnswer
		case otherRequest:
			answer = otherAnswer
			for _, message := range request.Messages {
				if strings.Contains(message.Content, firstRequest) || strings.Contains(message.Content, planningAnswer) {
					t.Errorf("sibling native request contains another conversation: %+v", message)
				}
			}
		default:
			t.Errorf("unexpected native user text %q", last.Content)
		}
		packet, err := json.Marshal(map[string]any{
			"model":   nativeModel,
			"choices": []map[string]any{{"delta": map[string]string{"content": "@@CATEGORY: consultation\n" + answer}}},
			"usage":   map[string]int{"prompt_tokens": 3, "completion_tokens": 5, "total_tokens": 8},
		})
		if err != nil {
			t.Error(err)
			return
		}
		i95ModelEvents(w, string(packet), "[DONE]")
	}))
	t.Cleanup(native.Close)
	t.Setenv("SIMO_REASONING_DEFAULT", "medium")
	cfg := i95IsolatedConfig(t, "-disable-modules="+disabled)
	delete(cfg.LLM.ReasoningByRole, "secretary")
	cfg.ModelMode = config.ModelReal
	cfg.LLM.APIKey, cfg.LLM.BaseURL, cfg.LLM.Model = "local-only", native.URL+"/v1", nativeModel
	site := i95OpenSite(t, cfg)
	checkHealth := func() {
		t.Helper()
		health := i95Decode[struct {
			Ready  bool
			Checks struct {
				DB      string
				Modules []string
			}
		}](t, i95HTTP(t, site, "GET", "/api/health", nil, 200))
		modules := health.Checks.Modules
		if !health.Ready || health.Checks.DB != "ok" || !slices.Contains(modules, "chat") ||
			slices.Contains(modules, "memory") != memoryEnabled || slices.Contains(modules, "tasks") != tasksEnabled {
			t.Fatal(health)
		}
	}
	checkHealth()
	for _, table := range []string{"tasks", "workflows", "task_plans"} {
		var existing int
		if err := site.db.QueryRow(t.Context(), "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&existing); err != nil || (existing == 1) != tasksEnabled {
			t.Fatalf("task schema availability differs from the configured service for %q: %d (%v)", table, existing, err)
		}
	}
	dependent := func(name string, body map[string]string, status int) []byte {
		t.Helper()
		return i95HTTP(t, site, "POST", "/api/actions/"+name, body, status)
	}
	if !tasksEnabled {
		if unavailable := i95Decode[struct{ Error struct{ Code string } }](t, dependent("workflow.get", map[string]string{"id": "planned-review"}, 501)); unavailable.Error.Code != "ACTION_UNSUPPORTED" {
			t.Fatal(unavailable)
		}
		if pending := i95Decode[struct{ Data []any }](t, dependent("workflow.list", map[string]string{"sessionId": "main"}, 200)); pending.Data == nil || len(pending.Data) != 0 {
			t.Fatal(pending)
		}
		if stats := i95Decode[struct{ Error string }](t, i95HTTP(t, site, "GET", "/api/stats?metric=tasks", nil, 500)); stats.Error != "读取统计失败" {
			t.Fatal(stats)
		}
	}
	if !memoryEnabled {
		i95HTTP(t, site, "GET", "/api/memory/items", nil, 404)
		if missing := i95Decode[struct{ Error struct{ Code string } }](t, dependent("memory.get", map[string]string{"id": "a-remembered-note"}, 404)); missing.Error.Code != "NOT_FOUND" {
			t.Fatal(missing)
		}
	}
	for _, input := range []struct{ sessionTitle, question, answer string }{
		{"Workflow discussion", firstRequest, planningAnswer},
		{"Independent report", otherRequest, otherAnswer},
	} {
		created := i95Decode[struct{ Session coresession.Session }](t, i95HTTP(t, site, "POST", "/api/sessions", map[string]string{
			"parentId": "main", "title": input.sessionTitle}, 201)).Session
		if created.ID == "" || created.Title != input.sessionTitle {
			t.Fatal(created)
		}
		if !tasksEnabled {
			i95HTTP(t, site, "GET", "/api/sessions/"+created.ID+"/tasks", nil, 404)
		}
		accepted := i95Decode[struct{ MessageID string }](t, i95HTTP(t, site, "POST", "/api/chat", map[string]string{
			"sessionId": created.ID, "text": input.question, "clientMutationId": "question-" + created.ID}, 202))
		if accepted.MessageID == "" {
			t.Fatal(accepted)
		}
		var reply chat.Message
		var history []chat.Message
		t.Cleanup(func() {
			if t.Failed() {
				t.Logf("conversation %s, accepted message %s, last history %+v", created.ID, accepted.MessageID, history)
			}
		})
		i95Await(t, "terminal reply in session without the optional worker", func() bool {
			history = i95Decode[struct{ Messages []chat.Message }](t, i95HTTP(t, site, "GET", "/api/messages?sessionId="+created.ID, nil, 200)).Messages
			for _, message := range history {
				if message.Role == chat.RoleAgent && message.Status != chat.StatusStreaming {
					reply = message
					return true
				}
			}
			return false
		})
		if len(history) != 2 || reply.SessionID != created.ID || reply.Text != input.answer || reply.Status != chat.StatusDone || reply.Category != chat.CategoryConsultation ||
			!slices.ContainsFunc(history, func(message chat.Message) bool {
				return message.ID == accepted.MessageID && message.Text == input.question
			}) {
			t.Fatal(created, accepted, reply)
		}
		i95Await(t, "durable event and model usage without tasks", func() bool {
			var eventCount, usageCount int
			if err := site.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=? AND json_extract(payload,'$.status')='done'`, eventlog.TypeReplyDone, reply.ID).Scan(&eventCount); err != nil {
				t.Fatal(err)
			}
			if err := site.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM turn_metrics WHERE session_id=? AND reply_id=? AND status='done' AND total_tokens=8 AND model=?`, created.ID, reply.ID, nativeModel).Scan(&usageCount); err != nil {
				t.Fatal(err)
			}
			return eventCount == 1 && usageCount == 1
		})
	}
	if requests.Load() != 2 {
		t.Fatalf("the workspaces produced %d model answers, want one per user request", requests.Load())
	}
	checkHealth()
}
