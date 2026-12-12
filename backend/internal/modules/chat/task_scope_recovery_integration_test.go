package chat

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
)

func TestIntegrationTaskActionsKeepTheActiveModelSessionAcrossReadsAndControls(t *testing.T) {
	m, mux := generationSite(t)
	reader := i95ChatSession(t, mux, "main", "Meeting notes")
	owner := i95ChatSession(t, mux, "main", "Report assembly")
	task, err := m.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: owner, Title: "Review draft"})
	if err != nil {
		t.Fatal(err)
	}
	request := "1. Review the costs 2. Compare the notes 3. Send a summary"
	proposal := fiveHTTP(t, mux, "POST", "/api/sessions/"+owner+"/task-plans", map[string]any{"requestText": request, "steps": []string{"Review the costs", "Compare the notes", "Send a summary"}}, 201)
	planID := stringArg(sol30Object(t, proposal["plan"]), "id")
	if planID == "" {
		t.Fatal(proposal)
	}
	invoke := func(caller, name string, args map[string]any) string {
		return fiveCall(t, m, caller, "actions_invoke", map[string]any{"name": name, "args": args})
	}
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"task.list", map[string]any{}, task.ID},
		{"task.get", map[string]any{"id": task.ID}, task.ID},
		{"session.tasks", map[string]any{}, task.ID},
		{"session.task.get", map[string]any{"taskId": task.ID}, task.ID},
		{"session.task.cancel", map[string]any{"taskId": task.ID, "scope": "self"}, ""},
		{"session.task.retry", map[string]any{"taskId": task.ID}, ""},
		{"task.graph", map[string]any{}, ""},
		{"task.plan.list", map[string]any{}, planID},
		{"task.plan.get", map[string]any{"planId": planID}, planID},
		{"task.plan.propose", map[string]any{"requestText": request}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.args["sessionId"] = owner
			reply := invoke(reader, tc.name, tc.args)
			if reply != "Error: 资源不存在" {
				t.Fatalf("unrelated session received %q", reply)
			}
			if tc.want != "" {
				got := invoke(owner, tc.name, tc.args)
				if !json.Valid([]byte(got)) || !strings.Contains(got, tc.want) {
					t.Fatalf("owner lost access: %s", got)
				}
			}
		})
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM task_plans WHERE session_id=? AND status='pending'", 1, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM task_plans WHERE session_id=?", 0, reader)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM tasks WHERE session_id=?", 0, reader)
	original, err := m.taskSvc.Get(t.Context(), task.ID)
	if err != nil || original.SessionID != owner || original.Status != task.Status || original.Attempt != task.Attempt {
		t.Fatal(original, err)
	}
}

func TestIntegrationTaskActionsDistinguishMissingAndOfflineRecordsThenRecover(t *testing.T) {
	m, mux := generationSite(t)
	task, err := m.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: "main", Title: "Prepare agenda"})
	if err != nil {
		t.Fatal(err)
	}
	wf, err := m.taskSvc.(coretask.WorkflowService).CreateWorkflow(t.Context(), coretask.NewWorkflow{SessionID: "main", Title: "Marketing review", Tasks: []coretask.NewWorkflowTask{{Key: "summary", Title: "Draft notes"}}})
	if err != nil {
		t.Fatal(err)
	}
	proposal := fiveHTTP(t, mux, "POST", "/api/sessions/main/task-plans", map[string]any{"requestText": "1. Prepare agenda 2. Check dates 3. Draft notes", "steps": []string{"Prepare agenda", "Check dates", "Draft notes"}}, 201)
	planID := stringArg(sol30Object(t, proposal["plan"]), "id")
	if planID == "" {
		t.Fatal(proposal)
	}
	for _, tc := range []struct{ action, table, key, id string }{
		{"task.runtime", "tasks", "id", task.ID},
		{"workflow.runtime", "workflows", "id", wf.ID},
		{"task.plan.get", "task_plans", "planId", planID},
		{"task.plan.list", "task_plans", "", planID},
	} {
		t.Run(tc.action, func(t *testing.T) {
			args := map[string]any{"sessionId": "main"}
			endpoint := "/api/actions/" + tc.action
			if tc.key != "" {
				args[tc.key] = tc.id + "-missing"
				fail := fiveHTTP(t, mux, "POST", endpoint, args, 404)
				code := "NOT_FOUND"
				if tc.key == "planId" {
					code = "task_plan_not_found"
				}
				sol30ErrorCode(t, fail, code)
				args[tc.key] = tc.id
			}
			retrieve := func() map[string]any {
				row := i95ChatObjectAction(t, mux, tc.action, args)
				if !strings.Contains(sol30JSON(t, row), tc.id) {
					t.Fatalf("record missing: %v", row)
				}
				return withoutRuntimeElapsed(row)
			}
			before := retrieve()
			i95ChatExec(t, m, "ALTER TABLE "+tc.table+" RENAME TO held_"+tc.table)
			failed := fiveHTTP(t, mux, "POST", endpoint, args, 500)
			sol30ErrorCode(t, failed, "ACTION_INTERNAL")
			if failed["data"] != nil || strings.Contains(sol30JSON(t, failed), "no such table") {
				t.Fatal(failed)
			}
			i95ChatExec(t, m, "ALTER TABLE held_"+tc.table+" RENAME TO "+tc.table)
			if after := retrieve(); !reflect.DeepEqual(before, after) {
				t.Fatal(before, after)
			}
		})
	}
}
