package chat

import (
	"context"
	"database/sql"
	"fmt"

	"simo/internal/core/eventlog"
)

type turnAdmissionWrite func(context.Context, *sql.Tx, TurnRecord) error

// admitTurn commits the messages, route, idempotency receipt, and public
// creation events before any memory, workflow, or model work starts.
func (m *Module) admitTurn(ctx context.Context, turn TurnRecord, user, reply Message, reason string) error {
	return m.admitTurnWithWrite(ctx, turn, user, reply, reason, nil)
}

func (m *Module) admitTurnWithWrite(ctx context.Context, turn TurnRecord, user, reply Message, reason string, write turnAdmissionWrite) error {
	entries := make([]eventlog.Entry, 0, 4)
	if user.RoutedFrom != "" {
		entries = append(entries, eventlog.Entry{Type: eventlog.TypeMessageRouted, Payload: map[string]any{
			"fromSessionId": user.RoutedFrom, "toSessionId": user.SessionID, "userMessageId": user.ID, "reason": reason,
			"routedFrom": user.RoutedFrom, "routedTo": user.SessionID,
		}})
	}
	if !user.Internal {
		entries = append(entries, eventlog.Entry{Type: eventlog.TypeMessageCreated, Payload: user})
	}
	entries = append(entries, eventlog.Entry{Type: eventlog.TypeReplyCreated, Payload: map[string]any{
		"id": reply.ID, "sessionId": reply.SessionID, "role": reply.Role, "status": reply.Status,
		"category": reply.Category, "sessionPath": reply.SessionPath, "agentId": reply.AgentID,
	}}, eventlog.Entry{Type: eventlog.TypeMessageCreated, Payload: reply})

	durable, err := m.events.AppendWith(ctx, entries, func(tx *sql.Tx) error {
		if write != nil {
			if err := write(ctx, tx, turn); err != nil {
				return err
			}
		}
		if err := insertTurn(ctx, tx, turn); err != nil {
			return err
		}
		if !user.Internal {
			if err := insertMessage(ctx, tx, user); err != nil {
				return err
			}
			for _, att := range user.Attachments {
				if _, err := tx.ExecContext(ctx, `INSERT INTO message_attachments(id,message_id,upload_id,name,rel_path,mime,size,created_at) VALUES(?,?,?,?,?,?,?,?)`,
					newID("matt"), user.ID, att.ID, att.Name, att.RelPath, att.Mime, att.Size, att.CreatedAt); err != nil {
					return err
				}
			}
		}
		if err := insertMessage(ctx, tx, reply); err != nil {
			return err
		}
		if user.RoutedFrom != "" {
			for _, id := range []string{user.ID, reply.ID} {
				if _, err := tx.ExecContext(ctx, `INSERT INTO message_routes(message_id,from_session_id,to_session_id,reason,created_at) VALUES(?,?,?,?,?)`, id, user.RoutedFrom, user.SessionID, reason, turn.StartedAt); err != nil {
					return err
				}
			}
		}
		if id, ok := ctx.Value(clientMutationKey{}).(string); ok {
			result, err := tx.ExecContext(ctx, `UPDATE client_mutations SET message_id=?,updated_at=? WHERE id=? AND message_id=''`, user.ID, turn.StartedAt, id)
			if err != nil {
				return err
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				return fmt.Errorf("提交占位已过期: %s", id)
			}
		}
		return nil
	})
	if err != nil && len(durable) > 0 {
		m.log.Warn("回合已提交，事件可在重连时回放", "turn", turn.ID, "err", err)
		return nil
	}
	return err
}
