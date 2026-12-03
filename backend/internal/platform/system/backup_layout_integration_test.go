package system

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/core/store"
	"simo/internal/platform/sqlite"
)

func TestIntegrationSystemBackupRejectsOverlappingDataRootsAndKeepsConfigurationPrivate(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, fixture, "original data")
	const base = "/api/system/backups"
	backup := decodeSystem[systemBackupResponse](t, fixture.call(t, "POST", base, nil, 201)).Backup

	home := t.TempDir()
	secret := filepath.Join(home, "config.local.json")
	const credentials = `{"apiKey":"private-test-setting"}`
	if err := os.WriteFile(secret, []byte(credentials), 0o600); err != nil {
		t.Fatal(err)
	}
	events := eventlog.New(store.New(fixture.db))
	for _, row := range []struct {
		name, workspace, artifacts, reason string
	}{
		{"configuration directory", home, filepath.Join(home, "artifacts"), "不能包含配置目录"},
		{"backup subtree", filepath.Join(home, "backups", "incoming"), filepath.Join(home, "artifacts"), "备份目录重叠"},
		{"nested data roots", filepath.Join(home, "workspace"), filepath.Join(home, "workspace", "reports"), "必须彼此独立"},
		{"equal data roots", filepath.Join(home, "workspace"), filepath.Join(home, "workspace"), "必须彼此独立"},
	} {
		t.Run(row.name, func(t *testing.T) {
			cfg := fixture.cfg
			cfg.Home, cfg.WorkspaceDir, cfg.ArtifactsDir = home, row.workspace, row.artifacts
			guarded := systemFixture{cfg: cfg, db: fixture.db, service: New(cfg, fixture.db, events), mux: http.NewServeMux()}
			guarded.service.Register(guarded.mux)
			response := guarded.call(t, "POST", base, nil, 500)
			if !strings.Contains(response.Body.String(), row.reason) {
				t.Fatalf("unsafe backup was rejected for the wrong reason: %s", response.Body)
			}
			archive, err := os.ReadFile(filepath.Join(backupDir(fixture.cfg), backup.ID+".zip"))
			if err != nil {
				t.Fatal(err)
			}
			imported := decodeSystem[systemBackupResponse](t, guarded.call(t, "POST", base+"/import", archive, 201)).Backup
			response = guarded.call(t, "POST", base+"/"+imported.ID+"/restore", []byte(`{"confirm":true}`), 409)
			if !strings.Contains(response.Body.String(), row.reason) {
				t.Fatalf("unsafe recovery was rejected for the wrong reason: %s", response.Body)
			}
			if err := os.Remove(filepath.Join(backupDir(cfg), imported.ID+".zip")); err != nil {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(backupDir(cfg))
			if err != nil || len(entries) != 0 {
				t.Fatalf("rejected operations left a recovery state or private staging area: %v %v", entries, err)
			}
		})
	}
	if raw, err := os.ReadFile(secret); err != nil || string(raw) != credentials {
		t.Fatalf("backup operations modified local configuration: %v", err)
	}
	assertSystemData(t, fixture, "original data")
}

func TestIntegrationSystemRecoveryCancelsPendingBackupWhenItsWorkspaceWasReconfigured(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, fixture, "archive contents")
	const base = "/api/system/backups"
	backup := decodeSystem[systemBackupResponse](t, fixture.call(t, "POST", base, nil, 201)).Backup
	writeSystemData(t, fixture, "newer live contents")
	route := base + "/" + backup.ID + "/restore"
	confirmation := []byte(`{"confirm":true}`)
	staged := fixture.call(t, "POST", route, confirmation, 202).Body.String()
	if strings.Contains(staged, "roots") || strings.Contains(staged, "database") {
		t.Fatalf("recovery response exposed private storage paths: %s", staged)
	}
	cfg := fixture.cfg
	cfg.WorkspaceDir = filepath.Join(t.TempDir(), "different-workspace")
	if err := os.MkdirAll(cfg.WorkspaceDir, 0o700); err != nil {
		t.Fatal(err)
	}
	independentPath := filepath.Join(cfg.WorkspaceDir, "own.txt")
	if err := os.WriteFile(independentPath, []byte("independent data"), 0o600); err != nil {
		t.Fatal(err)
	}
	events := eventlog.New(store.New(fixture.db))
	reconfigured := systemFixture{cfg: cfg, db: fixture.db, service: New(cfg, fixture.db, events), mux: http.NewServeMux()}
	reconfigured.service.Register(reconfigured.mux)
	if response := reconfigured.call(t, "POST", route, confirmation, 409); !strings.Contains(response.Body.String(), "backup_layout_incompatible") {
		t.Fatalf("restaging silently rebound the pending archive: %s", response.Body)
	}
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	recovery := NewRecovery(cfg)
	db, err := sqlite.OpenWithMaintenance(cfg.DBPath, func(locked string) error {
		return recovery.Prepare(t.Context(), locked)
	}, recovery.RollbackUncommitted)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := recovery.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := recovery.Record(t.Context(), eventlog.New(store.New(db))); err != nil {
		t.Fatal(err)
	}
	fixture.db = db
	assertSystemData(t, fixture, "newer live contents")
	if raw, err := os.ReadFile(independentPath); err != nil || string(raw) != "independent data" {
		t.Fatalf("recovery changed a different workspace: %q (%v)", raw, err)
	}
	if _, err := os.Stat(filepath.Join(cfg.WorkspaceDir, "value.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive was copied into the reconfigured workspace: %v", err)
	}
	result := decodeSystem[systemBackupResponse](t, reconfigured.call(t, "GET", base, nil, 200))
	if result.Pending != nil || result.LastResult == nil || result.LastResult.Success || !strings.Contains(result.LastResult.Error, "自确认恢复以来已变化") {
		t.Fatalf("canceled recovery was not recorded: %+v", result)
	}
}
