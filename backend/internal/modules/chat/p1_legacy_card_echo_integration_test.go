package chat

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationP1LegacyCardEchoStaysInAuditButNotHistoryOrReplay(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "升级前的签收卡")
	other := i95ChatSession(t, mux, "main", "不同会话中的引用")
	const control = `[卡片操作] cardId=old-card actionId=confirm action=chat.send payload={"operator":"private-codename"}，请按卡片交互处理并回复用户。`
	const echo = "（M2 Mock 模型）收到你的消息：" + control + "。真实模型在 -model real / SIMO_LLM=deepseek 时启用。"
	const authentic = "真实回复：已确认，且核对完成。"
	seed := func(id, session, role, body string, at int, internal bool) {
		t.Helper()
		i95ChatExec(t, m, "INSERT INTO messages(id,session_id,role,text,at,status,internal) VALUES(?,?,?,?,?,'done',?)",
			id, session, role, body, at, internal)
	}
	seed("old-fallback", owner, RoleAgent, "旧版真实回执", 1, false)
	i95ChatExec(t, m, `INSERT INTO message_cards(id,session_id,message_id,schema_json,fallback_text,status,created_at,updated_at)
		VALUES('old-card',?,'old-fallback','{}','旧版真实回执','submitted',1,3)`, owner)
	seed("old-control", owner, RoleUser, control, 2, true)
	i95ChatExec(t, m, `INSERT INTO card_action_receipts(card_id,action_id,payload_hash,idempotency_key,status,result_json,created_at,updated_at)
		VALUES('old-card','confirm','hash','legacy-key','done','{"messageId":"old-control","route":"agent"}',2,3)`)
	i95ChatExec(t, m, `INSERT INTO card_action_receipts(card_id,action_id,payload_hash,idempotency_key,status,result_json,created_at,updated_at)
		VALUES('old-card','confirm','malformed','bad-key','done','invalid JSON',2,3)`)
	seed("old-echo", owner, RoleAgent, echo, 3, false)
	seed("genuine-assistant", owner, RoleAgent, authentic, 4, false)
	seed("manual-citation", owner, RoleUser, echo, 5, false)
	seed("foreign-assistant", other, RoleAgent, echo, 6, false)
	seed("manual-response", owner, RoleAgent, echo, 7, false)
	emit := func(kind string, data any) {
		t.Helper()
		if _, err := m.events.Append(t.Context(), kind, data); err != nil {
			t.Fatal(err)
		}
	}
	emit(eventlog.TypeMessageCreated, map[string]any{"id": "old-fallback", "sessionId": owner, "text": "旧版真实回执", "role": RoleAgent})
	emit(eventlog.TypeMessageCreated, map[string]any{"id": "old-control", "sessionId": owner, "text": control, "role": RoleUser})
	emit(eventlog.TypeReplyCreated, map[string]any{"id": "old-echo", "sessionId": owner, "role": RoleAgent})
	emit(eventlog.TypeMessageDelta, map[string]any{"messageId": "old-echo", "delta": control})
	emit(eventlog.TypeReplyDelta, map[string]any{"id": "old-echo", "delta": control})
	emit(eventlog.TypeReplyDone, map[string]any{"id": "old-echo", "sessionId": owner, "status": "done"})
	emit(eventlog.TypeMessageCreated, map[string]any{"id": "genuine-assistant", "sessionId": owner, "text": authentic, "role": RoleAgent})

	migration := m.Migrations()[30]
	if err := m.store.Write(t.Context(), func(tx *sql.Tx) error { return migration.Up(t.Context(), tx) }); err != nil {
		t.Fatal(err)
	}
	messages := func(id string) map[string]string {
		t.Helper()
		result := fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+id, nil, http.StatusOK)
		found := map[string]string{}
		for _, item := range result["messages"].([]any) {
			row := sol30Object(t, item)
			found[stringArg(row, "id")] = stringArg(row, "text")
		}
		return found
	}
	visible := messages(owner)
	if _, leaked := visible["old-echo"]; leaked || visible["genuine-assistant"] != authentic ||
		visible["manual-citation"] != echo || visible["manual-response"] != echo || visible["old-fallback"] == "" ||
		messages(other)["foreign-assistant"] != echo {
		t.Fatalf("public history lost normal replies or revealed the old card echo: %+v", visible)
	}
	var auditBody string
	var internal int
	if err := m.store.QueryRow(t.Context(), "SELECT text,internal FROM messages WHERE id='old-echo'").Scan(&auditBody, &internal); err != nil ||
		auditBody != echo || internal != 1 {
		t.Fatalf("migration discarded the source audit or failed to mark visibility: %q %d / %v", auditBody, internal, err)
	}

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/ws?sessionId=" + owner + "&since=0"
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	for {
		var frame struct {
			Type string
			Data map[string]any
		}
		if err := wsjson.Read(ctx, conn, &frame); err != nil {
			t.Fatal(err)
		}
		if frame.Data["id"] == "old-echo" || frame.Data["messageId"] == "old-echo" || frame.Data["id"] == "old-control" {
			t.Fatalf("legacy control content leaked through replay: %s %v", frame.Type, frame.Data)
		}
		if frame.Data["id"] == "genuine-assistant" {
			break
		}
	}
	cancel()

	const publicReply = "新的签收已确认，正在继续原工作。"
	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{publicReply}})
	schema := fiveCardSchema("chat.send")
	sol30Object(t, schema["actions"].([]any)[0])["route"] = "agent"
	card, _ := i95ChatActionCard(t, mux, owner, schema)
	live := fiveHTTP(t, mux, "POST", "/api/cards/"+card+"/actions/inspect", map[string]any{
		"payload": map[string]string{"operator": "live-private-payload"},
	}, http.StatusAccepted)
	replyID := stringArg(live, "messageId")
	if replyID == "" {
		t.Fatal("the live card did not start a real assistant reply")
	}
	liveCtx, cancelLive := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelLive()
	var stream strings.Builder
	for {
		var frame struct {
			Type string
			Data map[string]any
		}
		if err := wsjson.Read(liveCtx, conn, &frame); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(stringArg(frame.Data, "text")+stringArg(frame.Data, "delta"), "live-private-payload") {
			t.Fatalf("new live card exposed its internal input: %s %v", frame.Type, frame.Data)
		}
		if frame.Data["id"] != replyID {
			continue
		}
		if frame.Type == eventlog.TypeReplyDelta {
			stream.WriteString(stringArg(frame.Data, "delta"))
		}
		if frame.Type == eventlog.TypeReplyDone {
			break
		}
	}
	if stream.String() != publicReply || messages(owner)[replyID] != publicReply {
		t.Fatalf("normal new card reply was not available through both live and history: %q", stream.String())
	}
}
