package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

type sol30LLMTransport func(*http.Request) (*http.Response, error)

func (fn sol30LLMTransport) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

type sol30LLMBody struct {
	io.Reader
	closed bool
	bytes  int
}

func (b *sol30LLMBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.bytes += n
	return n, err
}

func (b *sol30LLMBody) Close() error {
	b.closed = true
	return nil
}

type sol30ReaderFunc func([]byte) (int, error)

func (fn sol30ReaderFunc) Read(p []byte) (int, error) { return fn(p) }

func sol30CollectLLM(events <-chan Event) []Event {
	var result []Event
	for event := range events {
		result = append(result, event)
	}
	return result
}

func sol30LLMEventKinds(events []Event) []string {
	kinds := make([]string, 0, len(events))
	for _, event := range events {
		kinds = append(kinds, event.Kind)
	}
	return kinds
}

func TestUnitSol30DeepSeekRequestPreservesToolHistoryAndReasoning(t *testing.T) {
	const fixtureKey = "synthetic-transport-key"
	body := &sol30LLMBody{Reader: strings.NewReader("data: [DONE]\n")}
	original := ToolCall{ID: "read-1", Type: "function", Function: FunctionCall{Name: "read", Arguments: `{"path":"invoice.csv"}`}}
	requests := 0
	provider, err := NewDeepSeek(DeepSeekConfig{
		BaseURL: " https://llm.invalid/v1/// ", APIKey: fixtureKey, Model: " configured-model ", MaxOutputTokens: 900,
		HTTPClient: &http.Client{Transport: sol30LLMTransport(func(req *http.Request) (*http.Response, error) {
			requests++
			if req.Method != http.MethodPost || req.URL.String() != "https://llm.invalid/v1/chat/completions" ||
				req.Header.Get("Content-Type") != "application/json" || req.Header.Get("Accept") != "text/event-stream" || req.Header.Get("Authorization") != "Bearer "+fixtureKey {
				t.Fatal("provider sent an invalid streaming request or omitted credential header")
			}
			payload, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(payload), fixtureKey) {
				t.Fatal("credential was serialized in the chat payload")
			}
			var wire apiRequest
			if err := json.Unmarshal(payload, &wire); err != nil {
				t.Fatal(err)
			}
			if !wire.Stream || !wire.StreamOptions.IncludeUsage || wire.Model != "per-turn-model" || wire.MaxTokens != 640 || wire.Temperature != 0.25 || wire.ReasoningEffort != "high" || wire.Thinking == nil || wire.Thinking.Type != "enabled" {
				t.Fatalf("wire options = %+v", wire)
			}
			if len(wire.Tools) != 1 || wire.Tools[0].Function.Name != "read" || !json.Valid(wire.Tools[0].Function.Parameters) || len(wire.Messages) != 5 {
				t.Fatalf("tools or history lost: %+v", wire)
			}
			user, assistant, previous, run, system := wire.Messages[0], wire.Messages[1], wire.Messages[2], wire.Messages[3], wire.Messages[4]
			if user.ReasoningContent != nil || user.Content != "核验发票" || assistant.ReasoningContent == nil || *assistant.ReasoningContent != ReasoningPlaceholder || len(assistant.ToolCalls) != 1 || assistant.ToolCalls[0] != original {
				t.Fatalf("the user or legacy assistant history changed: %+v %+v", user, assistant)
			}
			if previous.ReasoningContent == nil || *previous.ReasoningContent != "保留原推理片段" || run.ToolCallID != original.ID || run.ReasoningContent != nil || run.Content != "已读取" || system.ReasoningContent == nil || *system.ReasoningContent != "原有附注" {
				t.Fatalf("tool history, reasoning, or tool scope changed: %+v %+v %+v", previous, run, system)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
		})},
	})
	if err != nil || provider.ModelName() != "configured-model" {
		t.Fatalf("configured provider name missing: %v", err)
	}
	events, err := provider.Stream(t.Context(), ChatRequest{
		Model: " per-turn-model ", MaxTokens: 640, Temperature: 0.25, ReasoningEffort: "high", Thinking: &Thinking{Type: "enabled"},
		Messages: []Message{
			{Role: "user", Content: "核验发票"},
			{Role: "assistant", ReasoningContent: " ", ToolCalls: []ToolCall{original}},
			{Role: "assistant", Content: "处理中", ReasoningContent: "保留原推理片段"},
			{Role: "tool", Content: "已读取", ToolCallID: original.ID},
			{Role: "system", ReasoningContent: "原有附注"},
		},
		Tools: []Tool{{Type: "function", Function: FunctionDef{Name: "read", Parameters: json.RawMessage(`{"type":"object"}`)}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := sol30CollectLLM(events)
	if requests != 1 || len(got) != 1 || got[0].Kind != KindDone || !got[0].Done || !body.closed {
		t.Fatalf("request count=%d stream=%+v body closed=%v", requests, got, body.closed)
	}
}

func TestUnitSol30DeepSeekDefaultsAndBoundedHTTPError(t *testing.T) {
	if p, err := NewDeepSeek(DeepSeekConfig{APIKey: " "}); err == nil || p != nil || !strings.Contains(err.Error(), "API key 为空") {
		t.Fatalf("credential validation returned %v", err)
	}
	provider, err := NewDeepSeek(DeepSeekConfig{APIKey: "fixture"})
	if err != nil || provider.ModelName() != "deepseek-flash" || provider.client == nil {
		t.Fatalf("provider defaults unavailable: %v", err)
	}
	upstream := "rate limited " + strings.Repeat("x", 5000) + " end-of-unbounded-body"
	body := &sol30LLMBody{Reader: strings.NewReader(upstream)}
	provider.client = &http.Client{Transport: sol30LLMTransport(func(req *http.Request) (*http.Response, error) {
		var wire apiRequest
		if err := json.NewDecoder(req.Body).Decode(&wire); err != nil {
			t.Fatal(err)
		}
		if wire.Model != "deepseek-flash" || wire.MaxTokens != 2048 || req.URL.String() != "https://api.deepseek.com/chat/completions" {
			t.Fatalf("wrong fallback request: endpoint=%s model=%s tokens=%d", req.URL, wire.Model, wire.MaxTokens)
		}
		return &http.Response{StatusCode: http.StatusTooManyRequests, Body: body}, nil
	})}
	events, err := provider.Stream(t.Context(), ChatRequest{Model: " ", MaxTokens: -1})
	if err == nil || events != nil || !strings.HasPrefix(err.Error(), "模型返回 HTTP 429: rate limited ") || strings.Contains(err.Error(), "end-of-unbounded-body") || !body.closed || body.bytes != 4096 {
		t.Fatalf("did not return bounded HTTP diagnostic: received error=%v read=%d closed=%v", err != nil, body.bytes, body.closed)
	}
}

func TestUnitSol30DeepSeekRejectsBadRequestsAndPropagatesTransportCause(t *testing.T) {
	networkErr := errors.New("transport unavailable")
	for _, tc := range []struct {
		name, base string
		input      ChatRequest
		want       string
		requests   int
	}{
		{"invalid JSON", "https://llm.invalid", ChatRequest{Temperature: math.NaN()}, "序列化模型请求失败", 0},
		{"invalid endpoint", "https://llm.invalid/\x00", ChatRequest{}, "创建模型请求失败", 0},
		{"upstream unavailable", "https://llm.invalid", ChatRequest{}, "请求模型失败", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			provider, err := NewDeepSeek(DeepSeekConfig{APIKey: "fixture", BaseURL: tc.base, HTTPClient: &http.Client{
				Transport: sol30LLMTransport(func(*http.Request) (*http.Response, error) {
					requests++
					return nil, networkErr
				}),
			}})
			if err != nil {
				t.Fatal(err)
			}
			events, err := provider.Stream(t.Context(), tc.input)
			if err == nil || events != nil || !strings.Contains(err.Error(), tc.want) || requests != tc.requests {
				t.Fatalf("requests=%d, stream=%v, error=%v", requests, events, err)
			}
			if requests > 0 && !errors.Is(err, networkErr) {
				t.Fatalf("transport cause lost: %v", err)
			}
		})
	}
}

func TestUnitSol30DeepSeekSSESeparatesTraceMergesToolsAndReconcilesUsage(t *testing.T) {
	chunks := []string{
		": keepalive", "", "event: message",
		`data: {"model":"wire-model","choices":[{"delta":{"reasoning_content":"核对序号","content":"发票","tool_calls":[{"index":3,"id":"lookup","function":{"name":"read","arguments":"{\"path\":"}},{"index":1,"id":"metadata","type":"function","function":{"name":"stat","arguments":"{}"}}]}}]}`,
		`data: {"choices":[{"delta":{"content":"就绪","tool_calls":[{"index":3,"function":{"arguments":"\"q1.csv\"}"}}]},"finish_reason":"tool_calls"}]}`,
		`data: {"choices":[],"usage":{"prompt_tokens":31,"completion_tokens":17,"completion_tokens_details":{"reasoning_tokens":8}}}`,
		"data: [DONE]", `data: {"choices":[{"delta":{"content":"多余"}}]}`,
	}
	body := &sol30LLMBody{Reader: strings.NewReader(strings.Join(chunks, "\n"))}
	out := make(chan Event, 16)
	parseOpenAISSE(t.Context(), body, out, "fallback-model")
	got := sol30CollectLLM(out)
	want := []string{KindReasoning, KindDelta, KindDelta, KindToolCall, KindToolCall, KindUsage, KindDone}
	if !slices.Equal(sol30LLMEventKinds(got), want) || !body.closed {
		t.Fatalf("event kinds=%v body closed=%v, want %v", sol30LLMEventKinds(got), body.closed, want)
	}
	if got[0].ReasoningDelta != "核对序号" || got[0].Delta != "" || got[1].Delta+got[2].Delta != "发票就绪" || got[1].ReasoningDelta != "" {
		t.Fatalf("reasoning and public response were mixed: %+v", got[:3])
	}
	read := ToolCall{ID: "lookup", Type: "function", Function: FunctionCall{Name: "read", Arguments: `{"path":"q1.csv"}`}}
	stat := ToolCall{ID: "metadata", Type: "function", Function: FunctionCall{Name: "stat", Arguments: `{}`}}
	if got[3].ToolCall == nil || *got[3].ToolCall != read || got[4].ToolCall == nil || *got[4].ToolCall != stat {
		t.Fatalf("interleaved tool fragments were lost: %+v %+v", got[3].ToolCall, got[4].ToolCall)
	}
	if got[5].Usage == nil || *got[5].Usage != (Usage{Model: "wire-model", PromptTokens: 31, CompletionTokens: 17, ReasoningTokens: 8, TotalTokens: 48}) || !got[6].Done {
		t.Fatalf("usage or stream terminator changed: %+v %+v", got[5].Usage, got[6])
	}
}

func TestUnitSol30DeepSeekSSEFailureClosesBodyWithoutCompleting(t *testing.T) {
	const valid = "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n"
	broken := errors.New("body interrupted")
	for _, tc := range []struct {
		name, message string
		reader        io.Reader
		cause         error
	}{
		{"bad JSON", "解析模型流失败", strings.NewReader(valid + "data: {\n"), nil},
		{"interrupted body", "读取模型流失败", io.MultiReader(strings.NewReader(valid), sol30ReaderFunc(func([]byte) (int, error) { return 0, broken })), broken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &sol30LLMBody{Reader: tc.reader}
			out := make(chan Event, 4)
			parseOpenAISSE(t.Context(), body, out, "fallback")
			got := sol30CollectLLM(out)
			if !slices.Equal(sol30LLMEventKinds(got), []string{KindDelta, KindError}) || got[0].Delta != "partial" || !body.closed || got[1].Err == nil || !strings.Contains(got[1].Err.Error(), tc.message) {
				t.Fatalf("failure did not retain partial progress and close: %+v closed=%v", got, body.closed)
			}
			if tc.cause != nil && !errors.Is(got[1].Err, tc.cause) {
				t.Errorf("error cause lost: %v", got[1].Err)
			}
		})
	}
}

func TestUnitSol30DeepSeekCancelledConsumerReleasesBodyUnderBackpressure(t *testing.T) {
	for _, tc := range []struct {
		name string
		body io.Reader
	}{
		{"trace", strings.NewReader(`data: {"choices":[{"delta":{"reasoning_content":"queued trace"}}]}`)},
		{"message", strings.NewReader(`data: {"choices":[{"delta":{"content":"queued text"}}]}`)},
		{"tool", strings.NewReader(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"queued","function":{"name":"read"}}]}}]}`)},
		{"usage", strings.NewReader(`data: {"usage":{"total_tokens":15}}`)},
		{"canceled read", sol30ReaderFunc(func([]byte) (int, error) { return 0, context.Canceled })},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				body := &sol30LLMBody{Reader: tc.body}
				out := make(chan Event)
				// With no receiver, cancellation must break the pending send and close both resources.
				parseOpenAISSE(ctx, body, out, "fallback")
				if _, open := <-out; open || !body.closed {
					t.Fatalf("cancelled parser leaked its output or body: bodyClosed=%v", body.closed)
				}
			})
		})
	}
}
