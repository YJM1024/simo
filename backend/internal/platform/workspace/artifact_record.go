package workspace

import (
	"io/fs"
	"path/filepath"
	"strings"
)

// ArtifactArea reads the session/task directory layout written by the output
// and migration paths. A known session or task must own the recorded path.
func ArtifactArea(relative, sessionID, taskID string) (area string, taskScoped bool, err error) {
	relative = strings.ReplaceAll(relative, `\`, "/")
	if !ValidArtifactPath(relative) {
		return "", false, ErrEscape
	}
	parts := strings.Split(relative, "/")
	if parts[0] != "main" {
		return "", false, ErrEscape
	}
	owner := parts[0]
	parts = parts[1:]
	for len(parts) >= 2 && parts[0] == "conversations" {
		owner = parts[1]
		parts = parts[2:]
	}
	if sessionID != "" && sessionID != owner {
		return "", false, ErrEscape
	}
	taskScoped = len(parts) >= 2 && parts[0] == "tasks"
	if recordSession, ok := strings.CutPrefix(taskID, "session:"); ok {
		if recordSession != owner {
			return "", false, ErrEscape
		}
	} else if taskID != "" && (!taskScoped || parts[1] != taskID) {
		return "", false, ErrEscape
	}
	if taskScoped {
		parts = parts[2:]
	}
	if len(parts) < 2 {
		return "", false, ErrEscape
	}
	if parts[0] == "output" {
		for _, part := range parts[1 : len(parts)-1] {
			if strings.EqualFold(part, "_internal") {
				return "", false, ErrEscape
			}
		}
	}
	return parts[0], taskScoped, nil
}

// ValidArtifactPath accepts stored, slash-separated paths rather than paths
// that would have to be cleaned before use. Both legacy and workspace files use it.
func ValidArtifactPath(relative string) bool {
	return relative != "." && fs.ValidPath(relative) && filepath.IsLocal(filepath.FromSlash(relative)) && !strings.Contains(relative, ":")
}
