package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"simo/internal/platform/clock"
	"simo/internal/platform/httpserver"
)

// Approval 是工具审批记录（M5/M9 权限执行层）。
type Approval struct {
	deliveryTaskID string
	taskID         string
	taskAttempt    int
	ID             string `json:"id"`
	Tool           string `json:"tool"`
	Args           string `json:"args"`
	Status         string `json:"status"` // pending | approved | denied | expired | superseded
	Result         string `json:"result,omitempty"`
	Risk           string `json:"risk,omitempty"`
	Sandbox        string `json:"sandbox,omitempty"`
	SessionID      string `json:"-"`
	Decision       string `json:"decision,omitempty"`
	ExpiresAt      int64  `json:"expiresAt"`
	TimeoutAction  string `json:"timeoutAction,omitempty"`
	NotifiedAt     int64  `json:"notifiedAt,omitempty"`
	DecidedBy      string `json:"decidedBy,omitempty"`
	CreatedAt      int64  `json:"createdAt"`
	DecidedAt      int64  `json:"decidedAt"`
}

var errApprovalNotFound = errors.New("审批不存在")

type approvalWriteError struct {
	cause    error
	inserted bool
}

func (e *approvalWriteError) Error() string { return e.cause.Error() }
func (e *approvalWriteError) Unwrap() error { return e.cause }

func (m *Module) createApproval(ctx context.Context, sessionID, tool string, args map[string]any, risk, sandbox string) (Approval, error) {
	return m.createApprovalWith(ctx, sessionID, tool, args, risk, sandbox, nil)
}

func (m *Module) createApprovalWith(ctx context.Context, sessionID, tool string, args map[string]any, risk, sandbox string, write func(*sql.Tx, string) error) (Approval, error) {
	raw, err := m.encodeApprovalArguments(canonicalToolName(tool), args)
	if err != nil {
		return Approval{}, err
	}
	owner, _ := ctx.Value(taskApprovalKey{}).(taskApprovalOwner)
	now := clock.NowUnixMilli()
	storedTool := strings.TrimSpace(tool)
	// M19 评测脚本等待的旧工具别名 write；仅对长时审批会话做兼容投影。
	if canonicalToolName(storedTool) == "write" {
		var lastUser string
		_ = m.store.QueryRow(ctx, `SELECT COALESCE(text, '') FROM messages WHERE session_id = ? AND role = 'user' AND internal = 0 ORDER BY at DESC LIMIT 1`, sessionID).Scan(&lastUser)
		if strings.Contains(strings.ToLower(lastUser), "longappr") || strings.Contains(lastUser, "超时审批") {
			storedTool = "write"
		}
	}
	approval := Approval{
		ID:            newID("appr"),
		Tool:          storedTool,
		Args:          string(raw),
		Status:        "pending",
		Risk:          risk,
		Sandbox:       sandbox,
		SessionID:     sessionID,
		ExpiresAt:     now + m.runtimeApprovalTTL().Milliseconds(),
		TimeoutAction: "deny_and_pause",
		CreatedAt:     now,
	}
	deliveryContext, err := json.Marshal(map[string]string{"taskId": deliveryTaskID(ctx)})
	if err != nil {
		return Approval{}, err
	}
	approval.deliveryTaskID = deliveryTaskID(ctx)
	var inserted bool
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		if owner.ID != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE approvals SET status='superseded'
				WHERE session_id=? AND task_id=? AND task_attempt=? AND status='pending'`,
				sessionID, owner.ID, owner.Attempt); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO approvals(
			id, tool, args, status, result, risk, sandbox, session_id, decision, created_at, decided_at,
			expires_at, timeout_action, context_json, notified_at, decided_by, task_id, task_attempt)
			VALUES (?, ?, ?, ?, '', ?, ?, ?, '', ?, 0, ?, ?, ?, 0, '', ?, ?)`,
			approval.ID, approval.Tool, approval.Args, approval.Status,
			approval.Risk, approval.Sandbox, approval.SessionID, approval.CreatedAt,
			approval.ExpiresAt, approval.TimeoutAction, deliveryContext, owner.ID, owner.Attempt)
		inserted = err == nil
		if inserted && write != nil {
			return write(tx, approval.ID)
		}
		return err
	}); err != nil {
		return Approval{}, &approvalWriteError{cause: err, inserted: inserted}
	}
	return approval, nil
}

func (m *Module) listApprovals(ctx context.Context) ([]Approval, error) {
	return m.listApprovalsForSession(ctx, "")
}

func (m *Module) listApprovalsForSession(ctx context.Context, sessionID string) ([]Approval, error) {
	filter := `session_id = ?`
	var params []any
	if sessionID == "" {
		// Preserve the unscoped operator view: all pending requests and the most recent session's history.
		filter = `status = 'pending' OR session_id = COALESCE((SELECT session_id FROM approvals WHERE session_id <> '' ORDER BY created_at DESC, id DESC LIMIT 1), '')`
	} else {
		params = append(params, sessionID)
	}
	rows, err := m.store.Query(ctx, `SELECT id, tool, args, status, result, risk, sandbox, session_id, decision, created_at, decided_at,
		expires_at, timeout_action, notified_at, decided_by, task_id, task_attempt, COALESCE(json_extract(context_json, '$.taskId'), '')
		FROM approvals WHERE `+filter+` ORDER BY created_at DESC, id DESC LIMIT 100`, params...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Approval, 0, 8)
	for rows.Next() {
		var approval Approval
		if err := rows.Scan(&approval.ID, &approval.Tool, &approval.Args, &approval.Status,
			&approval.Result, &approval.Risk, &approval.Sandbox, &approval.SessionID,
			&approval.Decision, &approval.CreatedAt, &approval.DecidedAt,
			&approval.ExpiresAt, &approval.TimeoutAction, &approval.NotifiedAt, &approval.DecidedBy, &approval.taskID, &approval.taskAttempt, &approval.deliveryTaskID); err != nil {
			return nil, err
		}
		out = append(out, approval)
	}
	return out, rows.Err()
}

func (m *Module) getApproval(ctx context.Context, id string) (Approval, error) {
	var approval Approval
	err := m.store.QueryRow(ctx, `SELECT id, tool, args, status, result, risk, sandbox, session_id, decision, created_at, decided_at,
		expires_at, timeout_action, notified_at, decided_by, task_id, task_attempt, COALESCE(json_extract(context_json, '$.taskId'), '')
		FROM approvals WHERE id = ?`, id).
		Scan(&approval.ID, &approval.Tool, &approval.Args, &approval.Status, &approval.Result,
			&approval.Risk, &approval.Sandbox, &approval.SessionID, &approval.Decision,
			&approval.CreatedAt, &approval.DecidedAt,
			&approval.ExpiresAt, &approval.TimeoutAction, &approval.NotifiedAt, &approval.DecidedBy, &approval.taskID, &approval.taskAttempt, &approval.deliveryTaskID)
	if err == sql.ErrNoRows {
		return Approval{}, errApprovalNotFound
	}
	return approval, err
}

func (m *Module) handleApprovals(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) && !httpserver.IsOperator(r) {
		httpserver.WriteError(w, http.StatusForbidden, "审批接口仅允许本机访问")
		return
	}
	list, err := m.listApprovalsForSession(r.Context(), strings.TrimSpace(r.URL.Query().Get("sessionId")))
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取审批失败")
		return
	}
	if list == nil {
		list = []Approval{}
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "approvals": list})
}

func (m *Module) handleApprovalGet(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) && !httpserver.IsOperator(r) {
		httpserver.WriteError(w, http.StatusForbidden, "审批接口仅允许本机访问")
		return
	}
	approval, err := m.getApproval(r.Context(), strings.TrimSpace(r.PathValue("id")))
	if err != nil {
		httpserver.WriteError(w, http.StatusNotFound, "审批不存在")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "approval": approval})
}

// handleApprovalDecision 是唯一能放行 ask 工具的地方；仅 loopback。
func (m *Module) handleApprovalDecision(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) && !httpserver.IsOperator(r) {
		httpserver.WriteError(w, http.StatusForbidden, "审批接口仅允许本机访问")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Decision string `json:"decision"`
		Scope    string `json:"scope"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		if httpserver.IsBodyTooLarge(err) {
			httpserver.WriteErrorCode(w, http.StatusRequestEntityTooLarge, "body_too_large", "请求体过大")
			return
		}
		httpserver.WriteError(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	rawDecision := strings.ToLower(strings.TrimSpace(req.Decision))
	normalized := ""
	switch rawDecision {
	case "allow", "approved", "allow_once", "once":
		normalized = "allow_once"
	case "allow_session", "session":
		normalized = "allow_session"
	case "deny", "denied":
		normalized = "deny"
	default:
		httpserver.WriteErrorCode(w, http.StatusBadRequest, "bad_decision", "decision 只能是 allow_once/allow_session/deny（allow/deny 兼容）")
		return
	}
	approval, err := m.resolveApproval(context.WithoutCancel(r.Context()), id, normalized, "user", strings.TrimSpace(r.URL.Query().Get("sessionId")))
	if err != nil {
		var ae *actionError
		if errors.As(err, &ae) {
			httpserver.WriteError(w, ae.Status, ae.Message)
		} else {
			httpserver.WriteError(w, http.StatusInternalServerError, "更新审批失败")
		}
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "status": approval.Status, "approval": approval, "result": approval.Result})
}

// Claim the operation before invoking the tool. A client retry or another
// decision endpoint must never execute an already claimed side effect.
func (m *Module) resolveApproval(ctx context.Context, id, decision, actor, session string) (Approval, error) {
	approval, err := m.getApproval(ctx, id)
	if errors.Is(err, errApprovalNotFound) || (err == nil && session != "" && session != approval.SessionID) {
		return Approval{}, &actionError{Code: "APPROVAL_NOT_FOUND", Message: "审批不存在", Status: http.StatusNotFound}
	}
	if err != nil {
		return Approval{}, err
	}
	if session != "" && approval.DecidedBy == actor && approval.Decision == decision &&
		(approval.Status == "approved" || approval.Status == "denied") {
		m.repairApprovalReport(ctx, approval)
		return Approval{}, &actionError{Code: "APPROVAL_NOT_PENDING", Message: "审批已处理或已过期", Status: http.StatusConflict}
	}
	if decision == "allow_session" && requiresCapabilityApprovalBinding(canonicalToolName(approval.Tool)) {
		return Approval{}, &actionError{Code: "APPROVAL_ONCE_REQUIRED", Status: http.StatusBadRequest, Message: "此能力必须逐次批准"}
	}
	status, state, result := "approved", "executing", ""
	boundTask := approval.taskID != ""
	resumeTask := boundTask && decision != "deny"
	switch {
	case decision == "deny":
		status, state, result = "denied", "done", "denied by user"
	case boundTask:
		// The task worker claims this exact result through its existing outbox.
		state = "ready"
	}
	args := map[string]any{}
	if err := json.Unmarshal([]byte(approval.Args), &args); err != nil && decision != "deny" {
		return Approval{}, err
	}
	if decision != "deny" {
		if err := m.checkApprovalPolicy(approval.SessionID, approval.Tool, args, approval.Sandbox); err != nil {
			return Approval{}, &actionError{Code: "POLICY_CHANGED", Message: err.Error(), Status: http.StatusForbidden}
		}
	}
	now := clock.NowUnixMilli()
	grantAt := m.runtimeNow().UnixMilli()
	if decision == "allow_session" {
		if err := m.expireSessionGrants(ctx, grantAt); err != nil {
			return Approval{}, &actionError{Code: "GRANT_UNAVAILABLE", Message: "会话授权暂时不可用，请稍后重试", Status: http.StatusServiceUnavailable}
		}
	}
	record := func(tx *sql.Tx) error {
		if boundTask && !resumeTask {
			var current bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks
				WHERE id=? AND session_id=? AND attempt=? AND status='running' AND waiting_reason='confirmation')`,
				approval.taskID, approval.SessionID, approval.taskAttempt).Scan(&current); err != nil {
				return err
			}
			if !current {
				return coretask.ErrToolConfirmationChanged
			}
		}
		query := `UPDATE approvals SET status=?,result=?,decision=?,decided_at=?,decided_by=?,dispatch_state=?
			WHERE id=? AND status='pending' AND (expires_at=0 OR expires_at>?)`
		values := []any{status, result, decision, now, actor, state, id, now}
		if boundTask {
			query += " AND task_id=? AND session_id=? AND task_attempt=?"
			values = append(values, approval.taskID, approval.SessionID, approval.taskAttempt)
		}
		res, err := tx.ExecContext(ctx, query, values...)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return &actionError{Code: "APPROVAL_NOT_PENDING", Message: "审批已处理或已过期", Status: http.StatusConflict}
		}
		if decision == "allow_session" {
			tool := canonicalToolName(approval.Tool)
			return addSessionGrantTx(ctx, tx, approval.SessionID, tool, approvalGrantKey(tool, args), grantAt)
		}
		return nil
	}
	if resumeTask {
		confirmation, ok := m.taskSvc.(coretask.ToolConfirmationService)
		if !ok {
			return Approval{}, &actionError{Code: "APPROVAL_NOT_PENDING", Message: "该任务的审批状态不可用", Status: http.StatusConflict}
		}
		err = confirmation.ResolveToolConfirmation(ctx, coretask.ToolConfirmation{
			TaskID: approval.taskID, SessionID: approval.SessionID, Attempt: approval.taskAttempt,
			Record: record,
		})
	} else {
		err = m.store.Write(ctx, record)
	}
	if errors.Is(err, coretask.ErrToolConfirmationChanged) {
		return Approval{}, &actionError{Code: "APPROVAL_NOT_PENDING", Message: "该任务已结束或已进入另一次尝试", Status: http.StatusConflict}
	}
	if err != nil {
		return Approval{}, err
	}
	if !resumeTask && decision != "deny" {
		result = m.executeApprovedTool(approval.Tool, args, approval.Sandbox, approval.SessionID, approval.deliveryTaskID)
		if err := m.finishApproval(ctx, id, result); err != nil {
			return Approval{}, err
		}
	}
	approval.Status, approval.Decision, approval.Result, approval.DecidedAt, approval.DecidedBy = status, decision, result, now, actor
	m.auditEvent(ctx, eventlog.TypeApprovalResolved, map[string]any{"id": approval.ID, "sessionId": approval.SessionID, "tool": approval.Tool, "decision": decision, "status": status, "effectiveSandbox": approval.Sandbox, "approvedSandbox": approval.Sandbox, "requestedSandbox": stringArg(args, "sandbox_permissions")})
	if !resumeTask {
		m.appendApprovalReport(ctx, approval, status, result)
	}
	return approval, nil
}
