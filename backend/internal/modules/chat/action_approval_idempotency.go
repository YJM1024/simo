package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"time"

	coreaction "simo/internal/core/action"
	"simo/internal/core/eventlog"
	"simo/internal/platform/clock"
	"simo/internal/platform/httpserver"
)

func migrateActionApprovalReceipts(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS action_approval_receipts (
		request_key TEXT PRIMARY KEY, request_hash TEXT NOT NULL,
		approval_id TEXT UNIQUE, response_status INTEGER NOT NULL DEFAULT 0, response_json TEXT NOT NULL DEFAULT ''
	)`)
	return err
}

var errActionApprovalReceiptExists = errors.New("action approval receipt already exists")

const workflowUnavailableMessage = "工作流不可用"

type approvalActionKey struct {
	key, fingerprint  string
	reopenCompleted   bool
	reopenUnavailable bool
	view              bool
}

type approvalReplay int

const (
	approvalReceiptMissing approvalReplay = iota
	approvalReceiptWritten
	approvalReceiptUnavailable
	approvalRequiresNewDecision
)

func insertActionApprovalReceipt(ctx context.Context, tx *sql.Tx, request approvalActionKey, approvalID any) error {
	result, err := tx.ExecContext(ctx, `INSERT INTO action_approval_receipts(request_key,request_hash,approval_id)
		VALUES(?,?,?) ON CONFLICT(request_key) DO UPDATE SET approval_id=excluded.approval_id,response_status=0,response_json=''
		WHERE action_approval_receipts.request_hash=excluded.request_hash
		AND ((? AND ((action_approval_receipts.approval_id IS NULL AND action_approval_receipts.response_status BETWEEN 200 AND 299)
		OR EXISTS(SELECT 1 FROM approvals a WHERE a.id=action_approval_receipts.approval_id
		AND a.status='approved' AND a.dispatch_state='done' AND json_valid(a.result))))
		OR (? AND ((action_approval_receipts.approval_id IS NULL AND action_approval_receipts.response_status=501)
		OR EXISTS(SELECT 1 FROM approvals a WHERE a.id=action_approval_receipts.approval_id
		AND a.status='approved' AND a.dispatch_state='done' AND a.result=?))))`,
		request.key, request.fingerprint, approvalID, request.reopenCompleted, request.reopenUnavailable, "Error: "+workflowUnavailableMessage)
	if err != nil {
		return err
	}
	written, err := result.RowsAffected()
	if err == nil && written == 0 {
		return errActionApprovalReceiptExists
	}
	return err
}

func normalizeApprovalActionArgs(name, sessionID string, args map[string]any) map[string]any {
	input := make(map[string]any, len(args))
	maps.Copy(input, args)
	for _, field := range []string{"idempotencyKey", "_positional", "source", "session", "dryRun", "dry_run"} {
		delete(input, field)
	}
	if (name == "workflow.start" || name == "task.create") && stringArg(input, "id") == sessionID {
		delete(input, "id")
	}
	if name == "workflow.start" {
		input["sessionId"] = sessionID
	}
	if name == "task.resume" {
		if id := actionTaskID(input); id != "" {
			input["id"] = id
			delete(input, "taskId")
		}
	}
	return input
}

func keyedApprovalIdentity(name string, input map[string]any) map[string]any {
	identity := maps.Clone(input)
	if name == "workflow.start" {
		if raw, ok := identity["plan"].(string); ok {
			var plan map[string]any
			if json.Unmarshal([]byte(raw), &plan) == nil && plan != nil {
				identity["plan"] = plan
			}
		}
	}
	return identity
}

func (m *Module) executeKeyedApprovalAction(w http.ResponseWriter, r *http.Request, def coreaction.Definition, sessionID string, args map[string]any, source any, view bool) bool {
	ctx := r.Context()
	settings := m.currentPermissions(sessionID)
	if settings.Approval == approvalNever {
		m.writePolicyDenial(w, r, def, sessionID)
		return false
	}
	input := normalizeApprovalActionArgs(def.Name, sessionID, args)
	identity := keyedApprovalIdentity(def.Name, input)
	explicit, explicitKey := args["idempotencyKey"]
	if explicitKey {
		identity["idempotencyKey"] = explicit
	}
	key, fingerprint, err := actionRequestIdentity(sessionID, def.Name, identity, settings)
	if err != nil {
		m.writeActionError(w, err)
		return false
	}
	request := approvalActionKey{
		key: key, fingerprint: fingerprint, reopenCompleted: !def.Idempotent && !explicitKey, view: view,
		reopenUnavailable: !explicitKey && def.Name == "workflow.start" && m.workflowService() != nil,
	}
	replay := m.replayKeyedApprovalAction(w, ctx, def, sessionID, source, request)
	switch replay {
	case approvalReceiptWritten:
		return false
	case approvalReceiptUnavailable:
		// The operation was never claimed by this request, so the view may
		// release its outer receipt and check the original approval again.
		return request.view
	}
	tool := coreaction.ToolName(def.Name)
	if replay != approvalRequiresNewDecision && (m.hasSessionGrant(ctx, sessionID, tool, input) ||
		(!reflect.DeepEqual(input, args) && m.hasSessionGrant(ctx, sessionID, tool, args))) {
		err := m.store.Write(ctx, func(tx *sql.Tx) error {
			return insertActionApprovalReceipt(ctx, tx, request, nil)
		})
		if err == nil {
			m.runClaimedGrantedAction(w, r, def, sessionID, input, source, key, settings)
			return false
		}
		return m.finishApprovalActionClaim(w, ctx, def, sessionID, source, request, err)
	}
	approval, err := m.createApprovalWith(ctx, sessionID, tool, input, def.Risk, settings.Sandbox, func(tx *sql.Tx, id string) error {
		return insertActionApprovalReceipt(ctx, tx, request, id)
	})
	if err != nil {
		return m.finishApprovalActionClaim(w, ctx, def, sessionID, source, request, err)
	}
	writeApprovalActionState(w, http.StatusConflict, "APPROVAL_REQUIRED", "该动作需要审批", def.Risk, approval.ID)
	return false
}

func (m *Module) finishApprovalActionClaim(w http.ResponseWriter, ctx context.Context, def coreaction.Definition, sessionID string, source any, request approvalActionKey, err error) bool {
	if errors.Is(err, errActionApprovalReceiptExists) {
		switch m.replayKeyedApprovalAction(w, ctx, def, sessionID, source, request) {
		case approvalReceiptWritten:
			return false
		case approvalReceiptUnavailable:
			return request.view
		}
	}
	message := "暂时无法保存审批，请用相同操作标识重试"
	var approvalErr *approvalWriteError
	if request.view && errors.As(err, &approvalErr) {
		message = "暂时无法保存审批，请在审批列表核对"
		if !approvalErr.inserted {
			writeApprovalActionState(w, http.StatusServiceUnavailable, "APPROVAL_UNAVAILABLE", "暂时无法保存审批，请稍后重试", def.Risk, "")
			return true
		}
	}
	writeApprovalActionState(w, http.StatusServiceUnavailable, "APPROVAL_UNAVAILABLE", message, def.Risk, "")
	return false
}

// A durable claim is held before a granted execution starts. Once a side
// effect may have run, a lost receipt never authorizes another execution.
func (m *Module) runClaimedGrantedAction(w http.ResponseWriter, r *http.Request, def coreaction.Definition, sessionID string, input map[string]any, source any, key string, settings permissionSettings) {
	response := httptest.NewRecorder()
	if err := m.checkApprovalPolicy(sessionID, coreaction.ToolName(def.Name), input, settings.Sandbox); err != nil {
		m.writeActionError(response, &actionError{Code: "POLICY_CHANGED", Message: err.Error(), Status: http.StatusForbidden})
	} else if data, err := m.executeAction(localDecisionContext(r), sessionID, def.Name, input); err != nil {
		m.writeActionError(response, err)
	} else {
		httpserver.WriteJSON(response, http.StatusOK, map[string]any{"ok": true, "action": def.Name, "data": data})
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE action_approval_receipts SET response_status=?,response_json=? WHERE request_key=? AND approval_id IS NULL AND response_status=0`, response.Code, response.Body.String(), key)
		if err != nil {
			return err
		}
		written, err := result.RowsAffected()
		if err == nil && written != 1 {
			return errors.New("action approval claim is unavailable")
		}
		return err
	}); err != nil {
		writeApprovalActionState(w, http.StatusServiceUnavailable, "APPROVAL_OUTCOME_UNVERIFIED", "动作结果尚未核实，请先检查实际状态", def.Risk, "")
		return
	}
	if response.Code == http.StatusOK {
		m.auditKeyedApprovalAction(ctx, def, sessionID, source, "", false, "")
	}
	writeApprovalActionReceipt(w, response.Code, response.Body.String())
}

func (m *Module) replayKeyedApprovalAction(w http.ResponseWriter, ctx context.Context, def coreaction.Definition, sessionID string, source any, request approvalActionKey) approvalReplay {
	var savedFingerprint, body string
	var approvalID, status, dispatch, result sql.NullString
	var expiresAt sql.NullInt64
	var responseStatus int
	err := m.store.QueryRow(ctx, `SELECT receipt.request_hash,receipt.approval_id,receipt.response_status,receipt.response_json,
		approval.status,approval.dispatch_state,approval.result,approval.expires_at FROM action_approval_receipts receipt
		LEFT JOIN approvals approval ON approval.id=receipt.approval_id AND approval.session_id=? WHERE receipt.request_key=?`, sessionID, request.key).
		Scan(&savedFingerprint, &approvalID, &responseStatus, &body, &status, &dispatch, &result, &expiresAt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return approvalReceiptMissing
	case err != nil:
		writeApprovalActionState(w, http.StatusServiceUnavailable, "APPROVAL_UNAVAILABLE", "暂时无法核对审批，请稍后重试", def.Risk, "")
		return approvalReceiptUnavailable
	case savedFingerprint != request.fingerprint:
		m.writeReplayedApprovalState(w, request.view, http.StatusConflict, "ACTION_REQUEST_CONFLICT", "此操作标识已用于其他参数", def.Risk, "")
	case request.reopenCompleted && ((!approvalID.Valid && responseStatus >= 200 && responseStatus < 300) ||
		(status.String == "approved" && dispatch.String == "done" && json.Valid([]byte(result.String)))):
		return approvalReceiptMissing
	case request.reopenUnavailable && ((!approvalID.Valid && responseStatus == http.StatusNotImplemented) ||
		(status.String == "approved" && dispatch.String == "done" && result.String == "Error: "+workflowUnavailableMessage)):
		// The old service-unavailable outcome precedes all workflow writes.
		// An unnamed new attempt can request fresh approval, never inherit it.
		return approvalRequiresNewDecision
	case !approvalID.Valid && responseStatus != 0:
		if responseStatus == http.StatusOK {
			m.auditKeyedApprovalAction(ctx, def, sessionID, source, "", true, "")
		}
		writeApprovalActionReceipt(w, responseStatus, body)
	case !approvalID.Valid || !status.Valid || (status.String == "approved" && dispatch.String != "done"):
		m.writeReplayedApprovalState(w, request.view, http.StatusServiceUnavailable, "APPROVAL_OUTCOME_UNVERIFIED", "动作结果尚未核实，请先检查实际状态", def.Risk, approvalID.String)
	case status.String == "expired" || (status.String == "pending" && expiresAt.Int64 > 0 && expiresAt.Int64 <= clock.NowUnixMilli()):
		m.auditKeyedApprovalAction(ctx, def, sessionID, source, approvalID.String, true, "APPROVAL_EXPIRED")
		m.writeReplayedApprovalState(w, request.view, http.StatusForbidden, "APPROVAL_EXPIRED", "该次审批已过期", def.Risk, approvalID.String)
	case status.String == "pending":
		writeApprovalActionState(w, http.StatusConflict, "APPROVAL_REQUIRED", "该动作需要审批", def.Risk, approvalID.String)
	case status.String != "approved":
		m.auditKeyedApprovalAction(ctx, def, sessionID, source, approvalID.String, true, "DENIED")
		m.writeReplayedApprovalState(w, request.view, http.StatusForbidden, "DENIED", "该次审批结束，动作未获准执行", def.Risk, approvalID.String)
	case !json.Valid([]byte(result.String)):
		m.writeReplayedApprovalState(w, request.view, http.StatusInternalServerError, "ACTION_EXECUTION_FAILED", "已批准的动作执行失败，请查看审批回执", def.Risk, approvalID.String)
	default:
		m.auditKeyedApprovalAction(ctx, def, sessionID, source, approvalID.String, true, "")
		httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "action": def.Name, "data": json.RawMessage(result.String)})
	}
	return approvalReceiptWritten
}

func (m *Module) writeReplayedApprovalState(w http.ResponseWriter, fromView bool, status int, code, message, risk, id string) {
	if !fromView {
		writeApprovalActionState(w, status, code, message, risk, id)
		return
	}
	switch code {
	case "ACTION_REQUEST_CONFLICT":
		code = "VIEW_REQUEST_CONFLICT"
	case "APPROVAL_OUTCOME_UNVERIFIED":
		code, status = "VIEW_ACTION_PENDING", http.StatusConflict
	case "APPROVAL_EXPIRED", "DENIED":
		code, message = "VIEW_APPROVAL_CLOSED", "该次审批已结束，动作未获准执行"
	case "ACTION_EXECUTION_FAILED":
		code, status = "VIEW_ACTION_FAILED", http.StatusConflict
	}
	m.writeViewError(w, newViewError(code, message, status))
}

func (m *Module) auditKeyedApprovalAction(ctx context.Context, def coreaction.Definition, sessionID string, source any, approvalID string, replay bool, denialReason string) {
	payload := map[string]any{
		"action": def.Name, "sessionId": sessionID, "risk": def.Risk, "source": source, "approvalId": approvalID, "replay": replay, "decision": "allow",
	}
	if denialReason != "" {
		payload["decision"], payload["reason"] = "deny", denialReason
	}
	m.auditEvent(ctx, eventlog.TypeActionExecuted, payload)
}

func writeApprovalActionState(w http.ResponseWriter, status int, code, message, risk, id string) {
	err := map[string]any{"code": code, "message": message, "risk": risk}
	if id != "" {
		err["approvalId"] = id
	}
	httpserver.WriteJSON(w, status, map[string]any{"ok": false, "error": err})
}

func writeApprovalActionReceipt(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}
