package chat

import (
	"database/sql"
	"net/http"
	"slices"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreaction "simo/internal/core/action"
)

func TestUnitWorkflowActionPreservesPlanAndLegacyTitles(t *testing.T) {
	const owner = "selected-session"
	const raw = `{"sessionId":"ignored","title":"Review plan","tasks":[{"title":"Prepare"},{"key":"report","title":"Report","dependsOn":["task-1"]}]}`
	fromString, err := workflowActionInput(owner, map[string]any{"plan": raw})
	if err != nil || fromString.SessionID != owner || fromString.Title != "Review plan" ||
		fromString.PlanJSON != raw || len(fromString.Tasks) != 2 {
		t.Fatalf("the structured plan lost its identity: %+v (%v)", fromString, err)
	}
	first, second := fromString.Tasks[0], fromString.Tasks[1]
	if first.Key != "task-1" || first.Title != "Prepare" || second.Key != "report" ||
		!slices.Equal(second.DependsOn, []string{first.Key}) {
		t.Fatalf("task identity or dependencies changed: %+v", fromString.Tasks)
	}

	fromObject, err := workflowActionInput(owner, map[string]any{
		"title": "Explicit title",
		"plan":  map[string]any{"title": "Nested title", "tasks": []map[string]string{{"title": "Inspect"}}},
	})
	if err != nil || fromObject.Title != "Explicit title" || len(fromObject.Tasks) != 1 || fromObject.Tasks[0].Title != "Inspect" {
		t.Fatalf("the explicit title did not coexist with the typed plan: %+v (%v)", fromObject, err)
	}
	for _, args := range []map[string]any{
		{"title": "Legacy title"},
		{"title": "Legacy title", "plan": "existing descriptive text"},
	} {
		legacy, err := workflowActionInput(owner, args)
		if err != nil || legacy.Title != "Legacy title" || legacy.PlanJSON != "" ||
			len(legacy.Tasks) != 1 || legacy.Tasks[0].Title != legacy.Title {
			t.Fatalf("legacy action did not retain its original single task: %+v (%v)", legacy, err)
		}
	}
	withoutTitle, err := workflowActionInput(owner, nil)
	if err != nil || withoutTitle.Title != "动作启动的工作流" || len(withoutTitle.Tasks) != 1 {
		t.Fatalf("the default workflow action changed: %+v (%v)", withoutTitle, err)
	}
	for _, invalid := range []any{`{"title":`, `[]`, true, map[string]any{"tasks": make(chan int)}} {
		if _, err := workflowActionInput(owner, map[string]any{"plan": invalid}); err == nil {
			t.Fatalf("invalid plan of type %T was accepted", invalid)
		}
	}
}

func TestUnitWorkflowActionRejectsInvalidPlanEvenWithAnExistingGrant(t *testing.T) {
	f := unitLoop(t)
	port := &sol30WorkflowPort{}
	f.m.taskSvc = port
	const body = `{"plan":true,"sessionId":"project"}`
	f.sql.ExpectQuery("FROM action_approval_receipts").WithArgs("project", sqlmock.AnyArg()).WillReturnError(sql.ErrNoRows)
	f.sql.ExpectQuery("SELECT 1 FROM approval_grants").
		WithArgs("project", coreaction.ToolName("workflow.start"), "args:"+body, "args:"+body, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"found"}).AddRow(1))
	f.write("INSERT INTO action_approval_receipts", sqlmock.AnyArg(), sqlmock.AnyArg(), nil, false, true, "Error: "+workflowUnavailableMessage)
	f.write("UPDATE action_approval_receipts SET response_status", http.StatusBadRequest, sqlmock.AnyArg(), sqlmock.AnyArg())

	response := sol30Request(t, f.m, "POST", "/api/actions/workflow.start", body, "127.0.0.1:5100", 400)
	sol30ErrorCode(t, response, "INVALID_ACTION_ARGS")
	if port.input.SessionID != "" || len(port.input.Tasks) != 0 || len(f.events.entries) != 0 {
		t.Fatalf("invalid plan created workflow input or an execution receipt: %+v, %v", port.input, f.events.entries)
	}
}

func TestUnitWorkflowActionPermissionErrorsLeaveSessionPolicyIntact(t *testing.T) {
	f := unitLoop(t)
	const scope = "project"
	const workflowAction = "/api/actions/workflow.start"
	const settingsAction = "/api/actions/permission.set"
	f.m.perms.set(scope, permissionSettings{Sandbox: sandboxWorkspaceWrite, Approval: approvalNever})
	for _, invalid := range []struct {
		request string
		code    string
	}{
		{`{"sessionId":"project","sandbox":"invented","approval":"on-request"}`, "invalid_sandbox"},
		{`{"sessionId":"project","sandbox":"danger-full-access","approval":"on-request"}`, "confirmation_required"},
		{`{"sessionId":"project","sandbox":"danger-full-access","confirm":true,"approval":"invented"}`, "invalid_approval"},
	} {
		response := sol30Request(t, f.m, "POST", settingsAction, invalid.request, "", 400)
		sol30ErrorCode(t, response, invalid.code)
	}
	policy := sol30Object(t, sol30Request(t, f.m, "POST", "/api/actions/permission.get", `{"sessionId":"project"}`, "", 200)["data"])
	if policy["sessionId"] != scope || policy["sandbox"] != sandboxWorkspaceWrite || policy["approval"] != approvalNever {
		t.Fatalf("a rejected settings update changed session policy: %v", policy)
	}
	blocked := sol30Request(t, f.m, "POST", workflowAction, `{"sessionId":"project","plan":{"title":"Scoped plan"}}`, "", 403)
	sol30ErrorCode(t, blocked, "DENIED_NEVER")

	confirmed := `{"sessionId":"project","sandbox":"danger-full-access","confirm":true}`
	policy = sol30Object(t, sol30Request(t, f.m, "POST", settingsAction, confirmed, "", 200)["data"])
	if policy["sandbox"] != sandboxFullAccess || policy["approval"] != approvalNever {
		t.Fatalf("confirming a sandbox setting changed the approval policy: %v", policy)
	}
}
