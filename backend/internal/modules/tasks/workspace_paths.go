package tasks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	coretask "simo/internal/core/task"
	"simo/internal/platform/workspace"
)

// sessionSegmentsTx resolves the owning session, including children materialized by this transaction.
func (m *Module) sessionSegmentsTx(ctx context.Context, tx *sql.Tx, sessionID string) ([]string, error) {
	segments := []string{"main"}
	current := strings.TrimSpace(sessionID)
	reversed := make([]string, 0, 4)
	seen := map[string]bool{}
	for current != "" && current != "main" {
		if seen[current] || len(reversed)+1 >= workspace.MaxSessionDepth {
			return nil, workspace.ErrInvalidSessionPath
		}
		seen[current] = true
		reversed = append(reversed, current)
		var parent string
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(parent_id,'') FROM sessions WHERE id = ?`, current).Scan(&parent); err != nil {
			if m.sessions == nil && err == sql.ErrNoRows {
				break // 独立运行任务模块时，会话名直接挂在 main 下。
			}
			return nil, err
		}
		current = parent
	}
	for i := len(reversed) - 1; i >= 0; i-- {
		segments = append(segments, reversed[i])
	}
	return segments, nil
}

// createTasksWithDirs publishes the rows only after their workspace exists. A failed
// commit removes empty directories created here, preserving pre-existing files and folders.
func (m *Module) createTasksWithDirs(ctx context.Context, write func(*sql.Tx) ([]coretask.Task, error)) error {
	m.workspaceMu.Lock()
	defer m.workspaceMu.Unlock()
	var root *os.Root
	var created []string
	err := m.store.Write(ctx, func(tx *sql.Tx) error {
		tasks, err := write(tx)
		if err != nil || len(tasks) == 0 || m.sandbox == nil {
			return err
		}
		root, err = os.OpenRoot(m.sandbox.Workspace)
		if err != nil {
			return err
		}
		for _, task := range tasks {
			segments, err := m.sessionSegmentsTx(ctx, tx, task.SessionID)
			if err != nil {
				return err
			}
			for _, area := range []string{"code", "data", "output", "_internal"} {
				path, err := m.sandbox.TaskArea(segments, task.ID, area)
				if err != nil {
					return err
				}
				rel, err := filepath.Rel(m.sandbox.Workspace, path)
				if err != nil {
					return err
				}
				if err := makeTaskDir(root, rel, &created); err != nil {
					return fmt.Errorf("准备任务 %s 的 %s 目录失败: %w", task.ID, area, err)
				}
			}
		}
		return nil
	})
	if root != nil {
		defer root.Close()
		if err != nil {
			for i := len(created) - 1; i >= 0; i-- {
				if rollbackErr := root.Remove(created[i]); rollbackErr != nil && !errors.Is(rollbackErr, os.ErrNotExist) {
					m.log.Warn("回滚任务空目录失败", "path", created[i], "err", rollbackErr)
				}
			}
		}
	}
	return err
}

// Record only folders this transaction created; each existing segment must be a directory.
func makeTaskDir(root *os.Root, rel string, created *[]string) error {
	current := ""
	for _, segment := range strings.Split(rel, string(filepath.Separator)) {
		current = filepath.Join(current, segment)
		err := root.Mkdir(current, 0o755)
		if err == nil {
			*created = append(*created, current)
			continue
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		info, err := root.Lstat(current)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%s 不是目录", current)
		}
	}
	return nil
}

func (m *Module) workspaceRelPath(ctx context.Context, absPath string) (string, error) {
	if m.sandbox == nil {
		return "", workspace.ErrEscape
	}
	rel, err := filepath.Rel(m.sandbox.Workspace, absPath)
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(rel), nil
}
