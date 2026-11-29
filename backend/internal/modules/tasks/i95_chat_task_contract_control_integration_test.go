package tasks_test

import (
	"encoding/json"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"simo/internal/modules/tasks"
)

func TestIntegrationI95ContractResumeExtendsImportedStringBudgetAndKeepsThePausedStep(t *testing.T) {
	site := newTaskSite(t, nil)
	owner := site.child("Continue the validated task")
	base := "/api/sessions/" + owner + "/tasks"
	batch := convStoreRequest[coretask.BatchCreateResult](t, site, "POST", base, coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{
		{Title: "Validate the ledger", Mode: "plan", Steps: []string{"Capture the balance", "Check differences"}},
	}}, 201)
	if len(batch.Tasks) != 1 {
		t.Fatal(batch)
	}
	task := batch.Tasks[0]
	path := base + "/" + task.ID
	load := func() tasks.ConvDetail { return convStoreRequest[tasks.ConvDetail](t, site, "GET", path, nil, 200) }
	initial := load()
	if len(initial.Steps) != 2 {
		t.Fatal(initial)
	}
	first, second := initial.Steps[0], initial.Steps[1]
	const legacy = `{"maxSteps":" 5 ","maxTokens":"620","usedSteps":5,"usedTokens":620}`
	i95TaskWrite(t, site, "UPDATE tasks SET status='running',waiting_reason='resource',waiting_since=12,outcome='budget_exceeded',budget_json=? WHERE id=?", legacy, task.ID)
	i95TaskWrite(t, site, "UPDATE task_steps SET status='done',summary='Original balance accepted',finished_at=10 WHERE id=?", first.ID)
	i95TaskWrite(t, site, "UPDATE task_steps SET status='failed',fail_reason='budget exhausted',finished_at=11 WHERE id=?", second.ID)
	state := func() {
		t.Helper()
		existing := load()
		if existing.Task.ID != task.ID || existing.Task.WaitingReason != "resource" || existing.Task.WaitingSince != 12 || existing.Task.Attempt != 1 ||
			existing.Task.TriggerCount != 0 || existing.Budget["maxSteps"] != " 5 " || existing.Steps[1].ID != second.ID || existing.Steps[1].Status != "failed" {
			t.Fatalf("refused resume changed imported state: %+v", existing)
		}
	}
	requested := map[string]string{"reason": "Continue after reviewing the additional budget"}
	invalid := convStoreRequest[taskResponse](t, site, "POST", path+"/resume", map[string]string{"reason": strings.Repeat("更", 201)}, 400)
	if invalid.Code != "invalid_argument" {
		t.Fatal(invalid)
	}
	state()
	i95TaskWrite(t, site, `CREATE TRIGGER fixture_refuses_resumed_step BEFORE UPDATE OF status ON task_steps
		WHEN NEW.status='running' BEGIN SELECT RAISE(ABORT, 'resume step write unavailable'); END`)
	convStoreRequest[taskResponse](t, site, "POST", path+"/resume", requested, 500)
	state()
	i95TaskWrite(t, site, "DROP TRIGGER fixture_refuses_resumed_step")
	resumed := convStoreRequest[struct {
		Task          coretask.Task
		ResumedStepID string `json:"resumedStepId"`
	}](t, site, "POST", path+"/resume", requested, 200)
	if resumed.Task.ID != task.ID || resumed.Task.Attempt != 1 || resumed.Task.TriggerCount != 1 || resumed.ResumedStepID != second.ID {
		t.Fatalf("resume did not preserve the original attempt and step: %+v", resumed)
	}
	final := load()
	if final.Task.WaitingReason != "" || final.Task.Outcome != "" || final.CurrentStepID != second.ID || final.Steps[0].Summary != "Original balance accepted" ||
		final.Steps[1].Status != "running" || final.Steps[1].FailReason != "" || final.Budget["maxSteps"] != float64(13) ||
		final.Budget["maxTokens"] != float64(12620) || final.Budget["usedSteps"] != float64(0) || final.Budget["usedTokens"] != float64(0) {
		t.Fatalf("restored task did not receive a usable budget window: %+v", final)
	}
	if repeat := convStoreRequest[taskResponse](t, site, "POST", path+"/resume", requested, 409); repeat.Code != "task_state_conflict" {
		t.Fatal(repeat)
	}
	i95ContractCount(t, site, 1, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=? AND json_extract(payload,'$.triggerCount')=1`, eventlog.TypeTaskUpdated, task.ID)
}

func TestIntegrationI95ContractConfirmationUsesTheAttemptAndPreservesLegacySteps(t *testing.T) {
	site := newTaskSite(t, nil)
	owner := site.child("Restore earlier approvals")
	base := "/api/sessions/" + owner + "/tasks"
	batch := convStoreRequest[coretask.BatchCreateResult](t, site, "POST", base, coretask.BatchCreateInput{Mode: "plan", Tasks: []coretask.BatchTaskInput{
		{Title: "Confirm the resumed review", Steps: []string{"Review finding"}},
		{Title: "Cancel the archived validation request", Steps: []string{"Keep prior step evidence"}},
	}}, 201)
	if len(batch.Tasks) != 2 {
		t.Fatal(batch)
	}
	permission, legacy := batch.Tasks[0], batch.Tasks[1]
	i95TaskWrite(t, site, "UPDATE tasks SET status='pending',waiting_reason='confirmation',waiting_since=9 WHERE id IN (?,?)", permission.ID, legacy.ID)
	i95TaskWrite(t, site, "DELETE FROM task_steps WHERE task_id=?", legacy.ID)
	path := func(id string) string { return base + "/" + id + "/confirmation" }
	type response struct {
		Task     coretask.Task
		StepID   string `json:"stepId"`
		Decision string `json:"decision"`
	}
	accepted := convStoreRequest[response](t, site, "POST", path(permission.ID), tasks.ConfirmationInput{Decision: "confirm"}, 200)
	if accepted.Decision != "confirm" || accepted.Task.ID != permission.ID || accepted.Task.Status != coretask.StatusRunning ||
		accepted.Task.WaitingReason != "" || accepted.Task.Attempt != 1 || accepted.Task.TriggerCount != 0 {
		t.Fatal(accepted)
	}
	if repeated := convStoreRequest[taskResponse](t, site, "POST", path(permission.ID), tasks.ConfirmationInput{Decision: "confirm"}, 409); repeated.Code != "task_state_conflict" {
		t.Fatal(repeated)
	}
	declined := convStoreRequest[response](t, site, "POST", path(legacy.ID), tasks.ConfirmationInput{Decision: "cancel"}, 200)
	if declined.Decision != "cancel" || declined.Task.ID != legacy.ID || declined.Task.Status != coretask.StatusFailed ||
		declined.Task.EndMessageID == "" || declined.Task.Outcome != "cancelled_by_user" || declined.Task.Attempt != 1 {
		t.Fatal(declined)
	}
	read := convStoreRequest[tasks.ConvDetail](t, site, "GET", base+"/"+legacy.ID, nil, 200)
	if len(read.Steps) != 1 || read.Steps[0].ID != legacy.Steps[0].ID || read.Steps[0].Title != "Keep prior step evidence" {
		t.Fatalf("confirmation reconciliation lost a legacy step: %+v", read)
	}
	var stored string
	if err := site.db.QueryRow(t.Context(), "SELECT steps FROM tasks WHERE id=?", legacy.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	var steps []coretask.Step
	if err := json.Unmarshal([]byte(stored), &steps); err != nil || len(steps) != 1 || steps[0].ID != legacy.Steps[0].ID {
		t.Fatalf("legacy record does not retain its step: %q (%v)", stored, err)
	}
	i95ContractCount(t, site, 1, `SELECT COUNT(*) FROM messages WHERE id=? AND task_id=? AND category='progress'`, declined.Task.EndMessageID, legacy.ID)
	i95ContractCount(t, site, 0, `SELECT COUNT(*) FROM task_steps WHERE task_id=?`, legacy.ID)
}
