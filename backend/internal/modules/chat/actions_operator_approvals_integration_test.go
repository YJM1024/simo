package chat

import (
	"reflect"
	"strings"
	"testing"
)

func TestIntegrationOperatorApprovalReadMatchesTheSelectedInboxAndRefusesModelAccess(t *testing.T) {
	m, mux := generationSite(t)
	first := i95ChatSession(t, mux, "main", "Approval scope")
	second := i95ChatSession(t, mux, "main", "Second approval scope")
	var id string
	for _, scope := range []string{second, first} {
		reply := fiveHTTP(t, mux, "POST", "/api/actions/workflow.start", map[string]string{"sessionId": scope, "title": "Review"}, 409)
		id = stringArg(sol30ErrorCode(t, reply, "APPROVAL_REQUIRED"), "approvalId")
		if id == "" {
			t.Fatal(reply)
		}
	}
	for _, name := range []string{"permission.approvals", "permission.approval.get"} {
		route := "/api/actions/" + name
		args := map[string]any{"sessionId": first, "id": id}
		sol30ErrorCode(t, i95ChatRaw(t, mux, "POST", route, strings.NewReader(sol30JSON(t, args)), false, 403), "OPERATOR_REQUIRED")
		if _, err := m.executeAction(t.Context(), first, name, args); err == nil || err.(*actionError).Status != 403 {
			t.Fatal(name, err)
		}
		var expected any
		if name == "permission.approvals" {
			expected = fiveHTTP(t, mux, "GET", "/api/approvals?sessionId="+first, nil, 200)["approvals"]
			i95ChatItems(t, expected, 1)
		} else {
			expected = fiveHTTP(t, mux, "GET", "/api/approvals/"+id, nil, 200)["approval"]
		}
		if got := fiveHTTP(t, mux, "POST", route, args, 200)["data"]; !reflect.DeepEqual(got, expected) {
			t.Fatalf("scope mismatch %v / %v", got, expected)
		}
		sol30ErrorCode(t, fiveHTTP(t, mux, "POST", route, map[string]string{"sessionId": ""}, 400), "INVALID_ACTION_ARGS")
	}
	i95ChatItems(t, i95ChatAction(t, mux, "permission.approvals", nil), 2)
	for _, target := range []string{id, "missing"} {
		sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/permission.approval.get", map[string]string{"id": target, "sessionId": second}, 404), "APPROVAL_NOT_FOUND")
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM approvals WHERE status='pending'", 2)
	i95ChatExec(t, m, "ALTER TABLE approvals RENAME TO offline_approvals")
	for _, name := range []string{"permission.approvals", "permission.approval.get"} {
		sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/"+name, map[string]string{"id": id}, 503), "APPROVAL_UNAVAILABLE")
	}
}
