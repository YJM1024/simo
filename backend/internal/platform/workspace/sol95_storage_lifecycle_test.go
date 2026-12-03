package workspace

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestUnitWorkspacePolicyCreatesOwnedRootsAndPreservesAnExistingBlocker(t *testing.T) {
	home := t.TempDir()
	workspaceDir, artifacts := filepath.Join(home, "workspace"), filepath.Join(home, "artifacts")
	if err := os.WriteFile(workspaceDir, []byte("owned file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if policy, err := New(home, workspaceDir, artifacts); policy != nil || err == nil {
		t.Fatalf("workspace file treated as directory: %v, %v", policy, err)
	}
	if got, err := os.ReadFile(workspaceDir); err != nil || string(got) != "owned file" {
		t.Fatalf("workspace blocker = %q, %v", got, err)
	}
	if _, err := os.Stat(artifacts); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("secondary root was created after failure: %v", err)
	}
	if err := os.Remove(workspaceDir); err != nil {
		t.Fatal(err)
	}
	policy, err := New(home, workspaceDir, artifacts)
	if err != nil || policy.Workspace != workspaceDir || policy.Artifacts != artifacts ||
		policy.Main != filepath.Join(workspaceDir, "main") || policy.Work != filepath.Join(workspaceDir, "work") ||
		policy.Specs != filepath.Join(workspaceDir, "specs") {
		t.Fatalf("new workspace = %+v, %v", policy, err)
	}
	for _, path := range []string{workspaceDir, artifacts} {
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			t.Fatalf("root %s = %v, %v", path, info, err)
		}
	}
	if path, err := policy.WorkPath([]string{"unknown", "owner"}, "draft.txt"); path != "" || !errors.Is(err, ErrInvalidSessionPath) {
		t.Fatalf("work path for an unrelated tree = %q, %v", path, err)
	}
}

func TestUnitWorkspaceStoredFileReturnsOnlyInsideRegularContents(t *testing.T) {
	root := t.TempDir()
	entry := filepath.Join(root, "stored.txt")
	if err := os.WriteFile(entry, []byte("recorded bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, err := OpenStorageDir(root, ".", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := dir.Close(); err != nil {
		t.Fatal(err)
	}
	f, err := OpenStoredFile(root, entry)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(f)
	if closeErr := f.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || string(data) != "recorded bytes" {
		t.Fatalf("recorded file = %q, %v", data, err)
	}
	for _, tc := range []struct {
		path string
		err  error
	}{
		{root, ErrEscape},
		{filepath.Join(filepath.Dir(root), "missing"), ErrEscape},
		{filepath.Join(root, "gone.txt"), fs.ErrNotExist},
	} {
		f, err := OpenStoredFile(root, tc.path)
		if f != nil {
			_ = f.Close()
		}
		if f != nil || !errors.Is(err, tc.err) {
			t.Fatalf("recorded path %s = %v, %v; want %v", tc.path, f, err, tc.err)
		}
	}
	missing := filepath.Join(root, "absent")
	if got, err := OpenStorageDir(missing, "output", false); got != nil || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("recorded root absent = %v, %v", got, err)
	}
}

func TestUnitWorkspaceStorageReportsPermissionFailureWithoutCreatingAnArtifactDirectory(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permission assertions require Unix file modes and a non-root user")
	}
	root := t.TempDir()
	path := filepath.Join(root, "readonly.txt")
	if err := os.WriteFile(path, []byte("unchanged"), 0o000); err != nil {
		t.Fatal(err)
	}
	if f, err := OpenStoredFile(root, path); f != nil || !errors.Is(err, fs.ErrPermission) {
		if f != nil {
			_ = f.Close()
		}
		t.Fatalf("unreadable record = %v, %v", f, err)
	}
	if err := os.Chmod(root, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o700) })
	if dir, err := OpenStorageDir(root, "output", true); dir != nil || !errors.Is(err, fs.ErrPermission) {
		if dir != nil {
			_ = dir.Close()
		}
		t.Fatalf("directory allocation under read-only root = %v, %v", dir, err)
	}
	if _, err := os.Stat(filepath.Join(root, "output")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("preflight created output: %v", err)
	}
}

func TestUnitStorageDirectoryValidatesOpenedIdentityAndClosesRejectedHandles(t *testing.T) {
	for _, tc := range []string{"open error", "stat error", "different object"} {
		t.Run(tc, func(t *testing.T) {
			root := t.TempDir()
			recorded := filepath.Join(root, "daily")
			other := filepath.Join(root, "weekly")
			for _, path := range []string{recorded, other} {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			fault := errors.New("directory could not be opened")
			want := error(fault)
			var opened *os.Root
			if tc != "open error" {
				var err error
				opened, err = os.OpenRoot(other)
				if err != nil {
					t.Fatal(err)
				}
				defer opened.Close()
				want = ErrEscape
				if tc == "stat error" {
					if err := opened.Close(); err != nil {
						t.Fatal(err)
					}
					want = fs.ErrClosed
				}
			}
			got, err := openStorageDir(root, "daily", false, func(parent *os.Root, child string) (*os.Root, error) {
				if child != "daily" || parent.Name() != root {
					t.Errorf("attempted directory %s/%s", parent.Name(), child)
				}
				if tc == "open error" {
					return nil, fault
				}
				return opened, nil
			})
			if got != nil || !errors.Is(err, want) {
				if got != nil {
					_ = got.Close()
				}
				t.Fatalf("recorded directory = %v, %v, want %v", got, err, want)
			}
			if opened != nil {
				if _, err := opened.Stat("."); !errors.Is(err, fs.ErrClosed) {
					t.Fatalf("rejected handle stayed open: %v", err)
				}
			}
		})
	}
}

func TestUnitStorageFileValidatesOpenedIdentityAndClosesRejectedHandles(t *testing.T) {
	for _, tc := range []string{"open error", "stat error", "different object"} {
		t.Run(tc, func(t *testing.T) {
			root := t.TempDir()
			entry, other := filepath.Join(root, "notes.txt"), filepath.Join(root, "draft.txt")
			for _, path := range []string{entry, other} {
				if err := os.WriteFile(path, []byte("fixture content"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			fault := errors.New("file could not be opened")
			want := error(fault)
			var opened *os.File
			if tc != "open error" {
				var err error
				opened, err = os.Open(other)
				if err != nil {
					t.Fatal(err)
				}
				defer opened.Close()
				want = ErrEscape
			}
			got, err := openStoredFile(root, entry, func(dir *os.Root, name string) (*os.File, error) {
				if name != "notes.txt" || dir.Name() != root {
					t.Errorf("opened file %s/%s", dir.Name(), name)
				}
				if tc == "open error" {
					return nil, fault
				}
				if tc == "stat error" {
					if err := opened.Close(); err != nil {
						t.Fatal(err)
					}
					// Windows reports an invalid handle for Stat on a closed file.
					var statErr *os.PathError
					if _, err := opened.Stat(); !errors.As(err, &statErr) {
						t.Fatalf("stat on a closed file = %v", err)
					}
					want = statErr.Err
				}
				return opened, nil
			})
			if got != nil || !errors.Is(err, want) {
				if got != nil {
					_ = got.Close()
				}
				t.Fatalf("recorded file = %v, %v, want %v", got, err, want)
			}
			if opened != nil {
				if err := opened.Close(); !errors.Is(err, fs.ErrClosed) {
					t.Fatalf("rejected handle stayed open: %v", err)
				}
			}
		})
	}
}
