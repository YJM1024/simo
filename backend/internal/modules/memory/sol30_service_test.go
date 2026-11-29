package memory

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	corememory "simo/internal/core/memory"
	"simo/internal/core/store"
	"simo/internal/platform/sqlite"
)

const sol30ItemCols = "id kind scope key content source authority confidence status version importance strength refs conflict_with created_at updated_at"

func sol30LegacyItem(id, kind, scope, key, content, status string, importance int) []driver.Value {
	return []driver.Value{id, kind, scope, key, content, "user", "inferred", 0.7, status, 2, importance, 0, `["raw-1"]`, `[]`, int64(100), int64(200)}
}

func TestUnitSol30MemorySearchDeniesInvalidScopes(t *testing.T) {
	m := &Module{}
	got, err := m.Search(t.Context(), corememory.SearchRequest{Query: " term ", Scopes: []string{"invalid", " "}, Limit: 500})
	if err != nil || got.Items == nil || len(got.Items) != 0 || len(got.Scopes) != 0 || got.Query != "term" || got.Budget != 1600 {
		t.Fatalf("invalid scopes returned %#v, %v", got, err)
	}
}

func TestUnitSol30MemoryScoringRecencyStrengthAndRelevance(t *testing.T) {
	now := time.Now().UnixMilli()
	day := (24 * time.Hour).Milliseconds()
	ranked := scoreItem(corememory.Item{Importance: 2, UpdatedAt: now + day, Strength: 9}, -.05, now, true)
	stale := scoreItem(corememory.Item{Importance: 8, UpdatedAt: now - 90*day, Strength: 1}, 0, now, false)
	if ranked.Recency != 1 || ranked.Strength != 1 || ranked.Relevance < .95 || ranked.Relevance > 1 || ranked.Importance != .2 {
		t.Fatalf("ranking factors %#v", ranked)
	}
	if stale.Recency < .049 || stale.Recency > .05 || stale.Strength != .2 || stale.Relevance != .5 || ranked.Total <= stale.Total {
		t.Fatalf("stale ranking %#v, stronger hit %#v", stale, ranked)
	}
}

func TestUnitSol30MemoryInvalidCandidates(t *testing.T) {
	for _, tc := range []struct {
		name string
		item corememory.Candidate
		msg  string
	}{
		{"unattributed opinion", corememory.Candidate{Content: "观点", Assertion: "opinion", AttributedTo: " "}, "归属"},
		{"blank content", corememory.Candidate{Content: " \n "}, "不能为空"},
		{"rune limit", corememory.Candidate{Content: strings.Repeat("记", 2001)}, "2000"},
		{"scope family is read only", corememory.Candidate{Content: "确定", Scope: "domain:"}, "作用域"},
		{"invalid mode", corememory.Candidate{Content: "确定", Mode: "delete"}, "模式"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &Module{}
			var got corememory.SubmitResult
			err := m.submitCandidateTx(t.Context(), nil, tc.item, &got)
			if err == nil || !strings.Contains(err.Error(), tc.msg) || got.Item.ID != "" || got.Outcome != "" {
				t.Fatalf("submission returned %#v, %v", got, err)
			}
		})
	}
	t.Run("unopened store returns no successful result", func(t *testing.T) {
		m := &Module{store: store.New(new(sqlite.DB))}
		got, err := m.Submit(t.Context(), corememory.Candidate{Content: "项目事实"})
		if err == nil || got.Item.ID != "" || got.Outcome != "" {
			t.Fatalf("submission with unavailable store returned %#v, %v", got, err)
		}
	})
	t.Run("missing retract target records ignored attempt", func(t *testing.T) {
		tx, mock := sol30MockTx(t)
		m := &Module{}
		sol30Query(mock, "FROM memory_items WHERE id = ?", "missing").WillReturnRows(sol30Rows(sol30ItemCols))
		sol30Exec(mock, "INSERT INTO memory_candidates", &sol30ID{prefix: "cand"}, "retract", "fact", "global", "", "conversation", "inferred", .8, "null", 0, "ignored", "", "", sqlmock.AnyArg())
		var got corememory.SubmitResult
		err := m.submitCandidateTx(t.Context(), tx, corememory.Candidate{Mode: " RETRACT ", TargetID: "missing"}, &got)
		if err != nil || got.Outcome != "ignored" || got.Item.ID != "" {
			t.Fatalf("missing retract returned %#v, %v", got, err)
		}
	})
	t.Run("target failure precedes any write", func(t *testing.T) {
		tx, mock := sol30MockTx(t)
		failed := errors.New("target lookup unavailable")
		sol30Query(mock, "WHERE status = 'active' AND scope = ? AND kind = ? AND content = ?", "task:kitchen", "fact", "Coffee").
			WillReturnError(failed)
		var got corememory.SubmitResult
		err := (&Module{}).submitCandidateTx(t.Context(), tx, corememory.Candidate{Scope: " task:kitchen ", Kind: "FACT", Content: " Coffee "}, &got)
		if !errors.Is(err, failed) || got.Outcome != "" {
			t.Fatalf("lookup error %#v, %v", got, err)
		}
	})
}

func sol30ExpectLegacyHistory(mock sqlmock.Sqlmock, kind, scope, content string) {
	sol30Exec(mock, "INSERT INTO memory_item_history", "old", kind, scope, content, "user", "inferred", .7, "active", 2, `["raw-1"]`, 100, 200)
}

func sol30ExpectLegacyIndex(mock sqlmock.Sqlmock, id driver.Value, content string) {
	sol30Exec(mock, "DELETE FROM memory_fts WHERE item_id = ?", id)
	sol30Exec(mock, "INSERT INTO memory_fts(item_id, content)", id, content)
}

func sol30ExpectPyramidEmpty(mock sqlmock.Sqlmock, id driver.Value) {
	sol30Query(mock, "SELECT (rowid-1)/? FROM memories WHERE id=?", 16, id).
		WillReturnRows(sol30Rows("bucket").AddRow(0))
	sol30Query(mock, "WHERE m.rowid>=? AND m.rowid<? AND m.status IN('active','disputed')", 1, 17).
		WillReturnRows(sol30Rows("id version content type status sensitivity entity kind")).RowsWillBeClosed()
	sol30Query(mock, "FROM pyramid_nodes WHERE config_version>=? AND config_version<? AND status='active'", "sources:v1:0:", "sources:v1:0:\uffff").
		WillReturnRows(sol30Rows("id config_version")).RowsWillBeClosed()
}

func TestUnitSol30MemoryRetractionPreservesOriginalProvenance(t *testing.T) {
	tx, mock := sol30MockTx(t)
	a := sqlmock.AnyArg()
	scope := "domain:archive"
	sol30Query(mock, "FROM memory_items WHERE id = ?", "old").WillReturnRows(sol30Rows(sol30ItemCols).
		AddRow(sol30LegacyItem("old", "fact", scope, "delivery", "旧交付日期", "active", 5)...))
	sol30ExpectLegacyHistory(mock, "fact", scope, "旧交付日期")
	sol30Exec(mock, "UPDATE memory_items SET", "fact", scope, "delivery", "旧交付日期", "user", "inferred", .7, "retracted", 3, 5, 0, `["raw-1"]`, `[]`, 100, a, "old")
	sol30ExpectLegacyIndex(mock, "old", "旧交付日期")
	sol30Exec(mock, "UPDATE memories SET status=?,version=?,updated_at=?,conflict_with_json=? WHERE id=?", "retracted", 3, a, `[]`, "old")
	sol30Exec(mock, "UPDATE entity_facts SET active_memory_id='',updated_at=? WHERE active_memory_id=?", a, "old")
	sol30Exec(mock, "DELETE FROM memory_fts_v3 WHERE memory_id=?", "old")
	sol30Exec(mock, "UPDATE pyramid_nodes SET status='stale',invalid_at=? WHERE level=0", a, "old")
	sol30ExpectPyramidEmpty(mock, "old")
	sol30Exec(mock, "INSERT INTO memory_candidates", &sol30ID{prefix: "cand"}, "retract", "fact", "global", "", "tool", "system_verified", .8, "null", 0, "retracted", "old", "", a)

	var got corememory.SubmitResult
	err := (&Module{}).submitCandidateTx(t.Context(), tx, corememory.Candidate{TargetID: "old", Mode: "retract", Source: "tool", Authority: "system_verified"}, &got)
	item := got.Item
	if err != nil || got.Outcome != "retracted" || item.ID != "old" || item.Status != "retracted" || item.Version != 3 ||
		item.Source != "user" || item.Authority != "inferred" || item.Scope != scope || !reflect.DeepEqual(item.Refs, []string{"raw-1"}) {
		t.Fatalf("retracted memory %#v, %v", got, err)
	}
}

type sol30ConflictLink struct {
	newID *sol30ID
}

func (l sol30ConflictLink) Match(v driver.Value) bool {
	raw, ok := v.(string)
	if !ok {
		return false
	}
	var refs []string
	return json.Unmarshal([]byte(raw), &refs) == nil && len(refs) == 1 && l.newID.Match(refs[0])
}

func TestUnitSol30MemoryConflictPersistedAsReciprocalAlternatives(t *testing.T) {
	tx, mock := sol30MockTx(t)
	a := sqlmock.AnyArg()
	newID := &sol30ID{prefix: "mem"}
	conflictID := &sol30ID{prefix: "conf"}
	scope := "task:kitchen"
	oldText, newText := "我喜欢喝咖啡", "我不喜欢喝咖啡"
	sol30Query(mock, "WHERE status = 'active' AND scope = ? AND kind = ? AND key = ?", scope, "preference", "drink").
		WillReturnRows(sol30Rows(sol30ItemCols).AddRow(sol30LegacyItem("old", "preference", scope, "drink", oldText, "active", 5)...))
	sol30ExpectLegacyHistory(mock, "preference", scope, oldText)
	sol30Exec(mock, "UPDATE memory_items SET", "preference", scope, "drink", oldText, "user", "inferred", .7, "disputed", 2, 5, 0, `["raw-1"]`, sol30ConflictLink{newID}, 100, a, "old")
	sol30ExpectLegacyIndex(mock, "old", oldText)
	sol30Exec(mock, "UPDATE memories SET status=?,version=?,updated_at=?,conflict_with_json=? WHERE id=?", "disputed", 2, a, sol30ConflictLink{newID}, "old")
	sol30Exec(mock, "UPDATE entity_facts SET active_memory_id='',updated_at=? WHERE active_memory_id=?", a, "old")
	sol30ExpectPyramidEmpty(mock, "old")
	sol30Exec(mock, "INSERT INTO memory_items", newID, "preference", scope, "drink", newText, "conversation", "user_confirmed", .8, "disputed", 1, 5, 0, `[]`, `["old"]`, a, a, a)
	sol30ExpectLegacyIndex(mock, newID, newText)
	sol30Exec(mock, "INSERT INTO memory_conflicts", conflictID, "old", newID, "semantic", a)
	sol30ExpectV3Preference(mock, newID, scope, newText, "conversation", "user_confirmed", "disputed", 1, 5, .8, "null", []string{"old"})
	sol30Exec(mock, "INSERT INTO memory_candidates", &sol30ID{prefix: "cand"}, "update", "preference", scope, newText, "conversation", "user_confirmed", .8, "null", 0, "disputed", newID, conflictID, a)

	var got corememory.SubmitResult
	err := (&Module{}).submitCandidateTx(t.Context(), tx, corememory.Candidate{Scope: scope, Kind: "preference", Key: "drink", Content: newText, Mode: "replace", Authority: "user_confirmed"}, &got)
	if err != nil || got.Outcome != "disputed" || got.Item.Status != "disputed" || got.Item.ID != newID.value || got.ConflictID != conflictID.value ||
		!reflect.DeepEqual(got.Item.ConflictWith, []string{"old"}) {
		t.Fatalf("contradictory preference result %#v, %v", got, err)
	}
}

func sol30ExpectV3Preference(mock sqlmock.Sqlmock, id driver.Value, scope, content, source, authority, status string, version, importance int, confidence float64, rawRefs string, conflicts []string) {
	a := sqlmock.AnyArg()
	entity := "ent-" + strings.ReplaceAll(scope, ":", "-")
	conflictJSON, _ := json.Marshal(conflicts)
	sol30Exec(mock, "INSERT OR IGNORE INTO canonical_units", a, a, content, rawRefs, a)
	sol30Exec(mock, "INSERT INTO memories", id, "norm", "preference", "agent:simo", "fact", "", "", content, a, rawRefs, source, authority, confidence, status, version, 1, importance, 0, a, a, 0, "normal", "v0.3", a, 0, "preference", scope, string(conflictJSON), a, a)
	sol30Exec(mock, "INSERT OR IGNORE INTO entities", entity, entity, entity, "agent:simo", a, a)
	sol30Exec(mock, "INSERT OR IGNORE INTO memory_entities", id, entity)
	sol30ExpectV3Index(mock, id, entity, content, version)
	for _, other := range conflicts {
		sol30Exec(mock, "INSERT OR IGNORE INTO conflicts", a, id, other, a, a)
	}
	sol30ExpectPyramidEmpty(mock, id)
}

func sol30ExpectV3Index(mock sqlmock.Sqlmock, id driver.Value, entity, content string, version int) {
	a := sqlmock.AnyArg()
	for _, view := range []string{"what_happened", "what_is", "what_should", "how_to", "current_state"} {
		sol30Exec(mock, "INSERT OR REPLACE INTO pyramid_nodes", a, entity, view, content, a)
		sol30Exec(mock, "INSERT INTO pyramid_sources", a, id, version)
	}
	sol30Exec(mock, "DELETE FROM memory_fts_v3 WHERE memory_id = ?", id)
	sol30Exec(mock, "INSERT INTO memory_fts_v3(memory_id,content)", id, content)
}

func TestUnitSol30MemoryMergesPreferenceSlotInPlace(t *testing.T) {
	const scope = "domain:kitchen"
	const oldContent = "喜欢咖啡"
	for _, tc := range []struct {
		name, mode, input, content, source, authority string
		confidence                                    float64
		importance                                    int
	}{
		{"explicit change", "replace", "喜欢茶", "喜欢茶", "tool", "system_verified", .9, 9},
		{"assertion with different subject", "assert", "不喜欢喝茶", "不喜欢喝茶", "tool", "system_verified", .9, 9},
		{"same content asserted", "assert", " 喜欢咖啡 ", oldContent, "user", "inferred", .9, 9},
		{"same content replaced", "replace", oldContent, oldContent, "user", "inferred", .7, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, mock := sol30MockTx(t)
			a := sqlmock.AnyArg()
			sol30Query(mock, "WHERE status = 'active' AND scope = ? AND kind = ? AND key = ?", scope, "preference", "drink").
				WillReturnRows(sol30Rows(sol30ItemCols).AddRow(sol30LegacyItem("old", "preference", scope, "drink", oldContent, "active", 5)...))
			sol30ExpectLegacyHistory(mock, "preference", scope, oldContent)
			sol30Exec(mock, "UPDATE memory_items SET", "preference", scope, "drink", tc.content, tc.source, tc.authority, tc.confidence, "active", 3, tc.importance, 0, `["raw-1"]`, `[]`, 100, a, "old")
			sol30ExpectLegacyIndex(mock, "old", tc.content)
			sol30ExpectV3Preference(mock, "old", scope, tc.content, tc.source, tc.authority, "active", 3, tc.importance, tc.confidence, `["raw-2"]`, []string{})
			op := "add"
			if tc.mode == "replace" {
				op = "update"
			}
			sol30Exec(mock, "INSERT INTO memory_candidates", &sol30ID{prefix: "cand"}, op, "preference", scope, tc.content, "tool", "system_verified", .9, `["raw-2"]`, 0, "merged", "old", "", a)

			var got corememory.SubmitResult
			candidate := corememory.Candidate{Scope: scope, Kind: "preference", Key: "drink", Content: tc.input, Mode: tc.mode, Source: "tool", Authority: "system_verified", Confidence: .9, Importance: 9, Refs: []string{"raw-2"}}
			err := (&Module{}).submitCandidateTx(t.Context(), tx, candidate, &got)
			item := got.Item
			if err != nil || got.Outcome != "merged" || got.ConflictID != "" || item.ID != "old" || item.Status != "active" ||
				item.Content != tc.content || item.Version != 3 || item.Source != tc.source || item.Authority != tc.authority ||
				item.Confidence != tc.confidence || item.Importance != tc.importance || !reflect.DeepEqual(item.Refs, []string{"raw-1"}) {
				t.Fatalf("preference result %#v, %v", got, err)
			}
		})
	}
}

func TestUnitSol30MemoryCreationReportsFirstFailedWrite(t *testing.T) {
	candidate := corememory.Candidate{Kind: "preference", Scope: "task:kitchen", Key: "drink", Content: "喜欢咖啡", Confidence: 2, Importance: 11}
	for _, tc := range []struct {
		mode, stage string
	}{
		{"assert", "legacy"},
		{"assert", "FTS removal"},
		{"replace", "canonical"},
	} {
		t.Run(tc.mode+"/"+tc.stage, func(t *testing.T) {
			tx, mock := sol30MockTx(t)
			a := sqlmock.AnyArg()
			id := &sol30ID{prefix: "mem"}
			down := errors.New("write unavailable")
			sol30Query(mock, "WHERE status = 'active' AND scope = ? AND kind = ? AND key = ?", "task:kitchen", "preference", "drink").
				WillReturnRows(sol30Rows(sol30ItemCols))
			insert := mock.ExpectExec("INSERT INTO memory_items").WithArgs(id, "preference", "task:kitchen", "drink", "喜欢咖啡", "conversation", "inferred", .8, "active", 1, 10, 0, `[]`, "null", a, a, a)
			switch tc.stage {
			case "legacy":
				insert.WillReturnError(down)
			case "FTS removal":
				insert.WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec("DELETE FROM memory_fts").WithArgs(id).WillReturnError(down)
			case "canonical":
				insert.WillReturnResult(sqlmock.NewResult(0, 1))
				sol30ExpectLegacyIndex(mock, id, "喜欢咖啡")
				mock.ExpectExec("INSERT OR IGNORE INTO canonical_units").WithArgs(a, a, "喜欢咖啡", "null", a).WillReturnError(down)
			}
			var got corememory.SubmitResult
			candidate.Mode = tc.mode
			err := (&Module{}).submitCandidateTx(t.Context(), tx, candidate, &got)
			if !errors.Is(err, down) {
				t.Fatalf("failed creation returned %#v, %v", got, err)
			}
			// Expectations end at the failed write. In particular no candidate
			// receipt may be persisted after a partial index update.
		})
	}
}

func TestUnitSol30MemoryHigherAuthorityRetiresPreviousFact(t *testing.T) {
	tx, mock := sol30MockTx(t)
	a := sqlmock.AnyArg()
	id := &sol30ID{prefix: "mem"}
	const scope, entity, key, factKey = "domain:project", "ent-domain-project", "shipping date", "shipping|date|{}"
	const stale, confirmed = "原定周二发货", "确定周五发货"

	sol30Query(mock, "WHERE status = 'active' AND scope = ? AND kind = ? AND key = ?", scope, "fact", key).
		WillReturnRows(sol30Rows(sol30ItemCols).AddRow(sol30LegacyItem("old", "fact", scope, key, stale, "active", 5)...))
	sol30ExpectLegacyHistory(mock, "fact", scope, stale)
	sol30Exec(mock, "UPDATE memory_items SET", "fact", scope, key, stale, "user", "inferred", .7, "retracted", 3, 5, 0, `["raw-1"]`, `[]`, 100, a, "old")
	sol30ExpectLegacyIndex(mock, "old", stale)
	sol30Exec(mock, "UPDATE memories SET status=?,version=?,updated_at=?,conflict_with_json=? WHERE id=?", "retracted", 3, a, `[]`, "old")
	sol30Exec(mock, "UPDATE entity_facts SET active_memory_id='',updated_at=? WHERE active_memory_id=?", a, "old")
	sol30Exec(mock, "DELETE FROM memory_fts_v3 WHERE memory_id=?", "old")
	sol30Exec(mock, "UPDATE pyramid_nodes SET status='stale',invalid_at=? WHERE level=0", a, "old")
	sol30ExpectPyramidEmpty(mock, "old")

	sol30Exec(mock, "INSERT INTO memory_items", id, "fact", scope, key, confirmed, "user", "user_confirmed", .95, "active", 1, 5, 0, `["raw-2"]`, "null", a, a, a)
	sol30ExpectLegacyIndex(mock, id, confirmed)
	sol30Exec(mock, "INSERT OR IGNORE INTO canonical_units", "can-confirmed", "can-confirmed", confirmed, `["raw-2"]`, a)
	sol30Query(mock, "WHERE type='semantic' AND status='active' AND fact_key=? AND id<>? LIMIT 1", factKey, id).
		WillReturnRows(sol30Rows("id content"))
	sol30Exec(mock, "INSERT INTO memories", id, "semantic", "fact", "agent:simo", "fact", "", factKey, confirmed, `["can-confirmed"]`, `["raw-2"]`, "user", "user_confirmed", .95, "active", 1, 1, 5, 0, a, a, 0, "normal", "v0.3", a, 0, "fact", scope, "null", a, a)
	sol30Exec(mock, "INSERT OR IGNORE INTO entities", entity, entity, entity, "agent:simo", a, a)
	sol30Exec(mock, "INSERT OR IGNORE INTO memory_entities", id, entity)
	sol30Exec(mock, "INSERT INTO entity_facts", factKey, entity, id, a, `[]`, a)
	sol30ExpectV3Index(mock, id, entity, confirmed, 1)
	sol30ExpectPyramidEmpty(mock, id)
	sol30Exec(mock, "INSERT INTO memory_candidates", &sol30ID{prefix: "cand"}, "add", "fact", scope, confirmed, "user", "user_confirmed", .95, `["raw-2"]`, 0, "accepted", id, "", a)

	var got corememory.SubmitResult
	err := (&Module{}).submitCandidateTx(t.Context(), tx, corememory.Candidate{Kind: "fact", Scope: scope, Key: key,
		FactKey: factKey, Content: confirmed, CanonicalRefs: []string{"can-confirmed"}, Refs: []string{"raw-2"},
		Authority: " USER_CONFIRMED ", Source: " USER ", Confidence: .95}, &got)
	if err != nil || got.Outcome != "accepted" || got.ConflictID != "" || got.Item.ID != id.value || got.Item.ID == "old" ||
		got.Item.Status != "active" || got.Item.Version != 1 || got.Item.Authority != "user_confirmed" || got.Item.Content != confirmed {
		t.Fatalf("authoritative submission returned %#v, %v", got, err)
	}
}

func TestUnitSol30LegacyScopePredicatesDistinguishFamilyFromLiteral(t *testing.T) {
	const base = "SELECT id FROM memory_items WHERE status = ?"
	scopes := []string{"  ", " domain: ", "task:one%", "domain:abc", "task:", "global"}
	got, values := appendScopeFilter(base, []any{"active"}, scopes)
	want := base + " AND (scope LIKE ? OR scope = ? OR scope = ? OR scope LIKE ? OR scope = ?)"
	wantValues := []any{"active", "domain:%", "task:one%", "domain:abc", "task:%", "global"}
	if got != want || !reflect.DeepEqual(values, wantValues) {
		t.Fatalf("scope filter %q with arguments %#v", got, values)
	}
	if query, args := appendScopeFilter(base, []any{"active"}, []string{" "}); query != base || !reflect.DeepEqual(args, []any{"active"}) {
		t.Fatalf("empty scope filter %q with arguments %#v", query, args)
	}
}

func TestUnitSol30LegacyMemoryReadRecoversMetadataAndReportsCursorFailure(t *testing.T) {
	t.Run("legacy ref columns can be missing or malformed", func(t *testing.T) {
		tx, mock := sol30MockTx(t)
		first := sol30LegacyItem("a", "fact", "global", "", "初始条目", "active", 8)
		first[12], first[13] = "null", "{invalid}"
		second := sol30LegacyItem("b", "fact", "task:kit", "", "关联冲突", "disputed", 5)
		second[13] = `["a"]`
		sol30Query(mock, itemSelect).
			WillReturnRows(sol30Rows(sol30ItemCols).AddRow(first...).AddRow(second...)).RowsWillBeClosed()
		rows, err := tx.QueryContext(t.Context(), itemSelect)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		got, err := scanItems(rows)
		if err != nil || len(got) != 2 || got[0].ID != "a" || !reflect.DeepEqual(got[0].Refs, []string{}) || !reflect.DeepEqual(got[0].ConflictWith, []string{}) ||
			got[1].ID != "b" || got[1].Status != "disputed" || !reflect.DeepEqual(got[1].Refs, []string{"raw-1"}) || !reflect.DeepEqual(got[1].ConflictWith, []string{"a"}) {
			t.Fatalf("legacy items %#v, %v", got, err)
		}
	})
	t.Run("iterating a second row can fail", func(t *testing.T) {
		tx, mock := sol30MockTx(t)
		down := errors.New("cursor unavailable")
		row := sol30LegacyItem("a", "fact", "global", "", "现有条目", "active", 8)
		sol30Query(mock, itemSelect).
			WillReturnRows(sol30Rows(sol30ItemCols).AddRow(row...).AddRow(row...).RowError(1, down)).RowsWillBeClosed()
		rows, err := tx.QueryContext(t.Context(), itemSelect)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		if _, err := scanItems(rows); !errors.Is(err, down) {
			t.Fatalf("legacy cursor failure %v", err)
		}
	})
}
