package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/platform/httpserver"
)

const (
	maxBodyBytes    = 64 << 10
	heartbeatPeriod = 30 * time.Second
	wsSendBuffer    = 512

	codeBadRequest      = "bad_request"
	codeInternal        = "internal"
	codeSessionArchived = "session_archived"
)

type wsEnvelope struct {
	Type string `json:"type"`
	Data any    `json:"data"`
	// ID 是事件日志 id（仅持久化事件有）；客户端用 since 续接时按它去重。
	ID int64 `json:"id,omitempty"`
}

type inboundFrame struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

type helloPayload struct {
	At int64 `json:"at"`
}

type errorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// Text 仅用于 chat 错误帧携带尝试发送的原文，便于按 collectAfterText
	// 定位本次请求；不代表消息已落库。
	Text string `json:"text,omitempty"`
}

type subscribePayload struct {
	SessionID string `json:"sessionId"`
	Since     *int64 `json:"since,omitempty"`
	Ack       bool   `json:"ack,omitempty"`
}

type chatPayload struct {
	SessionID        string   `json:"sessionId"`
	Text             string   `json:"text"`
	Attachments      []string `json:"attachments"`
	ReplyToMessageID string   `json:"replyToMessageId"`
	ClientMutationID string   `json:"clientMutationId"`
}

type correctPayload struct {
	SessionID       string `json:"sessionId"`
	TargetMessageID string `json:"targetMessageId"`
	// MessageID 指定要停止的那条流式回复；旧客户端不带该字段时退化为“停该会话最新一条”。
	MessageID string `json:"messageId"`
	Text      string `json:"text"`
}

// requestError 是可直接映射为 error 帧/HTTP 400 的错误。
type requestError struct {
	code    string
	message string
}

func (e *requestError) Error() string { return e.message }

func newRequestError(code, message string) *requestError {
	return &requestError{code: code, message: message}
}

func (m *Module) handleMessages(w http.ResponseWriter, r *http.Request) {
	sessionID := strings.TrimSpace(r.URL.Query().Get("sessionId"))
	if sessionID == "" {
		sessionID = defaultSessionID
	}
	ids := []string{sessionID}
	includeChildren := parseIncludeChildren(r.URL.Query().Get("includeChildren"))
	if includeChildren && m.sessions != nil {
		descendants, err := m.sessions.DescendantIDs(r.Context(), sessionID, 16)
		if err != nil {
			m.log.Error("读取会话后代失败", "err", err, "sessionId", sessionID)
			httpserver.WriteError(w, http.StatusInternalServerError, "读取会话树失败")
			return
		}
		ids = descendants
	}
	limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	before := strings.TrimSpace(r.URL.Query().Get("before"))
	paged := limit > 0 || before != ""
	var list []Message
	var hasMore bool
	var err error
	if paged {
		list, hasMore, err = m.listMessagesPage(r.Context(), ids, before, limit)
	} else {
		list, err = m.listMessagesForSessions(r.Context(), ids)
	}
	if err != nil {
		m.log.Error("列消息失败", "err", err, "sessionId", sessionID)
		httpserver.WriteError(w, http.StatusInternalServerError, "读取消息失败")
		return
	}
	titles := m.sessionTitles(r.Context(), ids)
	m.attachSessionPaths(r.Context(), list)
	m.attachReplySnapshots(r.Context(), list)
	m.attachAgentIDs(r.Context(), list)
	m.attachCards(r.Context(), list)
	m.attachRouteFields(r.Context(), list)
	m.attachFinishedAt(r.Context(), list)
	for i := range list {
		list[i].SessionTitle = titles[list[i].SessionID]
	}
	if list == nil {
		list = []Message{}
	}
	if paged {
		nextBefore := ""
		if len(list) > 0 {
			nextBefore = list[0].ID
		}
		httpserver.WriteJSON(w, http.StatusOK, map[string]any{
			"messages": list, "hasMore": hasMore, "nextBefore": nextBefore,
		})
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"messages": list})
}

func (m *Module) handleEditDisabled(w http.ResponseWriter, r *http.Request) {
	httpserver.WriteJSON(w, http.StatusBadRequest, map[string]any{"ok": false,
		"error": map[string]any{"code": "edit_disabled", "message": "消息编辑/修改已禁用，历史消息不会被修改"}})
}

func (m *Module) handleMessageSearch(w http.ResponseWriter, r *http.Request) {
	sessionID := strings.TrimSpace(r.URL.Query().Get("sessionId"))
	if sessionID == "" {
		sessionID = defaultSessionID
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" {
		httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "messages": []Message{}, "total": 0})
		return
	}
	ids := []string{sessionID}
	if parseIncludeChildren(r.URL.Query().Get("includeChildren")) && m.sessions != nil {
		if descendants, err := m.sessions.DescendantIDs(r.Context(), sessionID, 16); err == nil {
			ids = descendants
		}
	}
	placeholders := make([]string, len(ids))
	args := make([]any, 0, len(ids)+2)
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, id)
	}
	args = append(args, "%"+query+"%")
	rows, err := m.store.Query(r.Context(), `SELECT id, session_id, role, text, at, status, task_id, workflow_id, tool, approval_id, category, reply_to_id, batch_id, sequence
		FROM messages WHERE session_id IN (`+strings.Join(placeholders, ",")+`) AND internal = 0 AND text LIKE ?
		ORDER BY at ASC, sequence ASC LIMIT 50`, args...)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "搜索消息失败")
		return
	}
	list := make([]Message, 0, 8)
	for rows.Next() {
		var msg Message
		if err := rows.Scan(&msg.ID, &msg.SessionID, &msg.Role, &msg.Text, &msg.At, &msg.Status,
			&msg.TaskID, &msg.WorkflowID, &msg.Tool, &msg.ApprovalID, &msg.Category, &msg.ReplyToID, &msg.BatchID, &msg.Sequence); err != nil {
			_ = rows.Close()
			httpserver.WriteError(w, http.StatusInternalServerError, "搜索消息失败")
			return
		}
		msg.Attachments = []Attachment{}
		list = append(list, msg)
	}
	_ = rows.Close()
	m.attachSessionPaths(r.Context(), list)
	m.attachReplySnapshots(r.Context(), list)
	m.attachAgentIDs(r.Context(), list)
	// 搜索结果同样是 Message DTO：任务卡片也要带批次数量，否则前端按单卡渲染。
	if err := m.attachTaskCounts(r.Context(), list); err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "搜索消息失败")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "messages": list, "total": len(list)})
}

func parseIncludeChildren(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

func (m *Module) handleChat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionID        string   `json:"sessionId"`
		Text             string   `json:"text"`
		Attachments      []string `json:"attachments"`
		ReplyToMessageID string   `json:"replyToMessageId"`
		ClientMutationID string   `json:"clientMutationId"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err := dec.Decode(&req); err != nil {
		if httpserver.IsBodyTooLarge(err) {
			httpserver.WriteErrorCode(w, http.StatusRequestEntityTooLarge, "body_too_large", "请求体过大")
			return
		}
		httpserver.WriteError(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	messageID, duplicated, err := m.startTurnIdempotent(r.Context(), req.ClientMutationID, req.SessionID, req.Text, ClassRefine,
		req.Attachments, req.ReplyToMessageID, strings.TrimSpace(req.SessionID) != "")
	if err != nil {
		m.writeRequestError(w, err)
		return
	}
	// 契约字段是 messageId；同时保留 id 兼容旧前端/旧评测。
	payload := map[string]any{
		"ok":        true,
		"messageId": messageID,
		"id":        messageID,
	}
	if duplicated {
		// 可加字段：客户端据此知道本次没有产生新消息（响应形状保持向后兼容）。
		payload["idempotent"] = true
	}
	httpserver.WriteJSON(w, http.StatusAccepted, payload)
}

func (m *Module) writeRequestError(w http.ResponseWriter, err error) {
	var reqErr *requestError
	if errors.As(err, &reqErr) {
		switch reqErr.code {
		case codeBadRequest:
			httpserver.WriteError(w, http.StatusBadRequest, reqErr.message)
			return
		case codeSessionArchived:
			httpserver.WriteErrorCode(w, http.StatusConflict, codeSessionArchived, reqErr.message)
			return
		case "session_not_found":
			httpserver.WriteErrorCode(w, http.StatusNotFound, "session_not_found", reqErr.message)
			return
		case "invalid_attachment", "too_many_attachments":
			httpserver.WriteErrorCode(w, http.StatusBadRequest, reqErr.code, reqErr.message)
			return
		case "file_too_large":
			httpserver.WriteErrorCode(w, http.StatusRequestEntityTooLarge, "file_too_large", reqErr.message)
			return
		case "invalid_path":
			httpserver.WriteErrorCode(w, http.StatusBadRequest, "invalid_path", reqErr.message)
			return
		case codeMutationInProgress:
			httpserver.WriteErrorCode(w, http.StatusConflict, codeMutationInProgress, reqErr.message)
			return
		}
	}
	httpserver.WriteError(w, http.StatusInternalServerError, "发送消息失败")
}

type chatSocket interface {
	Read(context.Context) ([]byte, error)
	WriteJSON(context.Context, any) error
	Ping(context.Context) error
	Close(int, string) error
}

// handleWS 实现契约 §3.2/§5：JSON 信封 {type,data}，支持 subscribe/chat/correct/ping。
func (m *Module) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := httpserver.AcceptWS(w, r)
	if err != nil {
		m.log.Warn("WebSocket 升级失败", "err", err)
		return
	}
	m.serveWS(r, conn)
}

func (m *Module) serveWS(r *http.Request, conn chatSocket) {
	defer func() { _ = conn.Close(httpserver.CloseNormal, "bye") }()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	out := make(chan wsEnvelope, wsSendBuffer)
	go m.wsWriter(ctx, cancel, conn, out)

	if !m.wsSend(ctx, out, wsEnvelope{Type: "hello", Data: helloPayload{At: time.Now().UnixMilli()}}) {
		return
	}
	// 未读提示与"订阅了哪个会话"无关：连接建立即登记，断开时注销。
	unreadSubscriber := m.unread.register(out)
	defer m.unread.unregister(unreadSubscriber)

	query := r.URL.Query()
	scope := strings.TrimSpace(query.Get("sessionId"))
	sessionID := scope
	if sessionID == "" {
		sessionID = defaultSessionID
	}
	querySince, hasQuerySince := parseSince(query.Get("since"))

	subscribed := false
	startSubscription := func(since int64, replay bool) {
		if subscribed {
			return
		}
		subscribed = true
		pump := m.subscribeWS(ctx, since, replay, scope, out)
		go pump()
	}
	if hasQuerySince {
		startSubscription(querySince, true)
	}

	for {
		data, err := conn.Read(ctx)
		if err != nil {
			m.log.Debug("WebSocket 读结束", "err", err)
			return
		}
		var frame inboundFrame
		if err := json.Unmarshal(data, &frame); err != nil {
			m.wsError(ctx, out, codeBadRequest, "帧不是合法 JSON")
			continue
		}
		switch frame.Type {
		case "subscribe":
			var payload subscribePayload
			if err := json.Unmarshal(frame.Data, &payload); err != nil {
				m.wsError(ctx, out, codeBadRequest, "subscribe.data 非法")
				continue
			}
			if scope == "" && !subscribed {
				scope = strings.TrimSpace(payload.SessionID)
				if scope != "" {
					sessionID = scope
				}
			}
			if payload.Since != nil {
				since := *payload.Since
				if since < 0 {
					since = 0
				}
				startSubscription(since, true)
			} else {
				// 未带 since：只订阅"连接之后"的事件，避免把历史 delta 重放给 onDelta 型客户端。
				// 需要历史回放请显式传 since=0 或查询参数 ?since=。
				startSubscription(0, false)
			}
			if payload.Ack {
				// Registration is synchronous. A subsequent HTTP snapshot covers all writes before this boundary.
				_ = m.wsSend(ctx, out, wsEnvelope{Type: "subscribed", Data: subscribePayload{SessionID: scope}})
			}
		case "chat":
			var payload chatPayload
			if err := json.Unmarshal(frame.Data, &payload); err != nil {
				m.wsError(ctx, out, codeBadRequest, "chat.data 非法")
				continue
			}
			explicitSession := strings.TrimSpace(payload.SessionID) != ""
			if strings.TrimSpace(payload.SessionID) == "" {
				payload.SessionID = sessionID
			}
			// 兼容：客户端先 chat 后 subscribe 时，先起流，避免丢自己的事件。
			startSubscription(0, false)
			if _, _, err := m.startTurnIdempotent(ctx, payload.ClientMutationID, payload.SessionID, payload.Text, ClassRefine, payload.Attachments, payload.ReplyToMessageID, explicitSession); err != nil {
				code, message := codeInternal, "发送失败"
				var reqErr *requestError
				if errors.As(err, &reqErr) {
					code, message = reqErr.code, reqErr.message
				}
				m.wsErrorWithText(ctx, out, code, message, payload.Text)
			}
		case "correct":
			var payload correctPayload
			if err := json.Unmarshal(frame.Data, &payload); err != nil {
				m.wsError(ctx, out, codeBadRequest, "correct.data 非法")
				continue
			}
			// M50：对指定消息的编辑/修改一律拒绝；保留无 target 的“停止当前流式回复”语义。
			if strings.TrimSpace(payload.TargetMessageID) != "" {
				m.wsErrorWithText(ctx, out, "edit_disabled", "消息编辑/修改已禁用", payload.Text)
				continue
			}
			if strings.TrimSpace(payload.SessionID) == "" {
				payload.SessionID = sessionID
			}
			startSubscription(0, false)
			if err := m.correct(ctx, payload.SessionID, payload.TargetMessageID, payload.MessageID, payload.Text); err != nil {
				m.wsError(ctx, out, codeInternal, "修正失败")
			}
		case "ping":
			// 服务端 30s 的 control ping 已足够。
		default:
			m.wsError(ctx, out, codeBadRequest, "未知帧类型: "+frame.Type)
		}
	}
}

func (m *Module) wsWriter(ctx context.Context, cancel context.CancelFunc, conn chatSocket, out <-chan wsEnvelope) {
	ticker := time.NewTicker(heartbeatPeriod)
	defer ticker.Stop()
	m.writeWSFrames(ctx, cancel, conn, out, ticker.C)
}

func (m *Module) writeWSFrames(ctx context.Context, cancel context.CancelFunc, conn chatSocket, out <-chan wsEnvelope, heartbeat <-chan time.Time) {
	for {
		select {
		case env, ok := <-out:
			if !ok {
				return
			}
			if err := conn.WriteJSON(ctx, env); err != nil {
				m.log.Debug("WebSocket 写失败", "err", err)
				_ = conn.Close(httpserver.CloseGoingAway, "write failed")
				cancel()
				return
			}
		case <-heartbeat:
			if err := conn.Ping(ctx); err != nil {
				m.log.Debug("WebSocket ping 失败", "err", err)
				cancel()
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

// subscribeWS registers the live queue before the caller can publish a reply.
// When a cursor is provided, the pump replays history before draining that queue.
func (m *Module) subscribeWS(ctx context.Context, since int64, replay bool, scope string, out chan<- wsEnvelope) func() {
	sub, unsubscribe := m.events.Subscribe(ctx)
	return func() {
		defer unsubscribe()
		m.pumpWSEvents(ctx, since, replay, scope, out, sub)
	}
}

func (m *Module) pumpWSEvents(ctx context.Context, since int64, replay bool, scope string, out chan<- wsEnvelope, sub <-chan eventlog.Event) {
	last := since
	if replay {
		events, err := m.events.Replay(ctx, since)
		if err != nil {
			m.log.Error("WebSocket 回放事件失败", "err", err)
			m.wsError(ctx, out, codeInternal, "回放事件失败")
			return
		}
		for _, ev := range events {
			if ev.Type == eventlog.TypeUIStateChanged && !replayUIState(ev.Payload) {
				continue
			}
			if ev.ID <= last || !isWSEventType(ev.Type) {
				continue
			}
			if suppressWSEvent(ev) || !m.inSubscription(ctx, ev, scope) {
				continue
			}
			if !m.wsSend(ctx, out, m.scopedEventEnvelope(ctx, ev)) {
				return
			}
			last = ev.ID
		}
	}

	for {
		select {
		case ev, ok := <-sub:
			if !ok {
				return
			}
			if ev.ID <= last || !isWSEventType(ev.Type) {
				continue
			}
			if suppressWSEvent(ev) || !m.inSubscription(ctx, ev, scope) {
				continue
			}
			if !m.wsSend(ctx, out, m.scopedEventEnvelope(ctx, ev)) {
				return
			}
			last = ev.ID
		case <-ctx.Done():
			return
		}
	}
}

// A session subscription receives bodies from that session on both replay and
// live delivery. Unread notifications and other workspace-level invalidations
// keep their existing semantics. Older persisted deltas can lack a session ID.
func (m *Module) inSubscription(ctx context.Context, ev eventlog.Event, scope string) bool {
	switch ev.Type {
	case eventlog.TypeTaskReminder:
		var reminder struct {
			SessionID string `json:"sessionId"`
		}
		return scope != "" && json.Unmarshal(ev.Payload, &reminder) == nil && reminder.SessionID == scope
	case eventlog.TypeUIStateChanged:
		var state uiState
		return scope != "" && json.Unmarshal(ev.Payload, &state) == nil && state.SessionID == scope
	case eventlog.TypeStatus:
		var p statusPayload
		if json.Unmarshal(ev.Payload, &p) != nil {
			return false
		}
		if scope == "" {
			return !p.SessionOnly
		}
		return p.SessionID == "" || p.SessionID == scope
	case eventlog.TypeFollowupUpdated:
		var p struct {
			SourceSessionID string `json:"sourceSessionId"`
			ChildSessionID  string `json:"childSessionId"`
		}
		return json.Unmarshal(ev.Payload, &p) == nil && scope != "" && (scope == p.SourceSessionID || scope == p.ChildSessionID)
	case eventlog.TypeReplyCreated, eventlog.TypeReplyDelta, eventlog.TypeReplyDone, eventlog.TypeReplyRetracted, eventlog.TypeTraceReasoning, eventlog.TypeMessageCreated, eventlog.TypeMessageDelta, eventlog.TypeMessageDone:
		if scope == "" {
			return true
		}
		var p struct {
			ID        string `json:"id"`
			SessionID string `json:"sessionId"`
			MessageID string `json:"messageId"`
		}
		if json.Unmarshal(ev.Payload, &p) != nil {
			return false
		}
		if p.SessionID != "" {
			return p.SessionID == scope
		}
		id := p.ID
		if id == "" {
			id = p.MessageID
		}
		if id == "" {
			return false
		}
		var owner string
		return m.store.QueryRow(ctx, "SELECT session_id FROM messages WHERE id=?", id).Scan(&owner) == nil && owner == scope
	default:
		return true
	}
}

// isWSEventType 只暴露契约 §5 的增量事件；Loop 内部事件落库但不进 WS。
func isWSEventType(typ string) bool {
	switch typ {
	case eventlog.TypeMessageCreated, eventlog.TypeMessageDelta, eventlog.TypeMessageDone, eventlog.TypeStatus,
		eventlog.TypeReplyCreated, eventlog.TypeReplyDelta, eventlog.TypeReplyDone, eventlog.TypeReplyRetracted,
		eventlog.TypeTaskCreated, eventlog.TypeTaskUpdated, eventlog.TypeTaskProgress, eventlog.TypeTaskReport, eventlog.TypeTaskReminder, eventlog.TypeTraceReasoning,
		eventlog.TypeWorkflowCreated, eventlog.TypeWorkflowUpdated, eventlog.TypeWorkflowDone,
		eventlog.TypeViewUpdated, eventlog.TypeViewRender, eventlog.TypeViewBindingFailed, eventlog.TypeViewRendererError,
		eventlog.TypeTeamCreated, eventlog.TypeTeamArchived, eventlog.TypeTeamTemplateApplied,
		eventlog.TypeTeamMemberAdded, eventlog.TypeTeamMemberStatus, eventlog.TypeTeamOwnerChanged,
		eventlog.TypeTeamMessageQueued, eventlog.TypeTeamMessageDelivered, eventlog.TypeTeamMessageFailed,
		eventlog.TypeTeamTriggerFired, eventlog.TypeTeamTriggerFailed, eventlog.TypeTeamDeliverableReady,
		eventlog.TypeCardUpdated, eventlog.TypeCardAction, eventlog.TypeSessionRead, eventlog.TypeFollowupUpdated, eventlog.TypeUIStateChanged:
		return true
	}
	return false
}

// Legacy creation events and task notices can omit the message timestamp or
// insertion order. Read both from the same durable row used by history pages.
func (m *Module) scopedEventEnvelope(ctx context.Context, ev eventlog.Event) wsEnvelope {
	env := eventEnvelope(ev)
	if ev.Type != eventlog.TypeMessageCreated && ev.Type != eventlog.TypeReplyCreated {
		return env
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(ev.Payload, &fields) != nil {
		return env
	}
	var id string
	if json.Unmarshal(fields["id"], &id) != nil || id == "" {
		if json.Unmarshal(fields["messageId"], &id) != nil || id == "" {
			return env
		}
	}
	var at, sequence int64
	if m.store.QueryRow(ctx, `SELECT at,sequence FROM messages WHERE id=?`, id).Scan(&at, &sequence) != nil {
		return env
	}
	fields["at"] = json.RawMessage(strconv.FormatInt(at, 10))
	fields["sequence"] = json.RawMessage(strconv.FormatInt(sequence, 10))
	if payload, err := json.Marshal(fields); err == nil {
		env.Data = json.RawMessage(payload)
	}
	return env
}

func eventEnvelope(ev eventlog.Event) wsEnvelope {
	return wsEnvelope{Type: ev.Type, Data: json.RawMessage(ev.Payload), ID: ev.ID}
}

func suppressWSEvent(ev eventlog.Event) bool {
	switch ev.Type {
	case eventlog.TypeMessageCreated:
	case eventlog.TypeMessageDelta, eventlog.TypeMessageDone, eventlog.TypeReplyCreated, eventlog.TypeReplyDelta,
		eventlog.TypeReplyDone, eventlog.TypeReplyRetracted, eventlog.TypeTraceReasoning:
		// Normal streaming deltas have no visibility flag. Only parse the
		// explicit metadata on legacy control fragments.
		if !bytes.Contains(ev.Payload, []byte(`"internal"`)) {
			return false
		}
	default:
		return false
	}
	var msg struct {
		Role     string `json:"role"`
		Text     string `json:"text"`
		Internal bool   `json:"internal"`
	}
	if err := json.Unmarshal(ev.Payload, &msg); err != nil {
		return false
	}
	return msg.Internal || (ev.Type == eventlog.TypeMessageCreated && (msg.Role == RoleUser || msg.Role == "system") && isInternalControlText(msg.Text))
}

func (m *Module) wsSend(ctx context.Context, out chan<- wsEnvelope, env wsEnvelope) bool {
	select {
	case out <- env:
		return true
	case <-ctx.Done():
		return false
	}
}

func (m *Module) wsError(ctx context.Context, out chan<- wsEnvelope, code, message string) {
	m.wsErrorWithText(ctx, out, code, message, "")
}

func (m *Module) wsErrorWithText(ctx context.Context, out chan<- wsEnvelope, code, message, text string) {
	_ = m.wsSend(ctx, out, wsEnvelope{Type: "error", Data: errorPayload{Code: code, Message: message, Text: text}})
}

func parseSince(raw string) (int64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 0 {
		return 0, false
	}
	return id, true
}
