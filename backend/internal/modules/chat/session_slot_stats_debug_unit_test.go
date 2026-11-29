package chat

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"

	coresession "simo/internal/core/session"
	"simo/internal/platform/llm"
)

const slotStatsMessages = "SELECT session_id,at FROM messages WHERE at BETWEEN ? AND ? AND internal=0 AND role IN ('user','agent')"
const slotStatsTasks = "SELECT session_id,created_at FROM tasks WHERE created_at BETWEEN ? AND ?"

type slotStatsPayload struct {
	OK          bool
	Metric      string
	Granularity string
	From, To    int64
	Buckets     []statsBucket
	BySession   []statsSession
	Totals      statsSession
}

type slotStatsSessions struct {
	coresession.Service
	get func(string) (coresession.Session, error)
}

func (s slotStatsSessions) Get(_ context.Context, id string) (coresession.Session, error) {
	return s.get(id)
}

func TestUnitLegacyWeeklyStatsAndActionShareScopedDataAndMetricValues(t *testing.T) {
	for _, metric := range []string{"messages", "tasks", "tokens"} {
		t.Run(metric, func(t *testing.T) {
			f := unitLoop(t)
			from := time.Date(2025, time.January, 5, 0, 0, 0, 0, time.Local)
			to := from.AddDate(0, 0, 2).Add(-time.Millisecond)
			monday := from.AddDate(0, 0, 1)
			fromMS, toMS := from.UnixMilli(), to.UnixMilli()
			sunday, next := from.Add(5*time.Hour).UnixMilli(), monday.Add(8*time.Hour).UnixMilli()
			f.m.sessions = slotStatsSessions{get: func(id string) (coresession.Session, error) {
				if id != "scope" {
					t.Fatalf("scope report requested another title: %q", id)
				}
				return coresession.Session{ID: id, Title: "汇总凭证"}, nil
			}}
			prepare := func() {
				slotMetricQuery(f, slotStatsMessages+" AND session_id=?", fromMS, toMS, "scope").WillReturnRows(slotMetricRows("session_id at").
					AddRow("scope", sunday).AddRow("scope", next)).RowsWillBeClosed()
				slotMetricQuery(f, slotStatsTasks+" AND session_id=?", fromMS, toMS, "scope").WillReturnRows(slotMetricRows("session_id at").
					AddRow("scope", next).AddRow("scope", next+1)).RowsWillBeClosed()
				slotMetricQuery(f, slotUsageEvents, fromMS, toMS).WillReturnRows(slotMetricRows("at payload").
					AddRow(sunday, `{"sessionId":"scope","replyId":"own-live","usage":{"promptTokens":4,"completionTokens":5,"reasoningTokens":2,"totalTokens":9}}`).
					AddRow(next, `{"sessionId":"different","replyId":"not-mine","usage":{"promptTokens":100,"totalTokens":100}}`)).RowsWillBeClosed()
				slotMetricQuery(f, slotTurnMetrics, fromMS, toMS).WillReturnRows(slotMetricRows("status started ttft elapsed prompt completion reasoning total model source session reply").
					AddRow("done", sunday, 3, 6, 30, 60, 5, 90, "m", "live", "scope", "own-live").
					AddRow("done", next, 5, 12, 8, 3, 1, 0, "m", "backfill", "scope", "own-legacy")).RowsWillBeClosed()
			}
			prepare()
			got := slotJSONHandler[slotStatsPayload](t, f.m.handleStats, "/api/stats?from=2025-01-05&to=2025-01-06&sessionId=+scope+&granularity=week&metric="+metric, 200)
			want := map[string][]int64{"messages": {1, 1}, "tasks": {0, 2}, "tokens": {9, 11}}[metric]
			if !got.OK || got.Metric != metric || got.Granularity != "week" || got.From != fromMS || got.To != toMS || len(got.Buckets) != 2 || len(got.BySession) != 1 {
				t.Fatalf("wrong weekly report parameters: %+v", got)
			}
			if got.Buckets[0].Start != from.AddDate(0, 0, -6).UnixMilli() || got.Buckets[0].End != monday.Add(-time.Millisecond).UnixMilli() || got.Buckets[0].Label != "2024-12-30 周" || got.Buckets[1].Start != monday.UnixMilli() || got.Buckets[1].Label != "2025-01-06 周" {
				t.Fatalf("week boundaries or labels changed: %+v", got.Buckets)
			}
			if got.Buckets[0].Value != want[0] || got.Buckets[1].Value != want[1] || got.Buckets[1].Tokens != 11 || got.Buckets[1].Tasks != 2 || got.Buckets[1].Messages != 1 {
				t.Fatalf("popover metric diverged from other counts: %+v", got.Buckets)
			}
			wantTotal := statsSession{Messages: 2, Tasks: 2, Tokens: 20, PromptTokens: 12, CompletionTokens: 8, ReasoningTokens: 3}
			wantSession := wantTotal
			wantSession.SessionID, wantSession.SessionTitle = "scope", "汇总凭证"
			if got.Totals != wantTotal || got.BySession[0] != wantSession {
				t.Fatalf("scope report leaked another session or double-counted the authoritative event: totals=%+v rows=%+v", got.Totals, got.BySession)
			}
			if metric == "tokens" {
				prepare()
				data, err := f.m.executeAction(t.Context(), "scope", "system.stats", map[string]any{
					"sessionId": "different", "from": "2025-01-05", "to": "2025-01-06", "metric": "tokens", "granularity": "week",
				})
				if err != nil {
					t.Fatal(err)
				}
				wire, err := json.Marshal(data)
				var action slotStatsPayload
				if err != nil || json.Unmarshal(wire, &action) != nil || action.Totals != got.Totals || !slices.Equal(action.BySession, got.BySession) || !slices.Equal(action.Buckets, got.Buckets) {
					t.Fatalf("action changed the caller scope or aggregation: %+v", action)
				}
			}
		})
	}
}

func TestUnitLegacyStatsErrorsPreserveSourceAndActionStatusWithoutPartialData(t *testing.T) {
	from := time.Date(2025, 1, 1, 0, 0, 0, 0, time.Local)
	to := from.AddDate(0, 0, 1).Add(-time.Millisecond)
	f := unitLoop(t)
	query := func(q string) *sqlmock.ExpectedQuery { return slotMetricQuery(f, q, from.UnixMilli(), to.UnixMilli()) }
	for _, tc := range []struct{ source, message string }{
		{"query", "读取统计失败"}, {"scan", "读取统计失败"}, {"iterator", "读取统计失败"},
		{"usage", "读取用量失败"}, {"history", "读取历史用量失败"},
	} {
		t.Run(tc.source, func(t *testing.T) {
			cause := errors.New("private fixture detail")
			msg := query(slotStatsMessages)
			if tc.source == "query" {
				msg.WillReturnError(cause)
			} else {
				msg.WillReturnRows(slotMetricRows("session at").AddRow("scope", from.UnixMilli())).RowsWillBeClosed()
				tasks := query(slotStatsTasks)
				switch tc.source {
				case "scan":
					tasks.WillReturnRows(slotMetricRows("session at").AddRow("x", "wrong format")).RowsWillBeClosed()
				case "iterator":
					tasks.WillReturnRows(slotMetricRows("session at").AddRow("x", from.UnixMilli()).RowError(0, cause)).RowsWillBeClosed()
				case "usage", "history":
					tasks.WillReturnRows(slotMetricRows("session at")).RowsWillBeClosed()
					usage := query(slotUsageEvents)
					if tc.source == "usage" {
						usage.WillReturnError(cause)
					} else {
						usage.WillReturnRows(slotMetricRows("at payload")).RowsWillBeClosed()
						query(slotTurnMetrics).WillReturnError(cause)
					}
				}
			}
			got := slotJSONHandler[map[string]any](t, f.m.handleStats, "/api/stats?from=2025-01-01&to=2025-01-01", 500)
			if got["ok"] != false || got["error"] != tc.message || got["buckets"] != nil || got["totals"] != nil {
				t.Fatalf("stats returned partial or diagnostic data: %+v", got)
			}
		})
	}
	for _, tc := range []struct {
		metric string
		status int
	}{{"unknown", 400}, {"tasks", 500}} {
		if tc.status == 500 {
			slotMetricQuery(f, slotStatsMessages+" AND session_id=?", from.UnixMilli(), to.UnixMilli(), "scope").WillReturnError(sql.ErrConnDone)
		}
		got, err := f.m.executeAction(t.Context(), "scope", "system.stats", map[string]any{"metric": tc.metric, "from": "2025-01-01", "to": "2025-01-01"})
		var failure *actionError
		if got != nil || !errors.As(err, &failure) || failure.Code != "STATS_UNAVAILABLE" || failure.Status != tc.status || failure.Message != "读取统计失败" {
			t.Fatalf("action metric %s changed HTTP status/contract: %+v / %v", tc.metric, got, err)
		}
	}
}

type slotCountWrites struct {
	chatStore
	total int
}

func (s *slotCountWrites) Write(ctx context.Context, fn func(*sql.Tx) error) error {
	s.total++
	return s.chatStore.Write(ctx, fn)
}

func TestUnitTurnMetricsRecordFirstTerminalStateAndHandleUnavailableJournal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := unitLoop(t)
		counter := &slotCountWrites{chatStore: f.m.store}
		f.m.store = counter
		now := time.Now().UnixMilli()
		f.m.recordTurnMetrics(nil, "done")
		f.m.recordTurnMetrics(&activeTurn{ID: "missing-reply"}, "done")
		f.m.recordTurnMetrics(&activeTurn{ReplyID: "missing-turn"}, "done")
		if counter.total != 0 {
			t.Fatalf("unscoped turn allocated a metric: %d", counter.total)
		}
		active := &activeTurn{ID: "turn", SessionID: "scope", ReplyID: "reply", StartedAt: now - 100}
		active.firstTokenAt.Store(now - 75)
		active.promptTokens.Store(15)
		active.completionTokens.Store(8)
		// No provider total is available for this response.
		model := "fixture-model"
		active.model.Store(&model)
		f.write("INSERT OR IGNORE INTO turn_metrics", "turn", "scope", "reply", "done", now-100, now-75, now,
			25, 100, 15, 8, 0, 23, "fixture-model")
		f.m.recordTurnMetrics(active, "done")
		f.m.recordTurnMetrics(active, "error")
		if counter.total != 1 {
			t.Fatalf("repeat finalization wrote %d metric rows", counter.total)
		}
		var log bytes.Buffer
		f.m.log = slog.New(slog.NewTextHandler(&log, nil))
		clockSkew := &activeTurn{ID: "skew", SessionID: "scope", ReplyID: "future", StartedAt: now + 5}
		clockSkew.firstTokenAt.Store(now - 1)
		f.sql.ExpectBegin()
		f.sql.ExpectExec(regexp.QuoteMeta("INSERT OR IGNORE INTO turn_metrics(")).WithArgs("skew", "scope", "future", "stopped", now+5, now-1, now, 0, 0, 0, 0, 0, 0, "").WillReturnError(sql.ErrConnDone)
		f.sql.ExpectRollback()
		f.m.recordTurnMetrics(clockSkew, "stopped")
		if counter.total != 2 || !strings.Contains(log.String(), "记录指标失败") || !strings.Contains(log.String(), "turnId=skew") || !strings.Contains(log.String(), "replyId=future") {
			t.Fatalf("clock skew or telemetry failure lost its owned event: writes=%d log=%s", counter.total, log.String())
		}
	})
}

func TestUnitDebugDecisionReadKeepsScopeAndLegacyPayloads(t *testing.T) {
	f := unitLoop(t)
	q := "WHERE t.session_id = ? ORDER BY d.created_at DESC, d.id DESC LIMIT 20"
	slotMetricQuery(f, q, "child").WillReturnRows(slotMetricRows("id turn_id kind payload created_at").
		AddRow("d2", "turn-b", "DELEGATE", `{"chosen":"review"}`, 100).
		AddRow("d1", "turn-a", "CLARIFY", "plain legacy record", 90)).RowsWillBeClosed()
	got := slotJSONHandler[struct{ Decisions []decisionView }](t, f.m.handleDecisions, "/api/decisions?sessionId=+child+", 200)
	if len(got.Decisions) != 2 || got.Decisions[0].ID != "d2" || got.Decisions[0].TurnID != "turn-b" || got.Decisions[0].Kind != "DELEGATE" || got.Decisions[0].CreatedAt != 100 || got.Decisions[1].Payload != "plain legacy record" {
		t.Fatalf("decision ordering or legacy wire data lost: %+v", got)
	}
	mapped, ok := got.Decisions[0].Payload.(map[string]any)
	if !ok || mapped["chosen"] != "review" {
		t.Fatalf("decision JSON double-encoded: %+v", mapped)
	}
	for _, fault := range []string{"query", "scan", "cursor"} {
		t.Run(fault, func(t *testing.T) {
			lookup := slotMetricQuery(f, q, "main")
			cause := errors.New("private source error")
			rows := slotMetricRows("id turn_id kind payload created_at").AddRow("visible", "turn-one", "CLARIFY", `{}`, 91)
			switch fault {
			case "query":
				lookup.WillReturnError(cause)
			case "scan":
				lookup.WillReturnRows(rows.AddRow("bad", "turn-two", "WAIT", `{}`, "wrong time")).RowsWillBeClosed()
			case "cursor":
				lookup.WillReturnRows(rows.AddRow("late", "turn-two", "WAIT", `{}`, 92).RowError(1, cause)).RowsWillBeClosed()
			}
			got := slotJSONHandler[map[string]any](t, f.m.handleDecisions, "/api/decisions", 500)
			if got["ok"] != false || got["error"] != "读取决策失败" || got["decisions"] != nil {
				t.Fatalf("%s returned part of the private diagnostic/cursor: %+v", fault, got)
			}
		})
	}
}

func TestUnitDebugLLMSnapshotAndStackRequireImmediateLoopbackPeer(t *testing.T) {
	f := unitLoop(t)
	f.m.debug = true
	mux := http.NewServeMux()
	f.m.Register(mux)
	call := func(path, peer string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		req.RemoteAddr = peer
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		return res
	}
	const requestPath = "/api/debug/last-llm-request"
	const stacksPath = "/api/debug/goroutines"
	for _, path := range []string{requestPath, stacksPath} {
		res := call(path, "192.0.2.2:8989")
		if res.Code != 403 || !strings.Contains(res.Body.String(), "debug 端点仅允许本机访问") {
			t.Fatalf("remote caller used injected forwarded header: HTTP %d %s", res.Code, res.Body.String())
		}
	}
	empty := call(requestPath, " ::1 ")
	if empty.Code != 200 || strings.TrimSpace(empty.Body.String()) != `{"request":null}` {
		t.Fatalf("first local read did not show no snapshot: %d %s", empty.Code, empty.Body.String())
	}
	req := llm.ChatRequest{Model: "fixture", ReasoningEffort: "high", Messages: []llm.Message{{Role: "assistant", Content: "核对", ToolCalls: []llm.ToolCall{{ID: "tool-1", Function: llm.FunctionCall{Name: "read"}}}}},
		Tools: []llm.Tool{{Type: "function", Function: llm.FunctionDef{Name: "read", Parameters: json.RawMessage(`{"type":"object"}`)}}}}
	f.m.recordLLMRequest(req)
	req.Messages[0].Content = "mutated message"
	req.Messages[0].ToolCalls[0].ID = "mutated tool call"
	req.Tools[0].Function.Name = "mutated tool definition"
	captured := call(requestPath, "[::1]:5432")
	var body struct{ Request *debugLLMRequest }
	if captured.Code != 200 || json.Unmarshal(captured.Body.Bytes(), &body) != nil || body.Request == nil {
		t.Fatalf("local snapshot unreadable: %d %s", captured.Code, captured.Body.String())
	}
	shot := body.Request
	if shot.At <= 0 || shot.Model != "fixture" || shot.ReasoningEffort != "high" || len(shot.Messages) != 1 || shot.Messages[0].Content != "核对" || len(shot.Messages[0].ToolCalls) != 1 || shot.Messages[0].ToolCalls[0].ID != "tool-1" || len(shot.Tools) != 1 || shot.Tools[0].Function.Name != "read" || strings.Contains(captured.Body.String(), "mutated") {
		t.Fatalf("debug snapshot did not capture detached arguments: %s", captured.Body.String())
	}
	stack := call(stacksPath, "127.0.0.1:5432")
	if stack.Code != 200 || !strings.HasPrefix(stack.Header().Get("Content-Type"), "text/plain") || !strings.Contains(stack.Body.String(), "goroutine ") {
		t.Fatalf("local stack response: HTTP %d, headers=%v", stack.Code, stack.Header())
	}
}
