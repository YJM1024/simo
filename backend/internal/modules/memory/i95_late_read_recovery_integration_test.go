package memory

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	corememory "simo/internal/core/memory"
	"simo/internal/core/store"
)

func TestIntegrationI95LateVectorReadRetainsLexicalCitationsUntilRepair(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_RECALL_VECTOR", "1")
	t.Setenv("SIMO_RECALL_R2", "0")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const route = "/api/debug/recall"
	const query = `{"query":"calibratnn","trace":"full"}`
	i95MemoryRequest(t, server, http.MethodPost, "/api/debug/recall/seed", `{"memoryItems":[
		{"id":"a-literal","content":"calibratnn signed audit"},
		{"id":"b-fuzzy","content":"calibration history"}]}`, 200)
	before := i95MemoryRequest(t, server, http.MethodPost, route, query, 200)
	if len(before["items"].([]any)) != 2 || !containsJSON(before["warnings"].([]any), "vector_used") {
		t.Fatalf("healthy generation did not include textual and fuzzy results: %#v", before)
	}
	memorySQL(t, m, `ALTER TABLE recall_vectors RENAME TO retained_vectors;
		CREATE INDEX vector_replay_order ON retained_vectors(ref_id);
		CREATE VIEW recall_vectors AS SELECT kind,ref_id,norm,
		CASE WHEN ref_id='b-fuzzy' THEN json_extract('unreadable historical vector','$.weight') ELSE vector_json END AS vector_json
		FROM retained_vectors INDEXED BY vector_replay_order ORDER BY ref_id`)
	rows, err := m.store.Query(t.Context(), `SELECT kind,ref_id,vector_json,norm FROM recall_vectors`)
	if err != nil {
		t.Fatal(err)
	}
	if !rows.Next() || rows.Next() || rows.Err() == nil {
		rows.Close()
		t.Fatal("fixture did not return the intact vector before the unreadable one")
	}
	rows.Close()
	degraded := i95MemoryRequest(t, server, http.MethodPost, route, query, 200)
	items := degraded["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["itemId"] != "a-literal" ||
		!containsJSON(degraded["warnings"].([]any), "vector_unavailable") ||
		containsJSON(degraded["warnings"].([]any), "vector_used") {
		t.Fatalf("interrupted vector scan published cached partial results or suppressed lexical proof: %#v", degraded)
	}
	memorySQL(t, m, `DROP VIEW recall_vectors; ALTER TABLE retained_vectors RENAME TO recall_vectors`)
	after := i95MemoryRequest(t, server, http.MethodPost, route, query, 200)
	if !reflect.DeepEqual(after["items"], before["items"]) || !containsJSON(after["warnings"].([]any), "vector_used") {
		t.Fatalf("repair changed the evidence or ordering of the intact vector generation: %#v", after)
	}
}

func TestIntegrationI95MemoryListRejectsLateEntityReferenceFailure(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const endpoint = "/api/memory/items?type=semantic&scope=domain%3Afrozen-references"
	first := contractSubmit(t, m, corememory.Candidate{Scope: "domain:frozen-references", Content: "实物验收证据", EntityRefs: []string{"west"}}, "accepted")
	second := contractSubmit(t, m, corememory.Candidate{Scope: "domain:frozen-references", Content: "纸本签收证据", EntityRefs: []string{"east"}}, "accepted")
	before := i95MemoryRequest(t, server, http.MethodGet, endpoint, "", 200)
	if before["total"] != float64(2) || !strings.Contains(mustJSON(before["items"]), first.ID) ||
		!strings.Contains(mustJSON(before["items"]), second.ID) {
		t.Fatalf("fixture did not publish both source records: %#v", before)
	}
	brokenID := first.ID
	if second.ID > first.ID {
		brokenID = second.ID
	}
	memorySQL(t, m, `ALTER TABLE memory_entities RENAME TO retained_refs;
		CREATE INDEX retained_ref_order ON retained_refs(memory_id,entity_id);
		CREATE TABLE historical_unreadable_reference (memory_id TEXT PRIMARY KEY)`)
	memorySQL(t, m, `INSERT INTO historical_unreadable_reference VALUES(?)`, brokenID)
	memorySQL(t, m, `CREATE VIEW memory_entities AS SELECT memory_id,role,entity_id FROM retained_refs INDEXED BY retained_ref_order
		WHERE CASE WHEN memory_id=(SELECT memory_id FROM historical_unreadable_reference)
			THEN json_extract('unreadable historical reference','$.id') ELSE 1 END`)
	rows, err := m.store.Query(t.Context(), `SELECT memory_id,entity_id FROM memory_entities
		WHERE memory_id IN (?,?) ORDER BY memory_id,entity_id`, first.ID, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	read := 0
	for rows.Next() {
		read++
	}
	if read == 0 || rows.Err() == nil {
		t.Fatalf("fixture did not return earlier references before the fault: read %d, error %v", read, rows.Err())
	}
	failed := i95MemoryRequest(t, server, http.MethodGet, endpoint, "", 500)
	if failed["ok"] != false || failed["items"] != nil || failed["total"] != nil {
		t.Fatalf("V3 reported partially attributed memories as a successful result: %#v", failed)
	}
	memorySQL(t, m, `DROP VIEW memory_entities; ALTER TABLE retained_refs RENAME TO memory_entities`)
	after := i95MemoryRequest(t, server, http.MethodGet, endpoint, "", 200)
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("repair changed previously committed references: before %#v after %#v", before, after)
	}
}

func TestIntegrationI95RetractionStorageFailureKeepsBothMemoriesRecoverable(t *testing.T) {
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	first := contractSubmit(t, m, corememory.Candidate{Content: "纸质台账锁在柜中"}, "accepted")
	second := contractSubmit(t, m, corememory.Candidate{Content: "验收清单保留两份"}, "accepted")
	const readers = "/api/memory/items?type=semantic&status=all"
	before := i95MemoryRequest(t, server, http.MethodGet, readers, "", 200)
	memorySQL(t, m, `ALTER TABLE memories RENAME COLUMN sensitivity TO retained_sensitivity`)
	request := corememory.Candidate{Mode: "retract", Content: first.Content}
	if result, err := m.Submit(t.Context(), request); err == nil || result.Outcome != "" || result.Item.ID != "" ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_candidates WHERE op='retract'`) != 0 {
		t.Fatalf("unavailable selector returned an ignored/successful receipt or published an attempt: %+v / %v", result, err)
	}
	memorySQL(t, m, `ALTER TABLE memories RENAME COLUMN retained_sensitivity TO sensitivity`)
	if repaired := i95MemoryRequest(t, server, http.MethodGet, readers, "", 200); !reflect.DeepEqual(repaired, before) {
		t.Fatalf("failed lookup changed durable memory: before %#v after %#v", before, repaired)
	}
	if retried := contractSubmit(t, m, request, "retracted"); retried.ID != first.ID || retried.Version != first.Version+1 ||
		memoryScalar[int](t, m, `SELECT COUNT(*) FROM memories WHERE id=? AND status='active' AND version=?`, second.ID, second.Version) != 1 {
		t.Fatalf("retry targeted the wrong item or changed its neighbor: %+v", retried)
	}
}

func TestIntegrationI95ConsolidationReplayFailsWithoutReadableJobStatus(t *testing.T) {
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "1")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	const path, body = "/api/maintenance/memory/consolidate", `{"sessionId":"legacy-jobs"}`
	memorySQL(t, m, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at)
		VALUES('first-job-msg','legacy-jobs','user','请记住交付清单放在一号窗口。','ok',10)`)
	written := i95MemoryRequest(t, server, http.MethodPost, path, body, 200)["job"].(map[string]any)
	memorySQL(t, m, `ALTER TABLE memory_consolidation_jobs RENAME COLUMN status TO retained_status`)
	failure := i95MemoryRequest(t, server, http.MethodPost, path, body, 500)
	if failure["ok"] != false || failure["job"] != nil ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidated_messages WHERE message_id='first-job-msg'`) != 1 {
		t.Fatalf("unreadable previous job returned an empty replay or unmarked its source: %#v", failure)
	}
	memorySQL(t, m, `ALTER TABLE memory_consolidation_jobs RENAME COLUMN retained_status TO status`)
	retry := i95MemoryRequest(t, server, http.MethodPost, path, body, 200)
	if !reflect.DeepEqual(retry["job"], written) || retry["data"].(map[string]any)["idempotent"] != true ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidation_jobs WHERE session_id='legacy-jobs'`) != 1 {
		t.Fatalf("repair created a replacement rather than recovering a durable job: %#v", retry)
	}
	memorySQL(t, m, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at)
		VALUES('next-job-msg','legacy-jobs','user','请记住封存材料放在二号窗口。','ok',20);
		CREATE TRIGGER lose_legacy_job_receipt AFTER INSERT ON memory_consolidation_jobs
		BEGIN DELETE FROM memory_consolidation_jobs WHERE id=NEW.id; END`)
	failedRetry := i95MemoryRequest(t, server, http.MethodPost, path, body, 500)
	if failedRetry["job"] != nil || memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidated_messages WHERE message_id='next-job-msg'`) != 0 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidation_jobs WHERE session_id='legacy-jobs'`) != 1 {
		t.Fatalf("missing new receipt consumed a source or replaced the prior job: %#v", failedRetry)
	}
	memorySQL(t, m, `DROP TRIGGER lose_legacy_job_receipt`)
	next := i95MemoryRequest(t, server, http.MethodPost, path, body, 200)["job"].(map[string]any)
	if next["id"] == written["id"] || next["createdCount"] != float64(1) ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidated_messages WHERE message_id='next-job-msg'`) != 1 {
		t.Fatalf("repair did not publish exactly one new job beside the original: %#v", next)
	}
}

func TestIntegrationI95ConsolidationSchedulerKeepsTheQueueAfterLateDiscoveryFailure(t *testing.T) {
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "1")
	t.Setenv("SIMO_MEMORY_CONSOLIDATE_INTERVAL_SEC", "1")
	base, db := newTestMemoryWithDB(t)
	log, err := os.CreateTemp(t.TempDir(), "pending-scheduler")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	m := New(store.New(db), base.events.(*eventlog.Logger), slog.New(slog.NewTextHandler(log, nil)))
	server := i95MemoryServer(t, m)
	memorySQL(t, m, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at) VALUES
		('a-source','a-orders','user','请记住原件放在订单柜。','ok',1),
		('b-source','b-labels','user','请记住绿色标签用于确认。','ok',2),
		('z-source','z-audits','user','请记住月末要签署审计记录。','ok',3);
		ALTER TABLE raw_messages RENAME TO retained_sessions;
		CREATE INDEX retained_session_order ON retained_sessions(session_id);
		CREATE VIEW raw_messages AS SELECT session_id,
			CASE WHEN session_id='z-audits' THEN json_extract('unreadable historical ID','$.id') ELSE id END AS id
		FROM retained_sessions INDEXED BY retained_session_order`)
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
	await := func(description string, ready func() bool) {
		t.Helper()
		timeout := time.Now().Add(5 * time.Second)
		for !ready() {
			if time.Now().After(timeout) {
				t.Fatalf("scheduler did not %s", description)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	await("diagnose the damaged pending source", func() bool {
		data, err := os.ReadFile(log.Name())
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(data), "定期巩固记忆失败") && strings.Contains(string(data), "malformed JSON")
	})
	if memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidation_jobs`) != 0 ||
		memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidated_messages`) != 0 {
		t.Fatal("a broken queue published a partial batch of session jobs")
	}
	memorySQL(t, m, `DROP VIEW raw_messages; ALTER TABLE retained_sessions RENAME TO raw_messages`)
	await("process all three recovered sources", func() bool {
		return memoryScalar[int](t, m, `SELECT count(*) FROM memory_consolidated_messages`) == 3
	})
	for _, session := range []string{"a-orders", "b-labels", "z-audits"} {
		history := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/consolidation?sessionId="+session, "", 200)
		jobs := history["jobs"].([]any)
		if len(jobs) != 1 || jobs[0].(map[string]any)["trigger"] != "schedule" || jobs[0].(map[string]any)["status"] != "done" {
			t.Fatalf("restoring queue lost or duplicated the original session job: %#v", history)
		}
	}
}
