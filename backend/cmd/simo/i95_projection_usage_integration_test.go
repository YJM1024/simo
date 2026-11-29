package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	coretask "simo/internal/core/task"
	"simo/internal/modules/chat"
	"simo/internal/platform/tokenmeter"
)

func TestIntegrationI95ProjectionModelUsageKeepsChatAndTaskRolesThroughMetricsRecovery(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "0")
	var chatCalls, taskCalls atomic.Int32
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || !request.Stream || !request.Settings.IncludeUsage {
			t.Errorf("usage consumer did not request the local streaming protocol: %v", err)
			w.WriteHeader(400)
			return
		}
		if len(request.Messages) > 0 && strings.HasPrefix(request.Messages[0].Content, "判断用户消息是否已引出") {
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"{}"}}]}`, "[DONE]")
			return
		}
		if len(request.Messages) > 0 && strings.Contains(request.Messages[0].Content, "任务执行器") {
			taskCalls.Add(1)
			i95ModelEvents(w,
				`{"model":"task-usage-fixture","choices":[{"delta":{"content":"任务费用合计 21 元"}}]}`,
				`{"usage":{"prompt_tokens":9,"completion_tokens":3,"completion_tokens_details":{"reasoning_tokens":2}}}`, "[DONE]")
			return
		}
		switch chatCalls.Add(1) {
		case 1:
			i95ModelEvents(w, `{"model":"chat-usage-fixture","choices":[{"delta":{"content":"@@CATEGORY: consultation\n确认今日账本"}}]}`,
				`{"usage":{"prompt_tokens":4,"completion_tokens":6,"total_tokens":10,"completion_tokens_details":{"reasoning_tokens":3}}}`, "[DONE]")
		case 2:
			http.Error(w, "temporary local model window", http.StatusTooManyRequests)
		default:
			i95ModelEvents(w, `{"model":"chat-usage-fixture","choices":[{"delta":{"content":"@@CATEGORY: consultation\n今日报告已重取"}}],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`, "[DONE]")
		}
	}))
	send := func(label, status string) chat.Message {
		t.Helper()
		resp := i95Decode[struct{ MessageID string }](t, i95HTTP(t, site, "POST", "/api/chat", map[string]string{"sessionId": "main", "text": label}, 202))
		var answer chat.Message
		i95Await(t, "message terminal state", func() bool {
			messages := i95Decode[struct{ Messages []chat.Message }](t, i95HTTP(t, site, "GET", "/api/messages?sessionId=main", nil, 200)).Messages
			seen := false
			for _, m := range messages {
				if m.ID == resp.MessageID {
					seen = true
				}
				if seen && m.Role == chat.RoleAgent && m.Status != chat.StatusStreaming {
					answer = m
					return true
				}
			}
			return false
		})
		if answer.Status != status {
			t.Fatalf("turn outcome %q: %+v", label, answer)
		}
		return answer
	}
	first := send("账期是否正常？", chat.StatusDone)
	task := i95StartTask(t, site, "核对本月费用")
	finished := i95ReadTask(t, site, task.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
	if finished.Progress != 100 || finished.Summary != "任务费用合计 21 元" {
		t.Fatalf("model task did not persist coherent result: %+v", finished)
	}
	failed := send("请提供结论？", chat.StatusError)
	reissued := send("请再次给出今日报告？", chat.StatusDone)
	if reissued.ID == failed.ID || taskCalls.Load() != 1 || chatCalls.Load() != 3 {
		t.Fatalf("local provider calls chat=%d task=%d; retry=%+v", chatCalls.Load(), taskCalls.Load(), reissued)
	}
	usage := i95Decode[tokenmeter.Report](t, i95HTTP(t, site, "GET", "/api/usage", nil, 200))
	if usage.Calls != 3 || usage.Total.TotalTokens != 27 || usage.Total.ReasoningTokens != 5 || usage.Total.Estimated ||
		usage.ByRole["secretary"].TotalTokens != 15 || usage.ByRole["task"].TotalTokens != 12 {
		t.Fatalf("completed or failed roles settled usage incorrectly: %+v", usage)
	}
	for id, want := range map[string]int{first.ID: 10, failed.ID: 0, reissued.ID: 5} {
		var got int
		i95Await(t, "turn metric persisted", func() bool {
			return site.db.QueryRow(t.Context(), "SELECT total_tokens FROM turn_metrics WHERE reply_id=?", id).Scan(&got) == nil
		})
		if got != want {
			t.Fatalf("turn record %s returned %d tokens, want %d", id, got, want)
		}
	}

	const metricsRoute = "/api/metrics?range=7d&tz=UTC"
	type summary struct {
		Totals struct{ TotalTokens, ReasoningTokens int }
		Tables struct {
			TokensByModel []struct {
				Model string
				Total int
			}
		}
	}
	metrics := func() summary {
		t.Helper()
		return i95Decode[summary](t, i95HTTP(t, site, "GET", metricsRoute, nil, 200))
	}
	var eventID int64
	var backup string
	if err := site.db.QueryRow(t.Context(), `SELECT id,payload FROM events WHERE type='usage.recorded' AND json_extract(payload,'$.taskId')=?`, task.ID).Scan(&eventID, &backup); err != nil {
		t.Fatalf("task provider usage was never persisted: %v", err)
	}
	initial := metrics()
	if initial.Totals.TotalTokens != 27 || initial.Totals.ReasoningTokens != 5 || len(initial.Tables.TokensByModel) != 2 {
		t.Fatalf("dashboard forgot token events or double counted turn totals: %+v", initial)
	}
	update := func(payload string) {
		t.Helper()
		if err := site.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.Exec("UPDATE events SET payload=? WHERE id=?", payload, eventID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	update("unreadable restored usage")
	rejected := i95HTTP(t, site, "GET", metricsRoute, nil, 500)
	if strings.Contains(string(rejected), `"totals"`) {
		t.Fatalf("dashboard described partial usage as a successful total: %s", rejected)
	}
	update(backup)
	if restored := metrics(); restored.Totals != initial.Totals || len(restored.Tables.TokensByModel) != 2 {
		t.Fatalf("restored metric event returned divergent accounting: %+v", restored)
	}
}
