package system

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// Windows junctions are reparse points. Their configured names can survive
// filepath.EvalSymlinks; the opened handle identifies the actual target.
func resolveExistingBackupPath(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	size := uint32(windows.MAX_PATH)
	for {
		buffer := make([]uint16, size)
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(file.Fd()), &buffer[0], size, 0)
		if err != nil {
			return "", &os.PathError{Op: "resolve backup path", Path: path, Err: err}
		}
		if n >= size {
			size = n + 1
			continue
		}
		resolved := windows.UTF16ToString(buffer[:n])
		if after, found := strings.CutPrefix(resolved, `\\?\UNC\`); found {
			return `\\` + after, nil
		}
		return strings.TrimPrefix(resolved, `\\?\`), nil
	}
}
