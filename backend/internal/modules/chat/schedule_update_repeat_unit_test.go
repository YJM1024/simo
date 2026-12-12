package chat

import (
	"testing"
	"time"
)

func TestUnitScheduleUpdateRepeatedIntervalsPreserveNextFireAndLastRun(t *testing.T) {
	f, clock := unitSchedule(t)
	s := Schedule{ID: "daily", SessionID: "main", Title: "Report", Prompt: "Collect receipts",
		Trigger: ScheduleTrigger{Type: scheduleInterval, Expr: "60"}, Enabled: true, NextRunAt: clock.now.Add(time.Minute).UnixMilli(),
		LastRunAt: clock.now.Add(-time.Minute).UnixMilli(), LastStatus: "done", RunCount: 8, UpdatedAt: clock.now.UnixMilli()}
	normalizeScheduleView(&s)
	clock.Sleep(55 * time.Second)
	for _, enabled := range []bool{true, false} {
		if !enabled {
			s.Enabled = false
			s.NextRunAt = 0
		}
		scheduleTestGet(f, s)
		scheduleTestGet(f, s)
		got, err := f.m.executeAction(t.Context(), "main", "schedule.update", map[string]any{"id": s.ID, "title": "  Report ", "trigger": "every 1m", "enabled": enabled})
		if err != nil || got != s {
			t.Fatal(got, s, err)
		}
	}
}
