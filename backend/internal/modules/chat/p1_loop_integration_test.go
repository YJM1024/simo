package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	corememory "simo/internal/core/memory"
	coretask "simo/internal/core/task"
	"simo/internal/modules/memory"
	"simo/internal/platform/llm"
	platformlog "simo/internal/platform/log"
)

func loopHTTP(t *testing.T, site *followupSite, body map[string]any, code int) map[string]any {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	site.chat.handleChat(w, httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(string(data))))
	if w.Code != code {
		t.Fatalf("HTTP %d want %d %s", w.Code, code, w.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}
func loopLast(t *testing.T, site *followupSite, scope string) Message {
	t.Helper()
	site.chat.wg.Wait()
	messages, err := site.chat.listMessages(context.Background(), scope)
	if err != nil || len(messages) == 0 {
		t.Fatalf("messages in %s: %v %v", scope, messages, err)
	}
	return messages[len(messages)-1]
}
func TestIntegrationP1LoopHTTPAndMemoryHistory(t *testing.T) {
	ctx := context.Background()
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n回复"}, ReasoningDeltas: []string{"仅供内部重放"}})
	s := newFollowupSite(t, model)
	s.chat.taskSvc = nil
	mem := memory.New(s.store, s.events, platformlog.Discard())
	if err := s.db.Migrate(ctx, mem.ID(), mem.Migrations()); err != nil {
		t.Fatal(err)
	}
	s.chat.memory = mem
	draft, err := s.sessions.CreateDraft(ctx, s.work, "问答")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ scope, text, part string }{{draft.ID, "记住：交付周期为周一。", "已记住"}, {"", "我喜欢绿色，帮我记住：咖啡不加糖。", "已记住"}, {"", "复述偏好？", "回复"}, {"", "偏好改成：咖啡改喝茶。", "已更新"}, {"", "忘掉：咖啡改喝茶。", "已忘掉"}, {"", "忘掉：不存在的候选。", "没有找到"}} {
		scope := tc.scope
		if scope == "" {
			scope = draft.ID
		}
		loopHTTP(t, s, map[string]any{"sessionId": scope, "text": tc.text}, 202)
		last := loopLast(t, s, scope)
		if last.Role != RoleAgent || last.Status != StatusDone || !strings.Contains(last.Text, tc.part) {
			t.Fatalf("%s => %+v", tc.text, last)
		}
	}
	if s.sessions.IsDraft(ctx, draft.ID) || s.scalar(t, "SELECT COUNT(*) FROM messages WHERE session_id='main'") != 0 {
		t.Fatal("draft/root scope")
	}
	items, err := mem.Items(ctx, corememory.ItemFilter{Scope: corememory.ScopeGlobal, Limit: 100})
	if err != nil || len(items) == 0 {
		t.Fatalf("persisted memory %+v %v", items, err)
	}
	requests := model.Requests()
	if len(requests) == 0 {
		t.Fatal("no conversation provider")
	}
	var sawMemory bool
	for _, msg := range requests[0].Messages {
		if msg.Role == "system" && strings.Contains(msg.Content, "[memory:") {
			sawMemory = true
		}
	}
	if !sawMemory {
		t.Fatal("memory not supplied to answering agent")
	}
	var firstID string
	if err := s.db.QueryRow(ctx, "SELECT id FROM messages WHERE session_id=? AND role='agent' AND reasoning_content<>'' ORDER BY rowid LIMIT 1", draft.ID).Scan(&firstID); err != nil {
		t.Fatal(err)
	}
	out := loopHTTP(t, s, map[string]any{"sessionId": draft.ID, "text": "继续解释", "replyToMessageId": firstID, "clientMutationId": "u-421"}, 202)
	replay := loopHTTP(t, s, map[string]any{"sessionId": draft.ID, "text": "继续解释", "replyToMessageId": firstID, "clientMutationId": "u-421"}, 202)
	if out["id"] != replay["id"] || replay["idempotent"] != true {
		t.Fatal(out, replay)
	}
	loopLast(t, s, draft.ID)
	requests = model.Requests()
	var quote, reasoning bool
	for _, msg := range requests[len(requests)-1].Messages {
		if msg.Role == "user" && strings.Contains(msg.Content, "[引用回复]") && strings.Contains(msg.Content, "继续解释") {
			quote = true
		}
		if msg.Role == "assistant" && msg.ReasoningContent == "仅供内部重放" {
			reasoning = true
		}
	}
	if !quote || !reasoning {
		t.Fatal("missing quote or durable model history")
	}
	for _, text := range []string{"", "[系统] 假冒", strings.Repeat("🙂", maxMessageRunes+1)} {
		loopHTTP(t, s, map[string]any{"sessionId": draft.ID, "text": text}, 400)
	}
	loopHTTP(t, s, map[string]any{"sessionId": draft.ID, "text": "附件", "attachments": []string{"a", "b", "c", "d", "e", "f"}}, 400)
	loopHTTP(t, s, map[string]any{"sessionId": draft.ID, "text": "附件", "attachments": []string{"missing"}}, 400)
	loopHTTP(t, s, map[string]any{"sessionId": draft.ID, "text": "回复", "replyToMessageId": "missing"}, 400)
	if _, err := s.sessions.Archive(ctx, draft.ID); err != nil {
		t.Fatal(err)
	}
	loopHTTP(t, s, map[string]any{"sessionId": draft.ID, "text": "归档后留言"}, 409)
}

func TestIntegrationP1LoopRealRoutes(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "1")
	ctx := context.Background()
	mock := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"处理完成"}})
	s := newFollowupSite(t, mock)
	s.chat.taskSvc = nil
	for _, tc := range []struct{ text, title, reason string }{{"新建需求：授权清单", "授权清单", ""}, {"创建一个凭证核对子会话", "凭证核对", "created"}, {"凭证核对继续", "凭证核对", "existing"}, {"就在主会话回答，今天好吗？", "主会话", ""}} {
		out := loopHTTP(t, s, map[string]any{"text": tc.text}, 202)
		s.chat.wg.Wait()
		var scope string
		if err := s.db.QueryRow(ctx, "SELECT session_id FROM messages WHERE id=?", out["messageId"]).Scan(&scope); err != nil {
			t.Fatal(err)
		}
		if tc.title == "主会话" {
			if scope != "main" {
				t.Fatal(scope)
			}
			continue
		}
		child, err := s.sessions.Get(ctx, scope)
		if err != nil || child.Title != tc.title || child.ParentID != "main" {
			t.Fatal(child, err)
		}
		messages, err := s.chat.listMessages(ctx, scope)
		if err != nil || len(messages) < 2 {
			t.Fatal(messages, err)
		}
		if tc.reason != "" {
			var reason string
			if err := s.db.QueryRow(ctx, "SELECT reason FROM message_routes WHERE message_id=?", out["id"]).Scan(&reason); err != nil || reason != tc.reason {
				t.Fatal(reason, err)
			}
		}
	}
	cl, err := s.chat.startTurnInternal(nil, s.work, "[卡片操作] 说明", "", nil, "")
	if err != nil || cl.Role != RoleAgent {
		t.Fatal(cl, err)
	}
	s.chat.wg.Wait()
	if s.scalar(t, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='user'", s.work) != 0 {
		t.Fatal("internal control became user message")
	}
	for _, tc := range []struct {
		intent string
		dest   string
	}{{`{"route":"existing:foreign","confidence":1}`, "main"}, {`{"route":"new:凭证核对","confidence":1}`, "reuse"}, {`{"route":"new:候选","confidence":0.1}`, "main"}} {
		model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{tc.intent}}, llm.MockScript{Deltas: []string{"结果"}})
		s.chat.provider = loopProvider{model.Stream}
		out := loopHTTP(t, s, map[string]any{"text": "请判断归属"}, 202)
		s.chat.wg.Wait()
		var scope string
		if err := s.db.QueryRow(ctx, "SELECT session_id FROM messages WHERE id=?", out["id"]).Scan(&scope); err != nil {
			t.Fatal(err)
		}
		if tc.dest == "main" && scope != "main" || tc.dest == "reuse" && s.scalar(t, "SELECT COUNT(*) FROM sessions WHERE id=? AND title='凭证核对'", scope) != 1 {
			t.Fatal(tc, scope)
		}
	}
}

func TestIntegrationP1LoopToolBudgetAndDurableFailure(t *testing.T) {
	for _, mode := range []string{"successful summary", "empty final after progress", "provider error"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			call := llm.ToolCall{ID: "lookup", Type: "function", Function: llm.FunctionCall{Name: "read", Arguments: "{"}}
			scripts := make([]llm.MockScript, 0, maxModelSteps+1)
			for i := 0; i < maxModelSteps; i++ {
				call.ID = fmt.Sprintf("lookup-%d", i)
				step := llm.MockScript{ReasoningDeltas: []string{"核查"}, ToolCalls: []llm.ToolCall{call}, Usage: &llm.Usage{PromptTokens: 2, CompletionTokens: 1, TotalTokens: 3, Model: "local-script"}}
				if i == 0 && mode == "empty final after progress" {
					step.Deltas = []string{"@@CATEGORY: progress\n已开始"}
				}
				scripts = append(scripts, step)
			}
			final := llm.MockScript{Deltas: []string{"@@CATEGORY: progress\n最终汇总"}, ReasoningDeltas: []string{"收尾依据"}}
			if mode == "empty final after progress" {
				final = llm.MockScript{Deltas: []string{""}}
			}
			if mode == "provider error" {
				final = llm.MockScript{Err: errors.New("offline")}
			}
			model := llm.NewMockWithScripts(append(scripts, final)...)
			s := newFollowupSite(t, model)
			s.chat.taskSvc = nil
			loopHTTP(t, s, map[string]any{"sessionId": s.work, "text": "告诉我有何进展"}, 202)
			reply := loopLast(t, s, s.work)
			requests := model.Requests()
			if len(requests) != maxModelSteps+1 || len(requests[len(requests)-1].Tools) != 0 || strings.Contains(reply.Text, "@@CATEGORY") || strings.Contains(reply.Text, "核查") {
				t.Fatalf("%d requests reply=%+v", len(requests), reply)
			}
			if mode == "successful summary" {
				if reply.Status != StatusDone || reply.Text != "最终汇总" || reply.ReasoningContent != "收尾依据" {
					t.Fatal(reply)
				}
			} else if reply.Status != StatusError || !strings.Contains(reply.Text, "收尾失败") {
				t.Fatal(reply)
			}
			var status, modelName string
			var tokens int
			if err := s.db.QueryRow(ctx, "SELECT status,model,total_tokens FROM turn_metrics WHERE reply_id=?", reply.ID).Scan(&status, &modelName, &tokens); err != nil || status != reply.Status || tokens < 3*maxModelSteps || modelName != "local-script" {
				t.Fatal(status, modelName, tokens, err)
			}
			if s.scalar(t, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", eventlog.TypeReplyDone, reply.ID) != 1 {
				t.Fatal("missing single terminal event")
			}
		})
	}
}

type heldLoopModel struct {
	once   sync.Once
	opened chan struct{}
	events chan llm.Event
}

func (p *heldLoopModel) ModelName() string { return "quiet" }
func (p *heldLoopModel) Stream(context.Context, llm.ChatRequest) (<-chan llm.Event, error) {
	p.once.Do(func() { close(p.opened) })
	return p.events, nil
}
func TestIntegrationP1LoopSilentCancellationAndTimeout(t *testing.T) {
	for _, reason := range []string{"user_correct", "reply_idle_timeout"} {
		t.Run(reason, func(t *testing.T) {
			ctx := context.Background()
			p := &heldLoopModel{opened: make(chan struct{}), events: make(chan llm.Event)}
			s := newFollowupSite(t, p)
			s.chat.taskSvc = nil
			loopHTTP(t, s, map[string]any{"sessionId": s.work, "text": "长回复"}, 202)
			select {
			case <-p.opened:
			case <-time.After(2 * time.Second):
				t.Fatal("model not reached")
			}
			defer close(p.events)
			a := s.chat.findActive(s.work, "")
			if a == nil {
				t.Fatal("no active reply")
			}
			if reason == "reply_idle_timeout" {
				a.setTimeoutReason(reason)
				a.cancel()
			} else {
				if err := s.chat.correct(ctx, "main", "", a.ReplyID, ""); err != nil || a.ctx.Err() != nil {
					t.Fatal("cross-session stop")
				}
				if err := s.chat.correct(ctx, s.work, "", a.ReplyID, ""); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-a.done:
			case <-time.After(time.Second):
				t.Fatal("silent provider prevents cancellation")
			}
			reply := loopLast(t, s, s.work)
			desired := StatusRetracted
			if reason == "reply_idle_timeout" {
				desired = StatusFailed
			}
			if reply.Status != desired || reply.ID != a.ReplyID {
				t.Fatal(reply)
			}
			if desired == StatusRetracted && reply.Text != "" || desired == StatusFailed && !strings.Contains(reply.Text, "超时") {
				t.Fatal(reply.Text)
			}
			if s.scalar(t, "SELECT COUNT(*) FROM turn_metrics WHERE reply_id=?", reply.ID) != 1 {
				t.Fatal("missing terminal metrics")
			}
		})
	}
}

func loopExec(t *testing.T, s *followupSite, q string, args ...any) {
	t.Helper()
	if err := s.db.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err }); err != nil {
		t.Fatal(err)
	}
}
func TestIntegrationP1LoopPlanAndSpecialReplies(t *testing.T) {
	ctx := context.Background()
	s := newFollowupSite(t, llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"已说明"}}))
	for _, tc := range []struct{ text, category, part string }{
		{"清空项目数据", CategoryClarification, "先确认"},
		{"整理报告：\n1. 收集采购单\n2. 核对月账单\n3. 分析异常项\n4. 汇总交付物", CategoryProgress, "方案"},
		{"mock:workflow-2", CategoryProgress, "已拆解"},
		{"mock:team", CategoryProgress, "团队"},
		{"mock:effect-dup", CategoryConsultation, "已说明"},
		{"整理摘要", CategoryConsultation, "已说明"},
		{"OK", CategoryConsultation, "已说明"},
		{"不是这个意思", CategoryConsultation, "已说明"},
	} {
		loopHTTP(t, s, map[string]any{"sessionId": s.work, "text": tc.text}, 202)
		reply := loopLast(t, s, s.work)
		if reply.TaskPlan != nil {
			all, err := s.chat.listMessages(ctx, s.work)
			if err != nil {
				t.Fatal(err)
			}
			for i := len(all) - 1; i >= 0; i-- {
				if all[i].Role == RoleAgent && all[i].TaskPlan == nil {
					reply = all[i]
					break
				}
			}
		}
		if reply.Status != StatusDone || reply.Category != tc.category || !strings.Contains(reply.Text, tc.part) {
			t.Fatalf("%q: %+v", tc.text, reply)
		}
	}
	if s.scalar(t, "SELECT COUNT(*) FROM task_plans WHERE session_id=? AND status='pending'", s.work) == 0 {
		t.Fatal("missing confirmation card")
	}
	if s.scalar(t, "SELECT COUNT(*) FROM messages WHERE session_id='main'") != 0 {
		t.Fatal("parent acquired local work")
	}
	loopHTTP(t, s, map[string]any{"sessionId": "unknown", "text": "不应写入"}, 404)
	if s.scalar(t, "SELECT COUNT(*) FROM messages WHERE session_id='unknown'") != 0 {
		t.Fatal("orphan message")
	}
	if err := s.chat.correct(ctx, "", "existing-user-message", "", "编辑"); err == nil {
		t.Fatal("edits accepted")
	}
	before := s.scalar(t, "SELECT COUNT(*) FROM messages WHERE session_id=?", s.work)
	if err := s.chat.correct(ctx, s.work, "", "already-ended", "补充一条"); err != nil {
		t.Fatal(err)
	}
	s.chat.wg.Wait()
	if s.scalar(t, "SELECT COUNT(*) FROM messages WHERE session_id=?", s.work) != before+2 {
		t.Fatal("replacement lost")
	}
	if err := s.chat.correct(ctx, "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.chat.correct(ctx, s.work, "", "", "再补充"); err != nil {
		t.Fatal(err)
	}
	s.chat.wg.Wait()
}

func TestIntegrationP1LoopWriteAndPublicationFailures(t *testing.T) {
	for _, tc := range []struct {
		name, event, sql string
		code             int
		terminal         string
	}{
		{"turn", "", "BEFORE INSERT ON turns", 500, ""},
		{"user", "", "BEFORE INSERT ON messages WHEN NEW.role='user'", 500, ""},
		{"agent", "", "BEFORE INSERT ON messages WHEN NEW.role='agent'", 500, ""},
		{"user notification", eventlog.TypeMessageCreated, "", 500, ""},
		{"reply notification", eventlog.TypeReplyCreated, "", 500, ""},
		{"agent notification", "", "BEFORE INSERT ON events WHEN NEW.type='message.created' AND json_extract(NEW.payload,'$.role')='agent'", 500, ""},
		{"decision", "", "BEFORE INSERT ON decisions", 202, StatusDone},
		{"intent journal", eventlog.TypeIntentFrame, "", 202, StatusDone},
		{"decision journal", eventlog.TypeDecisionRecord, "", 202, StatusDone},
		{"thinking", eventlog.TypeStatus, "", 202, StatusDone},
		{"text append", "", "BEFORE UPDATE OF text ON messages", 202, StatusError},
		{"primary delta", eventlog.TypeReplyDelta, "", 202, StatusError},
		{"legacy delta", eventlog.TypeMessageDelta, "", 202, StatusError},
		{"reasoning journal", eventlog.TypeTraceReasoning, "", 202, StatusDone},
		{"reasoning persistence", "", "BEFORE UPDATE OF reasoning_content ON messages", 202, StatusDone},
		{"primary terminal", eventlog.TypeReplyDone, "", 202, StatusDone},
		{"legacy terminal", eventlog.TypeMessageDone, "", 202, StatusDone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newFollowupSite(t, llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n正文", "尾声"}, ReasoningDeltas: []string{"依据"}}))
			s.chat.taskSvc = nil
			stage := tc.sql
			if tc.event != "" {
				stage = "BEFORE INSERT ON events WHEN NEW.type='" + tc.event + "'"
			}
			loopExec(t, s, "CREATE TRIGGER p1_fault "+stage+" BEGIN SELECT RAISE(ABORT,'p1 persistence fault'); END")
			request := map[string]any{"sessionId": s.work, "text": "发给负责人", "clientMutationId": "admission-retry"}
			loopHTTP(t, s, request, tc.code)
			s.chat.wg.Wait()
			if len(s.chat.active) != 0 {
				t.Fatal("turn left running")
			}
			if tc.code == 202 {
				reply := loopLast(t, s, s.work)
				if reply.Status != tc.terminal {
					t.Fatalf("wanted %s got %+v", tc.terminal, reply)
				}
				if s.scalar(t, "SELECT COUNT(*) FROM turn_metrics WHERE reply_id=?", reply.ID) != 1 {
					t.Fatal("expected one terminal metrics row")
				}
				if tc.event != "" && s.scalar(t, "SELECT COUNT(*) FROM events WHERE type=?", tc.event) != 0 {
					t.Fatal("rejected event broadcast as durable")
				}
				if tc.name == "text append" && (reply.Text != "" || s.scalar(t, "SELECT first_token_at FROM turn_metrics WHERE reply_id=?", reply.ID) != 0) {
					t.Fatal("failed write reported first token")
				}
			}
			if tc.code == 500 {
				for _, table := range []string{"turn_metrics", "turns", "messages"} {
					if s.scalar(t, "SELECT COUNT(*) FROM "+table+" WHERE session_id=?", s.work) != 0 {
						t.Fatalf("failed admission left rows in %s", table)
					}
				}
				if s.scalar(t, "SELECT COUNT(*) FROM events WHERE type IN ('message.created','message.routed','reply.created') AND json_extract(payload,'$.sessionId')=?", s.work) != 0 {
					t.Fatal("incomplete admission published to subscribers")
				}
				loopExec(t, s, "DROP TRIGGER p1_fault")
				success := loopHTTP(t, s, request, 202)
				duplicate := loopHTTP(t, s, request, 202)
				s.chat.wg.Wait()
				if success["messageId"] != duplicate["messageId"] || duplicate["idempotent"] != true || s.scalar(t, "SELECT COUNT(*) FROM turns WHERE session_id=?", s.work) != 1 || s.scalar(t, "SELECT COUNT(*) FROM messages WHERE session_id=?", s.work) != 2 {
					t.Fatal("retry duplicated work", success, duplicate)
				}
			}
		})
	}
}

func TestIntegrationP1LoopStepEndMessages(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name             string
		prior, finalText string
		finalCall        bool
		status           string
	}{
		{"initial body then summary", "@@CATEGORY: requirement\n已接收。", "@@CATEGORY: progress\n\n全部结束。", false, StatusDone},
		{"final category only", "@@CATEGORY: progress\n已接收。", "@@CATEGORY: progress\n", false, StatusError},
		{"whitespace final", "@@CATEGORY: progress\n已接收。", "    ", false, StatusError},
		{"malformed provider still requests tools", "", "之前回复", true, StatusError},
		{"short preamble before budget", "收到。", "@@CATEGORY: progress\n\n完成", false, StatusDone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call := llm.ToolCall{ID: "q", Type: "function", Function: llm.FunctionCall{Name: "read", Arguments: "{"}}
			steps := make([]llm.MockScript, maxModelSteps)
			for i := range steps {
				steps[i] = llm.MockScript{ToolCalls: []llm.ToolCall{call}}
			}
			steps[0].Deltas = []string{tc.prior}
			final := llm.MockScript{Deltas: []string{tc.finalText}}
			if tc.finalCall {
				final.ToolCalls = []llm.ToolCall{{ID: "never", Type: "function", Function: llm.FunctionCall{Name: "actions_list", Arguments: "{}"}}}
			}
			model := llm.NewMockWithScripts(append(steps, final)...)
			s := newFollowupSite(t, model)
			s.chat.taskSvc = nil
			loopHTTP(t, s, map[string]any{"sessionId": s.work, "text": "工具结果"}, 202)
			reply := loopLast(t, s, s.work)
			if reply.Status != tc.status || strings.Contains(reply.Text, "@@CATEGORY") {
				t.Fatal(reply)
			}
			if tc.status == StatusError && !strings.Contains(reply.Text, "收尾失败") || tc.name == "initial body then summary" && (reply.Category != CategoryRequirement || !strings.Contains(reply.Text, "全部结束。")) || tc.name == "short preamble before budget" && !strings.Contains(reply.Text, "收到。") {
				t.Fatal(reply)
			}
			var used int
			if err := s.db.QueryRow(ctx, "SELECT COUNT(*) FROM events WHERE type='tool.call' AND json_extract(payload,'$.tool')='actions_list'").Scan(&used); err != nil || used != 0 {
				t.Fatal("tool executed after its budget", used, err)
			}
		})
	}
}

func TestIntegrationP1LoopDialogueCorrectionWhileProviderQuiet(t *testing.T) {
	ctx := context.Background()
	p := &heldLoopModel{opened: make(chan struct{}), events: make(chan llm.Event)}
	s := newFollowupSite(t, p)
	s.chat.taskSvc = nil
	loopHTTP(t, s, map[string]any{"sessionId": s.work, "text": "第一条"}, 202)
	<-p.opened
	a := s.chat.findActive(s.work, "")
	if a == nil {
		t.Fatal("no active turn")
	}
	s.chat.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"更正后回复"}})
	if err := s.chat.correct(ctx, s.work, "", a.ReplyID, "重答"); err != nil {
		t.Fatal(err)
	}
	close(p.events)
	last := loopLast(t, s, s.work)
	if last.Text != "更正后回复" || last.Status != StatusDone || s.scalar(t, "SELECT COUNT(*) FROM messages WHERE id=? AND status='retracted'", a.ReplyID) != 1 {
		t.Fatal(last)
	}
}

func newPersistedLoopTurn(t *testing.T, s *followupSite) *activeTurn {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	a := &activeTurn{ID: newID("turn"), ReplyID: newID("msg"), SessionID: s.work, UserMsgID: "turn-user", ctx: ctx, cancel: cancel, done: make(chan struct{}), StartedAt: time.Now().UnixMilli()}
	if err := s.store.Write(ctx, func(tx *sql.Tx) error {
		return insertTurn(ctx, tx, TurnRecord{ID: a.ID, SessionID: s.work, Status: "running", StartedAt: a.StartedAt})
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.chat.createMessage(ctx, Message{ID: a.ReplyID, SessionID: s.work, Role: RoleAgent, At: a.StartedAt, Status: StatusStreaming}); err != nil {
		t.Fatal(err)
	}
	return a
}
func TestIntegrationP1LoopInterruptedTerminals(t *testing.T) {
	for _, stage := range []string{"timeout preflight", "timeout after model", "timeout finish", "timeout fail", "timeout stream", "cancel finish", "cancel fail", "cancel stream", "error while streaming text", "failed done write", "failed retract write", "failed error state", "failed error primary event", "failed error legacy event", "failed retraction event", "canceled open stream", "failed open stream"} {
		t.Run(stage, func(t *testing.T) {
			ctx := context.Background()
			s := newFollowupSite(t, llm.NewMock())
			s.chat.taskSvc = nil
			a := newPersistedLoopTurn(t, s)
			wantStatus := StatusFailed
			wantEvent := eventlog.TypeReplyDone
			switch stage {
			case "timeout preflight", "timeout after model":
				if stage == "timeout preflight" {
					a.setTimeoutReason("reply_total_timeout")
				} else {
					s.chat.provider = loopProvider{func(context.Context, llm.ChatRequest) (<-chan llm.Event, error) {
						a.setTimeoutReason("reply_total_timeout")
						return loopStream(loopDelta("先前进度")), nil
					}}
				}
				s.chat.active[a.ReplyID] = a
				s.chat.wg.Add(1)
				s.chat.runTurn(a, Message{}, DecisionEnvelope{Kind: DecisionAnswer}, "继续")
			case "timeout finish", "timeout fail", "timeout stream":
				if !a.setTimeoutReason("reply_idle_timeout") || a.setTimeoutReason("new reason") {
					t.Fatal("timeout overwritten")
				}
				a.cancel()
				switch stage {
				case "timeout finish":
					s.chat.finish(a.ctx, a)
				case "timeout fail":
					s.chat.fail(a.ctx, a, errors.New("other"))
				case "timeout stream":
					s.chat.streamText(a.ctx, a, "进度")
				}
			case "cancel finish", "cancel fail", "cancel stream":
				a.cancel()
				wantStatus = StatusRetracted
				wantEvent = eventlog.TypeReplyRetracted
				switch stage {
				case "cancel finish":
					s.chat.finish(a.ctx, a)
				case "cancel fail":
					s.chat.fail(a.ctx, a, errors.New("other"))
				case "cancel stream":
					s.chat.streamText(a.ctx, a, "进度")
				}
			case "error while streaming text", "failed done write", "failed retract write", "failed error state":
				wantStatus = StatusError
				op := "UPDATE OF text"
				when := ""
				if stage == "failed done write" {
					op = "UPDATE OF status"
					when = " WHEN NEW.status='done'"
				}
				if stage == "failed error state" {
					op = "UPDATE OF status"
					when = " WHEN NEW.status='error'"
					wantStatus = StatusStreaming
					wantEvent = ""
				}
				loopExec(t, s, "CREATE TRIGGER interrupt_output BEFORE "+op+" ON messages"+when+" BEGIN SELECT RAISE(ABORT,'interrupted'); END")
				switch stage {
				case "error while streaming text":
					s.chat.streamText(ctx, a, "不能存入")
				case "failed done write":
					s.chat.finish(ctx, a)
				case "failed retract write":
					s.chat.retract(ctx, a, "user_correct")
				case "failed error state":
					s.chat.fail(ctx, a, errors.New("upstream"))
				}
			case "failed error primary event", "failed error legacy event", "failed retraction event":
				wantStatus = StatusError
				fault := eventlog.TypeReplyDone
				if stage == "failed error legacy event" {
					fault = eventlog.TypeMessageDone
				}
				if stage == "failed retraction event" {
					fault = eventlog.TypeReplyRetracted
					wantStatus = StatusRetracted
					wantEvent = ""
				} else if stage == "failed error primary event" {
					wantEvent = eventlog.TypeMessageDone
				}
				loopExec(t, s, "CREATE TRIGGER interrupt_event BEFORE INSERT ON events WHEN NEW.type='"+fault+"' BEGIN SELECT RAISE(ABORT,'event unavailable'); END")
				if stage == "failed retraction event" {
					s.chat.retract(ctx, a, "user_correct")
				} else {
					s.chat.fail(ctx, a, errors.New("upstream"))
				}
			case "canceled open stream", "failed open stream":
				wantStatus = StatusError
				s.chat.provider = loopProvider{func(context.Context, llm.ChatRequest) (<-chan llm.Event, error) {
					if stage == "canceled open stream" {
						a.cancel()
					}
					return nil, errors.New("rejected before stream")
				}}
				if stage == "canceled open stream" {
					wantStatus = StatusRetracted
					wantEvent = eventlog.TypeReplyRetracted
				}
				s.chat.active[a.ReplyID] = a
				s.chat.wg.Add(1)
				s.chat.runTurn(a, Message{}, DecisionEnvelope{Kind: DecisionAnswer}, "继续")
			}
			var actual string
			if err := s.db.QueryRow(ctx, "SELECT status FROM messages WHERE id=?", a.ReplyID).Scan(&actual); err != nil || actual != wantStatus {
				t.Fatal(actual, wantStatus, err)
			}
			if wantEvent != "" && s.scalar(t, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=? AND json_extract(payload,'$.sessionId')=?", wantEvent, a.ReplyID, s.work) != 1 {
				t.Fatal("incorrect terminal event")
			}
			if wantEvent == "" && s.scalar(t, "SELECT COUNT(*) FROM events WHERE type IN ('reply.done','message.done','reply.retracted') AND json_extract(payload,'$.id')=?", a.ReplyID) != 0 {
				t.Fatal("published a terminal status that was not durable")
			}
			if s.scalar(t, "SELECT COUNT(*) FROM turn_metrics WHERE reply_id=?", a.ReplyID) != 1 {
				t.Fatal("missing terminal metrics")
			}
		})
	}
}
func TestIntegrationP1LoopDegradedRoutingAndContext(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SIMO_AUTO_ROUTE", "1")
	for _, mode := range []string{"session create fails", "legacy fallback", "sessions offline", "no session subsystem", "draft materialization fails"} {
		t.Run(mode, func(t *testing.T) {
			s := newFollowupSite(t, llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"主会话收到"}}))
			s.chat.taskSvc = nil
			text := "创建一个核验子会话"
			body := map[string]any{"text": text}
			code := 202
			switch mode {
			case "session create fails", "legacy fallback", "draft materialization fails":
				if mode == "draft materialization fails" {
					d, err := s.sessions.CreateDraft(ctx, "main", "未激活")
					if err != nil {
						t.Fatal(err)
					}
					body["sessionId"] = d.ID
					code = 500
				}
				if mode == "legacy fallback" {
					text = "创建一个新需求"
					body["text"] = text
				}
				loopExec(t, s, "CREATE TRIGGER no_child BEFORE INSERT ON sessions BEGIN SELECT RAISE(ABORT,'sessions unavailable'); END")
			case "sessions offline":
				body["sessionId"] = s.work
				code = 500
				loopExec(t, s, "ALTER TABLE sessions RENAME TO offline_sessions")
			case "no session subsystem":
				s.chat.sessions = nil
			}
			loopHTTP(t, s, body, code)
			s.chat.wg.Wait()
			if code == 202 {
				last := loopLast(t, s, "main")
				if last.Status != StatusDone || last.SessionID != "main" || mode == "legacy fallback" && !strings.Contains(last.Text, "留在主会话") {
					t.Fatal(last)
				}
			}
			if code == 500 && s.scalar(t, "SELECT COUNT(*) FROM messages") != 0 {
				t.Fatal("failed routing wrote a message")
			}
		})
	}
}

func TestIntegrationP1LoopScopedRecallAndPlannerFallback(t *testing.T) {
	ctx := context.Background()
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"收到"}})
	s := newFollowupSite(t, model)
	mem := memory.New(s.store, s.events, platformlog.Discard())
	if err := s.db.Migrate(ctx, mem.ID(), mem.Migrations()); err != nil {
		t.Fatal(err)
	}
	s.chat.memory = mem
	job, err := s.tasks.Create(ctx, coretask.NewTask{SessionID: s.work, Title: "核查活动任务"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = mem.Submit(ctx, corememory.Candidate{Key: "release", Kind: corememory.KindFact, Mode: "assert", Scope: "task:" + job.ID, Source: corememory.SourceUser, Authority: corememory.AuthorityUserConfirmed, Content: "工单专属凭证 ZX31", Refs: []string{"session:" + s.work}})
	if err != nil {
		t.Fatal(err)
	}
	s.chat.reasoningByRole = map[string]string{"secretary": "medium"}
	loopHTTP(t, s, map[string]any{"sessionId": s.work, "text": "ZX31 的凭证是什么？"}, 202)
	loopLast(t, s, s.work)
	requests := model.Requests()
	last := requests[len(requests)-1]
	if last.ReasoningEffort != "medium" {
		t.Fatal(last.ReasoningEffort)
	}
	var recalled bool
	for _, msg := range last.Messages {
		if msg.Role == "system" && strings.Contains(msg.Content, "工单专属凭证 ZX31") {
			recalled = true
		}
	}
	if !recalled {
		t.Fatal("queued work memory unavailable to its owning session")
	}
	loopHTTP(t, s, map[string]any{"sessionId": "main", "text": "ZX31 的凭证是什么？"}, 202)
	loopLast(t, s, "main")
	requests = model.Requests()
	for _, msg := range requests[len(requests)-1].Messages {
		if strings.Contains(msg.Content, "工单专属凭证 ZX31") {
			t.Fatal("task memory leaked to root")
		}
	}
	for _, text := range []string{"偏好改成。", "记住？", "删除记忆：我喜欢咖啡。"} {
		loopHTTP(t, s, map[string]any{"sessionId": s.work, "text": text}, 202)
		reply := loopLast(t, s, s.work)
		if reply.Status != StatusDone {
			t.Fatal(reply)
		}
	}
	s.chat.taskSvc = struct{ coretask.Service }{s.tasks}
	a := &activeTurn{SessionID: s.work}
	if note, handled := s.chat.delegate(ctx, a, DecisionEnvelope{Kind: DecisionDelegate, TaskIntent: true}, "整理报告"); handled || note != "" {
		t.Fatal("legacy tasks started work without a plan")
	}
	s.chat.taskSvc = s.tasks
	if _, handled := s.chat.delegate(ctx, a, DecisionEnvelope{Kind: DecisionDelegate, TaskIntent: true}, "简单问候"); handled {
		t.Fatal("ordinary query became a task")
	}
	loopExec(t, s, "CREATE TRIGGER refuse_plan BEFORE INSERT ON task_plans BEGIN SELECT RAISE(ABORT,'planner unavailable'); END")
	note, handled := s.chat.delegate(ctx, a, DecisionEnvelope{Kind: DecisionDelegate, TaskIntent: true}, "请整理报告：\n1. 准备收据\n2. 核查差异\n3. 审查附件\n4. 输出清单")
	if !handled || !strings.Contains(note, "没有创建任务") || s.scalar(t, "SELECT COUNT(*) FROM tasks WHERE session_id=?", s.work) != 1 {
		t.Fatal(note, handled)
	}
}

func TestIntegrationP1LoopRoutedAttachmentsAreAtomic(t *testing.T) {
	for _, fault := range []string{"", "attachment", "route", "receipt", "missing receipt"} {
		t.Run(fault, func(t *testing.T) {
			s := newFollowupSite(t, llm.NewMock())
			ctx := context.WithValue(context.Background(), clientMutationKey{}, "batch")
			if fault != "missing receipt" {
				loopExec(t, s, "INSERT INTO client_mutations(id,session_id,message_id,created_at,updated_at) VALUES('batch','main','',1,1)")
			}
			att := Attachment{ID: "upload", Name: "附件.txt", RelPath: "uploads/附件.txt", Mime: "text/plain", Size: 18, CreatedAt: 1}
			loopExec(t, s, "INSERT INTO uploads(id,session_id,name,rel_path,mime,size,created_at) VALUES(?,?,?,?,?,?,?)", att.ID, s.work, att.Name, att.RelPath, att.Mime, att.Size, att.CreatedAt)
			switch fault {
			case "attachment":
				loopExec(t, s, "CREATE TRIGGER reject_attachment BEFORE INSERT ON message_attachments BEGIN SELECT RAISE(ABORT,'attachment rejected');END")
			case "route":
				loopExec(t, s, "CREATE TRIGGER reject_route BEFORE INSERT ON message_routes WHEN NEW.message_id='reply' BEGIN SELECT RAISE(ABORT,'route rejected');END")
			case "receipt":
				loopExec(t, s, "CREATE TRIGGER reject_receipt BEFORE UPDATE OF message_id ON client_mutations BEGIN SELECT RAISE(ABORT,'receipt rejected');END")
			}
			user := Message{ID: "user", SessionID: s.work, Role: RoleUser, Text: "附件在这", Status: StatusDone, RoutedFrom: "main", RoutedTo: s.work, At: 2, Attachments: []Attachment{att}}
			reply := Message{ID: "reply", SessionID: s.work, Role: RoleAgent, Status: StatusStreaming, RoutedFrom: "main", RoutedTo: s.work, At: 2}
			err := s.chat.admitTurn(ctx, TurnRecord{ID: "turn", SessionID: s.work, Status: "running", StartedAt: 2}, user, reply, "existing")
			if (err == nil) != (fault == "") {
				t.Fatal(fault, err)
			}
			n := 0
			if fault == "" {
				n = 1
			}
			if s.scalar(t, "SELECT COUNT(*) FROM turns") != n || s.scalar(t, "SELECT COUNT(*) FROM messages") != 2*n || s.scalar(t, "SELECT COUNT(*) FROM message_attachments") != n || s.scalar(t, "SELECT COUNT(*) FROM message_routes") != 2*n || s.scalar(t, "SELECT COUNT(*) FROM client_mutations WHERE message_id='user'") != n || s.scalar(t, "SELECT COUNT(*) FROM events WHERE type IN ('reply.created','message.created','message.routed')") != 4*n {
				t.Fatal("partial turn", fault)
			}
		})
	}
}

func TestIntegrationP1LoopCanceledBeforeRoutingDoesNotAdmitMessage(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "1")
	model := &heldLoopModel{opened: make(chan struct{}), events: make(chan llm.Event)}
	s := newFollowupSite(t, model)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer close(model.events)
	completed := make(chan error, 1)
	go func() { _, err := s.chat.startTurn(ctx, "main", "请判断归属", "", nil, ""); completed <- err }()
	select {
	case <-model.opened:
	case <-time.After(time.Second):
		t.Fatal("route classification did not start")
	}
	cancel()
	select {
	case err := <-completed:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("routing waited for an unavailable provider")
	}
	if s.scalar(t, "SELECT COUNT(*) FROM messages") != 0 || s.scalar(t, "SELECT COUNT(*) FROM turns") != 0 {
		t.Fatal("canceled request left chat state")
	}
}

type checkpointFault struct{ chatEvents }

func (p checkpointFault) AppendWith(ctx context.Context, entries []eventlog.Entry, write func(*sql.Tx) error) ([]eventlog.Event, error) {
	// Inject the post-commit failure at admission, independently of subsequent
	// stream batches written by the accepted turn.
	if write == nil {
		return p.chatEvents.AppendWith(ctx, entries, nil)
	}
	durable, err := p.chatEvents.AppendWith(ctx, entries, write)
	if err != nil {
		return durable, err
	}
	return durable, errors.New("injected checkpoint fault after commit")
}
func TestIntegrationP1LoopRetryAfterDurableCommit(t *testing.T) {
	s := newFollowupSite(t, llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"已答复"}}))
	s.chat.taskSvc = nil
	s.chat.events = checkpointFault{s.events}
	request := map[string]any{"sessionId": s.work, "text": "查一笔单据", "clientMutationId": "after-commit"}
	first := loopHTTP(t, s, request, 202)
	retry := loopHTTP(t, s, request, 202)
	reply := loopLast(t, s, s.work)
	if first["messageId"] != retry["messageId"] || retry["idempotent"] != true || reply.Text != "已答复" || reply.Status != StatusDone || s.scalar(t, "SELECT COUNT(*) FROM turns WHERE session_id=?", s.work) != 1 {
		t.Fatal(first, retry, reply)
	}
	if s.scalar(t, "SELECT COUNT(*) FROM events WHERE type='reply.created' AND json_extract(payload,'$.sessionId')=?", s.work) != 1 {
		t.Fatal("missing durable reply creation")
	}
}

type disconnectAfterCommit struct {
	chatEvents
	cancel context.CancelFunc
}

func (p disconnectAfterCommit) AppendWith(ctx context.Context, entries []eventlog.Entry, write func(*sql.Tx) error) ([]eventlog.Event, error) {
	ev, err := p.chatEvents.AppendWith(ctx, entries, write)
	if err == nil {
		p.cancel()
	}
	return ev, err
}
func TestIntegrationP1LoopDisconnectedRequestCompletesAcceptedMemory(t *testing.T) {
	s := newFollowupSite(t, llm.NewMock())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mem := memory.New(s.store, s.events, platformlog.Discard())
	if err := s.db.Migrate(ctx, mem.ID(), mem.Migrations()); err != nil {
		t.Fatal(err)
	}
	s.chat.memory = mem
	s.chat.events = disconnectAfterCommit{s.events, cancel}
	id, _, err := s.chat.startTurnIdempotent(ctx, "disconnect", s.work, "记住：票据到期日是周三", "", nil, "", true)
	if err != nil || id == "" || ctx.Err() == nil {
		t.Fatal(id, ctx.Err(), err)
	}
	reply := loopLast(t, s, s.work)
	if !strings.Contains(reply.Text, "已记住") || reply.Status != StatusDone {
		t.Fatal(reply)
	}
	retry := loopHTTP(t, s, map[string]any{"sessionId": s.work, "text": "记住：票据到期日是周三", "clientMutationId": "disconnect"}, 202)
	items, err := mem.Items(context.Background(), corememory.ItemFilter{Scope: corememory.ScopeGlobal, Limit: 10})
	if retry["messageId"] != id || retry["idempotent"] != true || err != nil || len(items) != 1 || items[0].Version != 1 {
		t.Fatal(retry, items, err)
	}
}
