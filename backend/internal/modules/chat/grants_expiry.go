package chat

import (
	"context"
	"database/sql"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/platform/clock"
)

const defaultGrantLifetime = int64(24 * time.Hour / time.Millisecond)

func sessionGrantLifetime() int64 {
	raw := strings.TrimSpace(os.Getenv("SIMO_SESSION_GRANT_TTL_MS"))
	if raw == "" {
		return defaultGrantLifetime
	}
	ttl, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || ttl <= 0 || ttl > math.MaxInt64/int64(time.Millisecond) {
		return 0
	}
	return ttl
}

func addGrantDeadlines(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "ALTER TABLE approval_grants ADD COLUMN expires_at INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	// Existing grants start at their original approval time, never at upgrade.
	ttl := min(defaultGrantLifetime, sessionGrantLifetime())
	if _, err := tx.ExecContext(ctx, `UPDATE approval_grants SET expires_at=created_at+?
 WHERE typeof(created_at)='integer' AND created_at > 0 AND created_at <= ?`, ttl, clock.NowUnixMilli()); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "CREATE INDEX idx_approval_grants_expiry ON approval_grants(expires_at)")
	return err
}

// Enforce the deadline when reading. The maintenance sweep only removes stale
// grants and records their expiration. Failures roll both changes back together.
func (m *Module) expireSessionGrants(ctx context.Context, now int64) error {
	journal, ok := m.events.(interface {
		AppendPrepared(context.Context, func(*sql.Tx) ([]eventlog.Entry, error)) ([]eventlog.Event, error)
	})
	if !ok {
		return nil
	}
	var due bool
	if err := m.store.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM approval_grants WHERE expires_at<=?)", now).Scan(&due); err != nil || !due {
		return err
	}
	_, err := journal.AppendPrepared(ctx, func(tx *sql.Tx) ([]eventlog.Entry, error) {
		rows, err := tx.QueryContext(ctx, `DELETE FROM approval_grants WHERE expires_at<=? RETURNING id,session_id,tool,expires_at`, now)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var entries []eventlog.Entry
		for rows.Next() {
			var id, sessionID, tool string
			var deadline int64
			if err := rows.Scan(&id, &sessionID, &tool, &deadline); err != nil {
				return nil, err
			}
			entries = append(entries, eventlog.Entry{Type: eventlog.TypePermissionChange, Payload: map[string]any{
				"sessionId": sessionID, "tool": tool, "grantId": id, "action": "approval.grant_expired", "decision": "deny", "expiresAt": deadline,
			}})
		}
		return entries, rows.Err()
	})
	return err
}
