package chat

import (
	"database/sql"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/core/store"
	coretask "simo/internal/core/task"
	"simo/internal/modules/sessions"
	"simo/internal/modules/tasks"
	"simo/internal/platform/sqlite"
)

func preparedPlatformMetricsDB(t *testing.T, chatVersion int) (*sqlite.DB, *Module, *eventlog.Logger) {
	t.Helper()
	ctx := t.Context()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "platform.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := store.New(db)
	logger := slog.New(slog.DiscardHandler)
	journal := eventlog.New(st)
	t.Cleanup(journal.Close)
	sessionModule := sessions.New(st, logger)
	taskModule := tasks.New(st, journal, logger, nil)
	m := New(st, journal, nil, taskModule, nil, nil, logger, Options{Debug: true})
	for _, layer := range []struct {
		id         string
		migrations []sqlite.Migration
	}{
		{"core/eventlog", eventlog.Migrations()},
		{sessionModule.ID(), sessionModule.Migrations()},
		{m.ID(), m.Migrations()[:chatVersion]},
		{taskModule.ID(), taskModule.Migrations()},
	} {
		if err := db.Migrate(ctx, layer.id, layer.migrations); err != nil {
			t.Fatalf("migrate %s: %v", layer.id, err)
		}
	}
	return db, m, journal
}

func platformFixtureExec(t *testing.T, db *sqlite.DB, statement string, args ...any) {
	t.Helper()
	ctx := t.Context()
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, statement, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationWorkbenchRepairsHistoricalTokenTotalsAndPreservesProviderUsage(t *testing.T) {
	db, m, events := preparedPlatformMetricsDB(t, 29)
	ctx := t.Context()
	at := time.Now().Add(-time.Minute).UnixMilli()
	const session = "main"
	type reported struct{ prompt, completion, reasoning, total int64 }
	for _, item := range []struct {
		id, source string
		stored     int64
		reports    []reported
	}{
		{"old-fallback", "live", 18, nil},
		{"old-reported", "live", 18, []reported{{10, 6, 2, 16}}},
		{"provider-total", "live", 18, []reported{{10, 6, 2, 22}}},
		{"other-total", "live", 31, nil},
		{"old-multi", "live", 18, []reported{{6, 3, 1, 13}, {4, 3, 1, 0}}},
		{"old-partial", "live", 18, []reported{{6, 3, 1, 13}}},
		{"old-backfill", "backfill", 18, []reported{{10, 6, 2, 17}, {3, 1, 0, 4}}},
	} {
		platformFixtureExec(t, db, `INSERT INTO turn_metrics(turn_id, session_id, reply_id, status, started_at, finished_at,
			prompt_tokens, completion_tokens, reasoning_tokens, total_tokens, source)
			VALUES (?, ?, ?, 'done', ?, ?, 10, 6, 2, ?, ?)`, item.id, session, item.id, at, at+1, item.stored, item.source)
		for _, usage := range item.reports {
			if _, err := events.Append(ctx, eventlog.TypeUsageRecorded, map[string]any{
				"replyId": item.id, "sessionId": session, "usage": map[string]any{
					"promptTokens": usage.prompt, "completionTokens": usage.completion,
					"reasoningTokens": usage.reasoning, "totalTokens": usage.total,
				},
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	platformFixtureExec(t, db, `CREATE TRIGGER stop_test_token_repair BEFORE UPDATE OF total_tokens ON turn_metrics
		BEGIN SELECT RAISE(ABORT, 'token repair fixture'); END`)
	if err := db.Migrate(ctx, m.ID(), m.Migrations()); err == nil {
		t.Fatal("failed token migration was marked complete")
	}
	var original int
	if err := db.QueryRow(ctx, `SELECT total_tokens FROM turn_metrics WHERE turn_id = 'old-fallback'`).Scan(&original); err != nil || original != 18 {
		t.Fatalf("failed migration changed the original total: %d / %v", original, err)
	}
	platformFixtureExec(t, db, `DROP TRIGGER stop_test_token_repair`)
	if err := db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		id       string
		provided int64
	}{{"new-reported", 16}, {"new-estimated", 0}, {"new-provider-extra", 24}} {
		active := &activeTurn{ID: item.id, ReplyID: item.id, SessionID: session, StartedAt: at}
		active.promptTokens.Store(10)
		active.completionTokens.Store(6)
		active.reasoningTokens.Store(2)
		active.totalTokens.Store(item.provided)
		m.recordTurnMetrics(active, StatusDone)
	}
	wanted := map[string]int{"old-fallback": 16, "old-reported": 16, "provider-total": 22, "other-total": 31,
		"new-reported": 16, "new-estimated": 16, "new-provider-extra": 24,
		"old-multi": 20, "old-partial": 16, "old-backfill": 17}
	for id, want := range wanted {
		var actual, reasoning int
		err := db.QueryRow(ctx, `SELECT total_tokens, reasoning_tokens FROM turn_metrics WHERE turn_id = ?`, id).Scan(&actual, &reasoning)
		if err != nil || actual != want || reasoning != 2 {
			t.Errorf("stored %s = total %d reasoning %d / %v, want %d and 2", id, actual, reasoning, err, want)
		}
	}
	platformFixtureExec(t, db, `UPDATE events SET at = ?`, at)
	// Exercise the migrated fallback when the only partial report is outside the displayed window.
	platformFixtureExec(t, db, `UPDATE events SET at = 1 WHERE json_extract(payload, '$.replyId') = 'old-partial'`)
	metrics := slotJSONHandler[metricsPayload](t, m.handleMetrics, "/api/metrics?range=7d&tz=UTC", 200)
	if metrics.Totals.TotalTokens != 198 || metrics.Totals.ReasoningTokens != 20 || metrics.Totals.Turns != 10 {
		t.Fatalf("workbench totals = %+v", metrics.Totals)
	}
}

func TestIntegrationRuntimeReadsConcurrentCheckpointsWithTheirOwnAttemptAndReason(t *testing.T) {
	_, m, _ := preparedPlatformMetricsDB(t, 30)
	m.runtimeCfg = defaultRuntimeConfig
	m.runtimeCfg.FakeNowMs = 20_000
	type checkpoint struct {
		scope, ref, reason string
		attempt            int
	}
	rows := []checkpoint{{"session", "owner-a", "initial", 1}, {"session", "owner-a", "retried", 2}, {"session", "owner-b", "paused", 1}}
	var writes sync.WaitGroup
	for _, row := range rows {
		writes.Go(func() { m.insertRuntimeCheckpoint(t.Context(), row.scope, row.ref, row.attempt, row.reason, nil) })
	}
	writes.Wait()
	m.insertRuntimeCheckpoint(t.Context(), "session", "owner-a", 2, "same attempt duplicate", nil)
	ids := make(map[string]bool)
	assert := func(owner string, want ...checkpoint) {
		t.Helper()
		got := m.runtimeCheckpoints(t.Context(), owner)
		if len(got) != len(want) {
			t.Fatalf("%s read %d checkpoints, want %d: %v", owner, len(got), len(want), got)
		}
		for i, row := range want {
			id, _ := got[i]["id"].(string)
			if id == "" || ids[id] || got[i]["refId"] != row.ref || got[i]["scope"] != row.scope ||
				got[i]["attempt"] != row.attempt || got[i]["reason"] != row.reason || got[i]["at"] != int64(20_000) {
				t.Fatalf("checkpoint %d: %v", i, got[i])
			}
			ids[id] = true
		}
	}
	assert("owner-a", rows[1], rows[0])
	assert("owner-b", rows[2])
	if latest := m.latestCheckpoint(t.Context(), "session", "owner-a"); latest["reason"] != "retried" {
		t.Fatalf("same-time retry should be the last checkpoint: %v", latest)
	}
}

func TestUnitWorkflowRuntimeShowsPartialReasonAndStopsEstimatingCompletion(t *testing.T) {
	f := unitRuntimeAt(t)
	port := &sol30WorkflowControls{known: coretask.Workflow{
		ID: "partial-workflow", SessionID: "owner", Status: "partial", CreatedAt: 10_000,
		Summary: "预算不足，2 项未执行", Tasks: []coretask.Task{{Status: "done"}, {Status: "failed"}, {Status: "cancelled"}},
	}}
	f.m.taskSvc = port
	f.sql.ExpectQuery("SELECT id, at, reason FROM runtime_checkpoints").WithArgs("workflow", "partial-workflow").
		WillReturnError(sql.ErrNoRows)
	response := sol30Request(t, f.m, "GET", "/api/workflows/partial-workflow/runtime", "", "", 200)
	runtime := sol30Object(t, response["runtime"])
	progress := sol30Object(t, runtime["progress"])
	if runtime["nextAction"] != "部分完成：预算不足，2 项未执行" || runtime["etaHint"] != "" ||
		progress["done"] != float64(1) || progress["total"] != float64(3) {
		t.Fatalf("partial response = %v", runtime)
	}
}
