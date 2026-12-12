package chat

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	coretask "simo/internal/core/task"
)

func TestIntegrationTaskActionValidationKeepsPendingWorkAndAcceptsCorrectedCalls(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Agenda")
	task, err := m.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: owner, Title: "Review speaking order"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		args   map[string]any
		status int
		code   string
	}{
		{"task.list", map[string]any{"status": []string{"queued"}}, 400, "invalid_task_status"},
		{"task.get", map[string]any{"id": " "}, 400, "INVALID_ACTION_ARGS"},
		{"task.get", map[string]any{"id": task.ID + "-expired"}, 404, "NOT_FOUND"},
		{"task.cancel", map[string]any{"id": task.ID + "-expired"}, 404, "NOT_FOUND"},
		{"task.retry", map[string]any{"id": task.ID}, 409, "task_state_conflict"},
		{"session.tasks", map[string]any{"limit": 10}, 400, "INVALID_ACTION_ARGS"},
		{"session.task.get", map[string]any{"sessionId": owner}, 400, "INVALID_ACTION_ARGS"},
		{"session.task.cancel", map[string]any{"taskId": task.ID}, 400, "INVALID_ACTION_ARGS"},
		{"session.task.cancel", map[string]any{"sessionId": owner, "taskId": task.ID, "scope": "all"}, 400, "invalid_argument"},
		{"session.task.retry", map[string]any{"taskId": task.ID}, 400, "INVALID_ACTION_ARGS"},
		{"session.task.retry", map[string]any{"sessionId": owner, "taskId": task.ID}, 409, "task_state_conflict"},
		{"task.graph", map[string]any{}, 400, "INVALID_ACTION_ARGS"},
		{"task.plan.propose", map[string]any{"sessionId": owner, "requestText": "  "}, 400, "INVALID_ACTION_ARGS"},
		{"task.plan.propose", map[string]any{"sessionId": owner, "requestText": "Prepare a report", "steps": "one, two"}, 400, "INVALID_ACTION_ARGS"},
		{"workflow.members", map[string]any{"sessionId": owner}, 400, "INVALID_ACTION_ARGS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := fiveHTTP(t, mux, "POST", "/api/actions/"+tc.name, tc.args, tc.status)
			sol30ErrorCode(t, response, tc.code)
			if response["data"] != nil || strings.Contains(sol30JSON(t, response), task.Title) {
				t.Fatal(response)
			}
		})
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM tasks WHERE id=? AND session_id=? AND attempt=? AND status=?", 1, task.ID, owner, task.Attempt, task.Status)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM task_plans WHERE session_id=?", 0, owner)
	got := i95ChatObjectAction(t, mux, "task.get", map[string]any{"id": task.ID})
	if got["id"] != task.ID || got["title"] != task.Title {
		t.Fatal(got)
	}
	accepted := i95ChatObjectAction(t, mux, "task.plan.propose", map[string]any{"sessionId": owner,
		"requestText": "1. Prepare agenda 2. Confirm invitations 3. Review the schedule",
		"steps":       []string{"Prepare agenda", "Confirm invitations", "Review the schedule"}})
	if accepted["requiresConfirmation"] != true {
		t.Fatal(accepted)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM task_plans WHERE session_id=? AND status='pending'", 1, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM tasks WHERE session_id=?", 1, owner)
}

func TestIntegrationScheduleActionRejectsStaleReferenceAndRecoversAfterCommitFailure(t *testing.T) {
	m, mux := generationSite(t)
	// The normal dispatcher waits three seconds after delivery for approvals.
	// Advance the module's clock through that grace period without changing it.
	m.schedClock = &scheduleTestClock{now: time.Date(2034, time.March, 5, 9, 0, 0, 0, time.UTC)}
	args := map[string]any{"sessionId": "main", "title": "Prepare notes", "prompt": "Check dates", "trigger": "every 1h"}
	schedule := i95ChatObjectAction(t, mux, "schedule.create", args)
	id := stringArg(schedule, "id")
	if id == "" {
		t.Fatal(schedule)
	}
	for _, name := range []string{"schedule.update", "schedule.run-now"} {
		missing := fiveHTTP(t, mux, "POST", "/api/actions/"+name, map[string]any{"id": id + "-missing", "title": "Postpone"}, 404)
		sol30ErrorCode(t, missing, "NOT_FOUND")
	}
	original := i95ChatObjectAction(t, mux, "schedule.get", map[string]any{"id": id})
	patch := map[string]any{"id": id, "title": "Check guest list"}
	i95ChatExec(t, m, "CREATE TRIGGER deny_schedule BEFORE UPDATE ON schedules BEGIN SELECT RAISE(ABORT,'held storage'); END")
	failed := fiveHTTP(t, mux, "POST", "/api/actions/schedule.update", patch, 500)
	sol30ErrorCode(t, failed, "ACTION_INTERNAL")
	if failed["data"] != nil || strings.Contains(sol30JSON(t, failed), "held storage") {
		t.Fatal(failed)
	}
	i95ChatExec(t, m, "DROP TRIGGER deny_schedule")
	i95ChatExec(t, m, "CREATE TRIGGER deny_fire BEFORE INSERT ON schedule_fires BEGIN SELECT RAISE(ABORT,'held storage'); END")
	failed = fiveHTTP(t, mux, "POST", "/api/actions/schedule.run-now", map[string]any{"id": id}, 503)
	sol30ErrorCode(t, failed, "SCHEDULE_UNAVAILABLE")
	if failed["data"] != nil || strings.Contains(sol30JSON(t, failed), "held storage") {
		t.Fatal(failed)
	}
	i95ChatExec(t, m, "DROP TRIGGER deny_fire")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 0, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id=?", 0, id)
	if after := i95ChatObjectAction(t, mux, "schedule.get", map[string]any{"id": id}); !reflect.DeepEqual(after, original) {
		t.Fatal(after, original)
	}
	if updated := i95ChatObjectAction(t, mux, "schedule.update", patch); updated["title"] != patch["title"] {
		t.Fatal(updated)
	}
	delivered := make(chan string, 1)
	m.schedTurn = func(_ context.Context, sid, prompt string) error { delivered <- sid + "/" + prompt; return nil }
	if result := i95ChatObjectAction(t, mux, "schedule.run-now", map[string]any{"id": id}); result["scheduleId"] != id {
		t.Fatal(result)
	}
	select {
	case got := <-delivered:
		if got != "main/Check dates" {
			t.Fatal(got)
		}
	case <-time.After(time.Second):
		t.Fatal("corrected schedule was not dispatched")
	}
	until := time.Now().Add(time.Second)
	for {
		record, err := m.getSchedule(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if record.LastStatus == "done" && record.RunCount == 1 {
			break
		}
		if time.Now().After(until) {
			t.Fatal(record)
		}
		time.Sleep(time.Millisecond)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 1, id)
}
