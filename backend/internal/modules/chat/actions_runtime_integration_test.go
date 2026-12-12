package chat

import (
	"errors"
	"net/http"
	"reflect"
	"testing"

	coretask "simo/internal/core/task"
)

func TestIntegrationRuntimeActionsMatchTheirPersistentRouteAndHideForeignRows(t *testing.T) {
	m, mux := generationSite(t)
	mainTask, err := m.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: "main", Title: "Action runtime task"})
	if err != nil {
		t.Fatal(err)
	}
	taskRoute := sol30Object(t, fiveHTTP(t, mux, http.MethodGet, "/api/tasks/"+mainTask.ID+"/runtime", nil, http.StatusOK)["runtime"])
	taskAction := i95ChatObjectAction(t, mux, "task.runtime", map[string]any{"id": mainTask.ID})
	if !reflect.DeepEqual(withoutRuntimeElapsed(taskRoute), withoutRuntimeElapsed(taskAction)) || taskAction["sessionId"] != "main" {
		t.Fatalf("task runtime action drifted from persistent HTTP projection: route=%v action=%v", taskRoute, taskAction)
	}
	foreign := i95ChatSession(t, mux, "main", "Foreign runtime owner")
	foreignTask, err := m.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: foreign, Title: "Hidden runtime task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.executeScheduleAction(t.Context(), "main", "task.runtime", map[string]any{"id": foreignTask.ID}); !isActionNotFound(err) {
		t.Fatalf("foreign task runtime was not hidden: %v", err)
	}

	wf, err := m.taskSvc.(coretask.WorkflowService).CreateWorkflow(t.Context(), coretask.NewWorkflow{
		SessionID: "main", Title: "Action runtime workflow", Tasks: []coretask.NewWorkflowTask{
			{Key: "first", Title: "First runtime member"},
			{Key: "second", Title: "Second runtime member", DependsOn: []string{"first"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	workflowRoute := sol30Object(t, fiveHTTP(t, mux, http.MethodGet, "/api/workflows/"+wf.ID+"/runtime", nil, http.StatusOK)["runtime"])
	workflowAction := i95ChatObjectAction(t, mux, "workflow.runtime", map[string]any{"id": wf.ID})
	if !reflect.DeepEqual(withoutRuntimeElapsed(workflowRoute), withoutRuntimeElapsed(workflowAction)) || workflowAction["sessionId"] != "main" {
		t.Fatalf("workflow runtime action drifted from persistent HTTP projection: route=%v action=%v", workflowRoute, workflowAction)
	}
	workflowMembersRoute := fiveHTTP(t, mux, http.MethodGet, "/api/workflows/"+wf.ID+"/members", nil, http.StatusOK)
	workflowMembersAction := i95ChatObjectAction(t, mux, "workflow.members", map[string]any{"id": wf.ID})
	if workflowMembersRoute["workflowId"] != workflowMembersAction["workflowId"] ||
		workflowMembersRoute["total"] != workflowMembersAction["total"] ||
		!reflect.DeepEqual(workflowMembersRoute["members"], workflowMembersAction["members"]) {
		t.Fatalf("workflow members action drifted from its scoped HTTP reader: route=%v action=%v", workflowMembersRoute, workflowMembersAction)
	}
	foreignWorkflow, err := m.taskSvc.(coretask.WorkflowService).CreateWorkflow(t.Context(), coretask.NewWorkflow{
		SessionID: foreign, Title: "Hidden runtime workflow", Tasks: []coretask.NewWorkflowTask{{Key: "secret", Title: "Foreign member"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.executeScheduleAction(t.Context(), "main", "workflow.runtime", map[string]any{"id": foreignWorkflow.ID}); !isActionNotFound(err) {
		t.Fatalf("foreign workflow runtime was not hidden: %v", err)
	}
	if _, err := m.executeScheduleAction(t.Context(), "main", "workflow.members", map[string]any{"id": foreignWorkflow.ID}); !isActionNotFound(err) {
		t.Fatalf("foreign workflow members were not hidden: %v", err)
	}
}

func withoutRuntimeElapsed(runtime map[string]any) map[string]any {
	copy := make(map[string]any, len(runtime))
	for key, value := range runtime {
		if key != "elapsedMs" {
			copy[key] = value
		}
	}
	return copy
}

func isActionNotFound(err error) bool {
	var actionErr *actionError
	return errors.As(err, &actionErr) && actionErr.Status == http.StatusNotFound
}
