package chat

import (
	"reflect"
	"testing"
	"time"
)

func TestIntegrationScheduleUpdateRepeatedIntervalsKeepOriginalDueTimeAcrossRoutes(t *testing.T) {
	m, mux := generationSite(t)
	clock := &scheduleTestClock{now: time.Date(2027, time.January, 5, 12, 0, 0, 0, time.UTC)}
	m.schedClock = clock
	initial := sol30Object(t, fiveHTTP(t, mux, "POST", "/api/schedules", map[string]any{"title": "Report", "prompt": "Collect receipts", "triggerType": "interval", "triggerExpr": "60"}, 201)["schedule"])
	id := stringArg(initial, "id")
	if id == "" || initial["nextRunAt"] != float64(clock.now.Add(time.Minute).UnixMilli()) {
		t.Fatal(initial)
	}
	path := "/api/schedules/" + id
	clock.Sleep(55 * time.Second)
	same := i95ChatObjectAction(t, mux, "schedule.update", map[string]any{"id": id, "title": " Report ", "trigger": "every 1m", "enabled": true})
	if !reflect.DeepEqual(initial, same) {
		t.Fatalf("unchanged interval moved from %v to %v", initial, same)
	}
	check := func(want map[string]any) {
		t.Helper()
		read := fiveHTTP(t, mux, "GET", path, nil, 200)["schedule"]
		if !reflect.DeepEqual(want, read) {
			t.Fatalf("stored schedule differs: %v / %v", want, read)
		}
		assertDeliveryCount(t, m, "SELECT count(*) FROM schedules WHERE id=? AND next_run_at=? AND updated_at=?", 1, id, want["nextRunAt"], want["updatedAt"])
	}
	check(initial)
	paused := sol30Object(t, fiveHTTP(t, mux, "PATCH", path, map[string]bool{"enabled": false}, 200)["schedule"])
	if paused["enabled"] != false || paused["nextRunAt"] != float64(0) || paused["updatedAt"] != float64(clock.now.UnixMilli()) {
		t.Fatal(paused)
	}
	clock.Sleep(time.Minute)
	fiveHTTP(t, mux, "PATCH", path, map[string]bool{"enabled": false}, 200)
	check(paused)
	resumed := i95ChatObjectAction(t, mux, "schedule.update", map[string]any{"id": id, "enabled": true, "trigger": "every 2m"})
	if resumed["enabled"] != true || resumed["nextRunAt"] != float64(clock.now.Add(2*time.Minute).UnixMilli()) {
		t.Fatal(resumed)
	}
	clock.Sleep(time.Minute)
	fiveHTTP(t, mux, "PATCH", path, map[string]any{"trigger": map[string]any{"type": "interval", "expr": 120}}, 200)
	check(resumed)
}
