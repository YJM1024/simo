package memory

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestUnitSol30RecallVectorRebuildIncludesAliasesAndExcludesEmptyVectors(t *testing.T) {
	tx, mock := sol30MockTx(t)
	a := sqlmock.AnyArg()
	sol30Query(mock, "FROM memories WHERE status IN ('active','disputed') AND content<>'' ORDER BY id").
		WillReturnRows(sol30Rows("id content").AddRow("remembered", " 蓝鹭 ").AddRow("one-rune", "甲")).RowsWillBeClosed()
	sol30Query(mock, "FROM entities WHERE status='active' AND entity_class='semantic' ORDER BY id").
		WillReturnRows(sol30Rows("id name canonical_name aliases_json").AddRow("alias-only", "", "", `["蓝鹭"]`)).RowsWillBeClosed()
	sol30Exec(mock, "DELETE FROM recall_vectors")
	sol30Exec(mock, "DELETE FROM recall_vector_terms")
	sol30Exec(mock, "INSERT OR REPLACE INTO recall_vector_terms", "2:蓝鹭", 2, a)
	sol30Exec(mock, "INSERT INTO recall_vectors", "memory", "remembered", `{"2:蓝鹭":1}`, 1.0, a)
	sol30Exec(mock, "INSERT INTO recall_vectors", "entity", "alias-only", `{"2:蓝鹭":1}`, 1.0, a)

	got, err := rebuildRecallVectorsTx(t.Context(), tx)
	if err != nil || got.Documents != 2 || got.Terms != 1 {
		t.Fatalf("vector rebuild returned %#v, %v", got, err)
	}
}

func TestUnitSol30RecallVectorRebuildReportsReadAndWriteFailure(t *testing.T) {
	for _, stage := range []string{"source cursor", "term replacement", "document insertion"} {
		t.Run(stage, func(t *testing.T) {
			tx, mock := sol30MockTx(t)
			a := sqlmock.AnyArg()
			broken := errors.New("vector rebuild unavailable")
			rows := sol30Rows("id content").AddRow("example", "蓝鹭")
			read := sol30Query(mock, "FROM memories WHERE status IN ('active','disputed') AND content<>'' ORDER BY id")
			if stage == "source cursor" {
				read.WillReturnRows(rows.RowError(0, broken)).RowsWillBeClosed()
			} else {
				read.WillReturnRows(rows).RowsWillBeClosed()
				sol30Query(mock, "FROM entities WHERE status='active' AND entity_class='semantic' ORDER BY id").
					WillReturnRows(sol30Rows("id name canonical_name aliases_json")).RowsWillBeClosed()
				sol30Exec(mock, "DELETE FROM recall_vectors")
				sol30Exec(mock, "DELETE FROM recall_vector_terms")
				writeTerm := mock.ExpectExec("INSERT OR REPLACE INTO recall_vector_terms").WithArgs("2:蓝鹭", 1, a)
				if stage == "term replacement" {
					writeTerm.WillReturnError(broken)
				} else {
					writeTerm.WillReturnResult(sqlmock.NewResult(0, 1))
					mock.ExpectExec("INSERT INTO recall_vectors").WithArgs("memory", "example", `{"2:蓝鹭":1}`, 1.0, a).WillReturnError(broken)
				}
			}

			got, err := rebuildRecallVectorsTx(t.Context(), tx)
			if !errors.Is(err, broken) || got != (vectorRecallStats{}) {
				t.Fatalf("partial vector rebuild returned %#v, %v", got, err)
			}
		})
	}
}

func TestUnitSol30PyramidKeepsSensitiveEvidenceScopedAndDisputedEvidenceCited(t *testing.T) {
	tx, mock := sol30MockTx(t)
	// Each summary can be written in any order, while its text and source links
	// must match the selected scope and source versions.
	mock.MatchExpectationsInOrder(false)
	const now int64 = 902
	sol30Query(mock, "WHERE m.rowid>=? AND m.rowid<? AND m.status IN('active','disputed')", 33, 49).
		WillReturnRows(sol30Rows("id version content type status sensitivity entity kind").
			AddRow("private", 3, "内部规则", "norm", "disputed", "sensitive", "conv", "conversation").
			AddRow("public", 4, "公开工作", "working", "active", "normal", "ent-global", "domain")).RowsWillBeClosed()
	sol30Exec(mock, "INSERT OR IGNORE INTO entities", now, now)
	sol30Query(mock, "FROM pyramid_nodes WHERE config_version>=? AND config_version<? AND status='active'", "sources:v1:2:", "sources:v1:2:\uffff").
		WillReturnRows(sol30Rows("id config_version").AddRow("obsolete", "sources:v1:2:obsolete")).RowsWillBeClosed()
	for _, summary := range []struct {
		entity, source, text string
		level, version       int
		nodes                map[string]string
	}{
		{"conv", "private", "（有争议）内部规则 [mem:private@3]", 1, 3, map[string]string{
			"what_happened": "pyr-summary-66a77afe5d3f78f9",
			"current_state": "pyr-summary-5f7af811eef5e3ba",
			"what_should":   "pyr-summary-01517c00b25568e8",
		}},
		{"ent-global", "public", "公开工作 [mem:public@4]", 4, 4, map[string]string{
			"what_happened": "pyr-summary-aa99e84e3fcd1d12",
			"current_state": "pyr-summary-b242d9f5ad3c2163",
		}},
	} {
		for view, id := range summary.nodes {
			sol30Exec(mock, "INSERT INTO pyramid_nodes", id, summary.entity, summary.level, view, summary.text, sqlmock.AnyArg(), now)
			sol30Exec(mock, "DELETE FROM pyramid_sources WHERE node_id=?", id)
			sol30Exec(mock, "INSERT INTO pyramid_sources", id, summary.source, summary.version)
		}
	}
	sol30Exec(mock, "UPDATE pyramid_nodes SET status='stale',invalid_at=? WHERE id=?", now, "obsolete")
	if err := refreshPyramidBucket(t.Context(), tx, 2, now); err != nil {
		t.Fatalf("refresh pyramid bucket: %v", err)
	}
}

func TestUnitSol30PyramidRebuildLeavesMatchingCitationGenerationUntouched(t *testing.T) {
	tx, mock := sol30MockTx(t)
	const now = int64(620)
	sol30Query(mock, "SELECT DISTINCT (rowid-1)/? FROM memories ORDER BY 1", 16).
		WillReturnRows(sol30Rows("bucket").AddRow(0)).RowsWillBeClosed()
	sol30Query(mock, "WHERE m.rowid>=? AND m.rowid<? AND m.status IN('active','disputed')", 1, 17).
		WillReturnRows(sol30Rows("id version content type status sensitivity entity kind").
			AddRow("reliable", 2, "已验收", "working", "active", "normal", "ent-global", "domain")).RowsWillBeClosed()
	sol30Exec(mock, "INSERT OR IGNORE INTO entities", now, now)
	const generation = "sources:v1:0:6128458b682cce05a96863fb6e3ddefd"
	sol30Query(mock, "FROM pyramid_nodes WHERE config_version>=? AND config_version<? AND status='active'", "sources:v1:0:", "sources:v1:0:\uffff").
		WillReturnRows(sol30Rows("id config_version").
			AddRow("pyr-summary-41fa38374a789b10", generation).
			AddRow("pyr-summary-596b34465e03817b", generation).
			AddRow("retired-summary", "sources:v1:0:old")).RowsWillBeClosed()
	sol30Exec(mock, "UPDATE pyramid_nodes SET status='stale',invalid_at=? WHERE id=?", now, "retired-summary")

	if err := rebuildMemoryPyramid(t.Context(), tx, now); err != nil {
		t.Fatalf("rebuild pyramid: %v", err)
	}
}
