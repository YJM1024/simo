package sessions

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"simo/internal/core/eventlog"
	corememory "simo/internal/core/memory"
	"simo/internal/core/module"
	"simo/internal/core/store"
	"simo/internal/modules/chat"
	"simo/internal/modules/memory"
	"simo/internal/modules/tasks"
	"simo/internal/platform/llm"
	"simo/internal/platform/sqlite"
	"simo/internal/platform/tokenmeter"
	"simo/internal/platform/workspace"
)

type i95SessionApp struct {
	db      *sqlite.DB
	journal *eventlog.Logger
	session *Module
	memory  *memory.Module
	tasks   *tasks.Module
	chat    *chat.Module
	policy  *workspace.Policy
	server  *httptest.Server
}

func i95OpenSessions(t *testing.T, home string) *i95SessionApp {
	t.Helper()
	return i95OpenSessionsWithProvider(t, home, nil)
}

func i95OpenSessionsWithProvider(t *testing.T, home string, provider llm.Provider) *i95SessionApp {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(home, "integration.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	policy, err := workspace.New(home, filepath.Join(home, "workspace"), filepath.Join(home, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(db)
	journal := eventlog.New(st)
	t.Cleanup(journal.Close)
	log := slog.New(slog.DiscardHandler)
	mem := memory.New(st, journal, log)
	task := tasks.New(st, journal, log, policy)
	mod := New(st, log, Options{Events: journal, Tasks: task, Memory: mem, Debug: true, Workspace: policy})
	task.SetSessions(mod)
	mem.SetSessionLookup(mod.Get)
	chatModule := chat.New(st, journal, provider, task, tokenmeter.New(), policy, log, chat.Options{
		MockMode: true, Memory: mem, Sessions: mod, Spec: mod, Debug: true,
	})
	mod.SetUnreadSource(chatModule)
	if err := db.Migrate(t.Context(), "core/eventlog", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	for _, entry := range []module.Module{mod, task, mem, chatModule} {
		if err := db.Migrate(t.Context(), entry.ID(), entry.Migrations()); err != nil {
			t.Fatal(err)
		}
		entry.Register(mux)
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return &i95SessionApp{db: db, journal: journal, session: mod, memory: mem, tasks: task, chat: chatModule, policy: policy, server: server}
}

func i95StartModule(t *testing.T, m module.Module) {
	t.Helper()
	if err := m.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := m.Stop(ctx); err != nil {
			t.Errorf("stopping %s: %v", m.ID(), err)
		}
	})
}

func (a *i95SessionApp) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if err := a.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), query, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationI95SessionTreeAndChatHistoryRecoverFromHistoricRootCycle(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	child := a.create(t, "main", "旧项目验收", false)
	a.exec(t, `INSERT INTO messages(id,session_id,role,text,at,status) VALUES
		('root-note','main','user','交付主卷',1,'done'),('child-note',?,'user','交付副卷',2,'done')`, child.ID)
	// A project imported before hierarchy validation can contain a root cycle.
	a.exec(t, `UPDATE sessions SET parent_id=? WHERE id='main'`, child.ID)
	checkTree := func(wantRoots int) {
		t.Helper()
		var result struct {
			Sessions []sessionView
			Tree     []sessionView
		}
		a.request(t, http.MethodGet, "/api/sessions/tree", "", http.StatusOK, &result)
		if len(result.Tree) != wantRoots || len(result.Sessions) != 2 {
			t.Fatalf("historic parent data hid or duplicated a session: %+v", result)
		}
		for _, entry := range result.Sessions {
			if entry.MessageCount != 1 || entry.ID != "main" && entry.ID != child.ID {
				t.Fatalf("tree retained invalid identity or message count: %+v", entry)
			}
		}
		if wantRoots == 1 && (result.Tree[0].ID != "main" || len(result.Tree[0].Children) != 1 ||
			result.Tree[0].Children[0].ID != child.ID || len(result.Tree[0].Children[0].Children) != 0) {
			t.Fatalf("cyclic tree failed to recover a finite root hierarchy: %+v", result.Tree)
		}
	}
	checkTree(1)
	draft := a.create(t, child.ID, "从旧树继续处理", true)
	if second := a.create(t, child.ID, "旧树草稿继续编辑", true); draft.ID != second.ID ||
		i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=?`, draft.ID) != 0 {
		t.Fatalf("cyclic historical ancestry did not converge to one unpersisted draft: %+v / %+v", draft, second)
	}
	path := "/api/messages?sessionId=main&includeChildren=true"
	var history struct{ Messages []chat.Message }
	a.request(t, http.MethodGet, path, "", http.StatusOK, &history)
	if len(history.Messages) != 2 || history.Messages[0].ID != "root-note" || history.Messages[1].ID != "child-note" {
		t.Fatalf("history crossed or repeatedly traversed a cycle: %+v", history)
	}
	a.exec(t, `UPDATE sessions SET parent_id='' WHERE id='main'`)
	a.exec(t, `UPDATE sessions SET parent_id='preupgrade-deleted-parent' WHERE id=?`, child.ID)
	checkTree(2)
	a.request(t, http.MethodGet, path, "", http.StatusOK, &history)
	if len(history.Messages) != 1 || history.Messages[0].ID != "root-note" {
		t.Fatalf("orphan project leaked into main history: %+v", history)
	}
	a.exec(t, `UPDATE sessions SET parent_id='main' WHERE id=?`, child.ID)
	checkTree(1)
}

func TestIntegrationI95ImportedDeepTreeCapsBothNestedViewAndConversationHistory(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	a.exec(t, `WITH RECURSIVE ancestry(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM ancestry WHERE n<36)
		INSERT INTO sessions(id,parent_id,title,created_at,archived)
		SELECT printf('archive-%02d',n),CASE WHEN n=1 THEN 'main' ELSE printf('archive-%02d',n-1) END,
			printf('旧交付项目 %d',n),n,0 FROM ancestry`)
	a.exec(t, `INSERT INTO messages(id,session_id,role,text,at,status) VALUES
		('near','archive-16','user','当前分支近端清单',1,'done'),
		('far','archive-17','user','下一层归档清单',2,'done')`)
	var hierarchy struct{ Tree, Sessions []sessionView }
	a.request(t, http.MethodGet, "/api/sessions/tree", "", http.StatusOK, &hierarchy)
	if len(hierarchy.Tree) != 1 || len(hierarchy.Sessions) != 33 || hierarchy.Sessions[0].ID != "main" ||
		hierarchy.Sessions[32].ID != "archive-32" || len(hierarchy.Sessions[32].Children) != 0 {
		t.Fatalf("legacy hierarchy exceeded the documented safe depth or omitted an allowed ancestor: %+v", hierarchy)
	}
	var all struct{ Sessions []sessionView }
	a.request(t, http.MethodGet, "/api/sessions", "", http.StatusOK, &all)
	if len(all.Sessions) != 37 {
		t.Fatalf("depth-limited tree permanently hid persisted sessions: %d", len(all.Sessions))
	}
	var history struct{ Messages []chat.Message }
	a.request(t, http.MethodGet, "/api/messages?sessionId=main&includeChildren=true", "", http.StatusOK, &history)
	if len(history.Messages) != 1 || history.Messages[0].ID != "near" {
		t.Fatalf("aggregated history exceeded its 16-level scope: %+v", history)
	}
	a.request(t, http.MethodGet, "/api/messages?sessionId=archive-17", "", http.StatusOK, &history)
	if len(history.Messages) != 1 || history.Messages[0].ID != "far" {
		t.Fatalf("the deeper session's own history disappeared: %+v", history)
	}
}

func TestIntegrationI95SessionCountFailureHidesIncompleteListsButKeepsCommittedMetadata(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	child := a.create(t, "main", "收件人复核", false)
	a.exec(t, `INSERT INTO messages(id,session_id,role,text,at,status,internal) VALUES
		('main-evidence','main','user','原始登记内容',1,'done',0),
		('review-evidence',?,'user','对外签收说明',2,'done',0),
		('internal-note',?,'agent','本地处理中间记录',3,'done',1)`, child.ID, child.ID)
	read := func(title string) string {
		t.Helper()
		var result struct{ Sessions []sessionView }
		etag := a.request(t, http.MethodGet, "/api/sessions", "", 200, &result).Get("ETag")
		for _, item := range result.Sessions {
			if item.ID == child.ID && item.Title == title && item.MessageCount == 1 {
				return etag
			}
		}
		t.Fatalf("session cannot read its actual visible messages and metadata: %+v", result)
		return ""
	}
	oldETag := read(child.Title)
	assertUnreadable := func() {
		t.Helper()
		for _, path := range []string{"/api/sessions", "/api/sessions/tree"} {
			var result map[string]any
			headers := a.request(t, http.MethodGet, path, "", 500, &result)
			if result["ok"] != false || result["sessions"] != nil || result["tree"] != nil || headers.Get("ETag") != "" {
				t.Fatalf("an unreadable message count looked like a valid session list: %s %#v", path, result)
			}
		}
	}
	a.exec(t, `ALTER TABLE messages RENAME TO retained_messages;
		CREATE TABLE messages(session_id TEXT, internal INTEGER);
		INSERT INTO messages SELECT session_id,internal FROM retained_messages;
		INSERT INTO messages VALUES(NULL,0)`)
	assertUnreadable()
	a.exec(t, `DROP TABLE messages;
		CREATE TABLE messages(session_id TEXT, saved_visibility TEXT);
		CREATE INDEX recovered_message_count_order ON messages(session_id);
		INSERT INTO messages(session_id,saved_visibility) SELECT session_id,json_object('internal',internal) FROM retained_messages;
		INSERT INTO messages(session_id,saved_visibility) VALUES('zz-unreadable-legacy-session','damaged visibility');
		ALTER TABLE messages ADD COLUMN internal INTEGER AS (json_extract(saved_visibility,'$.internal')) VIRTUAL`)
	assertUnreadable()
	a.exec(t, `DROP TABLE messages; ALTER TABLE retained_messages RENAME TO messages`)
	a.exec(t, `ALTER TABLE messages RENAME COLUMN internal TO retained_visibility`)
	const newTitle = "修复显示名后继续跟进"
	var renamed struct{ Session sessionView }
	a.request(t, http.MethodPatch, "/api/sessions/"+child.ID, `{"title":"`+newTitle+`"}`, 200, &renamed)
	if renamed.Session.ID != child.ID || renamed.Session.Title != newTitle || renamed.Session.MessageCount != 0 ||
		i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=? AND title=?`, child.ID, newTitle) != 1 {
		t.Fatalf("an unavailable display count masked the committed metadata write: %+v", renamed)
	}
	a.exec(t, `ALTER TABLE messages RENAME COLUMN retained_visibility TO internal`)
	if etag := read(newTitle); etag == "" || etag == oldETag || oldETag == "" {
		t.Fatalf("recovering the message count reused the validator from before the metadata update: %s / %s", etag, oldETag)
	}
	if i95RowCount(t, a, `SELECT count(*) FROM messages WHERE session_id=?`, child.ID) != 2 {
		t.Fatal("checking or repairing display counts changed authoritative messages")
	}
}

func (a *i95SessionApp) request(t *testing.T, method, path, body string, status int, out any) http.Header {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), method, a.server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/json")
	response, err := a.server.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != status {
		t.Fatalf("%s %s = %d, want %d. %s", method, path, response.StatusCode, status, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("%s %s response could not decode: %v, %s", method, path, err, raw)
		}
	}
	return response.Header
}

func (a *i95SessionApp) create(t *testing.T, parent, title string, draft bool) Session {
	t.Helper()
	body, err := json.Marshal(map[string]any{"parentId": parent, "title": title, "draft": draft})
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		OK, Draft bool
		Session   Session
	}
	a.request(t, http.MethodPost, "/api/sessions", string(body), http.StatusCreated, &result)
	if !result.OK || result.Draft != draft || result.Session.ID == "" || result.Session.ParentID != parent || result.Session.Title != title {
		t.Fatalf("unexpected session receipt: %+v", result)
	}
	return result.Session
}

func TestIntegrationI95OverviewBuildsFromTaskAndMemoryStoresAndRepairsOldCache(t *testing.T) {
	home := t.TempDir()
	a := i95OpenSessions(t, home)
	active := a.create(t, "main", "报价核查", false)
	outside := a.create(t, "main", "其他报价", false)
	base := "/api/sessions/" + active.ID + "/overview"
	read := func(app *i95SessionApp, path string, refresh bool) Overview {
		t.Helper()
		var envelope struct {
			OK       bool
			Overview Overview
		}
		method := http.MethodGet
		if refresh {
			method = http.MethodPost
			path += "/refresh"
		}
		app.request(t, method, path, "", http.StatusOK, &envelope)
		if !envelope.OK {
			t.Fatal(envelope)
		}
		return envelope.Overview
	}
	initial := read(a, base, false)
	if initial.Version != 0 || initial.Completed == nil || initial.Pending == nil || initial.Timeline == nil || len(initial.Timeline) != 0 {
		t.Fatalf("unwritten overview must expose empty lists: %+v", initial)
	}

	for i := 1; i <= 7; i++ {
		id := fmt.Sprintf("done-%d", i)
		title := fmt.Sprintf("请帮我核查：报价单 %d\n", i)
		if i == 1 {
			title += strings.Repeat("复核", 30)
		}
		a.exec(t, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at) VALUES(?,?,?,'mock','done','{}',?,?)`, id, active.ID, title, i, 50+i)
	}
	for i, task := range []struct{ id, title, status string }{
		{"running", "请核查汇率", "running"}, {"queued", "核查税率", "queued"}, {"pending", "核查盖章", "pending"}, {"failed", "核查签字", "failed"},
	} {
		a.exec(t, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at) VALUES(?,?,?,'mock',?,'{}',?,?)`, task.id, active.ID, task.title, task.status, 60+i, 70+i)
	}
	a.exec(t, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at) VALUES('foreign',?,'外部私有任务','mock','done','{}',900,910)`, outside.ID)
	a.exec(t, `INSERT INTO workflows(id,session_id,title,status,created_at,updated_at) VALUES('workflow',?,'报价归档','done',120,150),('other-flow',?,'外部私有工作流','done',160,170)`, active.ID, outside.ID)
	a.exec(t, `INSERT INTO workflow_events(workflow_id,type,payload,created_at) VALUES('workflow','workflow.created','{}',120),('workflow','workflow.done','{}',150),('other-flow','workflow.done','{}',170)`)
	for _, candidate := range []corememory.Candidate{
		{Content: "报价核查必须复核币种和精度", Scope: "global"},
		{Content: "报价核查的私有折扣不应进入概览", Scope: "domain:session-" + outside.ID},
	} {
		if receipt, err := a.memory.Submit(t.Context(), candidate); err != nil || receipt.Outcome != "accepted" {
			t.Fatalf("prepare real memory evidence: %+v %v", receipt, err)
		}
	}
	for _, status := range []string{"confirmed", "planning", "executing"} {
		a.request(t, http.MethodPost, "/api/debug/spec/transition", fmt.Sprintf(`{"sessionId":%q,"to":%q}`, active.ID, status), http.StatusOK, nil)
	}
	generated := read(a, base, true)
	if generated.Version != 1 || len(generated.Completed) != 6 || generated.Completed[5] != "另有 2 项已完成。" ||
		utf8.RuneCountInString(generated.Completed[0]) > 40 || len(generated.Pending) != 4 ||
		!strings.Contains(generated.Constraints[0], "验收阶段") || !strings.Contains(generated.Current, "11 个任务") ||
		!strings.Contains(generated.Notes, "核查签字") || !strings.Contains(generated.Notes, "复核币种和精度") || strings.Contains(generated.Notes, "私有折扣") {
		t.Fatalf("incorrect scoped overview: %+v", generated)
	}
	if len(generated.Timeline) != 6 || generated.Timeline[4].At != 120 || !strings.Contains(generated.Timeline[4].Text, "工作流推进：报价归档") ||
		generated.Timeline[5].At != 150 || !strings.Contains(generated.Timeline[5].Text, "工作流结束：报价归档") {
		t.Fatalf("workflow history has wrong order or visibility: %+v", generated.Timeline)
	}
	for i, item := range generated.Timeline {
		if utf8.RuneCountInString(item.Text) > 50 || i > 0 && item.At < generated.Timeline[i-1].At {
			t.Fatalf("uncapped or unsorted timeline: %+v", generated.Timeline)
		}
	}
	if cached := read(a, base, false); !reflect.DeepEqual(generated, cached) {
		t.Fatalf("cached read changed output: %+v", cached)
	}
	a.exec(t, `UPDATE session_overviews SET goal='损坏�',completed='已经完成「报价」；其他项',timeline='旧碎片；记录' WHERE session_id=?`, active.ID)
	repaired := read(a, base, false)
	if repaired.Version != 2 || !reflect.DeepEqual(repaired.Completed, generated.Completed) || !reflect.DeepEqual(repaired.Timeline, generated.Timeline) {
		t.Fatalf("old cache should rebuild from persisted task/workflow evidence: %+v", repaired)
	}
	a.exec(t, `CREATE TRIGGER reject_overview BEFORE UPDATE ON session_overviews BEGIN SELECT RAISE(ABORT,'fixture cache write denied'); END`)
	a.request(t, http.MethodPost, base+"/refresh", "", http.StatusInternalServerError, nil)
	if stable := read(a, base, false); !reflect.DeepEqual(repaired, stable) {
		t.Fatalf("failed refresh changed the cached overview: %+v", stable)
	}
	a.exec(t, `DROP TRIGGER reject_overview`)
	archived := a.create(t, "main", "已交付资料", false)
	archivedPath := "/api/sessions/" + archived.ID
	a.request(t, http.MethodPost, archivedPath+"/archive", "", http.StatusOK, nil)
	history := read(a, archivedPath+"/overview", true)
	if !strings.Contains(history.Goal, "已经归档") || !strings.Contains(history.Constraints[0], "只能查看") || len(history.Timeline) != 1 || history.Timeline[0].At != archived.CreatedAt {
		t.Fatalf("archived overview lost its historical read-only state: %+v", history)
	}
	a.request(t, http.MethodGet, "/api/sessions/no-such/overview", "", http.StatusNotFound, nil)
	a.request(t, http.MethodPost, "/api/sessions/no-such/overview/refresh", "", http.StatusNotFound, nil)
	a.server.Close()
	a.journal.Close()
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := i95OpenSessions(t, home)
	if got := read(restarted, base, false); !reflect.DeepEqual(repaired, got) {
		t.Fatalf("cached overview changed after reopening SQLite: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(home, "integration.db")); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationI95OverviewKeepsAvailableHistoryWhenWorkflowArchiveIsUnreadable(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	session := a.create(t, "main", "装箱单复核", false)
	path := "/api/sessions/" + session.ID + "/overview/refresh"
	read := func() Overview {
		t.Helper()
		var response struct{ Overview Overview }
		a.request(t, http.MethodPost, path, "", http.StatusOK, &response)
		return response.Overview
	}
	if _, err := a.memory.Submit(t.Context(), corememory.Candidate{Scope: "global", Content: "装箱单复核请使用签章后的原稿"}); err != nil {
		t.Fatal(err)
	}
	a.exec(t, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at) VALUES
		('finished',?,'取得签章','mock','done','{}',10,0)`, session.ID)
	a.exec(t, `INSERT INTO workflows(id,session_id,title,status,created_at,updated_at) VALUES('batch',?,'验收装箱批次','done',5,20)`, session.ID)
	a.exec(t, `INSERT INTO workflow_events(workflow_id,type,payload,created_at) VALUES
		('batch','workflow.created','{}',5),('batch','workflow.done','{}','unreadable old timestamp')`)
	a.exec(t, `ALTER TABLE workflow_events RENAME TO held_workflow_archive`)
	unavailable := read()
	a.exec(t, `ALTER TABLE held_workflow_archive RENAME TO workflow_events`)
	degraded := read()
	if len(degraded.Completed) != 1 || !strings.Contains(degraded.Completed[0], "取得签章") || len(degraded.Timeline) != 2 ||
		degraded.Timeline[1].At != 10 || !strings.Contains(degraded.Timeline[1].Text, "完成") ||
		!strings.Contains(degraded.Notes, "使用签章后的原稿") || strings.Contains(fmt.Sprint(degraded.Timeline), "装箱批次") ||
		!reflect.DeepEqual(unavailable.Timeline, degraded.Timeline) || unavailable.Notes != degraded.Notes {
		t.Fatalf("invalid workflow added a partial entry or removed healthy task/memory information: %+v", degraded)
	}
	a.exec(t, `UPDATE workflow_events SET created_at=20 WHERE type='workflow.done' AND workflow_id='batch'`)
	recovered := read()
	if recovered.Version <= degraded.Version || len(recovered.Timeline) != 4 || recovered.Timeline[len(recovered.Timeline)-1].At != 20 ||
		!strings.Contains(recovered.Timeline[len(recovered.Timeline)-1].Text, "工作流结束") || recovered.Notes != degraded.Notes {
		t.Fatalf("valid workflow restoration changed unrelated detail or lost the completed batch: %+v", recovered)
	}
	a.exec(t, `UPDATE tasks SET created_at=0,status='interrupted' WHERE id='finished'`)
	a.exec(t, `CREATE TRIGGER reject_overview_version BEFORE UPDATE ON session_overviews
		BEGIN SELECT RAISE(ABORT,'cached overview storage unavailable'); END`)
	var rejected map[string]any
	a.request(t, http.MethodPost, path, "", http.StatusInternalServerError, &rejected)
	if rejected["ok"] != false || rejected["overview"] != nil {
		t.Fatalf("failed cache refresh published an uncommitted overview: %#v", rejected)
	}
	var saved struct{ Overview Overview }
	a.request(t, http.MethodGet, "/api/sessions/"+session.ID+"/overview", "", http.StatusOK, &saved)
	if !reflect.DeepEqual(saved.Overview, recovered) {
		t.Fatalf("failed cache refresh changed the last committed revision: %+v / %+v", recovered, saved.Overview)
	}
	a.exec(t, `DROP TRIGGER reject_overview_version`)
	legacy := read()
	if legacy.Version != recovered.Version+1 || len(legacy.Pending) != 1 || !strings.Contains(legacy.Pending[0], "待确认") || len(legacy.Timeline) != 3 ||
		legacy.Timeline[0].At != 0 || !strings.HasPrefix(legacy.Timeline[0].Text, "未完成：") {
		t.Fatalf("old task without valid clock lost status text or fabricated a timestamp: %+v", legacy)
	}
}

func TestIntegrationI95OverviewPreservesReadableLegacyCacheAndRebuildsCorruptSections(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	session := a.create(t, "main", "复核进度", false)
	const cachedGoal = "上次已保存目标"
	a.exec(t, `INSERT INTO session_overviews(session_id,goal,constraints,current,completed,pending,notes,timeline,version,updated_at)
		VALUES(?,?,'暂不发布；等待财务复核','正在跟进','收集凭证；填写日期','["待财务反馈","  "]','仍有补充材料','开始准备；复核初稿',4,42)`, session.ID, cachedGoal)
	base := "/api/sessions/" + session.ID + "/overview"
	read := func() Overview {
		t.Helper()
		var envelope struct{ Overview Overview }
		a.request(t, http.MethodGet, base, "", 200, &envelope)
		return envelope.Overview
	}
	old := read()
	if old.Goal != cachedGoal || old.Version != 4 || old.UpdatedAt != 42 ||
		!reflect.DeepEqual(old.Completed, []string{"收集凭证。", "填写日期。"}) || !reflect.DeepEqual(old.Pending, []string{"待财务反馈。"}) ||
		!reflect.DeepEqual(old.Timeline, []TimelineItem{{At: 42, Text: "开始准备。"}, {At: 42, Text: "复核初稿。"}}) {
		t.Fatalf("safe historical prose must remain readable without changing its version: %+v", old)
	}
	exact := "完成：" + strings.Repeat("账", 37)
	punctuated := "待办：等待校对，" + strings.Repeat("审", 80)
	a.exec(t, `UPDATE session_overviews SET constraints='',completed=?,pending=?,
		timeline='[{"at":7,"text":""},{"at":8,"text":"交付签收完成！"}]' WHERE session_id=?`,
		fmt.Sprintf("[%q]", exact), fmt.Sprintf("[%q]", punctuated), session.ID)
	bounded := read()
	if bounded.Version != old.Version || !reflect.DeepEqual(bounded.Constraints, []string{}) ||
		!reflect.DeepEqual(bounded.Completed, []string{"完成：" + strings.Repeat("账", 36) + "。"}) ||
		!reflect.DeepEqual(bounded.Pending, []string{"待办：等待校对。"}) ||
		!reflect.DeepEqual(bounded.Timeline, []TimelineItem{{At: 8, Text: "交付签收完成！"}}) {
		t.Fatalf("readable old cache truncated at the wrong punctuation or treated a blank entry as a real event: %+v", bounded)
	}
	for i, fixture := range []struct{ field, broken string }{
		{"constraints", `["旧字�元"]`}, {"completed", `["完成：历史字�元"]`},
		{"pending", `["还需要启动以前的一长串工作"]`}, {"timeline", `[{"at":50,"text":"」历史碎片"}]`},
	} {
		a.exec(t, `UPDATE session_overviews SET `+fixture.field+`=? WHERE session_id=?`, fixture.broken, session.ID)
		got := read()
		if got.Version != 5+i || got.Goal == cachedGoal || len(got.Completed) != 0 || len(got.Pending) != 0 ||
			len(got.Timeline) != 1 || got.Timeline[0].At != session.CreatedAt {
			t.Fatalf("broken %s did not rebuild from the real session: %+v", fixture.field, got)
		}
	}
	a.exec(t, `UPDATE session_overviews SET version='unreadable' WHERE session_id=?`, session.ID)
	a.request(t, http.MethodGet, base, "", http.StatusInternalServerError, nil)
	a.exec(t, `UPDATE session_overviews SET version=9,timeline='' WHERE session_id=?`, session.ID)
	if base := read(); base.Version != 9 || !reflect.DeepEqual(base.Timeline, []TimelineItem{}) {
		t.Fatalf("legacy missing timeline falsely prevented reading the rest of the cache: %+v", base)
	}
}
