package chat

import (
	"net/http"
	"net/url"
	"testing"

	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionTurnHistoryCapsLargePagesWithoutLosingEarlyMessages(t *testing.T) {
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已保留这条最新消息。"}})
	site := newFollowupSite(t, model)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	// Restore a long prior conversation into the same store the live route reads.
	i95ChatExec(t, site.chat, `WITH RECURSIVE archive(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM archive WHERE n<203)
		INSERT INTO messages(id,session_id,role,text,at,status)
		SELECT printf('archived-%03d',n),?,'user',printf('历史凭证 %03d',n),n,'done' FROM archive`, site.work)
	accepted := fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": site.work, "text": "补充今天的凭证？"}, 202)
	latest := loopLast(t, site, site.work)
	base := "/api/messages?sessionId=" + site.work + "&limit=1000"
	recent := fiveHTTP(t, mux, "GET", base, nil, 200)
	items := recent["messages"].([]any)
	if len(items) != 200 || recent["hasMore"] != true || items[198].(map[string]any)["id"] != accepted["messageId"] ||
		items[199].(map[string]any)["id"] != latest.ID {
		t.Fatalf("clamped page lost the boundary or the latest reply: count=%d metadata=%v", len(items), recent["hasMore"])
	}
	cursor, _ := recent["nextBefore"].(string)
	if cursor != "archived-006" {
		t.Fatalf("clamped page returned the wrong cursor: %q", cursor)
	}
	remaining := fiveHTTP(t, mux, "GET", base+"&before="+url.QueryEscape(cursor), nil, 200)
	old := remaining["messages"].([]any)
	if len(old) != 5 || remaining["hasMore"] != false || old[0].(map[string]any)["id"] != "archived-001" ||
		old[4].(map[string]any)["id"] != "archived-005" {
		t.Fatalf("page after the real cursor lost or duplicated the oldest records: %v", remaining)
	}
}
