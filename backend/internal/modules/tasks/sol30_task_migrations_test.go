package tasks

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func sol30RunTaskMigration(t *testing.T, u *taskUnit, version int) error {
	t.Helper()
	for _, migration := range u.Migrations() {
		if migration.Version == version {
			return u.store.Write(u.ctx, func(tx *sql.Tx) error {
				return migration.Up(u.ctx, tx)
			})
		}
	}
	t.Fatalf("task migration %d is missing", version)
	return nil
}

func TestUnitTaskStepBackfillPreservesFinishedWorkAndRequeuesLegacyRunningSteps(t *testing.T) {
	for _, stage := range []string{"committed", "schema write", "legacy query", "legacy scan", "legacy cursor", "step insert"} {
		t.Run(stage, func(t *testing.T) {
			u := taskUnitFixture(t)
			fault := errors.New("backfill interrupted")
			u.mock.ExpectBegin()
			for i, stmt := range []string{
				"CREATE TABLE IF NOT EXISTS task_steps",
				"CREATE INDEX IF NOT EXISTS idx_task_steps_task ON task_steps",
				"CREATE UNIQUE INDEX IF NOT EXISTS uq_task_steps_seq ON task_steps\\(task_id, seq\\)",
				"CREATE TABLE IF NOT EXISTS task_traces",
				"CREATE INDEX IF NOT EXISTS idx_task_traces_task ON task_traces",
				"CREATE TABLE IF NOT EXISTS task_batches",
				"CREATE UNIQUE INDEX IF NOT EXISTS uq_task_batches_mutation ON task_batches\\(session_id, client_mutation_id\\) WHERE client_mutation_id <> ''",
				"CREATE TABLE IF NOT EXISTS task_deps .*PRIMARY KEY \\(task_id, dep_id\\)",
				"CREATE INDEX IF NOT EXISTS idx_task_deps_dep ON task_deps",
			} {
				change := u.mock.ExpectExec(stmt).WithoutArgs()
				if stage == "schema write" && i == 2 {
					change.WillReturnError(fault)
					break
				}
				change.WillReturnResult(sqlmock.NewResult(0, 0))
			}
			if stage != "schema write" {
				query := u.mock.ExpectQuery("SELECT id, steps FROM tasks").WithoutArgs()
				if stage == "legacy query" {
					query.WillReturnError(fault)
				} else {
					rows := unitRows("id steps",
						[]driver.Value{"empty", `[]`},
						[]driver.Value{"broken", `{"broken"`},
						[]driver.Value{"legacy", `[
							{"id":"old-done","title":"已核对","status":"done"},
							{"id":"old-running","status":"running"},
							{"id":"old-unknown","title":"后续","status":"old-state"},
							{"id":"old-skipped","title":"已跳过","status":"skipped"},
							{"id":"old-failed","title":"旧失败","status":"failed"}
						]`})
					switch stage {
					case "legacy scan":
						rows.AddRow(nil, `[]`)
					case "legacy cursor":
						rows.RowError(2, fault)
					}
					query.WillReturnRows(rows)
					if stage == "committed" || stage == "step insert" {
						for i, step := range []struct{ title, status string }{
							{"已核对", "done"}, {"old-running", "pending"}, {"后续", "pending"}, {"已跳过", "skipped"}, {"旧失败", "failed"},
						} {
							insert := u.mock.ExpectExec("INSERT OR IGNORE INTO task_steps").
								WithArgs(&generatedTaskID{prefix: "step-"}, "legacy", i+1, step.title, step.status)
							if stage == "step insert" && i == 1 {
								insert.WillReturnError(fault)
								break
							}
							insert.WillReturnResult(sqlmock.NewResult(0, 1))
						}
					}
				}
			}
			if stage == "committed" {
				u.mock.ExpectCommit()
			} else {
				u.mock.ExpectRollback()
			}

			err := sol30RunTaskMigration(t, u, 9)
			if stage == "committed" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || (stage != "legacy scan" && !errors.Is(err, fault)) {
				t.Fatalf("backfill failure = %v", err)
			}
			u.quiet(t)
		})
	}
}

func TestUnitArtifactClassificationMigrationLeavesExistingDeliveriesUnchanged(t *testing.T) {
	for _, stage := range []string{"commit", "column", "backfill"} {
		t.Run(stage, func(t *testing.T) {
			u := taskUnitFixture(t)
			fault := errors.New("migration interrupted")
			u.mock.ExpectBegin()
			add := u.mock.ExpectExec("ALTER TABLE task_artifacts ADD COLUMN delivery_kind TEXT NOT NULL DEFAULT ''").WithoutArgs()
			if stage == "column" {
				add.WillReturnError(fault)
			} else {
				add.WillReturnResult(sqlmock.NewResult(0, 0))
				classify := u.mock.ExpectExec(
					"UPDATE task_artifacts SET delivery_kind = CASE WHEN task_id LIKE 'session:%' THEN 'user_delivery' ELSE 'internal' END WHERE delivery_kind = ''").WithoutArgs()
				if stage == "backfill" {
					classify.WillReturnError(fault)
				} else {
					classify.WillReturnResult(sqlmock.NewResult(0, 2))
				}
			}
			if stage == "commit" {
				u.mock.ExpectCommit()
			} else {
				u.mock.ExpectRollback()
			}

			err := sol30RunTaskMigration(t, u, 6)
			if stage == "commit" && err != nil || stage != "commit" && !errors.Is(err, fault) {
				t.Fatalf("classification migration = %v", err)
			}
			u.quiet(t)
		})
	}
}

func TestUnitTaskPlanMigrationKeepsHistoricalTasksUnclassified(t *testing.T) {
	for _, faultAt := range []string{"", "historical default", "plan table", "plan index"} {
		t.Run(map[bool]string{false: faultAt, true: "success"}[faultAt == ""], func(t *testing.T) {
			u := taskUnitFixture(t)
			fault := errors.New("plan migration interrupted")
			u.mock.ExpectBegin()
			for _, change := range []struct{ name, stmt string }{
				{"historical default", "ALTER TABLE tasks ADD COLUMN complexity TEXT NOT NULL DEFAULT ''"},
				{"plan table", "CREATE TABLE IF NOT EXISTS task_plans .*session_id TEXT NOT NULL.*status TEXT NOT NULL.*task_ids_json TEXT NOT NULL"},
				{"plan index", "CREATE INDEX IF NOT EXISTS idx_task_plans_session_status ON task_plans\\(session_id, status\\)"},
			} {
				write := u.mock.ExpectExec(change.stmt).WithoutArgs()
				if change.name == faultAt {
					write.WillReturnError(fault)
					break
				}
				write.WillReturnResult(sqlmock.NewResult(0, 0))
			}
			if faultAt == "" {
				u.mock.ExpectCommit()
			} else {
				u.mock.ExpectRollback()
			}

			err := sol30RunTaskMigration(t, u, 11)
			if faultAt == "" && err != nil || faultAt != "" && !errors.Is(err, fault) {
				t.Fatalf("plan migration = %v", err)
			}
			u.quiet(t)
		})
	}
}
