package chat

import (
	"strings"
	"testing"

	coreaction "simo/internal/core/action"
)

func TestIntegrationLegacyViewApprovalRetriesOnlyAnUncommittedRequest(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Published review board")
	const page = "view-review-before-keys"
	block := i95ViewBlock("board", "action", nil)
	block["actions"] = []any{map[string]any{"id": "start", "action": "workflow.start", "confirm": "risk"}}
	schema := i95ViewSchema(block)
	schema["equivalence"] = map[string]any{"chatPrompt": "Open a review workflow"}
	i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": session, "pageId": page, "schema": schema, "reason": "Open a review board"})
	const path = "/api/actions/workflow.start"
	args := map[string]any{"sessionId": session, "title": "Review once", "source": map[string]any{"kind": "view", "pageId": page, "blockId": "board", "actionId": "start"}}
	i95ChatExec(t, m, `CREATE TRIGGER temporarily_block_review BEFORE INSERT ON approvals BEGIN SELECT RAISE(ABORT,'approval storage unavailable');END`)
	failed := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", path, args, 503), "APPROVAL_UNAVAILABLE")
	if !strings.Contains(stringArg(failed, "message"), "重试") {
		t.Fatal(failed)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_action_receipts WHERE page_id=?", 0, page)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 0, session)
	i95ChatExec(t, m, "DROP TRIGGER temporarily_block_review")
	pending := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", path, args, 409), "APPROVAL_REQUIRED")
	id := stringArg(pending, "approvalId")
	if id == "" {
		t.Fatal(pending)
	}
	decision := fiveHTTP(t, mux, "POST", "/api/approvals/"+id+"?sessionId="+session, map[string]any{"decision": "allow_once"}, 200)
	if decision["status"] != "approved" {
		t.Fatal(decision)
	}
	if got := i95ChatObjectAction(t, mux, "workflow.start", args); got["title"] != args["title"] {
		t.Fatal(got)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 1, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants WHERE session_id=?", 0, session)

	// A legacy client may have already obtained a session grant for a particular
	// board operation. Its first click must still acquire the view receipt.
	args["title"] = "Existing grant"
	tool := coreaction.ToolName("workflow.start")
	previous, err := m.createApproval(t.Context(), session, tool, args, "R3", sandboxWorkspaceWrite)
	if err != nil {
		t.Fatal(err)
	}
	approved := fiveHTTP(t, mux, "POST", "/api/approvals/"+previous.ID+"?sessionId="+session, map[string]string{"decision": "allow_session"}, 200)
	if approved["status"] != "approved" || !m.hasSessionGrant(t.Context(), session, tool, args) {
		t.Fatal(approved)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=? AND title=?", 1, session, args["title"])
	const query = "SELECT COUNT(*) FROM approvals WHERE session_id=?"
	var first string
	for i := 0; i < 2; i++ {
		result := i95ChatObjectAction(t, mux, "workflow.start", args)
		id := stringArg(result, "id")
		if id == "" || result["title"] != args["title"] || i > 0 && first != id {
			t.Fatal(result)
		}
		first = id
	}
	assertDeliveryCount(t, m, query, 2, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=? AND title=?", 2, session, args["title"])
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type='action.executed' AND json_extract(payload,'$.source.pageId')=? AND json_extract(payload,'$.action')='workflow.start'`, 1, page)
}
