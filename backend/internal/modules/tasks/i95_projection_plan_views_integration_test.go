package tasks_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
	"simo/internal/modules/tasks"
)

func TestIntegrationI95ProjectionPlanListRecoversWithoutCreatingAnUnapprovedTask(t *testing.T) {
	site := newTaskSite(t, nil)
	owner, other := site.child("计划负责人"), site.child("独立计划")
	plan := site.plan(owner, coretask.TaskPlanInput{
		RequestText: "整理本期凭证并复核", Steps: []string{"接收凭证", "复核金额", "提交汇总"},
	}).Plan
	if plan == nil || plan.Status != "pending" || plan.PlanMessageID == "" {
		t.Fatalf("plan was not admitted for review: %+v", plan)
	}
	route := "/api/sessions/" + owner + "/task-plans"
	planSQL(t, site, "ALTER TABLE task_plans RENAME TO inaccessible_plans")
	errorReply := convStoreRequest[map[string]json.RawMessage](t, site, "GET", route, nil, 500)
	if errorReply["plans"] != nil || errorReply["error"] == nil {
		t.Fatalf("unavailable plan catalog returned an empty success: %v", errorReply)
	}
	if count := site.number("SELECT COUNT(*) FROM tasks WHERE session_id=?", owner); count != 0 {
		t.Fatalf("a failed read ran an unapproved plan: %d", count)
	}
	planSQL(t, site, "ALTER TABLE inaccessible_plans RENAME TO task_plans")
	read := convStoreRequest[struct{ Plans []coretask.TaskPlan }](t, site, "GET", route, nil, 200)
	if len(read.Plans) != 1 || read.Plans[0].ID != plan.ID || read.Plans[0].PlanMessageID != plan.PlanMessageID ||
		read.Plans[0].Status != "pending" || strings.Join(read.Plans[0].PlanSteps, ",") != "接收凭证,复核金额,提交汇总" {
		t.Fatalf("recovered list failed to show the original plan: %+v", read)
	}
	foreign := convStoreRequest[struct{ Plans []coretask.TaskPlan }](t, site, "GET", "/api/sessions/"+other+"/task-plans", nil, 200)
	if len(foreign.Plans) != 0 {
		t.Fatalf("a separate session picked up the original plan after recovery: %+v", foreign)
	}
}

func TestIntegrationI95ProjectionTaskListRefusesPartialResponseWhenFilteredCountsAreUnavailable(t *testing.T) {
	site := newTaskSite(t, nil)
	owner := site.child("分批查看任务")
	submit := func(title string) coretask.BatchCreateResult {
		t.Helper()
		return convStoreRequest[coretask.BatchCreateResult](t, site, "POST", "/api/sessions/"+owner+"/tasks",
			coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{{Title: title, Mode: "plan"}}}, 201)
	}
	visible := submit("可独立读取的资料")
	other := submit("历史发票条目")
	route := "/api/sessions/" + owner + "/tasks?limit=1&batchId=" + visible.BatchID
	read := func() taskResponse { return convStoreRequest[taskResponse](t, site, "GET", route, nil, 200) }
	if healthy := read(); len(healthy.Tasks) != 1 || healthy.Total != 1 || healthy.Tasks[0].ID != visible.Tasks[0].ID {
		t.Fatalf("wrong original filtered task page: %+v", healthy)
	}

	// A restored compatibility view has an unreadable status only outside the
	// selected batch. The page can select its row, but scope totals must fail as a unit.
	planSQL(t, site, "ALTER TABLE tasks RENAME TO historical_tasks")
	planSQL(t, site, `CREATE VIEW tasks AS
		SELECT CASE WHEN id='`+other.Tasks[0].ID+`' THEN json_extract('unreadable historical status', '$') ELSE status END AS status,
		       historical_tasks.* FROM historical_tasks`)
	failure := convStoreRequest[map[string]json.RawMessage](t, site, "GET", route, nil, 500)
	if failure["error"] == nil || failure["tasks"] != nil || failure["total"] != nil || failure["counts"] != nil {
		t.Fatalf("task list published readable rows with unavailable totals: %v", failure)
	}
	planSQL(t, site, "DROP VIEW tasks")
	planSQL(t, site, "ALTER TABLE historical_tasks RENAME TO tasks")
	if after := read(); len(after.Tasks) != 1 || after.Total != 1 || after.Tasks[0].ID != visible.Tasks[0].ID {
		t.Fatalf("count recovery changed the selected task: %+v", after)
	}
	full := site.request("GET", "/api/sessions/"+owner+"/tasks", nil, 200)
	if len(full.Tasks) != 2 || full.Total != 2 {
		t.Fatalf("recovery lost one of the two persisted batches: %+v", full)
	}

	// An expired cursor has no page rows, but the query still owes the caller
	// a reliable total for its mode filter.
	stale := "/api/sessions/" + owner + "/tasks?mode=plan&before=stale-cursor"
	if healthy := site.request("GET", stale, nil, 200); len(healthy.Tasks) != 0 || healthy.Total != 2 {
		t.Fatalf("stale cursor lost the filtered total: %+v", healthy)
	}
	planSQL(t, site, "ALTER TABLE tasks RENAME TO historical_tasks")
	planSQL(t, site, `CREATE VIEW tasks AS
		SELECT CASE WHEN id='`+other.Tasks[0].ID+`' THEN json_extract('unreadable historical mode', '$') ELSE mode END AS mode,
		       historical_tasks.* FROM historical_tasks`)
	failure = convStoreRequest[map[string]json.RawMessage](t, site, "GET", stale, nil, 500)
	if failure["error"] == nil || failure["tasks"] != nil || failure["total"] != nil || failure["counts"] != nil {
		t.Fatalf("stale page advertised a partial response when its filtered total was unavailable: %v", failure)
	}
	planSQL(t, site, "DROP VIEW tasks")
	planSQL(t, site, "ALTER TABLE historical_tasks RENAME TO tasks")
	if restored := site.request("GET", stale, nil, 200); len(restored.Tasks) != 0 || restored.Total != 2 {
		t.Fatalf("mode lookup recovery changed the stale-page response: %+v", restored)
	}
}

func TestIntegrationI95ProjectionLegacyBudgetFallbackKeepsPriorStepHistory(t *testing.T) {
	site := newTaskSite(t, nil)
	owner := site.child("旧任务预算恢复")
	base := "/api/sessions/" + owner + "/tasks"
	legacy := convStoreRequest[coretask.BatchCreateResult](t, site, "POST", base, coretask.BatchCreateInput{
		Tasks: []coretask.BatchTaskInput{{Title: "继续核对历史价格", Mode: "plan", Steps: []string{"检查价格", "核对总额"}}},
	}, 201).Tasks[0]
	read := func() tasks.ConvDetail {
		t.Helper()
		return convStoreRequest[tasks.ConvDetail](t, site, "GET", base+"/"+legacy.ID, nil, http.StatusOK)
	}
	first := read()
	if len(first.Steps) != 2 || first.CurrentStepID != first.Steps[0].ID {
		t.Fatalf("fixture did not record real task steps: %+v", first)
	}
	planSQL(t, site, "UPDATE tasks SET budget_json='incomplete legacy row' WHERE id=?", legacy.ID)
	old := read()
	if old.Budget["maxSteps"] != float64(3) || old.Budget["maxTokens"] != float64(500) ||
		old.Budget["usedSteps"] != float64(0) || old.Budget["usedTokens"] != float64(0) ||
		old.CurrentStepID != first.CurrentStepID || old.Steps[1].Title != "核对总额" {
		t.Fatalf("fallback changed old task identity, step history or budget: %+v", old)
	}
	planSQL(t, site, `UPDATE tasks SET budget_json='{"maxSteps":5,"maxTokens":620,"stepsUsed":2,"tokensUsed":57}' WHERE id=?`, legacy.ID)
	repaired := read()
	if repaired.Budget["maxSteps"] != float64(5) || repaired.Budget["maxTokens"] != float64(620) ||
		repaired.Budget["usedSteps"] != float64(2) || repaired.Budget["usedTokens"] != float64(57) || repaired.CurrentStepID != old.CurrentStepID {
		t.Fatalf("repaired legacy budget did not normalize under the same task: %+v", repaired)
	}
}
