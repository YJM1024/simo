package system

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A preflight failure is a recorded, failed attempt. The current data must
// remain readable and later startup must not silently retry the same request.
func TestUnitRecoveryRefusesStaleOrIncompleteCandidatesBeforeSwap(t *testing.T) {
	for _, tc := range []struct{ fault, message string }{
		{"removed", "备份文件不存在"},
		{"not a zip", "zip"},
		{"changed", "已变化"},
		{"relocated", "目录自确认恢复以来已变化"},
		{"invalid layout", "必须彼此独立"},
		{"interrupted", "context canceled"},
		{"new target", ""},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			cfg := unitRecoveryConfig(t)
			dir, err := ensureBackupDir(cfg)
			if err != nil {
				t.Fatal(err)
			}
			pending := pendingBackup{Kind: "restore", ID: operationID("manual"), DB: cfg.DBPath}
			path := filepath.Join(dir, pending.ID+".zip")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.fault != "new target" {
				if err := os.WriteFile(cfg.DBPath, []byte("current"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.fault != "removed" {
				fixtureBackupArchive(t, path, "candidate")
			}
			switch tc.fault {
			case "not a zip":
				if err := os.WriteFile(path, []byte("truncated"), 0600); err != nil {
					t.Fatal(err)
				}
			case "changed":
				pending.ArchiveIdentity = "different"
			case "relocated":
				pending.Roots = []string{"previous workspace"}
			case "invalid layout":
				cfg.ArtifactsDir = cfg.WorkspaceDir
			case "interrupted":
				cancel()
			}
			request := filepath.Join(dir, "pending.json")
			if err := writeLocalJSON(request, pending); err != nil {
				t.Fatal(err)
			}
			r := NewRecovery(cfg)
			if tc.fault == "changed" || tc.fault == "new target" {
				// Unit test the decision after a successful verifier returns.
				r.verifyArchive = func(_ context.Context, _, dest string) (string, error) {
					return "verified", os.WriteFile(filepath.Join(dest, "simo.db"), []byte("candidate"), 0600)
				}
			}
			if err := r.Apply(ctx, cfg.DBPath); err != nil {
				t.Fatal(err)
			}
			want := "current"
			if tc.fault == "new target" {
				want = "candidate"
			}
			if got := string(mustRead(t, cfg.DBPath)); got != want {
				t.Fatalf("unexpected database %q, want %q", got, want)
			}
			result, err := readLocalJSON[recoveryResult](filepath.Join(dir, "last-result.json"))
			if err != nil || result == nil || result.ID != pending.ID || result.Success != (tc.message == "") ||
				!strings.Contains(result.Error, tc.message) {
				t.Fatalf("invalid recovery result: %+v, err=%v", result, err)
			}
			if _, err := os.Stat(request); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("stale recovery request after startup: %v", err)
			}
			next := NewRecovery(cfg)
			if err := next.Prepare(t.Context(), cfg.DBPath); err != nil || next.active != nil || next.result != nil {
				t.Fatalf("replayed a concluded operation: %+v, %v", next, err)
			}
		})
	}
}

func TestUnitRecoveryRollbackCanRetryAfterOriginalPathBecomesUnavailable(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	dir, err := ensureBackupDir(cfg)
	if err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(cfg.Home, "data")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	cfg.DBPath = filepath.Join(nested, "simo.db")
	items := []restoreItem{{cfg.DBPath, "simo.db"}}
	journal := &recoveryJournal{Pending: pendingBackup{ID: operationID("manual"), Kind: "restore", DB: cfg.DBPath}, Existing: []bool{true}, Token: operationID("manual")}
	if err := os.WriteFile(items[0].privatePath(journal.Token, "new"), []byte("candidate"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := swapData(items, journal); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("swapped missing original: %v", err)
	}
	if err := os.WriteFile(cfg.DBPath, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := swapData(items, journal); err != nil {
		t.Fatal(err)
	}
	r := NewRecovery(cfg)
	r.active = &activeRecovery{dir: dir, items: items, journal: journal}
	// Emulate an unreadable path deterministically on Windows and Unix.
	items[0].target = cfg.DBPath + "\x00"
	if err := r.RollbackUncommitted(); err == nil || r.active == nil {
		t.Fatalf("rollback lost active retry state: %v", err)
	}
	items[0].target = cfg.DBPath
	if err := r.RollbackUncommitted(); err != nil || r.active != nil || string(mustRead(t, cfg.DBPath)) != "original" {
		t.Fatalf("could not recover original: %v", err)
	}
}
