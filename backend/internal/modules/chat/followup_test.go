package chat

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/core/module"
	"simo/internal/core/store"
	coretask "simo/internal/core/task"
	"simo/internal/modules/sessions"
	"simo/internal/modules/tasks"
	"simo/internal/platform/llm"
	platformlog "simo/internal/platform/log"
	"simo/internal/platform/sqlite"
	"simo/internal/platform/workspace"
)

type followupRecorder struct {
	request coretask.FollowupRequest
	err     error
}

func (r *followupRecorder) ProposeFollowup(_ context.Context, req coretask.FollowupRequest) (coretask.Followup, error) {
	r.request = req
	return coretask.Followup{Status: "active", Title: req.Title}, r.err
}

func TestUnitFollowupDecisionAndEvidence(t *testing.T) {
	ctx := context.Background()
	kids := []followupChild{{ID: "local", Title: "支出复核", IssueKey: "支出差额"}}
	if mockOwnerDecision("我授权你将将来发现的问题交给子会话。先准备季度报告。", kids).Title != "" {
		t.Fatal("conditional permission started work")
	}
	if mockOwnerDecision("日常补充，先按现有步骤办。", nil).Title != "" {
		t.Fatal("routine progress started work")
	}
	input := "我授权你在子会话跟进。发现独立事项：支出复核。新凭证 HT-9。"
	decision := mockOwnerDecision(input, kids)
	if decision.IssueKey != "支出差额" || decision.ExistingChildID != "local" {
		t.Fatal(decision)
	}
	for _, test := range []struct {
		name           string
		change         func(*followupDecision)
		authority      string
		ok, authorized bool
	}{
		{"explicit", func(*followupDecision) {}, input, true, true},
		{"no-grant", func(d *followupDecision) { d.GrantQuote = "我授权你在另一个子会话核查" }, input, true, false},
		{"foreign-child", func(d *followupDecision) { d.ExistingChildID = "sibling" }, input, false, false},
		{"empty-goal", func(d *followupDecision) { d.Title = "  " }, input, false, false},
		{"too-long", func(d *followupDecision) { d.Summary = strings.Repeat("线", 1501) }, input, false, false},
		{"explicit-local", func(*followupDecision) {}, "请留在本会话。", false, false},
		{"reuse-only", func(d *followupDecision) { d.ExistingChildID = "" }, "请只复用已有子会话，不要新建。", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := decision
			test.change(&c)
			svc := &followupRecorder{}
			_, err := submitFollowup(ctx, svc, coretask.FollowupRequest{SourceSessionID: "source", SourceMessageID: "m"}, c, test.authority, kids)
			if (err == nil) != test.ok || svc.request.Authorized != test.authorized {
				t.Fatalf("request %+v err %v", svc.request, err)
			}
		})
	}
	if mockOwnerDecision("请留在当前会话。发现独立事项：复核。", nil).Title != "" {
		t.Fatal("local ignored")
	}
	if got := mockOwnerDecision("需要独立核查：数据版本。原案继续", nil); got.Title != "数据版本" {
		t.Fatal(got)
	}
	for _, status := range []string{"active", "pending", "rejected", "unknown"} {
		if followupNote(coretask.Followup{Status: status, Title: "测试"}) == "" {
			t.Fatal(status)
		}
	}
	if _, err := parseOwnerDecision("{bad}"); err == nil {
		t.Fatal("malformed decision")
	}
	if _, err := parseOwnerDecision("```json\n{}\n```"); err != nil {
		t.Fatal(err)
	}
	if !isWSEventType(eventlog.TypeFollowupUpdated) {
		t.Fatal("missing browser invalidation event")
	}
}

type followupSite struct {
	chat     *Module
	tasks    *tasks.Module
	sessions *sessions.Module
	db       *sqlite.DB
	store    *store.Store
	events   *eventlog.Logger
	work     string
}

func newFollowupSite(t *testing.T, provider llm.Provider) *followupSite {
	t.Helper()
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "simo-followup-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	db, err := sqlite.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	st := store.New(db)
	events := eventlog.New(st)
	log := platformlog.Discard()
	ws, err := workspace.New(dir, filepath.Join(dir, "workspace"), filepath.Join(dir, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	tm := tasks.New(st, events, log, ws)
	tm.StartDelay = time.Hour
	sm := sessions.New(st, log, sessions.Options{Events: events, Tasks: tm, Workspace: ws})
	tm.SetSessions(sm)
	cm := New(st, events, provider, tm, nil, ws, log, Options{Sessions: sm, Spec: sm})
	if err := db.Migrate(ctx, "eventlog", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	for _, mod := range []module.Module{sm, cm, tm} {
		if err := db.Migrate(ctx, mod.ID(), mod.Migrations()); err != nil {
			t.Fatal(err)
		}
	}
	if err := tm.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cm.wg.Wait()
		if err := tm.Stop(ctx); err != nil {
			t.Error(err)
		}
	})
	child, err := sm.Create(ctx, "main", "项目执行")
	if err != nil {
		t.Fatal(err)
	}
	return &followupSite{chat: cm, tasks: tm, sessions: sm, db: db, store: st, events: events, work: child.ID}
}
func (s *followupSite) submit(t *testing.T, text string) Message {
	t.Helper()
	msg, err := s.chat.startTurnExplicit(context.Background(), s.work, text, "", nil, "", true)
	if err != nil {
		t.Fatal(err)
	}
	s.chat.wg.Wait()
	return msg
}
func (s *followupSite) scalar(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestIntegrationFollowupFromUserAndRootIsolation(t *testing.T) {
	ctx := context.Background()
	s := newFollowupSite(t, llm.NewMock())
	original := s.submit(t, "发现独立事项：凭证复核。我授权你在子会话跟进。凭证为 HT-42。")
	var f coretask.Followup
	err := s.db.QueryRow(ctx, `SELECT child_session_id,source_message_id,task_id,status FROM session_followups WHERE source_session_id=?`, s.work).Scan(&f.ChildSessionID, &f.SourceMessageID, &f.TaskID, &f.Status)
	if err != nil {
		t.Fatal(err)
	}
	if f.SourceMessageID != original.ID || f.ChildSessionID == s.work || f.Status != "active" || f.TaskID == "" {
		t.Fatal(f)
	}
	s.submit(t, "凭证复核收到新凭证 HT-43，请复用已有子会话跟进。")
	if s.scalar(t, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", s.work) != 1 || s.scalar(t, "SELECT COUNT(*) FROM tasks WHERE session_id=?", f.ChildSessionID) != 1 {
		t.Fatal("duplicate branch or active task")
	}
	if s.scalar(t, `SELECT COUNT(*) FROM messages WHERE session_id=? AND text LIKE '%HT-43%'`, f.ChildSessionID) == 0 {
		t.Fatal("new evidence absent from existing child")
	}
	for _, table := range []string{"messages", "tasks", "turns"} {
		if s.scalar(t, "SELECT count(*) FROM "+table+" WHERE session_id='main'") != 0 {
			t.Fatal("structural root received", table)
		}
	}
	if s.scalar(t, "SELECT COUNT(*) FROM messages WHERE id=? AND session_id=?", original.ID, s.work) != 1 {
		t.Fatal("source message moved")
	}
	s.submit(t, "留在当前会话。发现独立事项：另一线索。")
	if s.scalar(t, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", s.work) != 1 {
		t.Fatal("local-only created child")
	}
}

// This provider drives the same tool protocol as a real model. The first task
// reports a newly discovered issue while it is running, resumes after the tool,
// and reaches its own result independently of the child.
type progressModel struct {
	mu        sync.Mutex
	calls     []llm.ChatRequest
	title     string
	authority string
	decision  bool
}

func (p *progressModel) ModelName() string { return "test-owner" }
func (p *progressModel) Stream(_ context.Context, r llm.ChatRequest) (<-chan llm.Event, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, r)
	ch := make(chan llm.Event, 3)
	defer close(ch)
	if strings.HasPrefix(r.Messages[0].Content, "判断用户消息") {
		ch <- llm.Event{Kind: llm.KindDelta, Delta: `{}`}
		ch <- llm.Event{Kind: llm.KindDone}
		return ch, nil
	}
	if strings.Contains(r.Messages[0].Content, "本次授权的输入为当前跟进任务") {
		ch <- llm.Event{Kind: llm.KindDelta, Delta: "凭证核查完毕。"}
	} else if !p.decision {
		d := followupDecision{IssueKey: "预算差额", Title: p.title, Summary: "本轮核对发现支出高于预算两万元，需核查凭证。", GrantQuote: p.authority}
		raw, _ := json.Marshal(d)
		call := llm.ToolCall{ID: "progress-1", Function: llm.FunctionCall{Name: "follow_up", Arguments: string(raw)}}
		ch <- llm.Event{Kind: llm.KindToolCall, ToolCall: &call}
		p.decision = true
	} else {
		ch <- llm.Event{Kind: llm.KindDelta, Delta: "原任务继续并已核对其他记录。"}
	}
	ch <- llm.Event{Kind: llm.KindDone}
	return ch, nil
}
func TestIntegrationFollowupAtRunningTaskProgress(t *testing.T) {
	ctx := context.Background()
	grant := "我授权你在子会话独立跟进此预算差额。"
	p := &progressModel{title: "预算差额", authority: grant}
	s := newFollowupSite(t, p)
	user := s.submit(t, "请生成预算核对报告。"+grant+"1. 整理记录 2. 比较支出 3. 汇总结论。")
	var id string
	if err := s.db.QueryRow(ctx, "SELECT id FROM task_plans WHERE session_id=?", s.work).Scan(&id); err != nil {
		t.Fatal(err)
	}
	s.tasks.SetExecutor(s.chat)
	s.tasks.StartDelay = 0
	events, unsubscribe := s.chat.events.Subscribe(ctx)
	defer unsubscribe()
	_, jobs, err := s.tasks.ConfirmTaskPlan(ctx, s.work, id)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("plan %v %v", jobs, err)
	}
	task := jobs[0]
	completed := map[string]bool{}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for len(completed) < 2 {
		select {
		case ev := <-events:
			if ev.Type != eventlog.TypeMessageCreated {
				continue
			}
			var notice struct{ Text, TaskID string }
			if json.Unmarshal(ev.Payload, &notice) == nil && strings.HasPrefix(notice.Text, "任务结束") {
				completed[notice.TaskID] = true
			}
		case <-deadline.C:
			t.Fatalf("did not receive both terminal notices: %v", completed)
		}
	}
	original, err := s.tasks.Get(ctx, task.ID)
	if err != nil || original.Status != coretask.StatusDone || !strings.Contains(original.Summary, "原任务继续") {
		t.Fatalf("original job: %+v err=%v", original, err)
	}
	if s.scalar(t, `SELECT COUNT(*) FROM session_followups WHERE source_task_id=? AND status='active'`, task.ID) != 1 || s.scalar(t, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", s.work) != 1 {
		t.Fatal("expected one progress-triggered branch")
	}
	if s.scalar(t, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='user' AND id<>?", s.work, user.ID) != 0 || s.scalar(t, "SELECT COUNT(*) FROM turns WHERE session_id='main'") != 0 {
		t.Fatal("spurious user or main turn")
	}
	good := false
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, req := range p.calls {
		for _, msg := range req.Messages {
			if msg.Role == "tool" && strings.Contains(msg.Content, "已交给子会话") {
				good = true
			}
		}
	}
	if !good {
		t.Fatal("owner received no handoff result")
	}
}

type ownerProviderError struct{}

func (ownerProviderError) ModelName() string { return "unavailable" }
func (ownerProviderError) Stream(context.Context, llm.ChatRequest) (<-chan llm.Event, error) {
	return nil, errors.New("model unavailable")
}

func TestUnitFollowupProviderBoundaries(t *testing.T) {
	ctx := context.Background()
	user := Message{Role: RoleUser, Text: "ordinary", SessionID: "work"}
	m := &Module{provider: ownerProviderError{}}
	if _, err := m.modelOwnerDecision(ctx, nil, user, nil); err == nil {
		t.Fatal("unavailable provider")
	}
	for _, tc := range []struct {
		label     string
		script    llm.MockScript
		cancelled bool
	}{
		{"error", llm.MockScript{Err: errors.New("interrupted")}, false},
		{"oversize", llm.MockScript{Deltas: []string{strings.Repeat("x", 16001)}}, false},
		{"cancel", llm.MockScript{Delay: time.Hour}, true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			c, cancel := context.WithCancel(ctx)
			defer cancel()
			if tc.cancelled {
				cancel()
			}
			m := &Module{provider: llm.NewMockWithScripts(tc.script)}
			if _, err := m.modelOwnerDecision(c, nil, user, []followupChild{{ID: "direct", Title: "timing", IssueKey: "release"}}); err == nil {
				t.Fatal("unexpected decision")
			}
		})
	}
	if note, ok := m.followupFromMessage(ctx, nil, user); note != "" || ok {
		t.Fatal(note, ok)
	}
	if v := ownerContext("reviewer", []followupChild{{ID: "child", Title: "核对", IssueKey: "凭证"}}); !strings.Contains(v, "reviewer") || !strings.Contains(v, "凭证") {
		t.Fatal(v)
	}
	var svc followupRecorder
	for _, arguments := range []string{"unfinished", `{"issueKey":"x"}`} {
		call := llm.ToolCall{Function: llm.FunctionCall{Name: "follow_up", Arguments: arguments}}
		if s := m.reportTaskFollowup(ctx, &svc, coretask.Task{ID: "r", Attempt: 2}, 1, call, "", nil); !strings.HasPrefix(s, "Error:") {
			t.Fatal(s)
		}
	}
	for _, tool := range []string{"read", "grep", "pwsh", "actions_invoke", "web_fetch", "write"} {
		if followupToolAllowed(followupWorkTools(toolDefinitions()), tool) {
			t.Error("inherited tool rights:", tool)
		}
	}
	for _, tool := range []string{"make_xlsx", "make_docx", "make_pdf", "make_image", "make_pptx"} {
		if !followupToolAllowed(followupWorkTools(toolDefinitions()), tool) {
			t.Error("missing scoped delivery:", tool)
		}
	}
}

func TestIntegrationFollowupModelScopedMessageAndConfirmation(t *testing.T) {
	ctx := context.Background()
	auth := "我授权你在子会话跟进。"
	decision := followupDecision{IssueKey: "发票", Title: "发票核验", Summary: "检查本条发票的金额。", GrantQuote: "未授出的权限"}
	raw, _ := json.Marshal(decision)
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{string(raw)}})
	s := newFollowupSite(t, struct{ llm.Provider }{model})
	s.submit(t, "发票金额尚待核实。")
	var plan string
	if err := s.db.QueryRow(ctx, `SELECT plan_id FROM session_followups WHERE status='pending' AND source_session_id=?`, s.work).Scan(&plan); err != nil {
		t.Fatal(err)
	}
	if s.scalar(t, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", s.work) != 0 {
		t.Fatal("work ran before approval")
	}
	if _, err := s.tasks.RejectTaskPlan(ctx, s.work, plan, "本事项留在本地"); err != nil {
		t.Fatal(err)
	}
	if s.scalar(t, "SELECT COUNT(*) FROM tasks") != 0 {
		t.Fatal("rejection created work")
	}
	other, err := s.sessions.Create(ctx, "main", "别的工作")
	if err != nil {
		t.Fatal(err)
	}
	decision.ExistingChildID = other.ID
	decision.GrantQuote = auth
	decision.IssueKey = "外部"
	raw, _ = json.Marshal(decision)
	model.SetScripts(llm.MockScript{Deltas: []string{string(raw)}})
	s.submit(t, auth+"这项线索需要核对。")
	if s.scalar(t, "SELECT COUNT(*) FROM session_followups") != 1 {
		t.Fatal("unrelated branch received evidence")
	}
}

// Use a second module instance as the real task executor so deterministic test
// replies can be paused while an independent HTTP/chat-originated turn completes.
type slowFollowupModel struct {
	first   sync.Once
	entered chan struct{}
	resume  chan struct{}
}

func (p *slowFollowupModel) ModelName() string { return "scoped-followup" }
func (p *slowFollowupModel) Stream(ctx context.Context, r llm.ChatRequest) (<-chan llm.Event, error) {
	ch := make(chan llm.Event, 2)
	var initial bool
	p.first.Do(func() { initial = true; close(p.entered) })
	go func() {
		defer close(ch)
		if initial {
			select {
			case <-ctx.Done():
				return
			case <-p.resume:
			}
		}
		text := "处理第一个凭证。"
		for _, m := range r.Messages {
			if strings.Contains(m.Content, "HT-43") {
				text = "已接收第二条凭证 HT-43。"
			}
			if strings.Contains(m.Content, "HT-44") {
				text = "已接收后续凭证 HT-44。"
			}
		}
		ch <- llm.Event{Kind: llm.KindDelta, Delta: text}
		ch <- llm.Event{Kind: llm.KindDone}
	}()
	return ch, nil
}
func TestIntegrationFollowupEvidenceArrivingDuringLastModelRound(t *testing.T) {
	s := newFollowupSite(t, llm.NewMock())
	p := &slowFollowupModel{entered: make(chan struct{}), resume: make(chan struct{})}
	executor := New(s.store, s.events, p, s.tasks, nil, s.chat.sandbox, platformlog.Discard(), Options{Sessions: s.sessions})
	s.tasks.SetExecutor(executor)
	s.tasks.StartDelay = 0
	events, stop := s.chat.events.Subscribe(context.Background())
	defer stop()
	s.submit(t, "发现独立事项：凭证复核。我授权你在子会话跟进。凭证 HT-42。")
	select {
	case <-p.entered:
	case <-time.After(5 * time.Second):
		var records, jobs, notes string
		_ = s.db.QueryRow(context.Background(), `SELECT COALESCE(group_concat(status||'/'||summary),'') FROM session_followups`).Scan(&records)
		_ = s.db.QueryRow(context.Background(), `SELECT COALESCE(group_concat(status||'/'||summary),'') FROM tasks`).Scan(&jobs)
		_ = s.db.QueryRow(context.Background(), `SELECT COALESCE(group_concat(text),'') FROM messages`).Scan(&notes)
		t.Fatalf("first worker never received its input; links=%q tasks=%q messages=%q", records, jobs, notes)
	}
	s.submit(t, "凭证复核收到新凭证 HT-43，请复用已有子会话跟进。")
	close(p.resume)
	awaitResult := func(contains string) {
		t.Helper()
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case ev := <-events:
				if ev.Type == eventlog.TypeMessageCreated {
					var n struct{ Text string }
					if json.Unmarshal(ev.Payload, &n) == nil && strings.HasPrefix(n.Text, "任务结束") && strings.Contains(n.Text, contains) {
						return
					}
				}
			case <-deadline.C:
				t.Fatalf("no terminal notice with %q", contains)
			}
		}
	}
	awaitResult("已接收第二条凭证 HT-43")
	if s.scalar(t, "SELECT count(*) FROM tasks WHERE kind='followup'") != 1 {
		t.Fatal("two active jobs for compatible inputs")
	}
	s.submit(t, "凭证复核收到新凭证 HT-44，请复用已有子会话跟进。")
	awaitResult("已接收后续凭证 HT-44")
	if s.scalar(t, "SELECT count(*) FROM sessions WHERE parent_id=?", s.work) != 1 || s.scalar(t, "SELECT count(*) FROM tasks WHERE kind='followup'") != 2 {
		t.Fatal("late evidence should continue in original branch")
	}
}

func TestIntegrationFollowupUsesChildOwnerAndLimitedEvidence(t *testing.T) {
	s := newFollowupSite(t, llm.NewMock())
	ctx := context.Background()
	s.submit(t, "本会话还有独立的日历记录 CANARY-OTHER-ITEM，不在本次核验范围。")
	dest, err := s.sessions.Create(ctx, s.work, "收款核验")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.sessions.SetOwner(ctx, dest.ID, "reviewer"); err != nil {
		t.Fatal(err)
	}
	// The provider deliberately asks for a read-only catalog action that was not
	// offered in this handoff. Even a well-formed call must stay inside its grant.
	model := llm.NewMockWithScripts(llm.MockScript{ToolCalls: []llm.ToolCall{{ID: "out-of-scope", Type: "function", Function: llm.FunctionCall{Name: "actions_describe", Arguments: `{"name":"session.create"}`}}}}, llm.MockScript{Deltas: []string{"核验完成，凭证编号 E-17。"}})
	executor := New(s.store, s.events, model, s.tasks, nil, s.chat.sandbox, platformlog.Discard(), Options{Sessions: s.sessions})
	s.tasks.SetExecutor(executor)
	s.tasks.StartDelay = 0
	events, stop := s.chat.events.Subscribe(ctx)
	defer stop()
	u := s.submit(t, "收款核验新增凭证 E-17，请复用已有子会话跟进此凭证。")
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	seen := false
	for !seen {
		select {
		case ev := <-events:
			if ev.Type == eventlog.TypeMessageCreated {
				var m struct{ Text, SessionID string }
				if json.Unmarshal(ev.Payload, &m) == nil && m.SessionID == dest.ID && strings.HasPrefix(m.Text, "任务结束") {
					seen = true
				}
			}
		case <-deadline.C:
			t.Fatal("child produced no terminal report")
		}
	}
	requests := model.Requests()
	if len(requests) != 2 {
		t.Fatalf("unexpected worker rounds %d", len(requests))
	}
	var source, owner, denial bool
	for _, r := range requests {
		for _, m := range r.Messages {
			if strings.Contains(m.Content, "CANARY-OTHER-ITEM") {
				t.Fatalf("unrelated local history leaked to child")
			}
			source = source || strings.Contains(m.Content, u.ID)
			owner = owner || strings.Contains(m.Content, "审校（reviewer）")
			denial = denial || (m.Role == "tool" && strings.Contains(m.Content, "code=denied_tool"))
		}
	}
	if !source || !owner || !denial {
		t.Fatalf("source=%v owner=%v denied=%v", source, owner, denial)
	}
}

func TestIntegrationFollowupModelCannotExpandNamedUserGrant(t *testing.T) {
	const message = "发票核对和合同复核分别发现差异。我授权你在子会话跟进发票核对。"
	for _, tc := range []struct{ title, quote, state string }{
		{"合同复核", "我授权你在子会话跟进", "pending"},
		{"合同复核", "我授权你在子会话跟进发票核对", "pending"},
		{"发票核对", "我授权你在子会话跟进发票核对", "active"},
	} {
		t.Run(tc.title+tc.quote, func(t *testing.T) {
			decision := followupDecision{IssueKey: tc.title, Title: tc.title, Summary: "复核" + tc.title + "的具体差异。", GrantQuote: tc.quote}
			data, err := json.Marshal(decision)
			if err != nil {
				t.Fatal(err)
			}
			model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{string(data)}})
			site := newFollowupSite(t, struct{ llm.Provider }{model})
			user := site.submit(t, message)
			var state string
			var child, task string
			if err := site.db.QueryRow(context.Background(), "SELECT status,child_session_id,task_id FROM session_followups WHERE source_session_id=? AND source_message_id=?", site.work, user.ID).Scan(&state, &child, &task); err != nil {
				t.Fatal(err)
			}
			if state != tc.state || (child != "") != (tc.state == "active") || (task != "") != (tc.state == "active") {
				t.Fatalf("target=%q grant=%q produced %s child=%q task=%q", tc.title, tc.quote, state, child, task)
			}
		})
	}
}
