package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ScheduleHTTPKeepsCalendarAndSessionProjections(t *testing.T) {
	m, mux := generationSite(t)
	now := time.Date(2026, time.January, 5, 16, 9, 0, 0, time.UTC)
	m.schedClock = &scheduleTestClock{now: now}
	const path = "/api/schedules"
	if empty := fiveHTTP(t, mux, "GET", path, nil, 200); len(i95ChatItems(t, empty["schedules"], 0)) != 0 {
		t.Fatal(empty)
	}

	for _, entry := range []struct {
		name, kind, timezone string
		expression           any
		next                 time.Time
	}{
		{"once offset", "once", "UTC", "2026-01-06T02:25:00+08:00", time.Date(2026, 1, 5, 18, 25, 0, 0, time.UTC)},
		{"once local", "once", "Asia/Shanghai", "2026-01-06 09:40:00", time.Date(2026, 1, 6, 1, 40, 0, 0, time.UTC)},
		{"numeric interval", "interval", "local", 120, now.Add(2 * time.Minute)},
		{"daily rolls past midnight", "daily", "Asia/Shanghai", "00:05", time.Date(2026, 1, 6, 16, 5, 0, 0, time.UTC)},
		{"weekly numeric day", "weekly", "UTC", "1T16:08", time.Date(2026, 1, 12, 16, 8, 0, 0, time.UTC)},
		{"weekly named day", "weekly", "UTC", "tue,09:21", time.Date(2026, 1, 6, 9, 21, 0, 0, time.UTC)},
		{"cron restricted day and weekday", "cron", "UTC", "15,30-42/6 16 30 1 1", time.Date(2026, 1, 5, 16, 15, 0, 0, time.UTC)},
		{"cron numeric single and only month day", "cron", "UTC", "0 9 7 * *", time.Date(2026, 1, 7, 9, 0, 0, 0, time.UTC)},
		{"cron wildcard step", "cron", "UTC", "*/20 * * * 1", time.Date(2026, 1, 5, 16, 20, 0, 0, time.UTC)},
	} {
		t.Run(entry.name, func(t *testing.T) {
			input := map[string]any{"title": entry.name, "prompt": "  Review calendar  ", "trigger": map[string]any{
				"type": entry.kind, "expr": entry.expression, "timezone": entry.timezone}}
			value := sol30Object(t, fiveHTTP(t, mux, "POST", path, input, 201)["schedule"])
			id := stringArg(value, "id")
			if id == "" || value["sessionId"] != "main" || value["lastStatus"] != "pending" || value["prompt"] != "Review calendar" ||
				value["triggerType"] != entry.kind || value["nextRunAt"] != float64(entry.next.UnixMilli()) {
				t.Fatalf("created schedule projects wrong time or scope: %v", value)
			}
			persisted := sol30Object(t, fiveHTTP(t, mux, "GET", path+"/"+id, nil, 200)["schedule"])
			if persisted["nextRunAt"] != value["nextRunAt"] || persisted["triggerExpr"] != value["triggerExpr"] || persisted["enabled"] != true {
				t.Fatal(persisted)
			}
		})
	}

	for _, invalid := range []struct{ kind, expression, zone, reason string }{
		{"", "10", "UTC", "trigger.type"},
		{"hourly", "1", "UTC", "trigger.type"},
		{"daily", "", "UTC", "trigger.expr"},
		{"daily", "09:20", "Ignore/Missing", "时区"},
		{"once", "next Monday", "UTC", "ISO"},
		{"interval", "-1", "UTC", "正整数"},
		{"daily", "09", "UTC", "HH:MM"},
		{"daily", "29:70", "UTC", "HH:MM"},
		{"weekly", "Monday", "UTC", "weekly"},
		{"weekly", "saturday 10:00", "UTC", "周几"},
		{"weekly", "9 10:00", "UTC", "周几"},
		{"weekly", "5 25:15", "UTC", "HH:MM"},
		{"cron", "0 8 * *", "UTC", "五段"},
		{"cron", ", 8 * * *", "UTC", "字段"},
		{"cron", "*/0 8 * * *", "UTC", "step"},
		{"cron", "x-y 8 * * *", "UTC", "范围"},
		{"cron", "word 8 * * *", "UTC", "值"},
		{"cron", "65 8 * * *", "UTC", "越界"},
		{"cron", "0 30 * * *", "UTC", "越界"},
		{"cron", "0 9 32 * *", "UTC", "越界"},
		{"cron", "0 9 * 13 *", "UTC", "越界"},
		{"cron", "0 9 * * 7", "UTC", "越界"},
		{"cron", "0 9 30 2 *", "UTC", "未来一年无匹配"},
	} {
		response := fiveHTTP(t, mux, "POST", path, map[string]any{"prompt": "Review calendar", "triggerType": invalid.kind,
			"triggerExpr": invalid.expression, "timezone": invalid.zone}, 400)
		if !strings.Contains(stringArg(response, "error"), invalid.reason) {
			t.Fatalf("%+v rejected without the relevant explanation: %v", invalid, response)
		}
	}
	i95ChatRaw(t, mux, "POST", path, strings.NewReader(`{"trigger":{"type":[]}}`), true, 400)
	i95ChatRaw(t, mux, "POST", path, strings.NewReader(`{"prompt":"Review calendar","trigger":{"type":"interval","expr":[60]}}`), true, 400)
	emptyPrompt := fiveHTTP(t, mux, "POST", path, map[string]any{"triggerType": "interval", "triggerExpr": "10", "prompt": " "}, 400)
	if !strings.Contains(stringArg(emptyPrompt, "error"), "prompt") {
		t.Fatal(emptyPrompt)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedules", 9)

	created := sol30Object(t, fiveHTTP(t, mux, "POST", path, map[string]any{"sessionId": "missing-in-fixture", "title": "Scheduled intake",
		"triggerType": "interval", "triggerExpr": "60", "prompt": "Review intake", "enabled": false}, 201)["schedule"])
	id, session := stringArg(created, "id"), stringArg(created, "sessionId")
	if session == "" || session == "missing-in-fixture" || session == "main" || created["nextRunAt"] != float64(0) {
		t.Fatal(created)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE id=? AND title='Scheduled intake'", 1, session)
	edited := sol30Object(t, fiveHTTP(t, mux, "PATCH", path+"/"+id, map[string]any{"title": "Intake review", "enabled": true,
		"trigger": map[string]any{"type": "daily", "expr": "17:08", "timezone": "UTC"}}, 200)["schedule"])
	if edited["title"] != "Intake review" || edited["nextRunAt"] != float64(time.Date(2026, 1, 5, 17, 8, 0, 0, time.UTC).UnixMilli()) {
		t.Fatal(edited)
	}
	rejected := fiveHTTP(t, mux, "PATCH", path+"/"+id, map[string]any{"trigger": map[string]any{"type": "daily", "expr": "44:44"}}, 400)
	if !strings.Contains(stringArg(rejected, "error"), "HH:MM") {
		t.Fatal(rejected)
	}
	i95ChatRaw(t, mux, "PATCH", path+"/"+id, strings.NewReader(`{`), true, 400)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedules WHERE id=? AND session_id=? AND title='Intake review' AND enabled=1", 1, id, session)
	if listed := i95ChatItems(t, i95ChatAction(t, mux, "schedule.list", nil), 10); len(listed) != 10 {
		t.Fatal(listed)
	}
	fiveHTTP(t, mux, "DELETE", path+"/"+id, nil, 200)
	for _, method := range []string{"GET", "PATCH", "DELETE"} {
		fiveHTTP(t, mux, method, path+"/"+id, map[string]any{}, 404)
	}
	fiveHTTP(t, mux, "POST", path+"/"+id+"/run-now", nil, 404)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedules WHERE id=?", 0, id)
}

type i95ScheduleClock struct {
	mu          sync.Mutex
	now         time.Time
	boot        <-chan time.Time
	beforeSleep func()
}

func (c *i95ScheduleClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}
func (c *i95ScheduleClock) Sleep(delta time.Duration) {
	if c.beforeSleep != nil {
		c.beforeSleep()
	}
	c.mu.Lock()
	c.now = c.now.Add(delta)
	c.mu.Unlock()
}
func (c *i95ScheduleClock) After(time.Duration) <-chan time.Time { return c.boot }

type i95ScheduleObservedStore struct {
	chatStore
	id    string
	state string
	ready chan struct{}
	once  sync.Once
}

func TestIntegrationI95ScheduleRunNowReportsClaimAndAdmissionFailuresAndCanRunAgain(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Schedule recovery inbox")
	timer := &i95ScheduleClock{now: time.Now(), beforeSleep: m.wg.Wait}
	m.schedClock = timer
	provider := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已完成补充复核。"}})
	m.provider = provider
	const prompt = "Please review the customer brief"
	created := sol30Object(t, fiveHTTP(t, mux, "POST", "/api/schedules", map[string]any{"sessionId": session, "title": "Review customer brief",
		"triggerType": "interval", "triggerExpr": "600", "prompt": prompt}, 201)["schedule"])
	id := stringArg(created, "id")
	if id == "" {
		t.Fatal(created)
	}
	recovered := &i95ScheduleObservedStore{chatStore: m.store, id: id, state: "done", ready: make(chan struct{})}
	m.store = recovered
	path := "/api/schedules/" + id
	run := func(status int) map[string]any {
		t.Helper()
		return fiveHTTP(t, mux, "POST", path+"/run-now", nil, status)
	}
	i95ChatExec(t, m, `CREATE TRIGGER fixture_blocks_schedule_history BEFORE INSERT ON schedule_fires
		BEGIN SELECT RAISE(ABORT, 'scheduler cannot write delivery history'); END`)
	if unavailable := run(503); !strings.Contains(stringArg(unavailable, "error"), "重试") {
		t.Fatal(unavailable)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id=?", 0, id)
	i95ChatExec(t, m, "DROP TRIGGER fixture_blocks_schedule_history")
	i95ChatExec(t, m, `CREATE TRIGGER fixture_blocks_schedule_status BEFORE UPDATE OF last_status ON schedules
		WHEN NEW.last_status='running' BEGIN SELECT RAISE(ABORT, 'scheduler cannot write running state'); END`)
	if unavailable := run(503); !strings.Contains(stringArg(unavailable, "error"), "重试") {
		t.Fatal(unavailable)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 0, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, session)
	i95ChatExec(t, m, "DROP TRIGGER fixture_blocks_schedule_status")
	i95ChatExec(t, m, `CREATE TRIGGER fixture_blocks_schedule_claim BEFORE INSERT ON schedule_run_intents
		BEGIN SELECT RAISE(ABORT, 'scheduler cannot persist the claim'); END`)
	if unavailable := run(503); !strings.Contains(stringArg(unavailable, "error"), "重试") {
		t.Fatal(unavailable)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 0, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id=?", 0, id)
	if schedule := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, 200)["schedule"]); schedule["lastStatus"] != "pending" || schedule["runCount"] != float64(0) {
		t.Fatal(schedule)
	}
	i95ChatExec(t, m, "DROP TRIGGER fixture_blocks_schedule_claim")
	i95ChatExec(t, m, `CREATE TRIGGER fixture_blocks_schedule_chat BEFORE INSERT ON messages
		WHEN NEW.role='user' BEGIN SELECT RAISE(ABORT, 'user message temporarily unavailable'); END`)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	feed, unsubscribe := m.events.Subscribe(ctx)
	defer unsubscribe()
	if accepted := run(200); accepted["scheduleId"] != id {
		t.Fatal(accepted)
	}
	var notice Message
	for notice.ID == "" {
		select {
		case event := <-feed:
			if event.Type == eventlog.TypeMessageCreated {
				var msg Message
				if json.Unmarshal(event.Payload, &msg) == nil && msg.SessionID == session && strings.Contains(msg.Text, "定时任务投递失败") {
					notice = msg
				}
			}
		case <-ctx.Done():
			t.Fatal("scheduled conversation did not publish its persisted refusal")
		}
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND role='agent' AND status='done'", 1, notice.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='user'", 0, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=? AND published=1 AND pause=0", 1, id)
	if schedule := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, 200)["schedule"]); schedule["lastStatus"] != "failed" || schedule["runCount"] != float64(1) {
		t.Fatal(schedule)
	}
	if len(provider.Requests()) != 0 {
		t.Fatal("unadmitted work reached the model")
	}
	i95ChatExec(t, m, "DROP TRIGGER fixture_blocks_schedule_chat")
	// Observe completion through the real committed schedule state before reading it.
	run(200)
	awaitChatTest(t, recovered.ready, "later manual run completed after storage recovered")
	if schedule := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, 200)["schedule"]); schedule["lastStatus"] != "done" || schedule["runCount"] != float64(2) {
		t.Fatal(schedule)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id=?", 0, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 2, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='user' AND text=?", 1, session, prompt)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 1, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=? AND published=1", 1, id)
}

type i95LogObserver struct {
	once  sync.Once
	match string
	seen  chan struct{}
}

func (o *i95LogObserver) Write(payload []byte) (int, error) {
	if strings.Contains(string(payload), o.match) {
		o.once.Do(func() { close(o.seen) })
	}
	return len(payload), nil
}

func TestIntegrationI95SchedulerRetriesSilentCompletionWithoutAdmittingAnotherTurn(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Schedule one-request queue")
	timer := &i95ScheduleClock{now: time.Now(), beforeSleep: m.wg.Wait}
	m.schedClock = timer
	logs := &i95LogObserver{match: "保存定时投递结果待重试", seen: make(chan struct{})}
	m.log = slog.New(slog.NewTextHandler(logs, nil))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered, continueReply := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(continueReply) })
	defer release()
	start := sync.OnceFunc(func() { close(entered) })
	var replies atomic.Int32
	m.provider = loopProvider{func(callCtx context.Context, request llm.ChatRequest) (<-chan llm.Event, error) {
		if request.MaxTokens == 450 && strings.Contains(request.Messages[0].Content, "判断用户消息是否已引出") {
			return loopStream(loopDelta(`{}`)), nil
		}
		replies.Add(1)
		start()
		select {
		case <-continueReply:
			return loopStream(loopDelta("@@CATEGORY: consultation\nCompleted the calendar review.")), nil
		case <-callCtx.Done():
			return nil, callCtx.Err()
		}
	}}
	const prompt = "Please check the calendar"
	created := sol30Object(t, fiveHTTP(t, mux, "POST", "/api/schedules", map[string]any{"sessionId": session, "title": "One-time calendar review",
		"trigger": map[string]string{"type": "once", "expr": timer.Now().Add(time.Hour).Format(time.RFC3339), "timezone": "UTC"}, "prompt": prompt}, 201)["schedule"])
	id := stringArg(created, "id")
	path := "/api/schedules/" + id
	i95ChatExec(t, m, `CREATE TRIGGER fixture_defers_schedule_completion BEFORE DELETE ON schedule_run_intents
		BEGIN SELECT RAISE(ABORT, 'outcome could not commit'); END`)
	fiveHTTP(t, mux, "POST", path+"/run-now", nil, 200)
	awaitChatTest(t, entered, "schedule admitted and began the first browser request")
	if duplicate := fiveHTTP(t, mux, "POST", path+"/run-now", nil, 200); duplicate["scheduleId"] != id {
		t.Fatal(duplicate)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 1, id)
	release()
	awaitChatTest(t, logs.seen, "schedule kept the successful outcome for the next retry")
	if pending := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, 200)["schedule"]); pending["lastStatus"] != "running" || pending["runCount"] != float64(1) {
		t.Fatal(pending)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id=?", 1, id)
	i95ChatExec(t, m, "DROP TRIGGER fixture_defers_schedule_completion")
	ticks := make(chan time.Time, 2)
	ticks <- timer.Now()
	ticks <- timer.Now()
	close(ticks)
	m.runScheduleTicks(ctx, ticks)
	if completed := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, 200)["schedule"]); completed["lastStatus"] != "done" || completed["runCount"] != float64(1) {
		t.Fatal(completed)
	}
	if replies.Load() != 1 {
		t.Fatalf("completion retry produced %d model requests", replies.Load())
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id=?", 0, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=?", 0, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 1, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND status='done' AND text IN (?,?)", 2, session, prompt, "Completed the calendar review.")
}

func TestIntegrationI95RunNowDeduplicatesDifferentWallClockClaimsWhileActive(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Schedule idempotency inbox")
	timer := &i95ScheduleClock{now: time.Date(2026, time.January, 5, 16, 9, 0, 0, time.UTC)}
	m.schedClock = timer
	started, release := make(chan struct{}), make(chan struct{})
	var starts atomic.Int32
	m.schedTurn = func(ctx context.Context, _ string, _ string) error {
		if starts.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	schedule := sol30Object(t, fiveHTTP(t, mux, "POST", "/api/schedules", map[string]any{
		"sessionId": session, "title": "Deduplicate running manual execution", "trigger": map[string]string{
			"type": "interval", "expr": "3600", "timezone": "UTC",
		}, "prompt": "Complete the deterministic schedule fixture",
	}, 201)["schedule"])
	id := stringArg(schedule, "id")
	path := "/api/schedules/" + id
	first := fiveHTTP(t, mux, "POST", path+"/run-now", nil, 200)
	if first["scheduleId"] != id {
		t.Fatal(first)
	}
	awaitChatTest(t, started, "first run admitted")
	timer.mu.Lock()
	timer.now = timer.now.Add(time.Millisecond)
	timer.mu.Unlock()
	second := fiveHTTP(t, mux, "POST", path+"/run-now", nil, 200)
	if second["scheduleId"] != id {
		t.Fatal(second)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 1, id)
	if current := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, 200)["schedule"]); current["runCount"] != float64(1) || current["lastStatus"] != "running" {
		t.Fatalf("duplicate run changed active schedule state: %#v", current)
	}
	close(release)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		current := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, 200)["schedule"])
		if current["lastStatus"] == "done" {
			if current["runCount"] != float64(1) || starts.Load() != 1 {
				t.Fatalf("one request produced duplicate work: runCount=%v starts=%d", current["runCount"], starts.Load())
			}
			assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id=?", 0, id)
			assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, session)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	current := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, 200)["schedule"])
	t.Fatalf("deterministic scheduled turn never completed: %#v", current)
}

func (s *i95ScheduleObservedStore) Write(ctx context.Context, action func(*sql.Tx) error) error {
	err := s.chatStore.Write(ctx, action)
	if err == nil {
		var state string
		if s.chatStore.QueryRow(ctx, "SELECT last_status FROM schedules WHERE id=?", s.id).Scan(&state) == nil && s.state == state {
			s.once.Do(func() { close(s.ready) })
		}
	}
	return err
}

func TestIntegrationI95ScheduleDueTickAdmitsRealChatAndDisablesOneOff(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Scheduled review")
	start := time.Date(2026, 1, 5, 16, 9, 0, 0, time.UTC)
	timer := &i95ScheduleClock{now: start}
	m.schedClock = timer
	m.provider = loopProvider{func(_ context.Context, _ llm.ChatRequest) (<-chan llm.Event, error) {
		return loopStream(loopDelta("已核对排程。")), nil
	}}
	m.schedTurn = func(ctx context.Context, sessionID, prompt string) error {
		_, err := m.startTurn(ctx, sessionID, prompt, ClassRefine, nil, "")
		if err == nil {
			m.wg.Wait()
		}
		return err
	}
	const prompt = "检查定时报告"
	one := sol30Object(t, fiveHTTP(t, mux, "POST", "/api/schedules", map[string]any{"sessionId": session, "title": "One-off review",
		"prompt": prompt, "triggerType": "once", "triggerExpr": start.Add(time.Minute).Format(time.RFC3339)}, 201)["schedule"])
	id := stringArg(one, "id")
	observer := &i95ScheduleObservedStore{chatStore: m.store, id: id, state: "done", ready: make(chan struct{})}
	m.store = observer
	advance := func() {
		ticks := make(chan time.Time, 1)
		ticks <- timer.Now()
		close(ticks)
		m.runScheduleTicks(t.Context(), ticks)
	}
	advance()
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 0, id)
	timer.Sleep(time.Minute)
	advance()
	awaitChatTest(t, observer.ready, "one-off schedule completes its real chat turn")
	advance()
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=? AND status='ended'", 1, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='user' AND text=?", 1, session, prompt)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='agent' AND status='done' AND text=?", 1, session, "已核对排程。")
	get := sol30Object(t, fiveHTTP(t, mux, http.MethodGet, "/api/schedules/"+id, nil, 200)["schedule"])
	if get["lastStatus"] != "done" || get["nextRunAt"] != float64(0) || get["runCount"] != float64(1) || get["enabled"] != false {
		t.Fatal(get)
	}
}

func TestIntegrationI95SchedulePausesForApprovalFromActualScheduledChat(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Scheduled review approvals")
	t0 := time.Now().Add(-time.Minute)
	timer := &i95ScheduleClock{now: t0}
	m.schedClock = timer
	fiveHTTP(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": owner, "approval": "ask"}, 200)
	i95InstallScheduledReview(m)
	row := sol30Object(t, fiveHTTP(t, mux, "POST", "/api/schedules", map[string]any{"sessionId": owner, "title": "Daily sign-off",
		"trigger": map[string]string{"type": "interval", "expr": "600", "timezone": "UTC"}, "prompt": "启动定时复核流程"}, 201)["schedule"])
	id := stringArg(row, "id")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	feed, unsubscribe := m.events.Subscribe(ctx)
	defer unsubscribe()
	path := "/api/schedules/" + id
	fiveHTTP(t, mux, "POST", path+"/run-now", nil, 200)
	var notice Message
	for notice.ID == "" {
		select {
		case <-ctx.Done():
			state := fiveHTTP(t, mux, "GET", path, nil, 200)
			approvals := fiveHTTP(t, mux, "GET", "/api/approvals?sessionId="+owner, nil, 200)
			t.Fatalf("no persisted approval pause message: %v %v", state, approvals)
		case event := <-feed:
			if event.Type != eventlog.TypeMessageCreated {
				continue
			}
			var msg Message
			if json.Unmarshal(event.Payload, &msg) == nil && msg.SessionID == owner && strings.Contains(msg.Text, "已自动暂停") {
				notice = msg
			}
		}
	}
	schedule := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, 200)["schedule"])
	if schedule["enabled"] != false || schedule["nextRunAt"] != float64(0) || schedule["lastStatus"] != "failed" || schedule["runCount"] != float64(1) {
		t.Fatal(schedule)
	}
	approvals := fiveHTTP(t, mux, "GET", "/api/approvals?sessionId="+owner, nil, 200)
	entry := sol30Object(t, i95ChatItems(t, approvals["approvals"], 1)[0])
	approval := stringArg(entry, "id")
	if approval == "" || entry["status"] != "pending" || entry["risk"] != "R3" {
		t.Fatal(entry)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=? AND pause=1 AND published=1", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND session_id=? AND text LIKE ?", 1, notice.ID, owner, "%"+approval+"%已自动暂停%")
	timer.Sleep(10 * time.Minute)
	ticks := make(chan time.Time, 1)
	ticks <- timer.Now()
	close(ticks)
	m.runScheduleTicks(t.Context(), ticks)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 1, id)
	fiveHTTP(t, mux, "POST", "/api/approvals/"+approval+"?sessionId="+owner, map[string]any{"decision": "allow_once"}, 200)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=? AND title='Scheduled report review'", 1, owner)
	if still := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, 200)["schedule"]); still["enabled"] != false {
		t.Fatal(still)
	}
}

func i95InstallScheduledReview(m *Module) {
	m.provider = loopProvider{func(_ context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
		if len(req.Tools) == 0 {
			return loopStream(loopDelta(`{"route":"main","confidence":1,"reason":"scheduled review"}`)), nil
		}
		if req.Messages[len(req.Messages)-1].Role == "tool" {
			return loopStream(loopDelta("@@CATEGORY: progress\n等待确认后继续。")), nil
		}
		return loopStream(llm.Event{Kind: llm.KindToolCall, ToolCall: &llm.ToolCall{ID: "workflow-request", Type: "function",
			Function: llm.FunctionCall{Name: "actions_invoke", Arguments: `{"name":"workflow.start","args":{"title":"Scheduled report review"}}`}}}), nil
	}}
	m.schedTurn = func(ctx context.Context, sessionID, prompt string) error {
		_, err := m.startTurn(ctx, sessionID, prompt, ClassRefine, nil, "")
		if err == nil {
			m.wg.Wait()
		}
		return err
	}
}

func TestIntegrationI95SchedulePendingApprovalStopsFutureClaimsWhileReceiptStorageRecovers(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Pending calendar approval")
	timer := &i95ScheduleClock{now: time.Now().Add(-time.Minute)}
	m.schedClock = timer
	i95InstallScheduledReview(m)
	notices := &i95LogObserver{match: "保存定时投递结果待重试", seen: make(chan struct{})}
	m.log = slog.New(slog.NewTextHandler(notices, nil))
	fiveHTTP(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": owner, "approval": "ask"}, 200)
	row := sol30Object(t, fiveHTTP(t, mux, "POST", "/api/schedules", map[string]any{"sessionId": owner, "title": "Review daily",
		"triggerType": "interval", "triggerExpr": "3", "prompt": "请复核定时任务"}, 201)["schedule"])
	id := stringArg(row, "id")
	i95ChatExec(t, m, `CREATE TRIGGER fixture_interrupts_schedule_receipt BEFORE INSERT ON schedule_receipts
		BEGIN SELECT RAISE(ABORT, 'approval pause cannot be recorded'); END`)
	tick := func() {
		t.Helper()
		timer.Sleep(3 * time.Second)
		ticks := make(chan time.Time, 1)
		ticks <- timer.Now()
		close(ticks)
		m.runScheduleTicks(t.Context(), ticks)
	}
	tick()
	awaitChatTest(t, notices.seen, "actual approval pause is queued for consistent retry")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=? AND status='pending'", 1, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=?", 0, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id=?", 1, id)
	tick()
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 1, owner)
	i95ChatExec(t, m, "DROP TRIGGER fixture_interrupts_schedule_receipt")
	i95ChatExec(t, m, `CREATE TRIGGER fixture_blocks_schedule_intent_close BEFORE DELETE ON schedule_run_intents
		BEGIN SELECT RAISE(ABORT, 'running schedule intent could not close'); END`)
	tick()
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id=?", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=?", 0, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 1, owner)
	i95ChatExec(t, m, "DROP TRIGGER fixture_blocks_schedule_intent_close")
	tick()
	paused := sol30Object(t, fiveHTTP(t, mux, "GET", "/api/schedules/"+id, nil, 200)["schedule"])
	if paused["enabled"] != false || paused["lastStatus"] != "failed" || paused["runCount"] != float64(1) || paused["nextRunAt"] != float64(0) {
		t.Fatal(paused)
	}
	tick()
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id=?", 0, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=? AND pause=1 AND published=1", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND text LIKE '%已自动暂停%'", 1, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, owner)
}

func TestIntegrationI95SchedulePublicationRetriesWithoutLosingReceiptStatusOrMessage(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Scheduled delivery outbox")
	m.schedClock = &i95ScheduleClock{now: time.Now()}
	blocked := &i95LogObserver{match: "发布定时投递回执待重试", seen: make(chan struct{})}
	m.log = slog.New(slog.NewTextHandler(blocked, nil))
	response := fiveHTTP(t, mux, "POST", "/api/schedules", map[string]any{"sessionId": owner, "title": "Review imported summaries",
		"triggerType": "interval", "triggerExpr": "600", "prompt": "Summarize the latest project"}, 201)
	id := stringArg(sol30Object(t, response["schedule"]), "id")
	path := "/api/schedules/" + id
	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_scheduled_chat BEFORE INSERT ON messages
		WHEN NEW.role='user' BEGIN SELECT RAISE(ABORT, 'scheduled turn is not available'); END`)
	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_schedule_publication BEFORE UPDATE OF published ON schedule_receipts
		WHEN NEW.published=1 BEGIN SELECT RAISE(ABORT, 'receipt publication could not commit'); END`)
	fiveHTTP(t, mux, "POST", path+"/run-now", nil, 200)
	awaitChatTest(t, blocked.seen, "real failure notice has reached the durable delivery outbox")
	var notice string
	if err := m.store.QueryRow(t.Context(), "SELECT message_id FROM schedule_receipts WHERE schedule_id=? AND published=0", id).Scan(&notice); err != nil || notice == "" {
		t.Fatalf("durable unpublished message missing: %q (%v)", notice, err)
	}
	verifyPending := func() {
		t.Helper()
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=? AND message_id=? AND published=0", 1, id, notice)
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=?", 0, notice)
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 0, eventlog.TypeMessageCreated, notice)
	}
	verifyPending()
	i95ChatExec(t, m, "ALTER TABLE schedule_receipts RENAME TO temporarily_unreadable_delivery_receipts")
	m.retryScheduleReceipts(t.Context())
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=?", 0, notice)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 0, eventlog.TypeMessageCreated, notice)
	i95ChatExec(t, m, "ALTER TABLE temporarily_unreadable_delivery_receipts RENAME TO schedule_receipts")
	verifyPending()
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_schedule_publication")
	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_schedule_notice BEFORE INSERT ON messages
		WHEN NEW.role='agent' AND NEW.text LIKE '定时任务投递失败%'
		BEGIN SELECT RAISE(ABORT, 'notice history could not commit'); END`)
	m.retryScheduleReceipts(t.Context())
	verifyPending()
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_schedule_notice")
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_scheduled_chat")
	for range 2 {
		m.retryScheduleReceipts(t.Context())
	}
	loaded := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, 200)["schedule"])
	if loaded["lastStatus"] != "failed" || loaded["runCount"] != float64(1) {
		t.Fatal(loaded)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=? AND message_id=? AND published=1", 1, id, notice)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 1, eventlog.TypeMessageCreated, notice)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, owner)
	thread := "/api/sessions/" + owner + "/messages/all"
	message := sol30Object(t, i95ChatItems(t, fiveHTTP(t, mux, "GET", thread, nil, 200)["messages"], 1)[0])
	if message["id"] != notice || !strings.Contains(stringArg(message, "text"), "定时任务投递失败") {
		t.Fatal(message)
	}
}

func TestIntegrationI95SchedulerBootstrapRepairsMissingCalendarAndRecoversOneMissedRun(t *testing.T) {
	m, mux := generationSite(t)
	scope := i95ChatSession(t, mux, "main", "Restarted schedule inbox")
	now := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	boot := make(chan time.Time, 1)
	m.schedClock = &i95ScheduleClock{now: now, boot: boot, beforeSleep: m.wg.Wait}
	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已处理补投。"}})
	schedule := func(name string) string {
		t.Helper()
		data := sol30Object(t, fiveHTTP(t, mux, "POST", "/api/schedules", map[string]any{
			"sessionId": scope, "title": name, "triggerType": "interval", "triggerExpr": "300", "prompt": "复核历史到期任务"}, 201)["schedule"])
		id := stringArg(data, "id")
		if id == "" {
			t.Fatal(data)
		}
		return id
	}
	repair, overdue, future := schedule("Old missing calendar"), schedule("Missed delivery"), schedule("Future untouched")
	unsupported := schedule("Retired scheduling rule")
	i95ChatExec(t, m, "UPDATE schedules SET next_run_at=0 WHERE id=?", repair)
	i95ChatExec(t, m, "UPDATE schedules SET next_run_at=? WHERE id=?", now.Add(-10*time.Minute).UnixMilli(), overdue)
	i95ChatExec(t, m, "UPDATE schedules SET next_run_at=0,trigger_type='retired_rule' WHERE id=?", unsupported)
	observer := &i95ScheduleObservedStore{chatStore: m.store, id: overdue, state: "done", ready: make(chan struct{})}
	m.store = observer
	bootFailed := &i95LogObserver{match: "定时投递领取失败，将等待重试", seen: make(chan struct{})}
	m.log = slog.New(slog.NewTextHandler(bootFailed, nil))
	i95ChatExec(t, m, `CREATE TRIGGER fixture_blocks_startup_claim BEFORE INSERT ON schedule_run_intents
		WHEN NEW.schedule_id='`+overdue+`' BEGIN SELECT RAISE(ABORT, 'startup catch-up claim not persisted'); END`)
	m.startScheduler(t.Context())
	t.Cleanup(m.stopScheduler)
	boot <- now
	awaitChatTest(t, bootFailed.seen, "scheduler startup exposes a rejected overdue claim for retry")
	m.stopScheduler()
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=?", 0, scope)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 0, overdue)
	i95ChatExec(t, m, "DROP TRIGGER fixture_blocks_startup_claim")
	m.startScheduler(t.Context())
	boot <- now
	awaitChatTest(t, observer.ready, "scheduler bootstrap catches up the missed clock")
	m.stopScheduler()
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 1, overdue)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id IN (?,?,?)", 0, repair, future, unsupported)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='user' AND text='复核历史到期任务'", 1, scope)
	items := i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/schedules", nil, 200)["schedules"], 4)
	for _, value := range items {
		item := sol30Object(t, value)
		if item["id"] == unsupported {
			if item["nextRunAt"] != float64(0) || item["runCount"] != float64(0) {
				t.Fatalf("unsupported historical recurrence invented a delivery: %v", item)
			}
			continue
		}
		if item["nextRunAt"] != float64(now.Add(5*time.Minute).UnixMilli()) {
			t.Fatalf("startup did not restore calendar: %v", item)
		}
		if item["id"] == overdue && (item["runCount"] != float64(1) || item["lastStatus"] != "done") {
			t.Fatal(item)
		}
	}
	updatedRule := sol30Object(t, fiveHTTP(t, mux, "PATCH", "/api/schedules/"+unsupported,
		map[string]any{"triggerType": "interval", "triggerExpr": "600"}, 200)["schedule"])
	if updatedRule["triggerType"] != "interval" || updatedRule["nextRunAt"] != float64(m.scheduleClock().Now().Add(10*time.Minute).UnixMilli()) {
		t.Fatal(updatedRule)
	}

	i95ChatExec(t, m, `CREATE TRIGGER deny_schedule_removal BEFORE DELETE ON schedules
		BEGIN SELECT RAISE(ABORT, 'fixture refused to remove schedule'); END`)
	fiveHTTP(t, mux, "DELETE", "/api/schedules/"+future, nil, 500)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedules WHERE id=?", 1, future)
	i95ChatExec(t, m, "DROP TRIGGER deny_schedule_removal")
	i95ChatExec(t, m, "ALTER TABLE schedules RENAME TO temporarily_unavailable_schedules")
	fiveHTTP(t, mux, "GET", "/api/schedules", nil, 500)
	m.recoverSchedules(t.Context())
	i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_schedules RENAME TO schedules")
	fiveHTTP(t, mux, "DELETE", "/api/schedules/"+future, nil, 200)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedules WHERE id=?", 0, future)
}

func TestIntegrationI95SchedulerRecoversRejectedDueClaimWithoutRepeatingOtherWork(t *testing.T) {
	m, mux := generationSite(t)
	scope := i95ChatSession(t, mux, "main", "Independent scheduled reports")
	now := time.Now()
	timer := &i95ScheduleClock{now: now, beforeSleep: m.wg.Wait}
	m.schedClock = timer
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\nReviewed the scheduled report."}})
	m.provider = model
	t.Cleanup(m.wg.Wait)
	create := func(title string) string {
		t.Helper()
		result := fiveHTTP(t, mux, "POST", "/api/schedules", map[string]any{"sessionId": scope, "title": title,
			"triggerType": "interval", "triggerExpr": "600", "prompt": "Review report " + title}, 201)
		schedule := sol30Object(t, result["schedule"])
		id := stringArg(schedule, "id")
		if id == "" || schedule["nextRunAt"] != float64(now.Add(10*time.Minute).UnixMilli()) {
			t.Fatal(schedule)
		}
		return id
	}
	blocked, clear := create("Blocked"), create("Independent")
	legacy := create("Legacy calendar")
	blockedDone := &i95ScheduleObservedStore{chatStore: m.store, id: blocked, state: "done", ready: make(chan struct{})}
	clearDone := &i95ScheduleObservedStore{chatStore: blockedDone, id: clear, state: "done", ready: make(chan struct{})}
	legacyDone := &i95ScheduleObservedStore{chatStore: clearDone, id: legacy, state: "done", ready: make(chan struct{})}
	m.store = legacyDone
	advance := func() {
		t.Helper()
		ticks := make(chan time.Time, 1)
		ticks <- timer.Now()
		close(ticks)
		m.runScheduleTicks(t.Context(), ticks)
	}
	timer.Sleep(10 * time.Minute)
	i95ChatExec(t, m, "ALTER TABLE schedules RENAME TO unavailable_due_schedules")
	advance()
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/schedule.list", nil, 500), "ACTION_INTERNAL")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, scope)
	i95ChatExec(t, m, "ALTER TABLE unavailable_due_schedules RENAME TO schedules")
	i95ChatExec(t, m, `UPDATE schedules SET created_at='unreadable legacy time' WHERE id=?`, legacy)
	if list := fiveHTTP(t, mux, "GET", "/api/schedules", nil, 500); list["schedules"] != nil {
		t.Fatalf("partially read calendar was exposed: %v", list)
	}
	i95ChatExec(t, m, `CREATE TRIGGER fixture_rejects_only_one_due_claim BEFORE INSERT ON schedule_run_intents
		WHEN NEW.schedule_id='`+blocked+`' BEGIN SELECT RAISE(ABORT, 'one due report could not claim'); END`)
	advance()
	awaitChatTest(t, clearDone.ready, "independent due schedule still completed")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 0, blocked)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 1, clear)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 0, legacy)
	if waiting := sol30Object(t, fiveHTTP(t, mux, "GET", "/api/schedules/"+blocked, nil, 200)["schedule"]); waiting["lastStatus"] != "pending" || waiting["runCount"] != float64(0) {
		t.Fatal(waiting)
	}
	i95ChatExec(t, m, "DROP TRIGGER fixture_rejects_only_one_due_claim")
	advance()
	awaitChatTest(t, blockedDone.ready, "repaired due schedule completed once")
	i95ChatExec(t, m, `UPDATE schedules SET created_at=? WHERE id=?`, now.UnixMilli(), legacy)
	advance()
	awaitChatTest(t, legacyDone.ready, "repaired legacy calendar was delivered once")
	advance()
	i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/schedules", nil, 200)["schedules"], 3)
	for _, id := range []string{blocked, clear, legacy} {
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 1, id)
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedules WHERE id=? AND last_status='done' AND run_count=1 AND enabled=1", 1, id)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 3, scope)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='user' AND text IN ('Review report Blocked','Review report Independent','Review report Legacy calendar')", 3, scope)
	if len(model.Requests()) != 3 {
		t.Fatalf("scheduled model requests=%d", len(model.Requests()))
	}
}

func TestIntegrationI95ScheduleEditorDoesNotSavePartialChangesOrRecreateDeletedSchedule(t *testing.T) {
	m, mux := generationSite(t)
	scope := i95ChatSession(t, mux, "main", "Editor schedule scope")
	m.schedClock = &scheduleTestClock{now: time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)}
	const all = "/api/schedules"
	invalid := fiveHTTP(t, mux, "POST", all, map[string]any{"sessionId": scope, "prompt": "Review", "trigger": map[string]any{"type": "interval", "expr": nil}}, 400)
	if !strings.Contains(stringArg(invalid, "error"), "trigger.expr") {
		t.Fatal(invalid)
	}
	input := map[string]any{"sessionId": scope, "prompt": "Review draft reports", "triggerType": "interval", "triggerExpr": "90"}
	i95ChatExec(t, m, `CREATE TRIGGER fixture_rejects_schedule_save BEFORE INSERT ON schedules
		BEGIN SELECT RAISE(ABORT, 'calendar write unavailable'); END`)
	respond := func(method, path string, payload map[string]any) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(sol30JSON(t, payload)))
		mux.ServeHTTP(response, req)
		return response
	}
	if response := respond("POST", all, input); response.Code < 400 {
		t.Fatal(response.Body)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedules WHERE session_id=?", 0, scope)
	i95ChatExec(t, m, "DROP TRIGGER fixture_rejects_schedule_save")
	created := sol30Object(t, fiveHTTP(t, mux, "POST", all, input, 201)["schedule"])
	id := stringArg(created, "id")
	if id == "" || created["title"] != "定时任务" || created["prompt"] != input["prompt"] {
		t.Fatal(created)
	}
	path := all + "/" + id
	edit := map[string]any{"prompt": "Pause delivery while reviewing", "enabled": false}
	i95ChatExec(t, m, `CREATE TRIGGER fixture_rejects_schedule_edit BEFORE UPDATE OF prompt ON schedules
		BEGIN SELECT RAISE(ABORT, 'calendar changes unavailable'); END`)
	if response := respond("PATCH", path, edit); response.Code < 400 {
		t.Fatal(response.Body)
	}
	if before := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, 200)["schedule"]); before["prompt"] != input["prompt"] || before["enabled"] != true || before["nextRunAt"] != created["nextRunAt"] {
		t.Fatal(before)
	}
	i95ChatExec(t, m, "DROP TRIGGER fixture_rejects_schedule_edit")
	if disabled := sol30Object(t, fiveHTTP(t, mux, "PATCH", path, edit, 200)["schedule"]); disabled["enabled"] != false || disabled["nextRunAt"] != float64(0) || disabled["prompt"] != edit["prompt"] {
		t.Fatal(disabled)
	}
	gate := &i95WriteGate{chatStore: m.store, before: make(chan struct{}), allow: make(chan struct{})}
	m.store = gate
	release := sync.OnceFunc(func() { close(gate.allow) })
	defer release()
	answer := make(chan *httptest.ResponseRecorder, 1)
	go func() { answer <- respond("PATCH", path, map[string]any{"enabled": true}) }()
	awaitChatTest(t, gate.before, "editor loaded the schedule before saving its new calendar")
	fiveHTTP(t, mux, "DELETE", path, nil, 200)
	release()
	if response := awaitChatTest(t, answer, "the original editor learns of concurrent removal"); response.Code != 404 {
		t.Fatalf("PATCH of removed schedule returned %d: %s", response.Code, response.Body)
	}
	fiveHTTP(t, mux, "GET", path, nil, 404)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedules WHERE session_id=?", 0, scope)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 0, id)
}
