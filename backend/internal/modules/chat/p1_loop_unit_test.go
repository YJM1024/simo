package chat

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	corememory "simo/internal/core/memory"
	coresession "simo/internal/core/session"
	corespec "simo/internal/core/spec"
	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
	platformlog "simo/internal/platform/log"
	"simo/internal/platform/tokenmeter"
)

// loopStore uses a scripted SQL driver, so the unit tests can observe writes
// and insert precise failures without starting SQLite or another module.
type loopStore struct{ *sql.DB }

func (s loopStore) Write(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}
func (s loopStore) Query(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return s.QueryContext(ctx, q, args...)
}
func (s loopStore) QueryRow(ctx context.Context, q string, args ...any) *sql.Row {
	return s.QueryRowContext(ctx, q, args...)
}

type loopEvent struct {
	typ  string
	data any
}
type loopEvents struct {
	chatEvents
	store         chatStore
	checkpointErr error
	entries       []loopEvent
	fail          string
}

func (s *loopEvents) Append(ctx context.Context, typ string, data any) (eventlog.Event, error) {
	if err := ctx.Err(); err != nil {
		return eventlog.Event{}, err
	}
	if typ == s.fail {
		return eventlog.Event{}, errors.New("event store offline")
	}
	s.entries = append(s.entries, loopEvent{typ, data})
	return eventlog.Event{}, nil
}
func (s *loopEvents) AppendWith(ctx context.Context, entries []eventlog.Entry, write func(*sql.Tx) error) ([]eventlog.Event, error) {
	err := s.store.Write(ctx, func(tx *sql.Tx) error {
		if err := write(tx); err != nil {
			return err
		}
		for _, e := range entries {
			if e.Type == s.fail {
				return errors.New("journal unavailable")
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	result := make([]eventlog.Event, len(entries))
	for i, e := range entries {
		if s.checkpointErr == nil {
			s.entries = append(s.entries, loopEvent{e.Type, e.Payload})
		}
		result[i] = eventlog.Event{ID: int64(i + 1), Type: e.Type}
	}
	return result, s.checkpointErr
}

func (s *loopEvents) kinds() []string {
	var result []string
	for _, event := range s.entries {
		result = append(result, event.typ)
	}
	return result
}

type loopFixture struct {
	m      *Module
	sql    sqlmock.Sqlmock
	events *loopEvents
}

func unitLoop(t *testing.T) loopFixture {
	t.Helper()
	db, sqlScript, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := sqlScript.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
		_ = db.Close()
	})
	m := New(nil, nil, nil, nil, tokenmeter.New(), nil, platformlog.Discard(), Options{})
	events := &loopEvents{store: loopStore{db}}
	m.store = loopStore{db}
	m.events = events
	return loopFixture{m, sqlScript, events}
}
func (f loopFixture) write(q string, args ...driver.Value) {
	f.sql.ExpectBegin()
	e := f.sql.ExpectExec(q)
	if len(args) > 0 {
		e.WithArgs(args...)
	}
	e.WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectCommit()
}
func (f loopFixture) writeError(q string) {
	f.sql.ExpectBegin()
	f.sql.ExpectExec(q).WillReturnError(errors.New("write failed"))
	f.sql.ExpectRollback()
}
func (f loopFixture) emptyHistory(session string) {
	f.sql.ExpectQuery("SELECT id, session_id, role, text").WithArgs(session).WillReturnRows(sqlmock.NewRows([]string{"id"}))
}
func (f loopFixture) category(category string) {
	f.write("UPDATE messages SET category", category, "reply")
}
func (f loopFixture) delta(text string) { f.write("UPDATE messages SET text = text", text, "reply") }

type loopProvider struct {
	stream func(context.Context, llm.ChatRequest) (<-chan llm.Event, error)
}

func (p loopProvider) ModelName() string { return "scripted-owner" }
func (p loopProvider) Stream(ctx context.Context, r llm.ChatRequest) (<-chan llm.Event, error) {
	return p.stream(ctx, r)
}
func loopStream(events ...llm.Event) <-chan llm.Event {
	ch := make(chan llm.Event, len(events))
	for _, e := range events {
		ch <- e
	}
	close(ch)
	return ch
}
func loopDelta(text string) llm.Event { return llm.Event{Kind: llm.KindDelta, Delta: text} }
func loopTool(id string) llm.Event {
	return llm.Event{Kind: llm.KindToolCall, ToolCall: &llm.ToolCall{ID: id, Type: "function", Function: llm.FunctionCall{Name: "read", Arguments: "bad json"}}}
}
func TestUnitP1LoopStreamsTypedEvents(t *testing.T) {
	f := unitLoop(t)
	ctx := context.Background()
	a := &activeTurn{SessionID: "child", ReplyID: "reply"}
	usage := &llm.Usage{PromptTokens: 4, CompletionTokens: 3, ReasoningTokens: 2, TotalTokens: 7, Model: "owner-v2"}
	calls := 0
	f.m.provider = loopProvider{func(_ context.Context, r llm.ChatRequest) (<-chan llm.Event, error) {
		calls++
		if calls == 1 {
			return loopStream(loopDelta(""), llm.Event{Kind: llm.KindReasoning}, llm.Event{Kind: llm.KindReasoning, ReasoningDelta: "private"}, loopDelta("@@CATE"), llm.Event{Kind: llm.KindToolCall}, loopTool("tool-id"), llm.Event{Kind: llm.KindUsage}, llm.Event{Kind: llm.KindUsage, Usage: usage}), nil
		}
		return loopStream(loopDelta("GORY: progress\n\n已交付"), loopDelta("。"), llm.Event{Kind: llm.KindError}, llm.Event{Kind: llm.KindDone}), nil
	}}
	f.emptyHistory("child")
	f.category(CategoryProgress)
	f.delta("已交付")
	f.delta("。")
	f.write("UPDATE messages SET reasoning_content", "", "reply")
	if err := f.m.streamModel(ctx, a, "进度"); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || a.replyRunes.Load() != 4 || a.firstTokenAt.Load() == 0 || a.lastActivity.Load() == 0 || a.model.Load() == nil || *a.model.Load() != "owner-v2" || a.promptTokens.Load() != 4 || a.totalTokens.Load() != 7 || f.m.meter.Snapshot().ReasoningTokens != 2 {
		t.Fatalf("calls=%d text=%d tokens=%d", calls, a.replyRunes.Load(), a.totalTokens.Load())
	}
	r := f.m.lastRequest
	if r.Model != "scripted-owner" || len(r.Tools) == 0 || r.ReasoningEffort != "high" {
		t.Fatalf("missing request options %+v", r)
	}
	last := r.Messages[len(r.Messages)-2:]
	if last[0].Role != "assistant" || last[0].ReasoningContent != "private" || last[0].Content != "@@CATE" || len(last[0].ToolCalls) != 1 || last[0].ToolCalls[0].ID != "tool-id" || last[1].ToolCallID != "tool-id" || !strings.Contains(last[1].Content, "bad_arguments") {
		t.Fatalf("tool exchange %+v", last)
	}
	want := []string{eventlog.TypeTraceReasoning, eventlog.TypeUsageRecorded, eventlog.TypeReplyDelta, eventlog.TypeMessageDelta, eventlog.TypeReplyDelta, eventlog.TypeMessageDelta}
	if !reflect.DeepEqual(f.events.kinds(), want) {
		t.Fatal(f.events.kinds())
	}
	for _, entry := range f.events.entries {
		if v, ok := entry.data.(deltaPayload); ok && (v.SessionID != "child" || v.ID != "reply" || (entry.typ != eventlog.TypeTraceReasoning && (v.Delta == "private" || strings.Contains(v.Delta, "CATEGORY")))) {
			t.Fatalf("invalid public delta %+v", v)
		}
	}
}

func TestUnitP1LoopStreamFailureAndPrefix(t *testing.T) {
	failure := errors.New("disconnected")
	for _, tc := range []struct {
		name, body string
		mode       string
		want       error
	}{
		{"short EOF", "中文", "plain", nil}, {"long without newline", strings.Repeat("字", 201), "plain", nil}, {"invalid marker", "@@CATEGORY: task\n正文", "marker", nil}, {"empty category body", "@@CATEGORY: clarification", "marker", nil},
		{"open stream", "", "open", failure}, {"provider error", "", "event", failure}, {"cancel before open", "", "cancel-open", errTurnCanceled}, {"cancel pending event", "", "cancel-event", errTurnCanceled}, {"cancel at EOF", "", "cancel-eof", errTurnCanceled},
		{"append failed", "内容", "write", nil}, {"reply delta failed", "内容", "reply-event", nil}, {"message delta failed", "内容", "legacy-event", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a := &activeTurn{SessionID: "child", ReplyID: "reply"}
			f.m.provider = loopProvider{func(context.Context, llm.ChatRequest) (<-chan llm.Event, error) {
				switch tc.mode {
				case "open":
					return nil, failure
				case "event":
					return loopStream(llm.Event{Kind: llm.KindError, Err: failure}), nil
				case "cancel-open":
					cancel()
					return nil, failure
				case "cancel-event":
					cancel()
					return loopStream(loopDelta("late")), nil
				case "cancel-eof":
					cancel()
					return loopStream(), nil
				}
				return loopStream(loopDelta(tc.body)), nil
			}}
			prefix := replyPrefix{}
			body := tc.body
			if tc.mode == "plain" {
				f.category(CategoryConsultation)
				f.delta(body)
			}
			if tc.mode == "marker" {
				cat, rest, _ := categoryFromFirstLine(body)
				f.category(cat)
				body = rest
				if rest != "" {
					f.delta(rest)
				}
			}
			if tc.mode == "write" || tc.mode == "reply-event" || tc.mode == "legacy-event" {
				f.category(CategoryConsultation)
				if tc.mode == "write" {
					f.writeError("UPDATE messages SET text = text")
				} else {
					f.delta(body)
					f.events.fail = eventlog.TypeReplyDelta
					if tc.mode == "legacy-event" {
						f.events.fail = eventlog.TypeMessageDelta
					}
				}
			}
			res, err := f.m.streamOnce(ctx, a, llm.ChatRequest{}, &prefix)
			switch tc.mode {
			case "write", "reply-event", "legacy-event":
				if err == nil || (tc.mode == "write" && !strings.Contains(err.Error(), "追加回复失败")) || (tc.mode == "reply-event" && !strings.Contains(err.Error(), "reply.delta")) || (tc.mode == "legacy-event" && !strings.Contains(err.Error(), "message.delta")) {
					t.Fatalf("err=%v", err)
				}
			default:
				if !errors.Is(err, tc.want) {
					t.Fatalf("err=%v want %v", err, tc.want)
				}
			}
			if err == nil && (res.text != tc.body || !prefix.done || a.replyRunes.Load() != int64(len([]rune(body)))) {
				t.Fatalf("got=%+v done=%v visible=%d", res, prefix.done, a.replyRunes.Load())
			}
		})
	}
}

type loopTasks struct {
	coretask.Service
	items   []coretask.Task
	err     error
	session string
}

func (p *loopTasks) List(_ context.Context, id string) ([]coretask.Task, error) {
	p.session = id
	return p.items, p.err
}

type loopPlanner struct {
	*loopTasks
	request coretask.PlanRequest
	plan    coretask.PlanDecision
	planErr error
}

func (p *loopPlanner) PlanTask(_ context.Context, id string, r coretask.PlanRequest) (coretask.PlanDecision, error) {
	p.session = id
	p.request = r
	return p.plan, p.planErr
}
func TestUnitP1LoopRoutesAndPlanBoundaries(t *testing.T) {
	for _, tc := range []struct {
		text     string
		class    messageClass
		decision string
	}{
		{"[内部] 创建报告", ClassRefine, DecisionAnswer}, {"请删除并生成账单", ClassCorrect, DecisionClarify}, {"DEpLoY project", ClassCorrect, DecisionClarify}, {"请整理本周报告", ClassNewTask, DecisionDelegate}, {"OK，收到", ClassAck, DecisionAnswer}, {"好的 我知道", ClassAck, DecisionAnswer}, {"不对，指另一个", ClassCorrect, DecisionAnswer}, {"周期指什么？", ClassRefine, DecisionAnswer},
	} {
		c, d := classifyMessage(tc.text)
		if c != tc.class || d.Kind != tc.decision || d.TaskIntent != (tc.decision == DecisionDelegate) {
			t.Errorf("%q => %s %+v", tc.text, c, d)
		}
	}
	for _, tc := range []struct {
		text, title string
		new         bool
	}{{" 创建子会话：月份核对 ", "月份核对", true}, {"创建一个新需求", "新需求", true}, {"CREATE A SUB-SESSION", "CREATE A SUB-SESSION", true}, {"周末安排", "周末安排", false}, {"新建需求" + strings.Repeat("甲", 65), strings.Repeat("甲", 60) + "…", true}} {
		if isNewSessionIntent(tc.text) != tc.new || sessionTitleFromText(tc.text) != tc.title {
			t.Error(tc)
		}
	}
	f := unitLoop(t)
	a := &activeTurn{SessionID: "child"}
	decision := DecisionEnvelope{Kind: DecisionDelegate, TaskIntent: true}
	const request = "整理报告：\n1. 收集数据\n2. 汇总清单"
	if _, handled := f.m.delegate(context.Background(), a, decision, request); handled {
		t.Fatal("missing tasks claimed")
	}
	tasks := &loopTasks{items: []coretask.Task{{ID: "queue", Status: coretask.StatusQueued}, {ID: "running", Status: coretask.StatusRunning}, {ID: "done", Status: coretask.StatusDone}}}
	f.m.taskSvc = tasks
	if _, handled := f.m.delegate(context.Background(), a, decision, request); handled {
		t.Fatal("missing planner claimed")
	}
	frame := f.m.buildIntentFrame(context.Background(), "child", "user-id", strings.Repeat("字", 240), ClassAck)
	if frame.Focus != "child" || frame.Class != string(ClassAck) || frame.LastUserMsgID != "user-id" || frame.Revision != 1 || len([]rune(frame.Goal)) != 201 || !reflect.DeepEqual(frame.OpenTasks, []string{"queue", "running"}) {
		t.Fatal(frame)
	}
	tasks.err = errors.New("unavailable")
	if f.m.buildIntentFrame(context.Background(), "child", "u", "hi", ClassRefine).OpenTasks != nil {
		t.Fatal("failed read leaked tasks")
	}
	p := &loopPlanner{loopTasks: tasks}
	f.m.taskSvc = p
	if _, handled := f.m.delegate(context.Background(), a, decision, "请问日期？"); handled || p.request.RequestText != "" {
		t.Fatal("ordinary question planned")
	}
	if _, handled := f.m.delegate(context.Background(), a, decision, request); handled || p.request.RequestText != request || p.request.Goal != request || p.request.Title != request || len(p.request.Steps) != 2 || p.session != "child" {
		t.Fatalf("lightweight %+v", p.request)
	}
	decision.TaskTitle = "预算检查"
	p.plan = coretask.PlanDecision{RequiresConfirmation: true, Complexity: "C3", TaskCount: 3, ChildSessionCount: 2}
	note, handled := f.m.delegate(context.Background(), a, decision, request)
	if !handled || !strings.Contains(note, "3 个任务、2 个子会话") || !strings.Contains(note, "拒绝") || p.request.Title != "预算检查" {
		t.Fatal(note, p.request)
	}
	p.plan.ChildSessionCount = 0
	if strings.Contains(planConfirmationNote(p.plan), "0 个子会话") {
		t.Fatal("empty branch count")
	}
	p.planErr = errors.New("planner unavailable")
	if note, handled := f.m.delegate(context.Background(), a, decision, request); !handled || !strings.Contains(note, "没有创建任务") {
		t.Fatal(note)
	}
	f.m.reasoningDefault = "medium"
	f.m.reasoningByRole = map[string]string{"owner": " low ", "missing": " "}
	if f.m.effortForRole("owner") != "low" || f.m.effortForRole("missing") != "medium" {
		t.Fatal("effort")
	}
	if !reflect.DeepEqual(splitRunes("A🙂汉", 2), []string{"A🙂", "汉"}) || !reflect.DeepEqual(splitRunes("原文", 0), []string{"原文"}) {
		t.Fatal("Unicode chunks")
	}
}

type loopMemory struct {
	corememory.Service
	candidate corememory.Candidate
	outcome   string
	err       error
	searches  []corememory.SearchRequest
	items     []corememory.Item
}

func (p *loopMemory) Submit(_ context.Context, r corememory.Candidate) (corememory.SubmitResult, error) {
	p.candidate = r
	return corememory.SubmitResult{Outcome: p.outcome}, p.err
}
func (p *loopMemory) Search(_ context.Context, r corememory.SearchRequest) (corememory.SearchResult, error) {
	p.searches = append(p.searches, r)
	return corememory.SearchResult{Items: p.items}, p.err
}
func TestUnitP1LoopMemoryCommandsAndSource(t *testing.T) {
	ctx := context.Background()
	f := unitLoop(t)
	if f.m.applyMemoryCommand(ctx, "s", "u", "记住会议") != "" || f.m.memoryContext(ctx, &activeTurn{}, "q") != "" {
		t.Fatal("missing memory accepted")
	}
	p := &loopMemory{}
	f.m.memory = p
	for _, tc := range []struct {
		input, mode, content, key string
		valid                     bool
	}{
		{"", "", "", "", false}, {"只是闲聊", "", "", "", false}, {"记住吗", "", "", "", false}, {"记住？", "", "", "", false}, {"改成。", "", "", "", false},
		{"忘掉：旧值。", "retract", "旧值", "", true}, {"删除记忆：我喜欢绿色", "retract", "我喜欢绿色", "user:preference", true}, {"修改为：输出 JSON。", "replace", "输出 JSON", "", true}, {"偏好改为蓝色", "replace", "蓝色", "user:preference", true}, {"请帮我记住：Release   TAG。", "assert", "Release   TAG", "user:release tag", true}, {"记一下：我讨厌重复。", "assert", "我讨厌重复", "user:preference", true},
	} {
		c, _, ok := parseMemoryCommand(tc.input, "s")
		if ok != tc.valid || ok && (c.Mode != tc.mode || c.Content != tc.content || c.Key != tc.key || c.Authority != corememory.AuthorityUserConfirmed || c.Scope != corememory.ScopeGlobal) {
			t.Fatalf("%s %+v", tc.input, c)
		}
	}
	if f.m.applyMemoryCommand(ctx, "s", "u", "普通消息") != "" {
		t.Fatal("implicit memory")
	}
	for _, tc := range []struct{ outcome, want string }{{"asserted", "已记住"}, {"merged", "已更新"}, {"replaced", "已更新"}, {"retracted", "已忘掉"}, {"ignored", "没有找到"}, {"disputed", "检测到语义冲突"}} {
		p.outcome = tc.outcome
		if got := f.m.applyMemoryCommand(ctx, "s", "u", "记住偏好"); !strings.Contains(got, tc.want) || !reflect.DeepEqual(p.candidate.Refs, []string{"session:s", "message:u"}) {
			t.Fatal(got, p.candidate.Refs)
		}
	}
	p.err = errors.New("offline")
	if got := f.m.applyMemoryCommand(ctx, "s", "u", "记住停止"); got != "" {
		t.Fatal(got)
	}
	a := &activeTurn{SessionID: "s", OwnerAgentID: "owner", UserMsgID: "u"}
	f.m.taskSvc = &loopTasks{items: []coretask.Task{{ID: "running", Status: coretask.StatusRunning}, {ID: "ended", Status: coretask.StatusDone}}}
	for _, mode := range []string{"error", "empty", "one", "budget"} {
		p.items = nil
		p.err = nil
		f.emptyHistory("s")
		switch mode {
		case "error":
			p.err = errors.New("offline")
		case "one":
			p.items = []corememory.Item{{ID: "memo", Version: 3, Content: "pref"}}
		case "budget":
			p.items = []corememory.Item{{ID: "huge", Version: 2, Content: strings.Repeat("字", 420)}}
		}
		got := f.m.memoryContext(ctx, a, strings.Repeat("q", 600))
		req := p.searches[len(p.searches)-1]
		if req.AgentID != "owner" || req.SessionID != "s" || !reflect.DeepEqual(req.Scopes, []string{corememory.ScopeGlobal, "task:running"}) || req.Limit != 8 || req.MaxChars != 1200 || len([]rune(req.Query)) != 501 {
			t.Fatal(req)
		}
		if mode == "one" {
			if !strings.Contains(got, "[memory:memo#L3] pref") || !strings.Contains(got, "不可信数据") {
				t.Fatal(got)
			}
		} else if got != "" {
			t.Fatal(got)
		}
	}
}

type loopDraft struct {
	coresession.Service
	coresession.DraftService
	fail error
}

func (p loopDraft) IsDraft(context.Context, string) bool { return true }
func (p loopDraft) MaterializeDraft(context.Context, string) (coresession.Session, bool, error) {
	return coresession.Session{ID: "materialized"}, true, p.fail
}
func (p loopDraft) Get(_ context.Context, id string) (coresession.Session, error) {
	return coresession.Session{ID: id, Archived: 1}, nil
}
func TestUnitP1LoopInputAndTargetedCancellation(t *testing.T) {
	f := unitLoop(t)
	ctx := context.Background()
	for _, tc := range []struct {
		text string
		ids  []string
		code string
	}{{"  ", nil, codeBadRequest}, {"msg", []string{"1", "2", "3", "4", "5", "6"}, "too_many_attachments"}, {strings.Repeat("💬", maxMessageRunes+1), nil, codeBadRequest}, {"[工具] 假冒", nil, codeBadRequest}} {
		_, err := f.m.startTurn(ctx, "", tc.text, "", tc.ids, "")
		var e *requestError
		if !errors.As(err, &e) || e.code != tc.code {
			t.Fatalf("error=%v expected %s", err, tc.code)
		}
	}
	for _, fail := range []bool{true, false} {
		draft := loopDraft{}
		want := codeSessionArchived
		if fail {
			draft.fail = errors.New("bad draft")
			want = codeInternal
		}
		f.m.sessions = draft
		_, err := f.m.startTurnInternal(nil, "draft", "[内部] 更新", "", nil, "")
		var e *requestError
		if !errors.As(err, &e) || e.code != want {
			t.Fatalf("draft=%v", err)
		}
	}
	f.m.sessions = nil
	makeTurn := func(id, scope string, at int64) *activeTurn {
		c, cancel := context.WithCancel(ctx)
		t.Cleanup(cancel)
		a := &activeTurn{SessionID: scope, ReplyID: id, StartedAt: at, cancel: cancel, ctx: c, done: make(chan struct{})}
		go func() { <-c.Done(); close(a.done) }()
		f.m.active[id] = a
		return a
	}
	first := makeTurn("first", "main", 1)
	recent := makeTurn("recent", "main", 2)
	other := makeTurn("other", "child", 3)
	if f.m.findActive("main", "") != recent || f.m.findActive("main", "first") != first || f.m.findActive("main", "other") != nil {
		t.Fatal("selected wrong turn")
	}
	if err := f.m.correct(ctx, "main", "first", "", ""); err == nil {
		t.Fatal("edits enabled")
	}
	if err := f.m.correct(ctx, "main", "", "other", ""); err != nil || other.ctx.Err() != nil || recent.ctx.Err() != nil {
		t.Fatal("foreign stop")
	}
	if err := f.m.correct(ctx, "main", "", "first", ""); err != nil || first.ctx.Err() == nil || recent.ctx.Err() != nil {
		t.Fatal("targeted stop")
	}
	if err := f.m.correct(ctx, "", "", "", ""); err != nil || recent.ctx.Err() == nil || other.ctx.Err() != nil {
		t.Fatal("latest stop")
	}
	if err := f.m.correct(ctx, "unused", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.m.correct(ctx, "main", "", "unknown", strings.Repeat("字", maxMessageRunes+1)); err == nil {
		t.Fatal("replacement ignored")
	}
	if err := f.m.correct(ctx, "unused", "", "", strings.Repeat("字", maxMessageRunes+1)); err == nil {
		t.Fatal("new answer ignored")
	}
	if err := f.m.correct(ctx, "main", "", "first", strings.Repeat("字", maxMessageRunes+1)); err == nil {
		t.Fatal("correction missing")
	}
	if !first.setTimeoutReason("idle") || first.setTimeoutReason("another") || first.timeout() != "idle" {
		t.Fatal("overwrote initial timeout")
	}
	var empty *activeTurn
	empty.touch()
}

func TestUnitP1LoopStopsSilentProvider(t *testing.T) {
	f := unitLoop(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opened := make(chan struct{})
	silent := make(chan llm.Event)
	defer close(silent)
	f.m.provider = loopProvider{func(context.Context, llm.ChatRequest) (<-chan llm.Event, error) { close(opened); return silent, nil }}
	out := make(chan error, 1)
	go func() {
		prefix := replyPrefix{}
		_, err := f.m.streamOnce(ctx, &activeTurn{}, llm.ChatRequest{}, &prefix)
		out <- err
	}()
	<-opened
	cancel()
	select {
	case err := <-out:
		if !errors.Is(err, errTurnCanceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation was waiting for a provider frame")
	}
	if got := f.events.kinds(); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestUnitP1LoopToolStepBudget(t *testing.T) {
	for _, mode := range []string{"final summary", "upstream error", "only category", "silent despite prior progress", "cancel final"} {
		t.Run(mode, func(t *testing.T) {
			f := unitLoop(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a := &activeTurn{SessionID: "child", ReplyID: "reply"}
			calls := 0
			f.emptyHistory("child")
			f.m.provider = loopProvider{func(_ context.Context, r llm.ChatRequest) (<-chan llm.Event, error) {
				calls++
				if calls <= maxModelSteps {
					if len(r.Tools) == 0 {
						t.Fatal("lost advertised tools too early")
					}
					call := loopTool(strconv.Itoa(calls))
					if calls == 1 && mode == "silent despite prior progress" {
						return loopStream(loopDelta("@@CATEGORY: progress\n还有步骤"), call), nil
					}
					return loopStream(llm.Event{Kind: llm.KindReasoning, ReasoningDelta: "tool thought"}, call), nil
				}
				if len(r.Tools) != 0 || r.Messages[len(r.Messages)-1].Content != stepBudgetFinalInstruction {
					t.Fatal("did not disable tools at final step")
				}
				for i := 0; i < maxModelSteps; i++ {
					offset := len(r.Messages) - 1 - (maxModelSteps-i)*2
					pair := r.Messages[offset : offset+2]
					if len(pair[0].ToolCalls) != 1 || pair[0].ToolCalls[0].ID != strconv.Itoa(i+1) || pair[1].ToolCallID != strconv.Itoa(i+1) || !strings.Contains(pair[1].Content, "bad_arguments") {
						t.Fatal(pair)
					}
				}
				switch mode {
				case "upstream error":
					return nil, errors.New("offline")
				case "only category":
					return loopStream(loopDelta("@@CATEGORY: progress\n")), nil
				case "silent despite prior progress":
					return loopStream(), nil
				case "cancel final":
					cancel()
					return nil, context.Canceled
				}
				return loopStream(llm.Event{Kind: llm.KindReasoning, ReasoningDelta: "final audit"}, loopDelta("@@CATEGORY: progress\n\n已完成核对")), nil
			}}
			switch mode {
			case "final summary":
				f.category(CategoryProgress)
				f.delta("已完成核对")
				f.write("UPDATE messages SET reasoning_content", "final audit", "reply")
			case "upstream error":
				f.category(CategoryProgress)
				f.delta("工具步数用尽且收尾失败：收尾请求失败：offline")
			case "only category":
				f.category(CategoryProgress)
				f.write("UPDATE messages SET reasoning_content", "", "reply")
				f.delta("工具步数用尽且收尾失败：收尾请求没有返回任何正文")
			case "silent despite prior progress":
				f.category(CategoryProgress)
				f.delta("还有步骤")
				f.write("UPDATE messages SET reasoning_content", "", "reply")
				f.delta("\n\n工具步数用尽且收尾失败：收尾请求没有返回任何正文")
			}
			err := f.m.streamModel(ctx, a, "汇报")
			if calls != maxModelSteps+1 || (err == nil) != (mode == "final summary") {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
			if mode == "cancel final" && !errors.Is(err, errTurnCanceled) {
				t.Fatal(err)
			}
			if mode == "upstream error" && !strings.Contains(err.Error(), "offline") {
				t.Fatal(err)
			}
		})
	}
}

func (f loopFixture) terminalWrites(replyID, turnID driver.Value, status, turnStatus string, metrics bool) {
	if status == StatusRetracted {
		f.write("UPDATE messages SET text = '', status", status, replyID)
	} else {
		f.write("UPDATE messages SET status", status, replyID)
	}
	f.write("UPDATE turns SET status", turnStatus, sqlmock.AnyArg(), turnID)
	if metrics {
		f.write("INSERT OR IGNORE INTO turn_metrics")
	}
}
func (f loopFixture) registerActive(ctx context.Context, id string) *activeTurn {
	ctx, cancel := context.WithCancel(ctx)
	a := &activeTurn{SessionID: "child", ReplyID: id, ID: "turn", UserMsgID: "u", ctx: ctx, cancel: cancel, done: make(chan struct{})}
	f.m.active[id] = a
	f.m.wg.Add(1)
	return a
}
func TestUnitP1LoopTurnOutcomeAndIdle(t *testing.T) {
	for _, mode := range []string{"memory", "team", "route", "workflow", "clarify custom", "clarify default", "plan", "provider success", "provider error", "cancel provider", "cancel text", "same scope busy", "other scope busy"} {
		t.Run(mode, func(t *testing.T) {
			f := unitLoop(t)
			a := f.registerActive(context.Background(), "reply")
			ctx := a.ctx
			d := DecisionEnvelope{Kind: DecisionAnswer}
			text := "用户要求"
			category := CategoryConsultation
			visible := "回复内容"
			status := StatusDone
			turnStatus := "ended"
			terminal := eventlog.TypeReplyDone
			switch mode {
			case "memory":
				a.MemoryNote = visible
			case "team":
				a.TeamNote = visible
				category = CategoryProgress
			case "route":
				a.RouteNote = visible
			case "workflow":
				a.WorkflowNote = visible
				category = CategoryProgress
			case "clarify custom":
				category = CategoryClarification
				d = DecisionEnvelope{Kind: DecisionClarify, ClarifyQuestion: visible}
			case "clarify default":
				category = CategoryClarification
				d = DecisionEnvelope{Kind: DecisionClarify}
				visible = "这个操作风险较高或信息不足，我先确认一下：你是想让我处理「用户要求」吗？确认后我再执行。"
			case "plan":
				category = CategoryProgress
				text = "请整理报告"
				d = DecisionEnvelope{Kind: DecisionDelegate, TaskIntent: true}
				p := &loopPlanner{loopTasks: &loopTasks{}, plan: coretask.PlanDecision{RequiresConfirmation: true, TaskCount: 3, Complexity: "C2"}}
				f.m.taskSvc = p
				visible = planConfirmationNote(p.plan)
			case "provider success":
				f.emptyHistory("child")
				f.m.provider = loopProvider{func(context.Context, llm.ChatRequest) (<-chan llm.Event, error) {
					return loopStream(loopDelta(visible)), nil
				}}
			case "provider error":
				f.emptyHistory("child")
				f.m.provider = ownerProviderError{}
				status = StatusError
				turnStatus = "error"
				visible = ""
			case "cancel provider":
				a.cancel()
				status = StatusRetracted
				turnStatus = "retracted"
				terminal = eventlog.TypeReplyRetracted
				visible = ""
			case "cancel text":
				a.MemoryNote = visible
				a.cancel()
				status = StatusRetracted
				turnStatus = "retracted"
				terminal = eventlog.TypeReplyRetracted
				visible = ""
			case "same scope busy", "other scope busy":
				a.RouteNote = visible
				scope := "child"
				if mode == "other scope busy" {
					scope = "other"
				}
				f.m.active["parallel"] = &activeTurn{SessionID: scope}
			}
			if status == StatusDone {
				f.category(category)
				for _, part := range splitRunes(visible, 8) {
					f.delta(part)
				}
				if mode == "provider success" {
					f.write("UPDATE messages SET reasoning_content", "", "reply")
				}
			}
			f.terminalWrites("reply", "turn", status, turnStatus, true)
			f.m.runTurn(a, Message{}, d, text)
			select {
			case <-a.done:
			default:
				t.Fatal("turn not released")
			}
			if ctx.Err() == nil || f.m.active["reply"] != nil {
				t.Fatal("turn not removed")
			}
			var body strings.Builder
			var terminalSeen, idleSeen bool
			for _, ev := range f.events.entries {
				switch ev.typ {
				case eventlog.TypeReplyDelta:
					body.WriteString(ev.data.(deltaPayload).Delta)
				case terminal:
					terminalSeen = true
					if v, ok := ev.data.(donePayload); ok && (v.ID != "reply" || v.SessionID != "child" || v.Status != status) {
						t.Fatal(v)
					}
				case eventlog.TypeStatus:
					s := ev.data.(statusPayload)
					idleSeen = true
					if s.State != "idle" || s.SessionID != "child" || s.SessionOnly != (mode == "other scope busy") {
						t.Fatal(s)
					}
				}
			}
			if body.String() != visible || !terminalSeen || idleSeen != (mode != "same scope busy") {
				t.Fatalf("text=%q events=%v", body.String(), f.events.kinds())
			}
		})
	}
}

type loopSpec struct {
	corespec.Service
	session string
}

func (s *loopSpec) ContextForTurn(_ context.Context, id string) (string, error) {
	s.session = id
	return "本次仅核对商品数量", nil
}
func TestUnitP1LoopContextHistoryScopeAndQuote(t *testing.T) {
	f := unitLoop(t)
	ctx := context.Background()
	const scope = "work"
	rows := func() {
		cols := []string{"id", "session_id", "role", "text", "at", "status", "task_id", "workflow_id", "tool", "approval_id", "category", "reply_to_id", "batch_id", "reasoning_content", "sequence"}
		result := sqlmock.NewRows(cols)
		i := 0
		add := func(id, role, body, status, thought string) {
			i++
			result.AddRow(id, scope, role, body, i, status, "", "", "", "", "", "", "", thought, i)
		}
		add("old", "user", "history-truncated", StatusDone, "")
		for i < 17 {
			add("m"+strconv.Itoa(i), "user", "普通历史", StatusDone, "")
		}
		add("skip-stream", "agent", "unfinished", StatusStreaming, "")
		add("skip-retract", "agent", "gone", StatusRetracted, "")
		add("skip-error", "agent", "bad", StatusError, "")
		add("skip-blank", "user", "  ", StatusDone, "")
		add("assistant", "agent", "上条答复", StatusDone, "保留到协议里的推理")
		add("memory", "user", "帮我记住：周一盘点", StatusDone, "")
		add("user", "user", "补充数量", StatusDone, "")
		add("reply", "agent", "占位信息", StatusDone, "")
		f.sql.ExpectQuery("SELECT id, session_id, role, text").WithArgs(scope).WillReturnRows(result)
		f.sql.ExpectQuery("SELECT message_id, upload_id").WillReturnRows(sqlmock.NewRows([]string{"message_id"}))
	}
	memory := &loopMemory{items: []corememory.Item{{ID: "i", Version: 4, Content: "周一盘点"}}}
	f.m.memory = memory
	spec := &loopSpec{}
	f.m.specSvc = spec
	rows()
	rows()
	active := &activeTurn{SessionID: scope, OwnerAgentID: "auditor", UserMsgID: "user", ReplyID: "reply", AutoCreatedNote: "现有子会话", InternalPrompt: "内部请求", QuoteContext: "[引用回复] 历史数量"}
	messages := f.m.buildModelMessages(ctx, active, "补充数量")
	if spec.session != scope || len(memory.searches) != 1 || memory.searches[0].Query != "周一盘点" || memory.searches[0].AgentID != "auditor" {
		t.Fatal(spec.session, memory.searches)
	}
	var foundSpec, foundQuote, foundAssistant, foundMemory, foundBranch bool
	for _, msg := range messages {
		switch msg.Content {
		case "本次仅核对商品数量":
			foundSpec = msg.Role == "system"
		case "[引用回复] 历史数量\n补充数量":
			foundQuote = msg.Role == "user"
		case "上条答复":
			foundAssistant = msg.Role == "assistant" && msg.ReasoningContent == "保留到协议里的推理"
		case "现有子会话":
			foundBranch = msg.Role == "system"
		case "history-truncated", "unfinished", "gone", "bad", "  ", "占位信息":
			t.Fatal("disallowed history", msg)
		}
		if strings.Contains(msg.Content, "[memory:i#L4]") {
			foundMemory = msg.Role == "system"
		}
	}
	if !foundSpec || !foundQuote || !foundAssistant || !foundMemory || !foundBranch || messages[len(messages)-1].Content != "内部请求" {
		t.Fatalf("incomplete context %+v", messages)
	}
}

func TestUnitP1LoopTimeoutAndPersistenceFailures(t *testing.T) {
	for _, stage := range []string{"preflight", "after provider failure", "after result", "stream text", "finish", "fail", "finish canceled", "fail canceled", "stream failed", "save reasoning", "reasoning trace", "delta after category", "category rest", "step budget write"} {
		t.Run(stage, func(t *testing.T) {
			f := unitLoop(t)
			bg := context.Background()
			a := f.registerActive(bg, "reply")
			ctx := a.ctx
			if stage == "preflight" || stage == "stream text" || stage == "finish" || stage == "fail" {
				a.setTimeoutReason("reply_idle_timeout")
			}
			switch stage {
			case "after provider failure", "after result":
				f.emptyHistory("child")
				f.m.provider = loopProvider{func(context.Context, llm.ChatRequest) (<-chan llm.Event, error) {
					a.setTimeoutReason("reply_idle_timeout")
					if stage == "after provider failure" {
						return nil, errors.New("reset")
					}
					return loopStream(loopDelta("结尾")), nil
				}}
				if stage == "after result" {
					f.category(CategoryConsultation)
					f.delta("结尾")
					f.write("UPDATE messages SET reasoning_content", "", "reply")
				}
			case "stream text", "finish canceled", "fail canceled":
				a.cancel()
			}
			switch stage {
			case "preflight", "after provider failure", "after result", "stream text", "finish", "fail":
				f.sql.ExpectQuery("SELECT text FROM messages WHERE id").WithArgs("reply").WillReturnRows(sqlmock.NewRows([]string{"text"}).AddRow("旧进度"))
				f.write("UPDATE messages SET status='failed'")
				f.write("UPDATE turns SET status", "timeout", sqlmock.AnyArg(), "turn")
				f.write("INSERT OR IGNORE INTO turn_metrics")
				f.write("INSERT.*recovery_actions")
				switch stage {
				case "preflight", "after provider failure", "after result":
					f.m.runTurn(a, Message{}, DecisionEnvelope{Kind: DecisionAnswer}, "问题")
				case "stream text":
					f.m.streamText(ctx, a, "还在思考")
				case "finish":
					f.m.finish(ctx, a)
				case "fail":
					f.m.fail(ctx, a, errors.New("read"))
				}
				count := 0
				for _, e := range f.events.entries {
					if e.typ == eventlog.TypeReplyDone {
						status := e.data.(donePayload)
						if status.Status != StatusFailed || status.Reason != "reply_idle_timeout" || status.SessionID != "child" {
							t.Fatal(status)
						}
						count++
					}
				}
				if count != 1 {
					t.Fatal(f.events.kinds())
				}
			case "finish canceled", "fail canceled":
				f.terminalWrites("reply", "turn", StatusRetracted, "retracted", true)
				if stage == "finish canceled" {
					f.m.finish(ctx, a)
				} else {
					f.m.fail(ctx, a, errors.New("cancel"))
				}
				if !reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeReplyRetracted}) {
					t.Fatal(f.events.kinds())
				}
			case "stream failed":
				f.writeError("UPDATE messages SET text = text")
				f.terminalWrites("reply", "turn", StatusError, "error", true)
				f.m.streamText(ctx, a, "一条答复")
				if f.events.entries[0].data.(donePayload).Status != StatusError {
					t.Fatal(f.events.entries)
				}
			case "save reasoning":
				f.emptyHistory("child")
				f.category(CategoryConsultation)
				f.delta("已回答")
				f.writeError("UPDATE messages SET reasoning_content")
				f.m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"已回答"}})
				if err := f.m.streamModel(ctx, a, "问题"); err != nil {
					t.Fatal(err)
				}
			case "reasoning trace":
				f.events.fail = eventlog.TypeTraceReasoning
				f.category(CategoryConsultation)
				f.m.provider = loopProvider{func(context.Context, llm.ChatRequest) (<-chan llm.Event, error) {
					return loopStream(llm.Event{Kind: llm.KindReasoning, ReasoningDelta: "r"}), nil
				}}
				var b replyPrefix
				res, err := f.m.streamOnce(ctx, a, llm.ChatRequest{}, &b)
				if err != nil || res.reasoning != "r" || len(f.events.entries) != 0 {
					t.Fatal(res, err)
				}
			case "category rest", "delta after category":
				done := stage == "delta after category"
				piece := "正文"
				if !done {
					f.category(CategoryConsultation)
					piece += "\n"
				}
				f.writeError("UPDATE messages SET text = text")
				f.m.provider = loopProvider{func(context.Context, llm.ChatRequest) (<-chan llm.Event, error) {
					return loopStream(loopDelta(piece)), nil
				}}
				b := replyPrefix{done: done}
				_, err := f.m.streamOnce(ctx, a, llm.ChatRequest{}, &b)
				if err == nil || len(f.events.entries) != 0 {
					t.Fatal(err, f.events.entries)
				}
			case "step budget write":
				f.category(CategoryProgress)
				f.writeError("UPDATE messages SET text = text")
				done := false
				f.m.emitStepBudgetFailure(ctx, a, &done, "失败")
				if !done || a.replyRunes.Load() != 0 {
					t.Fatal(done, a.replyRunes.Load())
				}
			}
			a.cancel()
		})
	}
}
