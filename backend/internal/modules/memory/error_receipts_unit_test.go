package memory

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestUnitEntityTimelineDistinguishesEmptyFromReadFailure(t *testing.T) {
	const query = "FROM entity_facts WHERE subject_entity=? ORDER BY active_since ASC"
	const endpoint = "/api/memory/entities/project/timeline"
	unavailable := errors.New("storage unavailable")
	for _, stage := range []string{"empty", "query", "bad row", "cursor", "close"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			expect := sol30Query(mock, query, "project")
			if stage == "query" {
				expect.WillReturnError(unavailable)
			} else {
				rows := sol30Rows("fact_key predicate qualifier_json active_memory_id active_since disputed_memory_ids_json")
				switch stage {
				case "bad row":
					rows.AddRow("fact-1", "status", "{}", "mem-1", 42, "[]").
						AddRow("fact-2", "status", "{}", "mem-2", "invalid timestamp", "[]")
				case "cursor":
					rows.AddRow("fact-1", "status", "{}", "mem-1", 42, "[]").
						AddRow("fact-2", "status", "{}", "mem-2", 43, "[]").RowError(1, unavailable)
				case "close":
					rows.CloseError(unavailable)
				}
				expect.WillReturnRows(rows).RowsWillBeClosed()
			}
			w, body := memoryRequest(t, m, http.MethodGet, endpoint, "")
			if stage == "empty" {
				want := map[string]any{"ok": true, "facts": []any{}, "events": []any{}}
				if w.Code != http.StatusOK || !reflect.DeepEqual(body, want) {
					t.Fatalf("empty timeline: %d %s", w.Code, w.Body.String())
				}
				return
			}
			want := map[string]any{"ok": false, "code": "internal", "error": "读取实体时间线失败"}
			if w.Code != http.StatusInternalServerError || !reflect.DeepEqual(body, want) {
				t.Fatalf("failed timeline exposed empty or partial data: %d %s", w.Code, w.Body.String())
			}
		})
	}
}

type recallSeedWriteCounter struct {
	memoryStore
	attempts int
}

func (s *recallSeedWriteCounter) Write(ctx context.Context, write func(*sql.Tx) error) error {
	s.attempts++
	return s.memoryStore.Write(ctx, write)
}

func TestUnitRecallSeedBaseWriteFailureStopsBeforeVectorRebuild(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "on")
	const endpoint = "/api/debug/recall/seed"
	const seed = `{"entities":[{"id":"project","name":"Project","aliases":["P"]}],
		"relations":[{"id":"rel","from_entity":"project","to_entity":"team","rel_type":"related"}],
		"memoryItems":[{"id":"mem","content":"蓝鹭","version":3,"entityRefs":["project"],"entity_refs":["team"]}]}`
	unavailable := errors.New("controlled base transaction failure")
	a := sqlmock.AnyArg()
	steps := []struct {
		stage, sql string
		args       []driver.Value
	}{
		{"entity", "INSERT INTO entities", []driver.Value{"project", "semantic", "concept", "Project", "Project", `["P"]`, "agent:simo", "active", a, a}},
		{"canonical alias", "INSERT OR REPLACE INTO recall_aliases", []driver.Value{"project", "project", a}},
		{"provided alias", "INSERT OR REPLACE INTO recall_aliases", []driver.Value{"p", "project", a}},
		{"clear entity FTS", "DELETE FROM recall_entity_fts WHERE entity_id=?", []driver.Value{"project"}},
		{"insert entity FTS", "INSERT INTO recall_entity_fts", []driver.Value{"project", "Project", "P"}},
		{"relation", "INSERT OR IGNORE INTO entity_relations", []driver.Value{"rel", "project", "team", "related", `{"sourceItem":"","sourceVersion":0}`, .8, a, a}},
		{"forward edge", "INSERT OR REPLACE INTO recall_edges", []driver.Value{"rel", "forward", "project", "related", "team", "", 0, .8, a}},
		{"reverse edge", "INSERT OR REPLACE INTO recall_edges", []driver.Value{"rel", "reverse", "team", "related", "project", "", 0, .8, a}},
		{"", "INSERT INTO memories", []driver.Value{"mem", "semantic", "", "agent:simo", "蓝鹭", "active", 3, 1, a, a, a}},
		{"", "DELETE FROM memory_fts_v3 WHERE memory_id=?", []driver.Value{"mem"}},
		{"", "INSERT INTO memory_fts_v3", []driver.Value{"mem", "蓝鹭"}},
		{"clear prior bindings", "DELETE FROM memory_entities WHERE memory_id=?", []driver.Value{"mem"}},
		{"camelCase entity binding", "INSERT OR IGNORE INTO memory_entities", []driver.Value{"mem", "project"}},
		{"versioned entity binding", "INSERT OR IGNORE INTO memory_item_entities", []driver.Value{"mem", 3, "project", a}},
		{"snake_case entity binding", "INSERT OR IGNORE INTO memory_entities", []driver.Value{"mem", "team"}},
	}
	for _, stage := range []string{"begin", "entity", "canonical alias", "provided alias", "clear entity FTS", "insert entity FTS",
		"relation", "forward edge", "reverse edge", "clear prior bindings", "camelCase entity binding", "versioned entity binding", "snake_case entity binding", "commit"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			writes := &recallSeedWriteCounter{memoryStore: m.store}
			m.store = writes
			begin := mock.ExpectBegin()
			if stage == "begin" {
				begin.WillReturnError(unavailable)
			} else {
				for _, step := range steps {
					if step.stage == stage {
						sol95FailExec(mock, step.sql, unavailable, step.args...)
						break
					}
					sol30Exec(mock, step.sql, step.args...)
				}
				if stage == "commit" {
					mock.ExpectCommit().WillReturnError(unavailable)
				} else {
					mock.ExpectRollback()
				}
			}
			w, body := memoryRequest(t, m, http.MethodPost, endpoint, seed)
			detail, _ := body["error"].(map[string]any)
			message, _ := detail["message"].(string)
			if w.Code != http.StatusInternalServerError || body["ok"] != false || detail["code"] != "internal" ||
				!strings.Contains(message, unavailable.Error()) || body["vectors"] != nil || body["warnings"] != nil {
				t.Fatalf("base transaction failure: %d %s", w.Code, w.Body.String())
			}
			if writes.attempts != 1 {
				t.Fatalf("transaction attempts = %d, want only the import", writes.attempts)
			}
		})
	}
}

func TestUnitRecallSeedDistinguishesVectorDegradationFromEmptyIndex(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "on")
	const endpoint = "/api/debug/recall/seed"
	unavailable := errors.New("controlled vector transaction failure")
	for _, stage := range []string{"empty", "begin", "read", "write", "commit"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			mock.ExpectBegin()
			mock.ExpectCommit()
			begin := mock.ExpectBegin()
			switch stage {
			case "begin":
				begin.WillReturnError(unavailable)
			case "read":
				sol30Query(mock, sol95VectorSourceMemory).WillReturnError(unavailable)
				mock.ExpectRollback()
			case "write":
				sol30Query(mock, sol95VectorSourceMemory).WillReturnRows(sol30Rows("id content")).RowsWillBeClosed()
				sol30Query(mock, sol95VectorSourceEntity).WillReturnRows(sol30Rows("id name canonical_name aliases_json")).RowsWillBeClosed()
				sol95FailExec(mock, "DELETE FROM recall_vectors", unavailable)
				mock.ExpectRollback()
			case "commit":
				// A non-empty index was computed, but its transaction could not publish it.
				sol95ExpectVectorSources(mock, sol30Rows("id content").AddRow("mem", "蓝鹭"))
				sol30Exec(mock, "INSERT OR REPLACE INTO recall_vector_terms", "2:蓝鹭", 1, sqlmock.AnyArg())
				sol30Exec(mock, "INSERT INTO recall_vectors", "memory", "mem", `{"2:蓝鹭":1}`, 1.0, sqlmock.AnyArg())
				mock.ExpectCommit().WillReturnError(unavailable)
			case "empty":
				sol95ExpectVectorSources(mock, sol30Rows("id content"))
				mock.ExpectCommit()
			}
			w, body := memoryRequest(t, m, http.MethodPost, endpoint, `{}`)
			want := map[string]any{"ok": true, "vectors": nil, "warnings": []any{"vector_unavailable"}}
			if stage == "empty" {
				want = map[string]any{"ok": true, "vectors": map[string]any{"documents": float64(0), "terms": float64(0)}}
			}
			if w.Code != http.StatusOK || !reflect.DeepEqual(body, want) {
				t.Fatalf("import receipt after %s: %d %s", stage, w.Code, w.Body.String())
			}
		})
	}
}
