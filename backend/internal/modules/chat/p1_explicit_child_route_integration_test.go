package chat

import (
	"testing"

	"simo/internal/platform/llm"
)

func TestIntegrationP1OfflineExplicitChildCreationDoesNotReuseAnUnrelatedBranch(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "1")
	site := newFollowupSite(t, llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"已处理。"}}))
	existing, err := site.sessions.Create(t.Context(), "main", "新会话")
	if err != nil {
		t.Fatal(err)
	}
	// A routine continuation legitimately matches the existing child.
	send := func(text string) string {
		t.Helper()
		result := loopHTTP(t, site, map[string]any{"text": text}, 202)
		site.chat.wg.Wait()
		var assigned string
		if err := site.db.QueryRow(t.Context(), "SELECT session_id FROM messages WHERE id=?", result["messageId"]).Scan(&assigned); err != nil {
			t.Fatal(err)
		}
		return assigned
	}
	if assigned := send("新会话继续核对旧记录"); assigned != existing.ID {
		t.Fatalf("the original branch should continue to own its work: %q versus %q", assigned, existing.ID)
	}
	before := site.scalar(t, "SELECT COUNT(*) FROM sessions WHERE parent_id='main'")
	created := send("请帮我新建一个子会话")
	if created == "main" || created == existing.ID {
		t.Fatalf("the explicit create request reused an old session: %q", created)
	}
	row, err := site.sessions.Get(t.Context(), created)
	if err != nil || row.ParentID != "main" || row.Title != "新会话" {
		t.Fatalf("new child did not retain its direct parent and default title: %+v (%v)", row, err)
	}
	for _, nonCommand := range []string{"不要创建子会话，继续当前事项", "请解释「新建一个子会话」这句话"} {
		send(nonCommand)
	}
	if after := site.scalar(t, "SELECT COUNT(*) FROM sessions WHERE parent_id='main'"); after != before+1 {
		t.Fatalf("created %d new children, want exactly one", after-before)
	}
}
