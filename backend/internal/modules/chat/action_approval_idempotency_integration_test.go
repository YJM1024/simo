package chat

import (
	"net/http"
	"testing"

	coreaction "simo/internal/core/action"
)

func TestIntegrationM20R3MigrationKeepsExistingApprovalAndNewRequestSeparate(t *testing.T) {
	db, module, _ := preparedPlatformMetricsDB(t, 33)
	ctx := t.Context()
	body := map[string]any{"sessionId": "main", "title": "旧报表复核", "idempotencyKey": "old-client-request"}
	legacy, err := module.createApproval(ctx, "main", coreaction.ToolName("workflow.start"), body, "R3", sandboxWorkspaceWrite)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, module.ID(), module.Migrations()); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	module.Register(mux)
	const action = "/api/actions/workflow.start"
	result := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", action, body, http.StatusConflict), "APPROVAL_REQUIRED")
	current := stringArg(result, "approvalId")
	if current == "" || current == legacy.ID {
		t.Fatalf("migration inferred a binding from a historical approval: %v", result)
	}
	old := sol30Object(t, fiveHTTP(t, mux, "GET", "/api/approvals/"+legacy.ID, nil, http.StatusOK)["approval"])
	if old["args"] != legacy.Args || old["status"] != "pending" {
		t.Fatalf("existing approval was modified: %v", old)
	}
	fiveHTTP(t, mux, "POST", "/api/approvals/"+legacy.ID, map[string]any{"decision": "deny"}, http.StatusOK)
	if next := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", action, body, http.StatusConflict), "APPROVAL_REQUIRED"); next["approvalId"] != current {
		t.Fatalf("the historical decision affected the currently bound request: %v", next)
	}
	assertDeliveryCount(t, module, "SELECT COUNT(*) FROM action_approval_receipts WHERE approval_id=?", 1, current)
	assertDeliveryCount(t, module, "SELECT COUNT(*) FROM workflows WHERE session_id='main'", 0)
}
