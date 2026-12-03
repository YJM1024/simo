package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"simo/internal/platform/config"
	"simo/internal/platform/llm"
)

// Start the real application twice against the same isolated SQLite file in restart tests.
type p1SessionServer struct {
	app    *app
	server *httptest.Server
}

func startP1SessionServer(t *testing.T, provider llm.Provider) *p1SessionServer {
	t.Helper()
	cfg := config.Default()
	cfg.ModelMode = config.ModelMock
	cfg.AccessLog = false
	instance, err := buildAppWithProvider(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), provider)
	if err != nil {
		t.Fatal(err)
	}
	if err := instance.registry.Start(context.Background()); err != nil {
		_ = instance.Close()
		t.Fatal(err)
	}
	s := &p1SessionServer{app: instance, server: httptest.NewServer(instance.handler)}
	t.Cleanup(func() { s.close(t) })
	return s
}

func (s *p1SessionServer) close(t *testing.T) {
	t.Helper()
	if s.server == nil {
		return
	}
	s.server.Close()
	s.server = nil
	if err := s.app.Close(); err != nil {
		t.Fatal(err)
	}
}

type p1SessionRow struct {
	ID, ParentID, Title    string
	Archived, MessageCount int
	Pinned, HasUnread      bool
	Children               []p1SessionRow
}

type p1Message struct {
	ID, SessionID, Role, Text, Status, ReplyToID string
	SessionPath                                  []struct{ ID, Title string }
	ReplyTo                                      *struct{ ID, Role, Text, SessionID, SessionTitle string }
}

type p1Response struct {
	Session                              p1SessionRow
	Sessions, Tree                       []p1SessionRow
	Messages                             []p1Message
	ID, MessageID, NextBefore, PlanID    string
	OldestPendingPlanAt                  *int64
	Plan                                 struct{ CreatedAt int64 }
	Draft, HasMore, Idempotent, Archived bool
	Total                                int
}

func (s *p1SessionServer) request(t *testing.T, method, path string, body any, status int, etag string) (p1Response, http.Header) {
	t.Helper()
	var input io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		input = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, s.server.URL+path, input)
	if err != nil {
		t.Fatal(err)
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	res, err := s.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != status {
		t.Fatalf("%s %s = %d; want %d: %s", method, path, res.StatusCode, status, b)
	}
	var result p1Response
	if len(b) > 0 {
		if err = json.Unmarshal(b, &result); err != nil {
			t.Fatalf("%s: %v: %s", path, err, b)
		}
	}
	return result, res.Header
}

func (s *p1SessionServer) draft(t *testing.T, parent, title string) string {
	t.Helper()
	res, _ := s.request(t, "POST", "/api/sessions", map[string]string{"title": title, "parentId": parent}, 201, "")
	if !res.Draft || res.Session.ID == "" {
		t.Fatalf("expected a draft, got %+v", res)
	}
	return res.Session.ID
}

func (s *p1SessionServer) send(t *testing.T, id, text, key string) p1Response {
	t.Helper()
	res, _ := s.request(t, "POST", "/api/chat", map[string]string{"sessionId": id, "text": text, "clientMutationId": key}, 202, "")
	if res.MessageID == "" || res.ID != res.MessageID {
		t.Fatalf("missing message id: %+v", res)
	}
	return res
}

type p1WireFrame struct {
	Type string
	ID   int64
	Data struct{ ID, State, SessionID, Code, Text, Delta, Status string }
}

func (s *p1SessionServer) connect(t *testing.T, since string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(s.server.URL, "http")+"/api/ws?since="+since, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	var frame p1WireFrame
	if err := wsjson.Read(ctx, conn, &frame); err != nil || frame.Type != "hello" {
		t.Fatalf("expected hello: %+v (%v)", frame, err)
	}
	return conn
}

func p1Until(t *testing.T, conn *websocket.Conn, match func(p1WireFrame) bool) []p1WireFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	frames := []p1WireFrame{}
	for {
		var frame p1WireFrame
		if err := wsjson.Read(ctx, conn, &frame); err != nil {
			t.Fatalf("reading WS after %d frames: %v; last frames=%+v", len(frames), err, frames)
		}
		if frame.ID > 0 {
			frames = append(frames, frame)
		}
		if match(frame) {
			return frames
		}
	}
}

func (s *p1SessionServer) awaitMaterializedSession(t *testing.T, conn *websocket.Conn, sessionID string) {
	t.Helper()
	started := time.Now()
	progress := started
	absolute := started.Add(30 * time.Second)
	var last p1WireFrame
	var received int
	for {
		deadline := progress.Add(8 * time.Second)
		if absolute.Before(deadline) {
			deadline = absolute
		}
		ctx, cancel := context.WithDeadline(t.Context(), deadline)
		var frame p1WireFrame
		err := wsjson.Read(ctx, conn, &frame)
		cancel()
		if err != nil {
			diagnose, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			var persistedID, persistedStatus string
			lookupErr := s.app.db.QueryRow(diagnose, `SELECT id,status FROM messages WHERE session_id=? AND role='agent'
				ORDER BY at DESC,id DESC LIMIT 1`, sessionID).Scan(&persistedID, &persistedStatus)
			t.Fatalf("session %s did not stream its terminal state after %s and %d frames: %v; last=%+v; persisted reply=%q status=%q (%v)",
				sessionID, time.Since(started), received, err, last, persistedID, persistedStatus, lookupErr)
		}
		if frame.Data.SessionID != sessionID || frame.ID <= last.ID {
			continue
		}
		received++
		last, progress = frame, time.Now()
		if frame.Type == "status" && frame.Data.State == "idle" {
			t.Logf("materialized session %s reached idle after %s and %d scoped frames", sessionID, time.Since(started), received)
			return
		}
	}
}

func TestIntegrationP1SessionMaterializePersistReadAndArchive(t *testing.T) {
	t.Setenv("SIMO_HOME", t.TempDir())
	s := startP1SessionServer(t, llm.NewMock())
	const name = "北辰计划"
	child := s.draft(t, "main", name)
	if same := s.draft(t, "main", name); same != child {
		t.Fatalf("second draft = %s; want %s", same, child)
	}
	listPath := "/api/sessions?q=" + url.QueryEscape(name)
	empty, headers := s.request(t, "GET", listPath, nil, 200, "")
	if len(empty.Sessions) != 0 || headers.Get("ETag") == "" {
		t.Fatalf("draft persisted or no ETag: %+v, %v", empty, headers)
	}
	s.request(t, "GET", listPath, nil, 304, headers.Get("ETag"))
	stream := s.connect(t, "0")
	reply := s.send(t, child, "你好，蓝鲸在这里", "tab-1")
	s.awaitMaterializedSession(t, stream, child)
	list, unreadHeaders := s.request(t, "GET", listPath, nil, 200, headers.Get("ETag"))
	if len(list.Sessions) != 1 || list.Sessions[0].ID != child || list.Sessions[0].ParentID != "main" || list.Sessions[0].MessageCount != 2 || !list.Sessions[0].HasUnread {
		t.Fatalf("materialized unread child = %+v", list.Sessions)
	}
	bodySearch, _ := s.request(t, "GET", "/api/sessions?q="+url.QueryEscape("蓝鲸"), nil, 200, "")
	if len(bodySearch.Sessions) != 0 {
		t.Fatalf("session title search leaked body matches: %+v", bodySearch.Sessions)
	}
	s.request(t, "POST", "/api/sessions/"+child+"/read", nil, 200, "")
	read, readHeaders := s.request(t, "GET", listPath, nil, 200, unreadHeaders.Get("ETag"))
	if len(read.Sessions) != 1 || read.Sessions[0].HasUnread {
		t.Fatalf("read projection = %+v", read.Sessions)
	}
	s.request(t, "POST", "/api/sessions/"+child+"/read", nil, 200, "")
	s.request(t, "GET", listPath, nil, 304, readHeaders.Get("ETag"))
	s.request(t, "POST", "/api/sessions/"+child+"/pin", nil, 200, "")
	_ = stream.CloseNow()
	s.close(t)

	s = startP1SessionServer(t, llm.NewMock())
	retry := s.send(t, child, "你好，蓝鲸在这里", "tab-1")
	if !retry.Idempotent || retry.MessageID != reply.MessageID {
		t.Fatalf("after restart mutation reply = %+v, first reply %+v", retry, reply)
	}
	tree, _ := s.request(t, "GET", "/api/sessions/tree", nil, 200, "")
	if len(tree.Tree) != 1 || tree.Tree[0].ID != "main" || tree.Tree[0].MessageCount != 0 || len(tree.Tree[0].Children) != 1 {
		t.Fatalf("unexpected tree: %+v", tree.Tree)
	}
	kid := tree.Tree[0].Children[0]
	if kid.ID != child || !kid.Pinned || kid.HasUnread || kid.MessageCount != 2 {
		t.Fatalf("restart lost child projection: %+v", kid)
	}
	s.request(t, "POST", "/api/sessions/main/archive", nil, 409, "")
	s.request(t, "POST", "/api/sessions/"+child+"/archive", nil, 200, "")
	s.request(t, "POST", "/api/chat", map[string]string{"sessionId": child, "text": "不能写入", "clientMutationId": "retry-archive"}, 409, "")
	history, _ := s.request(t, "GET", "/api/sessions/"+child+"/messages?scope=all", nil, 200, "")
	if !history.Archived || history.Total != 2 || history.Messages[0].Role != "user" || history.Messages[1].Role != "agent" {
		t.Fatalf("archived history: %+v", history)
	}
	for _, msg := range history.Messages {
		if msg.SessionID != child {
			t.Fatalf("wrong owner: %+v", msg)
		}
	}
	s.request(t, "POST", "/api/sessions/"+child+"/unarchive", nil, 200, "")
	if res := s.send(t, child, "可以继续", "retry-archive"); res.Idempotent {
		t.Fatal("rejected write consumed retry key")
	}
}

func TestIntegrationP1SessionPaginationAndSameMillisecondRead(t *testing.T) {
	t.Setenv("SIMO_HOME", t.TempDir())
	s := startP1SessionServer(t, llm.NewMock())
	// Insert known timestamps to exercise the real browser endpoints at millisecond ties.
	const stamp = int64(1700000000000)
	put := func(id, role string, internal int, at int64) {
		t.Helper()
		if err := s.app.db.Write(context.Background(), func(tx *sql.Tx) error {
			_, err := tx.Exec("INSERT INTO messages(id,session_id,role,text,at,status,internal) VALUES(?,'main',?,?,?,'done',?)", id, role, id, at, internal)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	hasUnread := func(want bool) {
		t.Helper()
		r, _ := s.request(t, "GET", "/api/sessions", nil, 200, "")
		if len(r.Sessions) != 1 || r.Sessions[0].HasUnread != want {
			t.Fatalf("want unread=%t, got %+v", want, r.Sessions)
		}
	}
	put("first", "agent", 0, stamp)
	hasUnread(true)
	s.request(t, "POST", "/api/sessions/main/read", nil, 200, "")
	hasUnread(false)
	put("hidden", "agent", 1, stamp+100)
	s.request(t, "POST", "/api/sessions/main/read", nil, 200, "")
	put("second", "agent", 0, stamp)
	hasUnread(true)
	// Old versions could persist a cursor pointing at an internal, later-dated message.
	if err := s.app.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE session_read_cursors SET last_read_at=?, last_read_message_id='hidden' WHERE session_id='main'", stamp+100)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	hasUnread(true)
	s.request(t, "POST", "/api/sessions/main/read", nil, 200, "")
	var latestRead string
	if err := s.app.db.QueryRow(t.Context(), "SELECT last_read_message_id FROM session_read_cursors WHERE session_id='main'").Scan(&latestRead); err != nil || latestRead != "second" {
		t.Fatalf("legacy cursor did not recover: %q, %v", latestRead, err)
	}
	hasUnread(false)
	page := func(cursor string, wantMore bool, ids ...string) {
		t.Helper()
		r, _ := s.request(t, "GET", "/api/messages?sessionId=main&limit=2&before="+cursor, nil, 200, "")
		got := []string{}
		for _, msg := range r.Messages {
			got = append(got, msg.ID)
		}
		if r.HasMore != wantMore || !reflect.DeepEqual(got, ids) {
			t.Fatalf("page before %q: %+v; want hasMore=%t ids=%v", cursor, r, wantMore, ids)
		}
		if len(ids) > 0 && r.NextBefore != ids[0] {
			t.Fatalf("bad nextBefore: %+v", r)
		}
	}
	page("", false, "first", "second")
	put("third", "user", 0, stamp+1)
	page("", true, "second", "third")
	page("second", false, "first")
}

type p1ControlledProvider struct {
	started chan p1ControlledTurn
}

type p1ControlledTurn struct {
	next   chan llm.Event
	exited chan struct{}
}

func (p *p1ControlledProvider) ModelName() string { return "p1-controlled" }

func (p *p1ControlledProvider) Stream(ctx context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
	// A normal chat message can first ask its owner for a structured branch decision.
	// No branch is required here; only the subsequent user-visible reply is held.
	if len(req.Messages) > 0 && req.Messages[0].Role == "system" && strings.Contains(req.Messages[0].Content, `"issueKey"`) {
		out := make(chan llm.Event, 2)
		out <- llm.Event{Kind: llm.KindDelta, Delta: "{}"}
		out <- llm.Event{Kind: llm.KindDone, Done: true}
		close(out)
		return out, nil
	}
	turn := p1ControlledTurn{next: make(chan llm.Event, 4), exited: make(chan struct{})}
	out := make(chan llm.Event)
	select {
	case p.started <- turn:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	go func() {
		defer close(turn.exited)
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case e := <-turn.next:
				select {
				case <-ctx.Done():
					return
				case out <- e:
				}
				if e.Kind == llm.KindDone {
					return
				}
			}
		}
	}()
	return out, nil
}

func TestIntegrationP1SessionTargetedStopAndReconnect(t *testing.T) {
	t.Setenv("SIMO_HOME", t.TempDir())
	p := &p1ControlledProvider{started: make(chan p1ControlledTurn, 4)}
	s := startP1SessionServer(t, p)
	watching := s.connect(t, "0")
	dropped := s.connect(t, "0")
	start := func(prompt, firstChunk string) (string, p1ControlledTurn) {
		t.Helper()
		s.send(t, "main", prompt, prompt)
		var turn p1ControlledTurn
		select {
		case turn = <-p.started:
		case <-time.After(5 * time.Second):
			t.Fatal("model did not begin the chat reply")
		}
		frames := p1Until(t, watching, func(f p1WireFrame) bool { return f.Type == "reply.created" })
		id := frames[len(frames)-1].Data.ID
		turn.next <- llm.Event{Kind: llm.KindDelta, Delta: "@@CATEGORY: consultation\n" + firstChunk}
		p1Until(t, watching, func(f p1WireFrame) bool {
			return f.Type == "reply.delta" && f.Data.ID == id && strings.Contains(f.Data.Delta, firstChunk)
		})
		return id, turn
	}
	first, a := start("你好，甲", "甲第一段")
	second, b := start("你好，乙", "乙第一段")
	if first == second || first == "" || second == "" {
		t.Fatalf("wrong streaming reply ids %q, %q", first, second)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stop := map[string]any{"type": "correct", "data": map[string]string{"sessionId": "main", "messageId": first}}
	if err := wsjson.Write(ctx, dropped, stop); err != nil {
		t.Fatal(err)
	}
	retracted := func(f p1WireFrame) bool { return f.Type == "reply.retracted" && f.Data.ID == first }
	tail := p1Until(t, dropped, retracted)
	cursor := tail[len(tail)-1].ID
	p1Until(t, watching, retracted)
	_ = dropped.CloseNow()
	select {
	case <-a.exited:
	case <-ctx.Done():
		t.Fatal("targeted upstream was not cancelled")
	}
	select {
	case <-b.exited:
		t.Fatal("unrelated upstream was cancelled")
	default:
	}
	b.next <- llm.Event{Kind: llm.KindDelta, Delta: "乙最终答复"}
	b.next <- llm.Event{Kind: llm.KindDone, Done: true}
	idle := func(f p1WireFrame) bool { return f.Type == "status" && f.Data.State == "idle" }
	live := p1Until(t, watching, idle)
	replay := p1Until(t, s.connect(t, strconv.FormatInt(cursor, 10)), idle)
	if !reflect.DeepEqual(live, replay) {
		t.Fatalf("reconnected events differ from live events: live=%+v replay=%+v", live, replay)
	}
	prev := cursor
	foundDelta, foundDone := false, false
	for _, f := range replay {
		if f.ID <= prev {
			t.Fatalf("duplicate/out-of-order event %d after %d", f.ID, prev)
		}
		prev = f.ID
		if f.Type == "reply.delta" && f.Data.ID == first {
			t.Fatal("stopped reply produced a later delta")
		}
		if f.Type == "reply.delta" && f.Data.ID == second && f.Data.Delta == "乙最终答复" {
			foundDelta = true
		}
		if f.Type == "reply.done" && f.Data.ID == second && f.Data.Status == "done" {
			foundDone = true
		}
	}
	if !foundDelta || !foundDone {
		t.Fatalf("missing survivor delta or completion: %+v", replay)
	}
	history, _ := s.request(t, "GET", "/api/messages?sessionId=main", nil, 200, "")
	byID := map[string]p1Message{}
	for _, msg := range history.Messages {
		byID[msg.ID] = msg
	}
	if len(history.Messages) != 4 || byID[first].Status != "retracted" || byID[first].Text != "" || byID[second].Status != "done" || !strings.Contains(byID[second].Text, "乙最终答复") {
		t.Fatalf("wrong persisted transcript: %+v", history)
	}
}

func TestIntegrationP1SessionOldestPendingPlanProjection(t *testing.T) {
	t.Setenv("SIMO_HOME", t.TempDir())
	s := startP1SessionServer(t, llm.NewMock())
	endpoint := "/api/sessions/main/spec-projection"
	start, head := s.request(t, "GET", endpoint, nil, 200, "")
	if start.OldestPendingPlanAt != nil {
		t.Fatalf("unexpected plan: %v", *start.OldestPendingPlanAt)
	}
	s.request(t, "GET", endpoint, nil, 304, head.Get("ETag"))
	create := func(session, text string) p1Response {
		t.Helper()
		r, _ := s.request(t, "POST", "/api/sessions/"+session+"/task-plans", map[string]any{"requestText": text, "steps": []string{"核对", "整理", "交付"}}, 201, "")
		if r.PlanID == "" || r.Plan.CreatedAt <= 0 {
			t.Fatalf("plan was not created: %+v", r)
		}
		return r
	}
	first := create("main", "核对第一份清单")
	all, _ := s.request(t, "GET", endpoint, nil, 200, head.Get("ETag"))
	if all.OldestPendingPlanAt == nil || *all.OldestPendingPlanAt != first.Plan.CreatedAt {
		t.Fatalf("oldest of one: %+v; plan %+v", all, first.Plan)
	}
	child := s.draft(t, "main", "其他组")
	ws := s.connect(t, "0")
	s.send(t, child, "你好", "child-first")
	p1Until(t, ws, func(f p1WireFrame) bool { return f.Type == "status" && f.Data.State == "idle" })
	other := create(child, "核对其他组")
	second := create("main", "核对第二份清单")
	both, bothHeader := s.request(t, "GET", endpoint, nil, 200, "")
	if both.OldestPendingPlanAt == nil || *both.OldestPendingPlanAt != first.Plan.CreatedAt || second.Plan.CreatedAt <= first.Plan.CreatedAt {
		t.Fatalf("oldest of two: %+v, timestamps %d %d", both, first.Plan.CreatedAt, second.Plan.CreatedAt)
	}
	s.request(t, "POST", "/api/sessions/main/task-plans/"+first.PlanID+"/confirm", nil, 200, "")
	one, oneHeader := s.request(t, "GET", endpoint, nil, 200, bothHeader.Get("ETag"))
	if one.OldestPendingPlanAt == nil || *one.OldestPendingPlanAt != second.Plan.CreatedAt {
		t.Fatalf("after decision: %+v", one)
	}
	s.request(t, "POST", "/api/sessions/main/task-plans/"+second.PlanID+"/reject", map[string]string{"reason": "暂缓"}, 200, "")
	empty, _ := s.request(t, "GET", endpoint, nil, 200, oneHeader.Get("ETag"))
	if empty.OldestPendingPlanAt != nil {
		t.Fatal("other session or decided plans leaked into root projection")
	}
	isolated, _ := s.request(t, "GET", "/api/sessions/"+child+"/spec-projection", nil, 200, "")
	if isolated.OldestPendingPlanAt == nil || *isolated.OldestPendingPlanAt != other.Plan.CreatedAt {
		t.Fatalf("wrong child projection: %+v", isolated)
	}
}

func TestIntegrationP1SessionUnreadBroadcastAcrossTabs(t *testing.T) {
	t.Setenv("SIMO_HOME", t.TempDir())
	provider := &p1ControlledProvider{started: make(chan p1ControlledTurn, 4)}
	s := startP1SessionServer(t, provider)
	// Force equal storage timestamps across two real chat requests to both tabs.
	if err := s.app.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TRIGGER fixture_fixed_message_timestamp AFTER INSERT ON messages BEGIN
		    UPDATE messages SET at = 2000000000000 WHERE id = NEW.id; END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	one, two := s.connect(t, "0"), s.connect(t, "0")
	unread := func(f p1WireFrame) bool { return f.Type == "session_unread" && f.Data.SessionID == "main" }
	read := func(f p1WireFrame) bool { return f.Type == "session_read" && f.Data.SessionID == "main" }
	for i := range 2 {
		s.send(t, "main", "你好，"+strconv.Itoa(i), "msg-"+strconv.Itoa(i))
		p1Until(t, one, unread)
		p1Until(t, two, unread)
		select {
		case turn := <-provider.started:
			turn.next <- llm.Event{Kind: llm.KindDelta, Delta: "@@CATEGORY: consultation\n你好"}
			turn.next <- llm.Event{Kind: llm.KindDone}
		case <-time.After(5 * time.Second):
			t.Fatal("model did not start")
		}
		p1Until(t, one, func(f p1WireFrame) bool { return f.Type == "status" && f.Data.State == "idle" })
		s.request(t, "POST", "/api/sessions/main/read", nil, 200, "")
		p1Until(t, one, read)
		p1Until(t, two, read)
	}
}

func TestIntegrationP1SessionAncestorHistoryAndCrossSessionQuote(t *testing.T) {
	t.Setenv("SIMO_HOME", t.TempDir())
	s := startP1SessionServer(t, llm.NewMock())
	ws := s.connect(t, "0")
	idle := func(f p1WireFrame) bool { return f.Type == "status" && f.Data.State == "idle" }
	rootMsg := s.send(t, "main", "你好，原始报价在这里", "quote-source")
	p1Until(t, ws, idle)
	child := s.draft(t, "main", "报价部门")
	childMsg, _ := s.request(t, "POST", "/api/chat", map[string]string{"sessionId": child, "text": "你好，引用根会话报价", "replyToMessageId": rootMsg.MessageID, "clientMutationId": "quote-target"}, 202, "")
	p1Until(t, ws, idle)
	leaf := s.draft(t, child, "核价")
	s.send(t, leaf, "你好，叶级库存", "leaf")
	p1Until(t, ws, idle)
	other := s.draft(t, "main", "另一部门")
	s.send(t, other, "你好，另一部门库存", "sibling")
	p1Until(t, ws, idle)
	for _, id := range []string{"main", child, leaf, other} {
		history, _ := s.request(t, "GET", "/api/sessions/"+id+"/messages?scope=all", nil, 200, "")
		if history.Total != 2 || len(history.Messages) != 2 {
			t.Fatalf("level %s got wrong history: %+v", id, history)
		}
		for _, msg := range history.Messages {
			if msg.SessionID != id || len(msg.SessionPath) == 0 || msg.SessionPath[0].ID != "main" || msg.SessionPath[len(msg.SessionPath)-1].ID != id {
				t.Fatalf("wrong session path: %+v", msg)
			}
		}
		if id == child {
			quoted := history.Messages[0]
			if quoted.ID != childMsg.MessageID || quoted.ReplyToID != rootMsg.MessageID || quoted.ReplyTo == nil || quoted.ReplyTo.ID != rootMsg.MessageID || quoted.ReplyTo.SessionID != "main" || quoted.ReplyTo.Text != "你好，原始报价在这里" || quoted.ReplyTo.SessionTitle == "" {
				t.Fatalf("lost source snapshot: %+v", quoted)
			}
		}
	}
	query := "/api/messages/search?sessionId=" + child + "&q=" + url.QueryEscape("库存")
	local, _ := s.request(t, "GET", query, nil, 200, "")
	if local.Total != 0 {
		t.Fatalf("unexpected branch content in local search: %+v", local)
	}
	desc, _ := s.request(t, "GET", query+"&includeChildren=true", nil, 200, "")
	if desc.Total == 0 {
		t.Fatal("no descendant results")
	}
	for _, msg := range desc.Messages {
		if msg.SessionID != leaf {
			t.Fatalf("search included sibling messages: %+v", msg)
		}
	}
	s.request(t, "POST", "/api/messages/"+rootMsg.MessageID+"/edit", map[string]string{"text": "修改源消息"}, 400, "")
	root, _ := s.request(t, "GET", "/api/sessions/main/messages/all", nil, 200, "")
	if root.Messages[0].Text != "你好，原始报价在这里" {
		t.Fatalf("history was changed: %+v", root)
	}
	s.request(t, "GET", "/api/sessions/"+child+"/messages?scope=tree", nil, 400, "")
	s.request(t, "GET", "/api/sessions/missing/messages?scope=all", nil, 404, "")
}
