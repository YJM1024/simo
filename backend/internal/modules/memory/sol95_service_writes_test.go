package memory

import (
	"database/sql/driver"
	"errors"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	corememory "simo/internal/core/memory"
)

func TestUnitSol95SubmitCommitsReceiptWithDerivedIndexesOrReturnsNoSuccess(t *testing.T) {
	for _, stage := range []string{"commit", "receipt write fails", "commit fails"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, events := sol95Module(t)
			mock.ExpectBegin()
			id := &sol30ID{prefix: "mem"}
			a := sqlmock.AnyArg()
			down := errors.New("candidate persistence unavailable")
			sol30Query(mock, "WHERE status = 'active' AND scope = ? AND kind = ? AND key = ?", "global", "preference", "drink").
				WillReturnRows(sol30Rows(sol30ItemCols))
			sol30Exec(mock, "INSERT INTO memory_items", id, "preference", "global", "drink", "喜欢茶", "conversation", "inferred",
				.8, "active", 1, 6, 0, `["raw:1"]`, "null", a, a, a)
			sol30ExpectLegacyIndex(mock, id, "喜欢茶")
			sol30ExpectV3Preference(mock, id, "global", "喜欢茶", "conversation", "inferred", "active", 1, 6, .8, `["raw:1"]`, nil)
			receiptArgs := []driver.Value{&sol30ID{prefix: "cand"}, "update", "preference", "global", "喜欢茶", "conversation", "inferred",
				.8, `["raw:1"]`, 0, "accepted", id, "", a}
			switch stage {
			case "receipt write fails":
				sol95FailExec(mock, "INSERT INTO memory_candidates", down, receiptArgs...)
				mock.ExpectRollback()
			case "commit fails":
				sol30Exec(mock, "INSERT INTO memory_candidates", receiptArgs...)
				mock.ExpectCommit().WillReturnError(down)
			default:
				sol30Exec(mock, "INSERT INTO memory_candidates", receiptArgs...)
				mock.ExpectCommit()
			}
			got, err := m.Submit(t.Context(), corememory.Candidate{
				Mode: "Replace", Kind: "preference", Key: "drink", Content: "喜欢茶", Importance: 6, Refs: []string{"raw:1"},
			})
			if stage != "commit" {
				if !errors.Is(err, down) || got.Item.ID != "" || got.Outcome != "" || got.ConflictID != "" || len(events.log) != 0 {
					t.Fatalf("uncommitted submission returned %#v, %v, events %#v", got, err, events.log)
				}
				return
			}
			if err != nil || got.Outcome != "accepted" || got.Item.ID != id.value || got.Item.Version != 1 ||
				got.Item.Status != "active" || got.Item.Scope != "global" || !reflect.DeepEqual(got.Item.Refs, []string{"raw:1"}) {
				t.Fatalf("committed submission %#v, %v", got, err)
			}
		})
	}
}

func sol95ExpectExistingWriteTarget(mock sqlmock.Sqlmock, mode, kind string) *sqlmock.ExpectedQuery {
	if mode == "retract" {
		return sol30Query(mock, "AND i.kind=? AND i.key=?", "global", "agent:simo", "simo", "normal", kind, "slot")
	}
	return sol30Query(mock, "WHERE status = 'active' AND scope = ? AND kind = ? AND key = ?", "global", kind, "slot")
}

func TestUnitSol95SubmitRequiresHistoryBeforeReplacingExistingEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, kind, mode, authority, newContent string
	}{
		{"retraction", "fact", "retract", "inferred", ""},
		{"identical replacement", "preference", "replace", "inferred", "喜欢咖啡"},
		{"different preference replacement", "preference", "replace", "inferred", "喜欢茶"},
		{"contradictory preference replacement", "preference", "replace", "inferred", "不喜欢咖啡"},
		{"identical assertion", "preference", "assert", "inferred", "喜欢咖啡"},
		{"different preference assertion", "preference", "assert", "inferred", "喜欢茶"},
		{"contradictory preference assertion", "preference", "assert", "inferred", "不喜欢咖啡"},
		{"authority upgrade", "fact", "assert", "user_confirmed", "展品用途是教育"},
		{"equal authority disagreement", "fact", "assert", "inferred", "展品用途是教育"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			down := errors.New("version history unavailable")
			oldContent := "喜欢咖啡"
			if tc.kind == "fact" {
				oldContent = "展品用途是演示"
			}
			mock.ExpectBegin()
			sol95ExpectExistingWriteTarget(mock, tc.mode, tc.kind).
				WillReturnRows(sol30Rows(sol30ItemCols).
					AddRow(sol30LegacyItem("old", tc.kind, "global", "slot", oldContent, "active", 5)...))
			sol95FailExec(mock, "INSERT INTO memory_item_history", down, "old", tc.kind, "global", oldContent,
				"user", "inferred", .7, "active", 2, `["raw-1"]`, 100, 200)
			mock.ExpectRollback()
			got, err := m.Submit(t.Context(), corememory.Candidate{Kind: tc.kind, Mode: tc.mode, Content: tc.newContent, Key: "slot", Authority: tc.authority})
			if !errors.Is(err, down) || got.Item.ID != "" || got.Outcome != "" || got.ConflictID != "" {
				t.Fatalf("history failure returned %#v, %v", got, err)
			}
		})
	}
}

func TestUnitSol95SubmitPreservesDisagreementForExplicitFactReplacement(t *testing.T) {
	for _, tc := range []struct{ mode, authority, op string }{
		{"replace", "user_confirmed", "update"}, {"assert", "inferred", "add"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			mock.ExpectBegin()
			a := sqlmock.AnyArg()
			newID := &sol30ID{prefix: "mem"}
			conflictID := &sol30ID{prefix: "conf"}
			const scope, entity, key = "domain:exhibit", "ent-domain-exhibit", "color"
			const oldContent, newContent = "展板是红色", "展板是蓝色"
			candidateFactKey := ""
			factKey := "legacy|" + contentHash(newContent)
			if tc.mode == "replace" {
				candidateFactKey = "poster|color|{}"
				factKey = candidateFactKey
			}
			sol30Query(mock, "WHERE status = 'active' AND scope = ? AND kind = ? AND key = ?", scope, "fact", key).
				WillReturnRows(sol30Rows(sol30ItemCols).AddRow(sol30LegacyItem("old", "fact", scope, key, oldContent, "active", 5)...))
			sol30ExpectLegacyHistory(mock, "fact", scope, oldContent)
			sol30Exec(mock, "UPDATE memory_items SET", "fact", scope, key, oldContent, "user", "inferred", .7, "disputed", 2, 5, 0,
				`["raw-1"]`, sol30ConflictLink{newID}, 100, a, "old")
			sol30ExpectLegacyIndex(mock, "old", oldContent)
			sol30Exec(mock, "UPDATE memories SET status=?,version=?,updated_at=?,conflict_with_json=? WHERE id=?", "disputed", 2, a, sol30ConflictLink{newID}, "old")
			sol30Exec(mock, "UPDATE entity_facts SET active_memory_id='',updated_at=? WHERE active_memory_id=?", a, "old")
			sol30ExpectPyramidEmpty(mock, "old")
			sol30Exec(mock, "INSERT INTO memory_items", newID, "fact", scope, key, newContent, "user", tc.authority, .8,
				"disputed", 1, 5, 0, `["raw-2"]`, `["old"]`, a, a, a)
			sol30ExpectLegacyIndex(mock, newID, newContent)
			sol30Exec(mock, "INSERT INTO memory_conflicts", conflictID, "old", newID, "semantic", a)
			sol30Exec(mock, "INSERT OR IGNORE INTO canonical_units", "can-blue", "can-blue", newContent, `["raw-2"]`, a)
			sol30Exec(mock, "INSERT INTO memories", newID, "semantic", "fact", "agent:simo", "fact", "", factKey, newContent,
				`["can-blue"]`, `["raw-2"]`, "user", tc.authority, .8, "disputed", 1, 1, 5, 0, a, a, 0,
				"normal", "v0.3", a, 0, "fact", scope, `["old"]`, a, a, entity)
			sol30Exec(mock, "INSERT OR IGNORE INTO entities", entity, entity, entity, "agent:simo", a, a)
			sol30Exec(mock, "INSERT OR IGNORE INTO memory_entities", newID, entity)
			sol30Exec(mock, "INSERT INTO entity_facts", factKey, entity, "", a, sol30ConflictLink{newID}, a, scope, "agent:simo", "normal")
			sol30ExpectV3Index(mock, newID, entity, newContent, 1)
			sol30ExpectPyramidEmpty(mock, newID)
			sol30Exec(mock, "INSERT INTO conflicts", conflictID, "old", newID, "legacy conflict", a, a)
			sol30Exec(mock, "INSERT INTO memory_candidates", &sol30ID{prefix: "cand"}, tc.op, "fact", scope, newContent, "user", tc.authority, .8,
				`["raw-2"]`, 0, "disputed", newID, conflictID, a)
			mock.ExpectCommit()

			got, err := m.Submit(t.Context(), corememory.Candidate{Kind: "fact", Scope: scope, Key: key, FactKey: candidateFactKey,
				Content: newContent, Mode: tc.mode, Source: "user", Authority: tc.authority, Refs: []string{"raw-2"},
				CanonicalRefs: []string{"can-blue"}})
			if err != nil || got.Outcome != "disputed" || got.ConflictID != conflictID.value ||
				got.Item.Content != newContent || got.Item.Status != "disputed" || !reflect.DeepEqual(got.Item.ConflictWith, []string{"old"}) {
				t.Fatalf("fact conflict %#v, %v", got, err)
			}
		})
	}
}

func TestUnitSol95SubmitRollsBackWhenUpdatingLegacyVersionFails(t *testing.T) {
	for _, tc := range []struct {
		mode, kind, oldText, change, inputAuthor, outSource, outAuthor, outStatus string
	}{
		{"retract", "fact", "当前计划", "", "inferred", "user", "inferred", "retracted"},
		{"replace", "preference", "喜欢咖啡", "喜欢咖啡", "user_confirmed", "user", "inferred", "active"},
		{"replace", "preference", "喜欢咖啡", "喜欢茶", "user_confirmed", "tool", "user_confirmed", "active"},
		{"assert", "preference", "喜欢咖啡", "喜欢咖啡", "user_confirmed", "user", "inferred", "active"},
		{"assert", "preference", "喜欢咖啡", "喜欢茶", "user_confirmed", "tool", "user_confirmed", "active"},
		{"assert", "fact", "展板是红色", "展板是蓝色", "user_confirmed", "user", "inferred", "retracted"},
	} {
		t.Run(tc.mode+"/"+tc.kind+"/"+tc.change, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			mock.ExpectBegin()
			down := errors.New("legacy version unavailable")
			sol95ExpectExistingWriteTarget(mock, tc.mode, tc.kind).
				WillReturnRows(sol30Rows(sol30ItemCols).AddRow(sol30LegacyItem("old", tc.kind, "global", "slot", tc.oldText, "active", 5)...))
			sol30ExpectLegacyHistory(mock, tc.kind, "global", tc.oldText)
			text := tc.oldText
			confidence := .7
			if tc.outSource == "tool" {
				text = tc.change
				confidence = .8
			} else if tc.mode == "assert" && tc.kind == "preference" {
				confidence = .8
			}
			sol95FailExec(mock, "UPDATE memory_items SET", down, tc.kind, "global", "slot", text, tc.outSource, tc.outAuthor,
				confidence, tc.outStatus, 3, 5, 0, `["raw-1"]`, `[]`, 100, sqlmock.AnyArg(), "old")
			mock.ExpectRollback()
			out, err := m.Submit(t.Context(), corememory.Candidate{Mode: tc.mode, Kind: tc.kind,
				Key: "slot", Content: tc.change, Source: "tool", Authority: tc.inputAuthor})
			if !errors.Is(err, down) || out.Outcome != "" || out.Item.ID != "" {
				t.Fatalf("failed version update %#v, %v", out, err)
			}
		})
	}
}
