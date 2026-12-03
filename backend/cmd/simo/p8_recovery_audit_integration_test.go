package main

import (
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	platformlog "simo/internal/platform/log"
)

func TestIntegrationP8RestoredServiceReplaysARecoveryAuditAfterStorageRepair(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	first := i95OpenSite(t, cfg)
	// The backup carries a storage constraint that rejects the first recovery
	// audit insert. The recorded result must survive independently of the ledger.
	i95ExecSQL(t, first.db, `CREATE TRIGGER blocked_recovery_audit BEFORE INSERT ON events
		WHEN NEW.type='system.backup.applied' BEGIN SELECT RAISE(ABORT, 'fixture recovery audit unavailable'); END`)
	marker := filepath.Join(cfg.WorkspaceDir, "approved-restored-note.txt")
	old := "backup note the operator chose"
	if err := os.WriteFile(marker, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	const backups = "/api/system/backups"
	archive := i95Decode[struct{ Backup struct{ ID string } }](t,
		i95HTTP(t, first, http.MethodPost, backups, nil, 201)).Backup.ID
	if archive == "" {
		t.Fatal("backup did not publish an ID")
	}
	if err := os.WriteFile(marker, []byte("content before the first restart"), 0o600); err != nil {
		t.Fatal(err)
	}
	i95HTTP(t, first, http.MethodPost, backups+"/"+archive+"/restore", map[string]bool{"confirm": true}, 202)
	stop := func(site i95LiveSite) {
		t.Helper()
		site.Server.Close()
		if err := site.app.Close(); err != nil {
			t.Fatal(err)
		}
	}
	stop(first)

	var logs i95LogCapture
	degraded := i95OpenSiteWithLogger(t, cfg, slog.New(slog.NewJSONHandler(&logs, nil)))
	if !strings.Contains(logs.snapshot(), "fixture recovery audit unavailable") {
		t.Fatalf("real startup did not record the ledger fault: %s", logs.snapshot())
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != old {
		t.Fatalf("an audit failure changed the chosen restored generation: %q (%v)", data, err)
	}
	type restoration struct {
		Pending    any
		LastResult struct {
			ID      string
			Success bool
		}
	}
	visible := i95Decode[restoration](t, i95HTTP(t, degraded, http.MethodGet, backups, nil, 200))
	if visible.LastResult.ID != archive || !visible.LastResult.Success || visible.Pending != nil {
		t.Fatalf("real service did not report the completed restore: %+v", visible)
	}
	const route = "/api/system/audit?limit=100"
	countAudit := func(site i95LiveSite) int {
		t.Helper()
		rows := i95Decode[struct {
			Events []struct{ Type, Action, Result string }
		}](t,
			i95HTTP(t, site, http.MethodGet, route, nil, 200)).Events
		var count int
		for _, row := range rows {
			if row.Type == eventlog.TypeBackupApplied {
				if row.Action != "backup.restore" || row.Result != "applied" {
					t.Fatalf("recovery ledger exposed the wrong decision: %+v", row)
				}
				count++
			}
		}
		return count
	}
	if observed := countAudit(degraded); observed != 0 {
		t.Fatalf("a failed SQLite transaction wrote %d recovery audit records", observed)
	}
	i95ExecSQL(t, degraded.db, `DROP TRIGGER blocked_recovery_audit`)
	stop(degraded)
	for boot := 0; boot < 2; boot++ {
		site := i95OpenSite(t, cfg)
		if observed := countAudit(site); observed != 1 {
			t.Fatalf("after repaired boot %d expected exactly one recovery audit, got %d", boot+1, observed)
		}
		stop(site)
	}
}

func TestIntegrationP8StartupCanFinalizeACommittedRestoreAfterReceiptStorageIsRepaired(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	current := i95OpenSite(t, cfg)
	marker := filepath.Join(cfg.WorkspaceDir, "restart-receipt-note.txt")
	const original = "approved archived version"
	if err := os.WriteFile(marker, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	const route = "/api/system/backups"
	approved := i95Decode[struct{ Backup struct{ ID string } }](t,
		i95HTTP(t, current, http.MethodPost, route, nil, 201)).Backup.ID
	if approved == "" {
		t.Fatal("new archive had no identifier")
	}
	if err := os.WriteFile(marker, []byte("newer current version"), 0o600); err != nil {
		t.Fatal(err)
	}
	i95HTTP(t, current, http.MethodPost, route+"/"+approved+"/restore", map[string]bool{"confirm": true}, 202)
	current.Server.Close()
	if err := current.app.Close(); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(cfg.Home, "backups", "last-result.json")
	if err := os.Mkdir(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, "operator-note.txt"), []byte("existing file"), 0o600); err != nil {
		t.Fatal(err)
	}
	failed, err := buildApp(t.Context(), cfg, platformlog.Discard())
	if failed != nil {
		_ = failed.Close()
	}
	if err == nil || failed != nil {
		t.Fatalf("startup claimed to finish a restore whose receipt could not be written")
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != original {
		t.Fatalf("failure after commit rolled back or lost the restored data: %q (%v)", data, err)
	}
	if err := os.Rename(blocked, blocked+".preserved"); err != nil {
		t.Fatal(err)
	}
	restarted := i95OpenSite(t, cfg)
	state := i95Decode[struct {
		Backups    []struct{ Kind string }
		Pending    any
		LastResult struct {
			ID      string
			Success bool
		}
	}](t, i95HTTP(t, restarted, http.MethodGet, route, nil, 200))
	if state.Pending != nil || state.LastResult.ID != approved || !state.LastResult.Success {
		t.Fatalf("second startup did not complete the recorded generation: %+v", state)
	}
	var rollbacks int
	for _, item := range state.Backups {
		if item.Kind == "rollback" {
			rollbacks++
		}
	}
	if rollbacks != 1 {
		t.Fatalf("second startup repeated the completed data swap: %d rollback images", rollbacks)
	}
	if data, err := os.ReadFile(filepath.Join(blocked+".preserved", "operator-note.txt")); err != nil || string(data) != "existing file" {
		t.Fatalf("restore replaced operator data occupying the receipt path: %q (%v)", data, err)
	}
}
