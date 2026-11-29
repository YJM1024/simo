package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coreSession "simo/internal/core/session"
)

type sol30ConversationTree struct {
	*sol30SessionPort
	descendants []string
	root        string
	depth       int
	err         error
}

func (s *sol30ConversationTree) DescendantIDs(_ context.Context, root string, depth int) ([]string, error) {
	s.root, s.depth = root, depth
	return s.descendants, s.err
}

func sol30MessageRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "session_id", "role", "text", "at", "status",
		"task_id", "workflow_id", "tool", "approval_id", "category", "reply_to_id", "batch_id", "sequence"})
}

func TestUnitSol30MessageSearchBlocksInternalRowsAndProjectsTaskBatch(t *testing.T) {
	f := unitLoop(t)
	sessions := &sol30ConversationTree{
		sol30SessionPort: &sol30SessionPort{rows: []coreSession.Session{
			{ID: "root", Title: "Project"},
			{ID: "child", Title: "Research", ParentID: "root", OwnerAgentID: "reviewer"},
		}},
		descendants: []string{"root", "child"},
	}
	f.m.sessions = sessions
	f.sql.ExpectQuery(regexp.QuoteMeta("FROM messages WHERE session_id IN (?,?) AND internal = 0 AND text LIKE ? ORDER BY at ASC, sequence ASC LIMIT 50")).
		WithArgs("root", "child", "%报价%").
		WillReturnRows(sol30MessageRows().
			AddRow("source", "root", RoleUser, "原报价", 10, StatusDone, "", "", "", "", "", "", "", 21).
			AddRow("tasks", "child", RoleAgent, "报价任务", 12, StatusDone, "task-1", "", "", "", "task", "source", "batch-1", 22)).
		RowsWillBeClosed()
	f.sql.ExpectQuery("SELECT role, text, session_id FROM messages").WithArgs("source").
		WillReturnRows(sqlmock.NewRows([]string{"role", "text", "session_id"}).AddRow(RoleUser, "原报价", "root"))
	f.sql.ExpectQuery("SELECT id, task_count FROM task_batches").WithArgs("batch-1").
		WillReturnRows(sqlmock.NewRows([]string{"id", "task_count"}).AddRow("batch-1", 3)).
		RowsWillBeClosed()

	resp := sol30Request(t, f.m, "GET", "/api/messages/search?sessionId=root&includeChildren=%20YeS%20&q=%20%E6%8A%A5%E4%BB%B7%20", "", "", 200)
	list := resp["messages"].([]any)
	if resp["ok"] != true || resp["total"] != float64(2) || len(list) != 2 ||
		sessions.root != "root" || sessions.depth != 16 {
		t.Fatalf("search result=%v, resolved tree=%s/%d", resp, sessions.root, sessions.depth)
	}
	source, task := sol30Object(t, list[0]), sol30Object(t, list[1])
	reply := sol30Object(t, task["replyTo"])
	path := task["sessionPath"].([]any)
	if source["id"] != "source" || task["id"] != "tasks" || task["taskCount"] != float64(3) ||
		task["sequence"] != float64(22) || task["agentId"] != "reviewer" || reply["id"] != "source" ||
		reply["text"] != "原报价" || reply["sessionTitle"] != "Project" ||
		len(path) != 2 || sol30Object(t, path[0])["id"] != "root" || sol30Object(t, path[1])["id"] != "child" {
		t.Fatalf("search projection lost task badge, message order, or quote scope: %v", list)
	}
}

func TestUnitSol30MessageSearchNoQueryAndErrorHandling(t *testing.T) {
	f := unitLoop(t)
	empty := sol30Request(t, f.m, "GET", "/api/messages/search?q=%20", "", "", 200)
	if empty["total"] != float64(0) || !reflect.DeepEqual(empty["messages"], []any{}) {
		t.Fatalf("blank query should return empty lookup: %v", empty)
	}
	scope := &sol30ConversationTree{sol30SessionPort: &sol30SessionPort{}, err: errors.New("tree offline")}
	f.m.sessions = scope
	f.sql.ExpectQuery(regexp.QuoteMeta("FROM messages WHERE session_id IN (?) AND internal = 0 AND text LIKE ?")).
		WithArgs(defaultSessionID, "%quote%").WillReturnRows(sol30MessageRows()).RowsWillBeClosed()
	fallback := sol30Request(t, f.m, "GET", "/api/messages/search?q=quote&includeChildren=true", "", "", 200)
	if scope.root != defaultSessionID || fallback["total"] != float64(0) ||
		!reflect.DeepEqual(fallback["messages"], []any{}) {
		t.Fatalf("tree failure did not produce safe single-session lookup: %v, root=%s", fallback, scope.root)
	}
	for _, tc := range []struct{ name string }{{"query error"}, {"invalid stored row"}, {"cannot project batch count"}} {
		t.Run(tc.name, func(t *testing.T) {
			query := f.sql.ExpectQuery("FROM messages WHERE").WithArgs(defaultSessionID, "%quote%")
			switch tc.name {
			case "query error":
				query.WillReturnError(errors.New("message query offline"))
			case "invalid stored row":
				query.WillReturnRows(sol30MessageRows().
					AddRow("bad", defaultSessionID, RoleUser, "quote", "bad time", StatusDone, "", "", "", "", "", "", "", 18))
			case "cannot project batch count":
				query.WillReturnRows(sol30MessageRows().
					AddRow("batch", defaultSessionID, RoleAgent, "quote", 10, StatusDone, "task", "", "", "", "task", "", "batch", 19))
				f.sql.ExpectQuery("SELECT id, task_count FROM task_batches").WithArgs("batch").
					WillReturnError(errors.New("batch unavailable"))
			}
			response := sol30Request(t, f.m, "GET", "/api/messages/search?q=quote", "", "", 500)
			if response["code"] != "internal" || response["messages"] != nil {
				t.Fatalf("failed lookup returned partial user data: %v", response)
			}
		})
	}
}

func TestUnitSol30MessageHistoryPaginatesAndAttachesCardMetadata(t *testing.T) {
	f := unitLoop(t)
	f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "owner", Title: "Quotes", OwnerAgentID: "reviewer"}}}
	f.sql.ExpectQuery(regexp.QuoteMeta("SELECT at, sequence FROM messages WHERE id = ?")).
		WithArgs("latest").WillReturnRows(sqlmock.NewRows([]string{"at", "sequence"}).AddRow(20, 40))
	f.sql.ExpectQuery(regexp.QuoteMeta("WHERE session_id IN (?) AND internal = 0 AND (at, sequence) < (?, ?) ORDER BY at DESC, sequence DESC LIMIT ?")).
		WithArgs("owner", 20, 40, 3).
		WillReturnRows(sol30MessageRows().
			AddRow("later", "owner", RoleAgent, "Review", 20, StatusDone, "", "", "", "", CategoryProgress, "", "", 39).
			AddRow("earlier", "owner", RoleUser, "Quote", 20, StatusDone, "", "", "", "", "", "", "", 38).
			AddRow("extra", "owner", RoleUser, "Previous page", 19, StatusDone, "", "", "", "", "", "", "", 36)).
		RowsWillBeClosed()
	f.sql.ExpectQuery("FROM message_attachments WHERE").WithArgs("earlier", "later").
		WillReturnRows(sqlmock.NewRows([]string{"message_id", "upload_id", "name", "rel_path", "mime", "size", "created_at"}).
			AddRow("earlier", "file-1", "quote.md", "owner/input/quote.md", "text/markdown", 15, 14)).
		RowsWillBeClosed()
	f.sql.ExpectQuery("FROM message_cards WHERE message_id").WithArgs("earlier", "later").
		WillReturnRows(sqlmock.NewRows([]string{"id", "message_id", "session_id", "schema_json", "fallback_text", "version", "status", "expires_at", "created_at", "updated_at"}).
			AddRow("card-1", "later", "owner", sol30JSON(t, fiveCardSchema("")), "核对报价", 1, "active", 0, 21, 22)).
		RowsWillBeClosed()
	f.sql.ExpectQuery("SELECT message_id,from_session_id,to_session_id FROM message_routes").WithArgs("earlier", "later").
		WillReturnRows(sqlmock.NewRows([]string{"message_id", "from_session_id", "to_session_id"}).AddRow("earlier", "root", "owner")).
		RowsWillBeClosed()
	f.sql.ExpectQuery("SELECT id,finished_at FROM messages").WithArgs("earlier", "later").
		WillReturnRows(sqlmock.NewRows([]string{"id", "finished_at"}).AddRow("later", 27)).
		RowsWillBeClosed()

	res := sol30Request(t, f.m, "GET", "/api/messages?sessionId=owner&limit=2&before=latest", "", "", 200)
	msgs := res["messages"].([]any)
	if res["hasMore"] != true || res["nextBefore"] != "earlier" || len(msgs) != 2 {
		t.Fatalf("pagination did not preserve cursor or extra-row semantics: %v", res)
	}
	early, later := sol30Object(t, msgs[0]), sol30Object(t, msgs[1])
	attachment := sol30Object(t, early["attachments"].([]any)[0])
	card := sol30Object(t, later["cards"].([]any)[0])
	if early["id"] != "earlier" || early["sequence"] != float64(38) || early["routedFrom"] != "root" ||
		early["routedTo"] != "owner" || attachment["id"] != "file-1" || attachment["relPath"] != nil ||
		later["id"] != "later" || later["sequence"] != float64(39) || later["finishedAt"] != float64(27) ||
		later["sessionTitle"] != "Quotes" || later["agentId"] != "reviewer" ||
		card["id"] != "card-1" || card["fallbackText"] != "核对报价" {
		t.Fatalf("history lost ordering or related data: %v", msgs)
	}
}

func TestUnitSol30CompleteHistoryLimitsAndArchivedRead(t *testing.T) {
	f := unitLoop(t)
	f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{
		{ID: "archived", Archived: 1}, {ID: "owner"},
	}}
	sol30ErrorCode(t, sol30Request(t, f.m, "GET", "/api/sessions/owner/messages?scope=recent", "", "", 400), "invalid_scope")
	sol30ErrorCode(t, sol30Request(t, f.m, "GET", "/api/sessions/missing/messages/all", "", "", 404), "session_not_found")
	query := regexp.QuoteMeta("SELECT COUNT(*) FROM messages WHERE session_id=? AND internal=0")
	f.sql.ExpectQuery(query).WithArgs("owner").
		WillReturnRows(sqlmock.NewRows([]string{"total"}).AddRow(maxAllSessionMessages + 1))
	sol30ErrorCode(t, sol30Request(t, f.m, "GET", "/api/sessions/owner/messages/all", "", "", 413), "messages_too_many")
	f.sql.ExpectQuery(query).WithArgs("archived").
		WillReturnRows(sqlmock.NewRows([]string{"total"}).AddRow(0))
	f.sql.ExpectQuery(regexp.QuoteMeta("WHERE session_id IN (?) AND internal = 0 ORDER BY at ASC, sequence ASC")).
		WithArgs("archived").WillReturnRows(sol30MessageRows())
	archived := sol30Request(t, f.m, "GET", "/api/sessions/archived/messages?scope=all", "", "", 200)
	if archived["archived"] != true || archived["pagination"] != false || archived["scope"] != "all" ||
		archived["sessionId"] != "archived" || archived["total"] != float64(0) ||
		!reflect.DeepEqual(archived["messages"], []any{}) {
		t.Fatalf("archived history cannot be consumed: %v", archived)
	}
	f.sql.ExpectQuery(query).WithArgs("owner").WillReturnError(errors.New("count unavailable"))
	failed := sol30Request(t, f.m, "GET", "/api/sessions/owner/messages/all", "", "", 500)
	if failed["code"] != "internal" || failed["ok"] != false {
		t.Fatalf("failed count returned history: %v", failed)
	}
}

func TestUnitSol30ChatHTTPValidationAndIdempotentReplay(t *testing.T) {
	f := unitLoop(t)
	f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "archive", Archived: 1}, {ID: "owner"}}}
	for _, tc := range []struct {
		name, body, code string
		status           int
	}{
		{"malformed input", "{", "bad_request", 400},
		{"too much input", `{"text":"` + strings.Repeat("x", maxBodyBytes) + `"}`, "body_too_large", 413},
		{"blank message", `{"sessionId":"owner","text":"  "}`, "bad_request", 400},
		{"control text is private", `{"sessionId":"owner","text":"[系统] 变更"}`, "bad_request", 400},
		{"session missing", `{"sessionId":"absent","text":"hello"}`, "session_not_found", 404},
		{"archived session", `{"sessionId":"archive","text":"hello"}`, "session_archived", 409},
		{"attachment count", `{"sessionId":"owner","attachments":["a1","a2","a3","a4","a5","a6"]}`, "too_many_attachments", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := sol30Request(t, f.m, "POST", "/api/chat", tc.body, "", tc.status)
			if res["ok"] != false || res["code"] != tc.code {
				t.Fatalf("request error mapped to %v", res)
			}
		})
	}
	f.sql.ExpectBegin()
	f.sql.ExpectExec("DELETE FROM client_mutations WHERE created_at").WithArgs(sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	f.sql.ExpectExec("INSERT INTO client_mutations").WithArgs("submit-1", "owner", sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnError(errors.New("duplicate mutation ID"))
	f.sql.ExpectRollback()
	f.sql.ExpectQuery("SELECT message_id FROM client_mutations").WithArgs("submit-1").
		WillReturnRows(sqlmock.NewRows([]string{"message_id"}).AddRow("original-message"))
	replay := sol30Request(t, f.m, "POST", "/api/chat",
		`{"sessionId":"owner","text":"hello","clientMutationId":" submit-1 "}`, "", 202)
	if replay["ok"] != true || replay["idempotent"] != true || replay["id"] != "original-message" ||
		replay["messageId"] != "original-message" || len(f.events.entries) != 0 {
		t.Fatalf("mutation replay recreated a message or lost original reference: %v, %v", replay, f.events.entries)
	}
}

func TestUnitSol30ChatFailedMutationReleasesItsClaim(t *testing.T) {
	f := unitLoop(t)
	f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "archive", Archived: 1}}}
	f.sql.ExpectBegin()
	f.sql.ExpectExec("DELETE FROM client_mutations WHERE created_at").WillReturnResult(sqlmock.NewResult(0, 0))
	f.sql.ExpectExec("INSERT INTO client_mutations").WithArgs("failed-req", "archive", sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectCommit()
	f.write(regexp.QuoteMeta("DELETE FROM client_mutations WHERE id = ? AND message_id = ''"), "failed-req")
	res := sol30Request(t, f.m, "POST", "/api/chat",
		`{"sessionId":"archive","text":"hello","clientMutationId":"failed-req"}`, "", 409)
	if res["code"] != "session_archived" || len(f.events.entries) != 0 {
		t.Fatalf("failed mutation was exposed as a committed message: %v, %v", res, f.events.entries)
	}
}

type sol30WSJournal struct {
	chatEvents
	replayRows   []eventlog.Event
	live         <-chan eventlog.Event
	last         int64
	replayCursor int64
	replayErr    error
	closed       bool
}

func (j *sol30WSJournal) Replay(_ context.Context, from int64) ([]eventlog.Event, error) {
	j.replayCursor = from
	return j.replayRows, j.replayErr
}

func (j *sol30WSJournal) LatestID(context.Context) (int64, error) { return j.last, j.replayErr }

func (j *sol30WSJournal) Subscribe(context.Context) (<-chan eventlog.Event, func()) {
	return j.live, func() { j.closed = true }
}

func TestUnitSol30MessageWebSocketReplayFiltersAndHydratesEvents(t *testing.T) {
	f := unitLoop(t)
	live := make(chan eventlog.Event, 4)
	live <- eventlog.Event{ID: 7, Type: eventlog.TypeReplyDelta, Payload: []byte(`{"id":"legacy","delta":"duplicate"}`)}
	live <- eventlog.Event{ID: 8, Type: eventlog.TypeReplyDelta, Payload: []byte(`{"id":"legacy","delta":"append"}`)}
	live <- eventlog.Event{ID: 9, Type: eventlog.TypeMessageCreated, Payload: []byte(`{"id":"other","sessionId":"other","role":"user","text":"private"}`)}
	live <- eventlog.Event{ID: 10, Type: eventlog.TypeMessageDone, Payload: []byte(`{"id":"legacy","sessionId":"owner","status":"done"}`)}
	close(live)
	journal := &sol30WSJournal{live: live, replayRows: []eventlog.Event{
		{ID: 3, Type: eventlog.TypeStatus, Payload: []byte(`{"state":"idle"}`)},
		{ID: 4, Type: eventlog.TypeDecisionRecord, Payload: []byte(`{}`)},
		{ID: 5, Type: eventlog.TypeMessageCreated, Payload: []byte(`{"id":"hidden","sessionId":"owner","role":"user","internal":true}`)},
		{ID: 6, Type: eventlog.TypeMessageCreated, Payload: []byte(`{"id":"control","sessionId":"owner","role":"system","text":"[系统] 隐藏"}`)},
		{ID: 7, Type: eventlog.TypeReplyCreated, Payload: []byte(`{"messageId":"legacy","sessionId":"owner","status":"streaming"}`)},
	}}
	f.m.events = journal
	f.sql.ExpectQuery(regexp.QuoteMeta("SELECT at,sequence FROM messages WHERE id=?")).WithArgs("legacy").
		WillReturnRows(sqlmock.NewRows([]string{"at", "sequence"}).AddRow(200, 56))
	f.sql.ExpectQuery(regexp.QuoteMeta("SELECT session_id FROM messages WHERE id=?")).WithArgs("legacy").
		WillReturnRows(sqlmock.NewRows([]string{"session_id"}).AddRow("owner"))

	out := make(chan wsEnvelope, len(journal.replayRows)+cap(live))
	f.m.wsPump(t.Context(), 3, true, "owner", out)
	close(out)
	var frames []wsEnvelope
	for frame := range out {
		frames = append(frames, frame)
	}
	if !journal.closed || journal.replayCursor != 3 || len(frames) != 3 ||
		frames[0].ID != 7 || frames[1].ID != 8 || frames[2].ID != 10 ||
		frames[0].Type != eventlog.TypeReplyCreated || frames[1].Type != eventlog.TypeReplyDelta ||
		frames[2].Type != eventlog.TypeMessageDone {
		t.Fatalf("replay allowed unrelated/duplicate events or failed to unsubscribe: %+v", frames)
	}
	var body map[string]any
	if err := json.Unmarshal(frames[0].Data.(json.RawMessage), &body); err != nil ||
		body["at"] != float64(200) || body["sequence"] != float64(56) || body["messageId"] != "legacy" {
		t.Fatalf("legacy event was not hydrated from history: %v (%v)", body, err)
	}
}

func TestUnitSol30WebSocketSessionLiveWatermarkAndReplayFailure(t *testing.T) {
	t.Run("new subscription starts at latest event", func(t *testing.T) {
		f := unitLoop(t)
		live := make(chan eventlog.Event, 2)
		live <- eventlog.Event{ID: 20, Type: eventlog.TypeStatus, Payload: []byte(`{"state":"thinking"}`)}
		live <- eventlog.Event{ID: 21, Type: eventlog.TypeStatus, Payload: []byte(`{"state":"idle"}`)}
		close(live)
		journal := &sol30WSJournal{live: live, last: 20, replayCursor: -1}
		f.m.events = journal
		out := make(chan wsEnvelope, 2)
		f.m.wsPump(t.Context(), 0, false, "", out)
		if len(out) != 1 || (<-out).ID != 21 || !journal.closed || journal.replayCursor != -1 {
			t.Fatal("live subscription replayed old data or did not release subscription")
		}
	})
	t.Run("unavailable replay drops subscription with error frame", func(t *testing.T) {
		f := unitLoop(t)
		journal := &sol30WSJournal{replayErr: errors.New("journal unavailable")}
		f.m.events = journal
		out := make(chan wsEnvelope, 1)
		f.m.wsPump(t.Context(), 5, true, "owner", out)
		if len(out) != 1 || !journal.closed || journal.replayCursor != 5 {
			t.Fatal("replay failure did not close subscription or emit a frame")
		}
		frame := <-out
		data, ok := frame.Data.(errorPayload)
		if !ok || frame.Type != "error" || data.Code != codeInternal || data.Message == "" {
			t.Fatalf("replay error frame = %+v", frame)
		}
	})
}

func TestUnitSol30MessageHistoryNoCursorAndOwnershipResolutionErrors(t *testing.T) {
	f := unitLoop(t)
	scope := &sol30ConversationTree{sol30SessionPort: &sol30SessionPort{}, err: errors.New("tree unavailable")}
	f.m.sessions = scope
	for _, path := range []string{"/api/messages?includeChildren=1", "/api/messages?includeChildren=yes&limit=3"} {
		res := sol30Request(t, f.m, "GET", path, "", "", 500)
		if res["code"] != "internal" || res["messages"] != nil || scope.root != defaultSessionID || scope.depth != 16 {
			t.Fatalf("tree failure returned partial history or misresolved scope: %v, %s/%d", res, scope.root, scope.depth)
		}
	}
	f.sql.ExpectQuery("SELECT at, sequence FROM messages WHERE id =").WithArgs("unknown").
		WillReturnError(sql.ErrNoRows)
	missing := sol30Request(t, f.m, "GET", "/api/messages?before=unknown", "", "", 200)
	if missing["hasMore"] != false || missing["nextBefore"] != "" || !reflect.DeepEqual(missing["messages"], []any{}) {
		t.Fatalf("invalid cursor silently reset to newest history: %v", missing)
	}
	f.sql.ExpectQuery(regexp.QuoteMeta("WHERE session_id IN (?) AND internal = 0 ORDER BY at ASC, sequence ASC")).
		WithArgs(defaultSessionID).WillReturnRows(sol30MessageRows()).RowsWillBeClosed()
	unpaged := sol30Request(t, f.m, "GET", "/api/messages?limit=invalid", "", "", 200)
	if unpaged["hasMore"] != nil || unpaged["nextBefore"] != nil || !reflect.DeepEqual(unpaged["messages"], []any{}) {
		t.Fatalf("unpaged history lost original response contract: %v", unpaged)
	}
	f.sql.ExpectQuery("FROM messages WHERE").WithArgs(defaultSessionID, 201).
		WillReturnError(errors.New("history inaccessible"))
	res := sol30Request(t, f.m, "GET", "/api/messages?limit=1000", "", "", 500)
	if res["code"] != "internal" || res["messages"] != nil {
		t.Fatalf("failed, capped history read returned data: %v", res)
	}
}

func TestUnitSol30ChatSendRejectsAttachmentsOutsideSession(t *testing.T) {
	f := unitLoop(t)
	f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "owner"}}}
	query := regexp.QuoteMeta("FROM uploads WHERE id IN (?,?) AND session_id = ?")
	f.sql.ExpectQuery(query).WithArgs("owned", "outside", "owner").
		WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "name", "rel_path", "mime", "size", "created_at"}).
			AddRow("owned", "owner", "quote.txt", "uploads/owner/quote.txt", "text/plain", 4, 3)).
		RowsWillBeClosed()
	response := sol30Request(t, f.m, "POST", "/api/chat",
		`{"sessionId":"owner","text":"check quote","attachments":["owned"," owned ","outside"]}`, "", 400)
	if response["ok"] != false || response["code"] != "invalid_attachment" || len(f.events.entries) != 0 {
		t.Fatalf("foreign attachment allowed user message creation: %v, events=%v", response, f.events.entries)
	}
}

func TestUnitSol30ChatListKeepsPendingPlanAndHidesModelReasoning(t *testing.T) {
	f := unitLoop(t)
	columns := []string{"id", "session_id", "role", "text", "at", "status", "task_id", "workflow_id",
		"tool", "approval_id", "category", "reply_to_id", "batch_id", "reasoning_content", "sequence"}
	f.sql.ExpectQuery(regexp.QuoteMeta("FROM messages WHERE session_id = ? AND internal = 0 ORDER BY at ASC, sequence ASC")).
		WithArgs("owner").WillReturnRows(sqlmock.NewRows(columns).
		AddRow("question", "owner", RoleUser, "Compare quotations", 20, StatusDone, "", "", "", "", "", "", "", "", 4).
		AddRow("confirm", "owner", RoleAgent, "Can I proceed?", 21, StatusDone, "", "", "", "", "confirmation", "", "", "private reasoning", 5)).
		RowsWillBeClosed()
	f.sql.ExpectQuery("FROM message_attachments WHERE").WithArgs("question", "confirm").
		WillReturnRows(sqlmock.NewRows([]string{"message_id", "upload_id", "name", "rel_path", "mime", "size", "created_at"})).
		RowsWillBeClosed()
	f.sql.ExpectQuery("FROM task_plans WHERE plan_message_id IN").WithArgs("confirm").
		WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "complexity", "status", "plan_message_id",
			"plan_steps_json", "child_session_ids", "task_ids_json", "request_text", "task_count", "child_session_count",
			"attempt", "created_at", "decided_at", "expires_at", "rejected_reason"}).
			AddRow("plan-1", "owner", "C2", "pending", "confirm", `["Gather quote","Compare terms"]`, "null", "", "Compare quotations", 2, 0, 1, 21, 0, 0, "")).
		RowsWillBeClosed()

	payload := sol30Request(t, f.m, "POST", "/api/actions/chat.list", `{"sessionId":"owner"}`, "", 200)
	list := payload["data"].([]any)
	if len(list) != 2 {
		t.Fatalf("chat.list = %v", payload)
	}
	question, confirm := sol30Object(t, list[0]), sol30Object(t, list[1])
	plan := sol30Object(t, confirm["taskPlan"])
	if question["taskPlan"] != nil || confirm["reasoningContent"] != nil || confirm["reasoning_content"] != nil ||
		plan["id"] != "plan-1" || plan["status"] != "pending" || plan["complexity"] != "C2" ||
		plan["planMessageId"] != "confirm" || plan["taskCount"] != float64(2) ||
		!reflect.DeepEqual(plan["planSteps"], []any{"Gather quote", "Compare terms"}) ||
		!reflect.DeepEqual(plan["childSessionIds"], []any{}) || !reflect.DeepEqual(plan["taskIds"], []any{}) {
		t.Fatalf("wrong pending plan or exposed private reasoning: %v", list)
	}
}
