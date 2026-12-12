package sessions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/platform/sqlite"
)

func i95RowCount(t *testing.T, a *i95SessionApp, query string, args ...any) int {
	t.Helper()
	var n int
	if err := a.db.QueryRow(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestIntegrationI95DraftMaterializesOnRealChatAndManagementRetainsVisibility(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	i95StartModule(t, a.chat)
	parent := a.create(t, "main", "询价模板", false)
	first := a.create(t, "main", "草稿甲", true)
	draft := a.create(t, parent.ID, "临时沟通", true)
	if first.ID != draft.ID || i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=?`, draft.ID) != 0 {
		t.Fatalf("draft reuse unexpectedly persisted a row: first %+v, repeated %+v", first, draft)
	}
	path := "/api/sessions/" + draft.ID
	var owner map[string]any
	a.request(t, http.MethodGet, path+"/owner", "", http.StatusNotFound, nil)
	a.request(t, http.MethodGet, path+"/spec-projection", "", http.StatusNotFound, nil)
	if i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=?`, draft.ID) != 0 {
		t.Fatal("reading an unmaterialized draft created a spec")
	}
	messageBody := fmt.Sprintf(`{"sessionId":%q,"text":"请解释这份询价模板。","clientMutationId":"draft-first-message"}`, draft.ID)
	parentPath := "/api/sessions/" + parent.ID
	a.request(t, http.MethodPost, parentPath+"/archive", "", http.StatusOK, nil)
	a.request(t, http.MethodPost, "/api/sessions", fmt.Sprintf(`{"parentId":%q,"draft":false}`, parent.ID), http.StatusConflict, nil)
	a.request(t, http.MethodPost, "/api/chat", messageBody, http.StatusConflict, nil)
	if !a.session.IsDraft(t.Context(), draft.ID) || i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=?`, draft.ID) != 0 {
		t.Fatal("draft acquired a persistent session under an archived parent")
	}
	a.request(t, http.MethodPost, parentPath+"/unarchive", "", http.StatusOK, nil)
	a.exec(t, `UPDATE sessions SET archived='unreadable inherited state' WHERE id=?`, parent.ID)
	a.request(t, http.MethodPost, "/api/chat", messageBody, http.StatusInternalServerError, nil)
	if !a.session.IsDraft(t.Context(), draft.ID) || i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=?`, draft.ID) != 0 {
		t.Fatal("the unreadable parent row was treated as a writable parent")
	}
	a.exec(t, `UPDATE sessions SET archived=0 WHERE id=?`, parent.ID)
	a.exec(t, fmt.Sprintf(`CREATE TRIGGER reject_materialized_session BEFORE INSERT ON sessions WHEN NEW.id='%s'
		BEGIN SELECT RAISE(ABORT,'test session storage failure'); END`, draft.ID))
	a.request(t, http.MethodPost, "/api/chat", messageBody, http.StatusInternalServerError, nil)
	if !a.session.IsDraft(t.Context(), draft.ID) || i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=?`, draft.ID) != 0 {
		t.Fatal("partial first-turn failure removed its draft or persisted its spec")
	}
	a.exec(t, `DROP TRIGGER reject_materialized_session`)
	a.exec(t, `CREATE TRIGGER reject_new_spec BEFORE INSERT ON specs WHEN NEW.session_id<>'main' BEGIN SELECT RAISE(ABORT,'test disk write failure'); END`)
	a.request(t, http.MethodPost, "/api/chat", messageBody, http.StatusInternalServerError, nil)
	if !a.session.IsDraft(t.Context(), draft.ID) || i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=?`, draft.ID) != 0 ||
		i95RowCount(t, a, `SELECT count(*) FROM messages WHERE session_id=?`, draft.ID) != 0 {
		t.Fatalf("failed first message partly materialized session %q", draft.ID)
	}
	a.exec(t, `DROP TRIGGER reject_new_spec`)
	frames, unsubscribe := a.journal.Subscribe(t.Context())
	defer unsubscribe()
	var sent struct{ MessageID string }
	a.request(t, http.MethodPost, "/api/chat", messageBody, http.StatusAccepted, &sent)
	if sent.MessageID == "" {
		t.Fatal("missing persisted first message ID")
	}
	wait := time.NewTimer(5 * time.Second)
	defer wait.Stop()
	turnDone := false
	for !turnDone {
		select {
		case frame, ok := <-frames:
			if !ok {
				t.Fatal("event journal closed before reply completion")
			}
			var target struct{ SessionID string }
			turnDone = frame.Type == eventlog.TypeMessageDone && json.Unmarshal(frame.Payload, &target) == nil && target.SessionID == draft.ID
		case <-wait.C:
			t.Fatal("first chat did not publish its durable reply")
		}
	}
	if a.session.IsDraft(t.Context(), draft.ID) || i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=? AND parent_id=?`, draft.ID, parent.ID) != 1 ||
		i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=?`, draft.ID) != 1 {
		t.Fatal("first user message did not commit its session and spec exactly once")
	}
	a.request(t, http.MethodGet, path+"/owner", "", http.StatusOK, &owner)
	if owner["ownerAgentId"] != "simo" || owner["agent"] == nil {
		t.Fatalf("materialized session lost registered agent metadata: %#v", owner)
	}
	var replay struct {
		MessageID  string
		Idempotent bool
	}
	a.request(t, http.MethodPost, "/api/chat", messageBody, http.StatusAccepted, &replay)
	if replay.MessageID != sent.MessageID || !replay.Idempotent || i95RowCount(t, a, `SELECT count(*) FROM messages WHERE session_id=? AND role='user'`, draft.ID) != 1 {
		t.Fatalf("draft retry changed identity or duplicated first user message: %+v", replay)
	}
	a.exec(t, `INSERT INTO messages(id,session_id,role,text,at,status,internal) VALUES('hidden-fixture',?,'agent','system-only note',1,'done',1)`, draft.ID)
	a.request(t, http.MethodPatch, path, `{"title":"往来询价汇总"}`, http.StatusOK, nil)
	a.request(t, http.MethodPatch, path, `{"title":" "}`, http.StatusBadRequest, nil)
	a.request(t, http.MethodPatch, path, `{"title":"`+strings.Repeat("x", 17<<10)+`"}`, http.StatusRequestEntityTooLarge, nil)
	a.request(t, http.MethodPost, path+"/pin", "", http.StatusOK, nil)
	a.request(t, http.MethodPut, path+"/owner", `{"agentId":"agent:quote-owner"}`, http.StatusOK, &owner)
	if owner["ownerAgentId"] != "agent:quote-owner" {
		t.Fatalf("custom owner not persisted: %#v", owner)
	}
	a.request(t, http.MethodPut, path+"/owner", `{"agentId":"not-registered"}`, http.StatusBadRequest, nil)
	a.request(t, http.MethodPut, path+"/owner", `{`, http.StatusBadRequest, nil)
	a.request(t, http.MethodGet, "/api/sessions/missing/owner", "", http.StatusNotFound, nil)
	a.request(t, http.MethodGet, "/api/sessions?pinned=unknown", "", http.StatusBadRequest, nil)
	var results struct{ Sessions []sessionView }
	search := "/api/sessions?pinned=true&q=" + url.QueryEscape(" 询价 ")
	etag := a.request(t, http.MethodGet, search, "", http.StatusOK, &results).Get("ETag")
	if len(results.Sessions) != 1 || results.Sessions[0].ID != draft.ID || !results.Sessions[0].Pinned ||
		results.Sessions[0].MessageCount != 2 || results.Sessions[0].OwnerAgentID != "agent:quote-owner" || etag == "" {
		t.Fatalf("scoped search did not respect counts or ownership: %+v %q", results, etag)
	}
	conditional, err := http.NewRequestWithContext(t.Context(), http.MethodGet, a.server.URL+search, nil)
	if err != nil {
		t.Fatal(err)
	}
	conditional.Header.Set("If-None-Match", "W/"+etag)
	response, err := a.server.Client().Do(conditional)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusNotModified || len(body) != 0 {
		t.Fatalf("unchanged search reply = %d %q %v", response.StatusCode, body, err)
	}
	var tree struct{ Sessions []sessionView }
	a.request(t, http.MethodGet, "/api/sessions/tree", "", http.StatusOK, &tree)
	seen := map[string]bool{}
	for _, value := range tree.Sessions {
		seen[value.ID] = true
		if value.ID == parent.ID && value.MessageCount != 0 || value.ID == draft.ID && value.MessageCount != 2 {
			t.Fatalf("tree counts leaked across scopes or included internal rows: %+v", value)
		}
	}
	if !seen[parent.ID] || !seen[draft.ID] {
		t.Fatalf("tree removed persisted parent or child: %+v", tree)
	}
	a.request(t, http.MethodDelete, path, "", http.StatusForbidden, nil)
	a.request(t, http.MethodPost, "/api/sessions/main/archive", "", http.StatusConflict, nil)
	a.request(t, http.MethodPost, path+"/archive", "", http.StatusOK, nil)
	a.request(t, http.MethodPost, path+"/archive", "", http.StatusOK, nil)
	a.request(t, http.MethodPost, path+"/unpin", "", http.StatusConflict, nil)
	a.request(t, http.MethodPut, path+"/owner", `{"agentId":"simo"}`, http.StatusConflict, nil)
	a.request(t, http.MethodPatch, path, `{"title":"不能改名"}`, http.StatusConflict, nil)
	a.request(t, http.MethodPost, "/api/sessions", fmt.Sprintf(`{"parentId":%q}`, draft.ID), http.StatusConflict, nil)
	a.request(t, http.MethodPost, path+"/unarchive", "", http.StatusOK, nil)
	a.request(t, http.MethodPost, path+"/unpin", "", http.StatusOK, nil)
	a.request(t, http.MethodGet, "/api/sessions?pinned=false&q="+url.QueryEscape("往来询价"), "", http.StatusOK, &results)
	if len(results.Sessions) != 1 || results.Sessions[0].ID != draft.ID || results.Sessions[0].Pinned || results.Sessions[0].Archived != 0 || results.Sessions[0].MessageCount != 2 {
		t.Fatalf("restored session lost transcript or pin state: %+v", results)
	}
}

func TestIntegrationI95DraftAcceptsRecoveredPersistedHistoryWithoutReplacingTheSession(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	i95StartModule(t, a.chat)
	draft := a.create(t, "main", "尚未保存的会话标题", true)
	a.exec(t, `INSERT INTO sessions(id,parent_id,title,created_at,archived,owner_agent_id)
		VALUES(?,'main','已恢复的持久标题',10,'unreadable saved flag','reviewer')`, draft.ID)
	a.exec(t, `INSERT INTO messages(id,session_id,role,text,at,status)
		VALUES('recovered-first-message',?,'user','原存档签收编号',10,'done')`, draft.ID)
	path := "/api/sessions/" + draft.ID
	message := fmt.Sprintf(`{"sessionId":%q,"text":"继续核对当前签收编号。","clientMutationId":"restored-draft"}`, draft.ID)
	a.request(t, http.MethodPost, "/api/chat", message, http.StatusInternalServerError, nil)
	if !a.session.IsDraft(t.Context(), draft.ID) ||
		i95RowCount(t, a, `SELECT count(*) FROM messages WHERE session_id=? AND role='user'`, draft.ID) != 1 {
		t.Fatal("the unreadable saved session replaced its visible local draft or accepted the new message")
	}
	a.exec(t, `UPDATE sessions SET archived=0 WHERE id=?`, draft.ID)
	a.request(t, http.MethodPost, "/api/chat", message, http.StatusAccepted, nil)
	if a.session.IsDraft(t.Context(), draft.ID) ||
		i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=? AND title='已恢复的持久标题' AND created_at=10`, draft.ID) != 1 ||
		i95RowCount(t, a, `SELECT count(*) FROM messages WHERE session_id=? AND role='user'`, draft.ID) != 2 {
		t.Fatal("retry replaced recovered history or failed to use the same durable session")
	}
	var owner struct{ OwnerAgentID string }
	a.request(t, http.MethodGet, path+"/owner", "", 200, &owner)
	if owner.OwnerAgentID != "reviewer" {
		t.Fatalf("stale draft reset the archived owner: %+v", owner)
	}
}

func TestIntegrationI95StartupCleanupRollsBackThenRepairsAndKeepsReferencedSessions(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	keep := a.create(t, "main", "工作流旧会话", false)
	child := a.create(t, keep.ID, "有消息的子会话", false)
	empty := a.create(t, "main", "意外遗留空会话", false)
	missingSpec := a.create(t, "main", "已有任务但旧版缺规格", false)
	a.exec(t, `INSERT INTO workflows(id,session_id,title,status,created_at,updated_at) VALUES('keep-flow',?,'工作流历史','done',1,2)`, keep.ID)
	a.exec(t, `INSERT INTO messages(id,session_id,role,text,at,status) VALUES('keep-message',?,'user','保留对话',1,'done')`, child.ID)
	a.exec(t, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at) VALUES('keep-task',?,'保留任务','mock','done','{}',1,2)`, missingSpec.ID)
	a.exec(t, `DELETE FROM specs WHERE session_id=?`, missingSpec.ID)
	a.exec(t, `INSERT INTO session_overviews(session_id,goal,updated_at) VALUES(?,'空记录',1)`, empty.ID)
	a.exec(t, `INSERT INTO spec_evidence(id,spec_id,session_id,acceptance_key,kind,ref,created_at)
		VALUES('legacy-empty-note',?,?,'archival note','user_confirm','local copy',1)`, "spec-"+empty.ID, empty.ID)
	startup := func() {
		t.Helper()
		if err := a.session.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := a.session.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	assertUnchanged := func() {
		t.Helper()
		if i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=?`, empty.ID) != 1 ||
			i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=?`, empty.ID) != 1 ||
			i95RowCount(t, a, `SELECT count(*) FROM spec_evidence WHERE session_id=?`, empty.ID) != 1 ||
			i95RowCount(t, a, `SELECT count(*) FROM session_overviews WHERE session_id=?`, empty.ID) != 1 {
			t.Fatal("failed startup cleanup exposed partially deleted records")
		}
	}
	a.exec(t, `ALTER TABLE messages RENAME COLUMN session_id TO offline_session`)
	priorMirror, err := a.policy.SpecFile([]string{"main", keep.ID})
	if err != nil {
		t.Fatal(err)
	}
	originalMirror, err := os.ReadFile(priorMirror)
	if err != nil {
		t.Fatal(err)
	}
	const restoredGoal = "引用数据库已恢复的交付目标"
	a.exec(t, `UPDATE specs SET goal=? WHERE session_id=?`, restoredGoal, keep.ID)
	a.exec(t, `ALTER TABLE sessions RENAME COLUMN created_at TO unavailable_creation_date`)
	startup()
	assertUnchanged()
	if kept, err := os.ReadFile(priorMirror); err != nil || string(kept) != string(originalMirror) ||
		i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=? AND goal=?`, keep.ID, restoredGoal) != 1 {
		t.Fatalf("unreadable startup projection changed previous mirror or authoritative spec: %q / %v", kept, err)
	}
	a.exec(t, `ALTER TABLE sessions RENAME COLUMN unavailable_creation_date TO created_at`)
	a.exec(t, `UPDATE sessions SET created_at='old unreadable timestamp' WHERE id=?`, missingSpec.ID)
	startup()
	assertUnchanged()
	if count := i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=?`, missingSpec.ID); count != 0 {
		t.Fatal("boot invented a spec with an unreadable legacy timestamp")
	}
	a.exec(t, `UPDATE sessions SET created_at=? WHERE id=?`, missingSpec.CreatedAt, missingSpec.ID)
	a.exec(t, `ALTER TABLE messages RENAME COLUMN offline_session TO session_id`)
	a.exec(t, `INSERT INTO sessions(id,title,created_at,archived) VALUES(NULL,'未识别旧会话',1,0)`)
	startup()
	assertUnchanged()
	if i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id IS NULL`) != 1 ||
		i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=?`, missingSpec.ID) != 0 {
		t.Fatal("startup cleaned or backfilled without being able to enumerate all historical rows")
	}
	a.exec(t, `DELETE FROM sessions WHERE id IS NULL`)
	a.exec(t, `ALTER TABLE workflows RENAME TO retained_workflow_index;
		CREATE TABLE workflows AS SELECT session_id FROM retained_workflow_index;
		INSERT INTO workflows VALUES(NULL)`)
	startup()
	assertUnchanged()
	a.exec(t, `DROP TABLE workflows; ALTER TABLE retained_workflow_index RENAME TO workflows`)
	a.exec(t, `ALTER TABLE sessions RENAME COLUMN parent_id TO retained_parent_id;
		ALTER TABLE sessions ADD COLUMN parent_id TEXT GENERATED ALWAYS AS (
			CASE WHEN id='`+empty.ID+`' THEN json_extract('damaged archived parent','$.parent') ELSE retained_parent_id END
		) VIRTUAL`)
	startup()
	assertUnchanged()
	a.exec(t, `ALTER TABLE sessions DROP COLUMN parent_id; ALTER TABLE sessions RENAME COLUMN retained_parent_id TO parent_id`)
	for _, table := range []string{"spec_evidence", "sessions"} {
		a.exec(t, fmt.Sprintf(`CREATE TRIGGER reject_session_cleanup BEFORE DELETE ON %s BEGIN SELECT RAISE(ABORT,'fixture retention fault'); END`, table))
		startup()
		assertUnchanged()
		a.exec(t, `DROP TRIGGER reject_session_cleanup`)
	}
	a.exec(t, `ALTER TABLE schedules RENAME TO held_optional_schedule`)
	a.exec(t, `ALTER TABLE spec_transitions RENAME TO held_optional_transitions`)
	i95StartModule(t, a.session)
	for _, query := range []string{`SELECT count(*) FROM sessions WHERE id=?`, `SELECT count(*) FROM specs WHERE session_id=?`, `SELECT count(*) FROM spec_evidence WHERE session_id=?`, `SELECT count(*) FROM session_overviews WHERE session_id=?`} {
		if count := i95RowCount(t, a, query, empty.ID); count != 0 {
			t.Fatalf("startup did not remove empty session view: %s => %d", query, count)
		}
	}
	for _, id := range []string{"main", keep.ID, child.ID, missingSpec.ID} {
		if i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=?`, id) != 1 || i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=?`, id) != 1 {
			t.Fatalf("startup removed referenced session or failed to repair its spec: %s", id)
		}
	}
	mirror, err := a.policy.SpecFile([]string{"main", missingSpec.ID})
	if err != nil {
		t.Fatal(err)
	}
	fields, err := os.ReadFile(mirror)
	if err != nil || !strings.Contains(string(fields), "状态：draft") {
		t.Fatalf("repaired spec was not written to the real workspace: %q, %v", fields, err)
	}
	if repairedMirror, err := os.ReadFile(priorMirror); err != nil || !strings.Contains(string(repairedMirror), restoredGoal) {
		t.Fatalf("healthy boot did not render the committed spec revision after the reader recovered: %q / %v", repairedMirror, err)
	}
	a.exec(t, `ALTER TABLE held_optional_transitions RENAME TO spec_transitions`)
}

func TestIntegrationI95SessionUpgradePreservesOldTreeAndAuditWhenSchemaStepMustRetry(t *testing.T) {
	home := t.TempDir()
	db, err := sqlite.Open(filepath.Join(home, "integration.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	steps := (&Module{}).Migrations()
	if err := db.Migrate(t.Context(), "sessions", steps[:4]); err != nil {
		t.Fatal(err)
	}
	write := func(statement string) {
		t.Helper()
		if err := db.Write(t.Context(), func(tx *sql.Tx) error { _, err := tx.ExecContext(t.Context(), statement); return err }); err != nil {
			t.Fatal(err)
		}
	}
	write(`INSERT INTO sessions(id,title,created_at,archived,parent_id) VALUES('legacy','旧版交付会话',123,0,'main')`)
	write(`INSERT INTO specs(id,session_id,status,version,acceptance_keys,evidence,created_at,updated_at) VALUES('spec-legacy','legacy','confirmed',2,'["manual"]','["manual"]',123,124)`)
	write(`ALTER TABLE sessions ADD COLUMN owner_agent_id TEXT`)
	if err := db.Migrate(t.Context(), "sessions", steps); err == nil {
		t.Fatal("v5 migration silently accepted a preexisting incompatible owner column")
	}
	var columns int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM pragma_table_info('sessions') WHERE name='pinned'`).Scan(&columns); err != nil || columns != 0 {
		t.Fatalf("failed v5 migration left a partial pinned column: %d / %v", columns, err)
	}
	write(`ALTER TABLE sessions DROP COLUMN owner_agent_id`)
	write(`CREATE TABLE spec_evidence(incompatible_old_column TEXT)`)
	if err := db.Migrate(t.Context(), "sessions", steps); err == nil {
		t.Fatal("v6 migration silently lost its legacy evidence")
	}
	if version, err := db.CurrentVersion(t.Context(), "sessions"); err != nil || version != 5 {
		t.Fatalf("failed v6 migration lost the finished independent step: %d / %v", version, err)
	}
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM pragma_table_info('specs') WHERE name='executor_agent_id'`).Scan(&columns); err != nil || columns != 0 {
		t.Fatalf("failed v6 migration left a partial spec schema: %d / %v", columns, err)
	}
	write(`DROP TABLE spec_evidence`)
	if err := db.Migrate(t.Context(), "sessions", steps[:6]); err != nil {
		t.Fatal(err)
	}
	write(`UPDATE specs SET executor_agent_id='agent:simo' WHERE session_id='legacy'`)
	for _, fault := range []struct{ setup, errorMarker, repair string }{
		{`ALTER TABLE specs ADD COLUMN executor_configured INTEGER`, "duplicate column name: executor_configured", `ALTER TABLE specs DROP COLUMN executor_configured`},
		{`CREATE TRIGGER deny_executor_restore BEFORE UPDATE ON specs WHEN NEW.executor_agent_id='agent:simo'
			BEGIN SELECT RAISE(ABORT,'legacy executor snapshot is read-only'); END`, "legacy executor snapshot is read-only", `DROP TRIGGER deny_executor_restore`},
	} {
		write(fault.setup)
		if err := db.Migrate(t.Context(), "sessions", steps); err == nil || !strings.Contains(err.Error(), fault.errorMarker) {
			t.Fatalf("failed restore of explicit executor reported successful upgrade: %v", err)
		}
		if version, err := db.CurrentVersion(t.Context(), "sessions"); err != nil || version != 6 {
			t.Fatalf("failed executor upgrade changed the completed migration version: %d / %v", version, err)
		}
		write(fault.repair)
		if err := db.QueryRow(t.Context(), `SELECT count(*) FROM pragma_table_info('specs') WHERE name='executor_configured'`).Scan(&columns); err != nil || columns != 0 {
			t.Fatalf("failed executor backfill left a partially installed v7 column: %d / %v", columns, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	app := i95OpenSessions(t, home)
	var result struct {
		Spec struct {
			Version         int
			Evidence        []string
			ExecutorAgentID string
		}
	}
	app.request(t, http.MethodGet, "/api/debug/spec?sessionId=legacy", "", http.StatusOK, &result)
	if result.Spec.Version != 2 || len(result.Spec.Evidence) != 1 || result.Spec.Evidence[0] != "manual" || result.Spec.ExecutorAgentID != "agent:simo" ||
		i95RowCount(t, app, `SELECT count(*) FROM spec_evidence WHERE session_id='legacy' AND ref='spec-legacy'`) != 1 ||
		i95RowCount(t, app, `SELECT count(*) FROM specs WHERE session_id='legacy' AND executor_configured=1`) != 1 ||
		i95RowCount(t, app, `SELECT count(*) FROM sessions WHERE id='legacy' AND parent_id='main' AND owner_agent_id='simo'`) != 1 {
		t.Fatalf("completed retry polluted tree or discarded legacy evidence: %+v", result)
	}
}

func TestIntegrationI95FirstSessionUpgradeKeepsHistoricalRootAndBackfillsSpecsAfterRetry(t *testing.T) {
	home := t.TempDir()
	db, err := sqlite.Open(filepath.Join(home, "integration.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	steps := (&Module{}).Migrations()
	if err := db.Migrate(t.Context(), "sessions", steps[:1]); err != nil {
		t.Fatal(err)
	}
	write := func(statement string) {
		t.Helper()
		if err := db.Write(t.Context(), func(tx *sql.Tx) error { _, err := tx.ExecContext(t.Context(), statement); return err }); err != nil {
			t.Fatal(err)
		}
	}
	assertCount := func(query string, want int) {
		t.Helper()
		var count int
		if err := db.QueryRow(t.Context(), query).Scan(&count); err != nil || count != want {
			t.Fatalf("%s: got %d, want %d (%v)", query, count, want, err)
		}
	}
	write(`UPDATE sessions SET title='最初的交付项目' WHERE id='main'`)
	write(`INSERT INTO sessions(id,title,created_at,archived) VALUES('original','旧交付会话',123,0)`)
	write(`ALTER TABLE sessions ADD COLUMN parent_id TEXT NOT NULL DEFAULT 'temporary-recovery-parent'`)
	if err := db.Migrate(t.Context(), "sessions", steps[:2]); err == nil || !strings.Contains(err.Error(), "duplicate column name: parent_id") {
		t.Fatalf("partially restored ancestry was silently accepted as v2: %v", err)
	}
	assertCount(`SELECT count(*) FROM sessions WHERE id='original' AND parent_id='temporary-recovery-parent'`, 1)
	if version, err := db.CurrentVersion(t.Context(), "sessions"); err != nil || version != 1 {
		t.Fatalf("failed ancestry upgrade advanced its schema marker: %d / %v", version, err)
	}
	write(`ALTER TABLE sessions DROP COLUMN parent_id`)
	write(`CREATE TRIGGER block_ownership_upgrade BEFORE UPDATE ON sessions WHEN OLD.id='main' BEGIN SELECT RAISE(ABORT,'legacy session root protected'); END`)
	if err := db.Migrate(t.Context(), "sessions", steps[:3]); err == nil || !strings.Contains(err.Error(), "legacy session root protected") {
		t.Fatalf("migration reported success despite a failed root update: %v", err)
	}
	assertCount(`SELECT count(*) FROM pragma_table_info('sessions') WHERE name='parent_id'`, 0)
	assertCount(`SELECT count(*) FROM sessions WHERE id='original' AND created_at=123`, 1)
	write(`DROP TRIGGER block_ownership_upgrade`)
	write(`CREATE TABLE idx_specs_session(legacy_index_name_collision TEXT)`)
	if err := db.Migrate(t.Context(), "sessions", steps[:3]); err == nil {
		t.Fatal("spec backfill migration accepted a conflicting SQLite object")
	}
	if version, err := db.CurrentVersion(t.Context(), "sessions"); err != nil || version != 2 {
		t.Fatalf("failed backfill did not preserve independently completed v2: %d / %v", version, err)
	}
	assertCount(`SELECT count(*) FROM sqlite_master WHERE name='specs'`, 0)
	write(`DROP TABLE idx_specs_session`)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	app := i95OpenSessions(t, home)
	var result struct{ Sessions []Session }
	app.request(t, http.MethodGet, "/api/sessions", "", http.StatusOK, &result)
	sessions := make(map[string]Session, len(result.Sessions))
	for _, item := range result.Sessions {
		sessions[item.ID] = item
	}
	root, original := sessions["main"], sessions["original"]
	if root.ID != "main" || root.Title != "最初的交付项目" || original.ID != "original" || original.CreatedAt != 123 {
		t.Fatalf("upgrade discarded durable v1 records: %+v / %+v", root, original)
	}
	if count := i95RowCount(t, app, `SELECT count(*) FROM specs WHERE session_id IN ('main','original') AND status='draft' AND version=1`); count != 2 {
		t.Fatalf("upgrade did not backfill both historical specs: %d", count)
	}
	first := app.create(t, "main", "主项目草稿", true)
	other := app.create(t, "original", "独立旧项目草稿", true)
	again := app.create(t, "original", "更新旧项目草稿", true)
	if first.ID == other.ID || other.ID != again.ID ||
		i95RowCount(t, app, `SELECT count(*) FROM sessions WHERE id IN (?,?)`, first.ID, other.ID) != 0 {
		t.Fatalf("historically independent roots shared a draft or persisted it prematurely: %+v / %+v / %+v", first, other, again)
	}
}

func TestIntegrationI95LegacyArchiveRepairsMissingSpecWithoutLosingReadOnlyOnFailure(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	session := a.create(t, "main", "旧版已归档交付", false)
	a.exec(t, `INSERT INTO messages(id,session_id,role,text,at,status) VALUES('retained',?,'user','保留验收历史',1,'done')`, session.ID)
	base := "/api/sessions/" + session.ID
	a.request(t, http.MethodPost, "/api/sessions/missing/archive", "", http.StatusNotFound, nil)
	a.request(t, http.MethodPost, "/api/sessions/missing/unarchive", "", http.StatusNotFound, nil)
	if _, err := a.session.CanArchiveSession(t.Context(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("archive guard attempted to synthesize a spec for an absent session: %v", err)
	}
	a.exec(t, `UPDATE specs SET acceptance_keys='["manual-signoff"]',evidence='["manual-signoff"]',version='damaged version' WHERE session_id=?`, session.ID)
	a.request(t, http.MethodPost, base+"/archive", "", http.StatusInternalServerError, nil)
	a.exec(t, `UPDATE specs SET version=1 WHERE session_id=?`, session.ID)
	if check, err := a.session.CanArchive(t.Context(), "spec-"+session.ID); err != nil || !check.Allowed {
		t.Fatalf("persisted manual evidence did not satisfy the archive gate after repair: %+v / %v", check, err)
	}
	if _, err := a.session.CanArchive(t.Context(), "unknown"); !errors.Is(err, ErrSpecNotFound) {
		t.Fatalf("missing spec did not return its explicit absence: %v", err)
	}
	a.exec(t, `CREATE TRIGGER veto_archive_state BEFORE UPDATE OF archived ON sessions BEGIN SELECT RAISE(ABORT, 'archive storage unavailable'); END`)
	a.request(t, http.MethodPost, base+"/archive", "", http.StatusInternalServerError, nil)
	a.exec(t, `DROP TRIGGER veto_archive_state`)
	if i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=? AND archived=0`, session.ID) != 1 ||
		i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=? AND version=1 AND status='draft' AND evidence='["manual-signoff"]'`, session.ID) != 1 {
		t.Fatal("failed archive state update changed its spec, evidence, or session flag")
	}
	a.exec(t, `UPDATE sessions SET archived=1 WHERE id=?`, session.ID)
	a.exec(t, `ALTER TABLE specs RENAME TO unavailable_specs`)
	if _, err := a.session.CanArchive(t.Context(), "spec-"+session.ID); err == nil || errors.Is(err, ErrSpecNotFound) {
		t.Fatalf("unavailable specs were mistaken for nonexistent specifications: %v", err)
	}
	a.request(t, http.MethodPost, base+"/unarchive", "", http.StatusInternalServerError, nil)
	if i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=? AND archived=1`, session.ID) != 1 {
		t.Fatal("restore left an old session writable without completing its spec update")
	}
	a.exec(t, `ALTER TABLE unavailable_specs RENAME TO specs`)
	a.exec(t, `DELETE FROM specs WHERE session_id=?`, session.ID)
	a.exec(t, `CREATE TRIGGER veto_creation_repair BEFORE INSERT ON specs BEGIN SELECT RAISE(ABORT, 'legacy spec repair denied'); END`)
	if result, err := a.session.CanArchiveSession(t.Context(), session.ID); err == nil || result.Allowed {
		t.Fatalf("unavailable spec repair permitted archiving through the storage port: %+v, %v", result, err)
	}
	a.request(t, http.MethodPost, base+"/unarchive", "", http.StatusInternalServerError, nil)
	a.request(t, http.MethodPost, base+"/archive", "", http.StatusInternalServerError, nil)
	if i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=? AND archived=1`, session.ID) != 1 ||
		i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=?`, session.ID) != 0 ||
		i95RowCount(t, a, `SELECT count(*) FROM messages WHERE session_id=?`, session.ID) != 1 {
		t.Fatal("rejected repair unarchived the old session or changed history")
	}
	a.exec(t, `DROP TRIGGER veto_creation_repair`)
	a.request(t, http.MethodPost, base+"/archive", "", http.StatusOK, nil)
	a.request(t, http.MethodPost, base+"/archive", "", http.StatusOK, nil)
	if i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=? AND version=2 AND status='archived'`, session.ID) != 1 {
		t.Fatal("idempotent archive repair did not create one archived spec")
	}
	a.request(t, http.MethodPost, base+"/unarchive", "", http.StatusOK, nil)
	a.exec(t, `DELETE FROM specs WHERE session_id=?`, session.ID)
	a.request(t, http.MethodPost, base+"/unarchive", "", http.StatusOK, nil)
	if i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=?`, session.ID) != 0 ||
		i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=? AND archived=0`, session.ID) != 1 {
		t.Fatal("no-op restore unexpectedly created a new spec")
	}
	a.exec(t, `CREATE TRIGGER veto_creation_repair BEFORE INSERT ON specs BEGIN SELECT RAISE(ABORT, 'legacy spec repair denied'); END`)
	a.request(t, http.MethodPost, base+"/archive", "", http.StatusInternalServerError, nil)
	if i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=? AND archived=0`, session.ID) != 1 {
		t.Fatal("failed archive repair made the legacy session read-only")
	}
	a.exec(t, `DROP TRIGGER veto_creation_repair`)
	a.request(t, http.MethodPost, base+"/archive", "", http.StatusOK, nil)
	var projection specProjection
	a.request(t, http.MethodGet, base+"/spec-projection", "", http.StatusOK, &projection)
	if projection.Status != "archived" || i95RowCount(t, a, `SELECT count(*) FROM messages WHERE session_id=?`, session.ID) != 1 {
		t.Fatalf("successful archive retry did not restore readable durable history: %+v", projection)
	}
}

func TestIntegrationI95SessionManagementRejectsFailedWritesAndKeepsTheLastValidProjection(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	root := a.create(t, "main", "待审核事项", false)
	const sessionsPath = "/api/sessions"
	base := sessionsPath + "/" + root.ID
	a.request(t, http.MethodPost, sessionsPath, `{"draft":false,"parentId":"missing"}`, http.StatusNotFound, nil)
	a.request(t, http.MethodPost, sessionsPath, `{"parentId":"missing"}`, http.StatusNotFound, nil)
	a.request(t, http.MethodPost, sessionsPath, `{"title":`, http.StatusBadRequest, nil)
	a.request(t, http.MethodPost, sessionsPath, `{"title":"`+strings.Repeat("x", 17<<10)+`"}`, http.StatusRequestEntityTooLarge, nil)
	a.request(t, http.MethodPatch, base, `{"title":`, http.StatusBadRequest, nil)
	before := i95RowCount(t, a, `SELECT count(*) FROM sessions`)
	a.exec(t, `CREATE TRIGGER fail_new_session BEFORE INSERT ON specs BEGIN SELECT RAISE(ABORT, 'new spec unavailable'); END`)
	a.request(t, http.MethodPost, sessionsPath, `{"draft":false}`, http.StatusInternalServerError, nil)
	if count := i95RowCount(t, a, `SELECT count(*) FROM sessions`); count != before {
		t.Fatalf("rejected spec write left a new session: %d -> %d", before, count)
	}
	a.exec(t, `DROP TRIGGER fail_new_session`)
	var created struct{ Session Session }
	a.request(t, http.MethodPost, sessionsPath, `{"draft":false}`, http.StatusCreated, &created)
	if created.Session.ParentID != "main" || created.Session.Title != "子会话" {
		t.Fatalf("failed request changed defaults for the legitimate retry: %+v", created)
	}

	type view struct{ Sessions []sessionView }
	path := sessionsPath + "?q=" + url.QueryEscape(root.Title)
	var original view
	etag := a.request(t, http.MethodGet, path, "", http.StatusOK, &original).Get("ETag")
	if etag == "" || len(original.Sessions) != 1 || original.Sessions[0].ID != root.ID {
		t.Fatalf("no stable initial view for management: %+v", original)
	}
	for _, mutation := range []struct{ name, column, verb, path, body string }{
		{"rename", "title", http.MethodPatch, base, `{"title":"已审核"}`},
		{"pin", "pinned", http.MethodPost, base + "/pin", ""},
		{"owner", "owner_agent_id", http.MethodPut, base + "/owner", `{"agentId":"reviewer"}`},
	} {
		t.Run(mutation.name, func(t *testing.T) {
			a.exec(t, fmt.Sprintf(`CREATE TRIGGER refuse_management BEFORE UPDATE OF %s ON sessions WHEN OLD.id='%s'
				BEGIN SELECT RAISE(ABORT, 'management storage unavailable'); END`, mutation.column, root.ID))
			a.request(t, mutation.verb, mutation.path, mutation.body, http.StatusInternalServerError, nil)
			var retained view
			if sameETag := a.request(t, http.MethodGet, path, "", http.StatusOK, &retained).Get("ETag"); sameETag != etag || !reflect.DeepEqual(retained, original) {
				t.Fatalf("failed %s invalidated a previously successful view: %+v", mutation.name, retained)
			}
			a.exec(t, `DROP TRIGGER refuse_management`)
		})
	}
	a.exec(t, `UPDATE sessions SET archived='unreadable historic flag' WHERE id=?`, root.ID)
	a.request(t, http.MethodGet, path, "", http.StatusInternalServerError, nil)
	a.request(t, http.MethodGet, sessionsPath, "", http.StatusInternalServerError, nil)
	a.request(t, http.MethodPost, base+"/pin", "", http.StatusInternalServerError, nil)
	a.request(t, http.MethodPut, base+"/owner", `{"agentId":"reviewer"}`, http.StatusInternalServerError, nil)
	a.request(t, http.MethodPatch, base, `{"title":"不得提交"}`, http.StatusInternalServerError, nil)
	a.exec(t, `UPDATE sessions SET archived=0 WHERE id=?`, root.ID)
	a.request(t, http.MethodPost, base+"/pin", "", http.StatusOK, nil)
	a.request(t, http.MethodPut, base+"/owner", `{"agentId":"reviewer"}`, http.StatusOK, nil)
	a.request(t, http.MethodPatch, base, `{"title":"已审核"}`, http.StatusOK, nil)
	var updated view
	if changed := a.request(t, http.MethodGet, sessionsPath+"?pinned=true", "", http.StatusOK, &updated).Get("ETag"); changed == etag ||
		len(updated.Sessions) != 1 || updated.Sessions[0].ID != root.ID || updated.Sessions[0].Title != "已审核" ||
		updated.Sessions[0].OwnerAgentID != "reviewer" {
		t.Fatalf("management did not persist after recovery: %+v", updated)
	}
}

func TestIntegrationI95SpecMirrorRecoversFromFilesystemFaultWithoutChangingDatabaseAuthority(t *testing.T) {
	home := t.TempDir()
	a := i95OpenSessions(t, home)
	session := a.create(t, "main", "保留交付会话", false)
	a.exec(t, `INSERT INTO messages(id,session_id,role,text,at,status) VALUES('historical-msg',?,'user','最后一次提交',1,'done')`, session.ID)
	a.exec(t, `UPDATE specs SET goal='保留交付原件' WHERE session_id=?`, session.ID)
	path, err := a.policy.SpecFile([]string{"main", session.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	api := "/api/sessions/" + session.ID
	a.request(t, http.MethodPost, api+"/archive", "", http.StatusOK, nil)
	if count := i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=? AND status='archived' AND goal='保留交付原件'`, session.ID); count != 1 {
		t.Fatal("failed mirror write changed an accepted archive or its goal")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Dir(path)
	if err := os.Remove(directory); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(directory, []byte("同名的手工归档文件"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.request(t, http.MethodPost, api+"/unarchive", "", http.StatusOK, nil)
	a.request(t, http.MethodPost, api+"/archive", "", http.StatusOK, nil)
	blocker, err := os.ReadFile(directory)
	if err != nil || string(blocker) != "同名的手工归档文件" ||
		i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=? AND status='archived' AND goal='保留交付原件'`, session.ID) != 1 {
		t.Fatalf("unavailable mirror directory removed local data or changed accepted archive: %q / %v", blocker, err)
	}
	if err := os.Remove(directory); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("人工改写不能覆盖权威状态"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.server.Close()
	a.journal.Close()
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := i95OpenSessions(t, home)
	i95StartModule(t, restarted.session)
	contents, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(contents), "状态：archived") || !strings.Contains(string(contents), "保留交付原件") || strings.Contains(string(contents), "人工改写") {
		t.Fatalf("restart did not repair stale mirror from persistent spec: %q / %v", contents, err)
	}
	var restored specProjection
	restarted.request(t, http.MethodGet, api+"/spec-projection", "", http.StatusOK, &restored)
	if restored.Status != "archived" || restored.Goal == nil || restored.Goal.Text != "保留交付原件" {
		t.Fatalf("restarted projection lost archived authority: %+v", restored)
	}
}

func TestIntegrationP1SessionRenameRejectsDescendantAsParentWithoutChangingTitleOrTree(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	parent := a.create(t, "main", "原父级", false)
	child := a.create(t, parent.ID, "第二层", false)
	leaf := a.create(t, child.ID, "第三层", false)
	type treeResponse struct{ Tree []sessionView }
	const treePath = "/api/sessions/tree"
	var initial treeResponse
	a.request(t, http.MethodGet, treePath, "", http.StatusOK, &initial)
	etag := a.request(t, http.MethodGet, "/api/sessions", "", http.StatusOK, nil).Get("ETag")
	if etag == "" || len(initial.Tree) != 1 || len(initial.Tree[0].Children) != 1 {
		t.Fatalf("expected a persisted three-level branch: %+v", initial)
	}
	var denied sol30SessionError
	base := "/api/sessions/" + parent.ID
	// A valid different title ensures the request reaches the parent policy.
	a.request(t, http.MethodPatch, base, fmt.Sprintf(`{"title":"不能一起写入","parentId":%q}`, leaf.ID), http.StatusBadRequest, &denied)
	if denied.Code != "session_parent_immutable" {
		t.Fatalf("reparent rejection lacks its stable code: %+v", denied)
	}
	var unchanged treeResponse
	a.request(t, http.MethodGet, treePath, "", http.StatusOK, &unchanged)
	if measured := a.request(t, http.MethodGet, "/api/sessions", "", http.StatusOK, nil).Get("ETag"); measured != etag || !reflect.DeepEqual(unchanged, initial) {
		t.Fatalf("rejected reparenting changed the authoritative tree: %+v", unchanged)
	}
	var renamed struct{ Session Session }
	a.request(t, http.MethodPatch, base, `{"title":"允许单独更名"}`, http.StatusOK, &renamed)
	if renamed.Session.ID != parent.ID || renamed.Session.Title != "允许单独更名" || renamed.Session.ParentID != "main" {
		t.Fatalf("legitimate rename changed parentage or failed: %+v", renamed)
	}
}
