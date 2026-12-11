package chat

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationP2C0ConversationIsClassifiedWithoutTaskOrBodyLeak(t *testing.T) {
	ctx := context.Background()
	s := newFollowupSite(t, llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n早上好，今天一切顺利。"}}))
	const privateText = "请写一句欢迎词。C0-PRIVATE-38f2"
	accepted := loopHTTP(t, s, map[string]any{"sessionId": s.work, "text": privateText}, 202)
	if stringArg(accepted, "messageId") == "" {
		t.Fatalf("chat request was not accepted: %v", accepted)
	}
	reply := loopLast(t, s, s.work)
	if reply.Role != RoleAgent || reply.Status != StatusDone || !strings.Contains(reply.Text, "早上好") {
		t.Fatalf("normal C0 reply did not finish: %+v", reply)
	}
	rows, err := s.db.Query(ctx, `SELECT payload FROM events WHERE type=? AND json_extract(payload,'$.session_id')=? ORDER BY id`, eventlog.TypeComplexityClassified, s.work)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var payloads []map[string]any
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			t.Fatal(err)
		}
		payloads = append(payloads, payload)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(payloads) != 1 || payloads[0]["complexity"] != "C0" || payloads[0]["step_source"] != "none" {
		t.Fatalf("expected one traceable C0 classification event, got %v", payloads)
	}
	if _, hasPlan := payloads[0]["plan_id"]; hasPlan {
		t.Fatalf("C0 classification unexpectedly created a plan: %v", payloads[0])
	}
	encoded, _ := json.Marshal(payloads[0])
	if strings.Contains(string(encoded), privateText) || strings.Contains(string(encoded), "C0-PRIVATE-38f2") {
		t.Fatalf("classification event stored user message content: %s", encoded)
	}
	if tasks := s.scalar(t, "SELECT COUNT(*) FROM tasks WHERE session_id=?", s.work); tasks != 0 {
		t.Fatalf("C0 conversational turn created %d tasks", tasks)
	}
	if plans := s.scalar(t, "SELECT COUNT(*) FROM task_plans WHERE session_id=?", s.work); plans != 0 {
		t.Fatalf("C0 conversational turn created %d plan rows", plans)
	}
}
