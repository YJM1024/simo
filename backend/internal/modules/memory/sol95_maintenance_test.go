package memory

import (
	"database/sql/driver"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

const (
	sol95VectorSourceMemory = "FROM memories WHERE status IN ('active','disputed') AND content<>'' ORDER BY id"
	sol95VectorSourceEntity = "FROM entities WHERE status='active' AND entity_class='semantic' ORDER BY id"
)

func sol95ExpectVectorSources(mock sqlmock.Sqlmock, docs *sqlmock.Rows) {
	sol30Query(mock, sol95VectorSourceMemory).WillReturnRows(docs).RowsWillBeClosed()
	sol30Query(mock, sol95VectorSourceEntity).WillReturnRows(sol30Rows("id name canonical_name aliases_json")).RowsWillBeClosed()
	sol30Exec(mock, "DELETE FROM recall_vectors")
	sol30Exec(mock, "DELETE FROM recall_vector_terms")
}

func TestUnitSol95RecallSeedPersistsRoutesVersionBindingsAndKeepsRetractedOutOfIndex(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "on")
	m, mock, _ := sol95Module(t)
	mock.ExpectBegin()
	a := sqlmock.AnyArg()
	sol30Exec(mock, "INSERT INTO entities", "ent-project", "mount", "project", "Blue Heron", "Blue Project", `["青鹭","River Heron"]`, "agent:simo", "active", a, a)
	for _, alias := range []string{"blue project", "青鹭", "river heron"} {
		sol30Exec(mock, "INSERT OR REPLACE INTO recall_aliases", alias, "ent-project", a)
	}
	sol30Exec(mock, "DELETE FROM recall_entity_fts WHERE entity_id=?", "ent-project")
	sol30Exec(mock, "INSERT INTO recall_entity_fts", "ent-project", "Blue Project", "青鹭 River Heron")

	sol30Exec(mock, "INSERT INTO entities", "ent-peer", "mount", "concept", "Partner", "Partner", "null", "agent:simo", "active", a, a)
	sol30Exec(mock, "INSERT OR REPLACE INTO recall_aliases", "partner", "ent-peer", a)
	sol30Exec(mock, "DELETE FROM recall_entity_fts WHERE entity_id=?", "ent-peer")
	sol30Exec(mock, "INSERT INTO recall_entity_fts", "ent-peer", "Partner", "")
	sol30Exec(mock, "INSERT OR IGNORE INTO entity_relations", "rel", "ent-project", "ent-peer", "related",
		`{"sourceItem":"mem-open","sourceVersion":4}`, .84, a, a)
	sol30Exec(mock, "INSERT OR REPLACE INTO recall_edges", "rel", "forward", "ent-project", "related", "ent-peer", "mem-open", 4, .84, a)
	sol30Exec(mock, "INSERT OR REPLACE INTO recall_edges", "rel", "reverse", "ent-peer", "related", "ent-project", "mem-open", 4, .84, a)

	sol30Exec(mock, "INSERT INTO memories", "mem-open", "working", "progress", "agent:simo", "蓝鹭", "active", 4, 0, a, a, a)
	sol30Exec(mock, "DELETE FROM memory_fts_v3 WHERE memory_id=?", "mem-open")
	sol30Exec(mock, "INSERT INTO memory_fts_v3", "mem-open", "蓝鹭")
	sol30Exec(mock, "DELETE FROM memory_entities WHERE memory_id=?", "mem-open")
	sol30Exec(mock, "INSERT OR IGNORE INTO memory_entities", "mem-open", "ent-project")
	sol30Exec(mock, "INSERT OR IGNORE INTO memory_item_entities", "mem-open", 4, "ent-project", a)
	sol30Exec(mock, "INSERT OR IGNORE INTO memory_entities", "mem-open", "ent-peer")
	sol30Exec(mock, "INSERT INTO memories", "mem-retracted", "semantic", "", "agent:simo", "旧值", "retracted", 1, 1, a, a, a)
	sol30Exec(mock, "DELETE FROM memory_fts_v3 WHERE memory_id=?", "mem-retracted")
	sol30Exec(mock, "DELETE FROM memory_entities WHERE memory_id=?", "mem-retracted")
	mock.ExpectCommit()

	mock.ExpectBegin()
	sol95ExpectVectorSources(mock, sol30Rows("id content").AddRow("mem-open", "蓝鹭"))
	sol30Exec(mock, "INSERT OR REPLACE INTO recall_vector_terms", "2:蓝鹭", 1, a)
	sol30Exec(mock, "INSERT INTO recall_vectors", "memory", "mem-open", `{"2:蓝鹭":1}`, 1.0, a)
	mock.ExpectCommit()

	w, body := memoryRequest(t, m, http.MethodPost, "/api/debug/recall/seed", `{
		"entities":[{"id":"ent-project","kind":"project","entityClass":"mount","name":"Blue Heron","canonicalName":"Blue Project","aliases":["青鹭","River Heron"]},
			{"id":"ent-peer","entity_class":"mount","canonical_name":"Partner"},{"id":63}],
		"relations":[{"id":"rel","from_entity":"ent-project","to_entity":"ent-peer","relType":"related","sourceItem":"mem-open","sourceVersion":4,"confidence":0.84}],
		"memoryItems":[{"itemId":"mem-open","type":"working","subType":"progress","content":"蓝鹭","version":4,"layer":0,"entityRefs":["ent-project",null],"entity_refs":["ent-peer"]},
			{"id":"mem-retracted","content":"旧值","status":"retracted"},{"content":"ignore"}]
	}`)
	if w.Code != 200 || body["ok"] != true {
		t.Fatalf("seed receipt %d %s", w.Code, w.Body.String())
	}
	vectors := body["vectors"].(map[string]any)
	if vectors["documents"] != float64(1) || vectors["terms"] != float64(1) {
		t.Fatalf("seed vector stats %#v", vectors)
	}
}

func TestUnitSol95RecallSeedIndexWriteErrorsRollBackAndReturnFailure(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "on")
	for _, stage := range []string{"INSERT INTO memories", "DELETE FROM memory_fts_v3", "INSERT INTO memory_fts_v3"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			a := sqlmock.AnyArg()
			down := errors.New("seed write failed")
			mock.ExpectBegin()
			for _, step := range []struct {
				sql    string
				params []driver.Value
			}{
				{"INSERT INTO memories", []driver.Value{"mem", "semantic", "", "agent:simo", "旧值", "active", 1, 1, a, a, a}},
				{"DELETE FROM memory_fts_v3", []driver.Value{"mem"}},
				{"INSERT INTO memory_fts_v3", []driver.Value{"mem", "旧值"}},
			} {
				if step.sql == stage {
					sol95FailExec(mock, step.sql, down, step.params...)
					break
				}
				sol30Exec(mock, step.sql, step.params...)
			}
			mock.ExpectRollback()
			w, body := memoryRequest(t, m, http.MethodPost, "/api/debug/recall/seed", `{"memory_items":[{"id":"mem","content":"旧值"}]}`)
			if w.Code != 500 || body["ok"] != false || body["vectors"] != nil {
				t.Fatalf("failed seed %d %s", w.Code, w.Body.String())
			}
			detail := body["error"].(map[string]any)
			if detail["code"] != "internal" || !strings.Contains(detail["message"].(string), down.Error()) {
				t.Fatalf("seed detail %#v", detail)
			}
		})
	}
}

func TestUnitSol95MaintenanceStatusReportsIndexDiscrepanciesAndMode(t *testing.T) {
	t.Setenv("SIMO_RECALL_VECTOR", "on")
	m, mock, _ := sol95Module(t)
	const statusQuery = "COALESCE((SELECT updated_at FROM recall_meta WHERE key='rebuilt_at'),0)"
	for _, model := range []string{"v3", "legacy"} {
		m.v3Read = model == "v3"
		sol30Query(mock, statusQuery).WillReturnRows(sol30Rows("version legacy items indexed missing unmigrated vectors rebuilt").
			AddRow(7, 15, 14, 10, 2, 1, 6, 4900))
		body := sol95Projection(t, m, "/api/memory/maintenance")
		if body["readModel"] != model || body["schemaVersion"] != float64(7) || body["missingItems"] != float64(2) ||
			body["unmigratedItems"] != float64(1) || body["vectorEnabled"] != true ||
			body["vectorDocuments"] != float64(6) || body["lastRebuiltAt"] != float64(4900) {
			t.Fatalf("index status %#v", body)
		}
	}
	sol30Query(mock, statusQuery).WillReturnError(errors.New("status storage unavailable"))
	sol95ProjectionError(t, m, "/api/memory/maintenance", 500, "读取记忆索引状态失败")
}

var sol95RebuildResetSQL = []string{
	"DELETE FROM memory_fts",
	"INSERT INTO memory_fts(item_id,content) SELECT id,content FROM memory_items WHERE status<>'retracted'",
	"DELETE FROM memory_fts_v3",
	"INSERT INTO memory_fts_v3(memory_id,content) SELECT id,content FROM memories WHERE status<>'retracted'",
	"DELETE FROM recall_aliases",
	"DELETE FROM recall_entity_fts",
	"DELETE FROM recall_edges WHERE NOT EXISTS (SELECT 1 FROM entity_relations r WHERE r.id=recall_edges.edge_id)",
}

func sol95ExpectIndexResets(mock sqlmock.Sqlmock, fail bool, failure error) {
	for i, stmt := range sol95RebuildResetSQL {
		next := mock.ExpectExec("^" + regexp.QuoteMeta(stmt) + "$").WithoutArgs()
		if fail && i == 3 {
			next.WillReturnError(failure)
			return
		}
		next.WillReturnResult(sqlmock.NewResult(0, 1))
	}
}

func TestUnitSol95RebuildPrunesDerivedIndexAndRetainsHistoricalEdgeCitation(t *testing.T) {
	m, mock, _ := sol95Module(t)
	sol95ExpectRebuild(mock, "", nil)
	w, body := memoryRequest(t, m, http.MethodPost, "/api/maintenance/memory/rebuild", "{}")
	if w.Code != 200 || body["ok"] != true || body["rebuilt"] != true || body["entities"] != float64(1) || body["edges"] != float64(2) {
		t.Fatalf("rebuild response %d %s", w.Code, w.Body.String())
	}
	vectors := body["vectors"].(map[string]any)
	if vectors["documents"] != float64(0) || vectors["terms"] != float64(0) {
		t.Fatalf("rebuild vector stats %#v", vectors)
	}
}

func TestUnitSol95RebuildFailureDoesNotPublishNewIndexGeneration(t *testing.T) {
	for _, stage := range []string{"reset", "entity query", "entity scan", "entity cursor", "alias", "entity FTS",
		"relation count", "reverse edge", "pyramid", "vector terms", "rebuilt marker"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			sol95ExpectRebuild(mock, stage, errors.New("index failure"))
			w, body := memoryRequest(t, m, http.MethodPost, "/api/maintenance/memory/rebuild", "{}")
			if w.Code != 500 || body["ok"] != false || body["error"] != "重建记忆索引失败" ||
				body["rebuilt"] != nil || body["vectors"] != nil {
				t.Fatalf("rebuild was published after %s: %d %s", stage, w.Code, w.Body.String())
			}
		})
	}
}

func sol95ExpectRebuild(mock sqlmock.Sqlmock, stage string, down error) {
	mock.ExpectBegin()
	if stage != "" {
		defer mock.ExpectRollback()
	}
	sol95ExpectIndexResets(mock, stage == "reset", down)
	if stage == "reset" {
		return
	}
	a := sqlmock.AnyArg()
	e := sol30Query(mock, "FROM entities WHERE status='active' ORDER BY id")
	rows := sol30Rows("id name canonical_name aliases_json")
	switch stage {
	case "entity query":
		e.WillReturnError(down)
		return
	case "entity scan":
		e.WillReturnRows(rows.AddRow("project", "Old project", nil, `[]`)).RowsWillBeClosed()
		return
	case "entity cursor":
		e.WillReturnRows(rows.AddRow("project", "Old project", "project-x", `["旧名"]`).RowError(0, down)).RowsWillBeClosed()
		return
	}
	e.WillReturnRows(rows.AddRow("project", "Old project", "project-x", `["旧名"]`)).RowsWillBeClosed()
	for _, step := range []struct {
		name, sql string
		args      []driver.Value
	}{
		{"alias", "INSERT OR REPLACE INTO recall_aliases", []driver.Value{"project-x", "project", a}},
		{"", "INSERT OR REPLACE INTO recall_aliases", []driver.Value{"old project", "project", a}},
		{"", "INSERT OR REPLACE INTO recall_aliases", []driver.Value{"旧名", "project", a}},
		{"entity FTS", "INSERT INTO recall_entity_fts", []driver.Value{"project", "project-x", "project-x Old project 旧名"}},
	} {
		if stage != "" && step.name == stage {
			sol95FailExec(mock, step.sql, down, step.args...)
			return
		}
		sol30Exec(mock, step.sql, step.args...)
	}
	n := sol30Query(mock, "SELECT COUNT(*) FROM entity_relations")
	if stage == "relation count" {
		n.WillReturnError(down)
		return
	}
	n.WillReturnRows(sol30Rows("count").AddRow(2))
	const retain = "source_item=COALESCE(NULLIF(excluded.source_item,''),recall_edges.source_item),source_version=COALESCE(NULLIF(excluded.source_version,0),recall_edges.source_version)"
	sol30Exec(mock, retain, "forward", "forward", "forward")
	if stage == "reverse edge" {
		sol95FailExec(mock, retain, down, "reverse", "reverse", "reverse")
		return
	}
	sol30Exec(mock, retain, "reverse", "reverse", "reverse")

	buckets := sol30Query(mock, "SELECT DISTINCT (rowid-1)/? FROM memories ORDER BY 1", 16)
	if stage == "pyramid" {
		buckets.WillReturnError(down)
		return
	}
	buckets.WillReturnRows(sol30Rows("bucket")).RowsWillBeClosed()
	sol30Query(mock, sol95VectorSourceMemory).WillReturnRows(sol30Rows("id content")).RowsWillBeClosed()
	sol30Query(mock, sol95VectorSourceEntity).WillReturnRows(sol30Rows("id name canonical_name aliases_json")).RowsWillBeClosed()
	sol30Exec(mock, "DELETE FROM recall_vectors")
	if stage == "vector terms" {
		sol95FailExec(mock, "DELETE FROM recall_vector_terms", down)
		return
	}
	sol30Exec(mock, "DELETE FROM recall_vector_terms")
	const meta = "INTO recall_meta(key,value,updated_at) VALUES('rebuilt_at',?,?)"
	if stage == "rebuilt marker" {
		sol95FailExec(mock, meta, down, a, a)
		return
	}
	sol30Exec(mock, meta, a, a)
	mock.ExpectCommit()
}
