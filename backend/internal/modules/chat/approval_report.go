package chat

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"simo/internal/core/eventlog"
)

// appendApprovalReport 把审批结果接回会话；幂等（同一 approval 只一条消息）。
func (m *Module) appendApprovalReport(ctx context.Context, approval Approval, status, result string) {
	sessionID := strings.TrimSpace(approval.SessionID)
	if sessionID == "" {
		sessionID = defaultSessionID
	}
	reportID := "msg-report-" + approval.ID
	text := approvalReportText(approval, status, result)
	msg := Message{
		ID:          reportID,
		SessionID:   sessionID,
		Role:        RoleAgent,
		Text:        text,
		At:          time.Now().UnixMilli(),
		Status:      StatusDone,
		Attachments: []Attachment{},
		Tool:        approval.Tool,
		ApprovalID:  approval.ID,
		Category:    CategoryProgress,
		SessionPath: m.sessionPath(ctx, sessionID),
		AgentID:     m.sessionOwnerAgentID(ctx, sessionID),
	}
	alreadyReported := errors.New("approval already reported")
	write := func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO messages(
			id, session_id, role, text, at, status, task_id, workflow_id, tool, approval_id, category)
			VALUES (?, ?, ?, ?, ?, ?, '', '', ?, ?, ?)`,
			msg.ID, msg.SessionID, msg.Role, msg.Text, msg.At, msg.Status, msg.Tool, msg.ApprovalID, msg.Category)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return alreadyReported
		}
		return nil
	}
	var err error
	if m.events == nil {
		err = m.store.Write(ctx, write)
	} else {
		_, err = m.events.AppendWith(ctx, []eventlog.Entry{{Type: eventlog.TypeMessageCreated, Payload: msg}}, write)
	}
	if err != nil && !errors.Is(err, alreadyReported) && m.log != nil {
		m.log.Warn("审批回报未能持久保存，请核对审批记录", "approvalId", approval.ID)
	}
}

// A retry of the same local decision can repair a missing notification. Never
// infer completion from the decision alone: the worker may still be running.
func (m *Module) repairApprovalReport(ctx context.Context, approval Approval) {
	var result string
	err := m.store.QueryRow(ctx, `SELECT result FROM approvals WHERE id=? AND session_id=? AND dispatch_state='done'
	AND NOT EXISTS(SELECT 1 FROM messages WHERE id=?)`, approval.ID, approval.SessionID, "msg-report-"+approval.ID).Scan(&result)
	if err == nil {
		m.appendApprovalReport(ctx, approval, approval.Status, result)
	}
}

func approvalReportText(approval Approval, status, result string) string {
	result = strings.TrimSpace(result)
	if status == "denied" {
		return "已拒绝该工具调用，未执行：" + approval.Tool
	}
	lower := strings.ToLower(result)
	if strings.HasPrefix(lower, "error:") {
		return "审批已通过，但工具执行失败：\n" + result
	}
	var b strings.Builder
	b.WriteString("审批已通过，工具已执行（" + approval.Tool + "）。")
	if result != "" {
		b.WriteString("\n结果：")
		b.WriteString(result)
	}
	return b.String()
}
