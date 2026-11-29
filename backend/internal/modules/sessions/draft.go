package sessions

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	coreagent "simo/internal/core/agent"
)

// M70：懒创建草稿。默认 POST /api/sessions 只创建内存草稿；首条消息写入前物化。
type draftSession struct {
	Session
	treeRoot string
}

func (m *Module) CreateDraft(ctx context.Context, parentID, title string) (Session, error) {
	parentID = strings.TrimSpace(parentID)
	if parentID == "" {
		parentID = DefaultSessionID
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = "子会话"
	}
	parent, err := getSession(ctx, m.store, parentID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Session{}, fmt.Errorf("%w: parent %s", ErrNotFound, parentID)
		}
		return Session{}, err
	}
	if parent.Archived != 0 {
		return Session{}, fmt.Errorf("%w: 父会话已归档", ErrArchived)
	}
	root := m.treeRoot(ctx, parentID)
	now := time.Now().UnixMilli()
	m.draftMu.Lock()
	defer m.draftMu.Unlock()
	for id, draft := range m.drafts {
		if draft.treeRoot != root {
			continue
		}
		// 同一会话树最多一个空草稿：复用并更新标题，避免堆积。
		draft.Title = title
		draft.ParentID = parentID
		m.drafts[id] = draft
		return draft.Session, nil
	}
	draft := draftSession{
		Session: Session{
			ID:           newSessionID(),
			ParentID:     parentID,
			Title:        title,
			CreatedAt:    now,
			OwnerAgentID: coreagent.DefaultID,
		},
		treeRoot: root,
	}
	m.drafts[draft.ID] = draft
	return draft.Session, nil
}

func (m *Module) MaterializeDraft(ctx context.Context, id string) (Session, bool, error) {
	id = strings.TrimSpace(id)
	m.draftMu.Lock()
	defer m.draftMu.Unlock()
	draft, ok := m.drafts[id]
	if !ok {
		return Session{}, false, nil
	}
	if existing, err := getSession(ctx, m.store, id); err == nil {
		delete(m.drafts, id)
		return existing, true, nil
	} else if !errors.Is(err, ErrNotFound) {
		return Session{}, false, err
	}
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		parent, err := scanSession(tx.QueryRowContext(ctx, sessionByID, draft.ParentID))
		if err != nil {
			return fmt.Errorf("检查草稿父会话失败: %w", err)
		}
		if parent.Archived != 0 {
			return fmt.Errorf("%w: 父会话已归档", ErrArchived)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sessions(id, parent_id, title, created_at, archived, pinned, owner_agent_id)
			VALUES (?, ?, ?, ?, 0, 0, ?)`, draft.ID, draft.ParentID, draft.Title, draft.CreatedAt, draft.OwnerAgentID); err != nil {
			return err
		}
		return insertSpecTx(ctx, tx, specFromSession(draft.Session))
	}); err != nil {
		// 并发下可能已被另一路径物化；只要数据库已有该 id 就视为成功。
		if existing, getErr := getSession(ctx, m.store, id); getErr == nil {
			delete(m.drafts, id)
			return existing, true, nil
		}
		return Session{}, false, fmt.Errorf("物化草稿失败: %w", err)
	}
	delete(m.drafts, id)
	m.writeSpecMirror(ctx, draft.Session.ID)
	return draft.Session, true, nil
}

func (m *Module) IsDraft(_ context.Context, id string) bool {
	m.draftMu.Lock()
	defer m.draftMu.Unlock()
	_, ok := m.drafts[strings.TrimSpace(id)]
	return ok
}

func (m *Module) treeRoot(ctx context.Context, parentID string) string {
	current := parentID
	for depth := 0; depth < maxTreeDepth; depth++ {
		session, err := getSession(ctx, m.store, current)
		if err != nil || strings.TrimSpace(session.ParentID) == "" {
			return current
		}
		current = session.ParentID
	}
	return current
}

// cleanupEmptySessions 清理启动时没有任何消息、没有子会话/任务引用的空会话（保留 main）。
func (m *Module) cleanupEmptySessions(ctx context.Context) {
	var removed []string
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		removed, err = emptySessionIDs(ctx, tx)
		if err != nil || len(removed) == 0 {
			return err
		}
		placeholders := make([]string, len(removed))
		args := make([]any, len(removed))
		for i, id := range removed {
			placeholders[i] = "?"
			args[i] = id
		}
		in := strings.Join(placeholders, ",")
		for _, table := range []string{"spec_transitions", "spec_evidence", "specs", "session_overviews"} {
			exists, err := cleanupTableExists(ctx, tx, table)
			if err != nil {
				return err
			}
			if !exists {
				continue
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE session_id IN (`+in+`)`, args...); err != nil {
				return fmt.Errorf("删除 %s: %w", table, err)
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE id IN (`+in+`)`, args...); err != nil {
			return fmt.Errorf("删除 sessions: %w", err)
		}
		return nil
	}); err != nil {
		m.log.Warn("清理空会话失败", "err", err)
		return
	}
	if len(removed) == 0 {
		m.log.Info("空会话清理完成", "count", 0)
		return
	}
	m.log.Info("已清理空会话", "count", len(removed), "ids", strings.Join(removed, ","))
}

func emptySessionIDs(ctx context.Context, tx *sql.Tx) ([]string, error) {
	all := make([]string, 0, 16)
	refs := make(map[string]bool)
	err := scanCleanupRows(ctx, tx, "sessions", `SELECT id, parent_id FROM sessions`, func(rows *sql.Rows) error {
		var id, parent string
		if err := rows.Scan(&id, &parent); err != nil {
			return err
		}
		all = append(all, id)
		refs[parent] = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, table := range []string{"messages", "tasks", "workflows", "schedules", "teams", "team_members"} {
		exists, err := cleanupTableExists(ctx, tx, table)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		column := "session_id"
		if table == "teams" {
			column = "lead_session_id"
		}
		if err := scanCleanupRows(ctx, tx, table, `SELECT DISTINCT `+column+` FROM `+table, func(rows *sql.Rows) error {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			refs[id] = true
			return nil
		}); err != nil {
			return nil, err
		}
	}
	remove := make([]string, 0, 8)
	for _, id := range all {
		if id != DefaultSessionID && id != "" && !refs[id] {
			remove = append(remove, id)
		}
	}
	return remove, nil
}

func scanCleanupRows(ctx context.Context, tx *sql.Tx, table, query string, scan func(*sql.Rows) error) error {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("查询 %s: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return fmt.Errorf("读取 %s 记录: %w", table, err)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("遍历 %s: %w", table, err)
	}
	return nil
}

func (m *Module) hasTable(ctx context.Context, table string) bool {
	var one int
	return m.store.QueryRow(ctx, `SELECT 1 FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&one) == nil
}

func cleanupTableExists(ctx context.Context, tx *sql.Tx, table string) (bool, error) {
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("检查 %s 表: %w", table, err)
	}
	return true, nil
}
