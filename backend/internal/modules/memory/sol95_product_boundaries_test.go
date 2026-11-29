package memory

import (
	"database/sql/driver"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestUnitSol95MemoryReadEndpointsDistinguishEmptyCollectionsFromFailure(t *testing.T) {
	for _, tc := range []struct {
		name, path, field string
		total             bool
		prepare           func(sqlmock.Sqlmock)
	}{
		{"legacy items", "/api/memory/items?limit=abc", "items", true, func(mock sqlmock.Sqlmock) {
			sol30Query(mock, "WHERE 1=1 AND status = ? ORDER BY updated_at DESC LIMIT ?", "active", 100).
				WillReturnRows(sol30Rows(sol30ItemCols)).RowsWillBeClosed()
		}},
		{"v3 items", "/api/memory/items?type=semantic", "items", true, func(mock sqlmock.Sqlmock) {
			count, page := sol95ItemPage(mock, "1=1 AND m.type = ? AND m.status = ?", "m.updated_at DESC,m.id ASC", 20, 0, "semantic", "active")
			count.WillReturnRows(sol30Rows("count").AddRow(0))
			page.WillReturnRows(sol30Rows(sol95ListCols)).RowsWillBeClosed()
		}},
		{"scopes", "/api/memory/scopes", "scopes", false, func(mock sqlmock.Sqlmock) {
			sol30Query(mock, sol95ScopesSQL).WillReturnRows(sol30Rows("scope count")).RowsWillBeClosed()
		}},
		{"conflicts", "/api/memory/conflicts", "conflicts", false, func(mock sqlmock.Sqlmock) {
			sol30Query(mock, sol95ConflictsSQL).WillReturnRows(sol30Rows(sol95ConflictCols)).RowsWillBeClosed()
		}},
		{"entities", "/api/memory/entities", "entities", true, func(mock sqlmock.Sqlmock) {
			sol30Query(mock, "SELECT COUNT(*) FROM entities WHERE 1=1 AND status='active'").
				WillReturnRows(sol30Rows("count").AddRow(0))
			sol30Query(mock, "FROM entities WHERE 1=1 AND status='active' ORDER BY updated_at DESC,id LIMIT ? OFFSET ?", 20, 0).
				WillReturnRows(sol30Rows(sol95EntityCols)).RowsWillBeClosed()
		}},
		{"pyramid", "/api/memory/pyramid?entityId=project", "nodes", false, func(mock sqlmock.Sqlmock) {
			sol30Query(mock, "FROM pyramid_nodes WHERE level=? AND view=? AND status='active' AND entity_id=?", 0, "what_happened", "project").
				WillReturnRows(sol30Rows("id entity level view text coverage status created_at")).RowsWillBeClosed()
		}},
		{"consolidation", "/api/memory/consolidation?sessionId=empty", "jobs", true, func(mock sqlmock.Sqlmock) {
			sol30Query(mock, "WHERE (?='' OR session_id=?) ORDER BY created_at DESC LIMIT 50", "empty", "empty").
				WillReturnRows(sol30Rows(sol95JobCols)).RowsWillBeClosed()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, mock, events := sol95Module(t)
			tc.prepare(mock)
			body := sol95Projection(t, m, tc.path)
			if !reflect.DeepEqual(body[tc.field], []any{}) || (tc.total && body["total"] != float64(0)) ||
				body["error"] != nil || len(events.log) != 0 {
				t.Fatalf("successful empty result for %s returned %#v", tc.name, body)
			}
		})
	}
}

func TestUnitSol95PublicRecallReturnsEmptyEvidenceAndReasonForNoHit(t *testing.T) {
	t.Setenv("SIMO_RECALL_VECTOR", "off")
	t.Setenv("SIMO_RECALL_R2", "on")
	m, mock, events := sol95Module(t)
	args := []driver.Value{false, "simo", "agent:simo", "domain:session-main"}
	sol95ExpectNoRecallEntities(mock, "simo")
	sol95RecallKeyword(mock, sol95RecallGate, args, "海棠", false).
		WillReturnRows(sol30Rows("id")).RowsWillBeClosed()
	sol30Query(mock, sol95BindingsSQL, `[]`).WillReturnRows(sol30Rows("entity_id memory_id")).RowsWillBeClosed()
	sol30Query(mock, sol95AliasesSQL, "%海棠%", "海棠").WillReturnRows(sol30Rows("entity_id")).RowsWillBeClosed()
	sol95RecallItems(mock, sol95RecallGate, `[]`, "null", args).WillReturnRows(sol30Rows(sol95RecallItemCols)).RowsWillBeClosed()

	body := sol95Projection(t, m, "/api/memory/recall?query=%E6%B5%B7%E6%A3%A0&includeDisputed=false")
	for _, field := range []string{"entities", "items", "paths"} {
		if !reflect.DeepEqual(body[field], []any{}) {
			t.Fatalf("no-hit recall has invalid %s in %#v", field, body)
		}
	}
	ask, _ := body["ask"].(map[string]any)
	if body["mode"] != "R2" || !reflect.DeepEqual(body["warnings"], []any{"no_semantic_path", "no_hit"}) ||
		ask["kind"] != "missing_entity_or_relation" || len(events.log) != 0 {
		t.Fatalf("no-hit explanation %#v, audit %#v", body, events.log)
	}
}
