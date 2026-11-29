package memory

import (
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	corememory "simo/internal/core/memory"
)

func TestUnitSol95OwnerSwitchRollsBackIncompleteGraphAndReusesRelationOnRetry(t *testing.T) {
	m, mock, _ := sol95Module(t)
	const scope, mount, agent, owner = "task:render", "ent-task-render", "ent-agent-reviewer", "agent:reviewer"
	item := corememory.Item{ID: "completed", Scope: scope, Version: 7}
	relation := &sol30ID{prefix: "owner"}
	down := errors.New("reverse ownership edge unavailable")
	for i, now := range []int64{170, 190} {
		mock.ExpectBegin()
		sol30Exec(mock, "name=CASE WHEN entities.name IN(entities.id,?) THEN excluded.name ELSE entities.name END",
			mount, "task", "render", "render", owner, now, now, scope, scope)
		sol30Exec(mock, "INSERT OR IGNORE INTO entities", agent, "reviewer", "reviewer", owner, now, now)
		sol30Exec(mock, "WHERE from_entity=? AND rel_type='owned_by' AND source='memory_scope' AND to_entity<>? AND valid_to=0",
			now, mount, agent)
		sol30Exec(mock, "WHERE from_entity=? AND rel_type='owned_by' AND source='memory_scope' AND valid_to=?",
			now, mount, now)
		sol30Exec(mock, "valid_from=CASE WHEN entity_relations.valid_to>0 THEN excluded.valid_from ELSE entity_relations.valid_from END,valid_to=0",
			relation, mount, agent, `{"sourceItem":"completed","sourceVersion":7}`, now, now)
		const edge = "INSERT OR REPLACE INTO recall_edges"
		sol30Exec(mock, edge, "forward", mount, agent, item.ID, item.Version, relation)
		if i == 0 {
			sol95FailExec(mock, edge, down, "reverse", agent, mount, item.ID, item.Version, relation)
			mock.ExpectRollback()
		} else {
			sol30Exec(mock, edge, "reverse", agent, mount, item.ID, item.Version, relation)
			mock.ExpectCommit()
		}
		err := m.store.Write(t.Context(), func(tx *sql.Tx) error {
			return syncScopeOwnership(t.Context(), tx, item, " reviewer ", now)
		})
		if (i == 0 && !errors.Is(err, down)) || (i == 1 && err != nil) {
			t.Fatalf("owner switch attempt %d returned %v", i+1, err)
		}
	}
}

func TestUnitSol95LegacyReplayAfterV3LookupFailureMergesOriginalIDOnce(t *testing.T) {
	m, mock, _ := sol95Module(t)
	const (
		id      = "old"
		content = "展板用途是教育"
		factKey = "legacy|bc71bf1e25fd378e4d51158bcc6e1919"
	)
	a := sqlmock.AnyArg()
	down := errors.New("V3 fact index unavailable")
	for _, retry := range []bool{false, true} {
		mock.ExpectBegin()
		sol30Query(mock, "FROM memory_items WHERE id = ?", id).WillReturnRows(sol30Rows(sol30ItemCols).
			AddRow(sol30LegacyItem(id, "fact", "global", "purpose", content, "active", 6)...))
		sol30ExpectLegacyHistory(mock, "fact", "global", content)
		sol30Exec(mock, "UPDATE memory_items SET", "fact", "global", "purpose", content, "user", "inferred", .7,
			"active", 3, 6, 0, `["raw-1"]`, `[]`, 100, a, id)
		sol30ExpectLegacyIndex(mock, id, content)
		sol30Exec(mock, "INSERT OR IGNORE INTO canonical_units", "can-original", "can-original", content, `["raw-1"]`, a)
		factRead := sol30Query(mock, "WHERE type='semantic' AND status='active' AND fact_key=? AND id<>? LIMIT 1", factKey, id)
		if retry {
			factRead.WillReturnRows(sol30Rows("id content"))
			sol30Exec(mock, "INSERT INTO memories", id, "semantic", "fact", "agent:simo", "fact", "", factKey, content, `["can-original"]`,
				`["raw-1"]`, "user", "inferred", .7, "active", 3, 1, 6, 0, a, 100, 0, "normal", "v0.3", a, 0, "fact", "global", `[]`, 100, a)
			sol30Exec(mock, "INSERT OR IGNORE INTO entities", "ent-global", "ent-global", "ent-global", "agent:simo", a, a)
			sol30Exec(mock, "INSERT OR IGNORE INTO memory_entities", id, "ent-global")
			sol30Exec(mock, "INSERT INTO entity_facts", factKey, "ent-global", id, a, `[]`, a)
			sol30ExpectV3Index(mock, id, "ent-global", content, 3)
			sol30ExpectPyramidEmpty(mock, id)
			sol30Exec(mock, "INSERT INTO memory_candidates", &sol30ID{prefix: "cand"}, "add", "fact", "global", content,
				"conversation", "inferred", .6, `["raw-1"]`, 0, "merged", id, "", a)
			mock.ExpectCommit()
		} else {
			factRead.WillReturnError(down)
			mock.ExpectRollback()
		}
		got, err := m.Submit(t.Context(), corememory.Candidate{TargetID: id, Kind: "fact", Content: content,
			Confidence: .6, CanonicalRefs: []string{"can-original"}, Refs: []string{"raw-1"}})
		if !retry {
			if !errors.Is(err, down) || got.Outcome != "" || got.Item.ID != "" {
				t.Fatalf("failed upgrade returned %#v, %v", got, err)
			}
		} else if err != nil || got.Outcome != "merged" || got.Item.ID != id || got.Item.Version != 3 ||
			got.Item.Source != "user" || got.Item.Confidence != .7 || !reflect.DeepEqual(got.Item.Refs, []string{"raw-1"}) {
			t.Fatalf("old memory retry returned %#v, %v", got, err)
		}
	}
}
