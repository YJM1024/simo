package sessions

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	corespec "simo/internal/core/spec"
	"simo/internal/core/store"
	"simo/internal/platform/sqlite"
)

func TestIntegrationSpecMutationsCommitWithRegisteredVersionedAudit(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "spec-audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := store.New(db)
	journal := eventlog.New(st)
	t.Cleanup(journal.Close)
	m := New(st, slog.New(slog.DiscardHandler), Options{Events: journal, Debug: true})
	if err := db.Migrate(ctx, "core/eventlog", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	session, err := m.Create(ctx, DefaultSessionID, "核对规格审计")
	if err != nil {
		t.Fatal(err)
	}
	frames, unsubscribe := journal.Subscribe(ctx)
	defer unsubscribe()
	mux := http.NewServeMux()
	m.Register(mux)
	request := func(operation, fields string, status int) *httptest.ResponseRecorder {
		t.Helper()
		body := `{"sessionId":"` + session.ID + `",` + fields + `}`
		req := httptest.NewRequest(http.MethodPost, "/api/debug/spec/"+operation, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s = %d / %s, want %d", operation, rec.Code, rec.Body, status)
		}
		return rec
	}
	write := func(statement string) {
		t.Helper()
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, statement)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	assertDraft := func() {
		t.Helper()
		spec, err := m.GetBySession(ctx, session.ID)
		if err != nil || spec.Status != corespec.StatusDraft || spec.Version != 1 {
			t.Fatalf("spec left its original state: %+v / %v", spec, err)
		}
	}
	assertQuiet := func() {
		t.Helper()
		assertDraft()
		events, err := journal.Replay(ctx, 0)
		var transitions int
		scanErr := db.QueryRow(ctx, `SELECT count(*) FROM spec_transitions WHERE session_id = ?`, session.ID).Scan(&transitions)
		if err != nil || len(events) != 0 || scanErr != nil || transitions != 0 {
			t.Fatalf("rollback leaked events %v / %v and transitions %d / %v", events, err, transitions, scanErr)
		}
		select {
		case frame := <-frames:
			t.Fatalf("rollback published %+v", frame)
		default:
		}
	}
	write(`CREATE TRIGGER pause_spec_update BEFORE UPDATE OF status ON specs BEGIN SELECT RAISE(IGNORE); END`)
	conflict := request("transition", `"to":"confirmed"`, http.StatusConflict)
	if !strings.Contains(conflict.Body.String(), `"code":"spec_version_conflict"`) {
		t.Fatalf("stale revision response = %s", conflict.Body)
	}
	assertQuiet()
	write(`DROP TRIGGER pause_spec_update`)
	write(`CREATE TRIGGER pause_spec_audit BEFORE INSERT ON events BEGIN SELECT RAISE(ABORT, 'audit fixture unavailable'); END`)
	request("transition", `"to":"confirmed"`, http.StatusBadRequest)
	assertQuiet()
	write(`DROP TRIGGER pause_spec_audit`)

	request("transition", `"to":"verified","reason":"尚不可验收","actor":"owner"`, http.StatusConflict)
	assertDraft()
	request("transition", `"to":"confirmed","reason":"确认需求","actor":"owner"`, http.StatusOK)
	request("reopen", `"reason":"补充流水"`, http.StatusOK)
	request("executor", `"agentId":"simo"`, http.StatusOK)
	last, err := m.GetBySession(ctx, session.ID)
	if err != nil || last.Version != 4 || last.Status != corespec.StatusExecuting || last.ExecutorAgentID != corespec.ExecutorSimo {
		t.Fatalf("committed spec = %+v / %v", last, err)
	}
	events, err := journal.Replay(ctx, 0)
	if err != nil || len(events) != 4 {
		t.Fatalf("audit has %d entries / %v", len(events), err)
	}
	for i, want := range []struct {
		typ     string
		payload map[string]any
	}{
		{eventlog.TypeSpecTransitionRejected, map[string]any{"version": 1.0, "from": "draft", "to": "verified", "actor": "owner"}},
		{eventlog.TypeSpecStateChanged, map[string]any{"version": 2.0, "from": "draft", "to": "confirmed", "reason": "确认需求"}},
		{eventlog.TypeSpecReopened, map[string]any{"oldVersion": 2.0, "newVersion": 3.0, "from": "confirmed", "to": "executing", "actor": "user"}},
		{eventlog.TypeSpecUpdated, map[string]any{"version": 4.0, "executorAgentId": corespec.ExecutorSimo}},
	} {
		ev := events[i]
		var payload map[string]any
		if err := json.Unmarshal(ev.Payload, &payload); err != nil || ev.Type != want.typ || payload["sessionId"] != session.ID || payload["specId"] != last.ID {
			t.Fatalf("unexpected audit identity or type: %+v / %v", ev, err)
		}
		for key, value := range want.payload {
			if payload[key] != value {
				t.Errorf("audit %s field %s = %v, want %v", ev.Type, key, payload[key], value)
			}
		}
		select {
		case frame := <-frames:
			if frame.ID != ev.ID || frame.Type != ev.Type {
				t.Fatalf("subscriber received %+v, journal replay has %+v", frame, ev)
			}
		default:
			t.Fatalf("committed audit %d was not published", ev.ID)
		}
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, executor := range []string{corespec.ExecutorTaskNPC, corespec.ExecutorSimo} {
		go func() {
			<-start
			_, err := m.SetExecutorAgent(ctx, session.ID, executor)
			results <- err
		}()
	}
	close(start)
	accepted := 0
	for range 2 {
		err := <-results
		if err == nil {
			accepted++
		} else if !errors.Is(err, ErrSpecVersionConflict) {
			t.Fatalf("concurrent executor receipt = %v", err)
		}
	}
	latest, err := m.GetBySession(ctx, session.ID)
	if accepted < 1 || err != nil || latest.Version != last.Version+accepted {
		t.Fatalf("accepted %d concurrent edits, final version %d / %v", accepted, latest.Version, err)
	}
	newEvents, err := journal.Replay(ctx, events[len(events)-1].ID)
	if err != nil || len(newEvents) != accepted {
		t.Fatalf("accepted %d edits with audit %v / %v", accepted, newEvents, err)
	}
	for i, ev := range newEvents {
		var record struct {
			Version int `json:"version"`
		}
		if err := json.Unmarshal(ev.Payload, &record); err != nil || ev.Type != eventlog.TypeSpecUpdated || record.Version != last.Version+i+1 {
			t.Fatalf("concurrent audit reused or skipped a revision: %+v / %v", ev, err)
		}
	}
}
