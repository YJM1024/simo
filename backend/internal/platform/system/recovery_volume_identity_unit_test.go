package system

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUnitRecoveryVolumeGuardCollisionDoesNotRemovePriorMarker(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	items := NewRecovery(cfg).restoreItems(cfg.DBPath)
	journal := &recoveryJournal{Token: operationID("manual")}
	prior := items[4].privatePath(journal.Token, "guard")
	if err := os.WriteFile(prior, []byte("independent"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := createRecoveryGuards(items, journal); err == nil || journal.VolumeGuards {
		t.Fatal("guard collision accepted")
	}
	if string(mustRead(t, prior)) != "independent" {
		t.Fatal("removed an unrelated guard")
	}
	if _, err := os.Stat(items[0].privatePath(journal.Token, "guard")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestUnitRecoveryVolumeWaitsForOriginalOnCommitAndRollback(t *testing.T) {
	for _, commit := range []bool{true, false} {
		cfg := unitRecoveryConfig(t)
		dir, err := ensureBackupDir(cfg)
		if err != nil {
			t.Fatal(err)
		}
		r := NewRecovery(cfg)
		items := r.restoreItems(cfg.DBPath)
		state := &recoveryJournal{Token: operationID("manual"), Pending: pendingBackup{DB: cfg.DBPath, Kind: "restore", ID: operationID("manual")}, Existing: make([]bool, len(items))}
		if err := createRecoveryGuards(items, state); err != nil {
			t.Fatal(err)
		}
		state.Existing[0] = true
		for _, root := range items[4:] {
			if err := os.Mkdir(root.target, 0700); err != nil {
				t.Fatal(err)
			}
		}
		old := items[0].privatePath(state.Token, "old")
		if err := os.WriteFile(old, []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfg.DBPath, []byte("candidate"), 0600); err != nil {
			t.Fatal(err)
		}
		journalPath := filepath.Join(dir, "recovery.json")
		if err := writeLocalJSON(journalPath, state); err != nil {
			t.Fatal(err)
		}
		r.active = &activeRecovery{dir: dir, items: items, journal: state}
		guard := items[4].privatePath(state.Token, "guard")
		if err := os.Rename(guard, guard+".offline"); err != nil {
			t.Fatal(err)
		}
		finish := r.RollbackUncommitted
		want := "old"
		if commit {
			finish = r.Commit
			want = "candidate"
		}
		if err := finish(); err == nil || r.active == nil || string(mustRead(t, old)) != "old" || string(mustRead(t, cfg.DBPath)) != "candidate" {
			t.Fatal("original lost before identifying all roots", err)
		}
		if err := os.Rename(guard+".offline", guard); err != nil {
			t.Fatal(err)
		}
		if err := finish(); err != nil || string(mustRead(t, cfg.DBPath)) != want {
			t.Fatal("could not finish after reconnect", err)
		}
		if _, err := os.Stat(guard); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
}

func TestUnitRecoveryVolumeLegacyExternalRootRequiresProof(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	cfg.WorkspaceDir = filepath.Join(t.TempDir(), "unidentified")
	if err := os.Mkdir(cfg.WorkspaceDir, 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := ensureBackupDir(cfg)
	if err != nil {
		t.Fatal(err)
	}
	items := NewRecovery(cfg).restoreItems(cfg.DBPath)
	state := &recoveryJournal{Token: operationID("manual"), Pending: pendingBackup{DB: cfg.DBPath, Kind: "restore", ID: operationID("manual")}, Existing: make([]bool, len(items))}
	state.Existing[4] = true
	path := filepath.Join(dir, "recovery.json")
	if err := writeLocalJSON(path, state); err != nil {
		t.Fatal(err)
	}
	if err := NewRecovery(cfg).Apply(t.Context(), cfg.DBPath); err == nil {
		t.Fatal("accepted unidentified volume")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(items[4].privatePath(state.Token, "new"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := NewRecovery(cfg).Apply(t.Context(), cfg.DBPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg.WorkspaceDir); err != nil {
		t.Fatal(err)
	}
}
