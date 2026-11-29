package chat

import (
	"context"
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

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionTurnRunningFinalSummaryStopsWithTheService(t *testing.T) {
	holdingSummary := make(chan struct{})
	upstreamStopped := make(chan struct{})
	releaseProvider := make(chan struct{})
	defer close(releaseProvider)
	var requests atomic.Int32
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request llm.ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) == 0 {
			t.Errorf("model did not receive a valid request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if strings.HasPrefix(request.Messages[0].Content, "判断用户消息是否已引出") {
			i95DecisionText(w, "{}")
			return
		}
		n := int(requests.Add(1))
		if n <= maxModelSteps {
			call := map[string]any{"index": 0, "id": fmt.Sprintf("tool-read-%d", n), "type": "function",
				"function": map[string]string{"name": "read_file", "arguments": `{"path":"preserved.txt"}`}}
			i95TurnChunk(w, map[string]any{"tool_calls": []map[string]any{call}})
			return
		}
		if n == maxModelSteps+1 {
			if len(request.Tools) != 0 {
				t.Error("final model call unexpectedly carried tool permissions")
			}
			close(holdingSummary)
			select {
			case <-r.Context().Done():
				close(upstreamStopped)
			case <-releaseProvider:
			}
			return
		}
		i95DecisionText(w, "@@CATEGORY: consultation\n服务恢复，可以继续。")
	}))
	t.Cleanup(local.Close)
	model, err := llm.NewDeepSeek(llm.DeepSeekConfig{BaseURL: local.URL, APIKey: "local-test", HTTPClient: local.Client()})
	if err != nil {
		t.Fatal(err)
	}

	site := newFollowupSite(t, model)
	workspaceFile := filepath.Join(site.chat.sandbox.Workspace, "preserved.txt")
	if err := os.WriteFile(workspaceFile, []byte("original ledger"), 0600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	site.chat.Register(mux)
	start := func() {
		t.Helper()
		if err := site.chat.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	stop := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return site.chat.Stop(ctx)
	}
	start()
	t.Cleanup(func() { _ = stop() })
	admitted := fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": site.work, "text": "原始记录是否已经核对？"}, 202)
	select {
	case <-holdingSummary:
	case <-time.After(4 * time.Second):
		t.Fatal("first request did not reach the final summary")
	}
	if err := stop(); err != nil {
		t.Fatalf("service shutdown did not release the in-flight turn: %v", err)
	}
	select {
	case <-upstreamStopped:
	case <-time.After(3 * time.Second):
		t.Fatal("stopping the app left a live provider request")
	}
	previous := loopLast(t, site, site.work)
	if admitted["messageId"] == "" || previous.Status != StatusRetracted || previous.Text != "" {
		t.Fatalf("closed service advertised an unfinished summary: %+v", previous)
	}
	if n := site.scalar(t, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", eventlog.TypeReplyRetracted, previous.ID); n != 1 {
		t.Fatalf("canceled summary emitted %d retraction events", n)
	}
	start()
	fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": site.work, "text": "现在服务可以继续吗？"}, 202)
	recovered := loopLast(t, site, site.work)
	if recovered.ID == previous.ID || recovered.Text != "服务恢复，可以继续。" || recovered.Status != StatusDone || requests.Load() != maxModelSteps+2 {
		t.Fatalf("reopened service did not produce a separate successful turn: %+v", recovered)
	}
	if original, err := os.ReadFile(workspaceFile); err != nil || string(original) != "original ledger" {
		t.Fatalf("shutdown changed the original local document: %q (%v)", original, err)
	}
}
