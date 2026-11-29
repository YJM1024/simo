package sessions

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
)

func TestIntegrationI95ForgetCommandRetractsTheNamedGlobalFact(t *testing.T) {
	t.Setenv("SIMO_MEMORY_V3", "on")
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "0")
	a := i95OpenSessions(t, t.TempDir())
	i95StartModule(t, a.chat)
	first := a.create(t, "main", "运营历史", false)
	second := a.create(t, "main", "独立交接", false)
	stream, unsubscribe := a.journal.Subscribe(t.Context())
	defer unsubscribe()
	send := func(session, text, want string) {
		t.Helper()
		var accepted struct{ MessageID string }
		a.request(t, http.MethodPost, "/api/chat", fmt.Sprintf(`{"sessionId":%q,"text":%q}`, session, text), 202, &accepted)
		if accepted.MessageID == "" {
			t.Fatal("valid command did not publish a user message")
		}
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case event, open := <-stream:
				if !open {
					t.Fatal("chat journal closed before the command completed")
				}
				var reply struct{ ID, SessionID, Status string }
				if event.Type != eventlog.TypeMessageDone || json.Unmarshal(event.Payload, &reply) != nil || reply.SessionID != session {
					continue
				}
				var messages struct {
					Messages []struct{ ID, Role, Text string }
				}
				a.request(t, http.MethodGet, "/api/messages?sessionId="+session, "", 200, &messages)
				for _, message := range messages.Messages {
					if message.ID == reply.ID && message.Role == "agent" && reply.Status == "done" && strings.Contains(message.Text, want) {
						return
					}
				}
				t.Fatalf("command %q did not return %q: %+v", text, want, messages.Messages)
			case <-deadline.C:
				t.Fatalf("command %q did not complete", text)
			}
		}
	}
	const named = "彩色签收单张贴南墙"
	const latest = "纸质登记原件放在资料柜"
	send(first.ID, "记住："+named+"。", "已记住")
	send(second.ID, "记住："+named+"。", "已更新")
	send(second.ID, "记住："+latest+"。", "已记住")
	type saved struct {
		ID, Content, Status, Scope string
		Version                    int
	}
	read := func() map[string]saved {
		t.Helper()
		var result struct{ Items []saved }
		a.request(t, http.MethodGet, "/api/memory/items?type=semantic&status=all", "", 200, &result)
		items := map[string]saved{}
		for _, item := range result.Items {
			if item.Scope != "global" || items[item.Content].ID != "" {
				t.Fatalf("global repeat created a private or duplicate memory: %+v", result.Items)
			}
			items[item.Content] = item
		}
		return items
	}
	before := read()
	if len(before) != 2 || before[named].Status != "active" || before[latest].Status != "active" {
		t.Fatalf("fixture did not preserve two distinct active global records: %+v", before)
	}
	send(first.ID, "忘掉："+named+"。", "已忘掉")
	send(second.ID, "忘掉："+named+"。", "没有找到可忘掉的记忆")
	send(second.ID, "忘掉：不存在的候选。", "没有找到可忘掉的记忆")
	after := read()
	if len(after) != len(before) || after[named].ID != before[named].ID || after[named].Status != "retracted" ||
		after[named].Version != before[named].Version+1 || after[latest] != before[latest] ||
		i95RowCount(t, a, `SELECT count(*) FROM memory_fts_v3 WHERE memory_id=?`, before[named].ID) != 0 {
		t.Fatalf("named or repeated retraction changed the wrong global item: before %+v after %+v", before, after)
	}
}
