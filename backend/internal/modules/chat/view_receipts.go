package chat

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"simo/internal/core/action"
	"simo/internal/platform/clock"
	"simo/internal/platform/httpserver"
)

// Persist the claim before invoking the M20 action. A process interruption may
// leave an uncertain outcome; a replay must not execute that side effect again.
func (m *Module) runViewWriteOnce(w http.ResponseWriter, r *http.Request, sessionID, pageID, name string, args map[string]any, run func(http.ResponseWriter) bool) {
	encoded, err := json.Marshal(args)
	if err != nil {
		httpserver.WriteError(w, 400, "不可序列化的动作参数")
		return
	}
	digest := sha256.Sum256(encoded)
	argsHash := hex.EncodeToString(digest[:])
	requestHash := argsHash
	permissions := m.currentPermissions(sessionID)
	if def, ok := action.Find(name); ok && def.Risk == "R3" && stringArg(args, "idempotencyKey") != "" {
		_, scopeHash, err := actionRequestIdentity(sessionID, name, nil, permissions)
		if err != nil {
			m.writeActionError(w, err)
			return
		}
		requestHash += "." + scopeHash
	}
	source, _ := args["source"].(map[string]any)
	operation := stringArg(args, "idempotencyKey")
	if operation == "" {
		operation = argsHash
	}
	address, _ := json.Marshal([]string{pageID, stringArg(source, "blockId"), stringArg(source, "actionId"), name, operation})
	id := sha256.Sum256(address)
	key := hex.EncodeToString(id[:])
	var claimed bool
	var cachedStatus int
	var cachedBody, cachedHash string
	err = m.store.Write(r.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), `INSERT INTO view_action_receipts(id,page_id,request_hash,created_at) VALUES(?,?,?,?) ON CONFLICT(id) DO NOTHING`, key, pageID, requestHash, time.Now().UnixMilli())
		if err != nil {
			return err
		}
		count, err := res.RowsAffected()
		if err != nil {
			return err
		}
		claimed = count == 1
		if claimed {
			return nil
		}
		return tx.QueryRowContext(r.Context(), `SELECT request_hash,response_status,response_json FROM view_action_receipts WHERE id=?`, key).Scan(&cachedHash, &cachedStatus, &cachedBody)
	})
	if err != nil {
		httpserver.WriteError(w, 500, "无法核对视图动作")
		return
	}
	if !claimed {
		legacyR3 := requestHash != argsHash && cachedHash == argsHash
		switch {
		case cachedHash != requestHash && !legacyR3:
			m.writeViewError(w, newViewError("VIEW_REQUEST_CONFLICT", "此操作标识已用于其他参数", http.StatusConflict))
		case cachedStatus == 0:
			m.writeViewError(w, newViewError("VIEW_ACTION_PENDING", "操作已受理，请刷新查看结果", http.StatusConflict))
		default:
			if cachedStatus == http.StatusConflict && m.replayViewApproval(w, r, name, sessionID, permissions.Sandbox, cachedBody) {
				return
			}
			if legacyR3 && cachedStatus < 500 {
				m.writeViewError(w, newViewError("VIEW_APPROVAL_UNAVAILABLE", "历史动作缺少可核对的审批身份，请查看会话记录", http.StatusConflict))
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(cachedStatus)
			_, _ = w.Write([]byte(cachedBody))
		}
		return
	}
	reply := httptest.NewRecorder()
	discardReceipt := run(reply)
	body := reply.Body.String()
	// A disconnected browser cannot cancel recording an already completed action.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	err = m.store.Write(ctx, func(tx *sql.Tx) error {
		if reply.Code >= 400 && reply.Code < 500 {
			var response struct {
				Error struct {
					ApprovalID string `json:"approvalId"`
				} `json:"error"`
			}
			_ = json.Unmarshal(reply.Body.Bytes(), &response)
			discardReceipt = response.Error.ApprovalID == ""
		}
		if discardReceipt {
			_, err := tx.ExecContext(ctx, `DELETE FROM view_action_receipts WHERE id=?`, key)
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE view_action_receipts SET response_status=?,response_json=? WHERE id=?`, reply.Code, body, key)
		return err
	})
	if err != nil {
		httpserver.WriteError(w, 500, "动作已受理，结果保存失败，请先核对页面")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(reply.Code)
	_, _ = w.Write(reply.Body.Bytes())
}

// An approval has its own lifecycle. Reuse its recorded outcome rather than
// creating a second request or returning an obsolete prompt after a decision.
func (m *Module) replayViewApproval(w http.ResponseWriter, r *http.Request, name, owner, sandbox, body string) bool {
	var cached struct {
		Error struct {
			ApprovalID string `json:"approvalId"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(body), &cached) != nil || cached.Error.ApprovalID == "" {
		return false
	}
	var status, result, dispatch, approvedSandbox, tool string
	var expiresAt int64
	err := m.store.QueryRow(r.Context(), `SELECT status,result,dispatch_state,sandbox,expires_at,tool FROM approvals WHERE id=? AND session_id=?`, cached.Error.ApprovalID, owner).
		Scan(&status, &result, &dispatch, &approvedSandbox, &expiresAt, &tool)
	if err != nil {
		m.writeViewError(w, newViewError("VIEW_APPROVAL_UNAVAILABLE", "无法读取该次审批，查看会话中的审批记录", http.StatusConflict))
		return true
	}
	if approvedSandbox == "" || approvedSandbox != sandbox || (tool != action.ToolName(name) && tool != name) ||
		(status == "pending" && expiresAt > 0 && expiresAt <= clock.NowUnixMilli()) {
		m.writeViewError(w, newViewError("VIEW_APPROVAL_CLOSED", "该次审批已结束或授权范围不同", http.StatusForbidden))
		return true
	}
	switch status {
	case "pending":
		writeApprovalActionReceipt(w, http.StatusConflict, body)
	case "approved":
		if dispatch != "done" {
			m.writeViewError(w, newViewError("VIEW_ACTION_PENDING", "已批准，动作正在处理", http.StatusConflict))
			return true
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(result)), "error:") {
			m.writeViewError(w, newViewError("VIEW_ACTION_FAILED", "已批准的动作执行失败", http.StatusConflict))
			return true
		}
		var data any
		if err := json.Unmarshal([]byte(result), &data); err != nil {
			data = result
		}
		httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "action": name, "data": data})
	default:
		m.writeViewError(w, newViewError("VIEW_APPROVAL_CLOSED", "该次审批已结束，动作未获准执行", http.StatusForbidden))
	}
	return true
}
