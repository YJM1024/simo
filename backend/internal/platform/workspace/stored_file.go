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
	return openVerifiedRegularFile(dir, name, entry, openFile)
}

// OpenRegularFile opens a verified regular entry relative to an existing root.
// The caller can share the root between enumeration and reads. Relative links
// follow the root's rules. A clean absolute link is rebased only within that
// root or its already-resolved configured alias.
func OpenRegularFile(root *os.Root, name, configuredRoot string) (*os.File, error) {
	if !filepath.IsLocal(name) || filepath.Clean(name) != name || name == "." {
		return nil, ErrEscape
	}
	entry, statErr := root.Stat(name)
	if statErr != nil {
		// os.Root rejects absolute links, including direct links to an entry
		// inside the root. Rebase those targets onto the existing root handle.
		target, err := root.Readlink(name)
		if err != nil || !filepath.IsAbs(target) || filepath.Clean(target) != target {
			return nil, statErr
		}
		name, err = relativeRootLink(root.Name(), configuredRoot, target)
		if err != nil {
			return nil, err
		}
		entry, err = root.Stat(name)
		if err != nil {
			return nil, err
		}
	}
	return openVerifiedRegularFile(root, name, entry, (*os.Root).Open)
}

func relativeRootLink(root, configuredRoot, target string) (string, error) {
	for _, spelling := range []string{root, configuredRoot} {
		if spelling == "" {
			continue
		}
		absolute, err := filepath.Abs(spelling)
		if err != nil {
			continue
		}
		if name, err := filepath.Rel(absolute, target); err == nil && filepath.IsLocal(name) {
			return name, nil
		}
	}
	return "", ErrEscape
}

func openVerifiedRegularFile(dir *os.Root, name string, entry os.FileInfo, openFile func(*os.Root, string) (*os.File, error)) (*os.File, error) {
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
