package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationI95WatchdogStartupRecoversLegacyRepliesAndRetriesRejectedState(t *testing.T) {
	m, mux := generationSite(t)
	parent := i95ChatSession(t, mux, "main", "Interrupted chat")
	other := i95ChatSession(t, mux, "main", "Unaffected chat")
	for _, item := range []struct{ id, session, text, state string }{
		{"await-store", parent, "Already streamed", "streaming"},
		{"empty-stream", parent, "", "streaming"},
		{"ordinary", other, "Previous completed answer", "done"},
	} {
		i95ChatExec(t, m, "INSERT INTO messages(id,session_id,role,text,at,status) VALUES(?,?,'agent',?,1,?)", item.id, item.session, item.text, item.state)
	}
	i95ChatExec(t, m, `CREATE TRIGGER ignore_recovery_update BEFORE UPDATE OF status ON messages
		WHEN NEW.id='await-store' BEGIN SELECT RAISE(IGNORE); END`)
	i95ChatExec(t, m, `CREATE TRIGGER fixture_unavailable_idle_hint BEFORE INSERT ON events
		WHEN NEW.type='status' AND json_extract(NEW.payload,'$.state')='idle'
		BEGIN SELECT RAISE(ABORT, 'startup status hint unavailable'); END`)
	ctx, cancel := context.WithCancel(t.Context())
	if err := m.Start(ctx); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		stop, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		if err := m.Stop(stop); err != nil {
			t.Error(err)
		}
	})
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id='await-store' AND status='streaming' AND finished_at=0", 1)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM recovery_actions WHERE ref_id='await-store'", 0)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')='await-store'", 0, eventlog.TypeReplyDone)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id='empty-stream' AND status='failed' AND finished_at>0", 1)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type='status' AND json_extract(payload,'$.state')='idle'", 0)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')='empty-stream'", 1, eventlog.TypeReplyDone)
	i95ChatExec(t, m, "DROP TRIGGER fixture_unavailable_idle_hint")
	i95ChatExec(t, m, "DROP TRIGGER ignore_recovery_update")
	m.recoverStaleStreaming(ctx)
	m.recoverStaleStreaming(ctx)
	each := make(map[string]map[string]any)
	for _, row := range i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+parent, nil, 200)["messages"], 2) {
		msg := sol30Object(t, row)
		each[stringArg(msg, "id")] = msg
		if msg["status"] != "failed" || msg["finishedAt"].(float64) <= 0 || !strings.Contains(stringArg(msg, "text"), "未完成的回复") {
			t.Fatalf("history did not read back the recovered status: %v", msg)
		}
	}
	if !strings.HasPrefix(stringArg(each["await-store"], "text"), "Already streamed") {
		t.Fatal(each)
	}
	for _, kind := range []string{eventlog.TypeReplyDone, eventlog.TypeMessageDone} {
		for _, id := range []string{"empty-stream", "await-store"} {
			assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?
				AND json_extract(payload,'$.reason')='instance_restarted_streaming_recovered'`, 1, kind, id)
			assertDeliveryCount(t, m, "SELECT COUNT(*) FROM recovery_actions WHERE ref_id=? AND action='streaming_recovered'", 1, id)
		}
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id='ordinary' AND status='done' AND text='Previous completed answer'", 1)
}

func TestIntegrationI95WatchdogDistinguishesIdleAndTotalForActualAdmittedStreams(t *testing.T) {
	t.Setenv("SIMO_STREAM_IDLE_TIMEOUT_MS", "200")
	t.Setenv("SIMO_TURN_TIMEOUT_MS", "1000")
	for _, budget := range []struct {
		name, reason, phrase string
		total                bool
	}{
		{"idle", "reply_idle_timeout", "长时间没有新内容", false},
		{"total", "reply_total_timeout", "本轮总时长超过上限", true},
	} {
		t.Run(budget.name, func(t *testing.T) {
			m, mux := generationSite(t)
			scope := i95ChatSession(t, mux, "main", "Watchdog run")
			entered := make(chan struct{})
			m.provider = loopProvider{func(ctx context.Context, _ llm.ChatRequest) (<-chan llm.Event, error) {
				stream := make(chan llm.Event)
				close(entered)
				go func() { <-ctx.Done(); close(stream) }()
				return stream, nil
			}}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			feed, unsubscribe := m.events.Subscribe(ctx)
			defer unsubscribe()
			fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": scope, "text": "持续检查运行状况"}, 202)
			awaitChatTest(t, entered, "admitted provider holds a stream")
			m.mu.Lock()
			var active *activeTurn
			for _, current := range m.active {
				active = current
			}
			m.mu.Unlock()
			if active == nil {
				t.Fatal("the database accepted no still-running turn")
			}
			m.recoverStaleStreaming(ctx)
			assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND status='streaming'", 1, active.ReplyID)
			boundary := active.lastActivity.Load() + 200
			if budget.total {
				boundary = active.StartedAt + 1000
				active.lastActivity.Store(boundary - 5)
			}
			m.checkTurnWatchdogAt(boundary)
			if why := active.timeout(); why != "" {
				t.Fatalf("closed exactly at threshold: %q", why)
			}
			m.checkTurnWatchdogAt(boundary + 1)
			for {
				select {
				case <-ctx.Done():
					t.Fatalf("no committed timeout terminal event: %v", ctx.Err())
				case event := <-feed:
					if event.Type != eventlog.TypeReplyDone {
						continue
					}
					var data donePayload
					if err := json.Unmarshal(event.Payload, &data); err != nil || data.ID != active.ReplyID || data.Reason != budget.reason || data.Status != StatusFailed {
						t.Fatalf("watchdog result = %+v (%v)", data, err)
					}
				}
				break
			}
			m.wg.Wait()
			m.checkTurnWatchdogAt(boundary + 100)
			assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE id=? AND status='timeout' AND ended_at>0", 1, active.ID)
			assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 1, eventlog.TypeMessageDone, active.ReplyID)
			var text string
			if err := m.store.QueryRow(t.Context(), "SELECT text FROM messages WHERE id=? AND status='failed'", active.ReplyID).Scan(&text); err != nil || !strings.Contains(text, budget.phrase) {
				t.Fatalf("stored notice: %q (%v)", text, err)
			}
		})
	}
}

func TestIntegrationI95WatchdogDatabaseReadFailureDoesNotInventTerminalEvents(t *testing.T) {
	m, mux := generationSite(t)
	scope := i95ChatSession(t, mux, "main", "Temporarily unavailable history")
	i95ChatExec(t, m, "INSERT INTO messages(id,session_id,role,text,at,status) VALUES('paused-failure',?,'agent','Partial',1,'streaming')", scope)
	ctx := t.Context()
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "ALTER TABLE messages RENAME TO held_message_fixture")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	m.recoverStaleStreaming(ctx)
	fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+scope, nil, 500)
	fiveHTTP(t, mux, "GET", "/api/messages/search?sessionId="+scope+"&q=Partial", nil, 500)
	fiveHTTP(t, mux, "POST", "/api/sessions/"+scope+"/read", nil, 500)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeReplyDone)
	i95ChatExec(t, m, "ALTER TABLE held_message_fixture RENAME TO messages")
	m.recoverStaleStreaming(ctx)
	if restored := fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+scope, nil, 200); sol30Object(t, i95ChatItems(t, restored["messages"], 1)[0])["status"] != "failed" {
		t.Fatal(restored)
	}
}

func TestIntegrationI95WatchdogRetainsStreamUntilTurnAndMessageCanCommitTogether(t *testing.T) {
	t.Setenv("SIMO_STREAM_IDLE_TIMEOUT_MS", "historical-invalid-setting")
	t.Setenv("SIMO_TURN_TIMEOUT_MS", "600000")
	m, mux := generationSite(t)
	scope := i95ChatSession(t, mux, "main", "Interrupted draft")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	m.provider = loopProvider{func(ctx context.Context, request llm.ChatRequest) (<-chan llm.Event, error) {
		if request.MaxTokens == 450 && strings.Contains(request.Messages[0].Content, "判断用户消息是否已引出") {
			return loopStream(loopDelta(`{}`)), nil
		}
		stream := make(chan llm.Event, 1)
		stream <- loopDelta("@@CATEGORY: consultation\nOriginal partial review")
		go func() { <-ctx.Done(); close(stream) }()
		return stream, nil
	}}
	t.Cleanup(func() {
		m.mu.Lock()
		for _, stream := range m.active {
			stream.cancel()
		}
		m.mu.Unlock()
		m.wg.Wait()
	})
	feed, unsubscribe := m.events.Subscribe(ctx)
	defer unsubscribe()
	notices := &i95LogObserver{match: "保存回复超时失败，将等待重试", seen: make(chan struct{})}
	m.log = slog.New(slog.NewTextHandler(notices, nil))
	const partial = "Original partial review"
	fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": scope, "text": "Please check the material"}, 202)
	var reply string
	for reply == "" {
		select {
		case <-ctx.Done():
			t.Fatal("provider did not produce its partial output")
		case event := <-feed:
			if event.Type == eventlog.TypeReplyDelta {
				var data deltaPayload
				if json.Unmarshal(event.Payload, &data) == nil && data.SessionID == scope && data.Delta == partial {
					reply = data.ID
				}
			}
		}
	}
	active := m.findActive(scope, reply)
	if active == nil {
		t.Fatal("reply not active during its stream")
	}
	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_timed_out_turn BEFORE UPDATE OF status ON turns
		WHEN NEW.status='timeout' BEGIN SELECT RAISE(ABORT, 'turn status could not commit'); END`)
	boundary := active.lastActivity.Load() + defaultStreamIdleTimeout.Milliseconds()
	m.checkTurnWatchdogAt(boundary)
	if active.timeout() != "" {
		t.Fatal("bad configuration should retain the default waiting time")
	}
	m.checkTurnWatchdogAt(boundary + 1)
	awaitChatTest(t, notices.seen, "the actual timeout transaction refuses to commit")
	// Both the canceled model loop and the watchdog may try to save the
	// timeout. Keep the write failure active until both paths have settled.
	m.wg.Wait()
	active.timeoutCommitMu.Lock()
	active.timeoutCommitMu.Unlock()
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND status='streaming' AND text=?", 1, reply, partial)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE id=? AND status='running'", 1, active.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 0, eventlog.TypeReplyDone, reply)
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_timed_out_turn")
	i95ChatExec(t, m, "ALTER TABLE messages RENAME TO temporarily_unreadable_timeout_reply")
	m.checkTurnWatchdogAt(boundary + 2)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM temporarily_unreadable_timeout_reply WHERE id=? AND status='streaming' AND text=?", 1, reply, partial)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE id=? AND status='running'", 1, active.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 0, eventlog.TypeReplyDone, reply)
	i95ChatExec(t, m, "ALTER TABLE temporarily_unreadable_timeout_reply RENAME TO messages")
	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_timed_out_reply BEFORE UPDATE OF status ON messages
		WHEN OLD.status='streaming' AND NEW.status='failed' BEGIN SELECT RAISE(ABORT, 'reply could not commit'); END`)
	m.checkTurnWatchdogAt(boundary + 3)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND status='streaming' AND text=?", 1, reply, partial)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE id=? AND status='running'", 1, active.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM recovery_actions WHERE ref_id=?", 0, reply)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 0, eventlog.TypeReplyDone, reply)
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_timed_out_reply")
	m.checkTurnWatchdogAt(boundary + 4)
	m.checkTurnWatchdogAt(boundary + 5)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND status='failed' AND text LIKE ?", 1, reply, partial+"%回复超时%")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE id=? AND status='timeout' AND ended_at>0", 1, active.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 1, eventlog.TypeReplyDone, reply)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM recovery_actions WHERE ref_id=? AND action='streaming_timeout'", 1, reply)
}
