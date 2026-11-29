package chat

import (
	"context"
	"database/sql"
	"errors"
	"sync"

	"simo/internal/core/eventlog"
)

type scheduleReceipt struct {
	scheduleID string
	dueAt      int64
	runAt      int64
	messageID  string
	sessionID  string
	text       string
	createdAt  int64
	pause      bool
	status     string
	recovered  bool
}

type scheduleReceiptKey struct {
	scheduleID string
	dueAt      int64
}

// A failed outbox write stays here until the next scheduler tick can persist it.
// Only completed runs need a receipt, and each run has one pending entry.
type scheduleReceiptQueue struct {
	mu         sync.Mutex
	pending    map[scheduleReceiptKey]scheduleReceipt
	workerOnce sync.Once
	workerID   string
}

func (m *Module) schedulePauseWritePending(s Schedule) bool {
	m.scheduleReceipts.mu.Lock()
	defer m.scheduleReceipts.mu.Unlock()
	for _, receipt := range m.scheduleReceipts.pending {
		if receipt.scheduleID == s.ID && receipt.runAt == s.LastRunAt && receipt.pause {
			return true
		}
	}
	return false
}

func (m *Module) queueScheduleReceipt(s Schedule, due int64, text string, pause bool) {
	m.queueScheduleOutcome(scheduleReceipt{scheduleID: s.ID, dueAt: due, runAt: s.LastRunAt,
		messageID: newID("msg"), sessionID: s.SessionID, text: text, pause: pause, status: "failed",
		createdAt: m.scheduleClock().Now().UnixMilli()})
}

func (m *Module) queueScheduleOutcome(receipt scheduleReceipt) {
	ctx := context.Background()
	staged, err := m.persistScheduleOutcome(ctx, receipt)
	if err != nil {
		key := scheduleReceiptKey{receipt.scheduleID, receipt.dueAt}
		m.scheduleReceipts.mu.Lock()
		if m.scheduleReceipts.pending == nil {
			m.scheduleReceipts.pending = make(map[scheduleReceiptKey]scheduleReceipt)
		}
		if _, waiting := m.scheduleReceipts.pending[key]; !waiting {
			m.scheduleReceipts.pending[key] = receipt
		}
		m.scheduleReceipts.mu.Unlock()
		m.log.Warn("保存定时投递结果待重试", "scheduleId", receipt.scheduleID, "err", err)
		return
	}
	if staged {
		m.publishScheduleReceipt(ctx, receipt)
	}
}

func (m *Module) persistScheduleOutcome(ctx context.Context, receipt scheduleReceipt) (bool, error) {
	if receipt.text == "" {
		return false, m.finishScheduleRun(ctx, receipt)
	}
	return m.stageScheduleReceipt(ctx, receipt)
}

func (m *Module) stageScheduleReceipt(ctx context.Context, receipt scheduleReceipt) (bool, error) {
	var staged bool
	err := m.store.Write(ctx, func(tx *sql.Tx) error {
		pending, err := deleteScheduleIntent(ctx, tx, receipt)
		if err != nil || (receipt.recovered && pending == 0) {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO schedule_receipts(
			schedule_id,due_at,run_at,message_id,session_id,text,created_at,pause,status)
			SELECT ?,?,?,?,?,?,?,?,? FROM schedules WHERE id=? AND session_id=?
			ON CONFLICT(schedule_id,due_at) DO NOTHING`,
			receipt.scheduleID, receipt.dueAt, receipt.runAt, receipt.messageID, receipt.sessionID,
			receipt.text, receipt.createdAt, boolInt(receipt.pause), receipt.status, receipt.scheduleID, receipt.sessionID)
		if err != nil {
			return err
		}
		count, err := res.RowsAffected()
		staged = count == 1
		if err != nil || !staged || !receipt.pause {
			return err
		}
		// A pending approval still pauses future automated runs when the reply
		// or event journal needs a separate retry.
		_, err = tx.ExecContext(ctx, `UPDATE schedules SET enabled=0, next_run_at=0, updated_at=?
			WHERE id=? AND last_run_at=?`, receipt.createdAt, receipt.scheduleID, receipt.runAt)
		return err
	})
	return staged, err
}

func (m *Module) retryScheduleReceipts(ctx context.Context) {
	m.scheduleReceipts.mu.Lock()
	waiting := make([]scheduleReceipt, 0, len(m.scheduleReceipts.pending))
	for _, receipt := range m.scheduleReceipts.pending {
		waiting = append(waiting, receipt)
	}
	m.scheduleReceipts.mu.Unlock()
	for _, receipt := range waiting {
		if _, err := m.persistScheduleOutcome(ctx, receipt); err == nil {
			m.scheduleReceipts.mu.Lock()
			delete(m.scheduleReceipts.pending, scheduleReceiptKey{receipt.scheduleID, receipt.dueAt})
			m.scheduleReceipts.mu.Unlock()
		}
	}
	m.recoverScheduleIntents(ctx)
	rows, err := m.store.Query(ctx, `SELECT schedule_id,due_at,run_at,message_id,session_id,text,created_at,pause,status
		FROM schedule_receipts WHERE published=0 ORDER BY created_at, message_id LIMIT 100`)
	if err != nil {
		return
	}
	var receipts []scheduleReceipt
	for rows.Next() {
		var receipt scheduleReceipt
		if err := rows.Scan(&receipt.scheduleID, &receipt.dueAt, &receipt.runAt, &receipt.messageID,
			&receipt.sessionID, &receipt.text, &receipt.createdAt, &receipt.pause, &receipt.status); err == nil {
			receipts = append(receipts, receipt)
		}
	}
	_ = rows.Close()
	for _, receipt := range receipts {
		m.publishScheduleReceipt(ctx, receipt)
	}
}

var errScheduleReceiptPublished = errors.New("schedule receipt already published")

func (m *Module) publishScheduleReceipt(ctx context.Context, receipt scheduleReceipt) {
	msg := Message{ID: receipt.messageID, SessionID: receipt.sessionID, Role: RoleAgent, Text: receipt.text,
		At: receipt.createdAt, Status: StatusDone, Attachments: []Attachment{}, Category: CategoryProgress,
		SessionPath: m.sessionPath(ctx, receipt.sessionID), AgentID: m.sessionOwnerAgentID(ctx, receipt.sessionID)}
	write := func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE schedule_receipts SET published=1 WHERE message_id=? AND published=0`, msg.ID)
		if err != nil {
			return err
		}
		count, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if count == 0 {
			return errScheduleReceiptPublished
		}
		if err := insertMessage(ctx, tx, msg); err != nil {
			return err
		}
		now := m.scheduleClock().Now().UnixMilli()
		_, err = tx.ExecContext(ctx, `UPDATE schedules SET last_status = ?, updated_at = ?,
			enabled = CASE WHEN ? THEN 0 ELSE enabled END,
			next_run_at = CASE WHEN ? THEN 0 ELSE next_run_at END
			WHERE id = ? AND last_run_at = ?`, receipt.status, now, receipt.pause, receipt.pause, receipt.scheduleID, receipt.runAt)
		return err
	}
	var err error
	if m.events == nil {
		err = m.store.Write(ctx, write)
	} else {
		durable, commitErr := m.events.AppendWith(ctx, []eventlog.Entry{{Type: eventlog.TypeMessageCreated, Payload: msg}}, write)
		if len(durable) == 0 {
			err = commitErr
		}
	}
	if err != nil && !errors.Is(err, errScheduleReceiptPublished) {
		m.log.Warn("发布定时投递回执待重试", "scheduleId", receipt.scheduleID, "messageId", receipt.messageID, "err", err)
	}
}
