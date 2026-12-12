package chat

import (
	"net/http"
	"testing"
)

func TestIntegrationScheduleDeleteFailureIsScopedAndRecoversWithoutLosingRecord(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "计划删除恢复")
	foreign := i95ChatSession(t, mux, "main", "其他会话")
	schedule, err := m.createSchedule(t.Context(), scheduleInput{
		SessionID: owner, Title: "受控删除", Prompt: "保留到写入可用后再删除",
		Trigger: &ScheduleTrigger{Type: scheduleInterval, Expr: "3600", Timezone: "UTC"}, useExistingSession: true,
	})
	if err != nil || schedule.ID == "" {
		t.Fatalf("create schedule: %+v / %v", schedule, err)
	}
	args := map[string]any{"sessionId": owner, "id": schedule.ID}

	foreignArgs := map[string]any{"sessionId": foreign, "id": schedule.ID}
	foreignResult := fiveHTTP(t, mux, http.MethodPost, "/api/actions/schedule.delete", foreignArgs, http.StatusNotFound)
	sol30ErrorCode(t, foreignResult, "NOT_FOUND")
	unchanged, err := m.getSchedule(t.Context(), schedule.ID)
	if err != nil || unchanged.SessionID != owner || unchanged.Title != schedule.Title || unchanged.RunCount != 0 {
		t.Fatalf("foreign delete changed the owner record: %+v / %v", unchanged, err)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=?", 0, schedule.ID)

	i95ChatExec(t, m, `CREATE TRIGGER deny_schedule_delete BEFORE DELETE ON schedules
		WHEN OLD.id='`+schedule.ID+`' BEGIN SELECT RAISE(ABORT,'schedule storage temporarily unavailable'); END`)
	failed := fiveHTTP(t, mux, http.MethodPost, "/api/actions/schedule.delete", args, http.StatusInternalServerError)
	sol30ErrorCode(t, failed, "ACTION_INTERNAL")
	afterFailure, err := m.getSchedule(t.Context(), schedule.ID)
	if err != nil || afterFailure.ID != schedule.ID || afterFailure.SessionID != owner ||
		afterFailure.Title != schedule.Title || afterFailure.Enabled != schedule.Enabled || afterFailure.RunCount != 0 {
		t.Fatalf("failed delete did not leave the prior schedule intact: %+v / %v", afterFailure, err)
	}
	i95ChatExec(t, m, "DROP TRIGGER deny_schedule_delete")

	deleted := fiveHTTP(t, mux, http.MethodPost, "/api/actions/schedule.delete", args, http.StatusOK)
	if deleted["data"] == nil {
		t.Fatalf("successful delete did not return its receipt: %v", deleted)
	}
	if _, err := m.getSchedule(t.Context(), schedule.ID); err != errScheduleNotFound {
		t.Fatalf("schedule remained after successful retry: %v", err)
	}
	missing := fiveHTTP(t, mux, http.MethodPost, "/api/actions/schedule.get", args, http.StatusNotFound)
	sol30ErrorCode(t, missing, "NOT_FOUND")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedules WHERE id=?", 0, schedule.ID)
	t.Logf("schedule=%s owner=%s: foreign 404, injected write failure retained row, retry deleted same row", schedule.ID, owner)
}
