//go:build windows

package system

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/platform/config"
)

func TestUnitWindowsBackupPathResolvesExistingHandleAndReportsMissingPath(t *testing.T) {
	file := filepath.Join(t.TempDir(), "snapshot.db")
	if err := os.WriteFile(file, []byte("snapshot"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := resolveExistingBackupPath(file)
	if err != nil {
		t.Fatal(err)
	}
	resolvedInfo, resolvedErr := os.Stat(got)
	wantInfo, wantErr := os.Stat(file)
	if resolvedErr != nil || wantErr != nil || !os.SameFile(resolvedInfo, wantInfo) {
		t.Fatalf("resolved file path %q does not identify %q: %v / %v", got, file, resolvedErr, wantErr)
	}
	if !filepath.IsAbs(got) || strings.HasPrefix(got, `\\?\`) {
		t.Fatalf("resolved file path is not a normalized absolute path: %q", got)
	}
	missing := filepath.Join(filepath.Dir(file), "missing.db")
	if _, err := resolveExistingBackupPath(missing); !os.IsNotExist(err) {
		t.Fatalf("missing path error = %v, want not-exist", err)
	}
}

func TestUnitWindowsBackupPathGrowsBufferForLongResolvedPath(t *testing.T) {
	root := t.TempDir()
	long := root
	for len(long) < 300 {
		long = filepath.Join(long, strings.Repeat("d", 48))
	}
	if err := os.MkdirAll(long, 0o700); err != nil {
		t.Skipf("filesystem does not support this long Windows path: %v", err)
	}
	file := filepath.Join(long, "snapshot.db")
	if err := os.WriteFile(file, []byte("snapshot"), 0o600); err != nil {
		t.Skipf("filesystem does not support creating the long-path fixture: %v", err)
	}
	got, err := resolveExistingBackupPath(file)
	if err != nil {
		t.Fatalf("resolve long path: %v", err)
	}
	resolvedInfo, resolvedErr := os.Stat(got)
	wantInfo, wantErr := os.Stat(file)
	if resolvedErr != nil || wantErr != nil || !os.SameFile(resolvedInfo, wantInfo) {
		t.Fatalf("resolved long path %q does not identify %q: %v / %v", got, file, resolvedErr, wantErr)
	}
	if !filepath.IsAbs(got) || strings.HasPrefix(got, `\\?\`) || len(got) < 260 {
		t.Fatalf("long path did not exercise a normalized path beyond MAX_PATH: %d %q", len(got), got)
	}
}

func TestIntegrationWindowsBackupLayoutResolvesDirectoryJunctionIdentity(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "private-home")
	workspace := filepath.Join(base, "workspace-alias")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("cmd.exe", "/c", "mklink", "/J", workspace, home)
	if output, err := command.CombinedOutput(); err != nil {
		t.Skipf("cannot create a Windows directory junction in this environment: %v: %s", err, output)
	}
	cfg := config.Config{
		Home:         home,
		DBPath:       filepath.Join(base, "database", "simo.db"),
		ArtifactsDir: filepath.Join(base, "artifacts"),
		WorkspaceDir: workspace,
	}
	if err := checkBackupLayout(cfg); err == nil || !strings.Contains(err.Error(), "配置目录") {
		t.Fatalf("layout accepted a workspace junction into private configuration: %v", err)
	}
}
