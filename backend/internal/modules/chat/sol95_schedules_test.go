package chat

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coreSession "simo/internal/core/session"
)

type scheduleTestClock struct {
	now   time.Time
	slept []time.Duration
	after chan time.Time
}

func (c *scheduleTestClock) Now() time.Time { return c.now }

func (c *scheduleTestClock) After(time.Duration) <-chan time.Time { return c.after }

func (c *scheduleTestClock) Sleep(delay time.Duration) {
	c.slept = append(c.slept, delay)
	c.now = c.now.Add(delay)
}

func unitSchedule(t *testing.T) (loopFixture, *scheduleTestClock) {
	t.Helper()
	f := unitLoop(t)
	simTime := &scheduleTestClock{now: time.Date(2026, time.January, 5, 10, 0, 0, 0, time.UTC)}
	f.m.schedClock = simTime
	return f, simTime
}

func scheduleTestRow(s Schedule) *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id", "session_id", "title", "trigger_type", "trigger_expr", "timezone", "prompt", "enabled",
		"next_run_at", "last_run_at", "last_status", "run_count", "created_at", "updated_at",
	}).AddRow(s.ID, s.SessionID, s.Title, s.Trigger.Type, s.Trigger.Expr, s.Trigger.Timezone, s.Prompt, boolInt(s.Enabled),
		s.NextRunAt, s.LastRunAt, s.LastStatus, s.RunCount, s.CreatedAt, s.UpdatedAt)
}

func scheduleTestGet(f loopFixture, s Schedule) *sqlmock.ExpectedQuery {
	return f.sql.ExpectQuery("FROM schedules WHERE id =").WithArgs(s.ID).WillReturnRows(scheduleTestRow(s))
}

func expectPendingScheduleReceipts(f loopFixture) *sqlmock.ExpectedQuery {
	f.sql.ExpectQuery("FROM schedule_run_intents intent").WithArgs(f.m.scheduleWorkerID()).
		WillReturnRows(sqlmock.NewRows([]string{"schedule_id", "due_at", "run_at", "session_id", "title"}))
	return f.sql.ExpectQuery("FROM schedule_receipts WHERE published=0")
}

func scheduleReceiptRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"schedule_id", "due_at", "run_at", "message_id", "session_id", "text", "created_at", "pause", "status"})
}

func expectScheduleIntent(f loopFixture, s Schedule, due, run int64) {
	f.record("INSERT INTO schedule_run_intents", s.ID, due, run, f.m.scheduleWorkerID())
}

func expectScheduleIntentClosure(f loopFixture, s Schedule, due int64) {
	f.record("DELETE FROM schedule_run_intents", s.ID, due, s.LastRunAt)
}

func expectScheduleReceiptStage(f loopFixture, s Schedule, due int64, id, text, at driver.Value, pause bool) *sqlmock.ExpectedExec {
	f.sql.ExpectBegin()
	expectScheduleIntentClosure(f, s, due)
	return f.sql.ExpectExec("INSERT INTO schedule_receipts").WithArgs(s.ID, due, s.LastRunAt, id, s.SessionID, text, at, boolInt(pause),
		"failed", s.ID, s.SessionID)
}

func expectScheduleReceiptPause(f loopFixture, s Schedule, at driver.Value) {
	f.record("UPDATE schedules SET enabled=0, next_run_at=0", at, s.ID, s.LastRunAt)
}

func expectScheduleReceiptPublish(f loopFixture, s Schedule, id, text, at driver.Value, pause bool) {
	f.sql.ExpectBegin()
	f.record("UPDATE schedule_receipts SET published=1", id)
	f.record("INSERT INTO messages", id, s.SessionID, RoleAgent, text, at, StatusDone, "", "", "", "", CategoryProgress, "")
	f.record("UPDATE schedules SET last_status =", "failed", at, pause, pause, s.ID, s.LastRunAt)
}

func expectScheduleSilentCompletion(f loopFixture, s Schedule, due, at int64, status string) {
	f.sql.ExpectBegin()
	expectScheduleIntentClosure(f, s, due)
	f.record("UPDATE schedules SET last_status =", status, at, s.ID, s.LastRunAt)
	f.sql.ExpectCommit()
}

func TestUnitSol95ScheduleCalendarKeepsZoneAndRecurrence(t *testing.T) {
	now := time.Date(2026, time.January, 5, 10, 0, 30, 0, time.UTC)
	tokyo, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		label, kind, expression, zone string
		want                          time.Time
	}{
		{"RFC3339 instant", scheduleOnce, "2026-01-05T22:30:00+09:00", "UTC", time.Date(2026, 1, 5, 13, 30, 0, 0, time.UTC)},
		{"local once", scheduleOnce, "2026-01-05 22:30:00", "Asia/Tokyo", time.Date(2026, 1, 5, 22, 30, 0, 0, tokyo)},
		{"relative interval", scheduleInterval, "55", "UTC", now.Add(55 * time.Second)},
		{"daily upcoming", scheduleDaily, "20:00", "Asia/Tokyo", time.Date(2026, 1, 5, 20, 0, 0, 0, tokyo)},
		{"daily skipped earlier local time", scheduleDaily, "09:00", "Asia/Tokyo", time.Date(2026, 1, 6, 9, 0, 0, 0, tokyo)},
		{"weekly later today", scheduleWeekly, "MON 10:30", "UTC", time.Date(2026, 1, 5, 10, 30, 0, 0, time.UTC)},
		{"weekly wrap", scheduleWeekly, "1T10:00", "UTC", time.Date(2026, 1, 12, 10, 0, 0, 0, time.UTC)},
		{"weekly Sunday", scheduleWeekly, "7|10:01", "UTC", time.Date(2026, 1, 11, 10, 1, 0, 0, time.UTC)},
		{"cron honors step and ranges", scheduleCron, "*/15 18-21 * * *", "Asia/Tokyo", time.Date(2026, 1, 5, 19, 15, 0, 0, tokyo)},
		{"cron accepts weekday from either restricted calendar field", scheduleCron, "15 10 28 1 1", "UTC", time.Date(2026, 1, 5, 10, 15, 0, 0, time.UTC)},
		{"cron accepts day-of-month from either restricted calendar field", scheduleCron, "15 10 6 1 0", "UTC", time.Date(2026, 1, 6, 10, 15, 0, 0, time.UTC)},
	} {
		t.Run(tc.label, func(t *testing.T) {
			got, err := nextScheduleTime(ScheduleTrigger{Type: tc.kind, Expr: tc.expression, Timezone: tc.zone}, now, 0)
			if err != nil || got != tc.want.UnixMilli() {
				t.Fatalf("next run = %v (%v), want %v", time.UnixMilli(got), err, tc.want)
			}
		})
	}

	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	before := time.Date(2026, time.March, 7, 10, 0, 0, 0, newYork)
	dayAfter, err := nextScheduleTime(ScheduleTrigger{Type: scheduleDaily, Expr: "09:00", Timezone: newYork.String()}, before, 0)
	next := time.UnixMilli(dayAfter)
	if err != nil || !next.Equal(time.Date(2026, time.March, 8, 9, 0, 0, 0, newYork)) || next.Sub(before) != 22*time.Hour {
		t.Fatalf("local wall-clock recurrence drifted on transition day: %v (%v)", next, err)
	}
}

func TestUnitSol95ScheduleRejectsInvalidTimeRules(t *testing.T) {
	now := time.Date(2026, time.January, 5, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ kind, expression, zone, errText string }{
		{"yearly", "data", "UTC", "未知 trigger.type"},
		{scheduleOnce, "bad-date", "UTC", "ISO"},
		{scheduleInterval, "0", "UTC", "正整数"},
		{scheduleInterval, "1.5", "UTC", "正整数"},
		{scheduleDaily, "9", "UTC", "HH:MM"},
		{scheduleDaily, "24:00", "UTC", "HH:MM"},
		{scheduleWeekly, "1", "UTC", "ISO 周几"},
		{scheduleWeekly, "unknown 09:00", "UTC", "周几需为"},
		{scheduleWeekly, "8 09:00", "UTC", "周几需为"},
		{scheduleWeekly, "2 08:60", "UTC", "HH:MM"},
		{scheduleCron, "* * * *", "UTC", "五段"},
		{scheduleCron, ",1 * * * *", "UTC", "字段非法"},
		{scheduleCron, "*/0 * * * *", "UTC", "step 非法"},
		{scheduleCron, "1-x * * * *", "UTC", "范围非法"},
		{scheduleCron, "x * * * *", "UTC", "值非法"},
		{scheduleCron, "* 24 * * *", "UTC", "越界"},
		{scheduleCron, "* * 0 * *", "UTC", "越界"},
		{scheduleCron, "* * * 13 *", "UTC", "越界"},
		{scheduleCron, "* * * * 7", "UTC", "越界"},
		{scheduleCron, "0 10 31 2 *", "UTC", "无匹配"},
		{scheduleDaily, "09:00", "Invalid/Zone", "unknown time zone"},
	} {
		t.Run(tc.kind+"/"+tc.expression+"/"+tc.zone, func(t *testing.T) {
			got, err := nextScheduleTime(ScheduleTrigger{Type: tc.kind, Expr: tc.expression, Timezone: tc.zone}, now, 0)
			if err == nil || !strings.Contains(err.Error(), tc.errText) || got != 0 {
				t.Fatalf("invalid rule yielded %v (%v), want %s", got, err, tc.errText)
			}
		})
	}
	trigger, err := scheduleTriggerFromInput(scheduleInput{Trigger: &ScheduleTrigger{Type: " DAILY ", Expr: " 09:30 "}, Timezone: " local "})
	if err != nil || trigger != (ScheduleTrigger{Type: scheduleDaily, Expr: "09:30", Timezone: "local"}) {
		t.Fatalf("normalized trigger = %+v (%v)", trigger, err)
	}
	for _, tc := range []struct{ raw, expression string }{
		{`{"type":"interval","expr":90}`, "90"},
		{`{"type":"interval","expr":"900"}`, "900"},
		{`{"type":"interval","expr":null}`, ""},
	} {
		if err := json.Unmarshal([]byte(tc.raw), &trigger); err != nil || trigger.Type != scheduleInterval || trigger.Expr != tc.expression {
			t.Fatalf("trigger payload %s = %+v (%v)", tc.raw, trigger, err)
		}
	}
}

func TestUnitSol95ScheduleHTTPPersistsAndProjectsCRUD(t *testing.T) {
	f, simTime := unitSchedule(t)
	now := simTime.now.UnixMilli()
	id := &sol30GeneratedID{prefix: "sch-"}
	f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "main"}}}
	f.write("INSERT INTO schedules", id, "main", "定时任务", scheduleInterval, "90", "UTC", "review invoices", 1,
		simTime.now.Add(90*time.Second).UnixMilli(), "pending", now, now)
	create := sol30Object(t, sol30Request(t, f.m, "POST", "/api/schedules",
		`{"trigger":{"type":"INTERVAL","expr":90,"timezone":"UTC"},"prompt":" review invoices "}`, "", 201)["schedule"])
	if create["id"] != id.id || create["sessionId"] != "main" || create["enabled"] != true ||
		create["nextRunAt"] != float64(simTime.now.Add(90*time.Second).UnixMilli()) ||
		create["lastStatus"] != "pending" || create["triggerExpr"] != "90" ||
		sol30Object(t, create["trigger"])["expr"] != "90" {
		t.Fatalf("schedule creation result = %v", create)
	}

	schedule := Schedule{ID: id.id, SessionID: "main", Title: "定时任务",
		Trigger: ScheduleTrigger{Type: scheduleInterval, Expr: "90", Timezone: "UTC"},
		Enabled: true, Prompt: "review invoices", NextRunAt: simTime.now.Add(90 * time.Second).UnixMilli(),
		CreatedAt: now, UpdatedAt: now, LastStatus: "pending"}
	path := "/api/schedules/" + id.id
	scheduleTestGet(f, schedule)
	get := sol30Object(t, sol30Request(t, f.m, "GET", path, "", "", 200)["schedule"])
	if !reflect.DeepEqual(get, create) {
		t.Fatalf("fetched row diverges from created row: got %v want %v", get, create)
	}
	f.sql.ExpectQuery("FROM schedules ORDER BY created_at DESC").WillReturnRows(scheduleTestRow(schedule)).RowsWillBeClosed()
	list := sol30Request(t, f.m, "GET", "/api/schedules", "", "", 200)["schedules"].([]any)
	if len(list) != 1 || !reflect.DeepEqual(list[0], get) {
		t.Fatalf("schedule catalog = %v", list)
	}

	scheduleTestGet(f, schedule)
	f.sql.ExpectBegin()
	f.sql.ExpectQuery("UPDATE schedules SET title =").WithArgs("Review summary", scheduleDaily, "20:00", "UTC", "check results",
		0, int64(0), now, id.id).
		WillReturnRows(sqlmock.NewRows([]string{"last_run_at", "last_status", "run_count"}).AddRow(0, "pending", 0))
	f.sql.ExpectCommit()
	patch := sol30Object(t, sol30Request(t, f.m, "PATCH", path,
		`{"title":" Review summary ","prompt":" check results ","triggerType":"daily","triggerExpr":"20:00","timezone":"UTC","enabled":false}`, "", 200)["schedule"])
	if patch["title"] != "Review summary" || patch["triggerType"] != scheduleDaily || patch["nextRunAt"] != float64(0) || patch["enabled"] != false {
		t.Fatalf("schedule pause changed wrong fields: %v", patch)
	}
	schedule.Enabled = false
	schedule.NextRunAt = 0
	schedule.Title, schedule.Prompt = "Review summary", "check results"
	schedule.Trigger = ScheduleTrigger{Type: scheduleDaily, Expr: "20:00", Timezone: "UTC"}
	scheduleTestGet(f, schedule)
	next := time.Date(2026, time.January, 5, 20, 0, 0, 0, time.UTC).UnixMilli()
	f.sql.ExpectBegin()
	f.sql.ExpectQuery("UPDATE schedules SET title =").WithArgs(schedule.Title, scheduleDaily, "20:00", "UTC", schedule.Prompt, 1,
		next, now, id.id).
		WillReturnRows(sqlmock.NewRows([]string{"last_run_at", "last_status", "run_count"}).AddRow(now-5, "done", 1))
	f.sql.ExpectCommit()
	enabled := sol30Object(t, sol30Request(t, f.m, "PATCH", path, `{"enabled":true}`, "", 200)["schedule"])
	if enabled["nextRunAt"] != float64(next) || enabled["enabled"] != true || enabled["triggerExpr"] != "20:00" ||
		enabled["lastStatus"] != "done" || enabled["runCount"] != float64(1) {
		t.Fatalf("enabling did not recompute next run: %v", enabled)
	}
	scheduleTestGet(f, schedule)
	f.write(regexp.QuoteMeta("DELETE FROM schedules WHERE id = ?"), id.id)
	if deleted := sol30Request(t, f.m, "DELETE", path, "", "", 200); deleted["ok"] != true {
		t.Fatalf("delete did not acknowledge commit: %v", deleted)
	}
}

func TestUnitSol95ScheduleHTTPValidatesAndPreservesStorageFailures(t *testing.T) {
	f, simTime := unitSchedule(t)
	path := "/api/schedules"
	for _, tc := range []struct{ body, message string }{
		{"{", "JSON"},
		{`{"trigger":[]}`, "JSON"},
		{`{"prompt":"check invoices"}`, "trigger.type 不能为空"},
		{`{"trigger":{"type":"invalid","expr":"1"},"prompt":"check invoices"}`, "只支持"},
		{`{"trigger":{"type":"once"},"prompt":"check invoices"}`, "trigger.expr"},
		{`{"trigger":{"type":"once","expr":"2026-02-24T09:00","timezone":"Invalid/Zone"},"prompt":"check invoices"}`, "时区非法"},
		{`{"trigger":{"type":"cron","expr":"* * *"},"prompt":"check invoices"}`, "五段"},
		{`{"trigger":{"type":"interval","expr":75},"prompt":"   "}`, "prompt 不能为空"},
	} {
		t.Run(tc.message, func(t *testing.T) {
			got := sol30Request(t, f.m, "POST", path, tc.body, "", 400)
			if text, ok := got["error"].(string); !ok || !strings.Contains(text, tc.message) {
				t.Fatalf("expected validation message %q, got %v", tc.message, got)
			}
		})
	}
	for _, spec := range []struct{ method, suffix, body string }{
		{"GET", "/absent", ""}, {"DELETE", "/absent", ""}, {"PATCH", "/absent", "{}"}, {"POST", "/absent/run-now", ""},
	} {
		f.sql.ExpectQuery("FROM schedules WHERE id =").WithArgs("absent").WillReturnError(sql.ErrNoRows)
		notFound := sol30Request(t, f.m, spec.method, path+spec.suffix, spec.body, "", 404)
		if notFound["code"] != "not_found" || notFound["schedule"] != nil {
			t.Fatalf("missing schedule returned a projection: %v", notFound)
		}
	}
	if r := sol30Request(t, f.m, "PATCH", path+"/s", `{"trigger":[1]}`, "", 400); r["code"] != "bad_request" {
		t.Fatalf("invalid patch = %v", r)
	}
	s := Schedule{ID: "s", SessionID: "main", Trigger: ScheduleTrigger{Type: scheduleInterval, Expr: "90", Timezone: "UTC"}}
	scheduleTestGet(f, s)
	if r := sol30Request(t, f.m, "PATCH", path+"/s", `{"trigger":{"type":"weekly","expr":"9 10:00"}}`, "", 400); r["code"] != "bad_request" {
		t.Fatalf("invalid trigger patch = %v", r)
	}
	scheduleTestGet(f, s)
	f.writeError("DELETE FROM schedules")
	if r := sol30Request(t, f.m, "DELETE", path+"/s", "", "", 500); r["code"] != "internal" {
		t.Fatalf("failed delete returned %v", r)
	}
	f.sql.ExpectQuery("FROM schedules ORDER BY created_at DESC").WillReturnError(errors.New("read unavailable"))
	if r := sol30Request(t, f.m, "GET", path, "", "", 500); r["code"] != "internal" {
		t.Fatalf("unavailable list = %v", r)
	}
	f.sql.ExpectQuery("FROM schedules ORDER BY created_at DESC").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("bad"))
	if r := sol30Request(t, f.m, "GET", path, "", "", 500); r["schedules"] != nil {
		t.Fatalf("malformed list row escaped: %v", r)
	}
	f.m.sessions = &sol30SessionPort{}
	f.write("INSERT INTO schedules", sqlmock.AnyArg(), "new", "Invoices", scheduleInterval, "90", "",
		"review invoices", 0, int64(0), "pending", simTime.now.UnixMilli(), simTime.now.UnixMilli())
	created := sol30Object(t, sol30Request(t, f.m, "POST", path,
		`{"sessionId":"missing","title":"Invoices","triggerType":"interval","triggerExpr":"90","prompt":"review invoices","enabled":false}`, "", 201)["schedule"])
	if created["sessionId"] != "new" || created["enabled"] != false || created["nextRunAt"] != float64(0) {
		t.Fatalf("schedule failed to provision destination or ignored initial pause: %v", created)
	}
}

func TestUnitSol95ScheduleRecoversMissingRunsAndDeduplicatesClaims(t *testing.T) {
	f, simTime := unitSchedule(t)
	now := simTime.Now().UnixMilli()
	makeSchedule := func(id string, next int64, kind string) Schedule {
		return Schedule{ID: id, SessionID: "main", Enabled: true, Trigger: ScheduleTrigger{Type: kind, Expr: "60", Timezone: "UTC"},
			NextRunAt: next, Prompt: "review invoices"}
	}
	f.sql.ExpectQuery("SELECT id FROM schedules WHERE enabled = 1").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("deleted").AddRow("repair").AddRow("invalid").
			AddRow("already-fired").AddRow("future")).RowsWillBeClosed()
	f.sql.ExpectQuery("FROM schedules WHERE id =").WithArgs("deleted").WillReturnError(sql.ErrNoRows)
	scheduleTestGet(f, makeSchedule("repair", 0, scheduleInterval))
	f.write(regexp.QuoteMeta("UPDATE schedules SET next_run_at = ?, updated_at = ? WHERE id = ?"),
		simTime.now.Add(time.Minute).UnixMilli(), now, "repair")
	scheduleTestGet(f, makeSchedule("invalid", 0, scheduleDaily))
	scheduleTestGet(f, makeSchedule("already-fired", now-1000, scheduleInterval))
	f.sql.ExpectBegin()
	f.sql.ExpectExec("INSERT OR IGNORE INTO schedule_fires").WithArgs("already-fired", now-1000, now).
		WillReturnResult(sqlmock.NewResult(0, 0))
	f.sql.ExpectCommit()
	scheduleTestGet(f, makeSchedule("future", now+10, scheduleInterval))
	f.m.schedTurn = func(context.Context, string, string) error { panic("recovery unexpectedly started a duplicate turn") }
	f.m.recoverSchedules(t.Context())
	if len(f.events.entries) != 0 {
		t.Fatalf("unclaimed recovery emitted user events: %v", f.events.entries)
	}

	dueQuery := "SELECT id FROM schedules WHERE enabled = 1 AND next_run_at > 0 AND next_run_at <="
	expectPendingScheduleReceipts(f).WillReturnRows(scheduleReceiptRows())
	f.sql.ExpectQuery(dueQuery).WithArgs(now).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(nil).AddRow("already-fired").AddRow("future")).RowsWillBeClosed()
	scheduleTestGet(f, makeSchedule("already-fired", now, scheduleInterval))
	f.sql.ExpectBegin()
	f.sql.ExpectExec("INSERT OR IGNORE INTO schedule_fires").WithArgs("already-fired", now, now).
		WillReturnError(errors.New("claim store offline"))
	f.sql.ExpectRollback()
	scheduleTestGet(f, makeSchedule("future", now+10, scheduleInterval))
	ticks := make(chan time.Time, 1)
	ticks <- simTime.now
	close(ticks)
	f.m.runScheduleTicks(t.Context(), ticks)

	f.sql.ExpectQuery(dueQuery).WithArgs(now).WillReturnError(errors.New("schedules offline"))
	f.m.runDueSchedules(t.Context())
	f.sql.ExpectQuery("SELECT id FROM schedules WHERE enabled = 1").WillReturnError(errors.New("recovery unavailable"))
	f.m.recoverSchedules(t.Context())
}

type scheduleCompletionStore struct {
	chatStore
	writes atomic.Int32
	done   chan struct{}
}

func (s *scheduleCompletionStore) Write(ctx context.Context, write func(*sql.Tx) error) error {
	err := s.chatStore.Write(ctx, write)
	if s.writes.Add(1) == 2 {
		close(s.done)
	}
	return err
}

func TestUnitSol95ScheduleDispatchPreservesManualAndAutomaticSemantics(t *testing.T) {
	for _, tc := range []struct {
		label, kind string
		manual      bool
	}{
		{"manual preserves next repeat", scheduleInterval, true},
		{"automatic reschedules recurrence", scheduleInterval, false},
		{"automatic one-off has no next date", scheduleOnce, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f, simTime := unitSchedule(t)
			now := simTime.now.UnixMilli()
			s := Schedule{ID: "schedule-1", SessionID: "invoices", Title: "Invoices", Enabled: true,
				Trigger: ScheduleTrigger{Type: tc.kind, Expr: "120", Timezone: "UTC"}, Prompt: "Review vendor quotes", NextRunAt: now - 100}
			job := &scheduleCompletionStore{chatStore: f.m.store, done: make(chan struct{})}
			f.m.store = job
			attempts := 0
			f.m.schedTurn = func(_ context.Context, session, text string) error {
				if session != s.SessionID || text != s.Prompt {
					t.Errorf("wrong schedule dispatch %s/%s", session, text)
				}
				attempts++
				return nil
			}
			due, next := s.NextRunAt, int64(0)
			if tc.manual {
				due, next = now, s.NextRunAt
				scheduleTestGet(f, s)
			} else if tc.kind == scheduleInterval {
				next = simTime.now.Add(120 * time.Second).UnixMilli()
			}
			f.sql.ExpectBegin()
			f.record("INSERT OR IGNORE INTO schedule_fires", s.ID, due, now)
			f.sql.ExpectQuery("last_status = 'running', run_count = run_count").WithArgs(now, next, now, s.ID, tc.manual, due).
				WillReturnRows(sqlmock.NewRows([]string{"last_run_at"}).AddRow(now))
			expectScheduleIntent(f, s, due, now)
			f.sql.ExpectCommit()
			for range 13 { // t=0 through t=3s, then t=3.25s produces the final observation.
				f.sql.ExpectQuery("SELECT id FROM approvals").WithArgs(s.SessionID, now).WillReturnError(sql.ErrNoRows)
			}
			f.sql.ExpectQuery("SELECT id FROM approvals").WithArgs(s.SessionID, now).WillReturnError(sql.ErrNoRows)
			committed := s
			committed.LastRunAt = now
			expectScheduleSilentCompletion(f, committed, due, simTime.now.Add(3250*time.Millisecond).UnixMilli(), "done")
			if tc.manual {
				resp := sol30Request(t, f.m, "POST", "/api/schedules/"+s.ID+"/run-now", "", "", 200)
				if resp["ok"] != true || resp["scheduleId"] != s.ID {
					t.Fatalf("manual response = %v", resp)
				}
			} else {
				f.m.fireSchedule(s, due, false)
			}
			select {
			case <-job.done:
			case <-time.After(time.Second):
				t.Fatal("schedule worker did not finish scripted dispatch")
			}
			if attempts != 1 || simTime.now.UnixMilli() != now+3250 || len(f.events.entries) != 0 {
				t.Fatalf("unexpected schedule lifecycle: attempts=%d time=%v events=%v", attempts, simTime.now, f.events.entries)
			}
		})
	}
}

func TestUnitSol95ScheduleDeliveryRetriesAndPausesForApproval(t *testing.T) {
	t.Run("failed turn retries twice and writes report before status", func(t *testing.T) {
		f, _ := unitSchedule(t)
		s := Schedule{ID: "stale", SessionID: "owner", Title: "Morning review", Prompt: "核对清单"}
		attempts := 0
		f.m.schedTurn = func(_ context.Context, session, prompt string) error {
			attempts++
			if session != s.SessionID || prompt != s.Prompt {
				t.Fatalf("delivery attempt %d had session %q and prompt %q", attempts, session, prompt)
			}
			return errors.New("回合无法启动")
		}
		report := &sol30CapturedString{}
		receiptID := &sol30GeneratedID{prefix: "msg"}
		expectScheduleReceiptStage(f, s, 0, receiptID, report, sqlmock.AnyArg(), false).WillReturnResult(sqlmock.NewResult(0, 1))
		f.sql.ExpectCommit()
		expectScheduleReceiptPublish(f, s, receiptID, report, sqlmock.AnyArg(), false)
		f.sql.ExpectCommit()
		f.m.deliverSchedule(s, 0, false)
		if attempts != 3 || strings.Count(report.data, "已重试 2 次") != 1 ||
			!strings.Contains(report.data, "回合无法启动") || len(f.events.entries) != 1 ||
			f.events.entries[0].typ != eventlog.TypeMessageCreated {
			t.Fatalf("failed delivery retries or report changed: attempts=%d, %q, events=%v", attempts, report.data, f.events.entries)
		}
	})
	t.Run("pending approval pauses future fires and never approves automatically", func(t *testing.T) {
		f, simTime := unitSchedule(t)
		now := simTime.now.UnixMilli()
		s := Schedule{ID: "needs-approval", SessionID: "owner", Title: "Morning review", Prompt: "发布报告"}
		attempts := 0
		f.m.schedTurn = func(_ context.Context, session, text string) error {
			attempts++
			if session != "owner" || text != "发布报告" {
				t.Fatalf("wrong delivery target %s/%s", session, text)
			}
			return nil
		}
		f.sql.ExpectQuery("SELECT id FROM approvals").WithArgs("owner", now).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("appr-7"))
		report := &sol30CapturedString{}
		receiptID := &sol30GeneratedID{prefix: "msg"}
		expectScheduleReceiptStage(f, s, 0, receiptID, report, now, true).WillReturnResult(sqlmock.NewResult(0, 1))
		expectScheduleReceiptPause(f, s, now)
		f.sql.ExpectCommit()
		expectScheduleReceiptPublish(f, s, receiptID, report, now, true)
		f.sql.ExpectCommit()
		f.m.deliverSchedule(s, 0, false)
		messages := f.events.entries
		if attempts != 1 || len(simTime.slept) != 0 || len(messages) != 1 || messages[0].typ != eventlog.TypeMessageCreated ||
			!strings.Contains(report.data, s.Title) || !strings.Contains(report.data, "approvalId=appr-7") ||
			!strings.Contains(report.data, "已自动暂停") {
			t.Fatalf("approval pause did not preserve the reason: %q, attempts=%d, events=%v", report.data, attempts, messages)
		}
	})
	t.Run("active turn reaches deadline without misreporting success", func(t *testing.T) {
		f, simTime := unitSchedule(t)
		now := simTime.now.UnixMilli()
		s := Schedule{ID: "slow", SessionID: "owner", Title: "Slow task"}
		f.m.schedTurn = func(ctx context.Context, session, text string) error {
			f.m.active["reply"] = &activeTurn{SessionID: session}
			return nil
		}
		for range 180 {
			f.sql.ExpectQuery("SELECT id FROM approvals").WithArgs(s.SessionID, now).WillReturnError(sql.ErrNoRows)
		}
		expectScheduleSilentCompletion(f, s, 0, now+45000, "failed")
		f.m.deliverSchedule(s, 0, false)
		if simTime.Now().UnixMilli() != now+45000 || !f.m.sessionTurnActive(s.SessionID) || len(f.events.entries) != 0 {
			t.Fatalf("scheduled timeout affected active turn or emitted a success report: %+v %v", simTime, f.events.entries)
		}
	})
}

func TestUnitSol95ScheduleStartupAndStopUseParentLifetime(t *testing.T) {
	f, simTime := unitSchedule(t)
	simTime.after = make(chan time.Time, 1)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f.m.startScheduler(ctx)
	f.m.stopScheduler()

	f, simTime = unitSchedule(t)
	simTime.after = make(chan time.Time, 1)
	simTime.after <- simTime.now
	expectPendingScheduleReceipts(f).WillReturnRows(scheduleReceiptRows())
	f.sql.ExpectQuery("SELECT id FROM schedules WHERE enabled = 1").
		WillReturnRows(sqlmock.NewRows([]string{"id"})).RowsWillBeClosed()
	observed := make(chan struct{})
	f.m.store = scheduleObservedQuery{chatStore: f.m.store, observed: observed}
	f.m.startScheduler(nil)
	defer f.m.stopScheduler()
	select {
	case <-observed:
	case <-time.After(time.Second):
		t.Fatal("startup did not attempt schedule recovery after clock notification")
	}
}

type scheduleObservedQuery struct {
	chatStore
	observed chan struct{}
}

func (s scheduleObservedQuery) Query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	rows, err := s.chatStore.Query(ctx, query, args...)
	if query == "SELECT id FROM schedules WHERE enabled = 1" {
		close(s.observed)
	}
	return rows, err
}

func TestUnitSol95SchedulerProductionClockRecoversAndStopsWithinParentLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := unitLoop(t)
		observed := make(chan struct{})
		f.m.store = scheduleObservedQuery{chatStore: f.m.store, observed: observed}
		expectPendingScheduleReceipts(f).WillReturnRows(scheduleReceiptRows())
		f.sql.ExpectQuery("SELECT id FROM schedules WHERE enabled = 1").
			WillReturnRows(sqlmock.NewRows([]string{"id"})).RowsWillBeClosed()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f.m.startScheduler(ctx)
		synctest.Wait()
		select {
		case <-observed:
			t.Fatal("schedule recovery ran before other modules could start")
		default:
		}
		select {
		case <-observed:
		case <-time.After(time.Second):
			t.Fatal("schedule recovery did not run on the production clock")
		}
		cancel()
		f.m.stopScheduler()
		time.Sleep(scheduleTick)
		if len(f.events.entries) != 0 {
			t.Fatalf("stopped scheduler emitted unexpected work: %v", f.events.kinds())
		}
	})
}

func TestUnitSol95ScheduleProductionDispatchReportsArchivedSessionFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := unitLoop(t)
		f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "owner", Title: "Closed review", Archived: 1}}}
		s := Schedule{ID: "review", SessionID: "owner", Title: "Review due", Prompt: "检查凭证"}
		visible := &sol30CapturedString{}
		receiptID := &sol30GeneratedID{prefix: "msg"}
		expectScheduleReceiptStage(f, s, 0, receiptID, visible, sqlmock.AnyArg(), false).WillReturnResult(sqlmock.NewResult(0, 1))
		f.sql.ExpectCommit()
		expectScheduleReceiptPublish(f, s, receiptID, visible, sqlmock.AnyArg(), false)
		f.sql.ExpectCommit()
		f.m.deliverSchedule(s, 0, false)
		if !strings.Contains(visible.data, "会话已归档") || !strings.Contains(visible.data, "已重试 2 次") ||
			!reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeMessageCreated}) {
			t.Fatalf("actual turn entry point ignored archived session or omitted failure notice: %q, events=%v", visible.data, f.events.kinds())
		}
		notice := f.events.entries[0].data.(Message)
		if notice.SessionID != s.SessionID || notice.Role != RoleAgent || notice.Category != CategoryProgress {
			t.Fatalf("schedule failure notice targeted wrong session: %+v", notice)
		}
	})
}
