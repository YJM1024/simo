package system

import (
	"os"
	"path/filepath"
	"testing"
)

// A candidate is live between preparation and the startup commit. Simulate an
// interrupted volume update at that boundary using the real HTTP-selected
// archive, recovery journal, database and workspace. No service is left open.
func TestIntegrationRecoveryCommitFailureCanRetryOrRestoreThePreviousVolume(t *testing.T) {
	for _, retry := range []bool{false, true} {
		name, want := "startup aborted", "current"
		if retry {
			name, want = "retry after repair", "archived"
		}
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			f := openSystemFixture(t, home, false)
			const route = "/api/system/backups"
			writeSystemData(t, f, "archived")
			saved := decodeSystem[systemBackupResponse](t, f.call(t, "POST", route, nil, 201)).Backup
			writeSystemData(t, f, "current")
			f.call(t, "POST", route+"/"+saved.ID+"/restore", []byte(`{"confirm":true}`), 202)
			if err := f.db.Close(); err != nil {
				t.Fatal(err)
			}
			r := NewRecovery(f.cfg)
			if err := r.Prepare(t.Context(), f.cfg.DBPath); err != nil || r.active == nil {
				t.Fatalf("candidate not prepared: %v", err)
			}
			journal := filepath.Join(backupDir(f.cfg), "recovery.json")
			offline := journal + ".offline"
			if err := os.Rename(journal, offline); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(journal, 0700); err != nil {
				t.Fatal(err)
			}
			if err := r.Commit(); err == nil || r.active == nil || r.active.journal.Committed {
				t.Fatalf("failed commit dropped rollback state: %v", err)
			}
			if err := os.Remove(journal); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(offline, journal); err != nil {
				t.Fatal(err)
			}
			if retry {
				if err := r.Commit(); err != nil {
					t.Fatal(err)
				}
			} else if err := r.RollbackUncommitted(); err != nil {
				t.Fatal(err)
			}
			reopened := openSystemFixture(t, home, true)
			assertSystemData(t, reopened, want)
			state := decodeSystem[systemBackupResponse](t, reopened.call(t, "GET", route, nil, 200))
			if state.Pending != nil || state.LastResult == nil || state.LastResult.ID != saved.ID || state.LastResult.Success != retry {
				t.Fatalf("misleading startup result: %+v", state)
			}
		})
	}
}
