package memory

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	corememory "simo/internal/core/memory"
)

func TestUnitSol95PyramidRebuildKeepsExistingGenerationOnPartialFailure(t *testing.T) {
	for _, stage := range []string{"bucket scan", "bucket cursor", "source query", "source scan", "source cursor",
		"global entity", "previous query", "previous scan", "previous cursor", "summary", "old citations", "new citation", "retire summary"} {
		t.Run(stage, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			down := errors.New("pyramid failure at " + stage)
			mock.ExpectBegin()
			sol95ExpectPyramidFailure(mock, stage, down)
			mock.ExpectRollback()

			err := m.store.Write(t.Context(), func(tx *sql.Tx) error {
				return rebuildMemoryPyramid(t.Context(), tx, 700)
			})
			if err == nil || (stage != "bucket scan" && stage != "source scan" && stage != "previous scan" && !errors.Is(err, down)) {
				t.Fatalf("pyramid rebuild failure at %s, err %v", stage, err)
			}
		})
	}
}

func sol95ExpectPyramidFailure(mock sqlmock.Sqlmock, stage string, down error) {
	const now = 700
	lookup := sol30Query(mock, "SELECT DISTINCT (rowid-1)/? FROM memories ORDER BY 1", 16)
	buckets := sol30Rows("bucket").AddRow(0)
	switch stage {
	case "bucket scan":
		lookup.WillReturnRows(buckets.AddRow(nil)).RowsWillBeClosed()
		return
	case "bucket cursor":
		lookup.WillReturnRows(buckets.AddRow(1).RowError(1, down)).RowsWillBeClosed()
		return
	}
	lookup.WillReturnRows(buckets).RowsWillBeClosed()
	read := sol30Query(mock, "WHERE m.rowid>=? AND m.rowid<? AND m.status IN('active','disputed')", 1, 17)
	rows := sol30Rows("id version content type status sensitivity entity kind")
	switch stage {
	case "source query":
		read.WillReturnError(down)
		return
	case "source scan":
		read.WillReturnRows(rows.AddRow("m", nil, "保存记录", "working", "active", "normal", "ent-global", "domain")).RowsWillBeClosed()
		return
	case "source cursor":
		read.WillReturnRows(rows.AddRow("m", 4, "保存记录", "working", "active", "normal", "ent-global", "domain").RowError(0, down)).RowsWillBeClosed()
		return
	case "retire summary":
		read.WillReturnRows(rows).RowsWillBeClosed()
	default:
		read.WillReturnRows(rows.AddRow("m", 4, "保存记录", "working", "active", "normal", "ent-global", "domain")).RowsWillBeClosed()
		if stage == "global entity" {
			sol95FailExec(mock, "INSERT OR IGNORE INTO entities", down, now, now)
			return
		}
		sol30Exec(mock, "INSERT OR IGNORE INTO entities", now, now)
	}
	existing := sol30Query(mock, "FROM pyramid_nodes WHERE config_version>=? AND config_version<? AND status='active'", "sources:v1:0:", "sources:v1:0:\uffff")
	r := sol30Rows("id config_version").AddRow("outdated", "sources:v1:0:old")
	switch stage {
	case "previous query":
		existing.WillReturnError(down)
		return
	case "previous scan":
		existing.WillReturnRows(r.AddRow("broken", nil)).RowsWillBeClosed()
		return
	case "previous cursor":
		existing.WillReturnRows(r.AddRow("another", "sources:v1:0:another").RowError(1, down)).RowsWillBeClosed()
		return
	}
	existing.WillReturnRows(r).RowsWillBeClosed()
	if stage == "retire summary" {
		sol95FailExec(mock, "UPDATE pyramid_nodes SET status='stale',invalid_at=? WHERE id=?", down, now, "outdated")
		return
	}
	id := &sol30ID{prefix: "pyr-summary"}
	steps := []struct {
		name, query string
		args        []driver.Value
	}{
		{"summary", "INSERT INTO pyramid_nodes", []driver.Value{id, "ent-global", 4, sqlmock.AnyArg(), "保存记录 [mem:m@4]", &sol95Key{prefix: "sources:v1:0:"}, now}},
		{"old citations", "DELETE FROM pyramid_sources WHERE node_id=?", []driver.Value{id}},
		{"new citation", "INSERT INTO pyramid_sources", []driver.Value{id, "m", 4}},
	}
	for _, step := range steps {
		if stage == step.name {
			sol95FailExec(mock, step.query, down, step.args...)
			return
		}
		sol30Exec(mock, step.query, step.args...)
	}
}

func TestUnitSol95RetractionRollsBackIfDerivedStateCannotBeCleared(t *testing.T) {
	for _, phase := range []string{"v3 status", "active fact", "search index", "summary status", "summary locate"} {
		t.Run(phase, func(t *testing.T) {
			m, mock, _ := sol95Module(t)
			const scope, content = "domain:archive", "展板是红色"
			a := sqlmock.AnyArg()
			down := errors.New("derived retraction failed")
			mock.ExpectBegin()
			sol30Query(mock, "AND i.id=?", scope, "agent:simo", "simo", "normal", "old").WillReturnRows(sol30Rows(sol30ItemCols).
				AddRow(sol30LegacyItem("old", "fact", scope, "color", content, "active", 5)...))
			sol30ExpectLegacyHistory(mock, "fact", scope, content)
			sol30Exec(mock, "UPDATE memory_items SET", "fact", scope, "color", content, "user", "inferred", .7,
				"retracted", 3, 5, 0, `["raw-1"]`, `[]`, 100, a, "old")
			sol30ExpectLegacyIndex(mock, "old", content)
			for _, step := range []struct {
				name, query string
				args        []driver.Value
			}{
				{"v3 status", "UPDATE memories SET status=?,version=?,updated_at=?,conflict_with_json=? WHERE id=?", []driver.Value{"retracted", 3, a, `[]`, "old"}},
				{"active fact", "UPDATE entity_facts SET active_memory_id='',updated_at=? WHERE active_memory_id=?", []driver.Value{a, "old"}},
				{"search index", "DELETE FROM memory_fts_v3 WHERE memory_id=?", []driver.Value{"old"}},
				{"summary status", "UPDATE pyramid_nodes SET status='stale',invalid_at=? WHERE level=0", []driver.Value{a, "old"}},
			} {
				if phase == step.name {
					sol95FailExec(mock, step.query, down, step.args...)
					break
				}
				sol30Exec(mock, step.query, step.args...)
			}
			if phase == "summary locate" {
				sol30Query(mock, "SELECT (rowid-1)/? FROM memories WHERE id=?", 16, "old").WillReturnError(down)
			}
			mock.ExpectRollback()

			got, err := m.Submit(t.Context(), corememory.Candidate{Mode: "retract", Scope: scope, TargetID: "old"})
			if !errors.Is(err, down) || got.Item.ID != "" || got.Outcome != "" {
				t.Fatalf("partially retracted evidence %#v, %v", got, err)
			}
		})
	}
}
