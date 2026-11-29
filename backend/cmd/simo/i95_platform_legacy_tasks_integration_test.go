package main

import (
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"simo/internal/core/store"
	coretask "simo/internal/core/task"
	"simo/internal/modules/tasks"
	platformlog "simo/internal/platform/log"
	"simo/internal/platform/sqlite"
)

func TestIntegrationRunningApplicationUpgradesLegacyStepsAndArtifactClassifications(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	old, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	module := tasks.New(store.New(old), nil, platformlog.Discard(), nil)
	if err := old.Migrate(t.Context(), "tasks", module.Migrations()[:5]); err != nil {
		t.Fatal(err)
	}
	if err := old.Write(t.Context(), func(tx *sql.Tx) error {
		for _, item := range []struct{ id, payload string }{
			{"legacy-paused", `[{"id":"organize","status":"done","title":"收集"},{"id":"audit","status":"running"},{"id":"legacy-state","status":"obsolete"}]`},
			{"legacy-no-steps", `{invalid-json}`},
		} {
			_, err := tx.Exec(`INSERT INTO tasks(id, session_id, title, kind, status, payload, steps, created_at, updated_at)
				VALUES (?, 'main', 'historical audit', 'mock', 'interrupted', '', ?, 24, 25)`, item.id, item.payload)
			if err != nil {
				return err
			}
		}
		_, err := tx.Exec(`INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at) VALUES
			('legacy-receipt','session:main','receipt.txt','receipt.txt','text/plain',7,42),
			('legacy-trace','legacy-paused','private.log','private.log','text/plain',6,43)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"receipt.txt": "RECEIPT", "private.log": "TRACE!"} {
		if err := os.WriteFile(filepath.Join(cfg.ArtifactsDir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	site := i95OpenSite(t, cfg)
	detail := func(id string) struct {
		Task  coretask.Task
		Steps []struct{ ID, Title, Status string }
	} {
		return i95Decode[struct {
			Task  coretask.Task
			Steps []struct{ ID, Title, Status string }
		}](t, i95HTTP(t, site, http.MethodGet, "/api/sessions/main/tasks/"+id, nil, 200))
	}
	loaded := detail("legacy-paused")
	if loaded.Task.ID != "legacy-paused" || loaded.Task.Status != "interrupted" || len(loaded.Steps) != 3 {
		t.Fatalf("legacy task did not retain identity and steps: %+v", loaded)
	}
	statuses := []string{loaded.Steps[0].Status, loaded.Steps[1].Status, loaded.Steps[2].Status}
	if !slices.Equal(statuses, []string{"done", "pending", "pending"}) || loaded.Steps[1].Title != "audit" || loaded.Steps[0].ID == loaded.Steps[1].ID {
		t.Fatalf("migrated step status and identity = %+v", loaded.Steps)
	}
	if got := detail("legacy-no-steps"); len(got.Steps) != 0 || got.Task.ID != "legacy-no-steps" {
		t.Fatalf("unparseable legacy payload changed task identity or generated steps: %+v", got)
	}
	delivered := string(i95HTTP(t, site, http.MethodGet, "/api/sessions/main/artifacts", nil, 200))
	if !strings.Contains(delivered, "legacy-receipt") || strings.Contains(delivered, "legacy-trace") {
		t.Fatalf("legacy public and internal roles mixed: %s", delivered)
	}
	if got := i95HTTP(t, site, http.MethodGet, "/api/artifacts/legacy-receipt/content?download=1", nil, 200); string(got) != "RECEIPT" {
		t.Fatalf("legacy download = %q", got)
	}
	i95HTTP(t, site, http.MethodGet, "/api/artifacts/legacy-trace/content", nil, 404)
}

func TestIntegrationLegacyStepBackfillRollbackLeavesDatabaseReadyForRepairedStartup(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	old, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	module := tasks.New(store.New(old), nil, platformlog.Discard(), nil)
	if err := old.Migrate(t.Context(), "tasks", module.Migrations()[:8]); err != nil {
		t.Fatal(err)
	}
	const oldSteps = `[{"id":"intake","title":"已整理","status":"done"},{"id":"approve","title":"待审核","status":"pending"}]`
	i95ExecSQL(t, old, `INSERT INTO tasks(id, session_id, title, kind, status, payload, steps, created_at, updated_at)
		VALUES ('legacy-approval','main','历史验收','mock','interrupted','',?,24,25)`, oldSteps)
	i95ExecSQL(t, old, `CREATE TABLE task_steps(
		id TEXT PRIMARY KEY, task_id TEXT NOT NULL, seq INTEGER NOT NULL, title TEXT NOT NULL, status TEXT NOT NULL,
		summary TEXT NOT NULL DEFAULT '', fail_reason TEXT NOT NULL DEFAULT '',
		started_at INTEGER NOT NULL DEFAULT 0, finished_at INTEGER NOT NULL DEFAULT 0)`)
	i95ExecSQL(t, old, `CREATE TRIGGER old_step_guard BEFORE INSERT ON task_steps WHEN NEW.seq=2
		BEGIN SELECT RAISE(ABORT, 'legacy step storage guard'); END`)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	app, err := buildApp(t.Context(), cfg, platformlog.Discard())
	if app != nil || err == nil || !strings.Contains(err.Error(), "legacy step storage guard") {
		if app != nil {
			_ = app.Close()
		}
		t.Fatalf("failed backfill became a valid runtime: %v", err)
	}
	inspect, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("failed upgrade held the SQLite lock: %v", err)
	}
	t.Cleanup(func() { _ = inspect.Close() })
	if version, err := inspect.CurrentVersion(t.Context(), "tasks"); err != nil || version != 8 {
		t.Fatalf("failed upgrade advanced task marker: %d / %v", version, err)
	}
	var steps, tables int
	if err := inspect.QueryRow(t.Context(), "SELECT count(*) FROM task_steps").Scan(&steps); err != nil || steps != 0 {
		t.Fatalf("valid prefix escaped backfill rollback: %d / %v", steps, err)
	}
	if err := inspect.QueryRow(t.Context(), `SELECT count(*) FROM sqlite_schema
		WHERE type='table' AND name IN ('task_traces','task_batches','task_deps')`).Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("failed upgrade published derived storage: %d / %v", tables, err)
	}
	var raw string
	if err := inspect.QueryRow(t.Context(), "SELECT steps FROM tasks WHERE id='legacy-approval'").Scan(&raw); err != nil || raw != oldSteps {
		t.Fatalf("failed backfill changed legacy source: %q / %v", raw, err)
	}
	i95ExecSQL(t, inspect, "DROP TRIGGER old_step_guard")
	if err := inspect.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := i95OpenSite(t, cfg)
	detail := i95Decode[struct {
		Task  coretask.Task
		Steps []struct{ ID, Title, Status string }
	}](t, i95HTTP(t, reopened, "GET", "/api/sessions/main/tasks/legacy-approval", nil, 200))
	if detail.Task.ID != "legacy-approval" || detail.Task.Status != coretask.StatusInterrupted || len(detail.Steps) != 2 ||
		detail.Steps[0].Title != "已整理" || detail.Steps[0].Status != "done" ||
		detail.Steps[1].Title != "待审核" || detail.Steps[1].Status != "pending" || detail.Steps[0].ID == detail.Steps[1].ID {
		t.Fatalf("repaired startup did not reconstruct the original task: %+v", detail)
	}
}

func TestIntegrationLegacyTaskWithoutAnIdentityBlocksMigrationUntilTheRecordIsRepaired(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	old, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	module := tasks.New(store.New(old), nil, platformlog.Discard(), nil)
	if err := old.Migrate(t.Context(), "tasks", module.Migrations()[:8]); err != nil {
		t.Fatal(err)
	}
	const legacySteps = `[{"id":"source","title":"原始验收","status":"done"}]`
	i95ExecSQL(t, old, `INSERT INTO tasks(id,session_id,title,kind,status,payload,steps,created_at,updated_at) VALUES
		('readable-old','main','已确定的旧任务','mock','interrupted','',?,20,21),
		(NULL,'main','标识丢失的旧任务','mock','interrupted','',?,22,23)`, legacySteps, legacySteps)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	application, err := buildApp(t.Context(), cfg, platformlog.Discard())
	if application != nil {
		_ = application.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "converting NULL to string") {
		t.Fatalf("migration accepted a historical task without a valid identity: %v", err)
	}
	repair, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repair.Close() })
	var sourceRows, normalizedTables int
	if err := repair.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM tasks WHERE steps=?),
		(SELECT count(*) FROM sqlite_schema WHERE name='task_steps')`, legacySteps).Scan(&sourceRows, &normalizedTables); err != nil || sourceRows != 2 || normalizedTables != 0 {
		t.Fatalf("failed migration altered its historical input or left a partial table: %d / %d / %v", sourceRows, normalizedTables, err)
	}
	if version, err := repair.CurrentVersion(t.Context(), "tasks"); err != nil || version != 8 {
		t.Fatalf("failed migration advanced the legacy schema: %d / %v", version, err)
	}
	i95ExecSQL(t, repair, `UPDATE tasks SET id='restored-old' WHERE id IS NULL`)
	if err := repair.Close(); err != nil {
		t.Fatal(err)
	}
	site := i95OpenSite(t, cfg)
	for _, id := range []string{"readable-old", "restored-old"} {
		detail := i95Decode[tasks.ConvDetail](t, i95HTTP(t, site, "GET", "/api/sessions/main/tasks/"+id, nil, 200))
		if detail.Task.ID != id || detail.Task.Status != coretask.StatusInterrupted || len(detail.Steps) != 1 ||
			detail.Steps[0].Status != "done" || detail.Steps[0].Title != "原始验收" {
			t.Fatalf("repaired old task lost its original step: %+v", detail)
		}
	}
}

func TestIntegrationHistoricalTaskSchemasRejectConflictsWithoutPartialUpgrade(t *testing.T) {
	for _, history := range []struct {
		name, priorColumn, addConflict, removeConflict string
		pendingVersion                                 int
	}{
		{"phase records", "phases", "ALTER TABLE tasks ADD COLUMN attempt INTEGER NOT NULL DEFAULT 1", "ALTER TABLE tasks DROP COLUMN attempt", 2},
		{"workflow extension", "workflow_id", "ALTER TABLE tasks ADD COLUMN report_message_id TEXT", "ALTER TABLE tasks DROP COLUMN report_message_id", 3},
		{"spec binding", "spec_id", "ALTER TABLE tasks ADD COLUMN executor_agent_id TEXT", "ALTER TABLE tasks DROP COLUMN executor_agent_id", 5},
		{"artifact delivery kind", "", "ALTER TABLE task_artifacts ADD COLUMN delivery_kind TEXT NOT NULL DEFAULT ''", "ALTER TABLE task_artifacts DROP COLUMN delivery_kind", 6},
		{"workspace metadata", "artifact:storage_scope", "ALTER TABLE task_artifacts ADD COLUMN workspace_rel_path TEXT", "ALTER TABLE task_artifacts DROP COLUMN workspace_rel_path", 7},
		{"conversation lifecycle", "mode", "ALTER TABLE tasks ADD COLUMN deadline_at INTEGER", "ALTER TABLE tasks DROP COLUMN deadline_at", 8},
		{"task plans", "complexity", "CREATE INDEX task_plans ON tasks(title)", "DROP INDEX task_plans", 11},
		{"follow-up history", "table:session_followups", "CREATE INDEX idx_followup_child ON tasks(title)", "DROP INDEX idx_followup_child", 12},
		{"follow-up input ordering", "table:session_followup_inputs", "CREATE TRIGGER followup_input_on_dispatch AFTER UPDATE OF status ON session_followups BEGIN SELECT 1; END", "DROP TRIGGER followup_input_on_dispatch", 14},
	} {
		t.Run(history.name, func(t *testing.T) {
			cfg := i95IsolatedConfig(t)
			old, err := sqlite.Open(cfg.DBPath)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = old.Close() })
			module := tasks.New(store.New(old), nil, platformlog.Discard(), nil)
			migrations := module.Migrations()
			if err := old.Migrate(t.Context(), "tasks", migrations[:history.pendingVersion-1]); err != nil {
				t.Fatal(err)
			}
			i95ExecSQL(t, old, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at)
				VALUES ('old-receipt','main','历史对账凭证','mock','interrupted','',41,42)`)
			if history.pendingVersion == 14 {
				i95ExecSQL(t, old, `INSERT INTO session_followups
					(id,source_session_id,event_key,source_message_id,source_task_id,issue_key,title,summary,child_session_id,task_id,status,created_at)
					VALUES ('prior-handoff','main','task/prior','', 'old-receipt','old-quarter','跨期核对','一份已归档凭证','old-child','old-receipt','active',43)`)
			}
			i95ExecSQL(t, old, history.addConflict)
			if err := old.Close(); err != nil {
				t.Fatal(err)
			}
			application, err := buildApp(t.Context(), cfg, platformlog.Discard())
			if application != nil || err == nil || !strings.Contains(err.Error(), "模块迁移失败") {
				if application != nil {
					_ = application.Close()
				}
				t.Fatalf("conflicting old layout exposed a running app: %v", err)
			}
			current, err := sqlite.Open(cfg.DBPath)
			if err != nil {
				t.Fatalf("rejected migration left the database locked: %v", err)
			}
			t.Cleanup(func() { _ = current.Close() })
			if got, err := current.CurrentVersion(t.Context(), "tasks"); err != nil || got != history.pendingVersion-1 {
				t.Fatalf("rejected upgrade advanced the task version: %d / %v", got, err)
			}
			if history.priorColumn != "" {
				var n int
				if table, ok := strings.CutPrefix(history.priorColumn, "table:"); ok {
					err = current.QueryRow(t.Context(), "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name=?", table).Scan(&n)
				} else if column, ok := strings.CutPrefix(history.priorColumn, "artifact:"); ok {
					err = current.QueryRow(t.Context(), "SELECT count(*) FROM pragma_table_info('task_artifacts') WHERE name=?", column).Scan(&n)
				} else {
					err = current.QueryRow(t.Context(), "SELECT count(*) FROM pragma_table_info('tasks') WHERE name=?", history.priorColumn).Scan(&n)
				}
				if err != nil || n != 0 {
					t.Fatalf("earlier DDL escaped the transaction: %s = %d / %v", history.priorColumn, n, err)
				}
			}
			var oldState string
			if err := current.QueryRow(t.Context(), "SELECT status FROM tasks WHERE id='old-receipt'").Scan(&oldState); err != nil || oldState != "interrupted" {
				t.Fatalf("rejected upgrade changed a prior user record: %q / %v", oldState, err)
			}
			i95ExecSQL(t, current, history.removeConflict)
			if err := current.Close(); err != nil {
				t.Fatal(err)
			}
			site := i95OpenSite(t, cfg)
			detail := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "GET", "/api/sessions/main/tasks/old-receipt", nil, 200))
			if detail.Task.ID != "old-receipt" || detail.Task.Title != "历史对账凭证" || detail.Task.Status != coretask.StatusInterrupted ||
				detail.Task.Attempt != 1 || detail.Task.CreatedAt != 41 {
				t.Fatalf("successful repair did not retain the original task: %+v", detail)
			}
			if got, err := site.db.CurrentVersion(t.Context(), "tasks"); err != nil || got != migrations[len(migrations)-1].Version {
				t.Fatalf("repaired runtime has wrong schema version: %d / %v", got, err)
			}
			if history.pendingVersion == 14 {
				var sequence int
				if err := site.db.QueryRow(t.Context(), `SELECT seq FROM session_followup_inputs WHERE followup_id='prior-handoff'`).Scan(&sequence); err != nil || sequence != 1 {
					t.Fatalf("repaired migration omitted the previously admitted follow-up evidence: %d / %v", sequence, err)
				}
			}
		})
	}
}
