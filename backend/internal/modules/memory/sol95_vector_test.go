package memory

import (
	"database/sql/driver"
	"errors"
	"math"
	"reflect"
	"testing"
)

const (
	sol95VectorTerms = "SELECT term,df FROM recall_vector_terms"
	sol95VectorSize  = "SELECT COUNT(*) FROM recall_vectors"
	sol95VectorDocs  = "SELECT kind,ref_id,vector_json,norm FROM recall_vectors"
)

func TestUnitSol95LocalVectorRanksEntityAndMemoryHitsAndCapsTiesStably(t *testing.T) {
	t.Setenv("SIMO_RECALL_VECTOR", "on")
	m, mock, _ := sol95Module(t)
	sol30Query(mock, sol95VectorTerms, `["2:xy"]`).
		WillReturnRows(sol30Rows("term df").AddRow("2:xy", 4)).RowsWillBeClosed()
	sol30Query(mock, sol95VectorSize).WillReturnRows(sol30Rows("count").AddRow(5))
	sol30Query(mock, sol95VectorDocs).WillReturnRows(sol30Rows("kind id json norm").
		AddRow("memory", "same-b", `{"2:xy":1}`, 1.0).
		AddRow("memory", "off-topic", `{"2:zz":1}`, 1.0).
		AddRow("entity", "entity-match", `{"2:xy":2,"2:yy":2}`, math.Sqrt(8)).
		AddRow("memory", "same-a", `{"2:xy":1}`, 1.0).
		AddRow("memory", "weaker", `{"2:xy":1,"2:yz":3}`, math.Sqrt(10))).RowsWillBeClosed()

	hits, err := m.SearchVector(t.Context(), " XY ", 3)
	if err != nil || len(hits) != 3 || hits[0].ItemID != "same-a" || hits[1].ItemID != "same-b" || hits[2].EntityID != "entity-match" ||
		math.Abs(hits[0].Score-1) > 1e-10 || math.Abs(hits[2].Score-math.Sqrt(.5)) > 1e-10 {
		t.Fatalf("vector candidates %#v, %v", hits, err)
	}
}

func TestUnitSol95LocalVectorDistinguishesUnavailableFromValidNoHits(t *testing.T) {
	t.Setenv("SIMO_RECALL_VECTOR", "on")
	const firstRow = `{"2:xy":1}`
	down := errors.New("vector storage unavailable")
	for _, tc := range []struct {
		name, phase string
		row         []driver.Value
		unavailable bool
	}{
		{"terms query failed", "term query", nil, true},
		{"invalid term row", "term scan", []driver.Value{"2:xy", nil}, true},
		{"interrupted term cursor", "term cursor", nil, true},
		{"new index has no documents", "empty index", nil, true},
		{"no known term in existing index", "empty terms", nil, false},
		{"failed document count", "count query", nil, true},
		{"documents query failed", "doc query", nil, true},
		{"invalid row shape", "doc scan", []driver.Value{"memory", nil, firstRow, 1}, true},
		{"corrupt vector payload", "doc scan", []driver.Value{"memory", "bad", "{", 1}, true},
		{"invalid magnitude", "doc scan", []driver.Value{"memory", "bad", firstRow, 0}, true},
		{"interrupted document cursor", "doc cursor", nil, true},
		{"no overlap", "doc scan", []driver.Value{"memory", "off", `{"2:yy":1}`, 1}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			step := sol30Query(mock, sol95VectorTerms, `["2:xy"]`)
			terms := sol30Rows("term df")
			switch tc.phase {
			case "term query":
				step.WillReturnError(down)
			case "term scan":
				step.WillReturnRows(terms.AddRow(tc.row...)).RowsWillBeClosed()
			case "term cursor":
				step.WillReturnRows(terms.AddRow("2:xy", 1).RowError(0, down)).RowsWillBeClosed()
			default:
				if tc.phase != "empty terms" {
					terms.AddRow("2:xy", 1)
				}
				step.WillReturnRows(terms).RowsWillBeClosed()
				size := sol30Query(mock, sol95VectorSize)
				switch tc.phase {
				case "count query":
					size.WillReturnError(down)
				case "empty index":
					size.WillReturnRows(sol30Rows("count").AddRow(0))
				case "empty terms":
					size.WillReturnRows(sol30Rows("count").AddRow(1))
				default:
					size.WillReturnRows(sol30Rows("count").AddRow(2))
					read := sol30Query(mock, sol95VectorDocs)
					docs := sol30Rows("kind id json norm").AddRow("memory", "known", firstRow, 1)
					switch tc.phase {
					case "doc query":
						read.WillReturnError(down)
					case "doc cursor":
						read.WillReturnRows(docs.AddRow("memory", "interrupted", firstRow, 1).RowError(1, down)).RowsWillBeClosed()
					default:
						if tc.unavailable {
							docs.AddRow(tc.row...)
						} else {
							docs = sol30Rows("kind id json norm").AddRow(tc.row...)
						}
						read.WillReturnRows(docs).RowsWillBeClosed()
					}
				}
			}
			hits, err := m.SearchVector(t.Context(), "xy", 0)
			if tc.unavailable {
				if !errors.Is(err, ErrVectorUnavailable) || hits != nil {
					t.Fatalf("bad index returned %#v, %v", hits, err)
				}
			} else if err != nil || hits == nil || len(hits) != 0 {
				t.Fatalf("unused term returned %#v, %v", hits, err)
			}
		})
	}
}

func TestUnitSol95VectorScopeFilterFailsClosedOnUnreadableRows(t *testing.T) {
	down := errors.New("visibility read unavailable")
	for _, stage := range []string{"query", "scan", "cursor"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			v := recallVisibility{where: "m.legacy_scope=?", args: []any{"task:current"}}
			exp := sol30Query(mock, "WHERE m.id IN (SELECT value FROM json_each(?)) AND m.legacy_scope=?", `["candidate"]`, "task:current")
			switch stage {
			case "query":
				exp.WillReturnError(down)
			case "scan":
				exp.WillReturnRows(sol30Rows("id").AddRow(nil)).RowsWillBeClosed()
			case "cursor":
				exp.WillReturnRows(sol30Rows("id").AddRow("candidate").AddRow("ignored").RowError(1, down)).RowsWillBeClosed()
			}
			got, err := m.visibleVectorHits(t.Context(), v, []VectorHit{{ItemID: "candidate", Score: .8}, {EntityID: "base", Score: .6}})
			if err == nil || got != nil || (stage != "scan" && !errors.Is(err, down)) {
				t.Fatalf("scope failure returned %#v, %v", got, err)
			}
		})
	}
}

func TestUnitSol95KeywordRecallReportsMalformedEvidenceRow(t *testing.T) {
	m, mock, _ := sol95Module(t)
	v := recallVisibility{where: "m.legacy_scope=?", args: []any{"global"}}
	sol95RecallKeyword(mock, v.where, []driver.Value{"global"}, `"coffee"`, true).
		WillReturnRows(sol30Rows("id").AddRow("known").AddRow(nil)).RowsWillBeClosed()
	got, err := m.keywordRecall(t.Context(), v, "coffee")
	if err == nil || !reflect.DeepEqual(got, map[string]float64(nil)) {
		t.Fatalf("malformed keyword row returned %#v, %v", got, err)
	}
}
