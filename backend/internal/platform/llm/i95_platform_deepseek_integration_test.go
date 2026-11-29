package llm_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"simo/internal/platform/llm"
)

func TestIntegrationDeepSeekRelaysRequestDefaultsAndDetectsTruncatedHTTPStream(t *testing.T) {
	var received = make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("wire JSON: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		received <- request
		// Announce the complete fixture length, then complete only the first event.
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Content-Length", "4096")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"started safely\"}}]}\n\n")
		w.(http.Flusher).Flush()
	}))
	t.Cleanup(server.Close)
	provider, err := llm.NewDeepSeek(llm.DeepSeekConfig{APIKey: "local-only-key", BaseURL: server.URL + "/", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	stream, err := provider.Stream(ctx, llm.ChatRequest{Messages: []llm.Message{
		{Role: "system", Content: "Answer briefly.", ReasoningContent: "context already checked"},
		{Role: "assistant", Content: "earlier offline report"},
		{Role: "user", Content: "Read the prior report."},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var first, failure bool
	for next := range stream {
		switch next.Kind {
		case llm.KindDelta:
			first = next.Delta == "started safely"
		case llm.KindError:
			failure = next.Err != nil && strings.Contains(next.Err.Error(), "读取模型流失败")
		case llm.KindDone:
			t.Fatal("a truncated HTTP stream signaled success")
		}
	}
	if !first || !failure || ctx.Err() != nil {
		t.Fatalf("partial data and transport error = %v/%v / %v", first, failure, ctx.Err())
	}
	request := <-received
	items, ok := request["messages"].([]any)
	if request["model"] != provider.ModelName() || provider.ModelName() != "deepseek-flash" || request["max_tokens"] != float64(2048) || !ok || len(items) != 3 {
		t.Fatalf("wire request did not keep provider defaults: %v", request)
	}
	system, ok := items[0].(map[string]any)
	assistant, assistantOK := items[1].(map[string]any)
	if !ok || !assistantOK || system["reasoning_content"] != "context already checked" || assistant["reasoning_content"] != llm.ReasoningPlaceholder {
		t.Fatalf("upstream history compatibility = %v", items)
	}
}

func TestIntegrationDeepSeekCancellationClosesRealUpstreamAndPartialResponse(t *testing.T) {
	closed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"waiting on model\"}}]}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(closed)
	}))
	t.Cleanup(server.Close)
	provider, err := llm.NewDeepSeek(llm.DeepSeekConfig{APIKey: "local-only-key", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	stream, err := provider.Stream(ctx, llm.ChatRequest{Messages: []llm.Message{{Role: "user", Content: "Produce a partial response."}}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-stream:
		if event.Kind != llm.KindDelta || event.Delta != "waiting on model" {
			t.Fatalf("stream did not start: %+v", event)
		}
	case <-ctx.Done():
		t.Fatal("local reply did not start before cancellation")
	}
	cancel()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for stream != nil || closed != nil {
		select {
		case event, open := <-stream:
			if !open {
				stream = nil
			} else if event.Kind == llm.KindDone {
				t.Fatal("cancelled response announced success")
			}
		case <-closed:
			closed = nil
		case <-deadline.C:
			t.Fatal("cancellation left a local HTTP connection or event stream active")
		}
	}
}

func TestIntegrationDeepSeekCancellationDoesNotPublishUnconsumedProviderEffects(t *testing.T) {
	for _, stage := range []struct{ name, frame string }{
		{"reasoning", `{"choices":[{"delta":{"reasoning_content":"queued explanation"}}]}`},
		{"text", `{"choices":[{"delta":{"content":"queued conclusion"}}]}`},
		{"tool", `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"lookup","type":"function","function":{"name":"lookup","arguments":"{}"}}]}}]}`},
		{"usage", `{"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10}}`},
	} {
		t.Run(stage.name, func(t *testing.T) {
			start, stopped := make(chan int), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(stopped)
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
				select {
				case buffer := <-start:
					for i := range buffer {
						fmt.Fprintf(w, `data: {"choices":[{"delta":{"content":"part-%d"}}]}`+"\n\n", i)
					}
					fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", stage.frame)
					w.(http.Flusher).Flush()
				case <-r.Context().Done():
					return
				}
				<-r.Context().Done()
			}))
			t.Cleanup(server.Close)
			provider, err := llm.NewDeepSeek(llm.DeepSeekConfig{APIKey: "local-only-key", BaseURL: server.URL})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			stream, err := provider.Stream(ctx, llm.ChatRequest{Messages: []llm.Message{{Role: "user", Content: "Produce the next part."}}})
			if err != nil {
				t.Fatal(err)
			}
			buffer := cap(stream)
			if buffer < 1 {
				t.Fatal("provider stream has no buffer for partial progress")
			}
			start <- buffer
			poll := time.NewTicker(time.Millisecond)
			defer poll.Stop()
			for len(stream) != buffer {
				select {
				case <-poll.C:
				case <-ctx.Done():
					t.Fatal("local model did not fill the unconsumed event buffer")
				}
			}
			cancel()
			wait := time.NewTimer(3 * time.Second)
			defer wait.Stop()
			select {
			case <-stopped:
			case <-wait.C:
				t.Fatal("consumer cancellation retained the real local socket")
			}
			for i := 0; stream != nil; i++ {
				select {
				case event, open := <-stream:
					if !open {
						if i != buffer {
							t.Fatalf("cancelled stream yielded %d already-buffered events, want %d", i, buffer)
						}
						stream = nil
					} else if event.Kind != llm.KindDelta || event.Delta != fmt.Sprintf("part-%d", i) {
						t.Fatalf("cancelled provider published a new effect: %+v", event)
					}
				case <-wait.C:
					t.Fatal("cancelled provider left an unread stream open")
				}
			}
		})
	}
}
