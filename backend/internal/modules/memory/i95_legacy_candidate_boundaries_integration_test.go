package memory

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	corememory "simo/internal/core/memory"
)

func TestIntegrationI95LegacyAssertionDisputesRetryAfterConflictLedgerFailure(t *testing.T) {
	for _, scenario := range []struct {
		kind, oldContent, newContent string
	}{
		{"preference", "我喜欢喝咖啡", "我不喜欢喝咖啡"},
		{"fact", "送达后原件由北厅保管", "送达后原件由南厅保管"},
	} {
		t.Run(scenario.kind, func(t *testing.T) {
			m := newTestMemory(t)
			server := i95MemoryServer(t, m)
			const scope = "domain:legacy-purchase-order"
			option := corememory.Candidate{Kind: scenario.kind, Mode: "assert", Scope: scope, Key: "slot",
				Content: scenario.oldContent, Refs: []string{"record:original"}, CanonicalRefs: []string{"original-canonical"}}
			original := contractSubmit(t, m, option, "accepted")
			const conflicts = "/api/memory/conflicts"
			prior := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items/"+original.ID, "", 200)
			option.Content = scenario.newContent
			option.Refs = []string{"record:alternative"}
			option.CanonicalRefs = []string{"alternative-canonical"}
			memorySQL(t, m, `CREATE TRIGGER stop_conflict_ledger BEFORE INSERT ON memory_conflicts
				BEGIN SELECT RAISE(ABORT,'legacy conflict ledger not writable'); END`)
			failed, err := m.Submit(t.Context(), option)
			if err == nil || !strings.Contains(err.Error(), "legacy conflict ledger not writable") ||
				failed.Item.ID != "" || failed.Outcome != "" || failed.ConflictID != "" {
				t.Fatalf("late %s failure acknowledged a dispute or hid the write error: %+v / %v", scenario.kind, failed, err)
			}
			if after := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items/"+original.ID, "", 200); !reflect.DeepEqual(prior, after) ||
				len(i95MemoryRequest(t, server, http.MethodGet, conflicts, "", 200)["conflicts"].([]any)) != 0 ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memory_items WHERE scope=?`, scope) != 1 ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memory_candidates WHERE scope=?`, scope) != 1 ||
				memoryScalar[int](t, m, `SELECT count(*) FROM memory_fts WHERE item_id=? AND content=?`, original.ID, scenario.oldContent) != 1 {
				t.Fatalf("rollback changed the original, legacy search, or dispute history: %#v", after)
			}
			memorySQL(t, m, `DROP TRIGGER stop_conflict_ledger`)
			retried, err := m.Submit(t.Context(), option)
			if err != nil || retried.Outcome != "disputed" || retried.ConflictID == "" || retried.Item.ID == original.ID {
				t.Fatalf("successful retry did not retain a genuine conflicting claim: %+v / %v", retried, err)
			}
			pairs := i95MemoryRequest(t, server, http.MethodGet, conflicts, "", 200)["conflicts"].([]any)
			detail := i95MemoryRequest(t, server, http.MethodGet, "/api/memory/items/"+retried.Item.ID, "", 200)
			if len(pairs) != 1 || !strings.Contains(mustJSON(pairs), original.ID) || !strings.Contains(mustJSON(pairs), retried.Item.ID) ||
				!reflect.DeepEqual(detail["canonicalRefs"], []any{"alternative-canonical"}) {
				t.Fatalf("retry lost either conflict identity or new evidence: %+v / %+v", pairs, detail)
			}
		})
	}
}

func TestIntegrationI95RecallSeedRequiresLocalPeerBeforeAnyDurableWrite(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	m := newTestMemory(t)
	local := i95MemoryServer(t, m)
	nonlocal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The test transport stays on loopback, with a documentation-range
		// peer supplied at the service boundary for the nonlocal case.
		r.RemoteAddr = "192.0.2.46:12546"
		local.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(nonlocal.Close)
	const body = `{"entities":[{"id":"shipping-window","name":"Tern Consignment Point"}],
		"memoryItems":[{"id":"retained-manifest","text":"Tern Consignment Point stores the updated manifest",
		"content":"Tern Consignment Point stores the updated manifest","entityRefs":["shipping-window"]}]}`
	const seed = "/api/debug/recall/seed"
	const recall = "/api/debug/recall?q=Tern+Consignment+Point"
	rejected := i95MemoryRequest(t, nonlocal, http.MethodPost, seed, body, http.StatusForbidden)
	if rejected["ok"] != false || rejected["error"] != "debug 端点仅允许本机访问" {
		t.Fatalf("nonlocal request returned an unexpected receipt: %#v", rejected)
	}
	for _, check := range []string{
		`SELECT count(*) FROM memories WHERE id='retained-manifest'`,
		`SELECT count(*) FROM entities WHERE id='shipping-window'`,
		`SELECT count(*) FROM recall_aliases WHERE entity_id='shipping-window'`,
		`SELECT count(*) FROM memory_fts_v3 WHERE memory_id='retained-manifest'`,
		`SELECT count(*) FROM memory_candidates`,
	} {
		if count := memoryScalar[int](t, m, check); count != 0 {
			t.Fatalf("refused seed persisted data: %s returned %d", check, count)
		}
	}
	if empty := i95MemoryRequest(t, local, http.MethodGet, recall, "", 200); len(empty["entities"].([]any)) != 0 || len(empty["items"].([]any)) != 0 {
		t.Fatalf("forbidden seed became searchable: %#v", empty)
	}
	written := i95MemoryRequest(t, local, http.MethodPost, seed, body, 200)
	result := i95MemoryRequest(t, local, http.MethodGet, recall, "", 200)
	if written["ok"] != true || !strings.Contains(mustJSON(result["items"]), "[mem:retained-manifest@1]") ||
		!strings.Contains(mustJSON(result["entities"]), "shipping-window") {
		t.Fatalf("identical local seed did not publish searchable evidence and alias: %#v / %#v", written, result)
	}
}

func TestIntegrationI95RecallKeepsReadableCitationsWhenAStoredVersionIsUnreadable(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_RECALL_VECTOR", "0")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	i95MemoryRequest(t, server, http.MethodPost, "/api/debug/recall/seed", `{"memoryItems":[
		{"id":"closed-receipt","content":"quartz manifests signed last Monday"},
		{"id":"open-receipt","content":"quartz manifests verified this Friday"}]}`, 200)
	const recall = "/api/debug/recall?q=quartz"
	before := i95MemoryRequest(t, server, http.MethodGet, recall, "", 200)
	if hits := before["items"].([]any); len(hits) != 2 || !strings.Contains(mustJSON(hits), "[mem:closed-receipt@1]") {
		t.Fatalf("expected both old indexed citations: %#v", before)
	}
	memorySQL(t, m, `UPDATE memories SET version='unreadable historical version' WHERE id='closed-receipt'`)
	available := i95MemoryRequest(t, server, http.MethodGet, recall, "", 200)
	if hits := available["items"].([]any); len(hits) != 1 || hits[0].(map[string]any)["cite"] != "[mem:open-receipt@1]" {
		t.Fatalf("a corrupt citation replaced the independently readable record: %#v", available)
	}
	memorySQL(t, m, `UPDATE memories SET version=1 WHERE id='closed-receipt'`)
	if after := i95MemoryRequest(t, server, http.MethodGet, recall, "", 200); !reflect.DeepEqual(after["items"], before["items"]) {
		t.Fatalf("repair changed the stored search ordering, text, or identity: %#v / %#v", before, after)
	}
}

func TestIntegrationI95VectorLookupDoesNotUseAnUnreadableVisibilityLabel(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_RECALL_VECTOR", "1")
	t.Setenv("SIMO_RECALL_R2", "0")
	m := newTestMemory(t)
	server := i95MemoryServer(t, m)
	i95MemoryRequest(t, server, http.MethodPost, "/api/debug/recall/seed",
		`{"memoryItems":[{"id":"fuzzy-citation","content":"calibration historical ledger"}]}`, 200)
	const endpoint = "/api/debug/recall?q=calibratnn"
	before := i95MemoryRequest(t, server, http.MethodGet, endpoint, "", 200)
	if !containsJSON(before["warnings"].([]any), "vector_used") ||
		!strings.Contains(mustJSON(before["items"]), "[mem:fuzzy-citation@1]") {
		t.Fatalf("working vector lookup did not return its historical proof: %#v", before)
	}
	memorySQL(t, m, `ALTER TABLE memories RENAME COLUMN sensitivity TO retained_visibility;
		ALTER TABLE memories ADD COLUMN sensitivity TEXT GENERATED ALWAYS AS (
		CASE WHEN id='fuzzy-citation' THEN json_extract('unreadable archived visibility','$.label') ELSE retained_visibility END) VIRTUAL`)
	degraded := i95MemoryRequest(t, server, http.MethodGet, endpoint, "", 200)
	if len(degraded["items"].([]any)) != 0 || !containsJSON(degraded["warnings"].([]any), "vector_unavailable") ||
		containsJSON(degraded["warnings"].([]any), "vector_used") {
		t.Fatalf("unreadable access classification did not fail vector recall closed: %#v", degraded)
	}
	memorySQL(t, m, `ALTER TABLE memories DROP COLUMN sensitivity;
		ALTER TABLE memories RENAME COLUMN retained_visibility TO sensitivity`)
	if after := i95MemoryRequest(t, server, http.MethodGet, endpoint, "", 200); !reflect.DeepEqual(after["items"], before["items"]) {
		t.Fatalf("recovering the original classification lost or replaced the allowed record: %#v / %#v", before, after)
	}
}
