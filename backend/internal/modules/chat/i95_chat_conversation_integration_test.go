package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"simo/internal/core/eventlog"
	"simo/internal/modules/sessions"
	"simo/internal/platform/httpserver"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ConversationWebSocketReplayMutationAndReadCursor(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "WS conversation")
	other := i95ChatSession(t, mux, "main", "Independent WS conversation")
	_, first := i95ChatActionCard(t, mux, owner, fiveCardSchema(""))
	_, foreign := i95ChatActionCard(t, mux, other, fiveCardSchema(""))
	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已完成在线复核。"}})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.CloseNow() })
	read := func(kind string) map[string]any {
		t.Helper()
		for {
			var frame struct {
				Type string         `json:"type"`
				Data map[string]any `json:"data"`
			}
			if err := wsjson.Read(ctx, client, &frame); err != nil {
				t.Fatalf("waiting for %s: %v", kind, err)
			}
			if frame.Data["sessionId"] == other || frame.Data["id"] == foreign {
				t.Fatalf("subscribed socket received unrelated data: %+v", frame)
			}
			if frame.Type == kind {
				return frame.Data
			}
		}
	}
	send := func(kind string, data any) {
		t.Helper()
		if err := wsjson.Write(ctx, client, map[string]any{"type": kind, "data": data}); err != nil {
			t.Fatal(err)
		}
	}
	read("hello")
	if err := client.Write(ctx, websocket.MessageText, []byte("{")); err != nil {
		t.Fatal(err)
	}
	if bad := read("error"); bad["code"] != codeBadRequest {
		t.Fatal(bad)
	}
	for _, malformed := range []string{"subscribe", "chat", "correct"} {
		send(malformed, []int{1})
		if rejected := read("error"); rejected["code"] != codeBadRequest || !strings.Contains(stringArg(rejected, "message"), malformed+".data") {
			t.Fatal(rejected)
		}
	}
	send("subscribe", map[string]any{"sessionId": owner, "since": -1})
	if replay := read(eventlog.TypeMessageCreated); replay["id"] != first || replay["sessionId"] != owner {
		t.Fatalf("replay scope or stored message changed: %v", replay)
	}
	const text, mutation = "请在线核对这份记录", "i95-ws-mutation"
	send("chat", map[string]any{"text": text, "clientMutationId": mutation})
	done := read(eventlog.TypeReplyDone)
	if done["status"] != "done" || done["sessionId"] != owner {
		t.Fatal(done)
	}
	m.wg.Wait()
	rerun := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": owner, "text": text, "clientMutationId": mutation}, 202)
	id := stringArg(rerun, "messageId")
	if id == "" || rerun["idempotent"] != true {
		t.Fatal(rerun)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND session_id=? AND role='user' AND text=?", 1, id, owner, text)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 1, owner)
	send("correct", map[string]any{"targetMessageId": id, "text": "attempted edit"})
	if rejected := read("error"); rejected["code"] != "edit_disabled" {
		t.Fatal(rejected)
	}
	send("chat", map[string]any{"text": " "})
	if noText := read("error"); noText["code"] != codeBadRequest {
		t.Fatal(noText)
	}
	send("visibility-check", map[string]any{})
	if unrecognized := read("error"); unrecognized["code"] != codeBadRequest {
		t.Fatal(unrecognized)
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/messages/"+id+"/edit", map[string]any{"text": "second attempted edit"}, 400), "edit_disabled")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND text=?", 1, id, text)
	before := fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+owner+"&limit=2", nil, 200)
	if before["hasMore"] != true || stringArg(before, "nextBefore") != id {
		t.Fatal(before)
	}
	after := fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+owner+"&limit=2&before="+id, nil, 200)
	if row := sol30Object(t, i95ChatItems(t, after["messages"], 1)[0]); row["id"] != first || after["hasMore"] != false {
		t.Fatal(after)
	}
	fiveHTTP(t, mux, "POST", "/api/sessions/"+owner+"/read", nil, 200)
	fiveHTTP(t, mux, "POST", "/api/sessions/"+owner+"/read", nil, 200)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM session_read_cursors WHERE session_id=? AND last_read_message_id=?", 1, owner, done["id"])
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?", 1, eventlog.TypeSessionRead, owner)

	i95ChatObjectAction(t, mux, "session.archive", map[string]any{"id": owner})
	send("chat", map[string]any{"text": "Late followup"})
	if denied := read("error"); denied["code"] != codeSessionArchived {
		t.Fatal(denied)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 1, owner)
}

func TestIntegrationI95WebSocketReplaysFollowupOnlyToItsSourceAndChild(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "0")
	const grant = "我授权你在子会话跟进。"
	const title = "合同复核"
	model := loopProvider{stream: func(_ context.Context, request llm.ChatRequest) (<-chan llm.Event, error) {
		if strings.Contains(request.Messages[0].Content, "判断用户消息是否已引出") {
			decision := `{"issueKey":"contract-review","title":"` + title + `","summary":"核对本次合同条款。","grantQuote":"` + grant + `"}`
			return loopStream(loopDelta(decision)), nil
		}
		return loopStream(loopDelta("@@CATEGORY: consultation\n已记录合同复核。")), nil
	}}
	site := newFollowupSite(t, model)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	since, err := site.events.LatestID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sent := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": site.work, "text": grant + "请帮我核对本次合同条款。"}, 202)
	site.chat.wg.Wait()
	followup := sol30Object(t, i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/sessions/"+site.work+"/followups", nil, 200)["followups"], 1)[0])
	child, task := stringArg(followup, "childSessionId"), stringArg(followup, "taskId")
	if child == "" || task == "" || followup["sourceMessageId"] != sent["messageId"] || followup["status"] != "active" {
		t.Fatal(followup)
	}
	stored := sol30Object(t, fiveHTTP(t, mux, "GET", "/api/sessions/"+child+"/tasks/"+task, nil, 200)["task"])
	if stored["id"] != task || stored["title"] != title || stored["sessionId"] != child {
		t.Fatal(stored)
	}
	assertDeliveryCount(t, site.chat, `SELECT COUNT(*) FROM events WHERE id>? AND type=? AND
		json_extract(payload,'$.sourceSessionId')=? AND json_extract(payload,'$.childSessionId')=?`, 1, since, eventlog.TypeFollowupUpdated, site.work, child)
	// A workspace status frame marks the end of this replay window for every subscription.
	barrier, err := site.events.Append(ctx, eventlog.TypeStatus, statusPayload{State: "idle"})
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range []struct {
		id   string
		want int
	}{{site.work, 1}, {child, 1}, {"main", 0}, {"", 0}} {
		conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/ws", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		if err := wsjson.Write(ctx, conn, map[string]any{"type": "subscribe", "data": map[string]any{"sessionId": scope.id, "since": since}}); err != nil {
			t.Fatal(err)
		}
		seen := 0
		for {
			var frame struct {
				ID   int64          `json:"id"`
				Type string         `json:"type"`
				Data map[string]any `json:"data"`
			}
			if err := wsjson.Read(ctx, conn, &frame); err != nil {
				t.Fatalf("scope %q did not reach the replay barrier: %v", scope.id, err)
			}
			if frame.ID == barrier.ID {
				break
			}
			if frame.Type == eventlog.TypeFollowupUpdated {
				seen++
				if frame.Data["sourceSessionId"] != site.work || frame.Data["childSessionId"] != child {
					t.Fatal(frame)
				}
			}
		}
		if seen != scope.want {
			t.Fatalf("scope %q received %d follow-up refreshes, want %d", scope.id, seen, scope.want)
		}
	}
}

func TestIntegrationI95ConversationSearchAndDiagnosticsUseDurableConversationScope(t *testing.T) {
	m, mux := generationSite(t)
	parent := i95ChatSession(t, mux, "main", "Search owner")
	child := i95ChatSession(t, mux, parent, "Search child")
	stranger := i95ChatSession(t, mux, "main", "Independent search")
	m.debug = true
	debugMux := http.NewServeMux()
	m.Register(debugMux)
	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已记录。"}})
	for _, scope := range []string{parent, child, stranger} {
		reply := i95ChatObjectAction(t, mux, "chat.send", map[string]any{"sessionId": scope, "text": "Invoice milestone " + scope})
		m.wg.Wait()
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND session_id=?", 1, reply["messageId"], scope)
	}
	decisions := fiveHTTP(t, mux, "GET", "/api/decisions?sessionId="+child, nil, 200)
	decision := sol30Object(t, i95ChatItems(t, decisions["decisions"], 1)[0])
	if decision["kind"] == "" || decision["turnId"] == "" || decision["payload"] == nil {
		t.Fatal(decision)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE id=? AND session_id=?", 1, decision["turnId"], child)
	mainDecisions := fiveHTTP(t, mux, "GET", "/api/decisions?sessionId=main", nil, 200)
	if fallback := fiveHTTP(t, mux, "GET", "/api/decisions", nil, 200); sol30JSON(t, fallback) != sol30JSON(t, mainDecisions) {
		t.Fatal(fallback)
	}
	i95ChatItems(t, i95ChatAction(t, mux, "session.decisions", nil), 3)
	observed := sol30Object(t, fiveHTTP(t, debugMux, "GET", "/api/debug/last-llm-request", nil, 200)["request"])
	if !strings.Contains(sol30JSON(t, observed["messages"]), "Invoice milestone "+stranger) {
		t.Fatal(observed)
	}
	query := "/api/messages/search?q=Invoice&sessionId=" + parent
	closed := fiveHTTP(t, mux, "GET", query, nil, 200)
	if row := sol30Object(t, i95ChatItems(t, closed["messages"], 1)[0]); row["sessionId"] != parent || closed["total"] != float64(1) {
		t.Fatal(closed)
	}
	expanded := fiveHTTP(t, mux, "GET", query+"&includeChildren=yes", nil, 200)
	found := make(map[string]bool)
	for _, item := range i95ChatItems(t, expanded["messages"], 2) {
		found[stringArg(sol30Object(t, item), "sessionId")] = true
	}
	if !found[parent] || !found[child] || found[stranger] || expanded["total"] != float64(2) {
		t.Fatal(expanded)
	}
	i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+parent+"&includeChildren=yes", nil, 200)["messages"], 4)
	i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/messages/search?q=%20", nil, 200)["messages"], 0)
	i95ChatItems(t, i95ChatAction(t, mux, "chat.list", map[string]any{"sessionId": stranger}), 2)

	i95ChatExec(t, m, "ALTER TABLE decisions RENAME TO unavailable_decisions_fixture")
	fiveHTTP(t, mux, "GET", "/api/decisions?sessionId="+parent, nil, 500)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/session.decisions", nil, 500), "ACTION_INTERNAL")
	i95ChatExec(t, m, "ALTER TABLE unavailable_decisions_fixture RENAME TO decisions")
	childDecisions := "/api/decisions?sessionId=" + child
	var encoded string
	var at int64
	if err := m.store.QueryRow(t.Context(), "SELECT payload,created_at FROM decisions WHERE id=?", decision["id"]).Scan(&encoded, &at); err != nil {
		t.Fatal(err)
	}
	i95ChatExec(t, m, "UPDATE decisions SET payload='legacy plain decision' WHERE id=?", decision["id"])
	if legacy := sol30Object(t, i95ChatItems(t, fiveHTTP(t, mux, "GET", childDecisions, nil, 200)["decisions"], 1)[0]); legacy["payload"] != "legacy plain decision" || legacy["id"] != decision["id"] {
		t.Fatal(legacy)
	}
	i95ChatExec(t, m, "UPDATE decisions SET created_at='unreadable historical date' WHERE id=?", decision["id"])
	if failed := fiveHTTP(t, mux, "GET", childDecisions, nil, 500); failed["decisions"] != nil {
		t.Fatal(failed)
	}
	i95ChatExec(t, m, "UPDATE decisions SET payload=?,created_at=? WHERE id=?", encoded, at, decision["id"])
	i95ChatExec(t, m, `INSERT INTO decisions(id,turn_id,kind,payload,created_at) VALUES ('imported-decision-for-diagnostics',?,?,?,?)`,
		decision["turnId"], decision["kind"], encoded, at+1)
	i95ChatExec(t, m, "ALTER TABLE decisions RENAME TO original_diagnostic_projection")
	i95ChatExec(t, m, "CREATE INDEX diagnostic_history_order ON original_diagnostic_projection(created_at DESC,id DESC)")
	i95ChatExec(t, m, `CREATE VIEW decisions AS SELECT id,turn_id,kind,created_at,CASE WHEN id='`+stringArg(decision, "id")+`'
		THEN json_extract('invalid legacy decision projection','$.payload') ELSE payload END AS payload
		FROM original_diagnostic_projection INDEXED BY diagnostic_history_order`)
	if failed := fiveHTTP(t, mux, "GET", childDecisions, nil, 500); failed["decisions"] != nil {
		t.Fatal(failed)
	}
	i95ChatExec(t, m, "DROP VIEW decisions")
	i95ChatExec(t, m, "ALTER TABLE original_diagnostic_projection RENAME TO decisions")
	i95ChatExec(t, m, "DELETE FROM decisions WHERE id='imported-decision-for-diagnostics'")
	if recovered := sol30Object(t, i95ChatItems(t, fiveHTTP(t, mux, "GET", childDecisions, nil, 200)["decisions"], 1)[0]); recovered["id"] != decision["id"] || recovered["turnId"] != decision["turnId"] || recovered["createdAt"] != float64(at) {
		t.Fatal(recovered)
	}
}

func i95ChatUpload(t *testing.T, mux http.Handler, session string, files map[string]string, status int) map[string]any {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for name, data := range files {
		part, err := writer.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/api/uploads?sessionId="+session, &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, req)
	if res.Code != status {
		t.Fatalf("upload returned %d, want %d: %s", res.Code, status, res.Body)
	}
	var out map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestIntegrationI95ConversationUploadRollbackReadbackAndAdmission(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Attachment owner")
	foreign := i95ChatSession(t, mux, "main", "Unrelated attachment")
	assertUploadError := func(raw map[string]any, code string) {
		t.Helper()
		sol30ErrorCode(t, raw, code)
	}
	for _, invalid := range []struct {
		files  map[string]string
		status int
		code   string
	}{
		{map[string]string{}, 400, "missing_file"},
		{map[string]string{"empty.txt": ""}, 400, "empty_file"},
		{map[string]string{"valid.txt": "valid", "unavailable.extension": "regular text"}, 415, "unsupported_type"},
		{map[string]string{"one.txt": "1", "two.txt": "2", "three.txt": "3", "four.txt": "4", "five.txt": "5", "six.txt": "6"}, 400, "too_many_attachments"},
	} {
		assertUploadError(i95ChatUpload(t, mux, owner, invalid.files, invalid.status), invalid.code)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM uploads WHERE session_id=?", 0, owner)
	i95ChatExec(t, m, `CREATE TRIGGER reject_uploaded_record BEFORE INSERT ON uploads
		WHEN NEW.name='declined.txt' BEGIN SELECT RAISE(ABORT, 'fixture refused upload row'); END`)
	assertUploadError(i95ChatUpload(t, mux, owner, map[string]string{"declined.txt": "not stored", "accepted.txt": "also rolled back"}, 500), "internal")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM uploads WHERE session_id=?", 0, owner)
	entries, err := os.ReadDir(filepath.Join(m.sandbox.Workspace, uploadsRoot, owner))
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed batch created committed files: %v (%v)", entries, err)
	}
	i95ChatExec(t, m, "DROP TRIGGER reject_uploaded_record")

	const contents = "January invoice\nPaid"
	longName := strings.Repeat("z", 165) + ".txt"
	uploaded := sol30Object(t, i95ChatItems(t, i95ChatUpload(t, mux, owner, map[string]string{longName: contents}, 200)["attachments"], 1)[0])
	id, name := stringArg(uploaded, "id"), stringArg(uploaded, "name")
	if id == "" || name == "" || name == longName || !strings.HasSuffix(name, ".txt") || uploaded["size"] != float64(len(contents)) {
		t.Fatal(uploaded)
	}
	meta := sol30Object(t, fiveHTTP(t, mux, "GET", "/api/uploads/"+id+"/meta", nil, 200)["upload"])
	if meta["name"] != name || meta["id"] != id {
		t.Fatal(meta)
	}
	for _, mode := range []struct{ query, disposition string }{{"", "attachment"}, {"?preview=1", "inline"}} {
		res := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/api/uploads/"+id+mode.query, nil)
		mux.ServeHTTP(res, req)
		if res.Code != 200 || res.Body.String() != contents || res.Header().Get("X-Content-Type-Options") != "nosniff" ||
			!strings.HasPrefix(res.Header().Get("Content-Disposition"), mode.disposition) {
			t.Fatalf("file delivery %s did not preserve safe body and headers: %d %v", mode.disposition, res.Code, res.Header())
		}
	}
	foreignAttempt := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": foreign, "text": "Read an unrelated attachment", "attachments": []string{id}}, 400)
	if foreignAttempt["code"] != "invalid_attachment" {
		t.Fatal(foreignAttempt)
	}
	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已附上原件。"}})
	result := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": owner, "text": "查看这份发票", "attachments": []string{id, id}}, 202)
	m.wg.Wait()
	messageID := stringArg(result, "id")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM message_attachments WHERE message_id=? AND upload_id=?", 1, messageID, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, foreign)
	thread := fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+owner, nil, 200)
	head := sol30Object(t, i95ChatItems(t, thread["messages"], 2)[0])
	if file := sol30Object(t, i95ChatItems(t, head["attachments"], 1)[0]); head["id"] != messageID || file["id"] != id {
		t.Fatal(head)
	}
}

func TestIntegrationI95ConversationWebSocketReportsFailedReplayAndReconnects(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Durable replay")
	other := i95ChatSession(t, mux, "main", "Separate replay")
	_, foreign := i95ChatActionCard(t, mux, other, fiveCardSchema(""))
	_, previous := i95ChatActionCard(t, mux, owner, fiveCardSchema(""))
	_, own := i95ChatActionCard(t, mux, owner, fiveCardSchema(""))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	direct := httptest.NewRecorder()
	mux.ServeHTTP(direct, httptest.NewRequestWithContext(t.Context(), "GET", "/api/ws", nil))
	if direct.Code < 400 || direct.Code >= 500 {
		t.Fatalf("ordinary HTTP request unexpectedly negotiated a socket: %d", direct.Code)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	type frame struct {
		Type string         `json:"type"`
		Data map[string]any `json:"data"`
	}
	connect := func() *websocket.Conn {
		t.Helper()
		sock, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/ws?sessionId="+owner+"&since=0", nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = sock.CloseNow() })
		var greeting frame
		if err := wsjson.Read(ctx, sock, &greeting); err != nil || greeting.Type != "hello" {
			t.Fatalf("no reconnect greeting: %+v (%v)", greeting, err)
		}
		return sock
	}
	assertReadFailure := func() {
		t.Helper()
		broken := connect()
		defer broken.CloseNow()
		var failure frame
		if err := wsjson.Read(ctx, broken, &failure); err != nil || failure.Type != "error" || failure.Data["code"] != codeInternal ||
			!strings.Contains(stringArg(failure.Data, "message"), "回放") {
			t.Fatalf("failed replay was not visible: %+v (%v)", failure, err)
		}
	}
	var lastBeforeFailure int64
	if err := m.store.QueryRow(ctx, "SELECT id FROM events WHERE type=? AND json_extract(payload,'$.id')=?", eventlog.TypeMessageCreated, own).Scan(&lastBeforeFailure); err != nil {
		t.Fatal(err)
	}
	i95ChatExec(t, m, "ALTER TABLE events RENAME TO unavailable_replay_fixture")
	assertReadFailure()
	// Legacy deployments can expose a compatibility projection of journals.
	// Fail evaluation at a later row to ensure a partial replay never advances the browser.
	i95ChatExec(t, m, `CREATE VIEW events AS SELECT id,at,type,
		CASE WHEN id=`+strconv.FormatInt(lastBeforeFailure, 10)+` THEN json_extract('invalid historical JSON','$.payload') ELSE payload END AS payload
		FROM unavailable_replay_fixture`)
	rows, err := m.store.Query(ctx, `SELECT id, at, type, payload FROM events WHERE id > 0 ORDER BY id ASC`)
	if err != nil {
		t.Fatal(err)
	}
	var sawValidRow bool
	for rows.Next() {
		var record eventlog.Event
		var payload []byte
		if err := rows.Scan(&record.ID, &record.At, &record.Type, &payload); err != nil {
			_ = rows.Close()
			t.Fatal(err)
		}
		var fields map[string]any
		if record.Type == eventlog.TypeMessageCreated && json.Unmarshal(payload, &fields) == nil && fields["id"] == previous {
			sawValidRow = true
		}
	}
	if err := rows.Err(); err == nil || !sawValidRow {
		_ = rows.Close()
		t.Fatalf("fixture must read a valid scoped message before SQLite stops iteration: saw valid=%v, err=%v", sawValidRow, err)
	}
	_ = rows.Close()
	assertReadFailure()
	i95ChatExec(t, m, "DROP VIEW events")
	i95ChatExec(t, m, "ALTER TABLE unavailable_replay_fixture RENAME TO events")

	restarted := connect()
	var replayed []string
	for len(replayed) < 2 {
		var reply frame
		if err := wsjson.Read(ctx, restarted, &reply); err != nil {
			t.Fatal(err)
		}
		if reply.Data["sessionId"] == other || reply.Data["id"] == foreign {
			t.Fatalf("reconnect returned a different conversation: %+v", reply)
		}
		if reply.Type == eventlog.TypeMessageCreated {
			if reply.Data["sessionId"] != owner {
				t.Fatal(reply)
			}
			replayed = append(replayed, stringArg(reply.Data, "id"))
		}
	}
	if replayed[0] != previous || replayed[1] != own {
		t.Fatal(replayed)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id') IN (?,?)",
		2, eventlog.TypeMessageCreated, own, foreign)
}

func TestIntegrationI95ConversationWebSocketResumesAfterLastFrameAndResolvesLegacyOwners(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Conversation recovered after reconnect")
	other := i95ChatSession(t, mux, "main", "Separate conversation before reconnect")
	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\nReview complete."}})
	_, acknowledged := i95ChatActionCard(t, mux, owner, fiveCardSchema(""))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	type frame struct {
		ID   int64          `json:"id"`
		Type string         `json:"type"`
		Data map[string]any `json:"data"`
	}
	connect := func(ctx context.Context, since int64) *websocket.Conn {
		t.Helper()
		sock, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/ws?sessionId="+owner+"&since="+strconv.FormatInt(since, 10), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = sock.CloseNow() })
		return sock
	}
	read := func(ctx context.Context, sock *websocket.Conn) frame {
		t.Helper()
		var got frame
		if err := wsjson.Read(ctx, sock, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	firstCtx, cancelFirst := context.WithTimeout(t.Context(), 5*time.Second)
	first := connect(firstCtx, 0)
	var last int64
	for last == 0 {
		got := read(firstCtx, first)
		if got.Type == eventlog.TypeMessageCreated && got.Data["id"] == acknowledged {
			last = got.ID
		}
	}
	_ = first.CloseNow()
	cancelFirst()
	send := func(scope, text string) string {
		t.Helper()
		receipt := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": scope, "text": text}, 202)
		m.wg.Wait()
		id := stringArg(receipt, "messageId")
		if id == "" {
			t.Fatal(receipt)
		}
		return id
	}
	foreign := send(other, "Review the unrelated report")
	note := send(owner, "Review the first missed report")
	// Pre-sequence clients stored only messageId. The real durable history row
	// still carries the authoritative owner, order and timestamp on replay.
	for _, id := range []string{foreign, note} {
		i95ChatExec(t, m, `UPDATE events SET payload=json_set(json_remove(payload,'$.id','$.sessionId','$.at','$.sequence'),'$.messageId',?)
			WHERE type=? AND json_extract(payload,'$.id')=?`, id, eventlog.TypeMessageCreated, id)
	}
	appendFixtureEvent := func(kind string, payload any) eventlog.Event {
		t.Helper()
		opCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		row, err := m.events.Append(opCtx, kind, payload)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	appendFixtureEvent(eventlog.TypeMessageDelta, map[string]any{"messageId": "historical-purged-message", "delta": "Former transcript"})
	badFrames := map[int64]bool{}
	for _, imported := range []struct {
		kind string
		data any
	}{
		{eventlog.TypeMessageDelta, map[string]any{"delta": "Older transcript without a conversation reference"}},
		{eventlog.TypeMessageDelta, []string{"Former transcript segment"}},
		{eventlog.TypeStatus, "legacy opaque status"},
	} {
		row := appendFixtureEvent(imported.kind, imported.data)
		badFrames[row.ID] = true
	}
	terminal := send(owner, "Review the second missed report")
	var at, sequence int64
	queryCtx, cancelQuery := context.WithTimeout(t.Context(), 5*time.Second)
	if err := m.store.QueryRow(queryCtx, "SELECT at,sequence FROM messages WHERE id=? AND session_id=?", note, owner).Scan(&at, &sequence); err != nil {
		cancelQuery()
		t.Fatal(err)
	}
	cancelQuery()
	secondCtx, cancelSecond := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelSecond()
	second := connect(secondCtx, last)
	var notes int
	for {
		got := read(secondCtx, second)
		if got.Type == "hello" {
			continue
		}
		if got.ID <= last {
			t.Fatalf("event order: after %d received %+v", last, got)
		}
		last = got.ID
		if badFrames[got.ID] || got.Data["sessionId"] == other || got.Data["id"] == acknowledged || got.Data["messageId"] == foreign || got.Data["messageId"] == "historical-purged-message" {
			t.Fatalf("invalid event survived scoped reconnect: %+v", got)
		}
		if got.Type == eventlog.TypeMessageCreated && got.Data["messageId"] == note {
			notes++
			if got.Data["at"] != float64(at) || got.Data["sequence"] != float64(sequence) {
				t.Fatal(got.Data)
			}
		}
		if got.Type == eventlog.TypeMessageCreated && got.Data["id"] == terminal {
			break
		}
	}
	if notes != 1 {
		t.Fatalf("first missing report was replayed %d times", notes)
	}
}

func TestIntegrationI95ConversationWebSocketStopsOnlyTheSelectedLiveReply(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Parallel responses")
	const firstRequest, secondRequest = "Please summarize the first report", "Please summarize the separate second report"
	const firstAnswer, secondAnswer = "Draft for the first report", "Finished the second report"
	finishFirst, finishSecond := make(chan struct{}), make(chan struct{})
	completeSecond := sync.OnceFunc(func() { close(finishSecond) })
	t.Cleanup(func() {
		close(finishFirst)
		completeSecond()
		m.wg.Wait()
	})
	m.provider = loopProvider{func(ctx context.Context, request llm.ChatRequest) (<-chan llm.Event, error) {
		if request.MaxTokens == 450 && strings.Contains(request.Messages[0].Content, "判断用户消息是否已引出") {
			return loopStream(loopDelta(`{}`)), nil
		}
		text := request.Messages[len(request.Messages)-1].Content
		gate, answer := finishFirst, firstAnswer
		if strings.Contains(text, secondRequest) {
			gate, answer = finishSecond, secondAnswer
		}
		frames := make(chan llm.Event, 1)
		frames <- loopDelta("@@CATEGORY: consultation\n" + answer)
		go func() {
			defer close(frames)
			select {
			case <-ctx.Done():
			case <-gate:
			}
		}()
		return frames, nil
	}}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	sock, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/ws?sessionId="+owner+"&since=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sock.CloseNow() })
	type frame struct {
		Type string         `json:"type"`
		Data map[string]any `json:"data"`
	}
	read := func(kind string) frame {
		t.Helper()
		for {
			var value frame
			if err := wsjson.Read(ctx, sock, &value); err != nil {
				t.Fatalf("waiting for %s: %v", kind, err)
			}
			if value.Type == kind {
				return value
			}
			if value.Type == "error" {
				t.Fatal(value)
			}
		}
	}
	read("hello")
	start := func(text string) string {
		t.Helper()
		fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": owner, "text": text}, 202)
		snapshot := read(eventlog.TypeReplyCreated)
		id := stringArg(snapshot.Data, "id")
		if id == "" || snapshot.Data["sessionId"] != owner {
			t.Fatal(snapshot)
		}
		return id
	}
	a, b := start(firstRequest), start(secondRequest)
	if a == b {
		t.Fatal("two independent replies received the same ID")
	}
	if err := wsjson.Write(ctx, sock, map[string]any{"type": "correct", "data": map[string]string{"messageId": a}}); err != nil {
		t.Fatal(err)
	}
	stopped := read(eventlog.TypeReplyRetracted)
	if stopped.Data["id"] != a || stopped.Data["sessionId"] != owner || stopped.Data["reason"] != "user_correct" {
		t.Fatal(stopped)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND status='streaming'", 1, b)
	// A second stop sent for the old ID must leave the other response streaming.
	if err := wsjson.Write(ctx, sock, map[string]any{"type": "correct", "data": map[string]string{"messageId": a}}); err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Write(ctx, sock, map[string]any{"type": "subscribe", "data": []int{1}}); err != nil {
		t.Fatal(err)
	}
	if barrier := read("error"); barrier.Data["code"] != codeBadRequest || !strings.Contains(stringArg(barrier.Data, "message"), "subscribe.data") {
		t.Fatal(barrier)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND status='streaming'", 1, b)
	completeSecond()
	finished := read(eventlog.TypeReplyDone)
	if finished.Data["id"] != b || finished.Data["status"] != "done" {
		t.Fatal(finished)
	}
	m.wg.Wait()
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=? AND status='retracted'", 1, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 1, eventlog.TypeReplyRetracted, a)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND status='done' AND text=?", 1, b, secondAnswer)
	const refinement = secondRequest + " with the corrected totals"
	request := map[string]any{"type": "correct", "data": map[string]string{"text": refinement}}
	i95ChatExec(t, m, `CREATE TRIGGER fixture_rejects_corrected_request BEFORE INSERT ON messages
		WHEN NEW.role='user' BEGIN SELECT RAISE(ABORT, 'revised question could not be stored'); END`)
	if err := wsjson.Write(ctx, sock, request); err != nil {
		t.Fatal(err)
	}
	if failed := read("error"); failed.Data["code"] != codeInternal || failed.Data["message"] != "修正失败" {
		t.Fatal(failed)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 2, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND text=?", 0, owner, refinement)
	i95ChatExec(t, m, "DROP TRIGGER fixture_rejects_corrected_request")
	if err := wsjson.Write(ctx, sock, request); err != nil {
		t.Fatal(err)
	}
	if completed := read(eventlog.TypeReplyDone); completed.Data["id"] == b || completed.Data["status"] != "done" || completed.Data["sessionId"] != owner {
		t.Fatal(completed)
	}
	m.wg.Wait()
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='user' AND text=?", 1, owner, refinement)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND status='done' AND text=?", 1, b, secondAnswer)
}

func TestIntegrationI95SocketTransportLossCancelsWriterAndRetainsDurableReplay(t *testing.T) {
	for _, afterClose := range []string{"notice", "heartbeat"} {
		t.Run(afterClose, func(t *testing.T) {
			m, mux := generationSite(t)
			owner := i95ChatSession(t, mux, "main", "Socket delivery")
			_, sent := i95ChatActionCard(t, mux, owner, fiveCardSchema(""))
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			heartbeat := make(chan time.Time, 1)
			disconnected := make(chan struct{})
			outcome := make(chan error, 1)
			mux.HandleFunc("GET /fixture/live", func(w http.ResponseWriter, r *http.Request) {
				conn, err := httpserver.AcceptWS(w, r)
				if err != nil {
					outcome <- err
					return
				}
				defer conn.Close(httpserver.CloseNormal, "done")
				// Drive production frame delivery using a controllable heartbeat on the
				// actual upgraded socket. The test keeps its worker scope alive after EOF.
				lifetime, cancelWriter := context.WithCancel(ctx)
				defer cancelWriter()
				out := make(chan wsEnvelope, wsSendBuffer)
				pumpDone, writerDone := make(chan struct{}), make(chan struct{})
				go func() {
					defer close(pumpDone)
					m.subscribeWS(lifetime, 0, true, owner, out)()
				}()
				go func() {
					defer close(writerDone)
					m.writeWSFrames(lifetime, cancelWriter, conn, out, heartbeat)
				}()
				if _, err := conn.Read(lifetime); err != nil {
					_ = conn.Close(httpserver.CloseNormal, "client closed")
					close(disconnected)
				}
				<-writerDone
				<-pumpDone
				outcome <- lifetime.Err()
			})
			server := httptest.NewServer(mux)
			t.Cleanup(server.Close)
			base := "ws" + strings.TrimPrefix(server.URL, "http")
			dial := func(path string) *websocket.Conn {
				t.Helper()
				socket, _, err := websocket.Dial(ctx, base+path, nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = socket.CloseNow() })
				return socket
			}
			type frame struct {
				ID   int64          `json:"id"`
				Type string         `json:"type"`
				Data map[string]any `json:"data"`
			}
			readCreation := func(socket *websocket.Conn) frame {
				t.Helper()
				for {
					var value frame
					if err := wsjson.Read(ctx, socket, &value); err != nil {
						t.Fatal(err)
					}
					if value.Type == eventlog.TypeMessageCreated {
						return value
					}
				}
			}
			firstSocket := dial("/fixture/live")
			first := readCreation(firstSocket)
			if first.ID <= 0 || first.Data["id"] != sent {
				t.Fatal(first)
			}
			_ = firstSocket.CloseNow()
			awaitChatTest(t, disconnected, "server transport observes the closed client")
			var pending string
			if afterClose == "notice" {
				_, pending = i95ChatActionCard(t, mux, owner, fiveCardSchema(""))
			} else {
				heartbeat <- time.Now()
			}
			if err := awaitChatTest(t, outcome, "failed transport cancels frame pump"); err != context.Canceled {
				t.Fatalf("failed transport should stop the worker before its deadline: %v", err)
			}
			if pending == "" {
				_, pending = i95ChatActionCard(t, mux, owner, fiveCardSchema(""))
			}
			replay := readCreation(dial("/api/ws?sessionId=" + owner + "&since=" + strconv.FormatInt(first.ID, 10)))
			if replay.Data["id"] != pending || replay.Data["sessionId"] != owner || replay.ID <= first.ID {
				t.Fatal(replay)
			}
			assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 1, eventlog.TypeMessageCreated, pending)
		})
	}
}

type i95LiveSubscriptionProbe struct {
	chatEvents
	once         sync.Once
	ready        chan struct{}
	armed        atomic.Bool
	onRegistered func(context.Context)
}

func (p *i95LiveSubscriptionProbe) Subscribe(ctx context.Context) (<-chan eventlog.Event, func()) {
	sub, unsubscribe := p.chatEvents.Subscribe(ctx)
	if p.armed.Load() {
		p.once.Do(func() {
			if p.onRegistered != nil {
				p.onRegistered(ctx)
			}
			close(p.ready)
		})
	}
	return sub, unsubscribe
}

func TestIntegrationI95WebSocketWithoutReplayOnlyDeliversLiveScopedMessages(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Live notifications")
	other := i95ChatSession(t, mux, "main", "Other notifications")
	_, history := i95ChatActionCard(t, mux, owner, fiveCardSchema(""))
	type publication struct {
		event eventlog.Event
		err   error
	}
	admitted := make(chan publication, 1)
	probe := &i95LiveSubscriptionProbe{chatEvents: m.events, ready: make(chan struct{})}
	probe.onRegistered = func(ctx context.Context) {
		event, err := probe.chatEvents.Append(ctx, eventlog.TypeStatus, statusPayload{State: "thinking", SessionID: owner})
		admitted <- publication{event, err}
	}
	probe.armed.Store(true)
	m.events = probe
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/ws?since=old-position", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.CloseNow() })
	type frame struct {
		Type string         `json:"type"`
		Data map[string]any `json:"data"`
		ID   int64          `json:"id"`
	}
	var hello frame
	if err := wsjson.Read(ctx, client, &hello); err != nil || hello.Type != "hello" {
		t.Fatalf("socket greeting %+v (%v)", hello, err)
	}
	if err := wsjson.Write(ctx, client, map[string]any{"type": "subscribe", "data": map[string]any{"sessionId": owner}}); err != nil {
		t.Fatal(err)
	}
	awaitChatTest(t, probe.ready, "real event journal has captured the live subscription boundary")
	first := awaitChatTest(t, admitted, "a durable event published before the queue starts draining")
	if first.err != nil || first.event.ID <= 0 {
		t.Fatalf("fixture could not admit an event while the socket registered: %+v", first)
	}
	var firstFrame frame
	if err := wsjson.Read(ctx, client, &firstFrame); err != nil || firstFrame.Type != eventlog.TypeStatus || firstFrame.ID != first.event.ID {
		t.Fatalf("socket lost the first queued live event: %+v expected=%d (%v)", firstFrame, first.event.ID, err)
	}
	_, unrelated := i95ChatActionCard(t, mux, other, fiveCardSchema(""))
	_, current := i95ChatActionCard(t, mux, owner, fiveCardSchema(""))
	for {
		var value frame
		if err := wsjson.Read(ctx, client, &value); err != nil {
			t.Fatal(err)
		}
		if value.Type == eventlog.TypeMessageCreated {
			if value.Data["id"] != current || value.Data["sessionId"] != owner {
				t.Fatalf("live socket returned history or a different workspace: %+v (history=%s, separate=%s)", value, history, unrelated)
			}
			break
		}
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id') IN (?,?,?)", 3, eventlog.TypeMessageCreated, history, unrelated, current)
}

func TestIntegrationWebSocketSubscriptionAcknowledgementCoversTheNextTaskEvent(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Reconcile live tasks")
	probe := &i95LiveSubscriptionProbe{chatEvents: m.events, ready: make(chan struct{})}
	probe.armed.Store(true)
	m.events = probe
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	client, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/ws?sessionId="+owner, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.CloseNow() })
	type frame struct {
		Type string         `json:"type"`
		Data map[string]any `json:"data"`
		ID   int64          `json:"id"`
	}
	var hello frame
	if err := wsjson.Read(ctx, client, &hello); err != nil || hello.Type != "hello" {
		t.Fatalf("socket greeting %+v (%v)", hello, err)
	}
	if err := wsjson.Write(ctx, client, map[string]any{"type": "subscribe", "data": map[string]any{"sessionId": owner, "ack": true}}); err != nil {
		t.Fatal(err)
	}
	var ack frame
	if err := wsjson.Read(ctx, client, &ack); err != nil || ack.Type != "subscribed" || ack.ID != 0 || ack.Data["sessionId"] != owner {
		t.Fatalf("socket acknowledgement %+v (%v)", ack, err)
	}
	select {
	case <-probe.ready:
	default:
		t.Fatal("socket acknowledged before registering its live queue")
	}
	created, err := m.events.Append(ctx, eventlog.TypeTaskCreated, map[string]string{"id": "own-task", "sessionId": owner})
	if err != nil {
		t.Fatal(err)
	}
	var delivered frame
	if err := wsjson.Read(ctx, client, &delivered); err != nil || delivered.Type != eventlog.TypeTaskCreated || delivered.ID != created.ID || delivered.Data["id"] != "own-task" {
		t.Fatalf("expected the first live task after acknowledgement, got %+v (%v)", delivered, err)
	}
}

func TestIntegrationI95ConversationLiveUnreadHintRecoversFromUnreadableCursor(t *testing.T) {
	m, mux := generationSite(t)
	m.sessions.(*sessions.Module).SetUnreadSource(m)
	owner := i95ChatSession(t, mux, "main", "Live read marker")
	const unread = "session_unread"
	probe := &i95LiveSubscriptionProbe{chatEvents: m.events, ready: make(chan struct{})}
	m.events = probe
	observed := &i95LogObserver{match: "判定会话未读失败", seen: make(chan struct{})}
	m.log = slog.New(slog.NewTextHandler(observed, nil))
	fixed := time.Now()
	m.unread.now = func() time.Time { return fixed }
	if err := m.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	probe.armed.Store(true)
	t.Cleanup(func() {
		if err := m.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	sock, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sock.CloseNow() })
	type frame struct {
		Type string         `json:"type"`
		Data map[string]any `json:"data"`
	}
	read := func(kind string) frame {
		t.Helper()
		for {
			var result frame
			if err := wsjson.Read(ctx, sock, &result); err != nil {
				t.Fatal(err)
			}
			if result.Type == kind {
				return result
			}
			if result.Type == "error" {
				t.Fatal(result)
			}
		}
	}
	read("hello")
	if err := wsjson.Write(ctx, sock, map[string]any{"type": "subscribe", "data": map[string]any{"sessionId": owner}}); err != nil {
		t.Fatal(err)
	}
	awaitChatTest(t, probe.ready, "subscriber is connected to the actual journal")
	i95ChatExec(t, m, "ALTER TABLE session_read_cursors RENAME TO temporarily_unavailable_read_cursors")
	_, first := i95ChatActionCard(t, mux, owner, fiveCardSchema(""))
	if created := read(eventlog.TypeMessageCreated); created.Data["id"] != first {
		t.Fatal(created)
	}
	awaitChatTest(t, observed.seen, "live message is persisted even when its unread marker cannot be computed")
	i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_read_cursors RENAME TO session_read_cursors")
	positionOf := func(messageID string) map[string]any {
		t.Helper()
		var at, order int64
		if err := m.store.QueryRow(t.Context(), "SELECT at, rowid FROM messages WHERE session_id=? AND id=?", owner, messageID).Scan(&at, &order); err != nil {
			t.Fatal(err)
		}
		return map[string]any{"at": float64(at), "order": float64(order)}
	}
	_, second := i95ChatActionCard(t, mux, owner, fiveCardSchema(""))
	secondPosition := positionOf(second)
	if hint := read(unread); hint.Data["sessionId"] != owner || !reflect.DeepEqual(hint.Data["position"], secondPosition) {
		t.Fatal(hint)
	}
	readReceipt := fiveHTTP(t, mux, "POST", "/api/sessions/"+owner+"/read", nil, 200)
	if !reflect.DeepEqual(readReceipt["position"], secondPosition) {
		t.Fatalf("read acknowledgement must identify the consumed durable message: %v", readReceipt)
	}
	if readback := read(eventlog.TypeSessionRead); readback.Data["sessionId"] != owner ||
		!reflect.DeepEqual(readback.Data["position"], secondPosition) {
		t.Fatal(readback)
	}
	_, third := i95ChatActionCard(t, mux, owner, fiveCardSchema(""))
	if hint := read(unread); hint.Data["sessionId"] != owner || !reflect.DeepEqual(hint.Data["position"], positionOf(third)) {
		t.Fatal(hint)
	}
	list := fiveHTTP(t, mux, "GET", "/api/sessions?q=Live+read+marker", nil, 200)
	if row := sol30Object(t, i95ChatItems(t, list["sessions"], 1)[0]); row["id"] != owner || row["hasUnread"] != true {
		t.Fatal(row)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, unread)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='agent'", 3, owner)
}

func TestIntegrationI95ConversationDegradesToReplyWhenWorkflowCannotCommitAndPlansAfterRecovery(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Workflow planning conversation")
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n先审阅来源资料，再整理结论。"}})
	m.provider = model
	const prompt = "请说明这份资料怎样拆成多个任务来审阅？"
	const failure = "unable to persist workflow plan"
	submit := func(key string) {
		t.Helper()
		accepted := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": session, "text": prompt, "clientMutationId": key}, 202)
		if stringArg(accepted, "messageId") == "" {
			t.Fatal(accepted)
		}
		m.wg.Wait()
	}
	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_workflow_plan BEFORE INSERT ON workflows
		BEGIN SELECT RAISE(ABORT, 'unable to persist workflow plan'); END`)
	submit("review-unavailable")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM tasks WHERE session_id=?", 0, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='agent' AND status='done' AND text=?", 1, session, "先审阅来源资料，再整理结论。")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND text LIKE ?", 0, session, "%"+failure+"%")
	if len(model.Requests()) != 1 {
		t.Fatalf("fallback should be one ordinary reply, requests=%d", len(model.Requests()))
	}
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_workflow_plan")
	submit("review-available")
	flows := i95ChatItems(t, i95ChatAction(t, mux, "workflow.list", map[string]any{"sessionId": session}), 1)
	flow := sol30Object(t, flows[0])
	id := stringArg(flow, "id")
	if id == "" || flow["sessionId"] != session || flow["title"] != prompt || flow["status"] != "running" {
		t.Fatal(flow)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM tasks WHERE session_id=? AND workflow_id=?", 3, session, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM tasks WHERE session_id=? AND workflow_id=? AND json_array_length(depends_on_json)=2", 1, session, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='agent' AND status='done' AND text LIKE ?", 1, session, "%拆解为 3 个任务%"+id+"%")
	if len(model.Requests()) != 1 {
		t.Fatalf("confirmed plan should be durable and avoid a fabricated model answer, requests=%d", len(model.Requests()))
	}
}

func TestIntegrationI95ConversationStreamKeepsOnlyCommittedTextAndRefusesFalseSuccess(t *testing.T) {
	const draft, finalChunk = "Review retained so far.", " Review also verified the rest."
	for _, failure := range []struct {
		name, table, condition, stored string
	}{
		{"second text write", "UPDATE OF text ON messages", "NEW.role='agent' AND NEW.text LIKE '%verified the rest%'", draft},
		{"modern delta journal", "INSERT ON events", "NEW.type='reply.delta' AND json_extract(NEW.payload,'$.delta') LIKE '%verified the rest%'", draft + finalChunk},
		{"legacy delta journal", "INSERT ON events", "NEW.type='message.delta' AND json_extract(NEW.payload,'$.delta') LIKE '%verified the rest%'", draft + finalChunk},
		{"terminal state write", "UPDATE OF status ON messages", "NEW.role='agent' AND NEW.status='done'", draft + finalChunk},
	} {
		t.Run(failure.name, func(t *testing.T) {
			m, mux := generationSite(t)
			owner := i95ChatSession(t, mux, "main", "Review with a storage interruption")
			m.provider = llm.NewMockWithScripts(
				llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n" + draft, finalChunk}},
				llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\nCompleted the recovered review."}},
			)
			t.Cleanup(m.wg.Wait)
			i95ChatExec(t, m, "CREATE TRIGGER fixture_interrupts_reply BEFORE "+failure.table+" WHEN "+failure.condition+
				" BEGIN SELECT RAISE(ABORT, 'reply storage interrupted'); END")
			send := func(text string) {
				t.Helper()
				accepted := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": owner, "text": text}, 202)
				if stringArg(accepted, "messageId") == "" {
					t.Fatal(accepted)
				}
				m.wg.Wait()
			}
			send("Please review the supplied evidence")
			thread := "/api/messages?sessionId=" + owner + "&limit=10"
			history := i95ChatItems(t, fiveHTTP(t, mux, "GET", thread, nil, 200)["messages"], 2)
			stored := sol30Object(t, history[1])
			id := stringArg(stored, "id")
			if id == "" || stored["text"] != failure.stored || stored["status"] != StatusError || stored["category"] != CategoryConsultation {
				t.Fatal(stored)
			}
			for _, typ := range []string{eventlog.TypeReplyDone, eventlog.TypeMessageDone} {
				assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?
					AND json_extract(payload,'$.status')=?`, 1, typ, id, StatusError)
			}
			assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=? AND status='error'", 1, owner)
			i95ChatExec(t, m, "DROP TRIGGER fixture_interrupts_reply")
			send("Please retry the update after storage is available")
			history = i95ChatItems(t, fiveHTTP(t, mux, "GET", thread, nil, 200)["messages"], 4)
			if old, latest := sol30Object(t, history[1]), sol30Object(t, history[3]); old["id"] != id || old["status"] != StatusError || latest["status"] != StatusDone || latest["text"] != "Completed the recovered review." {
				t.Fatal(old, latest)
			}
		})
	}
}

func TestIntegrationI95ConversationReadCursorOnlyClearsSessionBadgeOnCommit(t *testing.T) {
	m, mux := generationSite(t)
	m.sessions.(*sessions.Module).SetUnreadSource(m)
	owner := i95ChatSession(t, mux, "main", "Customer review badge")
	other := i95ChatSession(t, mux, "main", "Independent review badge")
	const readJournal = "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?"
	path := "/api/sessions/" + owner + "/read"
	check := func(scope, title string, unread bool) {
		t.Helper()
		row := sol30Object(t, i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/sessions?q="+strings.ReplaceAll(title, " ", "+"), nil, 200)["sessions"], 1)[0])
		if row["id"] != scope || row["hasUnread"] != unread {
			t.Fatal(row)
		}
	}
	fiveHTTP(t, mux, "POST", "/api/sessions/%20/read", nil, 400)
	fiveHTTP(t, mux, "POST", "/api/sessions/missing-session/read", nil, 404)
	fiveHTTP(t, mux, "POST", path, nil, 200)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM session_read_cursors WHERE session_id=?", 0, owner)
	assertDeliveryCount(t, m, readJournal, 0, eventlog.TypeSessionRead, owner)
	_, letter := i95ChatActionCard(t, mux, owner, fiveCardSchema(""))
	i95ChatActionCard(t, mux, other, fiveCardSchema(""))
	check(owner, "Customer review badge", true)
	check(other, "Independent review badge", true)
	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_read_cursor BEFORE INSERT ON session_read_cursors
		BEGIN SELECT RAISE(ABORT, 'could not save read location'); END`)
	if failed := fiveHTTP(t, mux, "POST", path, nil, 500); failed["hasUnread"] != nil {
		t.Fatal(failed)
	}
	check(owner, "Customer review badge", true)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM session_read_cursors WHERE session_id=?", 0, owner)
	assertDeliveryCount(t, m, readJournal, 0, eventlog.TypeSessionRead, owner)
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_read_cursor")
	i95ChatExec(t, m, "ALTER TABLE messages RENAME TO temporarily_unavailable_read_history")
	fiveHTTP(t, mux, "POST", path, nil, 500)
	i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_read_history RENAME TO messages")
	check(owner, "Customer review badge", true)
	assertDeliveryCount(t, m, readJournal, 0, eventlog.TypeSessionRead, owner)
	for range 2 {
		if ack := fiveHTTP(t, mux, "POST", path, nil, 200); ack["sessionId"] != owner || ack["hasUnread"] != false {
			t.Fatal(ack)
		}
	}
	check(owner, "Customer review badge", false)
	check(other, "Independent review badge", true)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM session_read_cursors WHERE session_id=? AND last_read_message_id=?", 1, owner, letter)
	assertDeliveryCount(t, m, readJournal, 1, eventlog.TypeSessionRead, owner)
}

func TestIntegrationI95ConversationRoutingUsesActiveScopeAndFallsBackSafely(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "1")
	t.Setenv("SIMO_AUTO_ROUTE_CONFIDENCE", "0.85")
	m, mux := generationSite(t)
	const childTitle = "Customer review"
	child := i95ChatSession(t, mux, "main", childTitle)
	archived := i95ChatSession(t, mux, "main", "Previous customer review")
	i95ChatObjectAction(t, mux, "session.archive", map[string]any{"id": archived})
	_, reference := i95ChatActionCard(t, mux, child, fiveCardSchema(""))
	var calls atomic.Int32
	var scripted string
	m.provider = loopProvider{func(_ context.Context, request llm.ChatRequest) (<-chan llm.Event, error) {
		if request.MaxTokens == 200 && strings.HasPrefix(request.Messages[0].Content, "你是消息路由器") {
			calls.Add(1)
			return loopStream(loopDelta(scripted)), nil
		}
		return loopStream(loopDelta("@@CATEGORY: consultation\nReviewed provisionally.")), nil
	}}
	send := func(text, replyID, dest string) string {
		t.Helper()
		body := map[string]any{"text": text}
		if replyID != "" {
			body["replyToMessageId"] = replyID
		}
		res := fiveHTTP(t, mux, "POST", "/api/chat", body, 202)
		m.wg.Wait()
		id := stringArg(res, "messageId")
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND session_id=? AND text=?", 1, id, dest, text)
		return id
	}
	for _, route := range []struct{ name, answer string }{
		{"missing-json", `classification temporarily unavailable`},
		{"invalid-json", `{"route": false, "confidence": 0.99}`},
		{"low-confidence", `{"route":"existing:` + child + `","confidence":0.4}`},
		{"archived-scope", `{"route":"existing:` + archived + `","confidence":0.99}`},
		{"unusable-new-title", `{"route":"new:【】","confidence":0.99}`},
	} {
		scripted = route.answer
		id := send("Please explain the update "+route.name, "", "main")
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM message_routes WHERE message_id=?", 0, id)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE parent_id='main'", 2)
	for _, answer := range []string{
		`{"route":"existing: ` + child + ` ","confidence":0.95}`,
		`{"route":"new: [Customer review] ","title":" [Customer review] ","confidence":0.95}`,
	} {
		scripted = answer
		recovered := send("Please summarize the review with the recovered classifier", "", child)
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM message_routes WHERE message_id=? AND from_session_id='main' AND to_session_id=?", 1, recovered, child)
	}
	aliased := send("Please add context to the previous note", reference, child)
	if calls.Load() != 7 {
		t.Fatalf("explicit reply was not resolved by durable ownership: model router calls=%d", calls.Load())
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE parent_id='main'", 2)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=?", 0, archived)
	data := fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+child+"&limit=3", nil, 200)
	var routed map[string]any
	for _, item := range i95ChatItems(t, data["messages"], 3) {
		message := sol30Object(t, item)
		if message["id"] == aliased {
			routed = message
		}
	}
	if routed["routedFrom"] != "main" || routed["routedTo"] != child || sol30Object(t, routed["replyTo"])["id"] != reference {
		t.Fatal(routed)
	}
}

func TestIntegrationI95ConversationKeepsCrossSessionReplyProofThroughReadFaults(t *testing.T) {
	m, mux := generationSite(t)
	parent := i95ChatSession(t, mux, "main", "Review workspace")
	source := i95ChatSession(t, mux, parent, "Source briefing")
	target := i95ChatSession(t, mux, parent, "Destination review")
	_, reference := i95ChatActionCard(t, mux, source, fiveCardSchema(""))
	note := strings.Repeat("资料", 105)
	i95ChatExec(t, m, "UPDATE messages SET text=? WHERE id=?", note, reference)
	i95ChatObjectAction(t, mux, "session.archive", map[string]any{"id": source})
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已核对引用中的资料。"}})
	m.provider = model
	t.Cleanup(m.wg.Wait)
	const mutation = "retry-quoted-reply"
	const input = "Please comment on the briefing"
	payload := map[string]any{"sessionId": target, "text": input, "replyToMessageId": reference, "clientMutationId": mutation}
	i95ChatExec(t, m, "ALTER TABLE messages RENAME TO unavailable_reply_sources")
	fiveHTTP(t, mux, "POST", "/api/chat", payload, 500)
	i95ChatExec(t, m, "ALTER TABLE unavailable_reply_sources RENAME TO messages")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM client_mutations WHERE id=?", 0, mutation)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, target)
	if rejected := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": target, "text": input, "replyToMessageId": "missing-quote"}, 400); !strings.Contains(stringArg(rejected, "error"), "被回复") {
		t.Fatal(rejected)
	}
	first := fiveHTTP(t, mux, "POST", "/api/chat", payload, 202)
	m.wg.Wait()
	second := fiveHTTP(t, mux, "POST", "/api/actions/chat.reply", map[string]any{"sessionId": target, "text": "One more note on the same briefing", "replyToMessageId": reference}, 200)
	m.wg.Wait()
	firstID, secondID := stringArg(first, "messageId"), stringArg(sol30Object(t, second["data"]), "messageId")
	if firstID == "" || secondID == "" || firstID == secondID {
		t.Fatal(first, second)
	}
	history := "/api/messages?sessionId=" + target + "&limit=10"
	check := func(hasQuote bool) {
		t.Helper()
		var found int
		for _, row := range i95ChatItems(t, fiveHTTP(t, mux, "GET", history, nil, 200)["messages"], 4) {
			message := sol30Object(t, row)
			if message["id"] != firstID && message["id"] != secondID {
				continue
			}
			found++
			if message["replyToId"] != reference || message["sessionId"] != target {
				t.Fatal(message)
			}
			if !hasQuote {
				if message["replyTo"] != nil {
					t.Fatal(message)
				}
				continue
			}
			reply := sol30Object(t, message["replyTo"])
			quote := stringArg(reply, "text")
			if reply["id"] != reference || reply["sessionId"] != source || reply["sessionTitle"] != "Source briefing" || quote != strings.Repeat("资料", 100)+"..." {
				t.Fatal(reply)
			}
		}
		if found != 2 {
			t.Fatalf("read %d matching replies", found)
		}
	}
	check(true)
	i95ChatExec(t, m, "ALTER TABLE messages RENAME TO original_quoted_messages")
	// Temporarily expose a history snapshot without the previously quoted row.
	i95ChatExec(t, m, "CREATE VIEW messages AS SELECT * FROM original_quoted_messages WHERE session_id <> '"+source+"'")
	check(false)
	i95ChatExec(t, m, "DROP VIEW messages")
	i95ChatExec(t, m, "ALTER TABLE original_quoted_messages RENAME TO messages")
	check(true)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND session_id=? AND text=?", 1, reference, source, note)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id IN (?,?) AND reply_to_id=? AND session_id=?", 2, firstID, secondID, reference, target)
	if len(model.Requests()) != 2 {
		t.Fatal("unreadable references must never initiate a model request")
	}
}

func TestIntegrationI95ConversationReadersRejectCorruptHistoricalRowsAndRecover(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "History consistency")
	_, id := i95ChatActionCard(t, mux, owner, fiveCardSchema(""))
	var seq int64
	if err := m.store.QueryRow(t.Context(), "SELECT sequence FROM messages WHERE id=?", id).Scan(&seq); err != nil {
		t.Fatal(err)
	}
	paths := []string{
		"/api/messages?sessionId=" + owner,
		"/api/messages?sessionId=" + owner + "&limit=10",
		"/api/sessions/" + owner + "/messages?scope=all",
		"/api/messages/search?sessionId=" + owner + "&q=Review",
	}
	i95ChatExec(t, m, "ALTER TABLE messages RENAME TO temporarily_unavailable_message_history")
	for _, path := range paths {
		out := fiveHTTP(t, mux, "GET", path, nil, 500)
		if out["messages"] != nil {
			t.Fatalf("unavailable history returned data through %s: %v", path, out)
		}
	}
	i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_message_history RENAME TO messages")
	i95ChatExec(t, m, "ALTER TABLE sessions RENAME TO temporarily_unavailable_session_hierarchy")
	fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+owner+"&includeChildren=yes", nil, 500)
	i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_session_hierarchy RENAME TO sessions")
	i95ChatExec(t, m, "UPDATE messages SET sequence='legacy-sequence-not-readable' WHERE id=?", id)
	for _, path := range paths {
		out := fiveHTTP(t, mux, "GET", path, nil, 500)
		if out["messages"] != nil {
			t.Fatalf("bad history returned successful rows through %s: %v", path, out)
		}
	}
	i95ChatExec(t, m, "UPDATE messages SET sequence=? WHERE id=?", seq, id)
	for _, path := range paths {
		out := fiveHTTP(t, mux, "GET", path, nil, 200)
		row := sol30Object(t, i95ChatItems(t, out["messages"], 1)[0])
		if row["id"] != id || row["sessionId"] != owner {
			t.Fatal(row)
		}
	}
	noCursor := fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+owner+"&before=deleted-history-id", nil, 200)
	i95ChatItems(t, noCursor["messages"], 0)
	if noCursor["hasMore"] != false || noCursor["nextBefore"] != "" {
		t.Fatal(noCursor)
	}
	for _, path := range []string{"/api/actions/chat.list", "/api/actions/session.owner.get"} {
		if got := fiveHTTP(t, mux, "POST", path, map[string]any{"sessionId": owner}, 200); got["ok"] != true {
			t.Fatal(got)
		}
	}
	if restored := fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+owner+"&includeChildren=yes", nil, 200); sol30Object(t, i95ChatItems(t, restored["messages"], 1)[0])["id"] != id {
		t.Fatal(restored)
	}
}

func TestIntegrationI95ConversationRejectsPartialResultsFromHistoricalReadInterruption(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Imported chronological notes")
	for index, id := range []string{"historical-first", "historical-middle", "historical-last"} {
		i95ChatExec(t, m, `INSERT INTO messages(id,session_id,role,text,at,status) VALUES(?,?,'agent',?,?,'done')`, id, session, id, 1100+index)
	}
	const history = "/api/messages?sessionId="
	all := history + session
	paged := all + "&limit=5"
	messages := "/api/sessions/" + session + "/messages/all"
	assertComplete := func() {
		t.Helper()
		for _, path := range []string{all, paged, messages} {
			result := fiveHTTP(t, mux, "GET", path, nil, 200)
			for i, id := range []string{"historical-first", "historical-middle", "historical-last"} {
				row := sol30Object(t, i95ChatItems(t, result["messages"], 3)[i])
				if row["id"] != id || row["text"] != id || row["sessionId"] != session {
					t.Fatal(row)
				}
			}
		}
	}
	assertComplete()
	i95ChatExec(t, m, "ALTER TABLE messages RENAME TO original_streaming_messages")
	i95ChatExec(t, m, `CREATE VIEW messages AS SELECT id, session_id, role,
		CASE WHEN id='historical-middle' THEN json_extract('unreadable historical body','$.text') ELSE text END AS text,
		at,status,task_id,workflow_id,tool,approval_id,category,reply_to_id,batch_id,sequence,internal,reasoning_content,finished_at
		FROM original_streaming_messages`)
	for _, path := range []string{all, paged, messages} {
		if failed := fiveHTTP(t, mux, "GET", path, nil, 500); failed["messages"] != nil || failed["hasMore"] != nil {
			t.Fatal(failed)
		}
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/chat.list", map[string]any{"sessionId": session}, 500), "ACTION_INTERNAL")
	i95ChatExec(t, m, "DROP VIEW messages")
	i95ChatExec(t, m, "ALTER TABLE original_streaming_messages RENAME TO messages")
	assertComplete()
	i95ChatExec(t, m, "UPDATE messages SET at='invalid historical time' WHERE id='historical-middle'")
	if invalidCursor := fiveHTTP(t, mux, "GET", paged+"&before=historical-middle", nil, 500); invalidCursor["nextBefore"] != nil {
		t.Fatal(invalidCursor)
	}
	i95ChatExec(t, m, "UPDATE messages SET at=1101 WHERE id='historical-middle'")
	result := fiveHTTP(t, mux, "GET", paged+"&before=historical-middle", nil, 200)
	if older := sol30Object(t, i95ChatItems(t, result["messages"], 1)[0]); older["id"] != "historical-first" || result["hasMore"] != false {
		t.Fatal(result)
	}
}

func TestIntegrationI95ConversationRetrievesPagesWhenFullHistoryExceedsItsLimit(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Long archived history")
	i95ChatExec(t, m, `WITH RECURSIVE message_number(n) AS (
		SELECT 1 UNION ALL SELECT n+1 FROM message_number WHERE n < ?
	)
	INSERT INTO messages(id, session_id, role, text, at, status, sequence)
	SELECT 'long-history-' || n, ?, 'agent', 'Historical public reply ' || n, n, 'done', n FROM message_number`,
		maxAllSessionMessages+1, owner)
	i95ChatObjectAction(t, mux, "session.archive", map[string]any{"id": owner})
	all := "/api/sessions/" + owner + "/messages/all"
	sol30ErrorCode(t, fiveHTTP(t, mux, "GET", all+"?scope=all", nil, 413), "messages_too_many")
	sol30ErrorCode(t, fiveHTTP(t, mux, "GET", all+"?scope=current", nil, 400), "invalid_scope")
	sol30ErrorCode(t, fiveHTTP(t, mux, "GET", "/api/sessions/removed-history/messages/all", nil, 404), "session_not_found")
	recent := fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+owner+"&limit=3", nil, 200)
	items := i95ChatItems(t, recent["messages"], 3)
	if recent["hasMore"] != true || recent["nextBefore"] != "long-history-49999" || sol30Object(t, items[2])["id"] != "long-history-50001" {
		t.Fatal(recent)
	}
	old := fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+owner+"&limit=3&before="+stringArg(recent, "nextBefore"), nil, 200)
	if tail := sol30Object(t, i95ChatItems(t, old["messages"], 3)[2]); old["hasMore"] != true || tail["id"] != "long-history-49998" {
		t.Fatal(old)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=?", maxAllSessionMessages+1, owner)
}
