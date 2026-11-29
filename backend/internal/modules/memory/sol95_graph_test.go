package memory

import (
	"database/sql/driver"
	"errors"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestUnitSol95RecallGraphKeepsHighestRankedBranchesWithVersionedCitations(t *testing.T) {
	t.Setenv("SIMO_RECALL_R2", "on")
	m, mock, _ := sol95Module(t)
	const gate = "m.status='active'"
	v := recallVisibility{where: gate, entities: map[string]bool{"private": true}}
	sol95ExpectRecallGraph(mock, gate, nil, "root", 2).WillReturnRows(sol30Rows(sol95RecallEdgeCols).
		AddRow("root", "related", "beta", "mb", 2, .8, "b").
		AddRow("root", "related", "alpha", "ma", 5, .8, "a")).RowsWillBeClosed()
	sol95ExpectRecallGraph(mock, gate, nil, "peer", 2).WillReturnRows(sol30Rows(sol95RecallEdgeCols).
		AddRow("peer", "related", "private", "secret", 1, .99, "private").
		AddRow("peer", "related", "dropped", "md", 1, .3, "drop")).RowsWillBeClosed()
	sol95ExpectRecallGraph(mock, gate, nil, "alpha", 2).WillReturnRows(sol30Rows(sol95RecallEdgeCols).
		AddRow("alpha", "related", "root", "cycle", 1, .9, "cycle").
		AddRow("alpha", "related", "gamma", "mg", 4, .8, "g")).RowsWillBeClosed()
	sol95ExpectRecallGraph(mock, gate, nil, "beta", 2).WillReturnError(errors.New("branch unavailable"))

	scores := map[string]float64{"root": 1, "peer": .9}
	why := map[string]string{"root": "alias_or_name", "peer": "alias"}
	got := m.expandRecallGraph(t.Context(), []string{"root", "peer", "root"}, scores, why, map[string]any{"maxPerLayer": 2}, v)
	if !reflect.DeepEqual(got.warnings, []string{"graph_degraded"}) || len(got.paths) != 3 || got.edgeVisits != 5 {
		t.Fatalf("bounded graph's paths %#v, warnings %#v, visits %d", got.paths, got.warnings, got.edgeVisits)
	}
	for i, want := range [][]string{{"root", "alpha"}, {"root", "beta"}, {"root", "alpha", "gamma"}} {
		if !reflect.DeepEqual(got.paths[i].Entities, want) {
			t.Fatalf("path %d = %#v, want entities %#v", i, got.paths[i], want)
		}
	}
	if !reflect.DeepEqual(got.paths[2].Cite, []string{"[mem:ma@5]", "[mem:mg@4]"}) ||
		got.paths[2].Score >= got.paths[0].Score || why["gamma"] != "graph" || scores["dropped"] != 0 || scores["private"] != 0 {
		t.Fatalf("versioned graph %#v, scores %#v, reasons %#v", got.paths, scores, why)
	}
}

func TestUnitSol95RecallGraphStopsOnEdgeBudgetAndOmitsUncitedLinks(t *testing.T) {
	t.Setenv("SIMO_RECALL_R2", "on")
	m, mock, _ := sol95Module(t)
	const gate = "m.status='active'"
	sol95ExpectRecallGraph(mock, gate, nil, "root", 50).WillReturnRows(sol30Rows(sol95RecallEdgeCols).
		AddRow("root", "related", "uncited", "", 0, .99, "uncited").
		AddRow("root", "related", "", "missing", 1, .99, "missing").
		AddRow("root", "related", "malformed", "broken", 1, nil, "malformed").
		AddRow("root", "related", "low", "m-low", 1, .1, "low").
		AddRow("root", "related", "included", "m1", 1, .9, "good").
		AddRow("root", "related", "over-budget", "m2", 1, .8, "over-budget")).RowsWillBeClosed()
	got := m.expandRecallGraph(t.Context(), []string{"root", "next-root"}, map[string]float64{"root": 1}, map[string]string{},
		map[string]any{"maxEdges": 1}, recallVisibility{where: gate})
	if got.edgeVisits != 1 || !reflect.DeepEqual(got.warnings, []string{"edge_budget"}) || len(got.paths) != 1 ||
		!reflect.DeepEqual(got.paths[0].Entities, []string{"root", "included"}) ||
		!reflect.DeepEqual(got.paths[0].Cite, []string{"[mem:m1@1]"}) {
		t.Fatalf("limited graph returned %#v", got)
	}
}

const (
	sol95PublicRootSQL  = "FROM entities WHERE id=? AND status='active'"
	sol95PublicEdgeSQL  = "FROM entity_relations r JOIN entities e ON e.id=CASE WHEN r.from_entity=? THEN r.to_entity ELSE r.from_entity END"
	sol95PublicEdgeCols = "id from to relation source confidence valid_from valid_to neighbor name kind"
)

func sol95PublicEdges(mock sqlmock.Sqlmock, root string, relationTypes ...string) *sqlmock.ExpectedQuery {
	a := sqlmock.AnyArg()
	query := regexp.QuoteMeta(sol95PublicEdgeSQL) +
		".*" + regexp.QuoteMeta("e.status='active' AND r.valid_from<=? AND (r.valid_to=0 OR r.valid_to>?)")
	if len(relationTypes) > 0 {
		query += regexp.QuoteMeta(" AND r.rel_type IN (" + strings.TrimSuffix(strings.Repeat("?,", len(relationTypes)), ",") + ")")
	}
	args := []driver.Value{root, root, root, a, a}
	for _, relation := range relationTypes {
		args = append(args, relation)
	}
	return mock.ExpectQuery(query + regexp.QuoteMeta(" ORDER BY r.confidence DESC,r.id")).WithArgs(args...)
}

func TestUnitSol95MemoryGraphFiltersAndKeepsBothEndpointsWithinNodeBudget(t *testing.T) {
	m, mock, _ := sol95Module(t)
	sol30Query(mock, sol95PublicRootSQL, "root").WillReturnRows(sol30Rows("name kind").AddRow("Root", "concept"))
	sol95PublicEdges(mock, "root", "related", "depends").WillReturnRows(sol30Rows(sol95PublicEdgeCols).
		AddRow("edge-a", "root", "a", "related", "canonical", .9, 20, 0, "a", "First", "concept").
		AddRow("edge-b", "root", "b", "depends", "canonical", .8, 21, 0, "b", "Second", "concept").
		AddRow("edge-c", "root", "c", "depends", "canonical", .7, 22, 0, "c", "Too many", "concept")).RowsWillBeClosed()
	sol95PublicEdges(mock, "a", "related", "depends").WillReturnRows(sol30Rows(sol95PublicEdgeCols).
		AddRow("edge-a", "root", "a", "related", "canonical", .9, 20, 0, "root", "Root", "concept").
		AddRow("edge-cross", "b", "a", "depends", "canonical", .7, 22, int64(4102444800000), "b", "Second", "concept")).RowsWillBeClosed()
	sol95PublicEdges(mock, "b", "related", "depends").WillReturnRows(sol30Rows(sol95PublicEdgeCols)).
		RowsWillBeClosed()
	w, body := memoryRequest(t, m, http.MethodGet, "/api/memory/graph?entityId=root&depth=2&limitNodes=3&relTypes=related,depends", "")
	if w.Code != 200 || body["ok"] != true {
		t.Fatalf("graph response %d %s", w.Code, w.Body.String())
	}
	nodes := body["nodes"].([]any)
	edges := body["edges"].([]any)
	if len(nodes) != 3 || len(edges) != 3 {
		t.Fatalf("node budget graph %s", w.Body.String())
	}
	for i, id := range []string{"root", "a", "b"} {
		if nodes[i].(map[string]any)["id"] != id {
			t.Fatalf("graph nodes %#v", nodes)
		}
	}
	for i, id := range []string{"edge-a", "edge-b", "edge-cross"} {
		if edges[i].(map[string]any)["id"] != id {
			t.Fatalf("graph edges %#v", edges)
		}
	}
	last := edges[2].(map[string]any)
	if last["from"] != "b" || last["to"] != "a" || last["validTo"] != float64(4102444800000) {
		t.Fatalf("last relation %#v", last)
	}
}

func TestUnitSol95MemoryGraphDistinguishesMissingRootFromReadFailure(t *testing.T) {
	for _, stage := range []string{"missing", "root", "edges", "edge values", "edge cursor"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			down := errors.New("relation index unavailable")
			read := sol30Query(mock, sol95PublicRootSQL, "root")
			switch stage {
			case "missing":
				read.WillReturnRows(sol30Rows("name kind"))
			case "root":
				read.WillReturnError(down)
			default:
				read.WillReturnRows(sol30Rows("name kind").AddRow("Root", "concept"))
				edge := sol95PublicEdges(mock, "root")
				switch stage {
				case "edges":
					edge.WillReturnError(down)
				case "edge values":
					edge.WillReturnRows(sol30Rows(sol95PublicEdgeCols).
						AddRow("r", "root", "a", "related", "canonical", nil, 1, 0, "a", "A", "concept")).RowsWillBeClosed()
				case "edge cursor":
					edge.WillReturnRows(sol30Rows(sol95PublicEdgeCols).
						AddRow("r", "root", "a", "related", "canonical", .5, 1, 0, "a", "A", "concept").RowError(0, down)).RowsWillBeClosed()
				}
			}
			w, body := memoryRequest(t, m, http.MethodGet, "/api/memory/graph?entityId=root", "")
			if stage == "missing" {
				if w.Code != 200 || body["ok"] != true || !reflect.DeepEqual(body["nodes"], []any{}) || !reflect.DeepEqual(body["edges"], []any{}) {
					t.Fatalf("missing-root result %d %s", w.Code, w.Body.String())
				}
			} else if w.Code != 500 || body["ok"] != false || !strings.Contains(w.Body.String(), "读取实体关系图失败") ||
				strings.Contains(w.Body.String(), down.Error()) {
				t.Fatalf("graph read failure %d %s", w.Code, w.Body.String())
			}
		})
	}
}
