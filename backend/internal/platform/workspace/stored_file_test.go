package workspace

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestIntegrationStoredFileUsesRecordedRegularPath(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "reports")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(file, []byte("stored file"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := OpenStoredFile(root, file)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(got)
	got.Close()
	if err != nil || string(data) != "stored file" {
		t.Fatal(string(data), err)
	}
	for _, tc := range []struct {
		root, target string
		want         error
	}{{root, root, ErrEscape}, {root, dir, os.ErrNotExist}, {root, filepath.Join(dir, "absent.txt"), os.ErrNotExist}, {filepath.Join(root, "missing"), filepath.Join(root, "missing", "note.txt"), os.ErrNotExist}} {
		if f, err := OpenStoredFile(tc.root, tc.target); !errors.Is(err, tc.want) {
			if f != nil {
				f.Close()
			}
			t.Errorf("%s: got %v want %v", tc.target, err, tc.want)
		}
	}
	if err := os.Symlink("note.txt", filepath.Join(dir, "alias.txt")); err == nil {
		if f, err := OpenStoredFile(root, filepath.Join(dir, "alias.txt")); !errors.Is(err, ErrEscape) {
			if f != nil {
				f.Close()
			}
			t.Errorf("file alias accepted: %v", err)
		}
	}
}
