package chat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationP1PublicConversationRetractsAStalledReplyAndResumesHistory(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Working notes")
	other := i95ChatSession(t, mux, "main", "Other notes")
	const stalledPrompt, stalledText = "Please reflect on the first note", "Unfinished answer"
	const recoveryPrompt, recoveryText = "Please review the next note", "The next answer is complete."
	const archivedPrompt = "Please review yesterday's archived note"
	stalled := make(chan llm.Event)
	releaseStalled := make(chan struct{})
	requests := make(chan llm.ChatRequest, 1)
	m.provider = loopProvider{func(ctx context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
		if req.MaxTokens == 450 && strings.Contains(req.Messages[0].Content, "判断用户消息是否已引出") {
			return loopStream(loopDelta(`{}`)), nil
		}
		text := req.Messages[len(req.Messages)-1].Content
		switch text {
		case stalledPrompt:
			go func() {
				defer close(stalled)
				select {
				case stalled <- loopDelta("@@CATEGORY: consultation\n" + stalledText):
					// Keep the native reader waiting even if the provider hasn't acknowledged cancellation.
					<-releaseStalled
				case <-releaseStalled:
				case <-ctx.Done():
				}
			}()
			return stalled, nil
		case recoveryPrompt:
			select {
			case requests <- req:
			default:
				return nil, context.Canceled
			}
			return loopStream(loopDelta("@@CATEGORY: consultation\n" + recoveryText)), nil
		default:
			return loopStream(loopDelta("@@CATEGORY: consultation\nYesterday's note was received.")), nil
		}
	}}
	t.Cleanup(func() {
		close(releaseStalled)
		m.wg.Wait()
	})
	start := func(prompt string) {
		t.Helper()
		fiveHTTP(t, mux, http.MethodPost, "/api/chat", map[string]any{"sessionId": owner, "text": prompt}, http.StatusAccepted)
	}
	start(archivedPrompt)
	m.wg.Wait()
	// Older databases can contain completed assistant placeholders with no body.
	i95ChatExec(t, m, `UPDATE messages SET text='' WHERE session_id=? AND role='agent' AND status='done'`, owner)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM messages WHERE session_id=? AND role='agent' AND status='done' AND text=''`, 1, owner)

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	baseURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/ws?sessionId=" + owner
	dial := func(cursor string) *websocket.Conn {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		stream, _, err := websocket.Dial(ctx, baseURL+cursor, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = stream.CloseNow() })
		return stream
	}
	type frame struct {
		ID   int64          `json:"id"`
		Type string         `json:"type"`
		Data map[string]any `json:"data"`
	}
	read := func(stream *websocket.Conn, want string) frame {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		for {
			var event frame
			if err := wsjson.Read(ctx, stream, &event); err != nil {
				t.Fatalf("awaiting %s: %v", want, err)
			}
			if event.Type == want {
				return event
			}
			if event.Type == "error" || event.Type == eventlog.TypeTraceReasoning {
				t.Fatalf("unexpected frame while awaiting %s: %+v", want, event)
			}
		}
	}
	live := dial("")
	read(live, "hello")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := wsjson.Write(ctx, live, map[string]any{"type": "subscribe", "data": map[string]any{"sessionId": owner, "ack": true}}); err != nil {
		t.Fatal(err)
	}
	read(live, "subscribed")
	start(stalledPrompt)
	created := read(live, eventlog.TypeReplyCreated)
	replyID := stringArg(created.Data, "id")
	if replyID == "" || created.Data["sessionId"] != owner {
		t.Fatal(created)
	}
	partial := read(live, eventlog.TypeReplyDelta)
	if partial.Data["id"] != replyID || partial.Data["delta"] != stalledText {
		t.Fatal(partial)
	}
	// The next receive confirms the prior delta was fully emitted; no model EOF wakes the reader.
	readPhase, cancelReadPhase := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelReadPhase()
	select {
	case stalled <- llm.Event{Kind: llm.KindReasoning}:
	case <-readPhase.Done():
		t.Fatal("the provider read did not resume after emitting the partial answer")
	}
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM messages WHERE id=? AND status='streaming' AND text=?`, 1, replyID, stalledText)
	fiveHTTP(t, mux, http.MethodPost, "/api/actions/chat.retract", map[string]any{"sessionId": other, "id": replyID}, http.StatusNotFound)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM messages WHERE id=? AND status='streaming'`, 1, replyID)
	result := i95ChatObjectAction(t, mux, "chat.retract", map[string]any{"sessionId": owner, "id": replyID})
	if result["id"] != replyID || result["status"] != StatusRetracted {
		t.Fatal(result)
	}
	stop := read(live, eventlog.TypeReplyRetracted)
	if stop.ID <= partial.ID || stop.Data["id"] != replyID || stop.Data["sessionId"] != owner {
		t.Fatal(stop)
	}
	if err := live.CloseNow(); err != nil {
		t.Fatal(err)
	}
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?`, 0, eventlog.TypeReplyDone, replyID)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?`, 1, eventlog.TypeReplyRetracted, replyID)
	start(recoveryPrompt)
	m.wg.Wait()
	select {
	case refreshed := <-requests:
		var authored []string
		for _, message := range refreshed.Messages {
			if message.Role == "assistant" {
				t.Fatalf("provider received a revoked answer or an empty legacy placeholder: %+v", message)
			}
			if message.Role == "user" {
				authored = append(authored, message.Content)
			}
		}
		if !reflect.DeepEqual(authored, []string{archivedPrompt, stalledPrompt, recoveryPrompt}) {
			t.Fatalf("next provider call lost or repeated authored conversation history: %q", authored)
		}
	default:
		t.Fatal("no ordinary provider request followed the canceled reply")
	}
	replay := dial("&since=" + strconv.FormatInt(stop.ID, 10))
	read(replay, "hello")
	completed := read(replay, eventlog.TypeReplyDone)
	newID := stringArg(completed.Data, "id")
	if completed.ID <= stop.ID || newID == "" || newID == replyID || completed.Data["sessionId"] != owner {
		t.Fatal(completed)
	}
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM messages WHERE id=? AND session_id=? AND status='done' AND text=?`, 1, newID, owner, recoveryText)
}

func TestIntegrationP1PublicConversationMissingAggregateNeverFallsBackToOtherMessages(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Current session")
	child := i95ChatSession(t, mux, owner, "Current child")
	m.provider = loopProvider{func(_ context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
		if req.MaxTokens == 450 && strings.Contains(req.Messages[0].Content, "判断用户消息是否已引出") {
			return loopStream(loopDelta(`{}`)), nil
		}
		return loopStream(loopDelta("@@CATEGORY: consultation\nThe note was received.")), nil
	}}
	t.Cleanup(m.wg.Wait)
	for _, sessionID := range []string{"main", owner, child} {
		fiveHTTP(t, mux, http.MethodPost, "/api/chat", map[string]any{"sessionId": sessionID, "text": "Please review this note from " + sessionID}, http.StatusAccepted)
		m.wg.Wait()
	}
	const aggregate = "/api/messages?includeChildren=1&sessionId="
	const missing = "sess-missing-bookmark"
	for _, suffix := range []string{"", "&limit=2"} {
		empty := fiveHTTP(t, mux, http.MethodGet, aggregate+missing+suffix, nil, http.StatusOK)
		i95ChatItems(t, empty["messages"], 0)
		if suffix != "" && (empty["hasMore"] != false || empty["nextBefore"] != "") {
			t.Fatalf("the stale session inherited another session's pagination: %+v", empty)
		}
	}
	page := fiveHTTP(t, mux, http.MethodGet, aggregate+owner+"&limit=2", nil, http.StatusOK)
	if page["hasMore"] != true || stringArg(page, "nextBefore") == "" {
		t.Fatalf("real owner with child messages lost its pagination: %+v", page)
	}
	for _, raw := range i95ChatItems(t, page["messages"], 2) {
		row := sol30Object(t, raw)
		if row["sessionId"] != child {
			t.Fatalf("latest page exposed a different conversation: %+v", row)
		}
	}
	prior := fiveHTTP(t, mux, http.MethodGet, aggregate+owner+"&limit=2&before="+stringArg(page, "nextBefore"), nil, http.StatusOK)
	if prior["hasMore"] != false {
		t.Fatalf("older page leaked data from outside the selected conversation: %+v", prior)
	}
	for _, raw := range i95ChatItems(t, prior["messages"], 2) {
		row := sol30Object(t, raw)
		if row["sessionId"] != owner {
			t.Fatalf("older page escaped the requested owner: %+v", row)
		}
	}
}
