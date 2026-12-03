//go:build windows

package workspace

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func windowsDirectoryJunction(t *testing.T, alias, target string) {
	t.Helper()
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command("cmd.exe", "/c", "mklink", "/J", alias, target).CombinedOutput()
	if err != nil {
		t.Skipf("directory junction creation is unavailable: %v: %s", err, output)
	}
	t.Cleanup(func() { _ = os.Remove(alias) })
}

func TestUnitWindowsStorageRejectsDirectoryJunctionInsteadOfFollowingIt(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "trusted")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "linked")
	windowsDirectoryJunction(t, alias, outside)
	if dir, err := OpenStorageDir(root, "linked", false); dir != nil || !errors.Is(err, ErrEscape) {
		if dir != nil {
			_ = dir.Close()
		}
		t.Fatalf("directory junction escaped trusted storage: %v, %v", dir, err)
	}
}

func TestIntegrationWindowsRecordedDirectoryRemainsBoundToItsStorageRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "session-artifacts")
	outside := filepath.Join(base, "other-session")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	windowsDirectoryJunction(t, filepath.Join(root, "report"), outside)
	if f, err := OpenStoredFile(root, filepath.Join(root, "report", "receipt.txt")); f != nil || !errors.Is(err, ErrEscape) {
		if f != nil {
			_ = f.Close()
		}
		t.Fatalf("recorded file crossed into another session: %v, %v", f, err)
	}
}
