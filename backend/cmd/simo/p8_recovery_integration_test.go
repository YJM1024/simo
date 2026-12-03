package main

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	platformlog "simo/internal/platform/log"
)

func TestIntegrationP8StartupRollsBackArchiveWhenCandidateMigrationsFail(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	t.Setenv("SIMO_AUTO_ROUTE", "0")
	site := i95OpenSite(t, cfg)
	createSession := func(title string) string {
		t.Helper()
		response := i95Decode[struct{ Session struct{ ID string } }](t,
			i95HTTP(t, site, "POST", "/api/sessions", map[string]any{"title": title, "parentId": "main", "draft": false}, http.StatusCreated))
		if response.Session.ID == "" {
			t.Fatal("new conversation did not have an identity")
		}
		i95HTTP(t, site, "POST", "/api/chat", map[string]string{"sessionId": response.Session.ID, "text": title}, http.StatusAccepted)
		i95AwaitWithin(t, "已完成的会话回复", 30*time.Second, func() bool {
			var count int
			return site.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM messages WHERE session_id=? AND role='agent' AND status='done'`,
				response.Session.ID).Scan(&count) == nil && count > 0
		})
		return response.Session.ID
	}
	historical := createSession("归档中保留的会话")
	editDatabase := func(statement string) {
		t.Helper()
		if err := site.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), statement)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	editDatabase(`ALTER TABLE events RENAME TO archived_events;
		DELETE FROM schema_migrations WHERE module='core/eventlog';
		CREATE TRIGGER restored_archive_migration_fault BEFORE INSERT ON schema_migrations
		WHEN NEW.module='core/eventlog' BEGIN SELECT RAISE(ABORT,'archived migration refused'); END;`)
	workspaceName := filepath.Join(cfg.WorkspaceDir, "release-notes.txt")
	saveWorkspace := func(content string) {
		t.Helper()
		if err := os.WriteFile(workspaceName, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	saveWorkspace("archived workspace")
	const base = "/api/system/backups"
	archived := i95Decode[struct{ Backup struct{ ID string } }](t, i95HTTP(t, site, "POST", base, nil, http.StatusCreated)).Backup.ID
	if archived == "" {
		t.Fatal("no backup archive was published")
	}
	editDatabase(`DROP TRIGGER restored_archive_migration_fault;
		ALTER TABLE archived_events RENAME TO events;
		INSERT INTO schema_migrations(module, version) VALUES('core/eventlog', 1);`)
	live := createSession("备份后创建的会话")
	saveWorkspace("current workspace")
	i95HTTP(t, site, "POST", base+"/"+archived+"/restore", map[string]bool{"confirm": true}, http.StatusAccepted)
	stop := func(current i95LiveSite) {
		t.Helper()
		current.Server.Close()
		if err := current.app.Close(); err != nil {
			t.Fatal(err)
		}
	}
	stop(site)
	if candidate, err := buildApp(t.Context(), cfg, platformlog.Discard()); err == nil {
		_ = candidate.Close()
		t.Fatal("candidate migration was expected to fail before serving")
	} else if !strings.Contains(err.Error(), "archived migration refused") {
		t.Fatalf("startup did not reach the candidate migration: %v", err)
	}
	if _, err := os.Stat(cfg.DBPath + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restoration failure did not release its database lease: %v", err)
	}
	if raw, err := os.ReadFile(workspaceName); err != nil || string(raw) != "current workspace" {
		t.Fatalf("startup failure changed the working tree: %q (%v)", raw, err)
	}
	check := func(current i95LiveSite) {
		t.Helper()
		for _, id := range []string{historical, live} {
			i95HTTP(t, current, "GET", "/api/sessions/"+id+"/overview", nil, http.StatusOK)
		}
		state := i95Decode[struct {
			Pending    any
			LastResult struct {
				ID      string
				Success bool
				Error   string
			}
		}](t, i95HTTP(t, current, "GET", base, nil, http.StatusOK))
		if state.Pending != nil || state.LastResult.ID != archived || state.LastResult.Success ||
			!strings.Contains(state.LastResult.Error, "已保留原数据") {
			t.Fatalf("backup history did not report candidate rollback: %+v", state)
		}
		var count int
		if err := current.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM events WHERE type=?
			AND json_extract(payload,'$.action')='backup.restore' AND json_extract(payload,'$.decision')='failed'`,
			eventlog.TypeBackupApplied).Scan(&count); err != nil || count != 1 {
			t.Fatalf("expected one durable failed recovery audit: %d (%v)", count, err)
		}
	}
	restarted := i95OpenSite(t, cfg)
	check(restarted)
	stop(restarted)
	check(i95OpenSite(t, cfg))
}
