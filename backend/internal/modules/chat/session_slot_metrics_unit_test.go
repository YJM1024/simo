package chat

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

const slotTurnMetrics = "FROM turn_metrics WHERE started_at >= ? AND started_at <= ? ORDER BY started_at ASC"
const slotUsageEvents = "WHERE type = 'usage.recorded' AND at >= ? AND at <= ? ORDER BY id ASC"
const slotMessageMetrics = "WHERE at >= ? AND at <= ? AND internal = 0 AND role IN ('user','agent') ORDER BY at ASC"
const slotTaskMetrics = "FROM tasks WHERE created_at >= ? AND created_at <= ? ORDER BY created_at ASC"
const slotSessionMetrics = "SELECT id, title, archived, created_at FROM sessions ORDER BY created_at DESC"

func slotMetricQuery(f loopFixture, sql string, args ...driver.Value) *sqlmock.ExpectedQuery {
	return f.sql.ExpectQuery(regexp.QuoteMeta(sql)).WithArgs(args...)
}

func slotMetricRows(columns string) *sqlmock.Rows {
	return sqlmock.NewRows(strings.Fields(columns))
}

func slotJSONHandler[T any](t *testing.T, h http.HandlerFunc, path string, status int) T {
	t.Helper()
	res := httptest.NewRecorder()
	h.ServeHTTP(res, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	if res.Code != status {
		t.Fatalf("%s returned %d, want %d: %s", path, res.Code, status, res.Body.String())
	}
	var result T
	if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
		t.Fatalf("%s response is not JSON: %v: %s", path, err, res.Body.String())
	}
	return result
}

func TestUnitWorkbenchMetricsCombinesPublicSourcesAndDeduplicatesTurnFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := unitLoop(t)
		loc := time.FixedZone("+08:00", 8*60*60)
		from := time.Date(1999, time.December, 26, 0, 0, 0, 0, loc)
		to := time.Now().UnixMilli() - 1
		day := from.AddDate(0, 0, 2).Add(12 * time.Hour).UnixMilli()
		atFirst := from.UnixMilli()
		slotMetricQuery(f, slotTurnMetrics, atFirst, to).WillReturnRows(slotMetricRows("status started ttft elapsed prompt completion reasoning total model source session reply").
			AddRow("done", day, 100, 700, 600, 300, 50, 900, "current", "live", "owner", "reply-one").
			AddRow("error", day+1, 300, 900, 400, 400, 70, 800, "old", "live", "owner", "reply-legacy").
			AddRow("done", day+2, 9000, 12000, 3, 7, 2, 0, "", "backfill", "peer", "reply-historical").
			AddRow("done", day+3, 0, 50, 0, 0, 0, 0, "", "live", "peer", "reply-without-tokens")).RowsWillBeClosed()
		slotMetricQuery(f, slotUsageEvents, atFirst, to).WillReturnRows(slotMetricRows("at payload").
			AddRow(day, `{"replyId":"reply-one","sessionId":" owner ","usage":{"promptTokens":17,"completionTokens":13,"reasoningTokens":5,"totalTokens":30,"model":"current"}}`).
			AddRow(day+1, `{"replyId":"reply-legacy","usage":{"promptTokens":9,"completionTokens":3,"reasoningTokens":2,"model":"legacy"}}`).
			AddRow(day+2, `{"taskId":"task-rep","usage":{"promptTokens":5,"completionTokens":4,"totalTokens":9,"model":"current"}}`).
			AddRow(day+3, `{"taskId":"task-rep","usage":{"promptTokens":6,"completionTokens":1,"model":"current"}}`).
			AddRow(day+4, `{"replyId":"deleted-reply","usage":{"promptTokens":700,"totalTokens":700}}`).
			AddRow(day+5, `{"usage":{"promptTokens":400,"totalTokens":400}}`)).RowsWillBeClosed()
		slotMetricQuery(f, "SELECT session_id FROM messages WHERE id = ?", "reply-legacy").WillReturnRows(slotMetricRows("session_id").AddRow("owner"))
		slotMetricQuery(f, "SELECT session_id FROM tasks WHERE id = ?", "task-rep").WillReturnRows(slotMetricRows("session_id").AddRow("owner"))
		slotMetricQuery(f, "SELECT session_id FROM messages WHERE id = ?", "deleted-reply").WillReturnError(sql.ErrNoRows)
		slotMetricQuery(f, slotMessageMetrics, atFirst, to).WillReturnRows(slotMetricRows("session_id role at").
			AddRow("owner", "user", day).AddRow("owner", "agent", day+1).AddRow("peer", "user", day+2)).RowsWillBeClosed()
		slotMetricQuery(f, slotTaskMetrics, atFirst, to).WillReturnRows(slotMetricRows("id session_id status attempt created updated").
			AddRow("one", "owner", "done", 1, day+1, day+51).AddRow("two", "owner", "done", 2, day+2, day+92).
			AddRow("three", "owner", "failed", 2, day+3, day+4).AddRow("four", "peer", "cancelled", 1, day+4, day+5).
			AddRow("five", "peer", "running", 3, day+5, day+6)).RowsWillBeClosed()
		slotMetricQuery(f, slotSessionMetrics).WillReturnRows(slotMetricRows("id title archived created_at").
			AddRow("owner", "核验回执", 0, day).AddRow("peer", "上季度", 1, atFirst-1)).RowsWillBeClosed()
		got := slotJSONHandler[metricsPayload](t, f.m.handleMetrics, "/api/metrics?range=7d&tz=%2B08%3A00", 200)
		if got.Range != "7d" || got.Timezone != "+08:00" || got.From != atFirst || got.To != to+1 || got.Window.From != "1999-12-26T00:00:00+08:00" || !got.PartialToday || len(got.Series) != 7 {
			t.Fatalf("metric window drifted: %+v", got.Window)
		}
		totals := got.Totals
		if totals.Turns != 4 || totals.Failures != 1 || totals.Messages != 3 || totals.Tasks != 5 || totals.TotalTokens != 68 || totals.PromptTokens != 40 || totals.CompletionTokens != 28 || totals.ReasoningTokens != 9 {
			t.Fatalf("metrics double-counted fallback or leaked unowned usage: %+v", totals)
		}
		dayView := got.Series[2]
		if dayView.Date != "1999-12-28" || dayView.ActiveSessions != 2 || dayView.NewSessions != 1 || dayView.Turns != 4 || dayView.Failures != 1 || dayView.Messages != 3 || dayView.Tasks != 5 || dayView.TotalTokens != 68 || got.Series[1].Messages != 0 {
			t.Fatalf("window buckets diverged from their source rows: %+v", dayView)
		}
		if got.Topics != (metricsTopics{NewSessions: 1, ActiveSessions: 2}) || got.Sessions != (metricsSessions{Total: 2, Active: 1, Archived: 1}) || got.Kpis.Messages.User != 2 || got.Kpis.Messages.Agent != 1 || got.Kpis.Messages.Total != 3 {
			t.Fatalf("topics, session archival, and public role projections disagree: %+v", got.Kpis)
		}
		if got.Kpis.Reply.Sample != 3 || got.Kpis.Reply.P50 == nil || *got.Kpis.Reply.P50 != 700 || got.Kpis.Reply.P90 == nil || *got.Kpis.Reply.P90 != 900 || got.Kpis.TTFT.Sample != 2 || *got.Kpis.TTFT.P90 != 300 || *dayView.TTFTP50 != 100 {
			t.Fatalf("live latency included old backfill: %+v %+v", got.Kpis.Reply, got.Kpis.TTFT)
		}
		quality := got.TaskQuality
		if !slotRate(quality.CompletionRate, 2, 4) || !slotRate(quality.FirstPassRate, 1, 2) || !slotRate(quality.ReworkRate, 2, 4) || quality.Response.Sample != 2 || quality.Response.P50 == nil || *quality.Response.P50 != 50 || *quality.Response.P90 != 90 || got.Availability["taskAttempts"] != "partial" || got.Availability["taskReopen"] != "missing" {
			t.Fatalf("task quality used wrong denominator or stage: %+v / %v", quality, got.Availability)
		}
		if len(got.Tables.TokensByModel) != 3 || got.Tables.TokensByModel[0].Model != "current" || got.Tables.TokensByModel[0].Total != 46 || got.Tables.TokensByModel[2].Model != "unknown" ||
			len(got.Tables.TokensBySession) != 2 || got.Tables.TokensBySession[0].SessionID != "owner" || got.Tables.TokensBySession[0].Title != "核验回执" || got.Tables.TokensBySession[0].Total != 58 ||
			len(got.Tables.MessagesBySession) != 2 || got.Tables.MessagesBySession[0].Total != 2 || len(got.Tables.TasksBySession) != 2 || got.Tables.TasksBySession[0].Total != 3 || got.Tables.TasksBySession[1].FirstPassRate != nil {
			t.Fatalf("drill-down totals no longer reconcile with KPI: %+v", got.Tables)
		}
	})
}

func slotRate(rate metricsRatio, numerator, denominator int64) bool {
	return rate.Denominator == denominator && rate.Numerator == numerator && rate.Value != nil && *rate.Value == float64(numerator)/float64(denominator)
}

func TestUnitWorkbenchMetricsThirtyDayAliasShowsEmptyAvailabilityAndLastBucket(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := unitLoop(t)
		loc, err := time.LoadLocation("Asia/Shanghai")
		if err != nil {
			t.Fatal(err)
		}
		from := time.Date(1999, time.December, 3, 0, 0, 0, 0, loc)
		to := time.Now().UnixMilli() - 1
		for _, source := range []string{slotTurnMetrics, slotUsageEvents, slotMessageMetrics, slotTaskMetrics} {
			slotMetricQuery(f, source, from.UnixMilli(), to).WillReturnRows(slotMetricRows("empty")).RowsWillBeClosed()
		}
		slotMetricQuery(f, slotSessionMetrics).WillReturnRows(slotMetricRows("empty")).RowsWillBeClosed()
		got := slotJSONHandler[metricsPayload](t, f.m.handleMetrics, "/api/metrics/dashboard?window=30D&timezone=Asia/Shanghai", 200)
		if got.Range != "30d" || got.Timezone != "Asia/Shanghai" || len(got.Series) != 30 || got.Series[0].Date != "1999-12-03" || got.Series[29].End != to+1 || got.Series[29].Date != "2000-01-01" {
			t.Fatalf("empty 30-day alias did not respect localized window: %+v", got.Window)
		}
		for _, key := range []string{"tokens", "replySpeed", "ttft", "taskCompletion", "taskAttempts", "taskReopen"} {
			if got.Availability[key] != "missing" {
				t.Errorf("unmetered %s was represented as measured: %v", key, got.Availability)
			}
		}
		if got.Kpis.TTFT.P50 != nil || got.TaskQuality.CompletionRate.Value != nil || got.Tables.TokensBySession == nil || len(got.Tables.TokensBySession) != 0 {
			t.Fatalf("missing samples invented percentiles or dropped empty collections: %+v", got)
		}
	})
}

func TestUnitWorkbenchMetricsFailsClosedForEachUnreadableSource(t *testing.T) {
	cause := errors.New("private metrics SQL diagnostic")
	sources := []string{slotTurnMetrics, slotUsageEvents, slotMessageMetrics, slotTaskMetrics, slotSessionMetrics}
	names := []string{"turns", "usage", "messages", "tasks", "sessions"}
	for i, name := range names {
		for _, scan := range []bool{false, true} {
			mode := "/query error"
			if scan {
				mode = "/bad row"
			}
			t.Run(name+mode, func(t *testing.T) {
				f := unitLoop(t)
				for j := 0; j <= i; j++ {
					var args []driver.Value
					if j < len(sources)-1 {
						args = []driver.Value{sqlmock.AnyArg(), sqlmock.AnyArg()}
					}
					query := slotMetricQuery(f, sources[j], args...)
					switch {
					case i != j:
						query.WillReturnRows(slotMetricRows("empty")).RowsWillBeClosed()
					case scan:
						query.WillReturnRows(slotMetricRows("one_column").AddRow("wrong width")).RowsWillBeClosed()
					default:
						query.WillReturnError(cause)
					}
				}
				got := slotJSONHandler[map[string]any](t, f.m.handleMetrics, "/api/metrics?range=7d&tz=UTC", 500)
				if got["ok"] != false || got["error"] != "读取工作台指标失败" || got["totals"] != nil {
					t.Fatalf("failed %s [%v] emitted partial KPI or diagnostic: %+v", name, scan, got)
				}
			})
		}
	}
}

func TestUnitUsageSamplesCloseCursorBeforeOwnershipAndRejectCorruptLedger(t *testing.T) {
	cause := errors.New("fixture cursor interrupted")
	for _, scenario := range []string{"cursor", "payload", "lookup"} {
		t.Run(scenario, func(t *testing.T) {
			f := unitLoop(t)
			rows := slotMetricRows("at payload")
			switch scenario {
			case "cursor":
				rows.AddRow(50, `{}`).RowError(0, cause)
			case "payload":
				rows.AddRow(50, `{"usage"`)
			case "lookup":
				rows.AddRow(50, `{"taskId":"legacy"}`)
			}
			slotMetricQuery(f, slotUsageEvents, 10, 60).WillReturnRows(rows).RowsWillBeClosed()
			if scenario == "lookup" {
				slotMetricQuery(f, "SELECT session_id FROM tasks WHERE id = ?", "legacy").WillReturnError(cause)
			}
			got, err := f.m.queryUsageSamples(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/metrics", nil), 10, 60, map[string]bool{})
			if got != nil || err == nil || (scenario != "payload" && !errors.Is(err, cause)) {
				t.Fatalf("unreliable token accounting returned partial rows: %+v / %v", got, err)
			}
		})
	}
}

func TestUnitMetricsTablesBoundSessionRowsAndKeepDeterministicPercentileValues(t *testing.T) {
	from := time.Date(2025, 11, 3, 0, 0, 0, 0, time.UTC)
	sessions := make([]metricSessionVal, 101)
	for i := range sessions {
		sessions[i] = metricSessionVal{id: string(rune('a' + i)), createdAt: from.UnixMilli() - int64(i), archived: int64(i % 2)}
	}
	sessions[100].title = "outside-visible-prefix"
	got := buildMetricsTables(nil, nil, nil, sessions, nil, from.UnixMilli())
	if len(got.Sessions) != 100 || !got.Sessions[0].New || got.Sessions[1].New || !got.Sessions[1].Archived || got.Sessions[99].SessionID != sessions[99].id || slices.ContainsFunc(got.Sessions, func(v metricsSessionRow) bool { return v.Title == sessions[100].title }) {
		t.Fatalf("session detail exceeded cap or lost metadata: %d rows", len(got.Sessions))
	}
	values := []int64{9, 4, 5, 2, 1, 6, 7, 8, 3, 10}
	copyOfInput := slices.Clone(values)
	p50, p90 := percentiles(values)
	if p50 == nil || p90 == nil || *p50 != 5 || *p90 != 9 || !slices.Equal(values, copyOfInput) {
		t.Fatalf("nearest rank changed source data or percentile selection: %v %v %v", p50, p90, values)
	}
	west, err := parseMetricsLocation(" -05:30 ")
	if err != nil || west.String() != "-05:30" {
		t.Fatalf("negative offset = %v / %v", west, err)
	}
	_, offset := from.In(west).Zone()
	if offset != -19800 {
		t.Fatalf("negative half-hour offset = %d", offset)
	}
}
