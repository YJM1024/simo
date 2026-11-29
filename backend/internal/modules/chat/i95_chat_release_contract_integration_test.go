package chat

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationI95GlobalPermissionDefaultsApplyWithoutReplacingSessionOverrides(t *testing.T) {
	m, mux := generationSite(t)
	ordinary := i95ChatSession(t, mux, "main", "Inherited workspace restrictions")
	scoped := i95ChatSession(t, mux, "main", "Operator-reviewed inventory")
	const perms = "/api/permissions"
	fiveHTTP(t, mux, "POST", perms, map[string]string{"sessionId": scoped, "sandbox": "workspace-write", "approval": "ask"}, 200)
	updated := fiveHTTP(t, mux, "POST", perms, map[string]string{"sandbox": "read-only", "approval": "never"}, 200)
	if updated["sessionId"] != "" || updated["sandbox"] != "read-only" || updated["approval"] != "never" {
		t.Fatal(updated)
	}
	newScope := i95ChatSession(t, mux, "main", "Created after workspace restriction")
	for _, owner := range []string{ordinary, newScope} {
		if got := fiveHTTP(t, mux, "GET", perms+"?sessionId="+owner, nil, 200); got["sessionId"] != owner || got["sandbox"] != "read-only" || got["approval"] != "never" {
			t.Fatal(got)
		}
	}
	const name, content = "inventory-release-note.txt", "Inventory verified for release"
	tools := []llm.ToolCall{i95ToolScriptCall(t, "reviewed-write", "write_file", map[string]any{"path": name, "content": content})}
	answer := func(owner, prompt string) string {
		t.Helper()
		model := i95ToolTurnScripts(tools)
		m.provider = model
		return i95ReadModelToolTurn(t, m, mux, model, owner, prompt)["reviewed-write"]
	}
	t.Cleanup(m.wg.Wait)
	if denied := answer(ordinary, "Check whether the inventory note may be saved"); !strings.Contains(denied, "code=sandbox_denied") {
		t.Fatal(denied)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 0, ordinary)
	path := filepath.Join(m.sandbox.Workspace, name)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("global read-only rule left a file: %v", err)
	}
	if got := fiveHTTP(t, mux, "GET", perms+"?sessionId="+scoped, nil, 200); got["sandbox"] != "workspace-write" || got["approval"] != "ask" {
		t.Fatal(got)
	}
	waiting := answer(scoped, "Save the inventory note after an operator reviews it")
	listed := fiveHTTP(t, mux, "GET", "/api/approvals?sessionId="+scoped, nil, 200)
	pending := sol30Object(t, i95ChatItems(t, listed["approvals"], 1)[0])
	id := stringArg(pending, "id")
	if id == "" || pending["status"] != "pending" || !strings.Contains(waiting, "PENDING_APPROVAL approvalId="+id) {
		t.Fatal(waiting, pending)
	}
	fiveHTTP(t, mux, "POST", "/api/approvals/"+id+"?sessionId="+scoped, map[string]string{"decision": "allow_once"}, 200)
	if bytes, err := os.ReadFile(path); err != nil || string(bytes) != content {
		t.Fatalf("reviewed note is unavailable: %q (%v)", bytes, err)
	}
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type='permission.changed'
		AND json_extract(payload,'$.sessionId')='' AND json_extract(payload,'$.sandbox')='read-only'`, 1)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND session_id=? AND status='approved'", 1, id, scoped)
}

func TestIntegrationI95ActionSendAdmissionRollsBackBeforeUserMessageOrProviderCall(t *testing.T) {
	const answer = "已检查收货记录。"
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n" + answer}})
	site := newFollowupSite(t, model)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	const path = "/api/actions/chat.send"
	args := map[string]string{"sessionId": site.work, "text": "请核对收货记录。"}
	i95ChatExec(t, site.chat, `CREATE TRIGGER fixture_declines_action_turn BEFORE INSERT ON turns
		BEGIN SELECT RAISE(ABORT, 'conversation admission temporarily unavailable'); END`)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", path, args, 500), "ACTION_INTERNAL")
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, site.work)
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM messages WHERE session_id=?", 0, site.work)
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?", 0, eventlog.TypeActionExecuted, site.work)
	if len(model.Requests()) != 0 {
		t.Fatal("uncommitted action reached the provider")
	}
	i95ChatExec(t, site.chat, "DROP TRIGGER fixture_declines_action_turn")
	accepted := sol30Object(t, fiveHTTP(t, mux, "POST", path, args, 200)["data"])
	reply := loopLast(t, site, site.work)
	messageID := stringArg(accepted, "messageId")
	if messageID == "" || reply.Text != answer || reply.Status != StatusDone {
		t.Fatal(accepted, reply)
	}
	public := i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+site.work, nil, 200)["messages"], 2)
	if request := sol30Object(t, public[0]); request["id"] != messageID || request["text"] != args["text"] {
		t.Fatal(public)
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM turns WHERE session_id=? AND status='ended'", 1, site.work)
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?", 1, eventlog.TypeActionExecuted, site.work)
}

type i95ScheduleReceiptPublicationGate struct {
	chatEvents
	claimed  atomic.Bool
	entered  chan string
	proceed  <-chan struct{}
	returned chan error
}

func (g *i95ScheduleReceiptPublicationGate) AppendWith(ctx context.Context, entries []eventlog.Entry, write func(*sql.Tx) error) ([]eventlog.Event, error) {
	if len(entries) == 1 && entries[0].Type == eventlog.TypeMessageCreated {
		if msg, ok := entries[0].Payload.(Message); ok && strings.HasPrefix(msg.Text, "定时任务投递失败") && g.claimed.CompareAndSwap(false, true) {
			g.entered <- msg.ID
			<-g.proceed
			committed, err := g.chatEvents.AppendWith(ctx, entries, write)
			g.returned <- err
			return committed, err
		}
	}
	return g.chatEvents.AppendWith(ctx, entries, write)
}

func TestIntegrationI95ScheduleWorkerAndRecoveryTickPublishOneReceipt(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Concurrent scheduled delivery")
	m.schedClock = &i95ScheduleClock{now: time.Date(2026, 10, 9, 9, 0, 0, 0, time.UTC)}
	request := map[string]any{"sessionId": owner, "title": "Review open deliveries", "triggerType": "weekly", "triggerExpr": "Frday 10:00", "timezone": "UTC", "prompt": "Summarize today's deliveries"}
	invalid := fiveHTTP(t, mux, "POST", "/api/schedules", request, 400)
	if !strings.Contains(stringArg(invalid, "error"), "weekly 周几需为 1-7") {
		t.Fatal(invalid)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedules WHERE session_id=?", 0, owner)
	request["triggerExpr"] = "fri 10:00"
	saved := sol30Object(t, fiveHTTP(t, mux, "POST", "/api/schedules", request, 201)["schedule"])
	id := stringArg(saved, "id")
	if id == "" {
		t.Fatal(saved)
	}
	path := "/api/schedules/" + id
	proceed := make(chan struct{})
	release := sync.OnceFunc(func() { close(proceed) })
	defer release()
	gate := &i95ScheduleReceiptPublicationGate{chatEvents: m.events, entered: make(chan string, 1), proceed: proceed, returned: make(chan error, 1)}
	m.events = gate
	i95ChatExec(t, m, `CREATE TRIGGER fixture_declines_scheduled_turn BEFORE INSERT ON turns
		BEGIN SELECT RAISE(ABORT, 'scheduled conversation admission temporarily unavailable'); END`)
	fiveHTTP(t, mux, "POST", path+"/run-now", nil, 200)
	queued := awaitChatTest(t, gate.entered, "scheduled worker committed its outbox record")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=? AND message_id=? AND published=0", 1, id, queued)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=?", 0, queued)
	tick := make(chan time.Time, 1)
	tick <- m.scheduleClock().Now()
	close(tick)
	m.runScheduleTicks(t.Context(), tick)
	before := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, 200)["schedule"])
	if before["lastStatus"] != "failed" || before["runCount"] != float64(1) {
		t.Fatal(before)
	}
	release()
	if err := awaitChatTest(t, gate.returned, "already-published receipt claim is released"); !errors.Is(err, errScheduleReceiptPublished) {
		t.Fatalf("overlapping delivery did not observe the committed first receipt: %v", err)
	}
	thread := i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+owner, nil, 200)["messages"], 1)
	if receipt := sol30Object(t, thread[0]); receipt["id"] != queued || receipt["category"] != "progress" || !strings.HasPrefix(stringArg(receipt, "text"), "定时任务投递失败") {
		t.Fatal(thread)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=? AND message_id=? AND published=1", 1, id, queued)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 1, eventlog.TypeMessageCreated, queued)
}
