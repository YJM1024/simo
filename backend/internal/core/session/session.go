// Package session 是会话端口：chat 通过它读写会话树，不 import sessions 模块。
package session

import (
	"context"
	"database/sql"
	"errors"
)

// ErrNotFound distinguishes a missing session from a backing-store failure.
var ErrNotFound = errors.New("会话不存在")

// ErrArchived identifies writes blocked by an archived session or draft parent.
var ErrArchived = errors.New("会话已归档（只读）")

// Session 是会话投影；Children 只在 tree 响应中填充。
type Session struct {
	ID           string    `json:"id"`
	ParentID     string    `json:"parentId"`
	Title        string    `json:"title"`
	CreatedAt    int64     `json:"createdAt"`
	Archived     int64     `json:"archived"`
	Pinned       bool      `json:"pinned"`
	OwnerAgentID string    `json:"ownerAgentId,omitempty"`
	Children     []Session `json:"children,omitempty"`
	// HasUnread 是会话级未读标记（服务端游标判定）；false 也输出，前端据此清除未读点。
	HasUnread bool `json:"hasUnread"`
}

// Service 是 chat 可见的会话端口。
type Service interface {
	Get(ctx context.Context, id string) (Session, error)
	List(ctx context.Context) ([]Session, error)
	Tree(ctx context.Context) ([]Session, error)
	Create(ctx context.Context, parentID, title string) (Session, error)
	Rename(ctx context.Context, id, title string) (Session, error)
	// DescendantIDs 返回 id 及全部后代的 id；必须防环并限制深度。
	DescendantIDs(ctx context.Context, id string, maxDepth int) ([]string, error)
}

// DraftService 是可选的懒创建能力；sessions 实现，chat 在首条写入前物化。
type DraftService interface {
	CreateDraft(ctx context.Context, parentID, title string) (Session, error)
	MaterializeDraft(ctx context.Context, id string) (Session, bool, error)
	IsDraft(ctx context.Context, id string) bool
}

// ChildCreation describes a child session whose owner is known before it is
// exposed. OwnerAgentID accepts the same built-in and team-scoped identities as
// the normal session owner operation.
type ChildCreation struct {
	Title        string
	OwnerAgentID string
}

// AtomicChildCreator creates child sessions/specs and the caller's related
// records in one store transaction. The caller must defer external events and
// projections until the method returns successfully.
type AtomicChildCreator interface {
	CreateChildrenWith(ctx context.Context, parentID string, children []ChildCreation,
		write func(*sql.Tx, []Session) error) ([]Session, error)
}

// UnreadSource 提供会话级未读投影（chat 实现，sessions 列表/树读取）。
// 返回值是"有未读的会话 id"集合；不含在集合里的会话视为已读。
type UnreadSource interface {
	UnreadSessionIDs(ctx context.Context) (map[string]bool, error)
}
