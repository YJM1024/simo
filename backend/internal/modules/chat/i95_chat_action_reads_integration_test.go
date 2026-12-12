package chat

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	corememory "simo/internal/core/memory"
	"simo/internal/modules/memory"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ActionMemoryFacadeReadsInstalledMemoryAndTypedResources(t *testing.T) {
	s := newFollowupSite(t, nil)
	m := s.chat
	mux := http.NewServeMux()
	m.Register(mux)
	ctx := t.Context()
	// The frontend can make the same availability probes before memory is enabled.
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/memory.get", map[string]any{"id": "pending-module"}, 404), "NOT_FOUND")
	for _, name := range []string{"memory.entities", "memory.agents", "memory.traverse", "memory.conflicts"} {
		i95ChatItems(t, i95ChatAction(t, mux, name, nil), 0)
	}
	i95ChatItems(t, i95ChatObjectAction(t, mux, "memory.graph", nil)["nodes"], 0)
	i95ChatItems(t, i95ChatObjectAction(t, mux, "memory.pyramid", nil)["nodes"], 0)
	if out := i95ChatObjectAction(t, mux, "memory.search", map[string]any{"q": "release"}); out["items"] != nil {
		t.Fatal(out)
	}

	mem := memory.New(s.store, s.events, m.log)
	if err := s.db.Migrate(ctx, mem.ID(), mem.Migrations()); err != nil {
		t.Fatal(err)
	}
	m.memory = mem
	mem.Register(mux)
	candidate := corememory.Candidate{Scope: corememory.ScopeGlobal, Kind: corememory.KindFact, Key: "release-review-window",
		Content: "Quartz review occurs Monday", Authority: corememory.AuthorityUserConfirmed, Source: corememory.SourceUser}
	accepted, err := mem.Submit(ctx, candidate)
	if err != nil || accepted.Item.ID == "" {
		t.Fatalf("memory service did not persist note: %+v (%v)", accepted, err)
	}
	find := i95ChatObjectAction(t, mux, "memory.search", map[string]any{"q": "Quartz", "limit": 5})
	note := sol30Object(t, i95ChatItems(t, find["items"], 1)[0])
	if note["id"] != accepted.Item.ID || note["content"] != candidate.Content {
		t.Fatal(note)
	}
	get := i95ChatObjectAction(t, mux, "memory.get", map[string]any{"id": accepted.Item.ID})
	if get["id"] != accepted.Item.ID || get["scope"] != corememory.ScopeGlobal {
		t.Fatal(get)
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/memory.get", map[string]any{"id": "old-id"}, 404), "NOT_FOUND")
	scopes := i95ChatItems(t, i95ChatAction(t, mux, "memory.traverse", nil), 1)
	if scope := sol30Object(t, scopes[0]); scope["scope"] != corememory.ScopeGlobal || scope["count"] != float64(1) {
		t.Fatal(scope)
	}

	// The graph and pyramid are persisted by ingestion in normal operation.
	i95ChatExec(t, m, `INSERT INTO entities(id,name,kind,canonical_name,updated_at,created_at)
		VALUES('quartz','Quartz','project','Quartz',10,10),('review','Review','team','Review',10,10),
		('analyst','Analyst','agent','Analyst',10,10)`)
	i95ChatExec(t, m, `INSERT INTO entity_relations(id,from_entity,to_entity,rel_type,source,valid_from,created_at)
		VALUES('quartz-review','quartz','review','about','canonical',10,10)`)
	i95ChatExec(t, m, `INSERT INTO pyramid_nodes(id,entity_id,level,view,text,created_at)
		VALUES('quartz-window','quartz',0,'what_happened','Review occurs Monday',10)`)
	entities := i95ChatItems(t, i95ChatAction(t, mux, "memory.entities", map[string]any{"kind": "project", "q": "Quartz"}), 1)
	if sol30Object(t, entities[0])["id"] != "quartz" {
		t.Fatal(entities)
	}
	agents := i95ChatItems(t, i95ChatAction(t, mux, "memory.agents", nil), 2)
	agentIDs := make(map[string]bool)
	for _, row := range agents {
		info := sol30Object(t, row)
		if info["kind"] != "agent" {
			t.Fatal(info)
		}
		agentIDs[stringArg(info, "id")] = true
	}
	if !agentIDs["analyst"] || !agentIDs["ent-agent-simo"] {
		t.Fatal(agents)
	}
	graph := i95ChatObjectAction(t, mux, "memory.graph", map[string]any{"entityId": "quartz", "depth": 1})
	i95ChatItems(t, graph["nodes"], 2)
	i95ChatItems(t, graph["edges"], 1)
	native := fiveHTTP(t, mux, "GET", "/api/memory/graph?entityId=quartz&depth=1", nil, 200)
	if !reflect.DeepEqual(graph["edges"], native["edges"]) {
		t.Fatalf("action and native graph disagree: %v %v", graph, native)
	}
	pyramid := i95ChatObjectAction(t, mux, "memory.pyramid", map[string]any{"entityId": "quartz", "level": 0})
	node := sol30Object(t, i95ChatItems(t, pyramid["nodes"], 1)[0])
	if node["id"] != "quartz-window" || node["text"] != "Review occurs Monday" {
		t.Fatal(node)
	}
	candidate.Content = "Quartz review occurs Friday"
	conflicted, err := mem.Submit(ctx, candidate)
	if err != nil || conflicted.Outcome != "disputed" || conflicted.ConflictID == "" {
		t.Fatalf("memory service did not persist competing confirmed statement: %+v (%v)", conflicted, err)
	}
	conflict := sol30Object(t, i95ChatItems(t, i95ChatAction(t, mux, "memory.conflicts", nil), 1)[0])
	if conflict["id"] != conflicted.ConflictID || len(i95ChatItems(t, conflict["items"], 2)) != 2 {
		t.Fatal(conflict)
	}
	i95ChatExec(t, m, "ALTER TABLE memory_items RENAME TO temporarily_unreadable_memory_items")
	// Keyed detail reads the public v3 row directly; the legacy list table is
	// not a source for memory.get and may be unavailable during an upgrade.
	if unaffected := i95ChatObjectAction(t, mux, "memory.get", map[string]any{"id": accepted.Item.ID}); unaffected["id"] != accepted.Item.ID {
		t.Fatalf("keyed detail depended on the legacy list table: %v", unaffected)
	}
	i95ChatExec(t, m, "ALTER TABLE memories RENAME TO temporarily_unreadable_memories")
	if failed := fiveHTTP(t, mux, "POST", "/api/actions/memory.get", map[string]any{"id": accepted.Item.ID}, 500); failed["data"] != nil {
		t.Fatal(failed)
	}
	i95ChatExec(t, m, "ALTER TABLE temporarily_unreadable_memories RENAME TO memories")
	i95ChatExec(t, m, "ALTER TABLE temporarily_unreadable_memory_items RENAME TO memory_items")
	if recovered := i95ChatObjectAction(t, mux, "memory.get", map[string]any{"id": accepted.Item.ID}); recovered["id"] != accepted.Item.ID || recovered["scope"] != corememory.ScopeGlobal {
		t.Fatal(recovered)
	}
}

func TestIntegrationI95ActionWorkspaceListingAgreesWithRealDirectoryAndSessionIndex(t *testing.T) {
	m, mux := generationSite(t)
	path := filepath.Join(m.sandbox.Workspace, "briefing.txt")
	if err := os.WriteFile(path, []byte("Verified notes"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(m.sandbox.Workspace, "archive")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	workspace := i95ChatItems(t, i95ChatAction(t, mux, "file.list", nil), 2)
	folder, file := sol30Object(t, workspace[0]), sol30Object(t, workspace[1])
	if folder["name"] != "archive" || folder["isDir"] != true ||
		file["name"] != "briefing.txt" || file["isDir"] != false || file["size"] != float64(len("Verified notes")) {
		t.Fatal(workspace)
	}
	i95ChatItems(t, i95ChatAction(t, mux, "file.list", map[string]any{"sessionId": "main"}), 0)
	i95ChatItems(t, i95ChatAction(t, mux, "file.session-list", map[string]any{"sessionId": "main", "id": "main"}), 0)
}

func TestIntegrationI95ConversationMemoryConfirmationFollowsActualStoreOutcome(t *testing.T) {
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n请核查记忆列表中的保存结果。"}})
	site := newFollowupSite(t, model)
	m, ctx := site.chat, t.Context()
	mux := http.NewServeMux()
	m.Register(mux)
	mem := memory.New(site.store, site.events, m.log)
	if err := site.db.Migrate(ctx, mem.ID(), mem.Migrations()); err != nil {
		t.Fatal(err)
	}
	m.memory = mem
	mem.Register(mux)
	const source = "记住：我喜欢晨间复核。"
	submit := func(input, key string) (string, string) {
		t.Helper()
		response := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": site.work, "text": input, "clientMutationId": key}, 202)
		m.wg.Wait()
		var answer string
		if err := m.store.QueryRow(ctx, "SELECT text FROM messages WHERE session_id=? AND role='agent' AND status='done' ORDER BY sequence DESC LIMIT 1", site.work).Scan(&answer); err != nil {
			t.Fatal(err)
		}
		return answer, stringArg(response, "messageId")
	}
	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_first_memory BEFORE INSERT ON memory_items
		BEGIN SELECT RAISE(ABORT, 'memory store unavailable'); END`)
	if answer, id := submit(source, "store-not-available"); id == "" || answer != "请核查记忆列表中的保存结果。" {
		t.Fatal(answer, id)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM memory_items WHERE key='user:preference'", 0)
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_first_memory")
	if answer, id := submit(source, "store-is-available"); id == "" || answer != "已记住。" {
		t.Fatal(answer, id)
	}
	if answer, id := submit("记住：我喜欢晚间复核。", "replacement-preference"); id == "" || answer != "已更新记忆。" {
		t.Fatal(answer, id)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM memory_items WHERE key='user:preference' AND status='active' AND content='我喜欢晚间复核'", 1)
	if _, err := mem.Submit(ctx, corememory.Candidate{Scope: corememory.ScopeGlobal, Kind: corememory.KindFact, Key: "user:季度复核在周五",
		Content: "季度复核在周一", Authority: corememory.AuthorityUserConfirmed, Source: corememory.SourceUser}); err != nil {
		t.Fatal(err)
	}
	if answer, id := submit("记住：季度复核在周五。", "conflicting-fact"); id == "" || answer != "已记录；检测到语义冲突，两条都保留并在记忆冲突页可见。" {
		t.Fatal(answer, id)
	}
	conflicts := i95ChatItems(t, i95ChatAction(t, mux, "memory.conflicts", nil), 1)
	conflict := sol30Object(t, conflicts[0])
	contents := map[string]bool{}
	for _, raw := range i95ChatItems(t, conflict["items"], 2) {
		item := sol30Object(t, raw)
		contents[stringArg(item, "content")] = true
	}
	if !contents["季度复核在周一"] || !contents["季度复核在周五"] || len(model.Requests()) != 1 {
		t.Fatal(contents)
	}
}
