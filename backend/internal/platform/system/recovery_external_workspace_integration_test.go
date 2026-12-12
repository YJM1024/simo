package system

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestIntegrationRestoreKeepsTheLastWorkingArchiveWhenAnExternalWorkspaceGoesOffline(t *testing.T) {
	for _, phase := range []string{"before staging", "during rollback"} {
		t.Run(phase, func(t *testing.T) {
			const collection = "/api/system/backups"
			home := t.TempDir()
			volume := filepath.Join(t.TempDir(), "volume")
			work := filepath.Join(volume, "workspace")
			if err := os.MkdirAll(work, 0700); err != nil {
				t.Fatal(err)
			}
			start := func() systemFixture {
				t.Helper()
				f := openSystemFixture(t, home, false)
				f.cfg.WorkspaceDir = work
				f.service.cfg = f.cfg
				return f
			}
			f := start()
			writeSystemData(t, f, "archived generation")
			archive := decodeSystem[systemBackupResponse](t, f.call(t, "POST", collection, nil, 201)).Backup
			download := collection + "/" + archive.ID + "/download"
			original := f.call(t, "GET", download, nil, 200).Body.Bytes()
			restore := collection + "/" + archive.ID + "/restore"
			writeSystemData(t, f, "live generation")
			f.call(t, "POST", restore, []byte(`{"confirm":true}`), 202)
			if err := f.db.Close(); err != nil {
				t.Fatal(err)
			}

			recovery := NewRecovery(f.cfg)
			if phase == "during rollback" {
				if err := recovery.Prepare(t.Context(), f.cfg.DBPath); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Rename(volume, volume+".offline"); err != nil {
				t.Fatal(err)
			}
			if phase == "during rollback" {
				if err := os.WriteFile(volume, []byte("mount point unavailable"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := recovery.RollbackUncommitted(); err == nil {
					t.Fatal("reported rollback complete when the original external workspace was unavailable")
				}
				if _, err := os.Stat(filepath.Join(backupDir(f.cfg), "recovery.json")); err != nil {
					t.Fatalf("uncompleted rollback lost its durable journal: %v", err)
				}
				if err := os.Remove(volume); err != nil {
					t.Fatal(err)
				}
			} else if err := recovery.Apply(t.Context(), f.cfg.DBPath); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(volume+".offline", volume); err != nil {
				t.Fatal(err)
			}
			// A new maintenance instance must read the journal on disk when resuming
			// an interrupted rollback. A failed staging operation has no swaps to undo.
			if err := NewRecovery(f.cfg).Apply(t.Context(), f.cfg.DBPath); err != nil {
				t.Fatal(err)
			}
			live := start()
			assertSystemData(t, live, "live generation")
			state := decodeSystem[systemBackupResponse](t, live.call(t, "GET", collection, nil, 200))
			if state.Pending != nil || state.LastResult == nil || state.LastResult.Success || state.LastResult.ID != archive.ID || state.LastResult.Error == "" {
				t.Fatalf("ambiguous failure after remount: %+v", state.LastResult)
			}
			if !bytes.Equal(original, live.call(t, "GET", download, nil, 200).Body.Bytes()) {
				t.Fatal("last working archive changed while its external data volume was unavailable")
			}
			live.call(t, "POST", restore, []byte(`{"confirm":true}`), 202)
			if err := live.db.Close(); err != nil {
				t.Fatal(err)
			}
			if err := NewRecovery(live.cfg).Apply(t.Context(), live.cfg.DBPath); err != nil {
				t.Fatal(err)
			}
			current := start()
			assertSystemData(t, current, "archived generation")
			result := decodeSystem[systemBackupResponse](t, current.call(t, "GET", collection, nil, 200))
			if result.Pending != nil || result.LastResult == nil || !result.LastResult.Success || result.LastResult.ID != archive.ID {
				t.Fatalf("retry failed to apply the exact same backup: %+v", result.LastResult)
			}
		})
	}
}
