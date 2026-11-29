package memory

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	corememory "simo/internal/core/memory"
)

func TestUnitFactAssertionProjectsAuthorizedOutcomeAndAudit(t *testing.T) {
	const scope, subject, factKey = "domain:shared", "ent-poster", "poster|colour"
	const content = "Poster is blue"
	for _, tc := range []struct{ outcome, status, prior string }{
		{"accepted", "active", ""}, {"merged", "active", content}, {"disputed", "disputed", "Poster is red"},
	} {
		t.Run(tc.outcome, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			mock.ExpectBegin()
			a := sqlmock.AnyArg()
			idGen, conflictGen := &sol30ID{prefix: "mem"}, &sol30ID{prefix: "conf"}
			var id, active, conflict driver.Value = idGen, idGen, ""
			disputed, links := driver.Value(`[]`), "null"
			source, confidence := "conversation", .8
			version, strength := 1, 0
			raw, canonical := `["raw:new"]`, `["can-new"]`
			sol30Query(mock, "FROM memory_candidates WHERE candidate_key=?", a).WillReturnRows(sol30Rows("item_id status conflict_id"))
			rows := sol30Rows("id canonical_refs_json raw_refs_json fact_key")
			if tc.prior != "" {
				rows.AddRow("old", `["can-old"]`, `["raw-1"]`, factKey)
			}
			sol30Query(mock, "m.legacy_scope=? AND m.owner_agent=? AND m.sensitivity=?", scope, "agent:guide", "normal",
				factKey, subject, "incoming", "incoming", "fact", subject, subject, factKey).WillReturnRows(rows)
			if tc.prior != "" {
				sol30Query(mock, "FROM memory_items WHERE id = ? AND scope = ?", "old", scope).WillReturnRows(sol30Rows(sol30ItemCols).
					AddRow(sol30LegacyItem("old", "fact", scope, "legacy", tc.prior, "active", 5)...))
			}
			switch tc.outcome {
			case "merged":
				id, active = "old", "old"
				source, version, strength, links = "user", 2, 1, `[]`
				raw, canonical = `["raw-1","raw:new"]`, `["can-old","can-new"]`
				sol30Exec(mock, "UPDATE memory_items SET", "fact", scope, "legacy", content, source, "inferred", confidence,
					tc.status, version, 5, strength, raw, links, 100, a, id)
			case "disputed":
				sol30Query(mock, "JOIN memory_conflicts p ON p.item_b=m.id AND p.item_a=?", "old", content, factKey, subject, scope, "agent:guide", "normal").
					WillReturnRows(sol30Rows("id canonical_refs_json raw_refs_json conflict_id"))
				active, conflict, disputed, links = "", conflictGen, sol30ConflictLink{idGen}, `["old"]`
			}
			if tc.outcome != "merged" {
				sol30Exec(mock, "INSERT INTO memory_items", id, "fact", scope, "incoming", content, source, "inferred", confidence,
					tc.status, version, 5, strength, raw, links, a, a, a)
			}
			sol30ExpectLegacyIndex(mock, id, content)
			sol30Exec(mock, "INSERT OR IGNORE INTO canonical_units", "can-new", "can-new", content, `["raw:new"]`, a)
			var created driver.Value = a
			if tc.outcome == "merged" {
				created = 100
			}
			sol30Exec(mock, "INSERT INTO memories", id, "semantic", "fact", "agent:guide", "fact", "", factKey, content, canonical, raw,
				source, "inferred", confidence, tc.status, version, 1, 5, strength, a, created, 0, "normal", "v0.3", a, 0, "fact", scope, links, created, a, subject)
			sol30Exec(mock, "INSERT OR IGNORE INTO entities", subject, subject, subject, "agent:guide", a, a)
			sol30Exec(mock, "INSERT OR IGNORE INTO memory_entities", id, subject)
			sol30Exec(mock, "INSERT INTO entity_facts", factKey, subject, active, a, disputed, a, scope, "agent:guide", "normal")
			sol30ExpectV3Index(mock, id, subject, content, version)
			sol30ExpectPyramidEmpty(mock, id)
			if tc.outcome == "disputed" {
				sol30Exec(mock, "INSERT INTO memory_conflicts", conflict, "old", id, "同 factKey 不同值", a)
				sol30Exec(mock, "INSERT INTO conflicts", conflict, "old", id, "同 factKey 不同值", a, a)
			}
			sol30Exec(mock, "INSERT INTO memory_candidates", &sol30ID{prefix: "cand"}, "fact", scope, content, "conversation", "inferred", .8, `["raw:new"]`,
				tc.outcome, id, conflict, a, a, "", "agent:guide", factKey, `["can-new"]`, `["ent-poster"]`)
			mock.ExpectCommit()

			got, err := m.Submit(t.Context(), corememory.Candidate{Scope: scope, Key: "incoming", FactKey: factKey, Content: content, OwnerAgent: "guide",
				EntityRefs: []string{subject}, Refs: []string{"raw:new"}, CanonicalRefs: []string{"can-new"}})
			if err != nil || got.Outcome != tc.outcome || got.Item.Status != tc.status || got.Item.Version != version ||
				(got.ConflictID != "") != (tc.outcome == "disputed") {
				t.Fatalf("fact assertion returned %+v, %v", got, err)
			}
			if tc.outcome == "merged" && (got.Item.ID != "old" || !reflect.DeepEqual(got.Item.Refs, []string{"raw-1", "raw:new"}) || got.Item.Strength != 1) {
				t.Fatalf("merge lost the original identity/version or provenance: %+v", got)
			}
		})
	}
}

func TestUnitFactAssertionReturnsOriginalReceiptOnReplay(t *testing.T) {
	m, mock, _ := sol95Module(t)
	mock.ExpectBegin()
	sol30Query(mock, "FROM memory_candidates WHERE candidate_key=?", sqlmock.AnyArg()).WillReturnRows(
		sol30Rows("item_id status conflict_id").AddRow("old", "disputed", "conflict-original"))
	sol30Query(mock, "FROM memory_items WHERE id = ?", "old").WillReturnRows(sol30Rows(sol30ItemCols).
		AddRow(sol30LegacyItem("old", "fact", "global", "title", "Poster is blue", "disputed", 5)...))
	mock.ExpectCommit()
	got, err := m.Submit(t.Context(), corememory.Candidate{FactKey: "poster|colour", Content: "Poster is blue", Refs: []string{"raw:same"}})
	if err != nil || got.Item.ID != "old" || got.Outcome != "disputed" || got.ConflictID != "conflict-original" {
		t.Fatalf("retry generated a different receipt: %+v, %v", got, err)
	}
}

func TestUnitFactAssertionRollsBackBeforeWritingWhenReadFails(t *testing.T) {
	for _, stage := range []string{"receipt", "fact slot"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			fault := errors.New("fact storage unavailable")
			mock.ExpectBegin()
			key := sqlmock.AnyArg()
			receipt := sol30Query(mock, "SELECT item_id,status,conflict_id FROM memory_candidates WHERE candidate_key=?", key)
			if stage == "receipt" {
				receipt.WillReturnError(fault)
			} else {
				receipt.WillReturnRows(sol30Rows("item_id status conflict_id"))
				sol30Query(mock, "m.legacy_scope=? AND m.owner_agent=? AND m.sensitivity=?", "domain:shared", "agent:guide", "sensitive",
					"poster|colour", "ent-poster", "second", "second", "fact", "ent-poster", "ent-poster", "poster|colour").WillReturnError(fault)
			}
			mock.ExpectRollback()
			got, err := m.Submit(t.Context(), corememory.Candidate{Scope: "domain:shared", OwnerAgent: "guide", Sensitivity: "sensitive", Key: "second",
				FactKey: "poster|colour", EntityRefs: []string{"ent-poster"}, Content: "Poster is red"})
			if !errors.Is(err, fault) || got.Item.ID != "" || got.Outcome != "" || got.ConflictID != "" {
				t.Fatalf("incomplete assertion returned a receipt: %+v, %v", got, err)
			}
		})
	}
}

func TestUnitLegacyFactAdoptionRollsBackWhenTimelineMoveFails(t *testing.T) {
	const id, oldKey, newKey, subject, scope = "legacy", "legacy|computed", "poster|colour", "ent-poster", "domain:project"
	const now = int64(100)
	for _, stage := range []string{"new slot", "old slot"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			unavailable := errors.New("timeline write failed")
			c := corememory.Candidate{FactKey: newKey, Scope: scope, OwnerAgent: "agent:guide", Sensitivity: "sensitive"}
			mock.ExpectBegin()
			sol30Exec(mock, "UPDATE memories SET fact_key=?,fact_subject=? WHERE id=?", newKey, subject, id)
			args := []driver.Value{newKey, subject, now, scope, c.OwnerAgent, c.Sensitivity, id}
			if stage == "new slot" {
				sol95FailExec(mock, "INSERT INTO entity_facts", unavailable, args...)
			} else {
				sol30Exec(mock, "INSERT INTO entity_facts", args...)
				sol30Exec(mock, "DELETE FROM entity_facts WHERE fact_key=? AND active_memory_id=? AND disputed_memory_ids_json='[]'", oldKey, id)
				sol95FailExec(mock, "UPDATE entity_facts SET active_memory_id='',updated_at=? WHERE fact_key=? AND active_memory_id=?", unavailable, now, oldKey, id)
			}
			mock.ExpectRollback()
			err := m.store.Write(t.Context(), func(tx *sql.Tx) error {
				return adoptLegacyFactSlot(t.Context(), tx, c, corememory.Item{ID: id}, subject, oldKey, now)
			})
			if !errors.Is(err, unavailable) {
				t.Fatalf("failed timeline move returned %v", err)
			}
		})
	}
}
