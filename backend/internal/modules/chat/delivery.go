package chat

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	coretask "simo/internal/core/task"
	"simo/internal/platform/workspace"
)

type userDeliveryContextKey struct{}

func withUserDelivery(ctx context.Context) context.Context {
	return context.WithValue(ctx, userDeliveryContextKey{}, true)
}

func isUserDeliveryContext(ctx context.Context) bool {
	value, _ := ctx.Value(userDeliveryContextKey{}).(bool)
	return value
}

// The task id comes only from the executor or the persisted approval context.
type deliveryTaskKey struct{}

func deliveryTaskID(ctx context.Context) string {
	id, _ := ctx.Value(deliveryTaskKey{}).(string)
	return id
}

func (m *Module) registerUserDeliveryFile(ctx context.Context, sessionID, absPath string) error {
	file, err := os.Open(absPath)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > maxGeneratedBytes {
		return fmt.Errorf("交付文件必须为 20 MiB 以内的普通文件")
	}
	name := sanitizeGeneratedName(filepath.Base(absPath), "delivery.txt")
	mimeType := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	_, err = m.publishDelivery(ctx, sessionID, name, mimeType, file, info.Size())
	return err
}

// Reserve each filename exclusively. The public list only observes committed rows;
// a failed write or commit removes only the file created by this invocation.
func (m *Module) publishDelivery(ctx context.Context, sessionID, name, mimeType string, src io.Reader, size int64) (generatedArtifact, error) {
	if m.sandbox == nil || sessionID == "" {
		return generatedArtifact{}, fmt.Errorf("缺少会话工作区")
	}
	segments, err := m.workspaceSessionSegments(ctx, sessionID)
	if err != nil {
		return generatedArtifact{}, err
	}
	taskID := deliveryTaskID(ctx)
	taskScoped := taskID != ""
	storageRoot := m.sandbox.Workspace
	storageScope := coretask.ArtifactStorageWorkspace
	fileMode := os.FileMode(0644)
	var dirRel string
	if taskScoped {
		storageRoot, storageScope = m.sandbox.Artifacts, coretask.ArtifactStorageArtifacts
		fileMode = 0600
		dirRel, err = m.sandbox.TaskArtifactDir(segments, taskID, "output")
	} else {
		taskID = "session:" + sessionID
		dir, areaErr := m.sandbox.SessionArea(segments, "output")
		if areaErr != nil {
			return generatedArtifact{}, areaErr
		}
		dirRel, err = filepath.Rel(storageRoot, dir)
	}
	if err != nil {
		return generatedArtifact{}, err
	}
	root, err := workspace.OpenStorageDir(storageRoot, dirRel, true)
	if err != nil {
		return generatedArtifact{}, err
	}
	defer root.Close()
	id := newID("artifact")
	storedName := func(displayName string) string {
		if taskScoped {
			return id
		}
		return displayName
	}
	discard := func(displayName string) error { return root.Remove(storedName(displayName)) }
	var chosen string
	err = m.store.Write(ctx, func(tx *sql.Tx) error {
		var copyErr error
		chosen, copyErr = copyNewDelivery(ctx, name, src, size, func(path string) (io.WriteCloser, error) {
			var registered bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS(
					SELECT 1 FROM task_artifacts a LEFT JOIN tasks t ON t.id=a.task_id
					WHERE a.workspace_rel_path=? OR (
						a.delivery_kind=? AND a.name=? COLLATE NOCASE
						AND (a.task_id=? OR a.task_id=? OR t.session_id=?)
					)
				)`, filepath.ToSlash(filepath.Join(dirRel, path)), coretask.ArtifactDeliveryKindUser, path, taskID, "session:"+sessionID, sessionID).Scan(&registered)
			if err != nil {
				return nil, err
			}
			if registered {
				return nil, os.ErrExist
			}
			f, err := root.OpenFile(storedName(path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
			if taskScoped && errors.Is(err, os.ErrExist) {
				return nil, fmt.Errorf("产物存储 ID 已存在: %s", id)
			}
			return f, err
		}, discard)
		if copyErr != nil {
			return copyErr
		}
		if taskScoped {
			_, err := tx.ExecContext(ctx, `INSERT INTO task_artifacts
				(id, task_id, name, rel_path, mime, size, created_at, delivery_kind, storage_scope)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, taskID, chosen, filepath.ToSlash(filepath.Join(dirRel, id)),
				mimeType, size, time.Now().UnixMilli(), coretask.ArtifactDeliveryKindUser, storageScope)
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO task_artifacts
			(id, task_id, name, rel_path, mime, size, created_at, delivery_kind, storage_scope, workspace_rel_path)
			VALUES (?, ?, ?, '', ?, ?, ?, ?, 'workspace', ?)`, id, taskID, chosen, mimeType, size, time.Now().UnixMilli(), coretask.ArtifactDeliveryKindUser, filepath.ToSlash(filepath.Join(dirRel, chosen)))
		return err
	})
	if err != nil {
		if chosen != "" {
			err = errors.Join(err, discard(chosen))
		}
		return generatedArtifact{}, err
	}
	return generatedArtifact{ID: id, Name: chosen, Mime: mimeType, Size: size, Path: storageScope + "/" + filepath.ToSlash(filepath.Join(dirRel, storedName(chosen))),
		PreviewURL: "/api/artifacts/" + id + "/content", DownloadURL: "/api/artifacts/" + id + "/content?download=1"}, nil
}

// An existing delivery still owns its name even if its file has been removed.
// An unregistered file in the workspace also keeps its name.
func copyNewDelivery(ctx context.Context, name string, src io.Reader, size int64, reserve func(string) (io.WriteCloser, error), discard func(string) error) (string, error) {
	ext := filepath.Ext(name)
	for n := 1; ; n++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		candidate := name
		if n > 1 {
			candidate = fmt.Sprintf("%s-%d%s", strings.TrimSuffix(name, ext), n, ext)
		}
		file, err := reserve(candidate)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		nBytes, writeErr := io.Copy(file, io.LimitReader(src, size+1))
		if writeErr == nil && nBytes != size {
			writeErr = fmt.Errorf("复制交付物时文件大小发生变化")
		}
		if durable, ok := file.(*os.File); ok && writeErr == nil {
			writeErr = durable.Sync()
		}
		err = errors.Join(writeErr, file.Close())
		if err != nil {
			return "", errors.Join(err, discard(candidate))
		}
		return candidate, nil
	}
}

func (m *Module) workspaceSessionSegments(ctx context.Context, sessionID string) ([]string, error) {
	if sessionID == "" {
		return nil, workspace.ErrInvalidSessionPath
	}
	if sessionID == "main" {
		return []string{"main"}, nil
	}
	if m.sessions == nil {
		return []string{"main", sessionID}, nil
	}
	var path []string
	seen := make(map[string]bool)
	for id := sessionID; id != "" && id != "main"; {
		if seen[id] || len(path)+1 >= workspace.MaxSessionDepth {
			return nil, workspace.ErrInvalidSessionPath
		}
		seen[id] = true
		s, err := m.sessions.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		path = append(path, id)
		id = s.ParentID
	}
	path = append(path, "main")
	slices.Reverse(path)
	return path, nil
}
