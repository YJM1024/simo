package tasks_test

import (
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	coretask "simo/internal/core/task"
)

func TestIntegrationDeadlineReminderWaitsUntilDueAndPersistsWithinTenSeconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		site := newTaskSite(t, nil)
		owner := site.child("提醒阈值边界")
		route := "/api/sessions/" + owner + "/tasks"
		due := time.Now().Add(2 * time.Second).UnixMilli()
		body, err := json.Marshal(coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{{Title: "核验提醒期限", DeadlineAt: due}}})
		if err != nil {
			t.Fatal(err)
		}
		created := i95TaskDecode[coretask.BatchCreateResult](t, i95TaskHTTP(t, site, "POST", route, string(body), 201, nil))
		if len(created.Tasks) != 1 {
			t.Fatalf("created tasks = %+v", created.Tasks)
		}
		taskID := created.Tasks[0].ID
		count := func() int {
			return site.number(`SELECT count(*) FROM events WHERE type='task.reminder' AND json_extract(payload,'$.taskId')=?`, taskID)
		}

		time.Sleep(1500 * time.Millisecond)
		synctest.Wait()
		if got := count(); got != 0 {
			t.Fatalf("reminder appeared before its deadline: count=%d due=%d now=%d", got, due, time.Now().UnixMilli())
		}
		before := time.Now().UnixMilli()
		time.Sleep(9 * time.Second)
		synctest.Wait()
		after := time.Now().UnixMilli()
		if got := count(); got != 1 {
			t.Fatalf("due reminder count=%d in allowed window [%d,%d], due=%d", got, before, after, due)
		}
		if after > due+10_000 {
			t.Fatalf("reminder persisted too late: due=%d checked=%d", due, after)
		}
		persisted := i95TaskDecode[struct{ Task coretask.Task }](t, i95TaskHTTP(t, site, "GET", route+"/"+taskID, "", 200, nil)).Task
		if persisted.DeadlineRemindedAt < due || persisted.DeadlineRemindedAt > due+10_000 || persisted.Status != coretask.StatusQueued {
			t.Fatalf("unexpected durable reminder/task state: %+v", persisted)
		}
		if err := site.tasks.Stop(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := site.tasks.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(6 * time.Second)
		synctest.Wait()
		restarted := i95TaskDecode[struct{ Task coretask.Task }](t, i95TaskHTTP(t, site, "GET", route+"/"+taskID, "", 200, nil)).Task
		if restarted.DeadlineRemindedAt != persisted.DeadlineRemindedAt || count() != 1 || restarted.Status != coretask.StatusQueued {
			t.Fatalf("restart duplicated or lost the reminder: task=%+v events=%d", restarted, count())
		}
	})
}
