package main

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/platform/sqlite"
)

func TestIntegrationI95ProjectionCoreEventMigrationRollsBackDDLAndReopensPriorConversation(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	t.Setenv("SIMO_AUTO_ROUTE", "0")
	prior := i95OpenSite(t, cfg)
	created := i95Decode[struct{ Session struct{ ID string } }](t, i95HTTP(t, prior, "POST", "/api/sessions", map[string]any{
		"title": "已签核的原始记录", "parentId": "main", "draft": false,
	}, http.StatusCreated)).Session.ID
	if created == "" {
		t.Fatal("the live service gave no session identity")
	}
	post := func(site i95LiveSite, note string) string {
		t.Helper()
		sent := i95Decode[struct{ MessageID string }](t, i95HTTP(t, site, "POST", "/api/chat", map[string]string{
			"sessionId": created, "text": note,
		}, http.StatusAccepted))
		if sent.MessageID == "" {
			t.Fatal("the accepted conversation message had no identity")
		}
		return sent.MessageID
	}
	const original = "归档前已核对的用户原件。"
	saved := post(prior, original)
	prior.Server.Close()
	if err := prior.app.Close(); err != nil {
		t.Fatal(err)
	}
	examine := func(visit func(*sqlite.DB)) {
		t.Helper()
		db, err := sqlite.Open(cfg.DBPath)
		if err != nil {
			t.Fatalf("service retained its private database lock: %v", err)
		}
		defer func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		}()
		visit(db)
	}
	edit := func(db *sqlite.DB, statement string) {
		t.Helper()
		if err := db.Write(t.Context(), func(tx *sql.Tx) error { _, err := tx.Exec(statement); return err }); err != nil {
			t.Fatal(err)
		}
	}
	var originalEvent int64
	examine(func(db *sqlite.DB) {
		if err := db.QueryRow(t.Context(), `SELECT id FROM events WHERE type=? AND json_extract(payload,'$.id')=?`, eventlog.TypeMessageCreated, saved).Scan(&originalEvent); err != nil {
			t.Fatal(err)
		}
		// A restored archive kept its former journal and conversation records,
		// while this installation has yet to record its core schema migration.
		edit(db, `ALTER TABLE events RENAME TO retained_events;
			DELETE FROM schema_migrations WHERE module='core/eventlog';
			CREATE TRIGGER block_core_version BEFORE INSERT ON schema_migrations WHEN NEW.module='core/eventlog'
			BEGIN SELECT RAISE(ABORT,'core journal version unavailable'); END`)
	})
	var message strings.Builder
	runtime := serveRuntime{
		build: buildApp,
		listen: func(*http.Server) error {
			t.Error("core migration failure started serving an incomplete database")
			return errors.New("unexpected listener")
		},
		shutdown:            (*http.Server).Shutdown,
		subscribeInterrupts: func() (<-chan os.Signal, func()) { return nil, func() {} },
	}
	if code := serveWithRuntime([]string{"-model", "mock"}, slog.New(slog.NewTextHandler(&message, nil)), runtime); code != 1 ||
		!strings.Contains(message.String(), "核心迁移失败") || !strings.Contains(message.String(), "core journal version unavailable") {
		t.Fatalf("core write failure was hidden at startup: exit=%d log=%s", code, message.String())
	}
	if _, err := os.Stat(cfg.DBPath + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed startup did not release its database lock: %v", err)
	}
	examine(func(db *sqlite.DB) {
		var tables, versions, retained int
		if err := db.QueryRow(t.Context(), `SELECT
			(SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='events'),
			(SELECT COUNT(*) FROM schema_migrations WHERE module='core/eventlog'),
			(SELECT COUNT(*) FROM retained_events WHERE id=? AND json_extract(payload,'$.id')=?)`, originalEvent, saved).Scan(&tables, &versions, &retained); err != nil || tables != 0 || versions != 0 || retained != 1 {
			t.Fatalf("failed migration changed its DDL, version or previous journal: %d %d %d (%v)", tables, versions, retained, err)
		}
		edit(db, `DROP TRIGGER block_core_version; ALTER TABLE retained_events RENAME TO events;`)
	})
	current := i95OpenSite(t, cfg)
	if health := i95Decode[struct{ Ready bool }](t, i95HTTP(t, current, "GET", "/api/health", nil, http.StatusOK)); !health.Ready {
		t.Fatal("repair did not restore service readiness")
	}
	newID := post(current, "修复后追加的复核记录。")
	body := i95HTTP(t, current, "GET", "/api/messages?sessionId="+created, nil, http.StatusOK)
	if newID == saved || !strings.Contains(string(body), original) || !strings.Contains(string(body), saved) || !strings.Contains(string(body), newID) {
		t.Fatalf("repaired service lost past context or current writes: %s", body)
	}
	var latest int64
	if err := current.db.QueryRow(t.Context(), `SELECT id FROM events WHERE type=? AND json_extract(payload,'$.id')=?`, eventlog.TypeMessageCreated, newID).Scan(&latest); err != nil || latest <= originalEvent {
		t.Fatalf("repaired core journal did not preserve event order: old=%d new=%d (%v)", originalEvent, latest, err)
	}
}
