package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/core/module"
	"simo/internal/core/store"
	coretask "simo/internal/core/task"
	"simo/internal/modules/chat"
	"simo/internal/modules/sessions"
	platformlog "simo/internal/platform/log"
	"simo/internal/platform/sqlite"
	"simo/internal/platform/workspace"
)

type i95ContractCancellationGate struct {
	taskStorage
	started, resume chan struct{}
	paused          atomic.Bool
	blockOrdering   bool
}

type i95BeforeTaskCommitKey struct{}
type i95AfterTaskCommitKey struct{}

type i95PreparedCommitGate struct {
	base interface {
		Append(context.Context, string, any) (eventlog.Event, error)
		AppendWith(context.Context, []eventlog.Entry, func(*sql.Tx) error) ([]eventlog.Event, error)
		AppendPrepared(context.Context, func(*sql.Tx) ([]eventlog.Entry, error)) ([]eventlog.Event, error)
	}
	started chan struct{}
	resume  chan struct{}
	once    sync.Once
}

func (g *i95PreparedCommitGate) Append(ctx context.Context, kind string, payload any) (eventlog.Event, error) {
	return g.base.Append(ctx, kind, payload)
}

func (g *i95PreparedCommitGate) AppendWith(ctx context.Context, entries []eventlog.Entry, change func(*sql.Tx) error) ([]eventlog.Event, error) {
	return g.base.AppendWith(ctx, entries, change)
}

func (g *i95PreparedCommitGate) AppendPrepared(ctx context.Context, prepare func(*sql.Tx) ([]eventlog.Entry, error)) ([]eventlog.Event, error) {
	events, err := g.base.AppendPrepared(ctx, prepare)
	if err == nil {
		g.once.Do(func() {
			close(g.started)
			<-g.resume
		})
	}
	return events, err
}

func (g *i95ContractCancellationGate) wait(ctx context.Context) error {
	close(g.started)
	select {
	case <-g.resume:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *i95ContractCancellationGate) Write(ctx context.Context, write func(*sql.Tx) error) error {
	if ctx.Value(i95BeforeTaskCommitKey{}) == true && g.paused.CompareAndSwap(false, true) {
		if err := g.wait(ctx); err != nil {
			return err
		}
	}
	err := g.taskStorage.Write(ctx, write)
	if err == nil && ctx.Value(i95AfterTaskCommitKey{}) == true && g.paused.CompareAndSwap(false, true) {
		return g.wait(ctx)
	}
	return err
}

func (g *i95ContractCancellationGate) Query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if g.blockOrdering && strings.Contains(query, "SELECT id FROM tasks WHERE id IN") && g.paused.CompareAndSwap(false, true) {
		if err := g.wait(ctx); err != nil {
			return nil, err
		}
	}
	return g.taskStorage.Query(ctx, query, args...)
}

func i95ContractCancellationSite(t *testing.T, blockOrdering bool) (*sqlite.DB, *Module, *sessions.Module, *http.ServeMux, *i95ContractCancellationGate) {
	t.Helper()
	ctx := t.Context()
	home := t.TempDir()
	db, err := sqlite.Open(filepath.Join(home, "contract.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	policy, err := workspace.New(home, filepath.Join(home, "workspace"), filepath.Join(home, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	st, logger := store.New(db), platformlog.Discard()
	events := eventlog.New(st)
	worker := New(st, events, logger, policy)
	worker.StartDelay = time.Hour
	gate := &i95ContractCancellationGate{taskStorage: worker.store, started: make(chan struct{}), resume: make(chan struct{}), blockOrdering: blockOrdering}
	worker.store = gate
	sessionSvc := sessions.New(st, logger, sessions.Options{Events: events, Workspace: policy, Tasks: worker})
	worker.SetSessions(sessionSvc)
	chatSvc := chat.New(st, events, nil, worker, nil, policy, logger, chat.Options{Sessions: sessionSvc, Spec: sessionSvc})
	if err := db.Migrate(ctx, "core/eventlog", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	for _, service := range []module.Module{sessionSvc, chatSvc, worker} {
		if err := db.Migrate(ctx, service.ID(), service.Migrations()); err != nil {
			t.Fatal(err)
		}
		service.Register(mux)
	}
	if err := worker.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := worker.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return db, worker, sessionSvc, mux, gate
}

func TestIntegrationI95ContractConcurrentCancelDoesNotCancelANewerAttempt(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, worker, sessionSvc, mux, gate := i95ContractCancellationSite(t, true)
	release := sync.OnceFunc(func() { close(gate.resume) })
	defer release()
	owner, err := sessionSvc.Create(ctx, "main", "Confirm the latest cancellation")
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, jsonBody string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(jsonBody)))
		return recorder
	}
	decode := func(response *httptest.ResponseRecorder, status int, data any) {
		t.Helper()
		if response.Code != status {
			t.Fatalf("status %d, expected %d: %s", response.Code, status, response.Body)
		}
		if err := json.Unmarshal(response.Body.Bytes(), data); err != nil {
			t.Fatal(err)
		}
	}
	base := "/api/sessions/" + owner.ID + "/tasks"
	var batch coretask.BatchCreateResult
	decode(do("POST", base, `{"tasks":[{"title":"Close the selected statement"}]}`), 201, &batch)
	if len(batch.Tasks) != 1 {
		t.Fatal(batch)
	}
	id := batch.Tasks[0].ID
	path := base + "/" + id
	paused := make(chan *httptest.ResponseRecorder, 1)
	// Chain cancellation retains its dependency ordering query, which keeps this
	// race fixture paused after the first attempt was observed. The ordinary self
	// cancellation path intentionally skips that redundant ordering read.
	go func() { paused <- do("POST", path+"/cancel?scope=chain", "") }()
	select {
	case <-gate.started:
	case <-ctx.Done():
		t.Fatal("the first cancellation did not reach the stored attempt lookup")
	}
	type cancellation struct {
		Task      coretask.Task
		Cancelled []string
		Changed   bool
	}
	var cancelled cancellation
	decode(do("POST", path+"/cancel", ""), 200, &cancelled)
	if !cancelled.Changed || len(cancelled.Cancelled) != 1 || cancelled.Cancelled[0] != id || cancelled.Task.Attempt != 1 || cancelled.Task.EndMessageID == "" {
		t.Fatal(cancelled)
	}
	var retry struct{ Task coretask.Task }
	decode(do("POST", path+"/retry", ""), 200, &retry)
	if retry.Task.ID != id || retry.Task.Attempt != 2 || retry.Task.Status != coretask.StatusQueued || retry.Task.EndMessageID != "" {
		t.Fatal(retry)
	}
	release()
	var outdated cancellation
	select {
	case response := <-paused:
		decode(response, 200, &outdated)
	case <-ctx.Done():
		t.Fatal("original cancellation could not read the newer attempt")
	}
	if outdated.Changed || len(outdated.Cancelled) != 0 || outdated.Task.ID != id || outdated.Task.Attempt != 2 || outdated.Task.Status != coretask.StatusQueued {
		t.Fatalf("older browser canceled work that was never selected: %+v", outdated)
	}
	var receipts int
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM messages WHERE task_id=? AND category='progress'`, id).Scan(&receipts); err != nil || receipts != 1 {
		t.Fatalf("expected one historical cancellation notice: %d (%v)", receipts, err)
	}
	if stored, err := worker.Get(ctx, id); err != nil || stored.Attempt != 2 || stored.Status != coretask.StatusQueued || stored.EndMessageID != "" {
		t.Fatalf("old request altered the retried task: %+v (%v)", stored, err)
	}
}

func TestIntegrationI95SelfCancelPersistsOneReceiptAndSessionExecutorEvents(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, worker, sessionSvc, mux, _ := i95ContractCancellationSite(t, false)
	owner, err := sessionSvc.Create(ctx, "main", "Persist a scoped cancellation")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sessionSvc.SetExecutorAgent(ctx, owner.ID, "simo"); err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body)))
		return response
	}
	var created coretask.BatchCreateResult
	response := request(http.MethodPost, "/api/sessions/"+owner.ID+"/tasks", `{"tasks":[{"title":"Stop this scoped task"}]}`)
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &created) != nil || len(created.Tasks) != 1 {
		t.Fatalf("create task: %d %s", response.Code, response.Body)
	}
	taskID := created.Tasks[0].ID
	response = request(http.MethodPost, "/api/sessions/"+owner.ID+"/tasks/"+taskID+"/cancel", "")
	var result struct {
		OK        bool
		Changed   bool
		Cancelled []string
		Task      coretask.Task
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil {
		t.Fatalf("cancel task: %d %s", response.Code, response.Body)
	}
	if !result.OK || !result.Changed || len(result.Cancelled) != 1 || result.Cancelled[0] != taskID ||
		result.Task.Status != coretask.StatusCancelled || result.Task.EndMessageID == "" || result.Task.ExecutorAgentID != "agent:simo" {
		t.Fatalf("cancel response lost durable scope/receipt/executor: %+v", result)
	}
	var persistedStatus, endMessageID string
	if err := db.QueryRow(ctx, `SELECT status,end_message_id FROM tasks WHERE id=?`, taskID).Scan(&persistedStatus, &endMessageID); err != nil ||
		persistedStatus != coretask.StatusCancelled || endMessageID != result.Task.EndMessageID {
		t.Fatalf("cancel was not durable before response: status=%q end=%q task=%+v err=%v", persistedStatus, endMessageID, result.Task, err)
	}
	var runningSteps, receipts, receiptEvents, terminalEvents int
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM task_steps WHERE task_id=? AND status='running'`, taskID).Scan(&runningSteps); err != nil || runningSteps != 0 {
		t.Fatalf("cancel left running steps=%d (%v)", runningSteps, err)
	}
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM messages WHERE task_id=? AND category='progress'`, taskID).Scan(&receipts); err != nil || receipts != 1 {
		t.Fatalf("cancel receipts=%d, want exactly one (%v)", receipts, err)
	}
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.messageId')=?`, eventlog.TypeMessageCreated, endMessageID).Scan(&receiptEvents); err != nil || receiptEvents != 1 {
		t.Fatalf("public durable receipt events=%d, want exactly one (%v)", receiptEvents, err)
	}
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?
		AND json_extract(payload,'$.status')='cancelled' AND json_extract(payload,'$.executorAgentId')='agent:simo'`,
		eventlog.TypeTaskUpdated, taskID).Scan(&terminalEvents); err != nil || terminalEvents < 1 {
		t.Fatalf("public cancellation state did not retain the explicit session executor: events=%d (%v)", terminalEvents, err)
	}
	var receiptEventID, terminalEventID int64
	if err := db.QueryRow(ctx, `SELECT id FROM events WHERE type=? AND json_extract(payload,'$.messageId')=?`, eventlog.TypeMessageCreated, endMessageID).Scan(&receiptEventID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT id FROM events WHERE type=? AND json_extract(payload,'$.id')=?
		AND json_extract(payload,'$.status')='cancelled' AND json_extract(payload,'$.endMessageId')=? ORDER BY id DESC LIMIT 1`,
		eventlog.TypeTaskUpdated, taskID, endMessageID).Scan(&terminalEventID); err != nil || terminalEventID != receiptEventID+1 {
		t.Fatalf("completion receipt and terminal event were not ordered in the same batch: receipt=%d terminal=%d (%v)", receiptEventID, terminalEventID, err)
	}
	response = request(http.MethodPost, "/api/sessions/"+owner.ID+"/tasks/"+taskID+"/cancel", "")
	var repeated struct {
		Changed bool
		Task    coretask.Task
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &repeated) != nil || repeated.Changed || repeated.Task.EndMessageID != endMessageID {
		t.Fatalf("terminal repeated cancellation changed the receipt: %d %+v %s", response.Code, repeated, response.Body)
	}
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM messages WHERE task_id=? AND category='progress'`, taskID).Scan(&receipts); err != nil || receipts != 1 {
		t.Fatalf("repeated terminal cancel duplicated receipt: count=%d (%v)", receipts, err)
	}
	stored, err := worker.Get(ctx, taskID)
	if err != nil || stored.Status != coretask.StatusCancelled || stored.EndMessageID != endMessageID {
		t.Fatalf("post-response persisted task = %+v (%v)", stored, err)
	}
}

type i95SlowCancelExecutor struct {
	started chan struct{}
	release chan struct{}
}

func (e *i95SlowCancelExecutor) ExecuteTask(context.Context, coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
	close(e.started)
	<-e.release
	return coretask.ExecutionResult{Summary: "late executor result", Report: "late report must not be published"}, nil
}

func TestIntegrationI95SelfCancelFencesSlowExecutorBeforeResponse(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	db, worker, sessionSvc, mux, _ := i95ContractCancellationSite(t, false)
	executor := &i95SlowCancelExecutor{started: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(executor.release) })
	defer release()
	worker.StartDelay = 0
	worker.SetExecutor(executor)
	owner, err := sessionSvc.Create(ctx, "main", "Cancel a slow worker safely")
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body)))
		return response
	}
	created := request(http.MethodPost, "/api/sessions/"+owner.ID+"/tasks", `{"tasks":[{"title":"Hold cleanup after cancel"}]}`)
	var batch coretask.BatchCreateResult
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &batch) != nil || len(batch.Tasks) != 1 {
		t.Fatalf("create slow task: %d %s", created.Code, created.Body)
	}
	taskID := batch.Tasks[0].ID
	select {
	case <-executor.started:
	case <-ctx.Done():
		t.Fatal("slow executor did not start")
	}
	worker.mu.Lock()
	handle := worker.active[taskID]
	worker.mu.Unlock()
	if handle == nil {
		t.Fatal("started task has no owned attempt handle")
	}
	requestStarted := time.Now()
	postResult := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		postResult <- request(http.MethodPost, "/api/sessions/"+owner.ID+"/tasks/"+taskID+"/cancel", "")
	}()
	// Read through an independent public HTTP request while cancellation is
	// still waiting for the deliberately slow worker to leave.
	var statusResponse *httptest.ResponseRecorder
	var observedAt time.Time
	readDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(readDeadline) {
		statusResponse = request(http.MethodGet, "/api/sessions/"+owner.ID+"/tasks/"+taskID, "")
		if statusResponse.Code == http.StatusOK && strings.Contains(statusResponse.Body.String(), `"status":"cancelled"`) {
			observedAt = time.Now()
			break
		}
		select {
		case <-postResult:
			t.Fatal("cancel response returned before an independent read observed the cancellation fence")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	if statusResponse == nil || statusResponse.Code != http.StatusOK || !strings.Contains(statusResponse.Body.String(), `"status":"cancelled"`) {
		t.Fatalf("independent HTTP read did not observe cancellation fence before response: %v %v", statusResponse, ctx.Err())
	}
	select {
	case <-handle.done:
		t.Fatal("slow executor unexpectedly left before cancellation response")
	default:
	}
	response := <-postResult
	elapsed := time.Since(requestStarted)
	if elapsed >= 5*time.Second {
		t.Fatalf("self cancellation response exceeded the five-second contract with a slow cleanup: %s", elapsed)
	}
	var cancelled struct {
		OK      bool
		Changed bool
		Task    coretask.Task
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &cancelled) != nil || !cancelled.OK || !cancelled.Changed ||
		cancelled.Task.Status != coretask.StatusCancelled || cancelled.Task.EndMessageID == "" {
		t.Fatalf("slow worker cancellation did not return its durable fence/receipt: %d %+v %s", response.Code, cancelled, response.Body)
	}
	t.Logf("cancel fence independent GET=%s, POST response=%s (contract <5s)", observedAt.Sub(requestStarted), elapsed)
	var status, endMessageID string
	var runningSteps, receiptCount int
	if err := db.QueryRow(ctx, `SELECT status,end_message_id FROM tasks WHERE id=?`, taskID).Scan(&status, &endMessageID); err != nil ||
		status != coretask.StatusCancelled || endMessageID != cancelled.Task.EndMessageID {
		t.Fatalf("slow worker cancel was not durable before HTTP response: %q %q (%v)", status, endMessageID, err)
	}
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM task_steps WHERE task_id=? AND status='running'`, taskID).Scan(&runningSteps); err != nil || runningSteps != 0 {
		t.Fatalf("cancel fence retained running steps=%d (%v)", runningSteps, err)
	}
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM messages WHERE id=? AND task_id=? AND category='progress'`, endMessageID, taskID).Scan(&receiptCount); err != nil || receiptCount != 1 {
		t.Fatalf("cancel fence published %d end receipts (%v)", receiptCount, err)
	}
	// Repeated cancellation returns the committed receipt without waiting on the
	// still-cleaning executor or allocating another user-visible end message.
	repeated := request(http.MethodPost, "/api/sessions/"+owner.ID+"/tasks/"+taskID+"/cancel", "")
	var repeat struct {
		Changed bool
		Task    coretask.Task
	}
	if repeated.Code != http.StatusOK || json.Unmarshal(repeated.Body.Bytes(), &repeat) != nil || repeat.Changed || repeat.Task.EndMessageID != endMessageID {
		t.Fatalf("repeated slow-worker cancel altered terminal result: %d %+v %s", repeated.Code, repeat, repeated.Body)
	}
	release()
	select {
	case <-handle.done:
	case <-ctx.Done():
		t.Fatal("cancelled worker did not leave after its slow cleanup was released")
	}
	var finalStatus, finalEndMessageID string
	var finalReceipts, lateDoneEvents int
	if err := db.QueryRow(ctx, `SELECT status,end_message_id FROM tasks WHERE id=?`, taskID).Scan(&finalStatus, &finalEndMessageID); err != nil ||
		finalStatus != coretask.StatusCancelled || finalEndMessageID != endMessageID {
		t.Fatalf("late worker result overwrote the cancel fence: %q %q (%v)", finalStatus, finalEndMessageID, err)
	}
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM messages WHERE id=? AND task_id=? AND category='progress'`, endMessageID, taskID).Scan(&finalReceipts); err != nil || finalReceipts != 1 {
		t.Fatalf("slow cleanup created a late receipt: count=%d (%v)", finalReceipts, err)
	}
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=? AND json_extract(payload,'$.status')='done'`,
		eventlog.TypeTaskUpdated, taskID).Scan(&lateDoneEvents); err != nil || lateDoneEvents != 0 {
		t.Fatalf("slow cleanup published a late successful completion: count=%d (%v)", lateDoneEvents, err)
	}
}

func TestIntegrationI95ContractLateConfirmationCannotOverrideACommittedCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, worker, sessionSvc, mux, gate := i95ContractCancellationSite(t, false)
	release := sync.OnceFunc(func() { close(gate.resume) })
	defer release()
	owner, err := sessionSvc.Create(ctx, "main", "Confirm the previously queued review")
	if err != nil {
		t.Fatal(err)
	}
	request := func(reqCtx context.Context, path, raw string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		incoming := httptest.NewRequestWithContext(reqCtx, "POST", path, strings.NewReader(raw))
		incoming.RemoteAddr = "127.0.0.1:50000"
		mux.ServeHTTP(recorder, incoming)
		return recorder
	}
	base := "/api/sessions/" + owner.ID + "/tasks"
	created := request(ctx, base, `{"mode":"plan","tasks":[{"title":"Review the late submission","steps":["Read submission","Sign decision"]}]}`)
	var batch coretask.BatchCreateResult
	if err := json.Unmarshal(created.Body.Bytes(), &batch); err != nil || created.Code != 201 || len(batch.Tasks) != 1 {
		t.Fatalf("no created task: %d %s (%v)", created.Code, created.Body, err)
	}
	task := batch.Tasks[0]
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE tasks SET status='running',waiting_reason='confirmation',waiting_since=9 WHERE id=?", task.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE task_steps SET status='running' WHERE task_id=? AND seq=1", task.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	path := base + "/" + task.ID + "/confirmation"
	confirmed := make(chan *httptest.ResponseRecorder, 1)
	startedAt := time.Now()
	go func() {
		confirmed <- request(context.WithValue(ctx, i95BeforeTaskCommitKey{}, true), path, `{"decision":"confirm"}`)
	}()
	select {
	case <-gate.started:
	case <-ctx.Done():
		t.Fatal("confirmation could not reach the transaction gate")
	}
	refused := request(ctx, path, `{"decision":"cancel"}`)
	var cancelled struct{ Task coretask.Task }
	if err := json.Unmarshal(refused.Body.Bytes(), &cancelled); err != nil || refused.Code != 200 || cancelled.Task.EndMessageID == "" || cancelled.Task.Outcome != "cancelled_by_user" {
		t.Fatalf("operator cancellation did not reach a durable decision: %d %s (%v)", refused.Code, refused.Body, err)
	}
	release()
	select {
	case outdated := <-confirmed:
		var data map[string]any
		if err := json.Unmarshal(outdated.Body.Bytes(), &data); err != nil || outdated.Code != 409 || data["code"] != "task_state_conflict" {
			t.Fatalf("late confirmation did not recheck its decision: %d %s (%v)", outdated.Code, outdated.Body, err)
		}
	case <-ctx.Done():
		diagCtx, stopDiag := context.WithTimeout(context.Background(), 2*time.Second)
		defer stopDiag()
		var status, outcome, waiting, endMessageID string
		var attempt, receipts int
		stateErr := db.QueryRow(diagCtx, `SELECT status,outcome,waiting_reason,end_message_id,attempt FROM tasks WHERE id=?`, task.ID).
			Scan(&status, &outcome, &waiting, &endMessageID, &attempt)
		receiptErr := db.QueryRow(diagCtx, `SELECT COUNT(*) FROM messages WHERE task_id=? AND category='progress'`, task.ID).Scan(&receipts)
		select {
		case response := <-confirmed:
			t.Fatalf("late confirmation returned after the shared deadline (%s): HTTP %d %s; durable task=%s/%s attempt=%d waiting=%s end=%s receipts=%d (%v; %v)",
				time.Since(startedAt), response.Code, response.Body, status, outcome, attempt, waiting, endMessageID, receipts, stateErr, receiptErr)
		default:
			t.Fatalf("late confirmation did not return within %s: durable task=%s/%s attempt=%d waiting=%s end=%s receipts=%d (%v; %v)",
				time.Since(startedAt), status, outcome, attempt, waiting, endMessageID, receipts, stateErr, receiptErr)
		}
	}
	after, err := worker.ConvTaskDetail(ctx, owner.ID, task.ID, 1, 0)
	if err != nil || after.Task.Attempt != 1 || after.Task.Status != coretask.StatusFailed || after.Task.EndMessageID != cancelled.Task.EndMessageID ||
		len(after.Steps) != 2 || after.Steps[0].Status != "failed" || after.Steps[1].Status != "pending" {
		t.Fatalf("late confirmation altered the original result: %+v (%v)", after, err)
	}
	var receipts int
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM messages WHERE task_id=? AND category='progress'`, task.ID).Scan(&receipts); err != nil || receipts != 1 {
		t.Fatalf("expected exactly one confirmation terminal notice: %d (%v)", receipts, err)
	}
}

func TestIntegrationI95ContractCommittedBatchRemainsReplayableWhenItsFirstResponseCannotBeRead(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, _, sessionSvc, mux, gate := i95ContractCancellationSite(t, false)
	release := sync.OnceFunc(func() { close(gate.resume) })
	defer release()
	owner, err := sessionSvc.Create(ctx, "main", "Restore the missing batch acknowledgement")
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/sessions/" + owner.ID + "/tasks"
	const body = `{"mode":"plan","clientMutationId":"persisted-ack","tasks":[{"title":"Confirm stored totals"}]}`
	submit := func(reqCtx context.Context) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(reqCtx, "POST", base, strings.NewReader(body)))
		return rec
	}
	response := make(chan *httptest.ResponseRecorder, 1)
	go func() { response <- submit(context.WithValue(ctx, i95AfterTaskCommitKey{}, true)) }()
	select {
	case <-gate.started:
	case <-ctx.Done():
		t.Fatal("batch did not reach its durable receipt before responding")
	}
	var batchID, messageID, taskID string
	if err := db.QueryRow(ctx, `SELECT b.id,b.message_id,t.id FROM task_batches b JOIN tasks t ON t.batch_id=b.id
		WHERE b.session_id=? AND b.client_mutation_id='persisted-ack'`, owner.ID).Scan(&batchID, &messageID, &taskID); err != nil {
		t.Fatal(err)
	}
	rename := func(statement string) {
		t.Helper()
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, statement)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	rename("ALTER TABLE tasks RENAME TO temporarily_unreadable_batch_response")
	release()
	select {
	case first := <-response:
		var data map[string]any
		if err := json.Unmarshal(first.Body.Bytes(), &data); err != nil || first.Code != 500 || data["batchId"] != nil || data["tasks"] != nil {
			t.Fatalf("unreadable first result returned partial state: %d %s (%v)", first.Code, first.Body, err)
		}
	case <-ctx.Done():
		t.Fatal("initial batch response did not finish")
	}
	rename("ALTER TABLE temporarily_unreadable_batch_response RENAME TO tasks")
	repeated := submit(ctx)
	var recovered coretask.BatchCreateResult
	if err := json.Unmarshal(repeated.Body.Bytes(), &recovered); err != nil || repeated.Code != 201 || !recovered.Idempotent ||
		recovered.BatchID != batchID || recovered.MessageID != messageID || len(recovered.Tasks) != 1 || recovered.Tasks[0].ID != taskID {
		t.Fatalf("same browser request received a different batch: %d %s (%v)", repeated.Code, repeated.Body, err)
	}
	var notices int
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?`, eventlog.TypeMessageCreated, messageID).Scan(&notices); err != nil || notices != 1 {
		t.Fatalf("batch acknowledgement was published %d times (%v)", notices, err)
	}
}

func TestIntegrationI95ContractCommittedCancellationCanBeReadBackAfterAcknowledgementLoss(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, worker, sessionSvc, mux, _ := i95ContractCancellationSite(t, false)
	owner, err := sessionSvc.Create(ctx, "main", "Restore a missing cancellation acknowledgement")
	if err != nil {
		t.Fatal(err)
	}
	post := func(reqCtx context.Context, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(reqCtx, "POST", path, strings.NewReader(body)))
		return rec
	}
	base := "/api/sessions/" + owner.ID + "/tasks"
	initial := post(ctx, base, `{"tasks":[{"title":"Cancel the approved review"}]}`)
	var batch coretask.BatchCreateResult
	if err := json.Unmarshal(initial.Body.Bytes(), &batch); err != nil || initial.Code != 201 || len(batch.Tasks) != 1 {
		t.Fatalf("creation returned %d %s (%v)", initial.Code, initial.Body, err)
	}
	item := batch.Tasks[0]
	path := base + "/" + item.ID + "/cancel"
	underlying, ok := worker.events.(interface {
		Append(context.Context, string, any) (eventlog.Event, error)
		AppendWith(context.Context, []eventlog.Entry, func(*sql.Tx) error) ([]eventlog.Event, error)
		AppendPrepared(context.Context, func(*sql.Tx) ([]eventlog.Entry, error)) ([]eventlog.Event, error)
	})
	if !ok {
		t.Fatal("task module event logger does not support prepared transactions")
	}
	preparedGate := &i95PreparedCommitGate{base: underlying, started: make(chan struct{}), resume: make(chan struct{})}
	worker.events = preparedGate
	response := make(chan *httptest.ResponseRecorder, 1)
	go func() { response <- post(context.WithValue(ctx, i95AfterTaskCommitKey{}, true), path, "") }()
	select {
	case <-preparedGate.started:
	case <-ctx.Done():
		t.Fatal("cancellation did not commit before its response")
	}
	var resultingMessage string
	if err := db.QueryRow(ctx, "SELECT end_message_id FROM tasks WHERE id=? AND status='cancelled'", item.ID).Scan(&resultingMessage); err != nil || resultingMessage == "" {
		t.Fatalf("no durable cancellation: %q (%v)", resultingMessage, err)
	}
	close(preparedGate.resume)
	select {
	case initial := <-response:
		var first struct {
			Task    coretask.Task
			Changed bool
		}
		if err := json.Unmarshal(initial.Body.Bytes(), &first); err != nil || initial.Code != 200 || !first.Changed || first.Task.EndMessageID != resultingMessage {
			t.Fatalf("committed cancellation response lost its durable receipt: %d %s (%v)", initial.Code, initial.Body, err)
		}
	case <-ctx.Done():
		t.Fatal("cancellation response did not return")
	}
	// The caller may have lost the first acknowledgement after commit. Retrying
	// the same cancellation must recover the original receipt without a duplicate.
	repeated := post(ctx, path, "")
	var visible struct {
		Task      coretask.Task
		Cancelled []string
		Changed   bool
	}
	if err := json.Unmarshal(repeated.Body.Bytes(), &visible); err != nil || repeated.Code != 200 || visible.Changed || len(visible.Cancelled) != 0 ||
		visible.Task.ID != item.ID || visible.Task.Status != coretask.StatusCancelled || visible.Task.EndMessageID != resultingMessage {
		t.Fatalf("retry did not return the original terminal task: %d %s (%v)", repeated.Code, repeated.Body, err)
	}
	var messages int
	if err := db.QueryRow(ctx, "SELECT COUNT(*) FROM messages WHERE task_id=? AND category='progress'", item.ID).Scan(&messages); err != nil || messages != 1 {
		t.Fatalf("cancellation replay created %d notices (%v)", messages, err)
	}
}

func TestIntegrationI95ContractConcurrentTaskRetryPreservesOneNewAttempt(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, _, sessionSvc, mux, gate := i95ContractCancellationSite(t, false)
	release := sync.OnceFunc(func() { close(gate.resume) })
	defer release()
	owner, err := sessionSvc.Create(ctx, "main", "Continue a canceled report")
	if err != nil {
		t.Fatal(err)
	}
	post := func(reqCtx context.Context, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(reqCtx, "POST", path, strings.NewReader(body)))
		return rec
	}
	base := "/api/sessions/" + owner.ID + "/tasks"
	created := post(ctx, base, `{"tasks":[{"title":"Review corrected validation"}]}`)
	var batch coretask.BatchCreateResult
	if err := json.Unmarshal(created.Body.Bytes(), &batch); err != nil || created.Code != 201 || len(batch.Tasks) != 1 {
		t.Fatalf("creation returned %d %s (%v)", created.Code, created.Body, err)
	}
	taskID := batch.Tasks[0].ID
	path := base + "/" + taskID
	if stopped := post(ctx, path+"/cancel", ""); stopped.Code != 200 {
		t.Fatalf("cancellation returned %d: %s", stopped.Code, stopped.Body)
	}
	waiting := make(chan *httptest.ResponseRecorder, 1)
	go func() { waiting <- post(context.WithValue(ctx, i95BeforeTaskCommitKey{}, true), path+"/retry", "") }()
	select {
	case <-gate.started:
	case <-ctx.Done():
		t.Fatal("first retry did not reach the original attempt reservation")
	}
	other := post(ctx, path+"/retry", "")
	var result struct {
		Task    coretask.Task
		Attempt int
	}
	if err := json.Unmarshal(other.Body.Bytes(), &result); err != nil || other.Code != 200 || result.Attempt != 2 || result.Task.ID != taskID || result.Task.Status != coretask.StatusQueued {
		t.Fatalf("other browser did not create exactly one new attempt: %d %s (%v)", other.Code, other.Body, err)
	}
	release()
	select {
	case refused := <-waiting:
		var data map[string]any
		if err := json.Unmarshal(refused.Body.Bytes(), &data); err != nil || refused.Code != 409 || data["code"] != "task_state_conflict" {
			t.Fatalf("stale retry produced an unexpected result: %d %s (%v)", refused.Code, refused.Body, err)
		}
	case <-ctx.Done():
		t.Fatal("first retry did not finish")
	}
	var attempt, receipts int
	var status string
	if err := db.QueryRow(ctx, `SELECT attempt,status,(SELECT COUNT(*) FROM messages WHERE task_id=? AND category='progress') FROM tasks WHERE id=?`,
		taskID, taskID).Scan(&attempt, &status, &receipts); err != nil || attempt != 2 || status != coretask.StatusQueued || receipts != 1 {
		t.Fatalf("concurrent retries changed the persisted attempt or prior cancellation: %d %s notices=%d (%v)", attempt, status, receipts, err)
	}
}

func TestIntegrationI95ContractCommittedConfirmationRemainsReadableAfterLegacyMirrorFault(t *testing.T) {
	for _, fixture := range []string{"task snapshot", "old step JSON", "step rows"} {
		t.Run(fixture, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			db, worker, sessionSvc, mux, gate := i95ContractCancellationSite(t, false)
			release := sync.OnceFunc(func() { close(gate.resume) })
			defer release()
			owner, err := sessionSvc.Create(ctx, "main", "Read the original decision receipt")
			if err != nil {
				t.Fatal(err)
			}
			post := func(reqCtx context.Context, path, raw string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				req := httptest.NewRequestWithContext(reqCtx, "POST", path, strings.NewReader(raw))
				req.RemoteAddr = "127.0.0.1:50000"
				mux.ServeHTTP(rec, req)
				return rec
			}
			base := "/api/sessions/" + owner.ID + "/tasks"
			started := post(ctx, base, `{"mode":"plan","tasks":[{"title":"Cancel one outdated review","steps":["Open receipt"]}]}`)
			var batch coretask.BatchCreateResult
			if err := json.Unmarshal(started.Body.Bytes(), &batch); err != nil || started.Code != 201 || len(batch.Tasks) != 1 {
				t.Fatalf("task creation returned %d %s (%v)", started.Code, started.Body, err)
			}
			item := batch.Tasks[0]
			exec := func(query string, args ...any) {
				t.Helper()
				if err := db.Write(ctx, func(tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, query, args...)
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			exec("UPDATE tasks SET status='running',waiting_reason='confirmation' WHERE id=?", item.ID)
			exec("UPDATE task_steps SET status='running' WHERE task_id=?", item.ID)
			path := base + "/" + item.ID + "/confirmation"
			reply := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				reply <- post(context.WithValue(ctx, i95AfterTaskCommitKey{}, true), path, `{"decision":"cancel"}`)
			}()
			select {
			case <-gate.started:
			case <-ctx.Done():
				t.Fatal("operator decision did not reach the durability point")
			}
			var messageID, originalSnapshot string
			if err := db.QueryRow(ctx, "SELECT end_message_id,steps FROM tasks WHERE id=? AND status='failed'", item.ID).Scan(&messageID, &originalSnapshot); err != nil || messageID == "" {
				t.Fatalf("no primary decision or receipt: %q (%v)", messageID, err)
			}
			restore := func() {}
			switch fixture {
			case "task snapshot":
				exec("ALTER TABLE tasks RENAME TO unavailable_legacy_task_snapshot")
				restore = func() { exec("ALTER TABLE unavailable_legacy_task_snapshot RENAME TO tasks") }
			case "old step JSON":
				exec("UPDATE tasks SET steps='unreadable legacy step blob' WHERE id=?", item.ID)
				restore = func() { exec("UPDATE tasks SET steps=? WHERE id=?", originalSnapshot, item.ID) }
			case "step rows":
				exec("ALTER TABLE task_steps RENAME TO unavailable_legacy_steps")
				restore = func() { exec("ALTER TABLE unavailable_legacy_steps RENAME TO task_steps") }
			}
			release()
			select {
			case final := <-reply:
				var response struct{ Task coretask.Task }
				if err := json.Unmarshal(final.Body.Bytes(), &response); err != nil || final.Code != 200 || response.Task.ID != item.ID ||
					response.Task.EndMessageID != messageID || response.Task.Outcome != "cancelled_by_user" {
					t.Fatalf("legacy compatibility read changed the committed outcome: %d %s (%v)", final.Code, final.Body, err)
				}
			case <-ctx.Done():
				t.Fatal("confirmation did not finish after legacy recovery fault")
			}
			restore()
			final, err := worker.ConvTaskDetail(ctx, owner.ID, item.ID, 1, 0)
			if err != nil || final.Task.EndMessageID != messageID || len(final.Steps) != 1 || final.Steps[0].ID != item.Steps[0].ID || final.Steps[0].Status != "failed" {
				t.Fatalf("restored task did not still have its committed primary step: %+v (%v)", final, err)
			}
			var notices int
			if err := db.QueryRow(ctx, "SELECT COUNT(*) FROM messages WHERE id=? AND task_id=? AND category='progress'", messageID, item.ID).Scan(&notices); err != nil || notices != 1 {
				t.Fatalf("committed decision yielded %d receipts (%v)", notices, err)
			}
		})
	}
}
