package sessions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"simo/internal/core/eventlog"
	corespec "simo/internal/core/spec"
	"simo/internal/core/store"
	coretask "simo/internal/core/task"
	"simo/internal/platform/sqlite"
)

type specDebugWire struct {
	OK         bool                  `json:"ok"`
	Spec       corespec.Spec         `json:"spec"`
	CanArchive corespec.ArchiveCheck `json:"canArchive"`
}

func TestUnitSpecDebugTransitionsPersistVersionedHistoryAndUpdateExecutor(t *testing.T) {
	// The auxiliary event sink is deliberately unavailable. A successful Spec
	// change still needs to return the committed version and preserve its history.
	events := eventlog.New(store.New(new(sqlite.DB)))
	defer events.Close()
	f := newSessionUnit(t, Options{Debug: true, Events: events})
	_, child := rootAndChild()
	spec := specFromSession(child)
	f.missingSpec(child.ID)
	f.find(child.ID, child)
	f.mock.ExpectBegin()
	f.insertSpec(child.ID, child.CreatedAt).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	for i, to := range []string{corespec.StatusConfirmed, corespec.StatusPlanning, corespec.StatusExecuting, corespec.StatusVerifying, corespec.StatusVerified} {
		actor := "owner"
		actorJSON := `,"actor":"owner"`
		if i == 0 {
			actor = "system"
			actorJSON = ""
		}
		f.spec(spec, `[]`, `[]`, `[]`)
		f.mock.ExpectBegin()
		f.exec("UPDATE specs SET status = ?, version = ?, state_reason = ?, updated_at = ?", to, spec.Version+1, "提交验收", sqlmock.AnyArg(), child.ID).WillReturnResult(sqlmock.NewResult(0, 1))
		f.exec("INSERT OR IGNORE INTO spec_transitions(", sqlmock.AnyArg(), spec.ID, child.ID, spec.Status, to, spec.Version+1, "提交验收", actor, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
		f.mock.ExpectCommit()
		spec.Status = to
		spec.StateReason = "提交验收"
		spec.Version++
		f.spec(spec, `[]`, `[]`, `[]`)
		body := `{"sessionId":" child ","to":" ` + to + ` ","reason":"提交验收"` + actorJSON + `}`
		got := sol30Decode[specDebugWire](t, f.request(t, "POST", "/api/debug/spec/transition", body, ""), 200)
		if !got.OK || got.Spec.Version != spec.Version || got.Spec.Status != to || got.Spec.SessionID != child.ID || got.Spec.StateReason != spec.StateReason {
			t.Fatalf("spec transition version or history mismatch: %+v", got)
		}
	}
	f.spec(spec, `[]`, `[]`, `[]`)
	f.mock.ExpectBegin()
	f.exec("reopened_count = reopened_count + 1, updated_at = ? WHERE session_id = ?", corespec.StatusExecuting, spec.Version+1, "补充新流水", sqlmock.AnyArg(), child.ID).WillReturnResult(sqlmock.NewResult(0, 1))
	f.exec("INSERT OR IGNORE INTO spec_transitions(", sqlmock.AnyArg(), spec.ID, child.ID, corespec.StatusVerified, corespec.StatusExecuting, spec.Version+1, "补充新流水", "user", sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	spec.Version++
	spec.Status = corespec.StatusExecuting
	spec.StateReason = "补充新流水"
	spec.ReopenedCount = 1
	f.spec(spec, `[]`, `[]`, `[]`)
	reopened := sol30Decode[specDebugWire](t, f.request(t, "POST", "/api/debug/spec/reopen", `{"sessionId":"child","reason":"补充新流水"}`, ""), 200)
	if !reopened.OK || reopened.Spec.Status != corespec.StatusExecuting || reopened.Spec.ReopenedCount != 1 || reopened.Spec.Version != spec.Version || reopened.Spec.StateReason != spec.StateReason {
		t.Fatalf("reopen did not return persisted status: %+v", reopened)
	}
	for _, executor := range []struct{ input, normalized string }{{" simo ", corespec.ExecutorSimo}, {"task-npc", corespec.ExecutorTaskNPC}} {
		f.spec(spec, `[]`, `[]`, `[]`)
		f.mock.ExpectBegin()
		f.exec("UPDATE specs SET executor_agent_id = ?, version = version + 1, updated_at = ?", executor.normalized, sqlmock.AnyArg(), child.ID).WillReturnResult(sqlmock.NewResult(0, 1))
		f.mock.ExpectCommit()
		spec.ExecutorAgentID = executor.normalized
		spec.Version++
		f.spec(spec, `[]`, `[]`, `[]`)
		got := sol30Decode[specDebugWire](t, f.request(t, "POST", "/api/debug/spec/executor", `{"sessionId":"child","agentId":"`+executor.input+`"}`, ""), 200)
		if !got.OK || got.Spec.ExecutorAgentID != executor.normalized || got.Spec.Version != spec.Version || got.Spec.Status != corespec.StatusExecuting {
			t.Fatalf("executor alias changed status or attached to wrong spec: %+v", got)
		}
	}
}

func TestUnitSpecDebugRejectsInvalidTransitionsAndRollsBackIfAuditWriteFails(t *testing.T) {
	f := newSessionUnit(t, Options{Debug: true})
	spec := specFromSession(Session{ID: "child"})
	f.spec(spec, `[]`, `[]`, `[]`)
	bad := sol30Decode[sol30SessionError](t, f.request(t, "POST", "/api/debug/spec/transition", `{"sessionId":"child","to":"verified"}`, ""), 409)
	if bad.OK || bad.Code != "invalid_transition" || !strings.Contains(bad.Error, "draft -> verified") {
		t.Fatalf("illegal state transition was admitted: %+v", bad)
	}
	f.spec(spec, `[]`, `[]`, `[]`)
	bad = sol30Decode[sol30SessionError](t, f.request(t, "POST", "/api/debug/spec/reopen", `{"sessionId":"child"}`, ""), 400)
	if bad.OK || !strings.Contains(bad.Error, "draft 尚未开始") {
		t.Fatalf("unstarted spec was reopened: %+v", bad)
	}
	cause := errors.New("fixture rejected history write")
	f.spec(spec, `[]`, `[]`, `[]`)
	f.mock.ExpectBegin()
	f.exec("UPDATE specs SET status = ?, version = ?, state_reason = ?, updated_at = ?", "confirmed", 2, "待复核", sqlmock.AnyArg(), spec.SessionID).WillReturnResult(sqlmock.NewResult(0, 1))
	f.exec("INSERT OR IGNORE INTO spec_transitions(", sqlmock.AnyArg(), spec.ID, spec.SessionID, "draft", "confirmed", 2, "待复核", "user", sqlmock.AnyArg()).WillReturnError(cause)
	f.mock.ExpectRollback()
	if got, err := f.Transition(t.Context(), "child", "confirmed", "待复核", "user"); !errors.Is(err, cause) || got.ID != "" {
		t.Fatalf("history failure allowed partial transition: %+v / %v", got, err)
	}
	f.spec(spec, `[]`, `[]`, `[]`)
	f.mock.ExpectBegin()
	f.exec("UPDATE specs SET status = ?, version = ?, state_reason = ?, updated_at = ?", "confirmed", 2, "", sqlmock.AnyArg(), spec.SessionID).WillReturnError(cause)
	f.mock.ExpectRollback()
	bad = sol30Decode[sol30SessionError](t, f.request(t, "POST", "/api/debug/spec/transition", `{"sessionId":"child","to":"confirmed"}`, ""), 400)
	if bad.OK || !strings.Contains(bad.Error, cause.Error()) {
		t.Fatalf("local debug transition lost write failure: %+v", bad)
	}
	spec.Status = corespec.StatusVerified
	f.spec(spec, `[]`, `[]`, `[]`)
	f.mock.ExpectBegin()
	f.exec("reopened_count = reopened_count + 1, updated_at = ? WHERE session_id = ?", "executing", 2, "", sqlmock.AnyArg(), spec.SessionID).WillReturnError(cause)
	f.mock.ExpectRollback()
	if got, err := f.Reopen(t.Context(), spec.SessionID, "", ""); !errors.Is(err, cause) || got.ID != "" {
		t.Fatalf("reopen returned uncommitted state: %+v / %v", got, err)
	}
	f.spec(spec, `[]`, `[]`, `[]`)
	f.mock.ExpectBegin()
	f.exec("UPDATE specs SET executor_agent_id = ?, version = version + 1, updated_at = ?", corespec.ExecutorTaskNPC, sqlmock.AnyArg(), spec.SessionID).WillReturnError(cause)
	f.mock.ExpectRollback()
	if got, err := f.SetExecutorAgent(t.Context(), spec.SessionID, corespec.ExecutorTaskNPC); !errors.Is(err, cause) || got.ID != "" {
		t.Fatalf("failed executor update leaked uncommitted spec: %+v / %v", got, err)
	}
}

func TestUnitSpecDebugReadsArchiveEligibilityAndProtectsStorageError(t *testing.T) {
	f := newSessionUnit(t, Options{Debug: true})
	root, _ := rootAndChild()
	spec := specFromSession(root)
	spec.Goal = "限定归档范围"
	f.spec(spec, `["review"]`, `[]`, `[]`)
	f.spec(spec, `["review"]`, `[]`, `[]`)
	f.checkArchive(spec, `["review"]`, `[]`)
	got := sol30Decode[specDebugWire](t, f.request(t, "GET", "/api/debug/spec", "", ""), 200)
	if !got.OK || got.Spec.SessionID != root.ID || got.Spec.Goal != spec.Goal || got.CanArchive.Allowed || !slices.Equal(got.CanArchive.Blockers, []string{"missing evidence: review"}) {
		t.Fatalf("debug spec lost default scope or archive blockers: %+v", got)
	}
	f.missingSpec("lost")
	missing := sol30Decode[sol30SessionError](t, f.request(t, "GET", "/api/debug/specs?sessionId=+lost+", "", ""), 404)
	if missing.OK || missing.Error != "spec 不存在" {
		t.Fatalf("wrong missing-spec response: %+v", missing)
	}
	f.spec(spec, `[]`, `[]`, `[]`)
	f.spec(spec, `[]`, `[]`, `[]`)
	cause := errors.New("private readable error")
	f.query("FROM specs WHERE id = ?", spec.ID).WillReturnError(cause)
	bad := sol30Decode[sol30SessionError](t, f.request(t, "GET", "/api/debug/spec", "", ""), 500)
	if bad.OK || bad.Error != "canArchive 失败" {
		t.Fatalf("archive dependency failure exposed storage details: %+v", bad)
	}
}

func TestUnitSpecEnsureAndContextPreserveScopeAndSurfaceReadErrors(t *testing.T) {
	f := newSessionUnit(t, Options{})
	_, child := rootAndChild()
	spec := childSpec()
	spec.Goal, spec.Current, spec.Version = "校验子会话", "等待付款凭证", 9
	f.spec(spec, `["task:one","owner-approval"]`, `["task:one"]`, `["只读历史","保留电子回执"]`)
	ctx, err := f.ContextForTurn(t.Context(), child.ID)
	if err != nil || ctx != `[spec:internal]
sessionId=child  version=9  status=executing
goal: 校验子会话
current: 等待付款凭证
constraints:
- 只读历史
- 保留电子回执
acceptance: [task:one:evidenced, owner-approval:pending]
[/spec:internal]` {
		t.Fatalf("turn context lost its scope, constraints, or evidence: %q / %v", ctx, err)
	}
	f.spec(spec, `not valid JSON`, `null`, `[]`)
	compat, err := f.GetBySession(t.Context(), child.ID)
	if err != nil || compat.AcceptanceKeys == nil || compat.Evidence == nil || compat.Constraints == nil || len(compat.AcceptanceKeys) != 0 || compat.ExecutorAgentID != corespec.ExecutorTaskNPC {
		t.Fatalf("legacy read fell back to invalid field types: %+v / %v", compat, err)
	}
	cause := errors.New("spec query unavailable")
	f.query(specLookup, child.ID).WillReturnError(cause)
	if ctx, err := f.ContextForTurn(t.Context(), child.ID); !errors.Is(err, cause) || ctx != "" {
		t.Fatalf("turn context should fail closed for unreadable spec: %q / %v", ctx, err)
	}
	f.missingSpec("missing")
	f.find("missing")
	if got, err := f.Ensure(t.Context(), "missing"); !errors.Is(err, ErrNotFound) || got.ID != "" {
		t.Fatalf("ensuring missing session created a spec: %+v / %v", got, err)
	}
	f.missingSpec(child.ID)
	f.find(child.ID, child)
	f.mock.ExpectBegin()
	f.insertSpec(child.ID, child.CreatedAt).WillReturnError(cause)
	f.mock.ExpectRollback()
	if got, err := f.Ensure(t.Context(), child.ID); !errors.Is(err, cause) || got.ID != "" {
		t.Fatalf("ensure ignored a failed insert: %+v / %v", got, err)
	}
}

func TestUnitSpecArchiveCheckRepairsLegacyRowButDoesNotInventMissingSession(t *testing.T) {
	f := newSessionUnit(t, Options{})
	_, child := rootAndChild()
	f.missingSpec(child.ID)
	f.find(child.ID, child)
	f.mock.ExpectBegin()
	f.insertSpec(child.ID, child.CreatedAt).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	f.checkArchive(specFromSession(child), `[]`, `[]`)
	check, err := f.CanArchiveSession(t.Context(), child.ID)
	if err != nil || !check.Allowed || check.Blockers == nil || len(check.Blockers) != 0 {
		t.Fatalf("default spec did not preserve archive eligibility: %+v / %v", check, err)
	}
	f.missingSpec("missing")
	f.find("missing")
	if check, err := f.CanArchiveSession(t.Context(), "missing"); !errors.Is(err, ErrNotFound) || check.Allowed {
		t.Fatalf("source session missing but archive eligibility leaked: %+v / %v", check, err)
	}
	cause := errors.New("new spec write failed")
	f.missingSpec(child.ID)
	f.find(child.ID, child)
	f.mock.ExpectBegin()
	f.insertSpec(child.ID, child.CreatedAt).WillReturnError(cause)
	f.mock.ExpectRollback()
	if check, err := f.CanArchiveSession(t.Context(), child.ID); !errors.Is(err, cause) || check.Allowed {
		t.Fatalf("spec backfill failure bypassed check: %+v / %v", check, err)
	}
}

func TestUnitTaskEventsAdvanceSpecEvidenceWithoutDuplicatingKeys(t *testing.T) {
	f := newSessionUnit(t, Options{})
	spec := corespec.Spec{ID: "spec-child", SessionID: "child", Status: corespec.StatusDraft, Version: 1}
	currentKeys, currentEvidence := "[]", "[]"
	event := func(kind, id, status string) eventlog.Event {
		fields, err := json.Marshal(map[string]string{"id": id, "sessionId": spec.SessionID, "status": status})
		if err != nil {
			t.Fatal(err)
		}
		return eventlog.Event{Type: kind, Payload: fields}
	}
	steps := []struct {
		event                  eventlog.Event
		status, keys, evidence string
	}{
		{event(eventlog.TypeTaskCreated, "first", ""), "planning", `["task:first"]`, `[]`},
		{event(eventlog.TypeTaskCreated, "second", ""), "planning", `["task:first","task:second"]`, `[]`},
		{event(eventlog.TypeTaskCreated, "second", ""), "planning", `["task:first","task:second"]`, `[]`},
		{event(eventlog.TypeTaskUpdated, "first", coretask.StatusRunning), "executing", `["task:first","task:second"]`, `[]`},
		{event(eventlog.TypeTaskUpdated, "first", coretask.StatusDone), "verifying", `["task:first","task:second"]`, `["task:first"]`},
		{event(eventlog.TypeTaskUpdated, "first", coretask.StatusDone), "verifying", `["task:first","task:second"]`, `["task:first"]`},
		{event(eventlog.TypeTaskUpdated, "second", coretask.StatusDone), "verified", `["task:first","task:second"]`, `["task:first","task:second"]`},
		{event(eventlog.TypeTaskUpdated, "second", coretask.StatusInterrupted), "confirmed", `["task:first","task:second"]`, `["task:first","task:second"]`},
	}
	input := make(chan eventlog.Event, len(steps))
	for i, step := range steps {
		f.mock.ExpectBegin()
		if i == 0 {
			f.missingSpec(spec.SessionID)
			f.insertSpec(spec.SessionID, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
		} else {
			f.updateSpecRead(spec, currentKeys, currentEvidence)
		}
		spec.Status = step.status
		spec.Version++
		if i == 0 {
			// The first event creates its version 1 legacy shell at the current time.
			f.exec("ON CONFLICT(id) DO UPDATE SET status=excluded.status", spec.ID, spec.SessionID, spec.Status, spec.Version,
				step.keys, step.evidence, sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
		} else {
			f.updateSpecWrite(spec, step.keys, step.evidence).WillReturnResult(sqlmock.NewResult(0, 1))
		}
		f.mock.ExpectCommit()
		currentKeys, currentEvidence = step.keys, step.evidence
		input <- step.event
	}
	close(input)
	f.wg.Add(1)
	f.consumeEvents(input)
	if err := f.mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("a task update skipped or changed the durable acceptance state: %v", err)
	}
}

func TestUnitDelayedTaskCompletionRecordsEvidenceWithoutReopeningArchivedSpec(t *testing.T) {
	f := newSessionUnit(t, Options{})
	spec := childSpec()
	spec.Status = corespec.StatusArchived
	keys := `["task:approved"]`
	f.mock.ExpectBegin()
	f.updateSpecRead(spec, keys, `[]`)
	spec.Version++
	f.updateSpecWrite(spec, keys, keys).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	events := make(chan eventlog.Event, 1)
	events <- eventlog.Event{
		Type:    eventlog.TypeTaskUpdated,
		Payload: []byte(`{"sessionId":"child","id":"approved","status":"done"}`),
	}
	close(events)
	f.wg.Add(1)
	f.consumeEvents(events)
}

func TestUnitTaskEventSpecWriteFailuresDoNotTerminateLaterEvents(t *testing.T) {
	f := newSessionUnit(t, Options{})
	spec := childSpec()
	cause := errors.New("spec storage temporarily offline")
	f.mock.ExpectBegin()
	f.missingSpec(spec.SessionID)
	f.insertSpec(spec.SessionID, sqlmock.AnyArg()).WillReturnError(cause)
	f.mock.ExpectRollback()
	f.mock.ExpectBegin()
	f.query(specLookup, spec.SessionID).WillReturnError(cause)
	f.mock.ExpectRollback()
	f.mock.ExpectBegin()
	// Legacy nullable arrays must be written as arrays even when no new keys appear.
	f.updateSpecRead(spec, `null`, `null`)
	spec.Version++
	spec.Status = corespec.StatusExecuting
	f.updateSpecWrite(spec, `[]`, `[]`).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	frames := []eventlog.Event{
		{Type: eventlog.TypeTaskCreated, Payload: json.RawMessage(`{"sessionId":"child","id":"dry"}`)},
		{Type: eventlog.TypeTaskUpdated, Payload: json.RawMessage(`{"sessionId":"child","id":"dry","status":"running"}`)},
		{Type: eventlog.TypeTaskUpdated, Payload: json.RawMessage(`{"sessionId":"child","id":"new","status":"running"}`)},
	}
	in := make(chan eventlog.Event, len(frames))
	for _, frame := range frames {
		in <- frame
	}
	close(in)
	f.wg.Add(1)
	f.consumeEvents(in)
	if err := f.mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("writer did not continue after rolled-back updates: %v", err)
	}
}

func TestUnitSpecActionsDoNotStartTransactionsWhenEnsureFails(t *testing.T) {
	f := newSessionUnit(t, Options{})
	cause := errors.New("private read unavailable")
	for _, operation := range []func(context.Context) (corespec.Spec, error){
		func(ctx context.Context) (corespec.Spec, error) {
			return f.Transition(ctx, "child", corespec.StatusConfirmed, "", "")
		},
		func(ctx context.Context) (corespec.Spec, error) { return f.Reopen(ctx, "child", "", "") },
		func(ctx context.Context) (corespec.Spec, error) {
			return f.SetExecutorAgent(ctx, "child", corespec.ExecutorTaskNPC)
		},
	} {
		f.query(specLookup, "child").WillReturnError(cause)
		if got, err := operation(t.Context()); !errors.Is(err, cause) || got.ID != "" {
			t.Fatalf("spec action ignored ensure error: %+v / %v", got, err)
		}
	}
}

func TestUnitSpecStartupBackfillRejectsReadAndCorruptIDsWithoutWriting(t *testing.T) {
	f := newSessionUnit(t, Options{})
	q := "LEFT JOIN specs p ON p.session_id = s.id WHERE p.id IS NULL"
	f.query(q).WillReturnError(sql.ErrConnDone)
	f.ensureAllSpecs(t.Context())
	f.query(q).WillReturnRows(sol30SingleRow("id created_at", "miss", "unknown-at")).RowsWillBeClosed()
	f.ensureAllSpecs(t.Context())
	if err := f.mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("invalid backfill unexpectedly wrote a spec: %v", err)
	}
}
