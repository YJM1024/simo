package chat

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestIntegrationScheduleActionsReadUpdateRunAndDeletePersistentRecords(t *testing.T) {
	m, mux := generationSite(t)
	clock := &scheduleTestClock{now: time.Date(2034, time.March, 5, 9, 0, 0, 0, time.UTC), after: make(chan time.Time)}
	m.schedClock = clock
	turnStarted := make(chan struct{}, 1)
	m.schedTurn = func(_ context.Context, sessionID, prompt string) error {
		if sessionID != "main" || prompt != "run from the action" {
			return errors.New("schedule action changed its configured target")
		}
		turnStarted <- struct{}{}
		return nil
	}

	created := fiveHTTP(t, mux, http.MethodPost, "/api/schedules", map[string]any{
		"sessionId": "main", "title": "Action schedule", "prompt": "run from the action",
		"trigger": map[string]any{"type": "interval", "expr": "3600", "timezone": "UTC"},
	}, http.StatusCreated)
	schedule := sol30Object(t, created["schedule"])
	id := stringArg(schedule, "id")
	if id == "" {
		t.Fatalf("public schedule create returned no ID: %v", created)
	}

	legacyRead := fiveHTTP(t, mux, http.MethodGet, "/api/schedules/"+id, nil, http.StatusOK)
	actionRead := i95ChatObjectAction(t, mux, "schedule.get", map[string]any{"id": id})
	if actionRead["id"] != id || actionRead["sessionId"] != "main" || actionRead["triggerExpr"] != "3600" {
		t.Fatalf("schedule.get lost its persisted record: %v", actionRead)
	}
	if legacySchedule := sol30Object(t, legacyRead["schedule"]); legacySchedule["id"] != actionRead["id"] || legacySchedule["nextRunAt"] != actionRead["nextRunAt"] {
		t.Fatalf("legacy and action readers disagree: legacy=%v action=%v", legacySchedule, actionRead)
	}

	updated := i95ChatObjectAction(t, mux, "schedule.update", map[string]any{
		"id": id, "title": "Updated action schedule", "prompt": "run from the action",
	})
	if updated["id"] != id || updated["title"] != "Updated action schedule" {
		t.Fatalf("schedule.update did not return the durable update: %v", updated)
	}
	legacyAfterUpdate := sol30Object(t, fiveHTTP(t, mux, http.MethodGet, "/api/schedules/"+id, nil, http.StatusOK)["schedule"])
	if legacyAfterUpdate["title"] != updated["title"] || legacyAfterUpdate["updatedAt"] != updated["updatedAt"] {
		t.Fatalf("schedule.update is not visible through the original route: %v", legacyAfterUpdate)
	}

	if ran := i95ChatObjectAction(t, mux, "schedule.run-now", map[string]any{"id": id}); ran["ok"] != true || ran["scheduleId"] != id {
		t.Fatalf("schedule.run-now returned no durable acceptance: %v", ran)
	}
	select {
	case <-turnStarted:
	case <-time.After(time.Second):
		t.Fatal("schedule.run-now did not dispatch the configured session turn")
	}
	deadline := time.Now().Add(time.Second)
	for {
		finished, err := m.getSchedule(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if finished.LastStatus == "done" {
			if finished.RunCount != 1 {
				t.Fatalf("manual action was not claimed exactly once: %+v", finished)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("manual action did not persist its completion receipt: %+v", finished)
		}
		time.Sleep(time.Millisecond)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 1, id)

	deleted := i95ChatObjectAction(t, mux, "schedule.delete", map[string]any{"id": id})
	if deleted["ok"] != true {
		t.Fatalf("schedule.delete returned no durable acknowledgement: %v", deleted)
	}
	fiveHTTP(t, mux, http.MethodGet, "/api/schedules/"+id, nil, http.StatusNotFound)
	if _, err := m.getSchedule(t.Context(), id); err != errScheduleNotFound {
		t.Fatalf("deleted schedule remains in storage: %v", err)
	}
	if _, err := m.executeAction(t.Context(), "main", "schedule.delete", map[string]any{"id": id}); err == nil {
		t.Fatal("repeated delete reported success for an absent schedule")
	}

	foreign := i95ChatSession(t, mux, "main", "Foreign schedule owner")
	foreignSchedule, err := m.createSchedule(t.Context(), scheduleInput{
		SessionID: foreign, Title: "Foreign record", Prompt: "never expose this",
		Trigger: &ScheduleTrigger{Type: scheduleInterval, Expr: "3600", Timezone: "UTC"}, useExistingSession: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var hidden *actionError
	if _, err := m.executeAction(t.Context(), "main", "schedule.get", map[string]any{"id": foreignSchedule.ID}); !errors.As(err, &hidden) || hidden.Status != http.StatusNotFound {
		t.Fatalf("foreign schedule was not hidden: %v", err)
	}
}

func TestIntegrationScheduleMutationsRejectForeignAndInvalidInputsWithoutSideEffects(t *testing.T) {
	m, mux := generationSite(t)
	foreign := i95ChatSession(t, mux, "main", "Foreign schedule action owner")
	schedule, err := m.createSchedule(t.Context(), scheduleInput{
		SessionID: foreign, Title: "Private schedule", Prompt: "private prompt",
		Trigger: &ScheduleTrigger{Type: scheduleInterval, Expr: "3600", Timezone: "UTC"}, useExistingSession: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"schedule.update", "schedule.delete", "schedule.run-now"} {
		t.Run(name, func(t *testing.T) {
			args := map[string]any{"id": schedule.ID}
			if name == "schedule.update" {
				args["title"] = "attempted foreign update"
			}
			response := fiveHTTP(t, mux, http.MethodPost, "/api/actions/"+name, args, http.StatusNotFound)
			sol30ErrorCode(t, response, "NOT_FOUND")
		})
	}
	unchanged, err := m.getSchedule(t.Context(), schedule.ID)
	if err != nil || unchanged.Title != "Private schedule" || unchanged.RunCount != 0 {
		t.Fatalf("foreign mutation changed the persisted schedule: %+v / %v", unchanged, err)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 0, schedule.ID)

	owned, err := m.createSchedule(t.Context(), scheduleInput{
		SessionID: "main", Title: "Valid schedule", Prompt: "original prompt",
		Trigger: &ScheduleTrigger{Type: scheduleInterval, Expr: "3600", Timezone: "UTC"}, useExistingSession: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	response := fiveHTTP(t, mux, http.MethodPost, "/api/actions/schedule.update", map[string]any{
		"id": owned.ID, "trigger": "every 0s",
	}, http.StatusBadRequest)
	sol30ErrorCode(t, response, "INVALID_ACTION_ARGS")
	stillValid, err := m.getSchedule(t.Context(), owned.ID)
	if err != nil || stillValid.Trigger.Expr != "3600" || stillValid.Title != "Valid schedule" {
		t.Fatalf("invalid update damaged the existing schedule: %+v / %v", stillValid, err)
	}
}
