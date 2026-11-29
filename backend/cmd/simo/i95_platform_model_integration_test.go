package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"simo/internal/modules/chat"
	"simo/internal/platform/config"
	platformlog "simo/internal/platform/log"
	"simo/internal/platform/tokenmeter"
)

func i95Decode[T any](t *testing.T, data []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode %q: %v", data, err)
	}
	return out
}

func i95Await(t *testing.T, reason string, ready func() bool) {
	t.Helper()
	i95AwaitWithin(t, reason, 8*time.Second, ready)
}

func i95AwaitWithin(t *testing.T, reason string, limit time.Duration, ready func() bool) {
	t.Helper()
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for !ready() {
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", reason)
		case <-poll.C:
		}
	}
}

type i95ModelMessage struct {
	Role, Content string
	Reasoning     *string `json:"reasoning_content"`
	ToolCallID    string  `json:"tool_call_id"`
}

type i95ModelRequest struct {
	Model    string
	Messages []i95ModelMessage
	Stream   bool
	Settings struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
}

func i95ModelEvents(w http.ResponseWriter, packets ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprint(w, "event: chunk\n: local heartbeat\n\n")
	for _, packet := range packets {
		_, _ = fmt.Fprintf(w, "data: %s\n\n", packet)
		w.(http.Flusher).Flush()
	}
}

func TestIntegrationRunningApplicationUsesRealLocalModelProtocolAndPersistsToolRound(t *testing.T) {
	requests := make(chan i95ModelRequest, 6)
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" ||
			r.Header.Get("Authorization") != "Bearer local-integration-fixture" ||
			r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Accept") != "text/event-stream" {
			t.Errorf("unexpected upstream request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode local model request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(request.Messages) == 2 && strings.HasPrefix(request.Messages[0].Content, "判断用户消息是否已引出") {
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"{}"}}]}`, "[DONE]")
			return
		}
		select {
		case requests <- request:
		default:
			t.Error("unexpected extra model request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch calls.Add(1) {
		case 1:
			i95ModelEvents(w,
				`{"model":"local-upstream","choices":[{"delta":{"reasoning_content":"读取本地凭证","tool_calls":[{"index":0,"id":"receipt-read","type":"function","function":{"name":"read","arguments":"{\"file_path\":"}}]}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"receipt.txt\"}"}}]},"finish_reason":"tool_calls"}]}`,
				`{"usage":{"prompt_tokens":4,"completion_tokens":3,"completion_tokens_details":{"reasoning_tokens":2}}}`,
				"[DONE]")
		case 2:
			i95ModelEvents(w,
				`{"model":"local-upstream","choices":[{"delta":{"reasoning_content":"已核对凭证","content":"@@CATEGORY: consultation\n凭证号 Q-804"}}]}`,
				`{"choices":[{"delta":{"content":"，账目相符。"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":9,"total_tokens":17,"completion_tokens_details":{"reasoning_tokens":1}}}`,
				"[DONE]")
		case 3:
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"@@CATEGORY: consultation\n票据颜色暂不明确。"}}]}`, "[DONE]")
		case 4:
			http.Error(w, "local model rate limit", http.StatusTooManyRequests)
		case 5:
			i95ModelEvents(w, `{"choices":`)
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(model.Close)
	cfg := i95IsolatedConfig(t)
	cfg.ModelMode = config.ModelReal
	cfg.LLM.APIKey, cfg.LLM.BaseURL = "local-integration-fixture", model.URL+"/v1"
	cfg.LLM.Model = "local-receipt-model"
	site := i95OpenSite(t, cfg)
	if err := os.WriteFile(filepath.Join(site.sandbox.Workspace, "receipt.txt"), []byte("Q-804 已审核"), 0600); err != nil {
		t.Fatal(err)
	}
	send := func(prompt, expectedStatus string) chat.Message {
		t.Helper()
		receipt := i95Decode[struct{ MessageID string }](t, i95HTTP(t, site, "POST", "/api/chat",
			map[string]string{"sessionId": "main", "text": prompt}, http.StatusAccepted))
		var reply chat.Message
		i95Await(t, "persisted model reply", func() bool {
			body := i95Decode[struct{ Messages []chat.Message }](t, i95HTTP(t, site, "GET", "/api/messages?sessionId=main", nil, 200))
			seenUser := false
			for _, message := range body.Messages {
				if message.ID == receipt.MessageID {
					seenUser = true
				}
				if seenUser && message.Role == chat.RoleAgent && message.Status != chat.StatusStreaming {
					reply = message
					return true
				}
			}
			return false
		})
		if reply.Status != expectedStatus {
			t.Fatalf("%q returned reply %+v after %d upstream calls", prompt, reply, calls.Load())
		}
		return reply
	}
	first := send("凭证编号是什么？", chat.StatusDone)
	if first.Text != "凭证号 Q-804，账目相符。" {
		t.Fatalf("streamed reply = %q", first.Text)
	}
	var reason string
	if err := site.db.QueryRow(t.Context(), `SELECT reasoning_content FROM messages WHERE id=?`, first.ID).Scan(&reason); err != nil || reason != "已核对凭证" {
		t.Fatalf("saved provider reasoning = %q / %v", reason, err)
	}
	var usage tokenmeter.Report
	i95Await(t, "both round usage entries", func() bool {
		usage = i95Decode[tokenmeter.Report](t, i95HTTP(t, site, "GET", "/api/usage", nil, 200))
		return usage.Calls >= 2
	})
	if usage.Calls != 2 || usage.Total.TotalTokens != 24 || usage.Total.ReasoningTokens != 3 || usage.Total.Estimated {
		t.Fatalf("provider usage = %+v", usage)
	}
	if got := send("这张票据是什么颜色？", chat.StatusDone); !strings.Contains(got.Text, "颜色暂不明确") {
		t.Fatalf("follow-up = %+v", got)
	}
	for _, prompt := range []string{"这个代码是什么意思？", "之前的标题是什么？"} {
		send(prompt, chat.StatusError)
	}
	if calls.Load() != 5 {
		t.Fatalf("issued %d upstream calls, want 5", calls.Load())
	}
	var sawTool, sawReasoning bool
	for i := range 5 {
		request := <-requests
		if request.Model != "local-receipt-model" || !request.Stream || !request.Settings.IncludeUsage {
			t.Errorf("bad stream options in call %d: %+v", i+1, request)
		}
		for _, msg := range request.Messages {
			if i == 1 && msg.Role == "tool" && msg.ToolCallID == "receipt-read" && msg.Content == "Q-804 已审核" {
				sawTool = true
			}
			if i == 2 && msg.Role == "assistant" && msg.Reasoning != nil && *msg.Reasoning == "已核对凭证" {
				sawReasoning = true
			}
		}
	}
	if !sawTool || !sawReasoning {
		t.Fatalf("upstream did not receive the actual tool response and replayed reasoning: %v/%v", sawTool, sawReasoning)
	}
}

func TestIntegrationRunningApplicationRecoversAfterInvalidLocalModelConfiguration(t *testing.T) {
	var calls, classifications, replies atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) == 0 {
			http.Error(w, "invalid test request", http.StatusBadRequest)
			return
		}
		calls.Add(1)
		if strings.HasPrefix(request.Messages[0].Content, "判断用户消息是否") {
			classifications.Add(1)
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"{}"}}]}`, "[DONE]")
			return
		}
		replies.Add(1)
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"核验接口现在可用"}}]}`, "[DONE]")
	}))
	t.Cleanup(model.Close)
	cfg := i95IsolatedConfig(t)
	cfg.ModelMode = config.ModelReal
	cfg.LLM.APIKey, cfg.LLM.BaseURL = "", model.URL
	a, err := buildApp(t.Context(), cfg, platformlog.Discard())
	if a != nil {
		_ = a.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "DeepSeek API key 为空") || calls.Load() != 0 {
		t.Fatalf("real startup accepted a missing local credential: %v / %d requests", err, calls.Load())
	}
	cfg.LLM.APIKey = "local-config-fixture"
	cfg.LLM.BaseURL = model.URL + "/broken%escape"
	bad := i95OpenSite(t, cfg)
	const prompt = "目前核验结果如何？"
	user := i95Decode[struct{ MessageID string }](t, i95HTTP(t, bad, "POST", "/api/chat", map[string]string{
		"sessionId": "main", "text": prompt,
	}, 202)).MessageID
	var failed chat.Message
	i95Await(t, "configuration failure persists on the accepted conversation turn", func() bool {
		for _, message := range i95Decode[struct{ Messages []chat.Message }](t, i95HTTP(t, bad, "GET", "/api/messages?sessionId=main", nil, 200)).Messages {
			if message.Role == chat.RoleAgent && message.Status == chat.StatusError {
				failed = message
				return true
			}
		}
		return false
	})
	if user == "" || failed.ID == "" || calls.Load() != 0 {
		t.Fatalf("invalid model URL lost the accepted message or sent a request: %q / %+v / %d", user, failed, calls.Load())
	}
	bad.Server.Close()
	if err := bad.app.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.LLM.BaseURL = model.URL
	good := i95OpenSite(t, cfg)
	i95HTTP(t, good, "POST", "/api/chat", map[string]string{"sessionId": "main", "text": prompt}, 202)
	i95Await(t, "the new turn obtains its own reply from the corrected local endpoint", func() bool {
		var keptUser, keptFailure, recovered bool
		for _, message := range i95Decode[struct{ Messages []chat.Message }](t, i95HTTP(t, good, "GET", "/api/messages?sessionId=main", nil, 200)).Messages {
			keptUser = keptUser || (message.ID == user && message.Role == chat.RoleUser && message.Text == prompt)
			keptFailure = keptFailure || (message.ID == failed.ID && message.Status == chat.StatusError)
			recovered = recovered || (message.Role == chat.RoleAgent && message.Status == chat.StatusDone && message.Text == "核验接口现在可用")
		}
		return keptUser && keptFailure && recovered
	})
	if calls.Load() != 2 || classifications.Load() != 1 || replies.Load() != 1 {
		t.Fatalf("recovered turn calls = %d total, %d classifications and %d replies", calls.Load(), classifications.Load(), replies.Load())
	}
}
