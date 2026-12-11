package chat

import (
	"errors"
	"net/http"
	"testing"
	"time"

	coresession "simo/internal/core/session"
)

func TestUnitScheduleActionUsesTheExistingTypedTriggerContract(t *testing.T) {
	for _, sample := range []struct {
		label      string
		value      any
		kind, expr string
	}{
		{"documented interval", "  every   1h ", "interval", "3600"},
		{"cron shorthand", "cron 0 9 * * 1", "cron", "0 9 * * 1"},
		{"typed single run", map[string]any{"type": "once", "expr": "2032-12-18T09:30:00Z"}, "once", "2032-12-18T09:30:00Z"},
		{"typed numeric interval", map[string]any{"type": "interval", "expr": 60}, "interval", "60"},
	} {
		t.Run(sample.label, func(t *testing.T) {
			input, err := scheduleInputForAction("selected-session", map[string]any{"trigger": sample.value, "timezone": "UTC", "prompt": "check ledger"})
			if err != nil || input.SessionID != "selected-session" || !input.useExistingSession || input.Prompt != "check ledger" {
				t.Fatalf("action did not honor the selected session and payload: %+v (%v)", input, err)
			}
			trigger, err := scheduleTriggerFromInput(input)
			if err != nil || trigger.Type != sample.kind || trigger.Expr != sample.expr || trigger.Timezone != "UTC" {
				t.Fatalf("schedule validator saw %+v (%v)", trigger, err)
			}
		})
	}
	for _, value := range []any{"every", "every 500ms", "every 0s", 123} {
		if _, err := scheduleInputForAction("selected-session", map[string]any{"trigger": value}); !errors.Is(err, errScheduleInvalid) {
			t.Errorf("invalid trigger %v reached schedule validation: %v", value, err)
		}
	}
}

func TestUnitScheduleActionKeepsItsSelectedSessionAndRejectsReadOnlyScopes(t *testing.T) {
	f, clock := unitSchedule(t)
	args := map[string]any{"prompt": "review receipts", "trigger": "every 1h", "timezone": "UTC"}
	for _, invalid := range []map[string]any{
		{"trigger": "every 500ms", "prompt": "review receipts"},
		{"trigger": "every 1h", "prompt": "   "},
	} {
		var refusal *actionError
		if _, err := f.m.executeAction(t.Context(), "chosen-session", "schedule.create", invalid); !errors.As(err, &refusal) || refusal.Code != "INVALID_ACTION_ARGS" {
			t.Fatalf("invalid schedule action returned %v", err)
		}
	}
	for _, sample := range []struct {
		scope  unitP9Sessions
		status int
	}{
		{unitP9Sessions{err: coresession.ErrNotFound}, http.StatusNotFound},
		{unitP9Sessions{session: coresession.Session{Archived: 1}}, http.StatusConflict},
	} {
		f.m.sessions = sample.scope
		var refusal *actionError
		if _, err := f.m.executeAction(t.Context(), "chosen-session", "schedule.create", args); !errors.As(err, &refusal) || refusal.Status != sample.status {
			t.Fatalf("inaccessible schedule scope yielded %v, want HTTP %d", err, sample.status)
		}
	}
	f.m.sessions = unitP9Sessions{session: coresession.Session{ID: "chosen-session"}}
	now := clock.now.UnixMilli()
	id := &sol30GeneratedID{prefix: "sch-"}
	f.write("INSERT INTO schedules", id, "chosen-session", "定时任务", scheduleInterval, "3600", "UTC", "review receipts", 1,
		clock.now.Add(time.Hour).UnixMilli(), "pending", now, now)
	result, err := f.m.executeAction(t.Context(), "chosen-session", "schedule.create", args)
	receipt, ok := result.(Schedule)
	if err != nil || !ok || receipt.ID != id.id || receipt.SessionID != "chosen-session" || receipt.Trigger.Expr != "3600" {
		t.Fatalf("typed schedule creation yielded %+v (%v)", result, err)
	}
}
