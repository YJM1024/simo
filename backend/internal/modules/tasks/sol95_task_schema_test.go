package tasks

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestUnitTaskSchemaMigrationsKeepHistoricalDefaultsAndPropagateAtomicWriteFailure(t *testing.T) {
	for _, migration := range []struct {
		version    int
		name       string
		statements []string
	}{
		{1, "task ownership", []string{
			"CREATE TABLE IF NOT EXISTS tasks .*id TEXT PRIMARY KEY.*session_id TEXT NOT NULL.*status TEXT NOT NULL",
			"CREATE INDEX IF NOT EXISTS idx_tasks_session ON tasks\\(session_id, created_at\\)",
		}},
		{2, "attempt and artifacts", []string{
			"ALTER TABLE tasks ADD COLUMN phases TEXT NOT NULL DEFAULT '\\[\\]'",
			"ALTER TABLE tasks ADD COLUMN steps TEXT NOT NULL DEFAULT '\\[\\]'",
			"ALTER TABLE tasks ADD COLUMN progress INTEGER NOT NULL DEFAULT 0",
			"ALTER TABLE tasks ADD COLUMN summary TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE tasks ADD COLUMN outcome TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE tasks ADD COLUMN attempt INTEGER NOT NULL DEFAULT 1",
			"CREATE TABLE IF NOT EXISTS task_artifacts .*id TEXT PRIMARY KEY.*task_id TEXT NOT NULL.*rel_path TEXT NOT NULL",
			"CREATE INDEX IF NOT EXISTS idx_task_artifacts_task ON task_artifacts\\(task_id, created_at\\)",
		}},
		{3, "workflow membership and events", []string{
			"CREATE TABLE IF NOT EXISTS workflows .*id TEXT PRIMARY KEY.*session_id TEXT NOT NULL.*status TEXT NOT NULL",
			"CREATE INDEX IF NOT EXISTS idx_workflows_session ON workflows\\(session_id, created_at\\)",
			"CREATE TABLE IF NOT EXISTS workflow_events .*id INTEGER PRIMARY KEY AUTOINCREMENT.*workflow_id TEXT NOT NULL",
			"CREATE INDEX IF NOT EXISTS idx_workflow_events_workflow ON workflow_events\\(workflow_id, created_at\\)",
			"ALTER TABLE tasks ADD COLUMN workflow_id TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE tasks ADD COLUMN depends_on_json TEXT NOT NULL DEFAULT '\\[\\]'",
			"ALTER TABLE tasks ADD COLUMN order_index INTEGER NOT NULL DEFAULT 0",
			"ALTER TABLE tasks ADD COLUMN report_message_id TEXT NOT NULL DEFAULT ''",
		}},
		{4, "historical budget", []string{"ALTER TABLE tasks ADD COLUMN budget_json TEXT NOT NULL DEFAULT '\\{\\}'"}},
		{5, "spec inheritance and ownership", []string{
			"ALTER TABLE tasks ADD COLUMN spec_id TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE tasks ADD COLUMN acceptance_keys TEXT NOT NULL DEFAULT '\\[\\]'",
			"ALTER TABLE tasks ADD COLUMN executor_agent_id TEXT NOT NULL DEFAULT ''",
		}},
		{7, "legacy storage projection", []string{
			"ALTER TABLE task_artifacts ADD COLUMN storage_scope TEXT NOT NULL DEFAULT 'legacy_artifacts'",
			"ALTER TABLE task_artifacts ADD COLUMN workspace_rel_path TEXT NOT NULL DEFAULT ''",
		}},
		{8, "conversation task defaults", []string{
			"ALTER TABLE tasks ADD COLUMN mode TEXT NOT NULL DEFAULT 'plan'",
			"ALTER TABLE tasks ADD COLUMN batch_id TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE tasks ADD COLUMN goal TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE tasks ADD COLUMN inputs_json TEXT NOT NULL DEFAULT '\\[\\]'",
			"ALTER TABLE tasks ADD COLUMN constraints_json TEXT NOT NULL DEFAULT '\\[\\]'",
			"ALTER TABLE tasks ADD COLUMN context_json TEXT NOT NULL DEFAULT '\\{\\}'",
			"ALTER TABLE tasks ADD COLUMN waiting_reason TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE tasks ADD COLUMN waiting_since INTEGER NOT NULL DEFAULT 0",
			"ALTER TABLE tasks ADD COLUMN started_at INTEGER NOT NULL DEFAULT 0",
			"ALTER TABLE tasks ADD COLUMN finished_at INTEGER NOT NULL DEFAULT 0",
			"ALTER TABLE tasks ADD COLUMN fail_reason TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE tasks ADD COLUMN deadline_at INTEGER NOT NULL DEFAULT 0",
			"ALTER TABLE tasks ADD COLUMN deadline_reminded_at INTEGER NOT NULL DEFAULT 0",
			"ALTER TABLE tasks ADD COLUMN trigger_count INTEGER NOT NULL DEFAULT 0",
			"CREATE INDEX IF NOT EXISTS idx_tasks_session_updated ON tasks\\(session_id, updated_at\\)",
			"CREATE INDEX IF NOT EXISTS idx_tasks_batch ON tasks\\(batch_id\\)",
		}},
		{10, "unclaimed completion notice", []string{"ALTER TABLE tasks ADD COLUMN end_message_id TEXT NOT NULL DEFAULT ''"}},
		{13, "per-attempt follow-up receipt", []string{
			"CREATE TABLE task_followup_receipts.*closed INTEGER NOT NULL CHECK\\(closed IN \\(0,1\\)\\).*PRIMARY KEY\\(task_id, attempt\\)",
		}},
	} {
		t.Run(migration.name, func(t *testing.T) {
			for _, stage := range []string{"commit", "abort before the last change"} {
				t.Run(stage, func(t *testing.T) {
					u := taskUnitFixture(t)
					errWrite := errors.New("schema write interrupted")
					u.mock.ExpectBegin()
					for i, stmt := range migration.statements {
						write := u.mock.ExpectExec(stmt).WithoutArgs()
						if stage != "commit" && i == len(migration.statements)-1 {
							write.WillReturnError(errWrite)
							u.mock.ExpectRollback()
						} else {
							write.WillReturnResult(sqlmock.NewResult(0, 0))
						}
					}
					if stage == "commit" {
						u.mock.ExpectCommit()
					}
					err := sol30RunTaskMigration(t, u, migration.version)
					if stage == "commit" && err != nil || stage != "commit" && !errors.Is(err, errWrite) {
						t.Fatalf("migration v%d %s = %v", migration.version, stage, err)
					}
					u.quiet(t)
				})
			}
		})
	}
}
