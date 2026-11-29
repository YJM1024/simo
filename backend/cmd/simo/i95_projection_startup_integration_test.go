package main

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	platformlog "simo/internal/platform/log"
	"simo/internal/platform/sqlite"
)

func TestIntegrationI95ProjectionStartupPreservesDatabaseWhenConfiguredWorkspaceChanges(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	previous, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := previous.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("CREATE TABLE local_startup_receipts(value TEXT); INSERT INTO local_startup_receipts VALUES ('retained-before-workspace-repair')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := previous.Close(); err != nil {
		t.Fatal(err)
	}
	workspaceFile := filepath.Join(cfg.WorkspaceDir, "owner-document.txt")
	if err := os.WriteFile(workspaceFile, []byte("preserved account"), 0600); err != nil {
		t.Fatal(err)
	}
	backup := cfg.WorkspaceDir + "-backup"
	if err := os.Rename(cfg.WorkspaceDir, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.WorkspaceDir, []byte("file now occupies workspace"), 0600); err != nil {
		t.Fatal(err)
	}

	if off, err := buildApp(t.Context(), cfg, platformlog.Discard()); err == nil {
		_ = off.Close()
		t.Fatal("service became available without a usable configured workspace")
	}
	if contents, err := os.ReadFile(cfg.WorkspaceDir); err != nil || string(contents) != "file now occupies workspace" {
		t.Fatalf("failed startup altered the workspace occupant: %q (%v)", contents, err)
	}
	if _, err := os.Stat(cfg.DBPath + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed startup kept a database lock: %v", err)
	}
	// The repair keeps the user-owned occupant and restores the original tree.
	if err := os.Rename(cfg.WorkspaceDir, cfg.WorkspaceDir+".txt"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, cfg.WorkspaceDir); err != nil {
		t.Fatal(err)
	}
	active := i95OpenSite(t, cfg)
	health := i95Decode[struct{ Ready bool }](t, i95HTTP(t, active, "GET", "/api/health", nil, http.StatusOK))
	if !health.Ready {
		t.Fatal("repair did not start the configured modules")
	}
	var receipt string
	if err := active.db.QueryRow(t.Context(), "SELECT value FROM local_startup_receipts").Scan(&receipt); err != nil || receipt != "retained-before-workspace-repair" {
		t.Fatalf("repair switched databases or lost history: %q (%v)", receipt, err)
	}
	if contents, err := os.ReadFile(workspaceFile); err != nil || string(contents) != "preserved account" {
		t.Fatalf("repair changed previously saved files: %q (%v)", contents, err)
	}
}
