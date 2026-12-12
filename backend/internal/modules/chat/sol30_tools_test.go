package chat

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreaction "simo/internal/core/action"
	"simo/internal/core/eventlog"
	coreSession "simo/internal/core/session"
	"simo/internal/platform/llm"
)

func sol30CallTool(t *testing.T, m *Module, session, tool, raw string) string {
	t.Helper()
	return m.executeTool(t.Context(), session, llm.ToolCall{
		ID: "unit-call", Type: "function", Function: llm.FunctionCall{Name: tool, Arguments: raw},
	})
}

func sol30ToolAudit(t *testing.T, f loopFixture, tool, session, decision, risk, sandbox string) map[string]any {
	t.Helper()
	if len(f.events.entries) != 1 || f.events.entries[0].typ != eventlog.TypeToolCall {
		t.Fatalf("expected one tool audit event: %v", f.events.entries)
	}
	data := sol30Object(t, f.events.entries[0].data)
	for key, expected := range map[string]string{
		"tool": tool, "sessionId": session, "decision": decision, "risk": risk, "sandbox": sandbox,
	} {
		if data[key] != expected {
			t.Fatalf("audit %s = %v, want %s: %v", key, data[key], expected, data)
		}
	}
	return data
}

func TestUnitSol30ToolSandboxAndEscalationDecisions(t *testing.T) {
	for _, tc := range []struct {
		name, tool, raw, mode, policy, risk, code string
	}{
		{"invalid escalation", "read", `{"sandbox_permissions":"superuser"}`, sandboxReadOnly, approvalAsk, "R4", "invalid_escalation"},
		{"same scope escalation", "read", `{"sandbox_permissions":"read-only","justification":"read note"}`, sandboxReadOnly, approvalAsk, "R4", "invalid_escalation"},
		{"skips intermediate scope", "read", `{"sandbox_permissions":"danger-full-access","justification":"read note"}`, sandboxReadOnly, approvalAsk, "R4", "invalid_escalation"},
		{"blank escalation reason", "read", `{"sandbox_permissions":"workspace-write","justification":"  "}`, sandboxReadOnly, approvalAsk, "R4", "justification_required"},
		{"workspace rejects an outside write", "write", `{"file_path":"../outside.md"}`, sandboxWorkspaceWrite, approvalAsk, "R0", "sandbox_denied"},
		{"read only blocks scripts", "run_python", `{"code":"print(1)"}`, sandboxReadOnly, approvalAsk, "R0", "sandbox_denied"},
		{"read only blocks shell", "pwsh", `{"command":"Get-Date"}`, sandboxReadOnly, approvalAsk, "R0", "sandbox_denied"},
		{"read only blocks generator", "make_pdf", `{"filename":"report.pdf"}`, sandboxReadOnly, approvalAsk, "R0", "sandbox_denied"},
		{"bare legacy deletion is refused", "delete_file", `{"path":"note.md"}`, sandboxWorkspaceWrite, approvalAsk, "R2", "denied_tool"},
		{"registered destructive tool is refused", coreaction.ToolName("file.delete"), `{"id":"note"}`, sandboxWorkspaceWrite, approvalAsk, "R4", "denied_r4"},
		{"registered workflow cannot bypass never", coreaction.ToolName("workflow.start"), `{}`, sandboxWorkspaceWrite, approvalNever, "R3", "denied"},
		{"never disables web reads requiring approval", "web_fetch", `{"url":"https://example.test/summary"}`, sandboxReadOnly, approvalNever, "R2", "approval_required"},
		{"never disables web searches requiring approval", "web_search", `{"query":"unused test query"}`, sandboxReadOnly, approvalNever, "R2", "approval_required"},
		{"legacy action editing is refused", "actions_invoke", `{"name":"chat.correct"}`, sandboxWorkspaceWrite, approvalAsk, "R0", "edit_disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			f.m.sandbox = unitToolModule(t).sandbox
			f.m.perms.set("review", permissionSettings{Sandbox: tc.mode, Approval: tc.policy})
			result := sol30CallTool(t, f.m, "review", tc.tool, tc.raw)
			if !strings.Contains(result, "code="+tc.code) {
				t.Fatalf("tool returned %q, want %s", result, tc.code)
			}
			name := tc.tool
			if name == "delete_file" {
				name = "delete"
			}
			audit := sol30ToolAudit(t, f, name, "review", "deny", tc.risk, tc.mode)
			if audit["result"] != result {
				t.Fatalf("audit did not record the refusal: %v", audit)
			}
			switch tc.tool {
			case "web_fetch":
				if audit["domain"] != "example.test" || audit["url"] != "https://example.test/summary" {
					t.Fatalf("web fetch refusal did not include its destination: %v", audit)
				}
			case "web_search":
				if audit["query"] != "unused test query" {
					t.Fatalf("web search refusal did not include its query: %v", audit)
				}
			case "make_pdf":
				if audit["filename"] != "report.pdf" {
					t.Fatalf("generator refusal omitted filename: %v", audit)
				}
			}
		})
	}
}

func TestUnitSol30ToolApprovalAuditAndLegacyName(t *testing.T) {
	for _, tc := range []struct {
		name, asAsked, asStored, lastUser string
		storageFailure                    bool
	}{
		{"keeps the submitted alias", "write_file", "write_file", "ordinary request", false},
		{"projects canonical name for legacy long approvals", "write_file", "write", "请核对超时审批", false},
		{"returns storage failure without executing the tool", "write_file", "write_file", "ordinary request", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			f.m.sandbox = unitToolModule(t).sandbox
			const session = "draft"
			const argument = `{"path":"workspace/note.md","content":"draft"}`
			const normalized = `{"content":"draft","file_path":"workspace/note.md","path":"workspace/note.md"}`
			f.sql.ExpectQuery("SELECT 1 FROM approval_grants").
				WithArgs(session, "write", "path:note.md", "path:note.md", sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnError(sql.ErrNoRows)
			f.sql.ExpectQuery("SELECT COALESCE").WithArgs(session).WillReturnRows(sqlmock.NewRows([]string{"text"}).AddRow(tc.lastUser))
			f.sql.ExpectBegin()
			insert := f.sql.ExpectExec("INSERT INTO approvals").WithArgs(sqlmock.AnyArg(), tc.asStored,
				normalized, "pending", "R1", sandboxWorkspaceWrite, session, sqlmock.AnyArg(), sqlmock.AnyArg(),
				"deny_and_pause", []byte(`{"taskId":""}`), "", 0)
			if tc.storageFailure {
				insert.WillReturnError(errors.New("approval unavailable"))
				f.sql.ExpectRollback()
			} else {
				insert.WillReturnResult(sqlmock.NewResult(1, 1))
				f.sql.ExpectCommit()
			}

			got := sol30CallTool(t, f.m, session, tc.asAsked, argument)
			audit := sol30ToolAudit(t, f, "write", session, "ask", "R1", sandboxWorkspaceWrite)
			if audit["args"] != normalized || audit["escalated"] != false {
				t.Fatalf("audit did not identify normalized request: %v", audit)
			}
			if tc.storageFailure {
				if !strings.Contains(got, "approval unavailable") || !strings.Contains(got, "code=approval_failed") ||
					audit["result"] != got {
					t.Fatalf("approval failure result %q, audit %v", got, audit)
				}
			} else if !strings.HasPrefix(got, "PENDING_APPROVAL approvalId=appr") ||
				!strings.Contains(got, "tool=write_file") || audit["result"] != nil {
				t.Fatalf("approval result %q, audit %v", got, audit)
			}
			if _, observed := f.m.reads.check(session, filepath.Join(f.m.sandbox.Workspace, "note.md")); observed {
				t.Fatal("unapproved write updated the read guard")
			}
		})
	}
}

func TestUnitSol30ToolEscalationRequiresNewApproval(t *testing.T) {
	f := unitLoop(t)
	f.m.perms.set("review", permissionSettings{Sandbox: sandboxReadOnly, Approval: approvalAsk})
	const raw = `{"file_path":"note.md","justification":"read sealed note","sandbox_permissions":"workspace-write"}`
	f.sql.ExpectBegin()
	f.sql.ExpectExec("INSERT INTO approvals").WithArgs(sqlmock.AnyArg(), "read", raw, "pending",
		"R4", sandboxWorkspaceWrite, "review", sqlmock.AnyArg(), sqlmock.AnyArg(), "deny_and_pause",
		[]byte(`{"taskId":""}`), "", 0).WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectCommit()

	result := sol30CallTool(t, f.m, "review", "read", raw)
	if !strings.HasPrefix(result, "PENDING_APPROVAL approvalId=appr") {
		t.Fatalf("escalation did not pause for approval: %q", result)
	}
	audit := sol30ToolAudit(t, f, "read", "review", "ask", "R4", sandboxWorkspaceWrite)
	if audit["escalated"] != true || audit["args"] != raw ||
		f.m.currentPermissions("review").Sandbox != sandboxReadOnly {
		t.Fatalf("escalation changed persistent permissions or lost request audit: %v", audit)
	}
}

func TestUnitSol30ToolGrantRunsScopedActionAndRecordsAllow(t *testing.T) {
	f := unitLoop(t)
	workflow := &sol30WorkflowPort{}
	f.m.taskSvc = workflow
	const raw = `{"title":"Build summary"}`
	tool := coreaction.ToolName("workflow.start")
	f.sql.ExpectQuery("SELECT 1 FROM approval_grants").
		WithArgs("review", tool, "args:"+raw, "args:"+raw, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"ok"}).AddRow(1))

	result := sol30CallTool(t, f.m, "review", tool, raw)
	var data map[string]any
	if err := json.Unmarshal([]byte(result), &data); err != nil ||
		data["id"] != "wf-1" || data["sessionId"] != "review" || data["title"] != "Build summary" {
		t.Fatalf("granted tool result = %q (%v)", result, err)
	}
	if len(workflow.input.Tasks) != 1 || workflow.input.Tasks[0].Title != "Build summary" {
		t.Fatalf("granted workflow got incorrect task plan: %+v", workflow.input)
	}
	audit := sol30ToolAudit(t, f, tool, "review", "allow", "R3", sandboxWorkspaceWrite)
	if audit["args"] != raw || audit["result"] != result {
		t.Fatalf("granted action audit = %v", audit)
	}
}

func TestUnitSol30ToolActionDiscoveryAndInvocation(t *testing.T) {
	f := unitLoop(t)
	sessions := &sol30SessionPort{rows: []coreSession.Session{{ID: "child", Title: "Quote"}}}
	f.m.sessions = sessions

	for _, tc := range []struct {
		label, name, raw, code string
	}{
		{"malformed JSON", "actions_describe", `{"name":`, "bad_arguments"},
		{"unknown action", "actions_describe", `{"name":"bad.name"}`, "unknown_action"},
		{"unknown tool", "nonexistent", "", "unknown_tool"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			got := sol30CallTool(t, f.m, "child", tc.name, tc.raw)
			if !strings.Contains(got, "code="+tc.code) {
				t.Fatalf("%s result = %q", tc.label, got)
			}
		})
	}
	decode := func(name, raw string) map[string]any {
		t.Helper()
		result := sol30CallTool(t, f.m, "child", name, raw)
		var payload map[string]any
		if err := json.Unmarshal([]byte(result), &payload); err != nil {
			t.Fatalf("%s returned %q: %v", name, result, err)
		}
		return payload
	}
	details := decode("actions_describe", `{"name":"session.get"}`)
	if details["readOnly"] != true || details["risk"] != "R0" ||
		details["toolName"] != coreaction.ToolName("session.get") {
		t.Fatalf("session.get tool contract = %v", details)
	}
	directory := decode("actions_describe", `{"namespace":"session"}`)
	items, ok := directory["actions"].([]any)
	if !ok || len(items) == 0 || directory["count"] != float64(len(items)) {
		t.Fatalf("session directory = %v", directory)
	}
	for _, item := range items {
		name, _ := sol30Object(t, item)["name"].(string)
		if !strings.HasPrefix(name, "session.") {
			t.Fatalf("session namespace leaked action %q", name)
		}
	}
	for _, raw := range []string{
		`{"name":"simo_session_get","args":{"id":"child"},"id":"invalid"}`,
		`{"name":"session.get","id":"child"}`,
	} {
		got := decode("actions_invoke", raw)
		if got["id"] != "child" || got["title"] != "Quote" {
			t.Fatalf("action args precedence or alias failed: %v", got)
		}
	}
	missing := sol30CallTool(t, f.m, "child", "actions_invoke", `{"name":"session.get","id":"absent"}`)
	if !strings.Contains(missing, coreSession.ErrNotFound.Error()) {
		t.Fatalf("action failure is missing from tool result: %q", missing)
	}
}

func TestUnitSol30ApprovedToolPermissionRecheck(t *testing.T) {
	for _, tc := range []struct {
		label, sessionMode, policy, approvalScope string
	}{
		{"approval was for different scope", sandboxWorkspaceWrite, approvalAsk, sandboxFullAccess},
		{"policy now denies approvals", sandboxWorkspaceWrite, approvalNever, sandboxWorkspaceWrite},
		{"write permission withdrawn", sandboxReadOnly, approvalAsk, sandboxWorkspaceWrite},
	} {
		t.Run(tc.label, func(t *testing.T) {
			m := unitToolModule(t)
			m.perms.set("changed", permissionSettings{Sandbox: tc.sessionMode, Approval: tc.policy})
			result := m.runApprovedTool(t.Context(), "write_file", map[string]any{"path": "note.md", "content": "draft"},
				tc.approvalScope, "changed")
			if !strings.Contains(result, "code=denied") || !strings.Contains(result, "重新申请") {
				t.Fatalf("stale permission result: %q", result)
			}
		})
	}

	f := unitLoop(t)
	sessions := &sol30SessionPort{rows: []coreSession.Session{{ID: "child", Title: "Approved"}}}
	f.m.sessions = sessions
	output := f.m.runApprovedTool(t.Context(), coreaction.ToolName("session.get"), map[string]any{"id": "child"}, "", "review")
	var result map[string]any
	if err := json.Unmarshal([]byte(output), &result); err != nil || result["title"] != "Approved" || result["id"] != "child" {
		t.Fatalf("approved tool with implicit sandbox failed: %q (%v)", output, err)
	}
	for _, tool := range []string{"write", "edit", "pwsh", "run_python", "make_pdf"} {
		if err := f.m.revalidateApproved(tool, nil, sandboxReadOnly); err == nil ||
			!strings.Contains(err.Error(), "sandbox_denied") {
			t.Fatalf("%s was revalidated under read-only: %v", tool, err)
		}
	}
	m := unitToolModule(t)
	if err := m.revalidateApproved("edit", map[string]any{"file_path": "../outside"}, sandboxWorkspaceWrite); err == nil ||
		!strings.Contains(err.Error(), "sandbox_denied") {
		t.Fatalf("outside edit was revalidated: %v", err)
	}
}
