package chat

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionTurnForcedSummaryFailurePreservesCommittedProgress(t *testing.T) {
	const progress = "已核对工作区凭证。"
	const priorRead = "approved total: 52"
	const recoveredText = "连接已恢复，可继续复核凭证。"
	var modelRequests atomic.Int32
	model := i95DecisionModel(t, func(w http.ResponseWriter, request llm.ChatRequest) {
		if strings.HasPrefix(request.Messages[0].Content, "判断用户消息是否已引出") {
			i95DecisionText(w, "{}")
			return
		}
		round := int(modelRequests.Add(1))
		if round <= maxModelSteps {
			delta := map[string]any{
				"tool_calls": []map[string]any{{"index": 0, "id": fmt.Sprintf("read-%d", round), "type": "function",
					"function": map[string]string{"name": "read_file", "arguments": `{"path":"approved-invoice.txt"}`}}},
			}
			if round == 1 {
				delta["content"] = "@@CATEGORY: progress\n" + progress
			}
			i95TurnChunk(w, delta)
			return
		}
		if round == maxModelSteps+1 {
			results := 0
			for _, item := range request.Messages {
				if item.Role == "tool" && item.Content == priorRead {
					results++
				}
			}
			if len(request.Tools) != 0 || results != maxModelSteps {
				t.Errorf("forced summary did not retain completed reads or disable new calls: tools=%d results=%d", len(request.Tools), results)
			}
			http.Error(w, "provider temporarily unavailable", http.StatusBadGateway)
			return
		}
		for _, item := range request.Messages {
			if item.Role == "tool" || (item.Role == "assistant" && strings.Contains(item.Content, progress)) {
				t.Errorf("a new turn inherited work from a failed reply: %+v", item)
			}
		}
		i95DecisionText(w, "@@CATEGORY: consultation\n"+recoveredText)
	})
	site := newFollowupSite(t, model)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	if err := os.WriteFile(filepath.Join(site.chat.sandbox.Workspace, "approved-invoice.txt"), []byte(priorRead), 0600); err != nil {
		t.Fatal(err)
	}
	i95ChatExec(t, site.chat, `CREATE TRIGGER reject_summary_failure_note BEFORE UPDATE OF text ON messages
		WHEN NEW.text LIKE '%工具步数用尽且收尾失败：%' BEGIN SELECT RAISE(ABORT,'cannot persist optional summary note'); END`)
	fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": site.work, "text": "工作区凭证目前登记了多少？"}, 202)
	failed := loopLast(t, site, site.work)
	if failed.Status != StatusError || failed.Text != progress || modelRequests.Load() != maxModelSteps+1 {
		t.Fatalf("unavailable provider or failure note changed committed progress: %+v requests=%d", failed, modelRequests.Load())
	}
	if terminals := site.scalar(t, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=? AND json_extract(payload,'$.status')='error'`, eventlog.TypeReplyDone, failed.ID); terminals != 1 {
		t.Fatalf("failure did not deliver exactly one terminal error: %d", terminals)
	}
	i95ChatExec(t, site.chat, "DROP TRIGGER reject_summary_failure_note")
	fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": site.work, "text": "请重新核对这张凭证的金额。"}, 202)
	recovered := loopLast(t, site, site.work)
	if recovered.ID == failed.ID || recovered.Text != recoveredText || recovered.Status != StatusDone || modelRequests.Load() != maxModelSteps+2 {
		t.Fatalf("the next conversation request did not recover independently: %+v requests=%d", recovered, modelRequests.Load())
	}
}
