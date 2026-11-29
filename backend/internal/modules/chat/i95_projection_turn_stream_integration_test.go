package chat

import (
	"encoding/json"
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

func TestIntegrationI95ProjectionTurnHTTPFinalizesAfterToolRoundsWhenReasoningWriteFails(t *testing.T) {
	const original = "approved ledger value: 41"
	const thought = "只用于审计的收尾核对过程"
	const finalText = "实际入账金额为 41 元。"
	var rounds atomic.Int32
	model := i95DecisionModel(t, func(w http.ResponseWriter, request llm.ChatRequest) {
		if strings.HasPrefix(request.Messages[0].Content, "判断用户消息是否已引出") {
			i95DecisionText(w, "{}")
			return
		}
		round := int(rounds.Add(1))
		toolResults := 0
		for _, message := range request.Messages {
			if message.Role == "tool" && message.Content == original {
				toolResults++
			}
		}
		if round <= maxModelSteps {
			if len(request.Tools) == 0 || toolResults != round-1 {
				t.Errorf("round %d lost previous observable tool results, found %d", round, toolResults)
			}
			call := map[string]any{
				"index": 0, "id": fmt.Sprintf("ledger-read-%d", round), "type": "function",
				"function": map[string]string{"name": "read_file", "arguments": `{"path":"ledger.txt"}`},
			}
			delta := map[string]any{"tool_calls": []map[string]any{call}}
			if round == 1 {
				delta["content"] = "已找到本地记录。"
			}
			i95TurnChunk(w, delta)
			return
		}
		if round == maxModelSteps+1 {
			last := request.Messages[len(request.Messages)-1]
			if len(request.Tools) != 0 || toolResults != maxModelSteps || last.Role != "system" || !strings.Contains(last.Content, "不能再调用任何工具") {
				t.Errorf("forced summary lost tool guard or previous results: last=%+v results=%d tools=%d", last, toolResults, len(request.Tools))
			}
			i95TurnChunk(w, map[string]any{
				"content": "@@CATEGORY: progress\n" + finalText, "reasoning_content": thought,
			})
			return
		}
		var history, reasoning string
		for _, message := range request.Messages {
			if message.Role == "assistant" && strings.Contains(message.Content, finalText) {
				history, reasoning = message.Content, message.ReasoningContent
			}
		}
		if !strings.Contains(history, "已找到本地记录。") || reasoning != llm.ReasoningPlaceholder || toolResults != 0 {
			t.Errorf("next turn did not replay only durable history: %q reasoning=%q prior tools=%d", history, reasoning, toolResults)
		}
		i95DecisionText(w, "@@CATEGORY: consultation\n已经按上一轮结果复核。")
	})

	site := newFollowupSite(t, model)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	if err := os.WriteFile(filepath.Join(site.chat.sandbox.Workspace, "ledger.txt"), []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	i95ChatExec(t, site.chat, `CREATE TRIGGER temporarily_lost_reasoning BEFORE UPDATE OF reasoning_content ON messages
		WHEN NEW.reasoning_content='只用于审计的收尾核对过程' BEGIN SELECT RAISE(ABORT,'reasoning unavailable'); END`)
	first := fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": site.work, "text": "账本中已登记的金额是多少？"}, 202)
	reply := loopLast(t, site, site.work)
	if first["messageId"] == "" || reply.Status != StatusDone || reply.Category != CategoryConsultation ||
		reply.Text != "已找到本地记录。"+finalText || reply.ReasoningContent != "" {
		t.Fatalf("optional reasoning failure damaged the committed user reply: %+v", reply)
	}
	if n := site.scalar(t, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", eventlog.TypeTraceReasoning, reply.ID); n != 1 {
		t.Fatalf("model reasoning trace did not persist at its separate boundary: %d", n)
	}
	i95ChatExec(t, site.chat, "DROP TRIGGER temporarily_lost_reasoning")
	fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": site.work, "text": "可以再确认上一轮金额吗？"}, 202)
	next := loopLast(t, site, site.work)
	if next.Status != StatusDone || next.Text != "已经按上一轮结果复核。" || rounds.Load() != maxModelSteps+2 {
		t.Fatalf("the normal turn did not recover after the forced summary: %+v, requests=%d", next, rounds.Load())
	}
	for _, id := range []string{reply.ID, next.ID} {
		if n := site.scalar(t, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", eventlog.TypeReplyDone, id); n != 1 {
			t.Fatalf("reply %s has %d terminal events", id, n)
		}
	}
}

func i95TurnChunk(w http.ResponseWriter, delta map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	data, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"delta": delta}}})
	fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", data)
}

func TestIntegrationI95ProjectionTurnHTTPDisconnectPreservesProgressWithoutReplayingItAsSuccess(t *testing.T) {
	const source = "known invoice total: 17"
	const progress = "已看到原始凭证。"
	const initial = "显示发票凭证目前是否已读？"
	var requests atomic.Int32
	model := i95DecisionModel(t, func(w http.ResponseWriter, request llm.ChatRequest) {
		if strings.HasPrefix(request.Messages[0].Content, "判断用户消息是否已引出") {
			i95DecisionText(w, "{}")
			return
		}
		switch requests.Add(1) {
		case 1:
			call := map[string]any{"index": 0, "id": "confirmed-invoice-read", "type": "function",
				"function": map[string]string{"name": "read_file", "arguments": `{"path":"invoice.txt"}`}}
			i95TurnChunk(w, map[string]any{"tool_calls": []map[string]any{call}})
		case 2:
			found := false
			for _, msg := range request.Messages {
				found = found || (msg.Role == "tool" && msg.ToolCallID == "confirmed-invoice-read" && msg.Content == source)
			}
			if !found {
				t.Error("second stream did not receive the successful local tool result")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			body, _ := json.Marshal("@@CATEGORY: progress\n" + progress)
			partial := fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", body)
			w.Header().Set("Content-Length", fmt.Sprint(len(partial)+100))
			fmt.Fprint(w, partial)
		default:
			found := false
			for _, msg := range request.Messages {
				found = found || (msg.Role == "user" && msg.Content == initial)
				if msg.Role == "tool" || (msg.Role == "assistant" && strings.Contains(msg.Content, progress)) {
					t.Errorf("new request replayed an unfinished operation as conversation history: %+v", msg)
				}
			}
			if !found {
				t.Error("new request lost the prior user input despite the failed answer")
			}
			i95DecisionText(w, "@@CATEGORY: consultation\n连接恢复，可以继续复核。")
		}
	})
	site := newFollowupSite(t, model)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	if err := os.WriteFile(filepath.Join(site.chat.sandbox.Workspace, "invoice.txt"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": site.work, "text": initial}, 202)
	failed := loopLast(t, site, site.work)
	if failed.Status != StatusError || failed.Category != CategoryProgress || !strings.Contains(failed.Text, progress) {
		t.Fatalf("unreadable model stream hid committed progress or reported success: %+v", failed)
	}
	fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": site.work, "text": "连接是否已经恢复？"}, 202)
	resolved := loopLast(t, site, site.work)
	if resolved.ID == failed.ID || resolved.Status != StatusDone || resolved.Text != "连接恢复，可以继续复核。" || requests.Load() != 3 {
		t.Fatalf("connection recovery did not produce a distinct durable reply: %+v", resolved)
	}
	if n := site.scalar(t, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id') IN (?,?)", eventlog.TypeReplyDone, failed.ID, resolved.ID); n != 2 {
		t.Fatalf("failed and recovered replies emitted %d terminal events", n)
	}
}
