package system

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"simo/internal/platform/config"
)

func TestUnitP8BackupLayoutResolvesMissingTargetsUnderExistingWorkspaceAlias(t *testing.T) {
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Home: home, DBPath: filepath.Join(home, "simo.db"), WorkspaceDir: workspace, ArtifactsDir: filepath.Join(home, "pending", "reports")}
	resolved, err := backupLayout(cfg)
	if err != nil || len(resolved) != 3 || filepath.Base(resolved[1]) != "reports" {
		t.Fatalf("independent missing roots were unusable: %v (%v)", resolved, err)
	}
	link := filepath.Join(home, "alias")
	joinP8StorageAlias(t, link, workspace)
	cfg.ArtifactsDir = filepath.Join(link, "later", "reports")
	if roots, err := backupLayout(cfg); err == nil || !strings.Contains(err.Error(), "彼此独立") {
		t.Fatalf("a missing root bypassed overlap checks through an alias: %v (%v)", roots, err)
	}
	cfg.ArtifactsDir = filepath.Join(home, "pending", "reports")
	cfg.DBPath = filepath.Join(link, "new-parent", "simo.db")
	if _, err := backupLayout(cfg); err == nil || !strings.Contains(err.Error(), "数据库必须位于") {
		t.Fatalf("a future database lease inside an alias was accepted: %v", err)
	}
}

func TestUnitP8RecoveryBindsDescendantsOfAliasesToTheirPhysicalTarget(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	first := filepath.Join(cfg.Home, "first-volume")
	second := filepath.Join(cfg.Home, "second-volume")
	for _, root := range []string{first, second} {
		if err := os.MkdirAll(filepath.Join(root, "workspace"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(cfg.Home, "configured-volume")
	joinP8StorageAlias(t, alias, first)
	cfg.WorkspaceDir = filepath.Join(alias, "workspace")
	initial, err := backupLayout(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	joinP8StorageAlias(t, alias, second)
	if err := NewRecovery(cfg).matchLayout(initial); err == nil || !strings.Contains(err.Error(), "自确认恢复以来已变化") {
		t.Fatalf("changing a junction target silently rebound recovery to different data: %v", err)
	}
}

func joinP8StorageAlias(t *testing.T, link, target string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("fixture junction: %v: %s", err, output)
		}
	} else if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func TestUnitP8BackupLayoutHonorsTheFilesystemIdentityOfCaseVariants(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "Group")
	alias := filepath.Join(home, "group")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	_, aliasErr := os.Stat(alias)
	contains := backupContainsPath(root, filepath.Join(alias, "new", "item.txt"))
	switch {
	case aliasErr == nil && !contains:
		t.Fatal("a case-insensitive volume let another spelling bypass containment")
	case errors.Is(aliasErr, os.ErrNotExist) && contains:
		t.Fatal("disjoint directories on a case-sensitive volume were treated as aliases")
	case aliasErr != nil && !errors.Is(aliasErr, os.ErrNotExist):
		t.Fatal(aliasErr)
	}
}

func TestUnitP8BackupLayoutHandlesConfiguredRootsExceedingLegacyPathLimits(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	root := cfg.Home
	for len(root) < 290 {
		root = filepath.Join(root, "configured-local-records-"+strings.Repeat("x", 24))
	}
	cfg.WorkspaceDir = filepath.Join(root, "workspace")
	cfg.ArtifactsDir = filepath.Join(root, "artifacts")
	for _, directory := range []string{cfg.WorkspaceDir, cfg.ArtifactsDir} {
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
	}
	resolved, err := backupLayout(cfg)
	if err != nil || len(resolved) != 3 {
		t.Fatalf("configured long directory layout could not be bound: %v (%v)", resolved, err)
	}
	for index, input := range []string{cfg.WorkspaceDir, cfg.ArtifactsDir} {
		original, sourceErr := os.Stat(input)
		canonical, targetErr := os.Stat(resolved[index])
		if sourceErr != nil || targetErr != nil || !os.SameFile(original, canonical) {
			t.Fatalf("canonical long directory does not identify the configured directory: %q versus %q (%v, %v)",
				input, resolved[index], sourceErr, targetErr)
		}
	}
	cfg.DBPath = filepath.Join(cfg.WorkspaceDir, "simo.db")
	if _, err := backupLayout(cfg); err == nil || !strings.Contains(err.Error(), "数据库必须位于") {
		t.Fatalf("a future database inside a long workspace was not rejected: %v", err)
	}
}

func TestUnitP8BackupLayoutRejectsUnresolvableConfiguredPaths(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	broken := filepath.Join(cfg.Home, "impossible\x00path")
	for _, scenario := range []struct {
		name   string
		change func(*config.Config)
	}{
		{"database", func(cfg *config.Config) { cfg.DBPath = broken }},
		{"data directory", func(cfg *config.Config) { cfg.Home = broken }},
		{"workspace", func(cfg *config.Config) { cfg.WorkspaceDir = broken }},
		{"artifacts", func(cfg *config.Config) { cfg.ArtifactsDir = broken }},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			invalid := cfg
			scenario.change(&invalid)
			roots, err := backupLayout(invalid)
			// Windows rejects the NUL during UTF-16 conversion, before any
			// filesystem operation can construct an os.PathError.
			if roots != nil || !errors.Is(err, syscall.EINVAL) {
				t.Fatalf("an unresolvable configured path produced usable maintenance roots: %q (%v)", roots, err)
			}
			if err.Error() != "无法检查备份数据目录，请检查目录设置和访问权限" {
				t.Fatalf("unresolvable storage exposed a host path instead of the public diagnostic: %v", err)
			}
		})
	}
	entireHome := cfg
	entireHome.WorkspaceDir = cfg.Home
	entireHome.DBPath = filepath.Join(t.TempDir(), "independent.sqlite")
	if roots, err := backupLayout(entireHome); err == nil || !strings.Contains(err.Error(), "不能包含配置目录") {
		t.Fatalf("the workspace would archive the entire data and configuration directory: %q (%v)", roots, err)
	}
}

func TestUnitP8RecoveryPreservesInterruptedJournalWhenStorageWasReconfigured(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{Home: home, DBPath: filepath.Join(home, "simo.db"),
		WorkspaceDir: filepath.Join(home, "workspace"), ArtifactsDir: filepath.Join(home, "artifacts")}
	backup, err := ensureBackupDir(cfg)
	if err != nil {
		t.Fatal(err)
	}
	roots, err := backupLayout(cfg)
	if err != nil {
		t.Fatal(err)
	}
	before := NewRecovery(cfg)
	pending := pendingBackup{DB: cfg.DBPath, Roots: roots, Kind: "restore", ID: operationID("manual")}
	journal := recoveryJournal{Pending: pending, Token: operationID("manual"), Existing: make([]bool, len(before.restoreItems(cfg.DBPath)))}
	path := filepath.Join(backup, "recovery.json")
	if err := writeLocalJSON(path, journal); err != nil {
		t.Fatal(err)
	}
	cfg.WorkspaceDir = filepath.Join(home, "reconfigured")
	if err := os.MkdirAll(cfg.WorkspaceDir, 0o700); err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(cfg.WorkspaceDir, "independent.txt")
	if err := os.WriteFile(replacement, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	changed := NewRecovery(cfg)
	if err := changed.Prepare(t.Context(), cfg.DBPath); err == nil || !strings.Contains(err.Error(), "自确认恢复以来已变化") {
		t.Fatalf("an interrupted journal was applied to the wrong workspace: %v", err)
	}
	retained, err := readLocalJSON[recoveryJournal](path)
	if err != nil || retained == nil || retained.Token != journal.Token || !slices.Equal(retained.Pending.Roots, roots) {
		t.Fatalf("refused recovery mutated its journal: %+v (%v)", retained, err)
	}
	if content, err := os.ReadFile(replacement); err != nil || string(content) != "keep" {
		t.Fatalf("refused recovery modified the new workspace: %q (%v)", content, err)
	}
}

func TestUnitP8RecoveryRejectsForeignDatabaseBeforeReadingArchive(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	backups, err := ensureBackupDir(cfg)
	if err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(backups, "pending.json")
	other := filepath.Join(t.TempDir(), "other.sqlite")
	if err := writeLocalJSON(pending, pendingBackup{ID: operationID("manual"), Kind: "restore", DB: other}); err != nil {
		t.Fatal(err)
	}
	original := string(mustRead(t, pending))
	if err := NewRecovery(cfg).Prepare(t.Context(), cfg.DBPath); err == nil || !strings.Contains(err.Error(), "待恢复操作属于其他数据库") {
		t.Fatalf("another database's confirmation was treated as a missing or executable archive: %v", err)
	}
	if string(mustRead(t, pending)) != original {
		t.Fatal("the rejected recovery consumed a different database's confirmation")
	}
	if _, err := os.Stat(filepath.Join(backups, "last-result.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the rejected recovery overwrote the operator's actual result state: %v", err)
	}
}

func TestUnitP8RecoverySnapshotCopyPreservesExistingDestinationOnFailure(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "snapshot.sqlite")
	existing := filepath.Join(directory, "live.sqlite")
	if err := os.WriteFile(existing, []byte("original bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := copySnapshot(t.Context(), source, existing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("copy from a missing snapshot returned an unexpected error: %v", err)
	}
	if err := os.WriteFile(source, []byte("replacement bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := copySnapshot(t.Context(), source, existing); !errors.Is(err, os.ErrExist) {
		t.Fatalf("copy did not reject a preexisting restore destination: %v", err)
	}
	if contents := string(mustRead(t, existing)); contents != "original bytes" {
		t.Fatalf("failed copies overwrote existing data: %q", contents)
	}
	staging := filepath.Join(directory, "private-stage.sqlite")
	if err := copySnapshot(t.Context(), source, staging); err != nil {
		t.Fatal(err)
	}
	if contents := string(mustRead(t, staging)); contents != "replacement bytes" {
		t.Fatalf("retry copied unexpected snapshot data: %q", contents)
	}
}
