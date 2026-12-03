package main

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	platformlog "simo/internal/platform/log"
)

func TestIntegrationP8NativeStartupDistinguishesBlockedBackupStorageFromADamagedReceipt(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	t.Setenv("SIMO_AUTO_ROUTE", "0")
	const backups = "/api/system/backups"
	create := i95OpenSite(t, cfg)
	session := i95Decode[struct{ Session struct{ ID string } }](t, i95HTTP(t, create,
		"POST", "/api/sessions", map[string]any{"title": "关停后仍保存的会话", "draft": false}, http.StatusCreated))
	if session.Session.ID == "" {
		t.Fatal("expected an actual persistent session")
	}
	i95HTTP(t, create, "POST", "/api/chat", map[string]string{"sessionId": session.Session.ID, "text": "这条会话内容应在恢复后保留"}, http.StatusAccepted)
	i95AwaitWithin(t, "已完成的会话回复", 30*time.Second, func() bool {
		var count int
		return create.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM messages WHERE session_id=? AND role='agent' AND status='done'`,
			session.Session.ID).Scan(&count) == nil && count > 0
	})
	archive := i95Decode[struct{ Backup struct{ ID string } }](t, i95HTTP(t, create, "POST", backups, nil, http.StatusCreated))
	id := archive.Backup.ID
	i95HTTP(t, create, "POST", backups+"/"+id+"/restore", map[string]bool{"confirm": true}, http.StatusAccepted)
	stop := func(site i95LiveSite) {
		t.Helper()
		site.Server.Close()
		if err := site.app.Close(); err != nil {
			t.Fatal(err)
		}
	}
	stop(create)
	dir := filepath.Join(cfg.Home, "backups")
	saved := dir + "-saved"
	if err := os.Rename(dir, saved); err != nil {
		t.Fatal(err)
	}
	const ownerNote = "operator-owned file where the backup directory belongs"
	if err := os.WriteFile(dir, []byte(ownerNote), 0600); err != nil {
		t.Fatal(err)
	}
	blocked, err := buildApp(t.Context(), cfg, platformlog.Discard())
	if blocked != nil || err == nil || !strings.Contains(err.Error(), "备份目录必须是普通目录") {
		if blocked != nil {
			_ = blocked.Close()
		}
		t.Fatalf("startup did not report the obstructed backup path: %v", err)
	}
	if value, err := os.ReadFile(dir); err != nil || string(value) != ownerNote {
		t.Fatalf("unsafe startup changed the operator's file: %q (%v)", value, err)
	}
	if _, err := os.Stat(cfg.DBPath + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("startup refusal did not release the isolated data lease: %v", err)
	}
	if err := os.Rename(dir, dir+"-operator-note"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(saved, dir); err != nil {
		t.Fatal(err)
	}
	firstRestart := i95OpenSite(t, cfg)
	assertRestored := func(site i95LiveSite) {
		t.Helper()
		state := i95Decode[struct {
			Pending    any
			LastResult struct {
				ID      string
				Success bool
			}
		}](t, i95HTTP(t, site, "GET", backups, nil, http.StatusOK))
		if state.Pending != nil || state.LastResult.ID != id || !state.LastResult.Success {
			t.Fatalf("the originally confirmed recovery did not reconcile: %+v", state)
		}
		i95HTTP(t, site, "GET", "/api/sessions/"+session.Session.ID+"/overview", nil, http.StatusOK)
		var count int
		if err := site.db.QueryRow(t.Context(), "SELECT count(*) FROM events WHERE type=?", eventlog.TypeBackupApplied).Scan(&count); err != nil || count != 1 {
			t.Fatalf("maintenance receipt was lost or duplicated: %d (%v)", count, err)
		}
	}
	assertRestored(firstRestart)
	stop(firstRestart)

	receipt := filepath.Join(dir, "last-result.json")
	protectedReceipt := receipt + "-saved"
	if err := os.Rename(receipt, protectedReceipt); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(receipt, 0700); err != nil {
		t.Fatal(err)
	}
	var startup i95LogCapture
	degraded := i95OpenSiteWithLogger(t, cfg, slog.New(slog.NewTextHandler(&startup, nil)))
	if !strings.Contains(startup.snapshot(), "写入恢复审计失败") {
		t.Fatalf("degraded startup did not record the unreadable maintenance receipt: %s", startup.snapshot())
	}
	failed := i95HTTP(t, degraded, "GET", backups, nil, http.StatusInternalServerError)
	if !strings.Contains(string(failed), "读取恢复状态失败") {
		t.Fatalf("maintenance screen did not explain the unreadable receipt: %s", failed)
	}
	i95HTTP(t, degraded, "GET", "/api/sessions/"+session.Session.ID+"/overview", nil, http.StatusOK)
	stop(degraded)
	if err := os.Remove(receipt); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(protectedReceipt, receipt); err != nil {
		t.Fatal(err)
	}
	assertRestored(i95OpenSite(t, cfg))
}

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
