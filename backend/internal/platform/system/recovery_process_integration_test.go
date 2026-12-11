package system

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"simo/internal/platform/config"
	"simo/internal/platform/sqlite"
)

func TestIntegrationSystemRestartsAfterAProcessExitsDuringRecovery(t *testing.T) {
	for _, mode := range []string{"prepared", "committed"} {
		t.Run(mode, func(t *testing.T) {
			fixture := openSystemFixture(t, t.TempDir(), false)
			writeSystemData(t, fixture, "archive data")
			const route = "/api/system/backups"
			created := decodeSystem[systemBackupResponse](t, fixture.call(t, "POST", route, nil, 201)).Backup
			writeSystemData(t, fixture, "newer data")
			fixture.call(t, "POST", route+"/"+created.ID+"/restore", []byte(`{"confirm":true}`), 202)
			if err := fixture.db.Close(); err != nil {
				t.Fatal(err)
			}
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			process := exec.CommandContext(ctx, executable, "-test.run=^TestIntegrationSystemRecoveryChildProcess$")
			t.Setenv("SIMO_TEST_RECOVERY_CHILD", mode)
			t.Setenv("SIMO_TEST_RECOVERY_HOME", fixture.cfg.Home)
			output, err := process.CombinedOutput()
			if err != nil || !strings.Contains(string(output), "candidate installed: archive data") {
				t.Fatalf("child did not exit at the selected recovery point: %v\n%s", err, output)
			}
			if _, err := os.Stat(fixture.cfg.DBPath + ".lock"); err != nil {
				t.Fatalf("interrupted child left no genuine SQLite lease: %v", err)
			}
			dir := backupDir(fixture.cfg)
			journal, err := readLocalJSON[recoveryJournal](filepath.Join(dir, "recovery.json"))
			if err != nil || journal == nil || journal.Pending.ID != created.ID || journal.Committed != (mode == "committed") {
				t.Fatalf("interrupted child did not leave the requested recovery phase: %+v (%v)", journal, err)
			}
			different := fixture.cfg
			different.ArtifactsDir = t.TempDir()
			recovery := NewRecovery(different)
			blocked, err := sqlite.OpenAfterLock(different.DBPath, func(path string) error { return recovery.Apply(t.Context(), path) })
			if err == nil || blocked != nil || !strings.Contains(err.Error(), "目录自确认恢复以来已变化") {
				if blocked != nil {
					_ = blocked.Close()
				}
				t.Fatalf("interrupted recovery followed the changed artifact directory: %v", err)
			}
			stillPending, err := readLocalJSON[recoveryJournal](filepath.Join(dir, "recovery.json"))
			if err != nil || stillPending == nil || stillPending.Token != journal.Token || stillPending.Committed != journal.Committed {
				t.Fatalf("a different deployment consumed the previous recovery journal: %+v (%v)", stillPending, err)
			}
			want := "newer data"
			if mode == "committed" {
				want = "archive data"
				if err := os.Remove(filepath.Join(dir, "last-result.json")); err != nil {
					t.Fatal(err)
				}
			}
			restarted := openSystemFixture(t, fixture.cfg.Home, true)
			assertSystemData(t, restarted, want)
			state := decodeSystem[systemBackupResponse](t, restarted.call(t, "GET", route, nil, 200))
			if state.Pending != nil || state.LastResult == nil || state.LastResult.Success != (mode == "committed") {
				t.Fatalf("restart did not finalize the interrupted recovery: %+v", state)
			}
			if _, err := os.Stat(filepath.Join(dir, "recovery.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("restart left the prior recovery journal open: %v", err)
			}
		})
	}
}

func TestIntegrationSystemRecoveryChildProcess(t *testing.T) {
	mode := os.Getenv("SIMO_TEST_RECOVERY_CHILD")
	if mode == "" {
		return
	}
	home := os.Getenv("SIMO_TEST_RECOVERY_HOME")
	cfg := config.Config{Home: home, DBPath: filepath.Join(home, "simo.db"),
		WorkspaceDir: filepath.Join(home, "workspace"), ArtifactsDir: filepath.Join(home, "artifacts")}
	recovery := NewRecovery(cfg)
	db, err := sqlite.OpenWithMaintenance(cfg.DBPath, func(path string) error {
		return recovery.Prepare(t.Context(), path)
	}, recovery.RollbackUncommitted)
	if err != nil {
		t.Fatal(err)
	}
	var value string
	if err := db.QueryRow(t.Context(), "SELECT body FROM notes").Scan(&value); err != nil {
		t.Fatal(err)
	}
	if mode == "committed" {
		if err := os.Mkdir(filepath.Join(backupDir(cfg), "last-result.json"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := recovery.Commit(); err == nil {
			t.Fatal("interruption fixture was unexpectedly able to save the receipt")
		}
	}
	fmt.Printf("candidate installed: %s\n", value)
	// Model an abrupt service exit with SQL connections and the lease still open.
	os.Exit(0)
}
