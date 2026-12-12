package chat

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	coreaction "simo/internal/core/action"
	"simo/internal/platform/llm"
	"simo/internal/platform/tokenmeter"
)

func TestIntegrationOperatorRuntimeConfigRejectsPartialChangesAndAffectsNewApprovals(t *testing.T) {
	m, mux := generationSite(t)
	route := "/api/actions/config.set"
	fiveHTTP(t, mux, "POST", route, map[string]any{"key": "approvalTtlMs", "value": 90000}, 200)
	prior := i95ChatObjectAction(t, mux, "config.get", nil)
	if prior["approvalTtlMs"] != float64(90000) {
		t.Fatal(prior)
	}
	for _, bad := range []map[string]any{
		{"approvalTtlMs": 120000, "other": false},
		{"approvalTtlMs": 120000, "key": "workflowTokenBudget", "value": 300},
		{"approvalTtlMs": 120000, "workflowTokenBudget": -1},
		{"workflowTokenBudget": 600, "approvalTtlMs": 1.2},
	} {
		sol30ErrorCode(t, fiveHTTP(t, mux, "POST", route, bad, 400), "INVALID_ACTION_ARGS")
		current := i95ChatObjectAction(t, mux, "config.get", nil)
		if current["approvalTtlMs"] != prior["approvalTtlMs"] || current["workflowTokenBudget"] != prior["workflowTokenBudget"] {
			t.Fatalf("partial change for %+v: %+v", bad, current)
		}
	}
	pending := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/workflow.start", map[string]any{"title": "Review"}, 409), "APPROVAL_REQUIRED")
	assertDeliveryCount(t, m, "SELECT count(*) FROM approvals WHERE id=? AND status='pending' AND expires_at-created_at=90000", 1, pending["approvalId"])
}

func TestIntegrationActionMetricsCommittedUsageIsFilteredBeforeAggregation(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Owner")
	other := i95ChatSession(t, mux, "main", "Sibling")
	m.meter = tokenmeter.New()
	for _, sample := range []struct{ session, model string }{{owner, "model-b"}, {other, "private-model"}, {owner, "model-a"}} {
		m.provider = llm.NewMockWithScripts(llm.MockScript{
			Deltas: []string{"@@CATEGORY: consultation\nThe requested review is complete."},
			Usage:  &llm.Usage{PromptTokens: 5, CompletionTokens: 3, TotalTokens: 8, Model: sample.model},
		})
		fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": sample.session, "text": "Please summarize the document for " + sample.model}, 202)
		m.wg.Wait()
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM turn_metrics WHERE session_id=? AND total_tokens=8", 2, owner)
	assertDeliveryCount(t, m, "SELECT count(*) FROM turn_metrics WHERE session_id=? AND total_tokens=8", 1, other)
	both := fiveHTTP(t, mux, "GET", "/api/metrics?range=7d&tz=UTC", nil, 200)
	if sol30Object(t, both["totals"])["totalTokens"] != float64(24) {
		t.Fatal(both["totals"])
	}
	messages := i95ChatItems(t, sol30Object(t, both["tables"])["messagesBySession"], 2)
	if sol30Object(t, messages[0])["sessionId"] != owner {
		t.Fatal(messages)
	}
	// Agent-supplied selectors do not alter the established caller's scope.
	result, err := m.executeAction(t.Context(), owner, "system.metrics", map[string]any{"sessionId": other, "tz": "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	report := result.(metricsPayload)
	if report.Totals.TotalTokens != 16 || report.Totals.Turns != 2 || report.Totals.Messages != 4 || len(report.Tables.TokensBySession) != 1 || report.Tables.TokensBySession[0].SessionID != owner {
		t.Fatalf("wrong per-session totals: %+v %+v", report.Totals, report.Tables.TokensBySession)
	}
	models := report.Tables.TokensByModel
	if len(models) != 2 || models[0].Model != "model-a" || models[1].Model != "model-b" {
		t.Fatal(models)
	}
	raw, err := json.Marshal(report)
	if err != nil || strings.Contains(string(raw), other) || strings.Contains(string(raw), "private-model") {
		t.Fatalf("sibling identity in scoped metrics: %v", err)
	}
}

func TestIntegrationSessionGrantFailureDoesNotConsumeThePendingDecision(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	args := map[string]any{"file_path": "report.txt", "content": "approved report"}
	target := filepath.Join(m.sandbox.Workspace, "report.txt")
	request, err := m.createApproval(ctx, "main", "write", args, "R3", sandboxWorkspaceWrite)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "/api/approvals/" + request.ID + "?sessionId=main"
	reject := func(reason string) {
		t.Helper()
		failed := fiveHTTP(t, mux, "POST", endpoint, map[string]string{"decision": "allow_session"}, 503)
		if !strings.Contains(stringArg(failed, "error"), reason) {
			t.Fatal(failed)
		}
		assertDeliveryCount(t, m, "SELECT count(*) FROM approvals WHERE id=? AND status='pending'", 1, request.ID)
		if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("write ran without grant: %v", err)
		}
		if m.hasSessionGrant(ctx, "main", "write", args) {
			t.Fatal("unexpected grant")
		}
	}
	t.Setenv("SIMO_SESSION_GRANT_TTL_MS", "0")
	reject("有效期")
	assertDeliveryCount(t, m, "SELECT count(*) FROM approval_grants", 0)
	t.Setenv("SIMO_SESSION_GRANT_TTL_MS", "120000")
	old := time.Now().Add(-time.Hour).UnixMilli()
	i95ChatExec(t, m, "INSERT INTO approval_grants(id,session_id,tool,grant_key,created_at,expires_at) VALUES('old','main','write','path:report.txt',?,?)", old, old+120000)
	i95ChatExec(t, m, "CREATE TRIGGER expired_grant_busy BEFORE DELETE ON approval_grants BEGIN SELECT RAISE(ABORT,'offline'); END")
	reject("暂时不可用")
	assertDeliveryCount(t, m, "SELECT count(*) FROM approval_grants WHERE id='old'", 1)
	i95ChatExec(t, m, "DROP TRIGGER expired_grant_busy")
	approved := fiveHTTP(t, mux, "POST", endpoint, map[string]string{"decision": "allow_session"}, 200)
	if approved["status"] != "approved" || !m.hasSessionGrant(ctx, "main", "write", args) {
		t.Fatal(approved)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "approved report" {
		t.Fatal(string(data), err)
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM approval_grants WHERE id<>'old' AND expires_at-created_at=120000", 1)
	assertDeliveryCount(t, m, "SELECT count(*) FROM events WHERE type='permission.changed' AND json_extract(payload,'$.grantId')='old'", 1)
}

func TestIntegrationOperatorRuntimeWorkspaceListRecoversAfterStorageRepair(t *testing.T) {
	m, mux := generationSite(t)
	root := m.sandbox.Workspace
	const name = "report.txt"
	const contents = "saved report"
	if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	read := func() {
		t.Helper()
		rows := i95ChatItems(t, i95ChatAction(t, mux, "file.list", nil), 1)
		file := sol30Object(t, rows[0])
		if file["name"] != name || file["size"] != float64(len(contents)) {
			t.Fatal(file)
		}
	}
	read()
	if err := os.Rename(root, root+".retained"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root, []byte("storage temporarily unavailable"), 0600); err != nil {
		t.Fatal(err)
	}
	failed := fiveHTTP(t, mux, "POST", "/api/actions/file.list", nil, 500)
	if err := sol30ErrorCode(t, failed, "WORKSPACE_UNAVAILABLE"); failed["data"] != nil || strings.Contains(stringArg(err, "message"), root) {
		t.Fatal(failed)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root+".retained", root); err != nil {
		t.Fatal(err)
	}
	read()
}

func TestIntegrationAuthorityRecoveryIncompleteCatalogAndApprovalsAreRecoverable(t *testing.T) {
	m, mux := generationSite(t)
	const file = "plan.md"
	if err := os.WriteFile(filepath.Join(m.sandbox.Workspace, file), []byte("Ready for review"), 0600); err != nil {
		t.Fatal(err)
	}
	const catalog = "/api/capabilities/"
	// Credential-free local read. The operator can recover after selecting
	// an invalid tool or supplying incomplete arguments.
	p9Request(t, mux, "POST", catalog+"unknown-capability/run", map[string]any{"sessionId": "main"}, 404)
	p9Request(t, mux, "POST", catalog+"read/run", map[string]any{"sessionId": "main"}, 400)
	valid := p9Request(t, mux, "POST", catalog+"read/run", map[string]any{"sessionId": "main", "arguments": map[string]string{"file_path": file}}, 200)
	if !strings.Contains(stringArg(valid, "result"), "Ready for review") {
		t.Fatal(valid)
	}
	// A queued operation from an earlier version may lack a sandbox value.
	approved, err := m.createApproval(t.Context(), "main", "read", map[string]any{"file_path": file}, "R0", "")
	if err != nil {
		t.Fatal(err)
	}
	decision := fiveHTTP(t, mux, "POST", "/api/approvals/"+approved.ID+"?sessionId=main", map[string]string{"decision": "allow_once"}, 200)
	if !strings.Contains(stringArg(decision, "result"), "Ready for review") {
		t.Fatal(decision)
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM approvals WHERE id=? AND status='approved' AND dispatch_state='done'", 1, approved.ID)
	if content, err := os.ReadFile(filepath.Join(m.sandbox.Workspace, file)); err != nil || string(content) != "Ready for review" {
		t.Fatal(err, string(content))
	}
}

func TestIntegrationAuthorityRecoveryCallerGrantCannotHideAnUnavailableWorkflowService(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Existing team review")
	const page = "view-legacy-review-outage"
	block := i95ViewBlock("board", "action", nil)
	block["actions"] = []any{map[string]any{"id": "start", "action": "workflow.start", "confirm": "risk"}}
	schema := i95ViewSchema(block)
	schema["equivalence"] = map[string]any{"chatPrompt": "Open a review workflow"}
	i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": session, "pageId": page, "schema": schema, "reason": "Open a review board"})
	args := map[string]any{"sessionId": session, "title": "Eligible review", "source": map[string]any{"kind": "view", "pageId": page, "blockId": "board", "actionId": "start"}}
	req, err := m.createApproval(t.Context(), session, coreaction.ToolName("workflow.start"), args, "R3", sandboxWorkspaceWrite)
	if err != nil {
		t.Fatal(err)
	}
	fiveHTTP(t, mux, "POST", "/api/approvals/"+req.ID+"?sessionId="+session, map[string]string{"decision": "allow_session"}, 200)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 1, session)
	m.taskSvc = nil
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/workflow.start", args, 501), "ACTION_UNSUPPORTED")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 1, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 1, session)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type='action.executed' AND json_extract(payload,'$.source.pageId')=?`, 0, page)
}
