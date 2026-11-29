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
	"simo/internal/core/store"
	coretask "simo/internal/core/task"
	"simo/internal/modules/sessions"
	"simo/internal/platform/llm"
	"simo/internal/platform/sqlite"
)

func TestIntegrationI95TaskMessagesPersistRealBatchAndPlanAndFailClosedOnUnreadableProjection(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Task conversation messages")
	endpoint := "/api/sessions/" + session
	batch := fiveHTTP(t, mux, "POST", endpoint+"/tasks", coretask.BatchCreateInput{Mode: "react", Title: "Reconcile invoices", Tasks: []coretask.BatchTaskInput{
		{Key: "statement", Mode: "react", Title: "Review statement", Goal: "Review statement"},
		{Key: "ledger", Mode: "react", Title: "Review ledger", Goal: "Review ledger"},
	}}, 201)
	batchID, batchMessage := stringArg(batch, "batchId"), stringArg(batch, "messageId")
	if batchID == "" || batchMessage == "" || batch["total"] != float64(2) {
		t.Fatal(batch)
	}
	plan := fiveHTTP(t, mux, "POST", endpoint+"/task-plans", coretask.TaskPlanInput{
		Title: "Confirm proof strategy", RequestText: "Review two source ledgers in sequence",
		Steps: []string{"Collect ledgers", "Verify entries", "Document differences"}, MultiRound: true,
	}, 201)
	detail := sol30Object(t, plan["plan"])
	planID, planMessage := stringArg(detail, "id"), stringArg(detail, "planMessageId")
	if planID == "" || planMessage == "" {
		t.Fatal(detail)
	}
	// A second historical message may refer to the same batch. Each message
	// needs the same current count even when history reads one shared row.
	i95ChatExec(t, m, `INSERT INTO messages(id,session_id,role,text,at,status,batch_id,category)
		VALUES('batch-followup',?,'agent','Reconcile archived results',?,'done',?,'progress')`, session, time.Now().UnixMilli(), batchID)
	read := func(path string) map[string]map[string]any {
		t.Helper()
		projection := make(map[string]map[string]any)
		for _, row := range i95ChatItems(t, fiveHTTP(t, mux, "GET", path, nil, 200)["messages"], 3) {
			msg := sol30Object(t, row)
			projection[stringArg(msg, "id")] = msg
		}
		return projection
	}
	path := "/api/messages?sessionId=" + session
	for _, url := range []string{path, path + "&limit=10", endpoint + "/messages?scope=all"} {
		projection := read(url)
		for _, id := range []string{batchMessage, "batch-followup"} {
			msg := projection[id]
			if msg["batchId"] != batchID || msg["taskCount"] != float64(2) || msg["sessionId"] != session {
				t.Fatalf("%s lost batch projection: %v", url, msg)
			}
		}
		item := projection[planMessage]
		stored := sol30Object(t, item["taskPlan"])
		if stored["id"] != planID || stored["planMessageId"] != planMessage || stored["status"] != detail["status"] ||
			stored["requestText"] != "Review two source ledgers in sequence" {
			t.Fatal(item)
		}
	}
	query := "/api/messages/search?sessionId=" + session + "&q=Reconcile"
	results := fiveHTTP(t, mux, "GET", query, nil, 200)
	matched := false
	for _, row := range results["messages"].([]any) {
		msg := sol30Object(t, row)
		if msg["id"] == "batch-followup" {
			matched = msg["batchId"] == batchID && msg["taskCount"] == float64(2)
		}
	}
	if !matched {
		t.Fatalf("search lost batch projection: %v", results)
	}

	i95ChatExec(t, m, "ALTER TABLE task_batches RENAME TO temporary_batch_fixture")
	fiveHTTP(t, mux, "GET", path, nil, 500)
	fiveHTTP(t, mux, "GET", path+"&limit=10", nil, 500)
	fiveHTTP(t, mux, "GET", query, nil, 500)
	i95ChatExec(t, m, "ALTER TABLE temporary_batch_fixture RENAME TO task_batches")
	i95ChatExec(t, m, "ALTER TABLE task_plans RENAME TO temporary_plan_fixture")
	fiveHTTP(t, mux, "GET", path, nil, 500)
	fiveHTTP(t, mux, "GET", path+"&limit=10", nil, 500)
	i95ChatExec(t, m, "ALTER TABLE temporary_plan_fixture RENAME TO task_plans")
	i95ChatExec(t, m, "UPDATE task_batches SET task_count='invalid historical count' WHERE id=?", batchID)
	for _, route := range []string{path, path + "&limit=10", query} {
		if failed := fiveHTTP(t, mux, "GET", route, nil, 500); failed["messages"] != nil {
			t.Fatal(failed)
		}
	}
	i95ChatExec(t, m, "UPDATE task_batches SET task_count=2 WHERE id=?", batchID)
	var steps, children, tasks string
	var attempt int64
	if err := m.store.QueryRow(t.Context(), "SELECT plan_steps_json,child_session_ids,task_ids_json,attempt FROM task_plans WHERE id=?", planID).
		Scan(&steps, &children, &tasks, &attempt); err != nil {
		t.Fatal(err)
	}
	i95ChatExec(t, m, "UPDATE task_plans SET attempt='invalid historical attempt' WHERE id=?", planID)
	if failed := fiveHTTP(t, mux, "GET", path, nil, 500); failed["messages"] != nil {
		t.Fatal(failed)
	}
	// Older task plans may have no lists yet. The compatible projection keeps
	// the genuine confirmation identity with empty lists, without inventing tasks.
	i95ChatExec(t, m, "UPDATE task_plans SET attempt=?,plan_steps_json='null',child_session_ids='null',task_ids_json='null' WHERE id=?", attempt, planID)
	legacy := sol30Object(t, read(path)[planMessage]["taskPlan"])
	if legacy["id"] != planID || legacy["status"] != detail["status"] {
		t.Fatal(legacy)
	}
	for _, field := range []string{"planSteps", "childSessionIds", "taskIds"} {
		i95ChatItems(t, legacy[field], 0)
	}
	i95ChatExec(t, m, "UPDATE task_plans SET plan_steps_json=?,child_session_ids=?,task_ids_json=? WHERE id=?", steps, children, tasks, planID)
	if restored := read(path); restored[batchMessage]["taskCount"] != float64(2) || sol30Object(t, restored[planMessage]["taskPlan"])["id"] != planID {
		t.Fatal(restored)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM tasks WHERE session_id=? AND batch_id=?", 2, session, batchID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM task_plans WHERE session_id=? AND plan_message_id=?", 1, session, planMessage)
}

func TestIntegrationI95ClientMutationRetainsOneAdmissionAfterStorageRecovers(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Retryable conversation")
	const message, key = "A durable customer reply", "retryable-client-send"
	payload := map[string]any{"sessionId": session, "text": message, "clientMutationId": key}
	const route = "/api/chat"

	i95ChatRaw(t, mux, "POST", route, strings.NewReader("{"), true, 400)
	i95ChatRaw(t, mux, "POST", route, strings.NewReader(`{"text":"`+strings.Repeat("a", maxBodyBytes)+`"}`), true, 413)
	fiveHTTP(t, mux, "POST", route, map[string]any{"sessionId": "missing-session", "text": message}, 404)
	fiveHTTP(t, mux, "POST", route, map[string]any{"sessionId": session, "text": message, "attachments": []string{"1", "2", "3", "4", "5", "6"}}, 400)

	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_mutation BEFORE INSERT ON client_mutations
		BEGIN SELECT RAISE(ABORT, 'fixture would not claim'); END`)
	fiveHTTP(t, mux, "POST", route, payload, 500)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM client_mutations WHERE id=?", 0, key)
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_mutation")
	i95ChatExec(t, m, `INSERT INTO client_mutations(id,session_id,message_id,created_at,updated_at) VALUES(?,?,'',1,1)`, key, session)

	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_admission BEFORE INSERT ON messages
		WHEN NEW.role='user' BEGIN SELECT RAISE(ABORT, 'fixture blocked chat commit'); END`)
	fiveHTTP(t, mux, "POST", route, payload, 500)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM client_mutations WHERE id=?", 0, key)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeMessageCreated)
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_admission")

	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已完成。"}})
	valid := fiveHTTP(t, mux, "POST", route, payload, 202)
	id := stringArg(valid, "messageId")
	m.wg.Wait()
	again := fiveHTTP(t, mux, "POST", route, payload, 202)
	if id == "" || again["messageId"] != id || again["idempotent"] != true {
		t.Fatal(valid, again)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM client_mutations WHERE id=? AND message_id=?", 1, key, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND session_id=? AND text=?", 1, id, session, message)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 1, session)
}

type i95MutationObserver struct {
	chatStore
	key    string
	reads  atomic.Int32
	polled chan struct{}
}

func (o *i95MutationObserver) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	row := o.chatStore.QueryRow(ctx, query, args...)
	if strings.Contains(query, "SELECT message_id FROM client_mutations") && len(args) == 1 && args[0] == o.key && o.reads.Add(1) == 2 {
		close(o.polled)
	}
	return row
}

func TestIntegrationI95ClientMutationReplaysConcurrentSendAndSurvivesDatabaseReopen(t *testing.T) {
	db, m := fix2ScheduleDatabase(t)
	closeDB := sync.OnceFunc(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(closeDB)
	if err := db.Migrate(t.Context(), m.ID(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	m.sessions.(*sessions.Module).Register(mux)
	m.Register(mux)
	session := i95ChatSession(t, mux, "main", "Restartable conversation")
	const key = "two-browser-retries"
	const text = "Please prepare the customer summary"
	payload := map[string]any{"sessionId": session, "text": text, "clientMutationId": key}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	gate := &i95CardSessionGate{Service: m.sessions, owner: session, enter: make(chan struct{}), goOn: make(chan struct{})}
	m.sessions = gate
	observer := &i95MutationObserver{chatStore: m.store, key: key, polled: make(chan struct{})}
	m.store = observer
	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\nSummary prepared."}})
	release := sync.OnceFunc(func() { close(gate.goOn) })
	defer release()
	responses := make(chan *httptest.ResponseRecorder, 2)
	send := func() {
		go func() {
			response := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/chat", strings.NewReader(string(raw)))
			req.RemoteAddr = "127.0.0.1:50000"
			mux.ServeHTTP(response, req)
			responses <- response
		}()
	}
	send()
	awaitChatTest(t, gate.enter, "first chat request accepted the durable mutation claim")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM client_mutations WHERE id=? AND session_id=? AND message_id=''", 1, key, session)
	send()
	awaitChatTest(t, observer.polled, "second browser waited for the in-progress mutation")
	release()
	var id string
	var replays int
	for range cap(responses) {
		select {
		case response := <-responses:
			var receipt map[string]any
			if err := json.Unmarshal(response.Body.Bytes(), &receipt); err != nil || response.Code != http.StatusAccepted {
				t.Fatalf("chat receipt %d %s (%v)", response.Code, response.Body, err)
			}
			got := stringArg(receipt, "messageId")
			if got == "" || (id != "" && got != id) {
				t.Fatal(receipt)
			}
			id = got
			if receipt["idempotent"] == true {
				replays++
			}
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent chat request did not return a receipt")
		}
	}
	m.wg.Wait()
	if replays != 1 {
		t.Fatalf("replayed responses=%d, expected one", replays)
	}
	path := db.Path()
	closeDB()
	reopened, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	})
	stored := store.New(reopened)
	restarted := New(stored, eventlog.New(stored), nil, nil, nil, nil, nil,
		Options{Sessions: sessions.New(stored, slog.Default(), sessions.Options{})})
	restartedMux := http.NewServeMux()
	restarted.Register(restartedMux)
	receipt := fiveHTTP(t, restartedMux, "POST", "/api/chat", payload, 202)
	if receipt["messageId"] != id || receipt["idempotent"] != true {
		t.Fatal(receipt)
	}
	assertDeliveryCount(t, restarted, "SELECT COUNT(*) FROM client_mutations WHERE id=? AND message_id=?", 1, key, id)
	assertDeliveryCount(t, restarted, "SELECT COUNT(*) FROM turns WHERE session_id=?", 1, session)
	assertDeliveryCount(t, restarted, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='user' AND text=?", 1, session, text)
	assertDeliveryCount(t, restarted, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 1, eventlog.TypeMessageCreated, id)
}

type i95MutationRecoveryStore struct {
	chatStore
	key string
}

func (s *i95MutationRecoveryStore) Write(ctx context.Context, write func(*sql.Tx) error) error {
	return s.chatStore.Write(ctx, func(tx *sql.Tx) error {
		if err := write(tx); err != nil {
			return err
		}
		var pending bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM client_mutations WHERE id=?)`, s.key).Scan(&pending); err != nil {
			return err
		}
		if !pending {
			// Release this fixture's one-shot outage alongside the failed browser's
			// actual cleanup. The waiting browser can then claim a clean database.
			_, err := tx.ExecContext(ctx, `DROP TRIGGER IF EXISTS fixture_refuses_first_message`)
			return err
		}
		return nil
	})
}

func TestIntegrationI95ClientMutationWaitingBrowserRecoversAfterOwnerReleasesFailedClaim(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Retry after temporary writer failure")
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\nSent the requested update."}})
	m.provider = model
	t.Cleanup(m.wg.Wait)
	const key, input = "try-once-after-cleanup", "Please send a status readback"
	payload := map[string]any{"sessionId": owner, "text": input, "clientMutationId": key}
	const path = "/api/chat"
	i95ChatExec(t, m, "ALTER TABLE client_mutations RENAME TO temporarily_unreadable_mutations")
	fiveHTTP(t, mux, "POST", path, payload, 500)
	i95ChatExec(t, m, "ALTER TABLE temporarily_unreadable_mutations RENAME TO client_mutations")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, owner)
	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_first_message BEFORE INSERT ON messages
		WHEN NEW.role='user' BEGIN SELECT RAISE(ABORT, 'first browser could not save'); END`)
	obs := &i95MutationObserver{chatStore: m.store, key: key, polled: make(chan struct{})}
	m.store = &i95MutationRecoveryStore{chatStore: obs, key: key}
	gate := &i95CardSessionGate{Service: m.sessions, owner: owner, enter: make(chan struct{}), goOn: make(chan struct{})}
	m.sessions = gate
	release := sync.OnceFunc(func() { close(gate.goOn) })
	defer release()
	body := sol30JSON(t, payload)
	start := func() <-chan *httptest.ResponseRecorder {
		res := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), "POST", path, strings.NewReader(body)))
			res <- response
		}()
		return res
	}
	first := start()
	awaitChatTest(t, gate.enter, "first browser holds the durable client mutation")
	second := start()
	awaitChatTest(t, obs.polled, "second browser waits on the first claim")
	release()
	if response := awaitChatTest(t, first, "original request returns its storage failure"); response.Code != 500 {
		t.Fatalf("refused request status %d: %s", response.Code, response.Body)
	}
	recovered := awaitChatTest(t, second, "waiting browser takes over a cleared idempotency key")
	var response map[string]any
	if err := json.Unmarshal(recovered.Body.Bytes(), &response); err != nil || recovered.Code != 202 || response["idempotent"] == true {
		t.Fatalf("retry status %d: %s (%v)", recovered.Code, recovered.Body, err)
	}
	m.wg.Wait()
	id := stringArg(response, "messageId")
	if again := fiveHTTP(t, mux, "POST", path, payload, 202); id == "" || again["messageId"] != id || again["idempotent"] != true {
		t.Fatal(again)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM client_mutations WHERE id=? AND message_id=?", 1, key, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 1, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 1, eventlog.TypeMessageCreated, id)
	if len(model.Requests()) != 1 {
		t.Fatalf("both browsers reached the model, count=%d", len(model.Requests()))
	}
}

func TestIntegrationI95ClientMutationBusyResponseAllowsSafeNetworkRetry(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Two browsers sending the same draft")
	const key = "shared-draft-retry"
	provider := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\nThe draft was reviewed once."}})
	m.provider = provider
	t.Cleanup(m.wg.Wait)
	firstBrowser := &i95CardSessionGate{Service: m.sessions, owner: session, enter: make(chan struct{}), goOn: make(chan struct{})}
	m.sessions = firstBrowser
	server := httptest.NewServer(mux)
	defer server.Close()
	release := sync.OnceFunc(func() { close(firstBrowser.goOn) })
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	payload := sol30JSON(t, map[string]any{"sessionId": session, "text": "Please check the same saved draft", "clientMutationId": key})
	type reply struct {
		status int
		data   map[string]any
		err    error
	}
	send := func() reply {
		request, err := http.NewRequestWithContext(ctx, "POST", server.URL+"/api/chat", strings.NewReader(payload))
		if err != nil {
			return reply{err: err}
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := server.Client().Do(request)
		if err != nil {
			return reply{err: err}
		}
		defer response.Body.Close()
		result := reply{status: response.StatusCode}
		result.err = json.NewDecoder(response.Body).Decode(&result.data)
		return result
	}
	first := make(chan reply, 1)
	go func() { first <- send() }()
	awaitChatTest(t, firstBrowser.enter, "first browser owns the durable request but has not sent its message")
	if busy := send(); busy.err != nil || busy.status != http.StatusConflict || busy.data["code"] != "mutation_in_progress" || busy.data["messageId"] != nil {
		t.Fatalf("waiting browser did not receive a retryable conflict: %+v", busy)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM client_mutations WHERE id=? AND session_id=? AND message_id=''", 1, key, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 0, session)
	release()
	accepted := awaitChatTest(t, first, "original HTTP request finishes after its matching request times out")
	id := stringArg(accepted.data, "messageId")
	if accepted.err != nil || accepted.status != http.StatusAccepted || id == "" {
		t.Fatalf("original browser was not admitted: %+v", accepted)
	}
	m.wg.Wait()
	if replay := send(); replay.err != nil || replay.status != http.StatusAccepted || replay.data["messageId"] != id || replay.data["idempotent"] != true {
		t.Fatalf("retry after the original send did not reuse its receipt: %+v", replay)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id=?", 1, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 1, eventlog.TypeMessageCreated, id)
	if len(provider.Requests()) != 1 {
		t.Fatalf("got %d model requests", len(provider.Requests()))
	}
}
