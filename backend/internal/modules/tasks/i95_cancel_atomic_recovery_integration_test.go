package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

type i95AppendPreparedFlushFailure struct {
	base interface {
		Append(context.Context, string, any) (eventlog.Event, error)
		AppendWith(context.Context, []eventlog.Entry, func(*sql.Tx) error) ([]eventlog.Event, error)
		AppendPrepared(context.Context, func(*sql.Tx) ([]eventlog.Entry, error)) ([]eventlog.Event, error)
	}
}

func (e *i95AppendPreparedFlushFailure) Append(ctx context.Context, kind string, payload any) (eventlog.Event, error) {
	return e.base.Append(ctx, kind, payload)
}

func (e *i95AppendPreparedFlushFailure) AppendWith(ctx context.Context, entries []eventlog.Entry, change func(*sql.Tx) error) ([]eventlog.Event, error) {
	return e.base.AppendWith(ctx, entries, change)
}

func (e *i95AppendPreparedFlushFailure) AppendPrepared(ctx context.Context, prepare func(*sql.Tx) ([]eventlog.Entry, error)) ([]eventlog.Event, error) {
	events, err := e.base.AppendPrepared(ctx, prepare)
	if err != nil || len(events) == 0 {
		return events, err
	}
	return events, errors.New("injected post-commit event checkpoint loss")
}

func TestIntegrationCancellationRecoversAfterRealSQLiteFenceWriteFailures(t *testing.T) {
	for _, failure := range []struct {
		name      string
		createSQL string
		dropSQL   string
	}{
		{
			name:      "terminal task row write",
			createSQL: `CREATE TRIGGER reject_cancelled_task BEFORE UPDATE ON tasks WHEN NEW.status='cancelled' BEGIN SELECT RAISE(ABORT,'cancel row unavailable'); END`,
			dropSQL:   `DROP TRIGGER reject_cancelled_task`,
		},
		{
			name:      "end receipt write",
			createSQL: `CREATE TRIGGER reject_cancel_receipt BEFORE INSERT ON messages WHEN NEW.category='progress' AND NEW.task_id IS NOT NULL BEGIN SELECT RAISE(ABORT,'cancel receipt unavailable'); END`,
			dropSQL:   `DROP TRIGGER reject_cancel_receipt`,
		},
		{
			name:      "ordered event append",
			createSQL: `CREATE TRIGGER reject_cancel_event BEFORE INSERT ON events WHEN NEW.type='task.updated' AND json_extract(NEW.payload,'$.status')='cancelled' BEGIN SELECT RAISE(ABORT,'cancel event unavailable'); END`,
			dropSQL:   `DROP TRIGGER reject_cancel_event`,
		},
		{
			name:      "executor configuration read",
			createSQL: `ALTER TABLE specs RENAME TO temporarily_unavailable_specs`,
			dropSQL:   `ALTER TABLE temporarily_unavailable_specs RENAME TO specs`,
		},
	} {
		t.Run(failure.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			db, _, sessions, mux, _ := i95ContractCancellationSite(t, false)
			owner, err := sessions.Create(ctx, "main", "Recover task cancellation after storage failure")
			if err != nil {
				t.Fatal(err)
			}
			request := func(method, path, body string) *httptest.ResponseRecorder {
				recorder := httptest.NewRecorder()
				incoming := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
				incoming.RemoteAddr = "127.0.0.1:0"
				mux.ServeHTTP(recorder, incoming)
				return recorder
			}
			base := "/api/sessions/" + owner.ID + "/tasks"
			created := request(http.MethodPost, base, `{"tasks":[{"title":"Retry durable cancellation"}]}`)
			var batch coretask.BatchCreateResult
			if err := json.Unmarshal(created.Body.Bytes(), &batch); err != nil || created.Code != http.StatusCreated || len(batch.Tasks) != 1 {
				t.Fatalf("create task: %d %s (%v)", created.Code, created.Body, err)
			}
			task := batch.Tasks[0]
			if err := db.Write(ctx, func(tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, failure.createSQL)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			failed := request(http.MethodPost, base+"/"+task.ID+"/cancel", "")
			if failed.Code != http.StatusInternalServerError || strings.Contains(failed.Body.String(), "cancel row unavailable") ||
				strings.Contains(failed.Body.String(), "cancel receipt unavailable") || strings.Contains(failed.Body.String(), "cancel event unavailable") ||
				strings.Contains(failed.Body.String(), "no such table") {
				t.Fatalf("storage failure was not returned as a safe retryable error: %d %s", failed.Code, failed.Body)
			}
			var status, endID string
			var receipts, cancellationEvents int
			if err := db.QueryRow(ctx, "SELECT status,end_message_id FROM tasks WHERE id=?", task.ID).Scan(&status, &endID); err != nil ||
				status != coretask.StatusQueued || endID != "" {
				t.Fatalf("failed cancellation published a partial terminal row: %q %q (%v)", status, endID, err)
			}
			if err := db.QueryRow(ctx, `SELECT count(*) FROM messages WHERE task_id=? AND category='progress'`, task.ID).Scan(&receipts); err != nil || receipts != 0 {
				t.Fatalf("failed cancellation left %d end receipts (%v)", receipts, err)
			}
			if err := db.QueryRow(ctx, `SELECT count(*) FROM events WHERE type='task.updated' AND json_extract(payload,'$.id')=? AND json_extract(payload,'$.status')='cancelled'`, task.ID).Scan(&cancellationEvents); err != nil || cancellationEvents != 0 {
				t.Fatalf("failed cancellation published %d cancellation events (%v)", cancellationEvents, err)
			}
			if err := db.Write(ctx, func(tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, failure.dropSQL)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			retried := request(http.MethodPost, base+"/"+task.ID+"/cancel", "")
			var result struct {
				Task    coretask.Task
				Changed bool
			}
			if err := json.Unmarshal(retried.Body.Bytes(), &result); err != nil || retried.Code != http.StatusOK || !result.Changed ||
				result.Task.Status != coretask.StatusCancelled || result.Task.EndMessageID == "" {
				t.Fatalf("cancel retry did not commit after storage repair: %d %+v %s (%v)", retried.Code, result, retried.Body, err)
			}
			repeated := request(http.MethodPost, base+"/"+task.ID+"/cancel", "")
			var repeat struct {
				Task    coretask.Task
				Changed bool
			}
			if err := json.Unmarshal(repeated.Body.Bytes(), &repeat); err != nil || repeated.Code != http.StatusOK || repeat.Changed ||
				repeat.Task.EndMessageID != result.Task.EndMessageID {
				t.Fatalf("idempotent cancel changed the recovered receipt: %d %+v %s (%v)", repeated.Code, repeat, repeated.Body, err)
			}
			if err := db.QueryRow(ctx, `SELECT count(*) FROM messages WHERE task_id=? AND id=? AND category='progress'`, task.ID, result.Task.EndMessageID).Scan(&receipts); err != nil || receipts != 1 {
				t.Fatalf("recovery left %d copies of the terminal receipt (%v)", receipts, err)
			}
		})
	}
}

func TestIntegrationCancellationKeepsCommittedReceiptAfterEventCheckpointFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, worker, sessions, mux, _ := i95ContractCancellationSite(t, false)
	owner, err := sessions.Create(ctx, "main", "Recover a committed cancellation acknowledgement")
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		incoming := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		incoming.RemoteAddr = "127.0.0.1:0"
		mux.ServeHTTP(recorder, incoming)
		return recorder
	}
	base := "/api/sessions/" + owner.ID + "/tasks"
	created := request(http.MethodPost, base, `{"tasks":[{"title":"Persist cancellation before checkpoint"}]}`)
	var batch coretask.BatchCreateResult
	if err := json.Unmarshal(created.Body.Bytes(), &batch); err != nil || created.Code != http.StatusCreated || len(batch.Tasks) != 1 {
		t.Fatalf("create task: %d %s (%v)", created.Code, created.Body, err)
	}
	underlying, ok := worker.events.(interface {
		Append(context.Context, string, any) (eventlog.Event, error)
		AppendWith(context.Context, []eventlog.Entry, func(*sql.Tx) error) ([]eventlog.Event, error)
		AppendPrepared(context.Context, func(*sql.Tx) ([]eventlog.Entry, error)) ([]eventlog.Event, error)
	})
	if !ok {
		t.Fatal("task module event logger does not support prepared transactions")
	}
	worker.events = &i95AppendPreparedFlushFailure{base: underlying}
	task := batch.Tasks[0]
	first := request(http.MethodPost, base+"/"+task.ID+"/cancel", "")
	var result struct {
		Task    coretask.Task
		Changed bool
	}
	if err := json.Unmarshal(first.Body.Bytes(), &result); err != nil || first.Code != http.StatusOK || !result.Changed ||
		result.Task.Status != coretask.StatusCancelled || result.Task.EndMessageID == "" {
		t.Fatalf("committed cancellation was lost after event flush failure: %d %+v %s (%v)", first.Code, result, first.Body, err)
	}
	var status, endID string
	var receiptCount, messageEventCount int
	if err := db.QueryRow(ctx, "SELECT status,end_message_id FROM tasks WHERE id=?", task.ID).Scan(&status, &endID); err != nil ||
		status != coretask.StatusCancelled || endID != result.Task.EndMessageID {
		t.Fatalf("checkpoint failure changed the committed cancellation: %q %q (%v)", status, endID, err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM messages WHERE id=? AND task_id=? AND category='progress'`, endID, task.ID).Scan(&receiptCount); err != nil || receiptCount != 1 {
		t.Fatalf("checkpoint failure persisted %d copies of the end receipt (%v)", receiptCount, err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM events WHERE type='message.created' AND json_extract(payload,'$.id')=?`, endID).Scan(&messageEventCount); err != nil || messageEventCount != 1 {
		t.Fatalf("checkpoint failure persisted %d receipt events (%v)", messageEventCount, err)
	}
	repeated := request(http.MethodPost, base+"/"+task.ID+"/cancel", "")
	var replay struct {
		Task    coretask.Task
		Changed bool
	}
	if err := json.Unmarshal(repeated.Body.Bytes(), &replay); err != nil || repeated.Code != http.StatusOK || replay.Changed || replay.Task.EndMessageID != endID {
		t.Fatalf("retry after checkpoint failure changed the receipt: %d %+v %s (%v)", repeated.Code, replay, repeated.Body, err)
	}
}

func TestIntegrationChainCancellationRecoversAfterDownstreamWriteFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, _, sessions, mux, _ := i95ContractCancellationSite(t, false)
	owner, err := sessions.Create(ctx, "main", "Recover interrupted dependent after storage failure")
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		incoming := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		incoming.RemoteAddr = "127.0.0.1:0"
		mux.ServeHTTP(recorder, incoming)
		return recorder
	}
	base := "/api/sessions/" + owner.ID + "/tasks"
	missing := request(http.MethodPost, base+"/missing-task/cancel", "")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("unknown task cancellation = %d %s", missing.Code, missing.Body)
	}
	created := request(http.MethodPost, base, `{"tasks":[{"key":"source","title":"Cancel the source"},{"key":"dependent","title":"Stop its dependent","dependsOn":["source"]}]}`)
	var batch coretask.BatchCreateResult
	if err := json.Unmarshal(created.Body.Bytes(), &batch); err != nil || created.Code != http.StatusCreated || len(batch.Tasks) != 2 {
		t.Fatalf("create dependent tasks: %d %s (%v)", created.Code, created.Body, err)
	}
	source, dependent := batch.Tasks[0], batch.Tasks[1]
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE tasks SET status='running',waiting_reason='' WHERE id IN (?,?)`, source.ID, dependent.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER reject_interrupted_task BEFORE UPDATE ON tasks WHEN NEW.status='interrupted' BEGIN SELECT RAISE(ABORT,'dependent state unavailable'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	failed := request(http.MethodPost, base+"/"+source.ID+"/cancel?scope=chain", "")
	if failed.Code != http.StatusInternalServerError || strings.Contains(failed.Body.String(), "dependent state unavailable") {
		t.Fatalf("downstream write failure was not reported safely: %d %s", failed.Code, failed.Body)
	}
	var sourceStatus, dependentStatus string
	if err := db.QueryRow(ctx, "SELECT status FROM tasks WHERE id=?", source.ID).Scan(&sourceStatus); err != nil || sourceStatus != coretask.StatusCancelled {
		t.Fatalf("completed source cancellation was not durable: %q (%v)", sourceStatus, err)
	}
	if err := db.QueryRow(ctx, "SELECT status FROM tasks WHERE id=?", dependent.ID).Scan(&dependentStatus); err != nil || dependentStatus != coretask.StatusRunning {
		t.Fatalf("failed downstream transaction partially changed the dependent: %q (%v)", dependentStatus, err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DROP TRIGGER reject_interrupted_task`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	recovered := request(http.MethodPost, base+"/"+dependent.ID+"/cancel", "")
	var result struct {
		Task    coretask.Task
		Changed bool
	}
	if err := json.Unmarshal(recovered.Body.Bytes(), &result); err != nil || recovered.Code != http.StatusOK || !result.Changed ||
		result.Task.Status != coretask.StatusCancelled || result.Task.EndMessageID == "" {
		t.Fatalf("dependent did not recover through the normal self-cancel action: %d %+v %s (%v)", recovered.Code, result, recovered.Body, err)
	}
	var receipts int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM messages WHERE task_id IN (?,?) AND category='progress'`, source.ID, dependent.ID).Scan(&receipts); err != nil || receipts != 2 {
		t.Fatalf("partial chain failure or recovery produced %d task end receipts (%v)", receipts, err)
	}
}
