package memory

import (
	"database/sql/driver"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	corememory "simo/internal/core/memory"
)

const (
	sol95ListActiveSQL = "WHERE status = 'active'"
	sol95SearchFTSSQL  = "WHERE memory_fts MATCH ? AND m.status = 'active'"
	sol95SearchLikeSQL = "WHERE status = 'active' AND content LIKE ?"
	sol95ScopesSQL     = "WHERE status != 'retracted' GROUP BY scope ORDER BY scope"
	sol95ConflictsSQL  = "FROM memory_conflicts ORDER BY created_at DESC LIMIT 100"
	sol95ConflictCols  = "id item_a item_b reason created_at"
)

func sol95ExpectTouch(mock sqlmock.Sqlmock, ids ...string) {
	mock.ExpectBegin()
	for _, id := range ids {
		sol30Exec(mock, "UPDATE memory_items SET strength = strength + 1, last_used_at = ? WHERE id = ?", sqlmock.AnyArg(), id)
	}
	mock.ExpectCommit()
}

func TestUnitSol95LegacyFTSRanksAcrossScopeAndUpdatesOnlyPackedItems(t *testing.T) {
	m, mock, _ := sol95Module(t)
	m.v3Read = false
	weak := sol30LegacyItem("weak", "fact", "task:release", "", "weak coffee", "active", 10)
	strong := sol30LegacyItem("strong", "fact", "domain:kitchen", "coffee", "coffee优质", "active", 2)
	strong[13] = `["former"]`
	sol30Query(mock, sol95SearchFTSSQL+" AND (scope LIKE ? OR scope = ?) ORDER BY rank ASC, m.importance DESC LIMIT ?",
		`"coffee"`, "domain:%", "task:release", 50).
		WillReturnRows(sol30Rows(sol30ItemCols + " rank").AddRow(append(weak, -8.0)...).AddRow(append(strong, -.05)...)).
		RowsWillBeClosed()
	sol95ExpectTouch(mock, "strong")
	result, err := m.Search(t.Context(), corememory.SearchRequest{
		Query: " coffee ", Scopes: []string{" domain:", "bad ", "task:release", "task:release"}, Limit: 999, MaxChars: 8,
	})
	if err != nil || result.Budget != 8 || result.Query != "coffee" ||
		!reflect.DeepEqual(result.Scopes, []string{"domain:", "task:release"}) || len(result.Items) != 1 {
		t.Fatalf("search returned %#v, %v", result, err)
	}
	item := result.Items[0]
	if item.ID != "strong" || item.Score == nil || math.Abs(item.Score.Relevance-1/1.05) > 1e-12 ||
		!reflect.DeepEqual(item.ConflictWith, []string{"former"}) || item.Content != "coffee优质" {
		t.Fatalf("ranked FTS result %#v", item)
	}
}

func TestUnitSol95LegacySearchFallsBackToLikeAndPreservesMetadata(t *testing.T) {
	for _, tc := range []struct {
		query   string
		ranFTS  bool
		content string
	}{
		{"咖啡", false, "咖啡豆"},
		{"coffee", true, "coffee beans"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			if tc.ranFTS {
				sol30Query(mock, sol95SearchFTSSQL+" AND (scope = ?) ORDER BY rank ASC, m.importance DESC LIMIT ?",
					`"coffee"`, "global", 8).WillReturnRows(sol30Rows(sol30ItemCols + " rank")).RowsWillBeClosed()
			}
			sol30Query(mock, sol95SearchLikeSQL+" AND (scope = ?) ORDER BY importance DESC, updated_at DESC LIMIT ?", "%"+tc.query+"%", "global", 8).
				WillReturnRows(sol30Rows(sol30ItemCols).AddRow(sol30LegacyItem("legacy", "fact", "global", "", tc.content, "active", 5)...)).
				RowsWillBeClosed()
			sol95ExpectTouch(mock, "legacy")
			// Legacy-only rows stay useful if no corresponding V3 record exists.
			sol30Query(mock, "FROM memories WHERE id=?", "legacy").WillReturnRows(sol30Rows("type"))
			got, err := m.Search(t.Context(), corememory.SearchRequest{Query: tc.query, Scopes: []string{"global"}})
			if err != nil || len(got.Items) != 1 || got.Items[0].Content != tc.content ||
				got.Items[0].Score == nil || got.Items[0].Score.Relevance != .5 || !reflect.DeepEqual(got.Items[0].Refs, []string{"raw-1"}) {
				t.Fatalf("LIKE search %#v, %v", got, err)
			}
		})
	}
}

func TestUnitSol95LegacySearchReturnsReadableItemWhenUsageWriteRollsBack(t *testing.T) {
	m, mock, _ := sol95Module(t)
	m.v3Read = false
	sol30Query(mock, sol95ListActiveSQL+" AND (scope = ?) ORDER BY importance DESC, updated_at DESC LIMIT ?", "global", 8).
		WillReturnRows(sol30Rows(sol30ItemCols).AddRow(sol30LegacyItem("found", "fact", "global", "", "现有条目", "active", 8)...)).
		RowsWillBeClosed()
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE memory_items SET strength").WithArgs(sqlmock.AnyArg(), "found").WillReturnError(errors.New("usage write unavailable"))
	mock.ExpectRollback()
	got := sol95Projection(t, m, "/api/memory?scope=global&maxChars=99")
	items := sol95Objects(t, got, "items")
	if got["total"] != float64(1) || len(items) != 1 || items[0]["id"] != "found" ||
		items[0]["score"].(map[string]any)["relevance"] != .5 || got["query"].(map[string]any)["scope"] != "global" {
		t.Fatalf("read after usage failure %#v", got)
	}
}

func TestUnitSol95LegacySearchReportsStoreFailuresWithoutPartialFeed(t *testing.T) {
	for _, stage := range []string{"active query", "FTS query", "FTS scan", "FTS cursor", "LIKE query", "LIKE cursor"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			down := errors.New("search backend unavailable")
			path := "/api/memory"
			switch stage {
			case "active query":
				sol30Query(mock, sol95ListActiveSQL, 8).WillReturnError(down)
			case "FTS query", "FTS scan", "FTS cursor":
				path += "?q=coffee"
				e := sol30Query(mock, sol95SearchFTSSQL, `"coffee"`, 8)
				item := sol30LegacyItem("one", "fact", "global", "", "coffee", "active", 6)
				rows := sol30Rows(sol30ItemCols + " rank")
				switch stage {
				case "FTS query":
					e.WillReturnError(down)
				case "FTS scan":
					e.WillReturnRows(rows.AddRow(append(item, nil)...)).RowsWillBeClosed()
				case "FTS cursor":
					e.WillReturnRows(rows.AddRow(append(item, -.3)...).RowError(0, down)).RowsWillBeClosed()
				}
			default:
				path += "?q=ab"
				e := sol30Query(mock, sol95SearchLikeSQL, "%ab%", 8)
				if stage == "LIKE query" {
					e.WillReturnError(down)
				} else {
					e.WillReturnRows(sol30Rows(sol30ItemCols).
						AddRow(sol30LegacyItem("one", "fact", "global", "", "ab", "active", 6)...).RowError(0, down)).RowsWillBeClosed()
				}
			}
			sol95ProjectionError(t, m, path, 500, "记忆检索失败")
		})
	}
}

func TestUnitSol95LegacyListOutsideV3KeepsStatusAndRefs(t *testing.T) {
	m, mock, _ := sol95Module(t)
	sol30Query(mock, "WHERE 1=1 AND (scope LIKE ?) ORDER BY updated_at DESC LIMIT ?", "task:%", 500).
		WillReturnRows(sol30Rows(sol30ItemCols).
			AddRow(sol30LegacyItem("m", "fact", "task:kit", "", "展板是白色", "disputed", 6)...)).
		RowsWillBeClosed()
	sol30Query(mock, "FROM memories WHERE id=?", "m").WillReturnRows(sol30Rows("type subtype owner assertion attributed key refs layer since until hash").
		AddRow("semantic", "fact", "keeper", "opinion", "user", "", `["c"]`, 1, 8, 0, "hash"))
	sol30Query(mock, "SELECT entity_id FROM memory_entities WHERE memory_id=?", "m").
		WillReturnRows(sol30Rows("entity_id").AddRow("board")).RowsWillBeClosed()
	sol30Query(mock, "FROM attribution WHERE memory_id=?", "m").
		WillReturnRows(sol30Rows("attributed_to stance confidence source").AddRow("user", "assert", .62, "canonical")).RowsWillBeClosed()
	data := sol95Projection(t, m, "/api/memory/items?scope=task:&status=all&limit=5000")
	items := sol95Objects(t, data, "items")
	if data["total"] != float64(1) || len(items) != 1 || items[0]["id"] != "m" || items[0]["status"] != "disputed" ||
		!reflect.DeepEqual(items[0]["entityRefs"], []any{"board"}) ||
		!reflect.DeepEqual(items[0]["canonicalRefs"], []any{"c"}) {
		t.Fatalf("legacy feed %#v", data)
	}
	attrs := sol95Objects(t, items[0], "attribution")
	if len(attrs) != 1 || attrs[0]["source"] != "canonical" || attrs[0]["attributedTo"] != "user" {
		t.Fatalf("attribution %#v", attrs)
	}
}

func TestUnitSol95LegacyScopeCatalogAndDisputedPairProjection(t *testing.T) {
	m, mock, _ := sol95Module(t)
	sol30Query(mock, sol95ScopesSQL).WillReturnRows(sol30Rows("scope count").AddRow("domain:project", 2).AddRow("global", 3)).
		RowsWillBeClosed()
	scopes := sol95Objects(t, sol95Projection(t, m, "/api/memory/scopes"), "scopes")
	if len(scopes) != 2 || scopes[0]["scope"] != "domain:project" || scopes[0]["count"] != float64(2) ||
		scopes[1]["scope"] != "global" {
		t.Fatalf("scope counts %#v", scopes)
	}

	sol30Query(mock, sol95ConflictsSQL).WillReturnRows(sol30Rows(sol95ConflictCols).AddRow("c", "a", "b", "semantic", 52)).RowsWillBeClosed()
	for _, alt := range []struct{ id, text, refs string }{{"a", "展板是白色", `["b"]`}, {"b", "展板是蓝色", `["a"]`}} {
		item := sol30LegacyItem(alt.id, "fact", "domain:project", "color", alt.text, "disputed", 6)
		item[13] = alt.refs
		sol30Query(mock, "FROM memory_items WHERE id = ?", alt.id).WillReturnRows(sol30Rows(sol30ItemCols).AddRow(item...))
	}
	pairs := sol95Objects(t, sol95Projection(t, m, "/api/memory/conflicts"), "conflicts")
	if len(pairs) != 1 || pairs[0]["id"] != "c" || pairs[0]["scope"] != "domain:project" || pairs[0]["askPolicy"] != "defer" ||
		pairs[0]["deferred"] != true || pairs[0]["status"] != "disputed" {
		t.Fatalf("conflict pairs %#v", pairs)
	}
	items := sol95Objects(t, pairs[0], "items")
	if len(items) != 2 || items[0]["content"] != "展板是白色" || items[1]["content"] != "展板是蓝色" ||
		!reflect.DeepEqual(items[0]["conflictsWith"], []any{"b"}) {
		t.Fatalf("conflict alternatives %#v", items)
	}
}

func TestUnitSol95LegacyReadEndpointsDistinguishFailures(t *testing.T) {
	for _, tc := range []struct {
		name, path, query, cols, errorMessage string
		args                                  []driver.Value
		row                                   []driver.Value
	}{
		{"items query", "/api/memory/items", "WHERE 1=1 AND status = ? ORDER BY updated_at DESC LIMIT ?", "", "读取记忆条目失败",
			[]driver.Value{"active", 100}, nil},
		{"items result row", "/api/memory/items", "WHERE 1=1 AND status = ? ORDER BY updated_at DESC LIMIT ?", "id", "读取记忆条目失败",
			[]driver.Value{"active", 100}, []driver.Value{"invalid shape"}},
		{"scopes query", "/api/memory/scopes", sol95ScopesSQL, "", "读取记忆作用域失败", nil, nil},
		{"scopes count conversion", "/api/memory/scopes", sol95ScopesSQL, "scope count", "读取记忆作用域失败", nil, []driver.Value{"global", nil}},
		{"conflict query", "/api/memory/conflicts", sol95ConflictsSQL, "", "读取冲突失败", nil, nil},
		{"conflict row", "/api/memory/conflicts", sol95ConflictsSQL, sol95ConflictCols, "读取冲突失败", nil, []driver.Value{"c", "", nil, "semantic", 52}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			read := sol30Query(mock, tc.query, tc.args...)
			if tc.row == nil {
				read.WillReturnError(errors.New("service storage down"))
			} else {
				read.WillReturnRows(sol30Rows(tc.cols).AddRow(tc.row...)).RowsWillBeClosed()
			}
			sol95ProjectionError(t, m, tc.path, 500, tc.errorMessage)
		})
	}

	for _, stage := range []string{"pairs cursor", "first alternative", "second alternative"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			down := errors.New("conflict index unavailable")
			pairs := sol30Rows(sol95ConflictCols).AddRow("c", "a", "b", "semantic", 52)
			if stage == "pairs cursor" {
				pairs.RowError(0, down)
			}
			sol30Query(mock, sol95ConflictsSQL).WillReturnRows(pairs).RowsWillBeClosed()
			switch stage {
			case "first alternative":
				sol30Query(mock, "FROM memory_items WHERE id = ?", "a").WillReturnError(down)
			case "second alternative":
				sol30Query(mock, "FROM memory_items WHERE id = ?", "a").WillReturnRows(sol30Rows(sol30ItemCols).
					AddRow(sol30LegacyItem("a", "fact", "global", "color", "展板是白色", "disputed", 6)...))
				sol30Query(mock, "FROM memory_items WHERE id = ?", "b").WillReturnError(down)
			}
			sol95ProjectionError(t, m, "/api/memory/conflicts", 500, "读取冲突失败")
		})
	}
}

func TestUnitSol95V3ServiceReadersProjectRowsAndBoundCallerLimits(t *testing.T) {
	m, mock, _ := sol95Module(t)
	sol30Query(mock, "WHERE 1=1 AND kind=? AND (name LIKE ? OR canonical_name LIKE ?) ORDER BY updated_at DESC LIMIT ?", "project", "%draft%", "%draft%", 50).
		WillReturnRows(sol30Rows("id kind name canonicalName ownerAgent status").AddRow("draft", "project", "Draft", "draft", "agent:keeper", "active"))
	sol30Query(mock, "FROM pyramid_nodes WHERE entity_id=? AND level=? AND view=? AND status='active'", "draft", 2, "what_happened").
		WillReturnRows(sol30Rows("id level view text coverage status").AddRow("pyr", 2, "what_happened", "已确认 [mem:m@2]", .7, "active"))
	sol30Query(mock, "WHERE owner_agent IN (?,?) AND status<>'retracted' ORDER BY updated_at DESC LIMIT ?", "agent:keeper", "keeper", 20).
		WillReturnRows(sol30Rows("id type content status importance").AddRow("m", "semantic", "批准", "active", 8))

	entities, err := m.MemoryEntities(t.Context(), "project", "draft", 1000)
	if err != nil || len(entities) != 1 || entities[0]["id"] != "draft" {
		t.Fatalf("memory entities %#v, %v", entities, err)
	}
	pyramid, err := m.MemoryPyramid(t.Context(), "draft", 2, "")
	if err != nil || pyramid["view"] != "what_happened" || pyramid["nodes"].([]map[string]any)[0]["level"] != 2 {
		t.Fatalf("memory pyramid %#v, %v", pyramid, err)
	}
	items, err := m.AgentMemory(t.Context(), "agent:keeper", 0)
	if err != nil || len(items) != 1 || items[0]["importance"] != 8 {
		t.Fatalf("agent memory %#v, %v", items, err)
	}

	down := errors.New("data offline")
	sol30Query(mock, "FROM pyramid_nodes WHERE entity_id=? AND level=? AND view=?", "draft", 1, "what_is").WillReturnError(down)
	if got, err := m.MemoryPyramid(t.Context(), "draft", 1, "what_is"); got != nil || !errors.Is(err, down) {
		t.Fatalf("pyramid error %#v, %v", got, err)
	}
	sol30Query(mock, "WHERE owner_agent IN (?,?)", "agent:keeper", "keeper", 2).WillReturnError(down)
	if got, err := m.AgentMemory(t.Context(), "keeper", 2); got != nil || !errors.Is(err, down) {
		t.Fatalf("agent memory error %#v, %v", got, err)
	}
	empty, err := m.MemoryGraph(t.Context(), "", 1)
	if err != nil || !reflect.DeepEqual(empty["nodes"], []map[string]any{}) {
		t.Fatalf("empty graph %#v, %v", empty, err)
	}
}
