package chat

import (
	"net/http"
	"reflect"
	"testing"

	coretask "simo/internal/core/task"
)

func TestIntegrationScopedTaskActionsMatchTheirHTTPReadersAndHideForeignTasks(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Scoped action owner")
	other := i95ChatSession(t, mux, "main", "Separate action owner")
	task, err := m.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: owner, Title: "Read-only action comparison"})
	if err != nil {
		t.Fatal(err)
	}

	listPath := "/api/sessions/" + owner + "/tasks?limit=10"
	httpList := fiveHTTP(t, mux, http.MethodGet, listPath, nil, http.StatusOK)
	actionList := i95ChatObjectAction(t, mux, "session.tasks", map[string]any{"sessionId": owner, "limit": 10})
	if !reflect.DeepEqual(httpList, actionList) {
		t.Fatalf("scoped action list differs from its HTTP reader: http=%v action=%v", httpList, actionList)
	}

	detailPath := "/api/sessions/" + owner + "/tasks/" + task.ID + "?traceLimit=10&traceBefore=0"
	httpDetail := fiveHTTP(t, mux, http.MethodGet, detailPath, nil, http.StatusOK)
	actionDetail := i95ChatObjectAction(t, mux, "session.task.get", map[string]any{
		"sessionId": owner, "taskId": task.ID, "traceLimit": 10, "traceBefore": 0,
	})
	if !reflect.DeepEqual(httpDetail, actionDetail) {
		t.Fatalf("scoped action detail differs from its HTTP reader: http=%v action=%v", httpDetail, actionDetail)
	}

	httpGraph := fiveHTTP(t, mux, http.MethodGet, "/api/sessions/"+owner+"/tasks/graph", nil, http.StatusOK)
	actionGraph := i95ChatObjectAction(t, mux, "task.graph", map[string]any{"sessionId": owner})
	if !reflect.DeepEqual(httpGraph, actionGraph) {
		t.Fatalf("task graph action differs from its HTTP reader: http=%v action=%v", httpGraph, actionGraph)
	}

	foreign := fiveHTTP(t, mux, http.MethodPost, "/api/actions/session.task.get", map[string]any{
		"sessionId": other, "taskId": task.ID,
	}, http.StatusNotFound)
	sol30ErrorCode(t, foreign, "task_not_found")
}

func TestIntegrationTaskPlanActionsReadTheSamePendingPlanAndDoNotCreateTasks(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Plan action owner")
	proposal := fiveHTTP(t, mux, http.MethodPost, "/api/sessions/"+owner+"/task-plans", map[string]any{
		"requestText": "1. Gather evidence\n2. Verify findings\n3. Write summary",
		"title":       "Pending plan", "goal": "Keep the proposal pending",
		"steps": []string{"Gather evidence", "Verify findings", "Write summary"},
	}, http.StatusCreated)
	plan := sol30Object(t, proposal["plan"])
	planID := stringArg(plan, "id")
	if planID == "" || plan["status"] != coretask.PlanStatusPending {
		t.Fatalf("proposal was not persisted pending: %v", proposal)
	}

	httpList := fiveHTTP(t, mux, http.MethodGet, "/api/sessions/"+owner+"/task-plans", nil, http.StatusOK)
	actionList := i95ChatObjectAction(t, mux, "task.plan.list", map[string]any{"sessionId": owner})
	if !reflect.DeepEqual(httpList, actionList) {
		t.Fatalf("plan list action differs from HTTP: %v / %v", httpList, actionList)
	}
	httpGet := fiveHTTP(t, mux, http.MethodGet, "/api/sessions/"+owner+"/task-plans/"+planID, nil, http.StatusOK)
	actionGet := i95ChatObjectAction(t, mux, "task.plan.get", map[string]any{"sessionId": owner, "planId": planID})
	if !reflect.DeepEqual(httpGet, actionGet) {
		t.Fatalf("plan get action differs from HTTP: %v / %v", httpGet, actionGet)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM tasks WHERE session_id=?", 0, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", 0, owner)
}

func TestIntegrationTaskPlanProposeActionUsesOriginalInputAndRemainsPendingUntilConfirmed(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Plan proposal action owner")
	args := map[string]any{
		"sessionId":   owner,
		"requestText": "Please finish in this order: 1. Collect the receipts; 2. Verify totals; 3. Send a summary.",
		"title":       "Verified summary", "goal": "Compare sources then send a concise result",
		"steps":      []string{"Collect receipts", "Verify totals", "Send summary"},
		"stepReason": map[string]any{"source": coretask.StepSourceInlineNumbers, "count": 3},
		"tasks":      []any{map[string]any{"title": "Collect receipts"}, map[string]any{"title": "Verify totals"}},
	}
	created := fiveHTTP(t, mux, http.MethodPost, "/api/actions/task.plan.propose", args, http.StatusOK)
	data := sol30Object(t, created["data"])
	plan := sol30Object(t, data["plan"])
	planID := stringArg(plan, "id")
	if planID == "" || plan["status"] != coretask.PlanStatusPending || data["requiresConfirmation"] != true || data["taskCount"] == nil {
		t.Fatalf("proposal response lost its confirmed plan input: %v", data)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM task_plans WHERE id=? AND session_id=? AND request_text=? AND status='pending'", 1,
		planID, owner, args["requestText"])
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM tasks WHERE session_id=?", 0, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", 0, owner)
}

func TestIntegrationTaskCreateActionRequiresApprovalAndPersistsScopedBatch(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Task create action owner")
	args := map[string]any{
		"sessionId":        owner,
		"mode":             "plan",
		"goal":             "Create one explicitly approved task",
		"clientMutationId": "task-create-action-1",
		"tasks": []any{map[string]any{
			"key": "approved", "title": "Approved task", "mode": "plan",
			"goal": "Use the authorized session scope", "steps": []string{"Review the request"},
		}},
	}
	first := fiveHTTP(t, mux, http.MethodPost, "/api/actions/task.create", args, http.StatusConflict)
	approvalID := stringArg(sol30ErrorCode(t, first, "APPROVAL_REQUIRED"), "approvalId")
	approved := i95ChatObjectAction(t, mux, "permission.approve", map[string]any{
		"sessionId": owner, "id": approvalID, "decision": "allow_once",
	})
	if approved["approvalId"] != approvalID {
		t.Fatalf("task creation approval receipt: %v", approved)
	}
	var batchID string
	if err := m.store.QueryRow(t.Context(), "SELECT id FROM task_batches WHERE session_id=? AND client_mutation_id=?", owner, "task-create-action-1").Scan(&batchID); err != nil || batchID == "" {
		t.Fatalf("approved task batch was not persisted: id=%q err=%v receipt=%v", batchID, err, approved)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM tasks WHERE session_id=? AND batch_id=? AND title=?", 1, owner, batchID, "Approved task")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM task_batches WHERE id=? AND session_id=? AND client_mutation_id=?", 1, batchID, owner, "task-create-action-1")
}

func TestIntegrationSessionTaskControlActionsKeepAttemptAndOwnerScope(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Task control action owner")
	other := i95ChatSession(t, mux, "main", "Foreign task control owner")
	task, err := m.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: owner, Title: "Scoped control task"})
	if err != nil {
		t.Fatal(err)
	}

	cancel := i95ChatObjectAction(t, mux, "session.task.cancel", map[string]any{
		"sessionId": owner, "taskId": task.ID, "scope": "self",
	})
	cancelledTask := sol30Object(t, cancel["task"])
	if cancelledTask["id"] != task.ID || cancelledTask["sessionId"] != owner || cancelledTask["status"] != coretask.StatusCancelled || cancel["changed"] != true {
		t.Fatalf("scoped cancel did not return its durable owner receipt: %v", cancel)
	}

	retry := i95ChatObjectAction(t, mux, "session.task.retry", map[string]any{"sessionId": owner, "taskId": task.ID})
	retriedTask := sol30Object(t, retry["task"])
	if retriedTask["id"] != task.ID || retriedTask["sessionId"] != owner || retriedTask["status"] != coretask.StatusQueued || retry["attempt"] != float64(2) {
		t.Fatalf("scoped retry did not advance only the authorized attempt: %v", retry)
	}

	foreign := fiveHTTP(t, mux, http.MethodPost, "/api/actions/session.task.cancel", map[string]any{
		"sessionId": other, "taskId": task.ID,
	}, http.StatusNotFound)
	sol30ErrorCode(t, foreign, "task_not_found")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM tasks WHERE id=? AND session_id=? AND attempt=2 AND status='queued'", 1, task.ID, owner)
}
