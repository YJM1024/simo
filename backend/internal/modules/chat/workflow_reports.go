package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"simo/internal/core/eventlog"
)

// consumeTaskReports 把任务编排的逐任务汇报写成普通 agent 消息（M10）。
func (m *Module) consumeTaskReports(ch <-chan eventlog.Event) {
	defer m.eventWG.Done()
	ctx := context.Background()
	for ev := range ch {
		if ev.Type != eventlog.TypeTaskReport {
			continue
		}
		var payload struct {
			ReportID   string `json:"reportId"`
			TaskID     string `json:"taskId"`
			WorkflowID string `json:"workflowId"`
			SessionID  string `json:"sessionId"`
			Title      string `json:"title"`
			Text       string `json:"text"`
			Status     string `json:"status"`
		}
		if err := json.Unmarshal(ev.Payload, &payload); err != nil {
			continue
		}
		if strings.TrimSpace(payload.ReportID) == "" || strings.TrimSpace(payload.SessionID) == "" ||
			strings.TrimSpace(payload.Text) == "" {
			continue
		}
		msg := Message{
			ID:           payload.ReportID,
			SessionID:    payload.SessionID,
			SessionTitle: m.sessionTitle(ctx, payload.SessionID),
			Role:         RoleAgent,
			Text:         payload.Text,
			At:           time.Now().UnixMilli(),
			Status:       StatusDone,
			Attachments:  []Attachment{},
			TaskID:       payload.TaskID,
			WorkflowID:   payload.WorkflowID,
			Category:     CategoryProgress,
			SessionPath:  m.sessionPath(ctx, payload.SessionID),
			AgentID:      m.sessionOwnerAgentID(ctx, payload.SessionID),
		}
		if err := m.publishTaskReport(ctx, msg); err != nil {
			m.log.Warn("保存任务汇报失败", "reportId", msg.ID, "err", err)
		}
	}
}

var errTaskReportAlreadyExists = errors.New("task report already exists")

func (m *Module) publishTaskReport(ctx context.Context, msg Message) error {
	write := func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO messages(
			id, session_id, role, text, at, status, task_id, workflow_id, tool, approval_id, category)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', '', ?) ON CONFLICT(id) DO NOTHING`,
			msg.ID, msg.SessionID, msg.Role, msg.Text, msg.At, msg.Status, msg.TaskID, msg.WorkflowID, msg.Category)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err == nil && n == 0 {
			return errTaskReportAlreadyExists
		}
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
	if errors.Is(err, errTaskReportAlreadyExists) {
		return nil
	}
	return err
}
