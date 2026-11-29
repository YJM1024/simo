package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUnitSol30WorkspaceStorageCreationPreservesRecordedDirectory(t *testing.T) {
	root := t.TempDir()
	if _, err := OpenStorageDir(root, "not-created", false); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read-only directory lookup returned %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "not-created")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read-only lookup created a directory: %v", err)
	}
	path := filepath.Join("child", "uploads")
	created, err := OpenStorageDir(root, path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer created.Close()
	info, err := created.Stat(".")
	if err != nil || !info.IsDir() {
		t.Fatalf("new storage handle is not a directory: %v %v", info, err)
	}
	reopened, err := OpenStorageDir(root, path, true)
	if err != nil {
		t.Fatalf("idempotent creation rejected the existing directory: %v", err)
	}
	defer reopened.Close()
	same, err := reopened.Stat(".")
	if err != nil || !os.SameFile(info, same) {
		t.Fatalf("repeat creation replaced the recorded directory: %v %v", same, err)
	}
	rootHandle, err := OpenStorageDir(root, ".", false)
	if err != nil {
		t.Fatal(err)
	}
	defer rootHandle.Close()
	fromRoot, err := rootHandle.Stat(path)
	if err != nil || !os.SameFile(info, fromRoot) {
		t.Fatalf("directory was created outside the storage root: %v %v", fromRoot, err)
	}
}

func TestUnitSol30WorkspaceStorageAliasesCannotChangeDirectoryOwnership(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "regular"), []byte("recorded object"), 0600); err != nil {
		t.Fatal(err)
	}
	mustReject := func(t *testing.T, relative string) {
		t.Helper()
		for _, create := range []bool{false, true} {
			got, err := OpenStorageDir(root, relative, create)
			if got != nil {
				got.Close()
			}
			if got != nil || !errors.Is(err, ErrEscape) {
				t.Errorf("directory %q with create=%v returned %v", relative, create, err)
			}
		}
	}
	t.Run("regular file", func(t *testing.T) { mustReject(t, filepath.Join("regular", "uploads")) })
	t.Run("alias to sibling", func(t *testing.T) {
		if err := os.Mkdir(filepath.Join(root, "actual"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(root, "actual"), filepath.Join(root, "alias")); err != nil {
			t.Skipf("filesystem cannot create directory aliases: %v", err)
		}
		mustReject(t, filepath.Join("alias", "uploads"))
		if _, err := os.Stat(filepath.Join(root, "actual", "uploads")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("request crossed the alias into a different scope: %v", err)
		}
	})
}
