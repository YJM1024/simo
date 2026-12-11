//go:build !windows

package system

import "path/filepath"

func resolveExistingBackupPath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
