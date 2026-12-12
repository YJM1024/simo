package chat

import (
	"net/http"
	"net/url"
	"strings"

	coreaction "simo/internal/core/action"
	"simo/internal/core/eventlog"
	"simo/internal/platform/httpserver"
)

// The CLI can stop at the local policy check. A receipt request can never
// submit a business action, even if the policy changes before it arrives.
func (m *Module) handlePolicyRefusal(w http.ResponseWriter, r *http.Request) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	sessionID := strings.TrimSpace(values.Get("sessionId"))
	def, known := coreaction.Find(r.PathValue("name"))
	if err != nil || len(values) != 1 || len(values["sessionId"]) != 1 || sessionID == "" || r.ContentLength != 0 || !known || def.Risk != "R3" || def.DirectRestriction() != "" {
		httpserver.WriteErrorCode(w, http.StatusBadRequest, "INVALID_REFUSAL", "仅支持已登记的审批动作和会话号")
		return
	}
	if m.sessions == nil {
		httpserver.WriteError(w, http.StatusServiceUnavailable, "会话服务暂不可用")
		return
	}
	if _, err := m.sessions.Get(r.Context(), sessionID); err != nil {
		httpserver.WriteError(w, http.StatusNotFound, "会话不存在或暂不可用")
		return
	}
	if m.currentPermissions(sessionID).Approval != approvalNever {
		httpserver.WriteErrorCode(w, http.StatusConflict, "POLICY_CHANGED", "审批策略已变化，本次请求仍未执行")
		return
	}
	m.writePolicyDenial(w, r, def, sessionID)
}

func (m *Module) writePolicyDenial(w http.ResponseWriter, r *http.Request, def coreaction.Definition, sessionID string) {
	detail := "never 策略拒绝执行"
	recorded := false
	if m.events != nil {
		_, err := m.events.Append(r.Context(), eventlog.TypeActionExecuted, map[string]any{"action": def.Name, "sessionId": sessionID, "risk": def.Risk, "decision": "deny", "reason": "DENIED_NEVER"})
		recorded = err == nil
	}
	if !recorded {
		detail += "，未能确认审计记录"
	}
	httpserver.WriteJSON(w, http.StatusForbidden, map[string]any{"ok": false, "auditRecorded": recorded, "error": map[string]any{"code": "DENIED_NEVER", "message": detail}})
}
