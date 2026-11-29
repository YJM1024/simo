package chat

import (
	"context"
	"database/sql"
	"fmt"
)

func migrateScheduleDelivery(ctx context.Context, tx *sql.Tx) error {
	for _, statement := range []string{
		`CREATE TABLE IF NOT EXISTS schedule_receipts (
			schedule_id TEXT NOT NULL REFERENCES schedules(id) ON DELETE CASCADE,
			due_at INTEGER NOT NULL,
			run_at INTEGER NOT NULL,
			message_id TEXT NOT NULL UNIQUE,
			session_id TEXT NOT NULL,
			text TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			pause INTEGER NOT NULL DEFAULT 0,
			published INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'failed',
			PRIMARY KEY (schedule_id, due_at)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_schedule_receipts_pending
			ON schedule_receipts(created_at, message_id) WHERE published=0`,
		`CREATE TABLE IF NOT EXISTS schedule_run_intents (
			schedule_id TEXT NOT NULL REFERENCES schedules(id) ON DELETE CASCADE,
			due_at INTEGER NOT NULL,
			run_at INTEGER NOT NULL,
			worker_id TEXT NOT NULL,
			PRIMARY KEY (schedule_id, due_at),
			FOREIGN KEY (schedule_id, due_at) REFERENCES schedule_fires(schedule_id, due_at) ON DELETE CASCADE
		)`,
		// Only the last running invocation in the old schema can be matched
		// to an accepted claim. Completed historical fires stay untouched.
		`INSERT INTO schedule_run_intents (schedule_id,due_at,run_at,worker_id)
			SELECT s.id, f.due_at, s.last_run_at, ''
			FROM schedules s JOIN schedule_fires f ON f.rowid=(
				SELECT candidate.rowid FROM schedule_fires candidate
				WHERE candidate.schedule_id=s.id AND candidate.created_at<=s.last_run_at
				ORDER BY candidate.created_at DESC, candidate.rowid DESC LIMIT 1
			)
			WHERE s.last_status='running' AND s.last_run_at>0 AND s.run_count>0`,
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

func (m *Module) scheduleWorkerID() string {
	m.scheduleReceipts.workerOnce.Do(func() {
		m.scheduleReceipts.workerID = newID("schedule-worker")
	})
	return m.scheduleReceipts.workerID
}

func (m *Module) recoverScheduleIntents(ctx context.Context) {
	rows, err := m.store.Query(ctx, `SELECT intent.schedule_id,intent.due_at,intent.run_at,s.session_id,s.title
		FROM schedule_run_intents intent JOIN schedules s ON s.id=intent.schedule_id
		WHERE intent.worker_id<>? ORDER BY intent.run_at LIMIT 100`, m.scheduleWorkerID())
	if err != nil {
		return
	}
	var unfinished []scheduleReceipt
	for rows.Next() {
		var receipt scheduleReceipt
		var title string
		if err := rows.Scan(&receipt.scheduleID, &receipt.dueAt, &receipt.runAt, &receipt.sessionID, &title); err == nil {
			receipt.text = fmt.Sprintf("服务中断：定时任务「%s」已领取，实际结果未确认。系统不会自动重复投递，请核对会话中的记录。", title)
			unfinished = append(unfinished, receipt)
		}
	}
	_ = rows.Close()
	for _, receipt := range unfinished {
		receipt.messageID = newID("msg")
		receipt.createdAt = m.scheduleClock().Now().UnixMilli()
		receipt.status = "interrupted"
		receipt.recovered = true
		if _, err := m.stageScheduleReceipt(ctx, receipt); err != nil {
			m.log.Warn("恢复已领取的定时投递失败，将等待重试", "scheduleId", receipt.scheduleID, "err", err)
		}
	}
}

func deleteScheduleIntent(ctx context.Context, tx *sql.Tx, receipt scheduleReceipt) (int64, error) {
	result, err := tx.ExecContext(ctx, `DELETE FROM schedule_run_intents WHERE schedule_id=? AND due_at=? AND run_at=?`,
		receipt.scheduleID, receipt.dueAt, receipt.runAt)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (m *Module) finishScheduleRun(ctx context.Context, receipt scheduleReceipt) error {
	return m.store.Write(ctx, func(tx *sql.Tx) error {
		pending, err := deleteScheduleIntent(ctx, tx, receipt)
		if err != nil || pending == 0 {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE schedules SET last_status = ?, updated_at = ?
			WHERE id = ? AND last_run_at = ?`, receipt.status, m.scheduleClock().Now().UnixMilli(), receipt.scheduleID, receipt.runAt)
		return err
	})
}
