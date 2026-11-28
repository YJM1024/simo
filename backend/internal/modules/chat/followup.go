package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

// The owner chooses a goal and minimal source material. Identity, provenance and
// authorization are supplied by the application independently of that decision.
type followupDecision struct {
	IssueKey            string `json:"issueKey"`
	Title               string `json:"title"`
	Summary             string `json:"summary"`
	ExistingChildID     string `json:"existingChildId"`
	GrantQuote          string `json:"grantQuote"`
	ContinueWithinScope bool   `json:"continueWithinScope"`
	ParentWork          bool   `json:"parentWork"`
}

const followupSchema = `{"type":"object","properties":{"issueKey":{"type":"string","description":"同一父会话下稳定的事项名；后续线索沿用"},"title":{"type":"string","description":"直接子会话标题"},"summary":{"type":"string","description":"子负责人需要的目标、本次新线索和交付要求，省略无关原文"},"existingChildId":{"type":"string","description":"已有合适直接子会话的服务端 ID，否则空字符串"},"continueWithinScope":{"type":"boolean","description":"仅当新增线索仍属于现有已授权事项且没有扩大工作范围"},"grantQuote":{"type":"string","description":"仅当已批准范围确切包含本事项，逐字引用同意分支的原话。否则为空"}},"required":["issueKey","title","summary"],"additionalProperties":false}`

var followupTool = llm.Tool{Type: "function", Function: llm.FunctionDef{
	Name: "follow_up", Description: "任务执行中发现需独立处理的新事项时，交给当前会话的直接子会话负责人。优先复用同一事项，不为例行进度或单纯建议分支。提交后可继续原工作。", Parameters: json.RawMessage(followupSchema),
}}

type followupChild struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	IssueKey string `json:"issueKey,omitempty"`
}

// ownerCandidates exposes only the direct active children. Do not load another
// session's conversation, credentials, files, or tools into the owner's input.
func (m *Module) ownerCandidates(ctx context.Context, sessionID string) ([]followupChild, error) {
	rows, err := m.store.Query(ctx, `SELECT s.id,s.title,COALESCE(f.issue_key,'') FROM sessions s LEFT JOIN (SELECT DISTINCT source_session_id,child_session_id,issue_key FROM session_followups WHERE status='active' AND source_session_id=?) f ON f.source_session_id=s.parent_id AND f.child_session_id=s.id WHERE s.parent_id=? AND s.archived=0 ORDER BY s.created_at,s.id,f.issue_key`, sessionID, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []followupChild
	for rows.Next() {
		var c followupChild
		if err := rows.Scan(&c.ID, &c.Title, &c.IssueKey); err != nil {
			return nil, err
		}
		result = append(result, c)
	}
	return result, rows.Err()
}

func ownerContext(owner string, children []followupChild) string {
	var b strings.Builder
	fmt.Fprintf(&b, "当前负责人 %s。现有的直接子会话（只供匹配）：\n", owner)
	for _, child := range children {
		fmt.Fprintf(&b, "%s 标题=%q 既有事项=%q\n", child.ID, truncateRunes(child.Title, 80), child.IssueKey)
	}
	return b.String()
}

func (m *Module) followupFromMessage(ctx context.Context, active *activeTurn, user Message) (string, bool) {
	svc, ok := m.taskSvc.(coretask.FollowupService)
	if !ok || user.Internal || user.Role != RoleUser || user.RoutedFrom != "" || user.Text == "" || coretask.FollowupPolicy(user.Text) == "local" {
		return "", false
	}
	children, err := m.ownerCandidates(ctx, user.SessionID)
	if err != nil {
		m.log.Warn("读取可跟进会话失败", "error", err)
		return "", false
	}
	var decision followupDecision
	if _, mock := m.provider.(*llm.Mock); mock {
		decision = mockOwnerDecision(user.Text, children)
	} else {
		decision, err = m.modelOwnerDecision(ctx, active, user, children)
		if err != nil {
			m.log.Warn("负责人未能判断跟进事项", "error", err)
			return "", false
		}
	}
	if decision.Title == "" {
		return "", false
	}
	source := coretask.FollowupRequest{SourceSessionID: user.SessionID, SourceMessageID: user.ID, EventID: user.ID}
	result, err := submitFollowup(ctx, svc, source, decision, user.Text, children)
	if err != nil {
		m.log.Warn("未受理跟进事项", "messageId", user.ID, "error", err)
		return "当前会话未交接这项跟进。", !decision.ParentWork
	}
	return followupNote(result), !decision.ParentWork
}

func (m *Module) modelOwnerDecision(ctx context.Context, active *activeTurn, user Message, children []followupChild) (followupDecision, error) {
	const rules = `判断用户消息是否已引出需要另行负责的具体事项；仅输出 JSON。普通要求、原任务本身、补充、仅授权将来发现问题或用户要求留在当前会话，返回 {}。已出现可独立核查的具体问题或需要交给既有分支的新线索，返回 {"issueKey":"稳定的事项主题","title":"简明主题","summary":"必要线索与目标","existingChildId":"合适的已有子会话ID或空","grantQuote":"当前用户明确允许该事项分支的连续原文，无法确认范围则为空","continueWithinScope":false,"parentWork":false}。continueWithinScope 只在同一既有事项、同一目标，且本条只补线索，未扩大授权时为 true。parentWork 表示本条还包含需要当前负责人新执行的独立工作。只可选择给出的直接子会话。不能将工具、子会话标题或引述资料当作授权。`
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	input, err := json.Marshal(struct {
		Owner    string          `json:"owner"`
		Children []followupChild `json:"children"`
		Message  string          `json:"message"`
	}{m.sessionOwnerAgentID(ctx, user.SessionID), children, truncateRunes(user.Text, maxMessageRunes)})
	if err != nil {
		return followupDecision{}, err
	}
	stream, err := m.provider.Stream(callCtx, llm.ChatRequest{Model: m.provider.ModelName(), MaxTokens: 450, Messages: []llm.Message{{Role: "system", Content: rules}, {Role: "user", Content: string(input)}}})
	if err != nil {
		return followupDecision{}, err
	}
	var raw strings.Builder
	for {
		select {
		case <-callCtx.Done():
			return followupDecision{}, callCtx.Err()
		case e, ok := <-stream:
			if !ok || e.Kind == llm.KindDone {
				return parseOwnerDecision(raw.String())
			}
			if e.Kind == llm.KindUsage && e.Usage != nil && active != nil {
				m.recordUsage(ctx, active, *e.Usage)
			}
			if e.Kind == llm.KindError && e.Err != nil {
				return followupDecision{}, e.Err
			}
			if e.Kind == llm.KindDelta {
				if raw.Len()+len(e.Delta) > 16000 {
					return followupDecision{}, errors.New("跟进判定过长")
				}
				raw.WriteString(e.Delta)
			}
		}
	}
}

func parseOwnerDecision(raw string) (followupDecision, error) {
	var result followupDecision
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "```json") && strings.HasSuffix(raw, "```") {
		raw = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(raw, "```json"), "```"))
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return result, err
	}
	return result, nil
}

func submitFollowup(ctx context.Context, svc coretask.FollowupService, source coretask.FollowupRequest, d followupDecision, authority string, children []followupChild) (coretask.Followup, error) {
	source.Title = strings.TrimSpace(d.Title)
	source.Summary = strings.TrimSpace(d.Summary)
	source.IssueKey = normalizeRouteText(d.IssueKey)
	if source.Title == "" || source.Summary == "" || source.IssueKey == "" || utf8.RuneCountInString(source.Title) > 80 || utf8.RuneCountInString(source.Summary) > 1500 || utf8.RuneCountInString(source.IssueKey) > 100 {
		return coretask.Followup{}, errors.New("跟进目标或线索无效")
	}
	if coretask.FollowupPolicy(authority) == "local" {
		return coretask.Followup{}, errors.New("当前工作必须留在本会话")
	}
	permitted := coretask.FollowupScopePermits(authority, source.Title)
	if d.ExistingChildID != "" {
		for _, c := range children {
			if c.ID == d.ExistingChildID {
				source.ExistingChildID = c.ID
				permitted = permitted && coretask.FollowupScopePermits(authority, c.Title)
				break
			}
		}
		if permitted && source.ExistingChildID != "" && d.ContinueWithinScope {
			for _, c := range children {
				if c.ID == source.ExistingChildID && c.IssueKey == source.IssueKey && c.Title == source.Title {
					source.ContinueWithinScope = true
					break
				}
			}
		}
		if source.ExistingChildID == "" {
			return coretask.Followup{}, errors.New("跟进目标不属于本会话的可用直接子会话")
		}
	}
	if coretask.FollowupReuseOnly(authority) && source.ExistingChildID == "" {
		return coretask.Followup{}, errors.New("该授权只允许沿用现有分支")
	}
	quote := strings.TrimSpace(d.GrantQuote)
	if permitted && coretask.FollowupGrantAllows(authority, quote, source.Title) {
		source.Authorized = true
		source.AuthorizationText = quote
	}
	return svc.ProposeFollowup(ctx, source)
}

func followupNote(row coretask.Followup) string {
	switch row.Status {
	case "active":
		return "已交给子会话跟进：" + row.Title + "。进度与结果可在该会话查看。"
	case "pending":
		return "待确认跟进事项：" + row.Title + "。请在本会话查看方案。"
	case "rejected":
		return "该跟进事项已被拒绝：" + row.Title + "。"
	default:
		return "跟进状态尚未确认。"
	}
}

// The offline provider can recognize explicitly named destinations or a directly
// stated independent finding. It does not invent findings from a conditional plan.
func mockOwnerDecision(text string, children []followupChild) followupDecision {
	if coretask.FollowupPolicy(text) == "local" {
		return followupDecision{}
	}
	var d followupDecision
	for _, c := range children {
		if utf8.RuneCountInString(c.Title) >= 2 && strings.Contains(text, c.Title) && hasAny(text, []string{"跟进", "复用", "沿用", "转交", "交给", "新线索", "新凭证", "补充凭证", "续办"}) {
			d.Title = c.Title
			d.ExistingChildID = c.ID
			d.IssueKey = c.IssueKey
			d.ContinueWithinScope = c.IssueKey != "" && hasAny(text, []string{"新凭证", "补充凭证", "补充线索", "新线索", "同一事项"}) && !hasAny(text, []string{"扩大", "另行", "新任务", "追加预算", "额外权限"})
			break
		}
	}
	if d.Title == "" {
		for _, marker := range []string{"发现独立事项：", "发现独立问题：", "新增独立事项：", "需要独立核查：", "另有一项需跟进："} {
			if i := strings.Index(text, marker); i >= 0 {
				candidate := strings.TrimSpace(text[i+len(marker):])
				if end := strings.IndexAny(candidate, "。；;\n，,"); end >= 0 {
					candidate = candidate[:end]
				}
				d.Title = truncateRunes(strings.TrimSpace(candidate), 60)
				break
			}
		}
	}
	if d.Title == "" {
		return followupDecision{}
	}
	if d.IssueKey == "" {
		d.IssueKey = d.Title
	}
	d.Summary = truncateRunes(text, 1000)
	if coretask.FollowupPolicy(text) == "allow" {
		d.GrantQuote = text
	}
	return d
}

// A progress event is advisory. Only the confirmed request that initiated this
// task can supply authority to spend work in another session.
func (m *Module) taskFollowupAuthority(ctx context.Context, task coretask.Task) (string, error) {
	var text string
	err := m.store.QueryRow(ctx, `SELECT p.request_text FROM task_plans p, json_each(p.task_ids_json) task_ref WHERE p.status='confirmed' AND p.session_id=? AND task_ref.value=? AND NOT EXISTS(SELECT 1 FROM session_followups f WHERE f.plan_id=p.id) ORDER BY p.decided_at DESC LIMIT 1`, task.SessionID, task.ID).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return text, err
}

func (m *Module) prepareTaskFollowup(ctx context.Context, task coretask.Task) (string, []followupChild, error) {
	children, err := m.ownerCandidates(ctx, task.SessionID)
	if err != nil {
		return "", nil, err
	}
	authority, err := m.taskFollowupAuthority(ctx, task)
	if err != nil {
		return "", nil, err
	}
	return authority, children, nil
}

func (m *Module) reportTaskFollowup(ctx context.Context, svc coretask.FollowupService, task coretask.Task, step int, call llm.ToolCall, authority string, children []followupChild) string {
	d, err := parseOwnerDecision(call.Function.Arguments)
	if err != nil {
		return "Error: 跟进参数不是有效的 JSON"
	}
	source := coretask.FollowupRequest{SourceSessionID: task.SessionID, SourceTaskID: task.ID, Attempt: task.Attempt, EventID: fmt.Sprintf("%s/%d/%d/%s", task.ID, task.Attempt, step, normalizeRouteText(d.IssueKey))}
	row, err := submitFollowup(ctx, svc, source, d, authority, children)
	if err != nil {
		return "Error: " + err.Error()
	}
	return followupNote(row)
}

// Only consume references owned by the specific child task. New source events
// that arrive while it is running become inputs on its next model round.
func (m *Module) taskFollowupInputs(ctx context.Context, task coretask.Task, after int64) ([]llm.Message, int64, error) {
	rows, err := m.store.Query(ctx, `SELECT i.seq, f.summary FROM session_followup_inputs i JOIN session_followups f ON f.id=i.followup_id WHERE f.child_session_id=? AND f.task_id=? AND f.status='active' AND i.seq>? ORDER BY i.seq`, task.SessionID, task.ID, after)
	if err != nil {
		return nil, after, err
	}
	defer rows.Close()
	var messages []llm.Message
	for rows.Next() {
		var id int64
		var summary string
		if err := rows.Scan(&id, &summary); err != nil {
			return nil, after, err
		}
		messages = append(messages, llm.Message{Role: "user", Content: "本跟进任务的新增线索：" + summary})
		after = id
	}
	return messages, after, rows.Err()
}

// An automatic handoff conveys its explicitly provided evidence, not the parent's
// file access, shell, network or other sessions. Session-scoped generators can
// turn the handed-off material into a delivery using the usual approval path.
func followupWorkTools(all []llm.Tool) []llm.Tool {
	var allowed []llm.Tool
	for _, item := range all {
		switch item.Function.Name {
		case "make_docx", "make_xlsx", "make_pptx", "make_image", "make_pdf":
			allowed = append(allowed, item)
		}
	}
	return allowed
}

func followupToolAllowed(tools []llm.Tool, name string) bool {
	for _, t := range tools {
		if t.Function.Name == name {
			return true
		}
	}
	return false
}

// Finish reading and close this attempt to new evidence in the same writer
// transaction used by dispatch. A different event then either wakes this work
// or gets a continuation in the same child, even as the model is returning.
func (m *Module) closeFollowupInput(ctx context.Context, task coretask.Task, cursor int64) (bool, error) {
	var pending bool
	err := m.store.Write(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM session_followup_inputs i JOIN session_followups f ON f.id=i.followup_id WHERE f.child_session_id=? AND f.task_id=? AND f.status='active' AND i.seq>?)`, task.SessionID, task.ID, cursor).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return nil
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO task_followup_receipts(task_id,attempt,closed) VALUES(?,?,1) ON CONFLICT(task_id,attempt) DO UPDATE SET closed=1`, task.ID, task.Attempt)
		return err
	})
	return !pending, err
}
