package memory

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	corememory "simo/internal/core/memory"
)

func TestUnitSol30V3OpinionRetainsAttrAndOwnershipCitations(t *testing.T) {
	tx, mock := sol30MockTx(t)
	const now = int64(900)
	const itemID, scopeID, agentID = "mem-opinion", "ent-domain-session-project", "ent-agent-keeper"
	const content = "我觉得以后应调整会议节奏"
	raw := `["raw:source","session:project"]`
	item := corememory.Item{ID: itemID, Scope: "domain:session-project", Kind: "fact", Content: content, Source: "conversation",
		Authority: "inferred", Confidence: .62, Status: "active", Version: 7, Importance: 5, CreatedAt: 300, UpdatedAt: now}
	candidate := corememory.Candidate{Kind: "fact", OwnerAgent: " agent:keeper ", Assertion: "opinion", AttributedTo: "user",
		Refs: []string{"raw:source", "session:project"}, CanonicalRefs: []string{"can-source"}, Sensitivity: "sensitive"}

	sol30Exec(mock, "INSERT OR IGNORE INTO canonical_units", "can-source", "can-source", content, raw, now)
	sol30Exec(mock, "INSERT INTO memories", itemID, "semantic", "fact", "agent:keeper", "opinion", "user", "", content, `["can-source"]`, raw,
		"conversation", "inferred", .62, "active", 7, 1, 5, 0, now, 300, 0, "sensitive", "v0.3", sqlmock.AnyArg(), 0, "fact", "domain:session-project", "null", 300, now)
	sol30Exec(mock, "INSERT OR IGNORE INTO attribution", &sol30ID{prefix: "attr"}, itemID, "user", .62, now)

	sol30Exec(mock, "INSERT INTO entities", scopeID, "conversation", "project", "project", "agent:keeper", now, now, "domain:session-project", "domain:session-project")
	sol30Exec(mock, "INSERT OR IGNORE INTO entities", agentID, "keeper", "keeper", "agent:keeper", now, now)
	sol30Exec(mock, "UPDATE entity_relations SET valid_to=?", now, scopeID, agentID)
	sol30Exec(mock, "UPDATE recall_edges SET valid_to=?", now, scopeID, now)
	relationID := &sol30ID{prefix: "owner"}
	sol30Exec(mock, "INSERT INTO entity_relations", relationID, scopeID, agentID, `{"sourceItem":"mem-opinion","sourceVersion":7}`, now, now)
	sol30Exec(mock, "INSERT OR REPLACE INTO recall_edges", "forward", scopeID, agentID, itemID, 7, relationID)
	sol30Exec(mock, "INSERT OR REPLACE INTO recall_edges", "reverse", agentID, scopeID, itemID, 7, relationID)

	sol30Exec(mock, "INSERT OR IGNORE INTO entities", scopeID, scopeID, scopeID, "agent:keeper", now, now)
	sol30Exec(mock, "INSERT OR IGNORE INTO memory_entities", itemID, scopeID)
	sol30ExpectV3Index(mock, itemID, scopeID, content, 7)
	sol30ExpectPyramidEmpty(mock, itemID)
	if err := (&Module{}).syncV3Tx(t.Context(), tx, candidate, item, now); err != nil {
		t.Fatalf("sync attributed opinion: %v", err)
	}
}

func TestUnitSol30V3FactCollisionPreservesOpenDispute(t *testing.T) {
	tx, mock := sol30MockTx(t)
	const now = int64(400)
	const itemID, factKey, content = "mem-new", "project|code|{}", "项目代号是墨池"
	item := corememory.Item{ID: itemID, Kind: "fact", Scope: "global", Content: content, Source: "conversation",
		Authority: "inferred", Confidence: .62, Status: "active", Version: 1, Importance: 5, CreatedAt: now, UpdatedAt: now}
	candidate := corememory.Candidate{Kind: "fact", FactKey: factKey, Refs: []string{"raw:source"}, CanonicalRefs: []string{"can-source"}}
	raw := `["raw:source"]`

	sol30Exec(mock, "INSERT OR IGNORE INTO canonical_units", "can-source", "can-source", content, raw, now)
	sol30Query(mock, "WHERE type='semantic' AND status='active' AND fact_key=? AND id<>? LIMIT 1", factKey, itemID).
		WillReturnRows(sol30Rows("id content").AddRow("mem-prior", "项目代号是蓝鹭"))
	sol30Exec(mock, "VALUES (?, 'fact_contradiction', ?, ?, 'open', 'defer', '同 factKey 不同值', ?, ?)", &sol30ID{prefix: "conf"}, "mem-prior", itemID, now, now)
	sol30Exec(mock, "INSERT INTO memories", itemID, "semantic", "fact", "agent:simo", "fact", "", factKey, content, `["can-source"]`, raw,
		"conversation", "inferred", .62, "disputed", 1, 1, 5, 0, now, now, 0, "normal", "v0.3", sqlmock.AnyArg(), 0, "fact", "global", `["mem-prior"]`, now, now)
	sol30Exec(mock, "INSERT OR IGNORE INTO entities", "ent-global", "ent-global", "ent-global", "agent:simo", now, now)
	sol30Exec(mock, "INSERT OR IGNORE INTO memory_entities", itemID, "ent-global")
	sol30Exec(mock, "INSERT INTO entity_facts", factKey, "ent-global", "", now, `["mem-new"]`, now)
	sol30ExpectV3Index(mock, itemID, "ent-global", content, 1)
	sol30Exec(mock, "VALUES (?, 'fact_contradiction', ?, ?, 'open', 'legacy conflict', ?, ?)", "conf-mem-new-mem-prior", itemID, "mem-prior", now, now)
	sol30ExpectPyramidEmpty(mock, itemID)
	if err := (&Module{}).syncV3Tx(t.Context(), tx, candidate, item, now); err != nil {
		t.Fatalf("sync conflicting fact: %v", err)
	}
}
