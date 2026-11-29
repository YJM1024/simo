package memory

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/DATA-DOG/go-sqlmock"

	"simo/internal/core/eventlog"
	corememory "simo/internal/core/memory"
)

const (
	sol95HiddenEntitiesSQL = "FROM entities WHERE status<>'active' OR (sensitivity='sensitive' AND owner_agent NOT IN(?,?))"
	sol95RecallGate        = "m.status IN('active','disputed') AND (? OR m.status<>'disputed') AND (m.sensitivity<>'sensitive' OR (m.owner_agent IN(?,?) AND (m.legacy_scope NOT LIKE 'domain:session-%' OR m.legacy_scope=?)))"
	sol95NamesSQL          = "FROM entities e WHERE e.status='active'"
	sol95BindingsSQL       = "FROM memory_entities WHERE memory_id IN(SELECT value FROM json_each(?))"
	sol95AliasesSQL        = "SELECT entity_id FROM recall_aliases WHERE alias LIKE ?"
	sol95RecallItemsSQL    = "WHERE entity_id IN (SELECT value FROM json_each(?))) AND "
	sol95NameCols          = "id entity_class kind name canonical_name aliases_json weight"
	sol95RecallItemCols    = "id version type subtype content layer importance status entities"
	sol95RecallEdgeCols    = "src rel dst memory version confidence id"
)

func sol95ExpectNoRecallEntities(mock sqlmock.Sqlmock, agent string) {
	sol30Query(mock, sol95HiddenEntitiesSQL, agent, "agent:"+agent).
		WillReturnRows(sol30Rows("id")).RowsWillBeClosed()
	sol30Query(mock, sol95NamesSQL).
		WillReturnRows(sol30Rows(sol95NameCols)).RowsWillBeClosed()
}

func sol95RecallKeyword(mock sqlmock.Sqlmock, gate string, args []driver.Value, term string, fts bool) *sqlmock.ExpectedQuery {
	if fts {
		return sol30Query(mock, "WHERE "+gate+" AND memory_fts_v3 MATCH ? ORDER BY memory_fts_v3.rank", append(append([]driver.Value{}, args...), term)...)
	}
	return sol30Query(mock, "WHERE "+gate+" AND instr(lower(m.content),?)>0 ORDER BY m.importance DESC", append(append([]driver.Value{}, args...), term)...)
}

func sol95RecallItems(mock sqlmock.Sqlmock, gate, directIDs, selectedIDs string, args []driver.Value) *sqlmock.ExpectedQuery {
	return sol30Query(mock, sol95RecallItemsSQL+gate, append([]driver.Value{directIDs, selectedIDs}, args...)...)
}

func sol95ExpectRecallGraph(mock sqlmock.Sqlmock, gate string, args []driver.Value, entity string, limit int) *sqlmock.ExpectedQuery {
	a := sqlmock.AnyArg()
	params := append(append([]driver.Value{entity, a, a}, args...), limit)
	query := regexp.QuoteMeta("FROM recall_edges e JOIN memories m ON m.id=e.source_item WHERE e.src_entity=? AND e.direction='forward'") +
		".*" + regexp.QuoteMeta("AND "+gate+" ORDER BY e.confidence DESC, e.edge_id ASC LIMIT ?")
	return mock.ExpectQuery(query).WithArgs(params...)
}

type sol95VectorRetriever func(context.Context, string, int) ([]VectorHit, error)

func (f sol95VectorRetriever) SearchVector(ctx context.Context, query string, topK int) ([]VectorHit, error) {
	return f(ctx, query, topK)
}

func TestUnitSol95RecallFusesVisibleEvidenceAndAuditsOnlyPackedItems(t *testing.T) {
	t.Setenv("SIMO_RECALL_R2", "on")
	t.Setenv("SIMO_RECALL_VECTOR", "on")
	t.Setenv("SIMO_DEBUG", "on")
	m, mock, events := sol95Module(t)

	gate := sol95RecallGate + " AND (m.legacy_scope=? OR m.legacy_scope LIKE ?)"
	args := []driver.Value{true, "keeper", "agent:keeper", "domain:session-project", "domain:session-project", "task:%"}
	sol30Query(mock, sol95HiddenEntitiesSQL, "keeper", "agent:keeper").
		WillReturnRows(sol30Rows("id").AddRow("ent-private")).RowsWillBeClosed()
	sol30Query(mock, sol95NamesSQL).
		WillReturnRows(sol30Rows(sol95NameCols).
			AddRow("ent-private", "semantic", "thing", "Cobalt", "cobalt", `[]`, 1).
			AddRow("ent-beta", "semantic", "thing", "COBALT", "beta", `[]`, 1).
			AddRow("ent-alias", "semantic", "thing", "Cobalt Lake", "cobalt lake", `["","COBALT","oba"]`, 1).
			AddRow("ent-alpha", "semantic", "thing", "COBALT", "alpha", `[]`, 1).
			AddRow("ent-low", "semantic", "concept", "Low hint", "low hint", `["oba"]`, .25).
			AddRow("ent-unrelated", "semantic", "thing", "Limestone", "limestone", `[]`, 1).
			AddRow("ent-broken", "semantic", "thing", nil, "cobalt", `[]`, 1)).RowsWillBeClosed()
	sol95RecallKeyword(mock, gate, args, `"cobalt"`, true).
		WillReturnRows(sol30Rows("id").AddRow("mem-keyword").AddRow("mem-synonym")).RowsWillBeClosed()
	sol30Query(mock, sol95BindingsSQL, `["mem-keyword","mem-synonym"]`).
		WillReturnRows(sol30Rows("entity_id memory_id").
			AddRow("ent-mount", "mem-keyword").AddRow("ent-private", "mem-keyword").AddRow("ent-mount", "mem-synonym")).RowsWillBeClosed()
	sol30Query(mock, "FROM entities WHERE id IN (?)", "ent-mount").
		WillReturnRows(sol30Rows("id entity_class kind name canonical_name aliases_json").
			AddRow("ent-mount", "mount", "conversation", "Project", "project", `[]`)).RowsWillBeClosed()
	sol30Query(mock, sol95AliasesSQL, "%cobalt%", "cobalt").
		WillReturnRows(sol30Rows("entity_id").AddRow("ent-fallback").AddRow("ent-private")).RowsWillBeClosed()

	m.SetVectorRetriever(sol95VectorRetriever(func(_ context.Context, query string, k int) ([]VectorHit, error) {
		if query != " Cobalt " || k != 20 {
			t.Fatalf("vector retriever called with %q, %d", query, k)
		}
		return []VectorHit{{ItemID: "mem-vector", Score: .91}, {ItemID: "mem-private", Score: .99},
			{EntityID: "ent-vector", Score: 1}, {EntityID: "ent-private", Score: 1}}, nil
	}))
	sol30Query(mock, "WHERE m.id IN (SELECT value FROM json_each(?)) AND "+gate, append([]driver.Value{`["mem-vector","mem-private"]`}, args...)...).
		WillReturnRows(sol30Rows("id").AddRow("mem-vector")).RowsWillBeClosed()
	sol30Query(mock, "SELECT entity_class,kind,name,canonical_name FROM entities WHERE id=?", "ent-vector").
		WillReturnRows(sol30Rows("class kind name canonical").AddRow("semantic", "concept", "Pigment", "pigment"))
	for _, entity := range []string{"ent-alias", "ent-alpha", "ent-beta", "ent-fallback", "ent-low", "ent-mount", "ent-vector"} {
		rows := sol30Rows(sol95RecallEdgeCols)
		switch entity {
		case "ent-alias":
			rows.AddRow(entity, "related", "ent-beta", "g2", 2, .7, "edge2")
		case "ent-alpha":
			rows.AddRow(entity, "related", "ent-private", "g-secret", 2, .95, "edge-secret").
				AddRow(entity, "related", "ent-beta", "g1", 1, .9, "edge1")
		}
		sol95ExpectRecallGraph(mock, gate, args, entity, 50).WillReturnRows(rows).RowsWillBeClosed()
	}
	sol30Query(mock, "SELECT entity_class,kind,name,canonical_name FROM entities WHERE id=?", "ent-fallback").
		WillReturnRows(sol30Rows("class kind name canonical").AddRow("semantic", "concept", "", "Haze"))
	data := sol30Rows(sol95RecallItemCols).
		AddRow("mem-entity", 1, "semantic", "fact", "Guide", 1, 5, "active", "ent-alpha").
		AddRow("mem-unrelated", 1, "semantic", "fact", "Other session material", 1, 9, "active", "ent-mount").
		AddRow("mem-vector", 1, "semantic", "fact", "Related", 1, 5, "active", "").
		AddRow("mem-synonym", 3, "semantic", "fact", "FTS synonym", 1, 5, "disputed", "ent-mount").
		AddRow("mem-keyword", 12, "semantic", "fact", "Cobalt", 1, 5, "active", "ent-alpha,ent-private").
		AddRow("mem-keyword", 12, "semantic", "fact", "Cobalt", 1, 5, "active", "ent-alpha").
		AddRow("mem-big", 2, "semantic", "fact", "Cobalt"+strings.Repeat("枢", 810), 1, 5, "active", "ent-alpha").
		AddRow("malformed", 1, "semantic", "fact", "Cobalt", 1, 9, nil, "")
	sol95RecallItems(mock, gate, `["mem-keyword","mem-synonym","mem-vector"]`,
		`["ent-alpha","ent-beta","ent-alias","ent-fallback","ent-vector"]`, args).
		WillReturnRows(data).RowsWillBeClosed()

	got := m.recall(t.Context(), RecallRequest{RecallID: "recall-project", SessionID: "project", AgentID: "agent:keeper",
		Query: " Cobalt ", IncludeDisputed: true, Trace: "full", readScopes: []string{"domain:session-project", "task:"},
		Budget: map[string]any{"maxEntities": float64(6), "maxHop": 1, "tokenBudget": float64(14)}})
	if !got.OK || got.Mode != "R2" || !got.VectorEnabled || got.RecallID != "recall-project" || got.Ask != nil ||
		!reflect.DeepEqual(got.Warnings, []string{"vector_used"}) || len(got.Entities) != 6 || len(got.Items) != 3 {
		t.Fatalf("bounded recall returned %#v", got)
	}
	if got.Entities[0].EntityID != "ent-alpha" || got.Entities[1].EntityID != "ent-beta" ||
		got.Entities[2].EntityID != "ent-alias" || got.Entities[3].Name != "Haze" || got.Entities[5].EntityClass != "mount" {
		t.Fatalf("entity ranking %#v", got.Entities)
	}
	if item := got.Items[0]; item.ItemID != "mem-keyword" || item.Why != "keyword" || item.Cite != "[mem:mem-keyword@12]" ||
		!reflect.DeepEqual(item.EntityRefs, []string{"ent-alpha"}) || item.Trust != "trusted" {
		t.Fatalf("exact literal evidence %#v", item)
	}
	if item := got.Items[1]; item.ItemID != "mem-vector" || item.Why != "vector" || item.Cite != "[mem:mem-vector@1]" {
		t.Fatalf("vector evidence %#v", item)
	}
	if item := got.Items[2]; item.ItemID != "mem-synonym" || item.Why != "keyword" || item.Trust != "disputed" {
		t.Fatalf("disputed lexical evidence %#v", item)
	}
	if len(got.Paths) != 2 || !reflect.DeepEqual(got.Paths[0].Cite, []string{"[mem:g1@1]"}) || got.Paths[0].Score <= got.Paths[1].Score ||
		got.BudgetReport["tokensUsed"] != 14 || got.BudgetReport["edgeVisits"] != 2 {
		t.Fatalf("paths %#v, budget %#v", got.Paths, got.BudgetReport)
	}
	if len(events.log) != 1 || events.log[0].typ != eventlog.TypeMemoryRecall || !reflect.DeepEqual(events.log[0].payload, got.Trace) {
		t.Fatalf("recall audit %#v", events.log)
	}
	encoded, err := json.Marshal(events.log[0].payload)
	if err != nil || strings.Contains(string(encoded), "-private") || strings.Contains(string(encoded), "mem-big") ||
		!strings.Contains(string(encoded), "[mem:mem-keyword@12]") || !strings.Contains(string(encoded), `"normalizedQuery":"cobalt"`) {
		t.Fatalf("redacted audit %s (%v)", encoded, err)
	}
}

func TestUnitSol95RecallDegradesToEntityEvidenceAndKeepsPublicTraceSummary(t *testing.T) {
	t.Setenv("SIMO_RECALL_R2", "on")
	t.Setenv("SIMO_RECALL_VECTOR", "on")
	t.Setenv("SIMO_DEBUG", "on")
	m, mock, events := sol95Module(t)
	args := []driver.Value{false, "simo", "agent:simo", "domain:session-main"}
	down := errors.New("index unavailable")
	m.SetVectorRetriever(sol95VectorRetriever(func(context.Context, string, int) ([]VectorHit, error) { return nil, down }))

	sol30Query(mock, sol95HiddenEntitiesSQL, "simo", "agent:simo").WillReturnRows(sol30Rows("id"))
	sol30Query(mock, sol95NamesSQL).WillReturnRows(sol30Rows(sol95NameCols).
		AddRow("ant", "semantic", "project", "Antimony", "antimony", `[]`, 1).
		AddRow("ant-too", "semantic", "project", "Antimony north", "antimony north", `[]`, 1))
	sol95RecallKeyword(mock, sol95RecallGate, args, `"antimony"`, true).WillReturnError(down)
	sol30Query(mock, sol95BindingsSQL, `[]`).WillReturnRows(sol30Rows("entity_id memory_id"))
	sol30Query(mock, sol95AliasesSQL, "%antimony%", "antimony").WillReturnError(down)
	sol95ExpectRecallGraph(mock, sol95RecallGate, args, "ant", 50).WillReturnError(down)
	sol95ExpectRecallGraph(mock, sol95RecallGate, args, "ant-too", 50).WillReturnError(down)
	sol95RecallItems(mock, sol95RecallGate, `[]`, `["ant","ant-too"]`, args).
		WillReturnRows(sol30Rows(sol95RecallItemCols).
			AddRow("m-related", 2, "semantic", "fact", "Rare material", 1, 8, "active", "ant").
			AddRow("m-lower", 3, "semantic", "fact", "Common material", 1, 5, "active", "ant"))

	w, body := memoryRequest(t, m, "GET", "/api/memory/recall?q=antimony&agentId=guest&trace=full&includeDisputed=false", "")
	if w.Code != 200 || body["ok"] != true || len(events.log) != 0 {
		t.Fatalf("public recall returned %d %s, events %#v", w.Code, w.Body.String(), events.log)
	}
	trace := body["trace"].(map[string]any)
	warnings := body["warnings"]
	items := body["items"].([]any)
	if !reflect.DeepEqual(warnings, []any{"no_semantic_path", "fts_unavailable", "vector_unavailable", "graph_degraded"}) ||
		trace["selected"] != nil || trace["entities"] != nil ||
		len(items) != 2 || items[0].(map[string]any)["cite"] != "[mem:m-lower@3]" || items[0].(map[string]any)["why"] != "entity" {
		t.Fatalf("degraded public recall %s", w.Body.String())
	}
}

func TestUnitSol95RecallVisibilityAndFinalReadFailuresReachHTTP(t *testing.T) {
	for _, phase := range []string{"visibility query", "visibility row", "item query", "item cursor"} {
		t.Run(phase, func(t *testing.T) {
			t.Setenv("SIMO_RECALL_R2", "off")
			t.Setenv("SIMO_RECALL_VECTOR", "off")
			m, mock, events := sol95Module(t)
			down := errors.New("fixture has disconnected")
			switch phase {
			case "visibility query":
				sol30Query(mock, sol95HiddenEntitiesSQL, "simo", "agent:simo").WillReturnError(down)
			case "visibility row":
				sol30Query(mock, sol95HiddenEntitiesSQL, "simo", "agent:simo").
					WillReturnRows(sol30Rows("id").AddRow(nil)).RowsWillBeClosed()
			default:
				sol95ExpectNoRecallEntities(mock, "simo")
				sol95RecallKeyword(mock, sol95RecallGate, []driver.Value{true, "simo", "agent:simo", "domain:session-main"}, "钥匙", false).
					WillReturnRows(sol30Rows("id"))
				sol30Query(mock, sol95BindingsSQL, `[]`).WillReturnRows(sol30Rows("entity_id memory_id"))
				sol30Query(mock, sol95AliasesSQL, "%钥匙%", "钥匙").WillReturnRows(sol30Rows("entity_id"))
				read := sol95RecallItems(mock, sol95RecallGate, `[]`, "null", []driver.Value{true, "simo", "agent:simo", "domain:session-main"})
				if phase == "item query" {
					read.WillReturnError(down)
				} else {
					read.WillReturnRows(sol30Rows(sol95RecallItemCols).
						AddRow("m", 1, "semantic", "fact", "备用钥匙", 1, 5, "active", "").RowError(0, down)).RowsWillBeClosed()
				}
			}

			w, body := memoryRequest(t, m, "GET", "/api/memory/recall?query=%E9%92%A5%E5%8C%99", "")
			if w.Code != 500 || body["ok"] != false || len(events.log) != 0 ||
				strings.Contains(w.Body.String(), down.Error()) || !strings.Contains(w.Body.String(), "召回查询失败") {
				t.Fatalf("failed recall %d %s, events %#v", w.Code, w.Body.String(), events.log)
			}
		})
	}
}

func TestUnitSol95RecallClipsLongUnicodeAndReportsBoundedTrace(t *testing.T) {
	t.Setenv("SIMO_RECALL_R2", "off")
	t.Setenv("SIMO_RECALL_VECTOR", "off")
	t.Setenv("SIMO_DEBUG", "on")
	m, mock, _ := sol95Module(t)
	query := strings.Repeat("章", 212)
	text := query + strings.Repeat("节", 700)
	args := []driver.Value{false, "simo", "agent:simo", "domain:session-main"}
	sol95ExpectNoRecallEntities(mock, "simo")
	// The FTS expression sends the complete term. The trace keeps a short excerpt.
	mock.ExpectQuery(regexp.QuoteMeta("memory_fts_v3 MATCH ?")).
		WithArgs(append(append([]driver.Value{}, args...), sqlmock.AnyArg())...).
		WillReturnRows(sol30Rows("id").AddRow("long").AddRow("long-copy"))
	sol30Query(mock, sol95BindingsSQL, `["long","long-copy"]`).WillReturnRows(sol30Rows("entity_id memory_id"))
	sol30Query(mock, sol95AliasesSQL, "%"+query+"%", query).WillReturnRows(sol30Rows("entity_id"))
	sol95RecallItems(mock, sol95RecallGate, `["long","long-copy"]`, "null", args).
		WillReturnRows(sol30Rows(sol95RecallItemCols).
			AddRow("long-copy", 7, "semantic", "fact", text, 1, 5, "active", "").
			AddRow("long", 6, "semantic", "fact", text, 1, 5, "active", ""))
	result := m.recall(t.Context(), RecallRequest{Query: query, SessionID: "main", Trace: "full", Budget: map[string]any{"tokenBudget": float64(400)}})
	if !result.OK || result.Mode != "R1" || !strings.HasPrefix(result.RecallID, "rc-") || len(result.Items) != 1 {
		t.Fatalf("recall did not retain first fitting long item %#v", result)
	}
	item := result.Items[0]
	if item.ItemID != "long" || item.Tokens != 400 || utf8.RuneCountInString(item.Content) != 799 ||
		!strings.HasSuffix(item.Content, "…") || item.Cite != "[mem:long@6]" {
		t.Fatalf("truncated recall item %#v", item)
	}
	plan := result.Trace.(map[string]any)["queryPlan"].(map[string]any)
	if excerpt := plan["normalizedQuery"]; excerpt != strings.Repeat("章", 200) {
		t.Fatalf("query excerpt %q", excerpt)
	}
}

func sol95ContextRecallRows(mock sqlmock.Sqlmock, items *sqlmock.Rows, ids ...string) {
	args := []driver.Value{false, "keeper", "agent:keeper", "domain:session-project", "global", "domain:session-project", "domain:agent-keeper"}
	gate := sol95RecallGate + " AND (m.legacy_scope=? OR m.legacy_scope=? OR m.legacy_scope=?)"
	direct, _ := json.Marshal(ids)
	sol95ExpectNoRecallEntities(mock, "keeper")
	idRows := sol30Rows("id")
	for _, id := range ids {
		idRows.AddRow(id)
	}
	sol95RecallKeyword(mock, gate, args, "手册", false).WillReturnRows(idRows)
	sol30Query(mock, sol95BindingsSQL, string(direct)).WillReturnRows(sol30Rows("entity_id memory_id"))
	sol30Query(mock, sol95AliasesSQL, "%手册%", "手册").WillReturnRows(sol30Rows("entity_id"))
	sol95RecallItems(mock, gate, string(direct), "null", args).WillReturnRows(items)
}

func TestUnitSol95ContextRecallRehydratesCitationsAndHonorsCharacterBudget(t *testing.T) {
	t.Setenv("SIMO_RECALL_R2", "off")
	t.Setenv("SIMO_RECALL_VECTOR", "off")
	m, mock, events := sol95Module(t)
	events.err = errors.New("audit store unavailable")
	items := sol30Rows(sol95RecallItemCols).
		AddRow("a-missing", 4, "semantic", "fact", "手册片段", 1, 5, "active", "").
		AddRow("b-present", 3, "semantic", "fact", "手册今日已经更新完毕", 1, 5, "active", "").
		AddRow("c-unneeded", 2, "semantic", "fact", "另有手册", 1, 5, "active", "")
	sol95ContextRecallRows(mock, items, "a-missing", "b-present", "c-unneeded")
	sol30Query(mock, "FROM memory_items WHERE id = ?", "a-missing").WillReturnRows(sol30Rows(sol30ItemCols))
	sol30Query(mock, "FROM memory_items WHERE id = ?", "b-present").WillReturnRows(sol30Rows(sol30ItemCols).
		AddRow(sol30LegacyItem("b-present", "fact", "domain:session-project", "", "手册今日已更新，细节为……", "active", 5)...))
	sol30Query(mock, "FROM memories WHERE id=?", "b-present").WillReturnRows(sol30Rows("type subtype owner assertion attributed key refs layer valid_from until hash").
		AddRow("semantic", "fact", "agent:keeper", "fact", "", "book", `["can-1"]`, 1, 20, 0, "hash"))
	sol30Query(mock, "SELECT entity_id FROM memory_entities WHERE memory_id=?", "b-present").
		WillReturnRows(sol30Rows("entity_id").AddRow("manuals"))
	sol30Query(mock, "SELECT attributed_to,stance,confidence,source FROM attribution WHERE memory_id=?", "b-present").
		WillReturnRows(sol30Rows("attributed_to stance confidence source"))

	got, err := m.Search(t.Context(), corememory.SearchRequest{SessionID: "project", AgentID: "keeper", Query: " 手册 ", MaxChars: 9})
	if err != nil || len(got.Items) != 1 || got.Query != "手册" || got.Budget != 9 {
		t.Fatalf("contextual recall %#v, %v", got, err)
	}
	item := got.Items[0]
	if item.ID != "b-present" || item.Content != "手册今日已经更新完" || !reflect.DeepEqual(item.Cite, []string{"[mem:b-present@3]"}) ||
		item.OwnerAgent != "agent:keeper" || !reflect.DeepEqual(item.CanonicalRefs, []string{"can-1"}) ||
		!reflect.DeepEqual(item.EntityRefs, []string{"manuals"}) || len(events.log) != 1 || events.log[0].typ != eventlog.TypeMemoryRecall {
		t.Fatalf("contextual projection %#v, events %#v", item, events.log)
	}
}

func TestUnitSol95ContextRecallReportsUnavailableStoreBeforeProjection(t *testing.T) {
	for _, phase := range []string{"visibility", "rehydration"} {
		t.Run(phase, func(t *testing.T) {
			t.Setenv("SIMO_RECALL_R2", "off")
			t.Setenv("SIMO_RECALL_VECTOR", "off")
			m, mock, _ := sol95Module(t)
			down := fmt.Errorf("storage failed at %s", phase)
			if phase == "visibility" {
				sol30Query(mock, sol95HiddenEntitiesSQL, "keeper", "agent:keeper").WillReturnError(down)
			} else {
				sol95ContextRecallRows(mock, sol30Rows(sol95RecallItemCols).AddRow("m1", 2, "semantic", "fact", "手册片段", 1, 5, "active", ""), "m1")
				sol30Query(mock, "FROM memory_items WHERE id = ?", "m1").WillReturnError(down)
			}
			got, err := m.Search(t.Context(), corememory.SearchRequest{SessionID: "project", AgentID: "keeper", Query: "手册"})
			if err == nil || len(got.Items) != 0 || (phase == "visibility" && err.Error() != "读取会话记忆失败") ||
				(phase == "rehydration" && !errors.Is(err, down)) {
				t.Fatalf("failed contextual search %#v, %v", got, err)
			}
		})
	}
}
