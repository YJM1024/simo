package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// OpenStorageDir returns a handle to a directory below a trusted storage root.
// Missing directories can be created for uploads. Only real directories may
// form a storage path, so an alias cannot change the owning session.
func OpenStorageDir(rootDir, relative string, create bool) (*os.Root, error) {
	return openStorageDir(rootDir, relative, create, (*os.Root).OpenRoot)
}

func openStorageDir(rootDir, relative string, create bool, openChild func(*os.Root, string) (*os.Root, error)) (*os.Root, error) {
	if !filepath.IsLocal(relative) || filepath.Clean(relative) != relative {
		return nil, ErrEscape
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, err
	}
	if relative == "." {
		return root, nil
	}
	for _, part := range strings.Split(relative, string(filepath.Separator)) {
		if create {
			if err := root.Mkdir(part, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				root.Close()
				return nil, err
			}
		}
		entry, err := root.Lstat(part)
		if err != nil {
			root.Close()
			return nil, err
		}
		if !entry.IsDir() {
			root.Close()
			return nil, ErrEscape
		}
		next, err := openChild(root, part)
		root.Close()
		if err != nil {
			return nil, err
		}
		opened, err := next.Stat(".")
		if err != nil {
			next.Close()
			return nil, err
		}
		if !os.SameFile(entry, opened) {
			next.Close()
			return nil, ErrEscape
		}
		root = next
	}
	return root, nil
}

// OpenStoredFile opens a recorded regular file. Compare the opened handle to
// the inspected entry so a concurrent replacement cannot substitute a link.
func OpenStoredFile(rootDir, filename string) (*os.File, error) {
	return openStoredFile(rootDir, filename, (*os.Root).Open)
}

func openStoredFile(rootDir, filename string, openFile func(*os.Root, string) (*os.File, error)) (*os.File, error) {
	rel, err := filepath.Rel(rootDir, filename)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return nil, ErrEscape
	}
	dir, err := OpenStorageDir(rootDir, filepath.Dir(rel), false)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	name := filepath.Base(rel)
	entry, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if entry.Mode()&os.ModeSymlink != 0 {
		return nil, ErrEscape
	}
	if !entry.Mode().IsRegular() {
		return nil, os.ErrNotExist
	}
	file, err := openFile(dir, name)
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	if !os.SameFile(entry, opened) {
		file.Close()
		return nil, ErrEscape
	}
	return file, nil
}
