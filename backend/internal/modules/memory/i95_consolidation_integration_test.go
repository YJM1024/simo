package memory

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"simo/internal/core/eventlog"
	corememory "simo/internal/core/memory"
	"simo/internal/core/store"
)

func TestIntegrationI95ConsolidationRecordsDistinctWritebacksAtTheSameInstant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newTestMemory(t)
		const endpoint = "/api/maintenance/memory/consolidate"
		const input = `{"sessionId":"warehouse"}`
		const legacyID = "waudit-1720000000000000000"
		frozen := time.Now()
		memorySQL(t, m, `INSERT INTO memory_writeback_audit(id,job_id,session_id,agent_id,target,outcome,created_at)
			VALUES(?,'historical-job','warehouse','agent:simo','session','accepted',?)`, legacyID, frozen.Add(-time.Second).UnixMilli())
		memorySQL(t, m, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at) VALUES
			('warehouse-name','warehouse','user','请记住项目名称为青萍。','ok',10),
			('warehouse-code','warehouse','user','请记住项目代号是蓝鹭。','ok',11)`)
		status, response := memoryRequest(t, m, http.MethodPost, endpoint, input)
		if status.Code != http.StatusOK {
			t.Fatalf("writebacks at a fixed instant failed: %d %s", status.Code, status.Body.String())
		}
		job := response["job"].(map[string]any)
		jobID := job["id"].(string)
		if job["createdCount"] != float64(2) || time.Now() != frozen {
			t.Fatalf("job did not write both candidates at the same instant: %+v", job)
		}
		rows, err := m.store.Query(t.Context(), `SELECT id,target,source_json,created_at FROM memory_writeback_audit WHERE job_id=? ORDER BY rowid`, jobID)
		if err != nil {
			t.Fatal(err)
		}
		seen := make(map[string]bool)
		for _, expected := range []struct{ target, source string }{
			{"session", "raw:warehouse-code"}, {"agent", "raw:warehouse-code"},
			{"session", "raw:warehouse-name"}, {"agent", "raw:warehouse-name"},
		} {
			if !rows.Next() {
				rows.Close()
				t.Fatalf("missing ordered writeback %+v: %v", expected, rows.Err())
			}
			var id, target, source string
			var created int64
			if err := rows.Scan(&id, &target, &source, &created); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			if !strings.HasPrefix(id, "waudit-") || seen[id] || created != frozen.UnixMilli() ||
				target != expected.target || !strings.Contains(source, expected.source) {
				rows.Close()
				t.Fatalf("bad writeback %s %d %s %s, expected target and source %+v", id, created, target, source, expected)
			}
			seen[id] = true
		}
		if rows.Next() || rows.Err() != nil {
			rows.Close()
			t.Fatalf("unexpected audit rows or cursor error: %v", rows.Err())
		}
		rows.Close()
		status, retry := memoryRequest(t, m, http.MethodPost, endpoint, input)
		if status.Code != http.StatusOK || retry["job"].(map[string]any)["id"] != jobID || retry["data"].(map[string]any)["idempotent"] != true ||
			memoryScalar[int](t, m, `SELECT COUNT(*) FROM memory_writeback_audit`) != 5 ||
			memoryScalar[string](t, m, `SELECT id FROM memory_writeback_audit WHERE job_id='historical-job'`) != legacyID {
			t.Fatalf("the retry changed audit history: %+v", retry)
		}
	})
}

func TestIntegrationI95ConsolidatedPreferenceUsesContractFiltersAndKeepsLegacyScope(t *testing.T) {
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "1")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	legacy := contractSubmit(t, m, corememory.Candidate{Kind: corememory.KindPreference, Scope: "domain:formats",
		Key: "archive-copies", Content: "我喜欢存两份交付原件"}, "accepted")
	memorySQL(t, m, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at) VALUES
		('pref','warehouse','user','请记住我喜欢使用带页码的交付清单。','ok',1),
		('rule','warehouse','user','虽然我喜欢淡色，交付清单必须保留黑色页码。','ok',2),
		('private-pref','shipping','user','请记住我习惯使用纸质交付清单。','ok',3)`)
	for _, sessionID := range []string{"warehouse", "shipping"} {
		job := i95MemoryRequest(t, server, http.MethodPost, "/api/maintenance/memory/consolidate",
			`{"sessionId":"`+sessionID+`"}`, 200)["job"].(map[string]any)
		if job["status"] != "done" || job["sessionId"] != sessionID {
			t.Fatalf("completed job lost its session provenance: %#v", job)
		}
	}
	prefQuery := func(scope string) map[string]any {
		t.Helper()
		const endpoint = "/api/memory/items?type=norm&subType=preference&scope="
		prefs := i95MemoryRequest(t, server, http.MethodGet, endpoint+url.QueryEscape(scope), "", 200)
		if prefs["total"] != float64(1) || len(prefs["items"].([]any)) != 1 {
			t.Fatalf("contract preference filter leaked another scope or lost its preference: %#v", prefs)
		}
		return prefs["items"].([]any)[0].(map[string]any)
	}
	const scope = "domain:session-warehouse"
	pref := prefQuery(scope)
	if pref["content"] != "请记住我喜欢使用带页码的交付清单。" || pref["type"] != "norm" || pref["subType"] != "preference" ||
		pref["kind"] != "fact" || pref["scope"] != scope || !strings.Contains(mustJSON(pref["rawRefs"]), "raw:pref") {
		t.Fatalf("V3 preference lost classification, source, or legacy shape: %#v", pref)
	}
	foreign := prefQuery("domain:session-shipping")
	if foreign["id"] == pref["id"] || !strings.Contains(foreign["content"].(string), "纸质") {
		t.Fatalf("independently scoped preference was merged or attributed across sessions: %#v", foreign)
	}
	if existing := prefQuery(legacy.Scope); existing["id"] != legacy.ID || existing["kind"] != "preference" {
		t.Fatalf("empty explicit subtype no longer follows old kind projection: %#v", existing)
	}
	legacyRead := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items?scope="+url.QueryEscape(scope), "", 200)
	if legacyRead["total"] != float64(2) || !strings.Contains(mustJSON(legacyRead["items"]), pref["id"].(string)) {
		t.Fatalf("legacy scoped view lost the revised preference or neighboring higher-priority rule: %#v", legacyRead)
	}
	scoped, err := m.Search(t.Context(), corememory.SearchRequest{SessionID: "warehouse", Query: "交付清单"})
	var sawPreference bool
	for _, item := range scoped.Items {
		sawPreference = sawPreference || item.ID == pref["id"]
		if item.ID == foreign["id"] {
			t.Fatalf("conversation recall returned another session's preference: %+v", scoped.Items)
		}
	}
	if err != nil || !sawPreference {
		t.Fatalf("conversation recall lost its corrected preference: %+v, %v", scoped.Items, err)
	}
}

func TestIntegrationI95ConsolidatedPreferenceRetiresOnlyItsObsoleteAutomaticFactOnCommit(t *testing.T) {
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "1")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const scope = "domain:session-repair"
	const subject = "ent-domain-session-repair"
	const text = "请记住我喜欢使用纸质交付清单。"
	const consolidate = "/api/maintenance/memory/consolidate"
	const req = `{"sessionId":"repair"}`
	const timeline = "/api/memory/entities/" + subject + "/timeline"
	legacy := contractSubmit(t, m, corememory.Candidate{
		Scope: scope, Kind: "fact", Type: "semantic", Key: "consolidated:" + shortHash(text), Content: text,
		OwnerAgent: "agent:simo", Refs: []string{"raw:old-source", "session:repair"},
	}, "accepted")
	oldKey := "legacy|" + contentHash(text)
	memorySQL(t, m, `UPDATE entity_facts SET disputed_memory_ids_json='["historical-dispute"]' WHERE active_memory_id=?`, legacy.ID)
	memorySQL(t, m, `INSERT INTO entity_facts(fact_key,subject_entity,predicate,qualifier_json,active_memory_id,active_since,
		disputed_memory_ids_json,updated_at,legacy_scope,owner_agent,sensitivity) VALUES
		(?,?,'legacy','{"review":"manual"}',?,99,'[]',99,?,'agent:simo','sensitive'),
		(?,?,'legacy','{}',?,98,'[]',98,'domain:session-other','agent:other','normal')`,
		oldKey, subject, legacy.ID, scope, oldKey, subject, legacy.ID)
	memorySQL(t, m, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at)
		VALUES('new-source','repair','user',?,'ok',2)`, text)
	prefsPath := "/api/memory/items?type=norm&subType=preference&scope=" + url.QueryEscape(scope)
	before := i95MemoryRequest(t, server, http.MethodGet, timeline, "", 200)
	legacyItem := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items/"+legacy.ID, "", 200)
	if len(before["facts"].([]any)) != 3 {
		t.Fatalf("fixture lost legacy or independently reviewed metadata: %#v", before)
	}
	for _, failure := range []struct{ table, operation string }{{"entity_facts", "UPDATE OF active_memory_id"}, {"memory_consolidated_messages", "INSERT"}} {
		t.Run(failure.table, func(t *testing.T) {
			memorySQL(t, m, "CREATE TRIGGER refuse_preference_repair BEFORE "+failure.operation+" ON "+failure.table+
				" BEGIN SELECT RAISE(ABORT,'preference repair checkpoint unavailable'); END")
			failed := i95MemoryRequest(t, server, http.MethodPost, consolidate, req, 500)
			if failed["ok"] != false || failed["job"] != nil || i95MemoryRequest(t, server, http.MethodGet, prefsPath, "", 200)["total"] != float64(0) ||
				!reflect.DeepEqual(i95MemoryRequest(t, server, http.MethodGet, timeline, "", 200), before) ||
				!reflect.DeepEqual(i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items/"+legacy.ID, "", 200), legacyItem) ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memory_writeback_audit`) != 0 {
				t.Fatalf("failed repair changed a published item, timeline, audit or job: %#v", failed)
			}
			memorySQL(t, m, `DROP TRIGGER refuse_preference_repair`)
		})
	}
	retried := i95MemoryRequest(t, server, http.MethodPost, consolidate, req, 200)["job"].(map[string]any)
	prefs := i95MemoryRequest(t, server, http.MethodGet, prefsPath, "", 200)["items"].([]any)
	if retried["mergedCount"] != float64(1) || len(prefs) != 1 || prefs[0].(map[string]any)["id"] != legacy.ID ||
		prefs[0].(map[string]any)["version"] != float64(2) || memoryScalar[int](t, m, `SELECT count(*) FROM memory_item_history WHERE item_id=? AND version=1`, legacy.ID) != 1 {
		t.Fatalf("successful repair replaced the legacy identity or erased its old version: %#v / %#v", retried, prefs)
	}
	after := i95MemoryRequest(t, server, http.MethodGet, timeline, "", 200)
	facts := after["facts"].([]any)
	var retainedDispute bool
	for _, value := range facts {
		fact := value.(map[string]any)
		if reflect.DeepEqual(fact["disputedMemoryIds"], []any{"historical-dispute"}) {
			retainedDispute = fact["activeMemoryId"] == "" && fact["factKey"] == oldKey
		}
	}
	if len(facts) != 3 || !retainedDispute ||
		memoryScalar[int](t, m, `SELECT count(*) FROM entity_facts WHERE active_memory_id=? AND (sensitivity='sensitive' OR legacy_scope='domain:session-other')`, legacy.ID) != 2 {
		t.Fatalf("repair did not safely retire only its obsolete active pointer: %#v", after)
	}
}

func TestIntegrationI95ConsolidationSchedulerCompletesOtherSessionsAndRetriesAtomicFailure(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "1")
	t.Setenv("SIMO_MEMORY_CONSOLIDATE_THRESHOLD", "100")
	t.Setenv("SIMO_MEMORY_CONSOLIDATE_INTERVAL_SEC", "1")
	baseline, db := newTestMemoryWithDB(t)
	journal := baseline.events.(*eventlog.Logger)
	logfile, err := os.Create(filepath.Join(t.TempDir(), "memory-scheduler.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logfile.Close() })
	m := New(store.New(db), journal, slog.New(slog.NewTextHandler(logfile, nil)))
	server := i95MemoryServer(t, m)
	const endpoint = "/api/maintenance/memory/consolidate"
	first := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"sessionId":"no-msg"}`, http.StatusOK)
	if data := first["data"].(map[string]any); !containsJSON(data["warnings"].([]any), "no_new_messages") || first["job"].(map[string]any)["id"] != "" {
		t.Fatalf("empty session was reported as creating memory: %#v", first)
	}
	for _, row := range []struct {
		id, session, role, text string
		at                      int
	}{
		{"bad-id", "a-failing", "user", "请记住项目代号是蓝鹭。", 1},
		{"success-id", "z-enqueued", "user", "请记住每周五提交交付物。", 2},
		{"success-dup", "z-enqueued", "user", "请记住每周五提交交付物。", 3},
		{"noise", "z-enqueued", "user", "只是测试一句没有要点的话？", 4},
		{"short", "z-enqueued", "user", "收到", 5},
		{"mock", "z-enqueued", "agent", "mock:不是可记录的实际消息", 6},
		{"opinion", "z-enqueued", "agent", "我认为项目合规评审应该进一步统一格式。", 7},
		{"agent-long", "z-enqueued", "agent", "确认收到这一批材料并将原稿提交给负责核查的同事。", 8},
		{"benchmark-label", "z-enqueued", "user", "请记住 evals-fixture 的交付规则", 9},
	} {
		memorySQL(t, m, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at) VALUES(?,?,?,?,'ok',?)`, row.id, row.session, row.role, row.text, row.at)
	}
	memorySQL(t, m, `CREATE TRIGGER fail_one_session BEFORE INSERT ON memory_consolidated_messages WHEN NEW.message_id='bad-id'
		BEGIN SELECT RAISE(ABORT,'fixture marker write failure'); END`)
	failed := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"sessionId":"a-failing"}`, http.StatusInternalServerError)
	if failed["ok"] != false || failed["job"] != nil || memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidation_jobs`) != 0 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memories`) != 0 || memoryScalar[int](t, m, `SELECT count(*) FROM memory_writeback_audit`) != 0 {
		t.Fatalf("late SQL failure leaked candidate, audit, or job: %#v", failed)
	}
	memorySQL(t, m, `ALTER TABLE memory_writeback_audit RENAME TO retained_writeback_audit`)
	failedAudit := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"sessionId":"z-enqueued"}`, http.StatusInternalServerError)
	if failedAudit["ok"] != false || failedAudit["job"] != nil ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidation_jobs`) != 0 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_candidates`) != 0 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidated_messages`) != 0 {
		t.Fatalf("an unreadable audit checkpoint was mistaken for a candidate that had never been written: %#v", failedAudit)
	}
	memorySQL(t, m, `ALTER TABLE retained_writeback_audit RENAME TO memory_writeback_audit`)
	memorySQL(t, m, `ALTER TABLE raw_messages RENAME TO held_pending_messages`)
	unreadable := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"sessionId":"z-enqueued"}`, http.StatusInternalServerError)
	if unreadable["ok"] != false || unreadable["job"] != nil {
		t.Fatalf("unreadable source returned an empty success or a job: %#v", unreadable)
	}
	memorySQL(t, m, `CREATE INDEX restored_pending_source_order ON held_pending_messages(session_id,created_at);
		CREATE VIEW raw_messages AS SELECT rowid,id,session_id,role,created_at,
		CASE WHEN id='success-dup' THEN json_extract('damaged stored message','$.text') ELSE text END AS text
		FROM held_pending_messages INDEXED BY restored_pending_source_order`)
	cursorFailure := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"sessionId":"z-enqueued"}`, http.StatusInternalServerError)
	if cursorFailure["ok"] != false || cursorFailure["job"] != nil ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidated_messages`) != 0 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidation_jobs`) != 0 {
		t.Fatalf("mid-read failure consumed the preceding source or published a job: %#v", cursorFailure)
	}
	memorySQL(t, m, `DROP VIEW raw_messages`)
	if err := m.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := m.Stop(ctx); err != nil {
			t.Error(err)
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		logs, err := os.ReadFile(logfile.Name())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(logs), "定期巩固记忆失败") && strings.Contains(string(logs), "raw_messages") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("scheduler did not report the unavailable pending source: %s", logs)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if memoryScalar[int](t, m, `SELECT count(*) FROM held_pending_messages`) != 9 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidation_jobs`) != 0 {
		t.Fatal("unavailable source generated jobs or lost pending messages")
	}
	memorySQL(t, m, `ALTER TABLE held_pending_messages RENAME TO raw_messages`)
	awaitJob := func(session string) map[string]any {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			got := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/consolidation?sessionId="+session, "", http.StatusOK)
			if jobs := got["jobs"].([]any); len(jobs) > 0 {
				return jobs[0].(map[string]any)
			}
			if time.Now().After(deadline) {
				t.Fatalf("scheduler did not process persisted session %q", session)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	completed := awaitJob("z-enqueued")
	if completed["trigger"] != "schedule" || completed["status"] != "done" || completed["candidateCount"] != float64(3) ||
		memoryScalar[int](t, m, `SELECT processed_messages FROM memory_consolidation_state WHERE session_id='z-enqueued'`) != 8 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidation_jobs WHERE session_id='a-failing'`) != 0 {
		t.Fatalf("one failed session stopped the queue or duplicate/noise created candidates: %#v", completed)
	}
	memorySQL(t, m, `DROP TRIGGER fail_one_session`)
	recovered := awaitJob("a-failing")
	if recovered["createdCount"] != float64(1) || recovered["status"] != "done" || recovered["trigger"] != "schedule" ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidated_messages WHERE message_id='bad-id'`) != 1 {
		t.Fatalf("scheduled retry did not pick up the one unacknowledged message: %#v", recovered)
	}
	replayed := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"sessionId":"a-failing"}`, http.StatusOK)
	if replayed["data"].(map[string]any)["idempotent"] != true || replayed["job"].(map[string]any)["id"] != recovered["id"] ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidation_jobs`) != 2 {
		t.Fatalf("manual replay duplicated or replaced the scheduled job: %#v", replayed)
	}
	deadline = time.Now().Add(time.Second)
	for {
		frames, err := journal.Replay(t.Context(), 0)
		if err != nil {
			t.Fatal(err)
		}
		var jobs int
		for _, frame := range frames {
			if frame.Type == eventlog.TypeMemoryConsolidated {
				jobs++
			}
		}
		if jobs == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected durable events for both completed jobs, got %d", jobs)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestIntegrationI95ConsolidationBoundsTheDefaultSessionAndKeepsContinuation(t *testing.T) {
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "1")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	memorySQL(t, m, `WITH RECURSIVE batch(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM batch WHERE n<51)
		INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at)
		SELECT printf('main-%02d',n),'main','user','请记住我喜欢使用带页码的交付清单。','ok',n FROM batch`)
	memorySQL(t, m, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at)
		VALUES('other-session','other','user','请记住另一个项目的规则。','ok',0)`)
	const endpoint = "/api/maintenance/memory/consolidate"
	first := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"maxMessages":1000}`, 200)
	job := first["job"].(map[string]any)
	sources := job["sourceMessageIds"].([]any)
	if job["sessionId"] != "main" || job["candidateCount"] != float64(1) || job["createdCount"] != float64(1) ||
		len(sources) != 50 || sources[0] != "main-01" || sources[49] != "main-50" ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidated_messages WHERE message_id IN ('other-session','main-51')`) != 0 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memories WHERE legacy_scope='domain:session-main' AND content LIKE '%带页码的交付清单%'`) != 1 {
		t.Fatalf("oversized request skipped checkpoints, ignored default scope, or duplicated repeated preferences: %#v", first)
	}
	next := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{}`, 200)["job"].(map[string]any)
	if next["id"] == job["id"] || next["mergedCount"] != float64(1) || !containsJSON(next["sourceMessageIds"].([]any), "main-51") ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memories WHERE legacy_scope='domain:session-main' AND content LIKE '%带页码的交付清单%'`) != 1 {
		t.Fatalf("continuation did not consume exactly the remaining source and merge its preference: %#v", next)
	}
	memorySQL(t, m, `ALTER TABLE memory_consolidation_jobs RENAME TO delayed_jobs`)
	fail := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{}`, 500)
	if fail["ok"] != false || fail["job"] != nil {
		t.Fatalf("missing job history was acknowledged as no new sources: %#v", fail)
	}
	memorySQL(t, m, `ALTER TABLE delayed_jobs RENAME TO memory_consolidation_jobs`)
	retry := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{}`, 200)
	if retry["data"].(map[string]any)["idempotent"] != true || retry["job"].(map[string]any)["id"] != next["id"] {
		t.Fatalf("history restoration lost the completed checkpoint: %#v", retry)
	}
}

func TestIntegrationI95ConsolidationClassifiesSourcesAndRestoresHistoricalAuditWithoutRewriting(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "1")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const endpoint = "/api/debug/memory/consolidate"
	memorySQL(t, m, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at)
		VALUES('noise','noise-only','user','这只是一个讨论中的问题吗？','ok',1),
		('first','project','user','请记住项目代号是蓝鹭。','ok',1),
		('merged','project','user','请记住项目代号是蓝鹭。','ok',2),
		('disputed','project','user','请记住项目代号是墨池。','ok',3)`)
	noCandidates := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"sessionId":"noise-only"}`, http.StatusOK)
	if !containsJSON(noCandidates["data"].(map[string]any)["warnings"].([]any), "no_candidates") ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidated_messages WHERE message_id='noise'`) != 1 {
		t.Fatalf("noise did not record successful processing with no candidates: %#v", noCandidates)
	}
	var last map[string]any
	for i, counter := range []string{"createdCount", "mergedCount", "conflictCount"} {
		out := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"sessionId":"project","force":true,"trigger":"recovery","maxMessages":1}`, http.StatusOK)
		last = out["job"].(map[string]any)
		if last[counter] != float64(1) || last["trigger"] != "recovery" || !strings.Contains(last["idempotencyKey"].(string), ":force:") ||
			memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidated_messages WHERE message_id IN ('first','merged','disputed')`) != i+1 {
			t.Fatalf("unexpected consolidation outcome %s: %#v", counter, last)
		}
	}
	if memoryScalar[int](t, m, `SELECT count(*) FROM memories WHERE legacy_scope='domain:session-project' AND status='active'`) != 1 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM conflicts`) != 1 {
		t.Fatalf("source consolidation did not use real fact merge and dispute writes: %#v", last)
	}
	// A historical pre-marker job may have committed its writeback audit before the source checkpoint.
	memorySQL(t, m, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at) VALUES('historical','history','user','请记住项目地址旧记录。','ok',5)`)
	saved := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"sessionId":"history"}`, http.StatusOK)["job"].(map[string]any)
	memorySQL(t, m, `DELETE FROM memory_consolidated_messages WHERE message_id='historical'`)
	memorySQL(t, m, `UPDATE memory_writeback_audit SET outcome='ignored',memory_id='' WHERE job_id=? AND target='session'`, saved["id"])
	resumed := i95MemoryRequest(t, server, http.MethodPost, endpoint, `{"sessionId":"history"}`, http.StatusOK)["job"].(map[string]any)
	if resumed["id"] != saved["id"] || resumed["status"] != "partial" || resumed["skippedCount"] != float64(1) ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memories WHERE legacy_scope='domain:session-history'`) != 1 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidated_messages WHERE message_id='historical'`) != 1 {
		t.Fatalf("historical retry rewrote a prior candidate instead of resuming its audit: %#v", resumed)
	}
}

func TestIntegrationI95ConsolidationRetriesTheSameSourceAcrossJobAndAgentAuditFaults(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const endpoint = "/api/debug/memory/consolidate"
	const body = `{"sessionId":"handoff"}`
	memorySQL(t, m, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at) VALUES('source','handoff','user','请记住项目名称为青萍。','ok',10)`)
	for _, stage := range []string{
		"INSERT ON memory_consolidation_jobs",
		"INSERT ON memory_writeback_audit WHEN NEW.target='session'",
		"INSERT ON agent_memory",
		"INSERT ON memory_entities WHEN NEW.role='about'",
		"INSERT ON memory_writeback_audit WHEN NEW.target='agent'",
		"UPDATE ON memory_consolidation_jobs WHEN NEW.status='done'",
		"INSERT ON memory_consolidation_state",
	} {
		t.Run(stage, func(t *testing.T) {
			memorySQL(t, m, `CREATE TRIGGER stop_consolidating BEFORE `+stage+` BEGIN SELECT RAISE(ABORT,'fixture checkpoint unavailable'); END`)
			failed := i95MemoryRequest(t, server, http.MethodPost, endpoint, body, 500)
			if failed["ok"] != false || failed["job"] != nil {
				t.Fatalf("incomplete maintenance transaction returned successful job: %#v", failed)
			}
			for _, table := range []string{"memories", "memory_consolidation_jobs", "memory_writeback_audit", "agent_memory", "memory_consolidated_messages", "events"} {
				if count := memoryScalar[int](t, m, `SELECT count(*) FROM `+table); count != 0 {
					t.Fatalf("failure at %s left %d committed rows in %s", stage, count, table)
				}
			}
			memorySQL(t, m, `DROP TRIGGER stop_consolidating`)
		})
	}
	memorySQL(t, m, `UPDATE raw_messages SET created_at='unreadable' WHERE id='source'`)
	i95MemoryRequest(t, server, http.MethodPost, endpoint, body, 500)
	if count := memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidation_jobs`); count != 0 {
		t.Fatalf("unreadable source material created %d jobs", count)
	}
	memorySQL(t, m, `UPDATE raw_messages SET created_at=10 WHERE id='source'`)
	got := i95MemoryRequest(t, server, http.MethodPost, endpoint, body, 200)["job"].(map[string]any)
	if got["createdCount"] != float64(1) || memoryScalar[int](t, m, `SELECT count(*) FROM memory_writeback_audit WHERE job_id=?`, got["id"]) != 2 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM events WHERE type='memory.consolidated'`) != 1 {
		t.Fatalf("retry did not publish both audit targets and one event: %#v", got)
	}
	memorySQL(t, m, `UPDATE memory_consolidation_jobs SET candidate_count='unreadable' WHERE id=?`, got["id"])
	failed := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/consolidation?sessionId=handoff", "", 500)
	if failed["ok"] != false || failed["jobs"] != nil {
		t.Fatalf("malformed stored job produced a false empty history: %#v", failed)
	}
	memorySQL(t, m, `UPDATE memory_consolidation_jobs SET candidate_count=1 WHERE id=?`, got["id"])
	if history := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/consolidation?sessionId=handoff", "", 200); len(history["jobs"].([]any)) != 1 {
		t.Fatalf("restored history lost the successful job: %#v", history)
	}
	memorySQL(t, m, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at) VALUES
		('new-source','handoff','user','请记住主文件另附签收号。','pending',11)`)
	later := i95MemoryRequest(t, server, http.MethodPost, endpoint, body, 200)["job"].(map[string]any)
	memorySQL(t, m, `UPDATE memory_consolidation_jobs SET created_at=1 WHERE id=?`, got["id"])
	memorySQL(t, m, `UPDATE memory_consolidation_jobs SET created_at=2 WHERE id=?`, later["id"])
	const history = "/api/memory/consolidation?sessionId=handoff"
	original := i95MemoryRequest(t, server, http.MethodGet, history, "", 200)
	memorySQL(t, m, `ALTER TABLE memory_consolidation_jobs RENAME TO previous_job_store;
		CREATE INDEX old_job_history_order ON previous_job_store(created_at DESC);
		CREATE VIEW memory_consolidation_jobs AS SELECT id,session_id,agent_id,trigger,status,source_json,
			candidate_count,created_count,merged_count,conflict_count,skipped_count,idempotency_key,created_at,updated_at,
			json_extract(CASE WHEN created_at=1 THEN '{' ELSE json_quote(reason) END,'$') AS reason FROM previous_job_store`)
	rows, err := m.store.Query(t.Context(), `SELECT reason FROM memory_consolidation_jobs ORDER BY created_at DESC`)
	if err != nil {
		t.Fatal(err)
	}
	if !rows.Next() || rows.Next() || rows.Err() == nil {
		rows.Close()
		t.Fatal("SQLite did not expose a successful first job and a later cursor failure")
	}
	rows.Close()
	if fail := i95MemoryRequest(t, server, http.MethodGet, history, "", 500); fail["error"] != "读取巩固记录失败" || fail["jobs"] != nil {
		t.Fatalf("interrupted history returned a misleading partial list: %#v", fail)
	}
	memorySQL(t, m, `DROP VIEW memory_consolidation_jobs; ALTER TABLE previous_job_store RENAME TO memory_consolidation_jobs`)
	if recovered := i95MemoryRequest(t, server, http.MethodGet, history, "", 200); !reflect.DeepEqual(recovered, original) {
		t.Fatalf("history repair lost either of the durable jobs: before %#v, after %#v", original, recovered)
	}
}

func TestIntegrationI95MessageThresholdRecoversWithTheOriginalPendingSources(t *testing.T) {
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "1")
	t.Setenv("SIMO_MEMORY_CONSOLIDATE_THRESHOLD", "2")
	t.Setenv("SIMO_MEMORY_CONSOLIDATE_INTERVAL_SEC", "300")
	baseline, db := newTestMemoryWithDB(t)
	logfile, err := os.Create(filepath.Join(t.TempDir(), "memory-service.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logfile.Close() })
	journal := baseline.events.(*eventlog.Logger)
	m := New(store.New(db), journal, slog.New(slog.NewTextHandler(logfile, nil)))
	server := i95MemoryServer(t, m)
	if err := m.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := m.Stop(ctx); err != nil {
			t.Error(err)
		}
	})
	add := func(id, message string, at int) {
		t.Helper()
		if _, err := journal.Append(t.Context(), eventlog.TypeMessageCreated, map[string]any{
			"id": id, "sessionId": "threshold-repair", "role": "user", "text": message, "at": at,
		}); err != nil {
			t.Fatal(err)
		}
	}
	awaitDiagnostic := func(marker string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			data, err := os.ReadFile(logfile.Name())
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), marker) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("service did not record the initiating failure %q: %s", marker, data)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	memorySQL(t, m, `ALTER TABLE memory_consolidated_messages RENAME TO unavailable_source_checkpoint`)
	add("first", "交付原件必须附页码。", 1)
	awaitDiagnostic("读取待巩固消息失败")
	memorySQL(t, m, `ALTER TABLE unavailable_source_checkpoint RENAME TO memory_consolidated_messages`)
	memorySQL(t, m, `CREATE TRIGGER deny_threshold BEFORE INSERT ON memory_consolidation_jobs
		BEGIN SELECT RAISE(ABORT,'threshold receipt store unavailable'); END`)
	add("second", "我习惯按章节汇总交付清单。", 2)
	awaitDiagnostic("消息达到阈值后巩固失败")
	if memoryScalar[int](t, m, `SELECT count(*) FROM raw_messages WHERE session_id='threshold-repair'`) != 2 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidated_messages`) != 0 {
		t.Fatal("a threshold failure consumed pending messages or lost source text")
	}
	memorySQL(t, m, `DROP TRIGGER deny_threshold`)
	add("third", "收到。", 3)
	const status = "/api/memory/consolidation?sessionId=threshold-repair"
	deadline := time.Now().Add(5 * time.Second)
	var jobs []any
	for len(jobs) == 0 {
		jobs = i95MemoryRequest(t, server, http.MethodGet, status, "", 200)["jobs"].([]any)
		if len(jobs) == 0 && time.Now().After(deadline) {
			t.Fatal("the next real event did not recover threshold consolidation")
		}
		if len(jobs) == 0 {
			time.Sleep(10 * time.Millisecond)
		}
	}
	job := jobs[0].(map[string]any)
	if len(jobs) != 1 || job["trigger"] != "threshold" || job["createdCount"] != float64(2) ||
		!reflect.DeepEqual(job["sourceMessageIds"], []any{"first", "second", "third"}) ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidated_messages`) != 3 {
		t.Fatalf("recovery did not commit the original pending sources once: %#v", jobs)
	}
}
