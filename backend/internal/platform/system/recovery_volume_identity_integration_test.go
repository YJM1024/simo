package system

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestIntegrationRecoveryWaitsForOriginalWorkspaceAcrossRestarts(t *testing.T) {
	for _, phase := range []string{"rollback", "reopen", "commit", "legacy", "marker damaged", "partial rollback", "cleanup interrupted", "committed restart"} {
		t.Run(phase, func(t *testing.T) {
			home := t.TempDir()
			volume := filepath.Join(t.TempDir(), "volume")
			workspace := filepath.Join(volume, "work")
			if err := os.MkdirAll(workspace, 0700); err != nil {
				t.Fatal(err)
			}
			open := func() systemFixture {
				f := openSystemFixture(t, home, false)
				f.cfg.WorkspaceDir = workspace
				f.service.cfg = f.cfg
				return f
			}
			f := open()
			const route = "/api/system/backups"
			writeSystemData(t, f, "archive")
			backup := decodeSystem[systemBackupResponse](t, f.call(t, "POST", route, nil, 201)).Backup
			path := route + "/" + backup.ID
			original := f.call(t, "GET", path+"/download", nil, 200).Body.Bytes()
			writeSystemData(t, f, "last working copy")
			f.call(t, "POST", path+"/restore", []byte(`{"confirm":true}`), 202)
			if err := f.db.Close(); err != nil {
				t.Fatal(err)
			}
			cfg := f.cfg
			maintenance := NewRecovery(cfg)
			if err := maintenance.Prepare(t.Context(), cfg.DBPath); err != nil {
				t.Fatal(err)
			}
			dir := backupDir(cfg)
			journal := filepath.Join(dir, "recovery.json")
			if phase == "legacy" {
				// Old journal format had the same data swaps, but no guards.
				state := maintenance.active.journal
				if err := removeRecoveryGuards(maintenance.active.items, state); err != nil {
					t.Fatal(err)
				}
				state.VolumeGuards = false
				if err := writeLocalJSON(journal, state); err != nil {
					t.Fatal(err)
				}
			}
			item := restoreItem{workspace, "workspace"}
			token := maintenance.active.journal.Token
			if phase == "partial rollback" {
				// A shutdown after one rename must allow the remaining roots to resume.
				if err := os.Rename(workspace, item.privatePath(token, "new")); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(item.privatePath(token, "old"), workspace); err != nil {
					t.Fatal(err)
				}
			}
			committed := phase == "committed restart"
			if committed {
				// The commit record is durable before the receipt is written.
				receipt := filepath.Join(dir, "last-result.json")
				if err := os.Mkdir(receipt, 0700); err != nil {
					t.Fatal(err)
				}
				if err := maintenance.Commit(); err == nil || maintenance.active != nil {
					t.Fatal("unconfirmed commit state", err)
				}
				if err := os.Remove(receipt); err != nil {
					t.Fatal(err)
				}
				durable, err := readLocalJSON[recoveryJournal](journal)
				if err != nil || durable == nil || !durable.Committed {
					t.Fatal(durable, err)
				}
			}
			before := mustRead(t, journal)
			if phase == "marker damaged" {
				guard := item.privatePath(token, "guard")
				if err := os.Rename(guard, guard+".saved"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(guard, []byte("not a marker"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := maintenance.RollbackUncommitted(); err == nil || !bytes.Equal(mustRead(t, journal), before) {
					t.Fatal("invalid marker retirement", err)
				}
				if string(mustRead(t, guard)) != "not a marker" {
					t.Fatal("consumed unrelated file")
				}
				if err := os.Remove(guard); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(guard+".saved", guard); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Rename(volume, volume+".offline"); err != nil {
				t.Fatal(err)
			}
			// A subsequent normal startup can recreate empty roots before opening SQLite.
			if phase == "rollback" && maintenance.RollbackUncommitted() == nil {
				t.Fatal("reported success with a disconnected external workspace")
			}
			if err := os.MkdirAll(workspace, 0700); err != nil {
				t.Fatal(err)
			}
			unrelated := filepath.Join(workspace, "not part of this recovery.txt")
			if err := os.WriteFile(unrelated, []byte("independent work"), 0600); err != nil {
				t.Fatal(err)
			}
			if phase == "commit" && maintenance.Commit() == nil {
				t.Fatal("committed a candidate on a replacement volume")
			}
			for cycle := 0; cycle < 2; cycle++ {
				if err := NewRecovery(cfg).Apply(t.Context(), cfg.DBPath); err == nil {
					t.Fatal("accepted the replacement volume", cycle)
				}
				if !bytes.Equal(mustRead(t, journal), before) {
					t.Fatal("lost the original uncommitted decision")
				}
				if string(mustRead(t, unrelated)) != "independent work" {
					t.Fatal("modified an unrelated volume")
				}
				if _, err := os.Stat(filepath.Join(dir, "pending.json")); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Rename(volume, volume+".replacement"); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(volume+".offline", volume); err != nil {
				t.Fatal(err)
			}
			if committed {
				// Never clean up the original merely because a commit was
				// recorded if its replacement is no longer present.
				if err := os.Rename(workspace, workspace+".offline"); err != nil {
					t.Fatal(err)
				}
				if err := NewRecovery(cfg).Apply(t.Context(), cfg.DBPath); err == nil || !bytes.Equal(mustRead(t, journal), before) {
					t.Fatal("retired the journal of an unavailable committed target", err)
				}
				if string(mustRead(t, filepath.Join(item.privatePath(token, "old"), "value.txt"))) != "last working copy" {
					t.Fatal("lost last working copy")
				}
				if err := os.Rename(workspace+".offline", workspace); err != nil {
					t.Fatal(err)
				}
			}
			if phase == "legacy" || phase == "partial rollback" {
				// During an interrupted rollback a second root can temporarily
				// lose both its original and its live directory.
				root := restoreItem{cfg.ArtifactsDir, "artifacts"}
				old := root.privatePath(token, "old")
				if err := os.Rename(root.target, root.privatePath(token, "new")); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(old, old+".offline"); err != nil {
					t.Fatal(err)
				}
				if err := NewRecovery(cfg).Apply(t.Context(), cfg.DBPath); err == nil || !bytes.Equal(mustRead(t, journal), before) {
					t.Fatal("lost original during old-format recovery", err)
				}
				if string(mustRead(t, filepath.Join(old+".offline", "value.txt"))) != "last working copy" {
					t.Fatal("lost artifacts")
				}
				if err := os.Rename(old+".offline", root.target); err != nil {
					t.Fatal(err)
				}
			}
			if phase == "cleanup interrupted" {
				// The receipt can succeed and retiring the pending request fail.
				pending := filepath.Join(dir, "pending.json")
				if err := os.Rename(pending, pending+".saved"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(pending, 0700); err != nil {
					t.Fatal(err)
				}
				blocker := filepath.Join(pending, "busy")
				if err := os.WriteFile(blocker, []byte("busy"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := NewRecovery(cfg).Apply(t.Context(), cfg.DBPath); err == nil || !bytes.Equal(mustRead(t, journal), before) {
					t.Fatal("lost journal during interrupted cleanup", err)
				}
				if string(mustRead(t, filepath.Join(workspace, "value.txt"))) != "last working copy" {
					t.Fatal("not rolled back before interrupted cleanup")
				}
				if err := os.Remove(blocker); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(pending); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(pending+".saved", pending); err != nil {
					t.Fatal(err)
				}
			}
			if err := NewRecovery(cfg).Apply(t.Context(), cfg.DBPath); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"recovery.json", "pending.json"} {
				if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
					t.Fatal(name, err)
				}
			}
			for _, base := range []string{home, volume} {
				if rest, err := filepath.Glob(filepath.Join(base, ".*.simo-*-*")); err != nil || len(rest) > 0 {
					t.Fatal(rest, err)
				}
			}
			live := open()
			expected := "last working copy"
			if committed {
				expected = "archive"
			}
			assertSystemData(t, live, expected)
			state := decodeSystem[systemBackupResponse](t, live.call(t, "GET", route, nil, 200))
			if state.LastResult == nil || state.LastResult.Success != committed || state.LastResult.ID != backup.ID {
				t.Fatalf("incorrect receipt %+v", state)
			}
			if !bytes.Equal(original, live.call(t, "GET", path+"/download", nil, 200).Body.Bytes()) {
				t.Fatal("original backup changed")
			}
			receipt := mustRead(t, filepath.Join(dir, "last-result.json"))
			writeSystemData(t, live, "after rollback")
			if err := live.db.Close(); err != nil {
				t.Fatal(err)
			}
			if err := NewRecovery(cfg).Apply(t.Context(), cfg.DBPath); err != nil {
				t.Fatal(err)
			}
			next := open()
			assertSystemData(t, next, "after rollback")
			latest := decodeSystem[systemBackupResponse](t, next.call(t, "GET", route, nil, 200))
			if latest.LastResult == nil || latest.LastResult.Success != committed || latest.LastResult.ID != backup.ID || !bytes.Equal(receipt, mustRead(t, filepath.Join(dir, "last-result.json"))) {
				t.Fatal(latest.LastResult)
			}
		})
	}
}
