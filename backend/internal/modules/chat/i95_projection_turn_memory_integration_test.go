package chat

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	corememory "simo/internal/core/memory"
	"simo/internal/modules/memory"
	"simo/internal/platform/llm"
	platformlog "simo/internal/platform/log"
)

func TestIntegrationI95ProjectionTurnMemoryFitsCompleteCitedItemsInTheModelBudget(t *testing.T) {
	t.Setenv("SIMO_MEMORY_V3", "v2")
	const keyword = "reconcileledger"
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已读取适用的对账记录。"}})
	site := newFollowupSite(t, model)
	mem := memory.New(site.store, site.events, platformlog.Discard())
	if err := site.db.Migrate(t.Context(), mem.ID(), mem.Migrations()); err != nil {
		t.Fatal(err)
	}
	site.chat.memory = mem
	mux := http.NewServeMux()
	site.chat.Register(mux)
	for i, marker := range []string{"USD-summary", "EUR-summary", "JPY-summary"} {
		head := keyword + " " + marker + " "
		content := head + strings.Repeat("x", 400-len(head))
		saved, err := mem.Submit(t.Context(), corememory.Candidate{
			Kind: corememory.KindFact, Scope: corememory.ScopeGlobal, Key: fmt.Sprintf("ledger-%d", i),
			Content: content, Importance: 10 - i, Source: corememory.SourceUser,
			Authority: corememory.AuthorityUserConfirmed,
		})
		if err != nil || saved.Item.Content != content || saved.Item.ID == "" {
			t.Fatalf("could not store a distinct confirmed input: %+v (%v)", saved, err)
		}
	}
	candidates, err := mem.Search(t.Context(), corememory.SearchRequest{
		SessionID: site.work, Query: keyword, Scopes: []string{corememory.ScopeGlobal}, MaxChars: 1200, Limit: 8,
	})
	if err != nil || len(candidates.Items) != 3 {
		t.Fatalf("fixture did not make three readable candidates for chat: %+v (%v)", candidates, err)
	}
	fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": site.work, "text": keyword}, 202)
	if reply := loopLast(t, site, site.work); reply.Status != StatusDone || reply.Text != "已读取适用的对账记录。" {
		t.Fatalf("budgeted recall left an invalid reply: %+v", reply)
	}
	calls := model.Requests()
	if len(calls) != 1 {
		t.Fatalf("budgeted recall sent unexpected model calls: %d", len(calls))
	}
	var block string
	for _, msg := range calls[0].Messages {
		if msg.Role == "system" && strings.HasPrefix(msg.Content, "相关记忆") {
			block = msg.Content
		}
	}
	_, lines, _ := strings.Cut(block, "\n")
	if strings.Count(lines, "[memory:") != 2 || len(lines) > 1200 {
		t.Fatalf("model received incomplete citations or exceeded the recall window: %q", block)
	}
	for _, item := range candidates.Items[:2] {
		wholeLine := fmt.Sprintf("[memory:%s#L%d] %s\n", item.ID, item.Version, item.Content)
		if !strings.Contains(lines, wholeLine) {
			t.Fatalf("chat split or reordered an admitted confirmed memory: %s", item.ID)
		}
	}
	if strings.Contains(lines, candidates.Items[2].ID) {
		t.Fatalf("citation exceeding the complete memory budget was included: %q", lines)
	}
}
