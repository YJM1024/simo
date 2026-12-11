package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	coreaction "simo/internal/core/action"
	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func i95ToolScriptCall(t *testing.T, id, tool string, args map[string]any) llm.ToolCall {
	t.Helper()
	return llm.ToolCall{ID: id, Type: "function", Function: llm.FunctionCall{Name: tool, Arguments: sol30JSON(t, args)}}
}

func i95ToolTurnScripts(calls ...[]llm.ToolCall) *llm.Mock {
	scripts := make([]llm.MockScript, 0, len(calls)*2)
	for _, round := range calls {
		scripts = append(scripts, llm.MockScript{ToolCalls: round}, llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已记录本次工具回执。"}})
	}
	return llm.NewMockWithScripts(scripts...)
}

func i95ReadModelToolTurn(t *testing.T, m *Module, mux *http.ServeMux, model *llm.Mock, owner, text string) map[string]string {
	t.Helper()
	before := len(model.Requests())
	fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": owner, "text": text}, 202)
	m.wg.Wait()
	requests := model.Requests()
	if len(requests) != before+2 {
		t.Fatalf("chat received %d model requests for %q, expected tool step and reply", len(requests)-before, text)
	}
	returned := map[string]string{}
	for _, msg := range requests[len(requests)-1].Messages {
		if msg.Role == "tool" {
			returned[msg.ToolCallID] = msg.Content
		}
	}
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM messages WHERE session_id=? AND role='agent' AND text='已记录本次工具回执。' AND status='done'`, (before+2)/2, owner)
	return returned
}

func TestIntegrationI95LegacyToolSearchShowsScopedResultsAndBoundedListing(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Review an imported statement folder")
	m.taskSvc = nil
	base := filepath.Join(m.sandbox.Workspace, "statements")
	if err := os.MkdirAll(base, 0700); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= maxGlobResults+3; n++ {
		text := "Status: pending\n"
		if n == 7 {
			text = "Approved in quarter 4\n"
		}
		if err := os.WriteFile(filepath.Join(base, fmt.Sprintf("receipt-%03d.txt", n)), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(m.sandbox.Workspace, "separate-summary.txt"), []byte("Approved in quarter 4\n"), 0600); err != nil {
		t.Fatal(err)
	}
	artifactDir := filepath.Join(m.sandbox.Artifacts, "imported-reference")
	if err := os.MkdirAll(artifactDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifactDir, "reference.txt"), []byte("Reviewed historical amount\n"), 0600); err != nil {
		t.Fatal(err)
	}
	first := []llm.ToolCall{
		i95ToolScriptCall(t, "list-statements", "list_dir", map[string]any{"path": "statements", "pattern": "*.txt"}),
		i95ToolScriptCall(t, "search-statements", "search_text", map[string]any{"path": "statements", "query": "Approved in quarter 4"}),
		i95ToolScriptCall(t, "workspace-prefixed-file", "read_file", map[string]any{"path": "workspace/statements/receipt-007.txt"}),
		i95ToolScriptCall(t, "search-artifacts", "search_text", map[string]any{"path": artifactDir, "query": "Reviewed historical amount"}),
	}
	second := []llm.ToolCall{
		i95ToolScriptCall(t, "no-matches", "search_text", map[string]any{"path": "statements", "query": "Archived in quarter 1"}),
		i95ToolScriptCall(t, "empty-search", "search_text", map[string]any{"path": "statements"}),
		i95ToolScriptCall(t, "invalid-regex", "search_text", map[string]any{"path": "statements", "query": "["}),
		i95ToolScriptCall(t, "empty-list", "list_dir", map[string]any{}),
		i95ToolScriptCall(t, "blank-path", "read_file", map[string]any{"path": " "}),
	}
	model := i95ToolTurnScripts(first, second)
	m.provider = model
	t.Cleanup(m.wg.Wait)
	read := i95ReadModelToolTurn(t, m, mux, model, owner, "Please locate the approved statement")
	files := strings.Split(read["list-statements"], "\n")
	if len(files) != maxGlobResults || files[0] != "statements/receipt-001.txt" || files[len(files)-1] != "statements/receipt-100.txt" {
		t.Fatalf("wrong scoped file listing: %v", files)
	}
	if matches := strings.TrimSpace(read["search-statements"]); matches != "statements/receipt-007.txt:1: Approved in quarter 4" {
		t.Fatalf("wrong matching owner or row: %q", matches)
	}
	if read["workspace-prefixed-file"] != "Approved in quarter 4\n" || !strings.HasSuffix(strings.TrimSpace(read["search-artifacts"]), "imported-reference/reference.txt:1: Reviewed historical amount") {
		t.Fatalf("configured workspace and artifact roots did not provide the requested evidence: %v", read)
	}
	invalid := i95ReadModelToolTurn(t, m, mux, model, owner, "Check whether the folder contains earlier statements")
	for id, want := range map[string]string{"no-matches": "（无匹配）", "empty-search": "code=bad_arguments", "invalid-regex": "code=bad_pattern", "empty-list": "code=bad_arguments", "blank-path": "code=path_denied"} {
		if !strings.Contains(invalid[id], want) {
			t.Fatalf("tool %s produced %q, missing %q", id, invalid[id], want)
		}
	}
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?
		AND json_extract(payload,'$.tool') IN ('glob','grep','read') AND json_extract(payload,'$.decision')='allow'`, 9, eventlog.TypeToolCall, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 0, owner)
	i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/sessions/"+owner+"/files", nil, 200)["files"], 0)
}

func TestIntegrationI95WorkspaceWriteNeedsDurableApprovalAndCurrentObservation(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Review the changed closing statement")
	m.taskSvc = nil
	const name = "closing-statement.txt"
	const before, changed, approved = "original snapshot", "new source totals after observation", "operator-approved totals"
	path := filepath.Join(m.sandbox.Workspace, name)
	put := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	requireFile := func(want string) {
		t.Helper()
		if bytes, err := os.ReadFile(path); err != nil || string(bytes) != want {
			t.Fatalf("stored statement %q, want %q (%v)", bytes, want, err)
		}
	}
	put(before)
	write := []llm.ToolCall{i95ToolScriptCall(t, "save-statement", "write_file", map[string]any{"path": name, "content": approved})}
	read := []llm.ToolCall{i95ToolScriptCall(t, "read-statement", "read_file", map[string]any{"path": name})}
	model := i95ToolTurnScripts(write, write, read, write, read, write)
	m.provider = model
	t.Cleanup(m.wg.Wait)
	send := func(text string) map[string]string { return i95ReadModelToolTurn(t, m, mux, model, owner, text) }
	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_model_write_approval BEFORE INSERT ON approvals
		BEGIN SELECT RAISE(ABORT, 'temporary approval writer failure'); END`)
	if failed := send("Prepare the reviewed statement")["save-statement"]; !strings.Contains(failed, "code=approval_failed") || strings.Contains(failed, "PENDING_APPROVAL") {
		t.Fatal(failed)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 0, owner)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?
		AND json_extract(payload,'$.tool')='write' AND json_extract(payload,'$.result') LIKE '%code=approval_failed%'`, 1, eventlog.TypeToolCall, owner)
	requireFile(before)
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_model_write_approval")
	apply := func(message, want string) string {
		t.Helper()
		pending := send(message)["save-statement"]
		if !strings.Contains(pending, "PENDING_APPROVAL") || !strings.Contains(pending, "tool=write_file") {
			t.Fatalf("no persisted legacy-tool approval: %q", pending)
		}
		var id string
		if err := m.store.QueryRow(t.Context(), "SELECT id FROM approvals WHERE session_id=? AND tool='write_file' AND status='pending'", owner).Scan(&id); err != nil || !strings.Contains(pending, id) {
			t.Fatalf("tool prompt and stored approval did not match: %q %q (%v)", pending, id, err)
		}
		address := "/api/approvals/" + id + "?sessionId=" + owner
		decision := fiveHTTP(t, mux, "POST", address, map[string]any{"decision": "allow_once"}, 200)
		if decision["status"] != "approved" || !strings.Contains(stringArg(decision, "result"), want) {
			t.Fatalf("wrong approved write outcome: %v, expected %q", decision, want)
		}
		return address
	}
	apply("Try the replacement after storage recovers", "code=FS_NOT_OBSERVED")
	requireFile(before)
	if loaded := send("Read the current statement")["read-statement"]; loaded != before {
		t.Fatal(loaded)
	}
	put(changed)
	apply("Try saving the previous version", "code=FS_STALE_VERSION")
	requireFile(changed)
	i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/sessions/"+owner+"/files?kind=workspace", nil, 200)["files"], 0)
	if loaded := send("Read the current source totals")["read-statement"]; loaded != changed {
		t.Fatal(loaded)
	}
	last := apply("Save the reviewed totals based on the latest source", "OK: 已写入 closing-statement.txt")
	requireFile(approved)
	fiveHTTP(t, mux, "POST", last, map[string]any{"decision": "allow_once"}, 409)
	delivery := sol30Object(t, i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/sessions/"+owner+"/files?kind=workspace", nil, 200)["files"], 1)[0])
	if download := generationHTTP(t, mux, stringArg(delivery, "downloadUrl")); delivery["name"] != name || download.Body.String() != approved {
		t.Fatalf("delivery did not match durable content: %v %s", delivery, download.Body)
	}
	i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/sessions/main/files?kind=workspace", nil, 200)["files"], 0)
}

func TestIntegrationI95ApprovedPythonPreservesNativeStreamsAndExitStatus(t *testing.T) {
	m, mux := generationSite(t)
	python := m.pythonExecutable()
	if python == "" {
		t.Skip("Python not installed")
	}
	owner := i95ChatSession(t, mux, "main", "Review local validator output")
	m.taskSvc = nil
	const file, record = "runner-summary.txt", "ledger | 2026"
	const script = `from pathlib import Path
import sys
record = " | ".join(sys.argv[1:])
p = Path("runner-summary.txt")
with p.open("a", encoding="utf-8", newline="\n") as handle:
    handle.write(record + "\n")
sys.stdout.write(record)
sys.stderr.write("validation incomplete")
sys.exit(7)
`
	const nativeReply = record + "\n[stderr]\nvalidation incomplete\n[exit code: 7]"
	missing := []llm.ToolCall{i95ToolScriptCall(t, "incomplete-script", "run_python", map[string]any{})}
	run := []llm.ToolCall{i95ToolScriptCall(t, "validate-statement", "run_python", map[string]any{"code": script, "args": " ledger  2026 ", "timeout_ms": 4000})}
	model := i95ToolTurnScripts(missing, run, run, run)
	m.provider = model
	t.Cleanup(m.wg.Wait)
	path := filepath.Join(m.sandbox.Workspace, file)
	approve := func(text, call string) (string, string) {
		t.Helper()
		asked := i95ReadModelToolTurn(t, m, mux, model, owner, text)[call]
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("unapproved process left a work file: %v", err)
		}
		var id string
		if err := m.store.QueryRow(t.Context(), "SELECT id FROM approvals WHERE session_id=? AND tool='run_python' AND status='pending'", owner).Scan(&id); err != nil || !strings.Contains(asked, "PENDING_APPROVAL") || !strings.Contains(asked, id) {
			t.Fatalf("no recorded local run approval: %q (%v)", asked, err)
		}
		address := "/api/approvals/" + id + "?sessionId=" + owner
		out := fiveHTTP(t, mux, "POST", address, map[string]any{"decision": "allow_once"}, 200)
		if out["status"] != "approved" {
			t.Fatal(out)
		}
		return stringArg(out, "result"), id
	}
	if result, _ := approve("Check the unfinished validator request", "incomplete-script"); !strings.Contains(result, "code=bad_arguments") || strings.Contains(result, "exit code") {
		t.Fatalf("blank native command reported an execution: %q", result)
	}
	m.pythonPath = filepath.Join(t.TempDir(), "temporarily-unavailable-python")
	if result, _ := approve("Try the validator while its configured interpreter is unavailable", "validate-statement"); !strings.Contains(result, "code=python_missing") || strings.Contains(result, "exit code") {
		t.Fatalf("unavailable interpreter returned a native result: %q", result)
	}
	m.pythonPath = python
	tmpRoot := filepath.Join(m.sandbox.Home, "tmp")
	if err := os.WriteFile(tmpRoot, []byte("temporary directory is unavailable"), 0600); err != nil {
		t.Fatal(err)
	}
	if result, _ := approve("Try the validator while its temporary directory is unavailable", "validate-statement"); !strings.Contains(result, "code=io_error") || strings.Contains(result, "exit code") {
		t.Fatalf("unstarted Python process reported an execution: %q", result)
	}
	if err := os.Remove(tmpRoot); err != nil {
		t.Fatal(err)
	}
	result, id := approve("Run the local ledger validator", "validate-statement")
	if result != nativeReply {
		t.Fatalf("outcome lost native stdout, stderr, or status: %q", result)
	}
	saved := sol30Object(t, fiveHTTP(t, mux, "GET", "/api/approvals/"+id, nil, 200)["approval"])
	if saved["result"] != nativeReply {
		t.Fatal(saved)
	}
	fiveHTTP(t, mux, "POST", "/api/approvals/"+id+"?sessionId="+owner, map[string]any{"decision": "allow_once"}, 409)
	if content, err := os.ReadFile(path); err != nil || string(content) != record+"\n" {
		t.Fatalf("native process did not leave exactly one result: %q (%v)", content, err)
	}
	if created, err := os.ReadDir(tmpRoot); err != nil || len(created) != 0 {
		t.Fatalf("approved Python left temporary source files: %v (%v)", created, err)
	}
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM messages WHERE session_id=? AND approval_id=? AND text LIKE '%[exit code: 7]'`, 1, owner, id)
}

func TestIntegrationI95WorkspaceExportRecoversFromExistingFileAndDirectoryCollisions(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Publish the revised invoice export")
	m.taskSvc = nil
	root := filepath.Join(m.sandbox.Workspace, "quarterly-export")
	target := filepath.Join(root, "invoices.csv")
	const content = "invoice,total\n17,42\n"
	if err := os.WriteFile(root, []byte("Manifest from the previous export"), 0600); err != nil {
		t.Fatal(err)
	}
	write := []llm.ToolCall{i95ToolScriptCall(t, "write-invoices", "write_file", map[string]any{"path": "quarterly-export/invoices.csv", "content": content})}
	model := i95ToolTurnScripts(write, write, write)
	m.provider = model
	t.Cleanup(m.wg.Wait)
	const query = "/api/sessions/"
	files := query + owner + "/files?kind=workspace"
	confirm := func(text string) string {
		t.Helper()
		asked := i95ReadModelToolTurn(t, m, mux, model, owner, text)["write-invoices"]
		var id string
		if err := m.store.QueryRow(t.Context(), "SELECT id FROM approvals WHERE session_id=? AND status='pending'", owner).Scan(&id); err != nil || !strings.Contains(asked, id) {
			t.Fatalf("workspace export had no pending approval: %q (%v)", asked, err)
		}
		decision := fiveHTTP(t, mux, "POST", "/api/approvals/"+id+"?sessionId="+owner, map[string]any{"decision": "allow_once"}, 200)
		return stringArg(decision, "result")
	}
	if result := confirm("Create the approved invoice export"); !strings.Contains(result, "创建目录失败") || !strings.Contains(result, "code=write_failed") {
		t.Fatalf("file occupying the export folder returned %q", result)
	}
	if body, err := os.ReadFile(root); err != nil || string(body) != "Manifest from the previous export" {
		t.Fatalf("the original manifest changed: %q (%v)", body, err)
	}
	i95ChatItems(t, fiveHTTP(t, mux, "GET", files, nil, 200)["files"], 0)
	if err := os.Rename(root, root+".manifest"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	if result := confirm("Create the approved export after moving the manifest"); !strings.Contains(result, "写入失败") || !strings.Contains(result, "code=write_failed") {
		t.Fatalf("existing folder at the destination returned %q", result)
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		t.Fatalf("the export tool changed the earlier directory: %v (%v)", info, err)
	}
	i95ChatItems(t, fiveHTTP(t, mux, "GET", files, nil, 200)["files"], 0)
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if result := confirm("Create the approved export at the cleared destination"); !strings.Contains(result, "OK: 已写入 quarterly-export/invoices.csv") {
		t.Fatalf("recovered export missing its written receipt: %q", result)
	}
	delivery := sol30Object(t, i95ChatItems(t, fiveHTTP(t, mux, "GET", files, nil, 200)["files"], 1)[0])
	if output := generationHTTP(t, mux, stringArg(delivery, "downloadUrl")); delivery["name"] != "invoices.csv" || output.Body.String() != content {
		t.Fatalf("recovered export delivery did not match the CSV: %v %s", delivery, output.Body)
	}
}

type i95ToolApprovalCommitGate struct {
	chatStore
	committed, proceed chan struct{}
	paused             atomic.Bool
}

func (g *i95ToolApprovalCommitGate) Write(ctx context.Context, write func(*sql.Tx) error) error {
	err := g.chatStore.Write(ctx, write)
	if err == nil && g.paused.CompareAndSwap(false, true) {
		close(g.committed)
		<-g.proceed
	}
	return err
}

func TestIntegrationI95ApprovedWriteRechecksPermissionAfterItsDecisionCommits(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Reviewed export")
	m.taskSvc = nil
	const name, content = "project-export.txt", "operator-reviewed values"
	tool := []llm.ToolCall{i95ToolScriptCall(t, "export-values", "write_file", map[string]any{"path": name, "content": content})}
	model := i95ToolTurnScripts(tool, tool)
	m.provider = model
	t.Cleanup(m.wg.Wait)
	path := filepath.Join(m.sandbox.Workspace, name)
	approval := func(text string) string {
		t.Helper()
		asked := i95ReadModelToolTurn(t, m, mux, model, owner, text)["export-values"]
		var id string
		if err := m.store.QueryRow(t.Context(), "SELECT id FROM approvals WHERE session_id=? AND tool='write_file' AND status='pending'", owner).Scan(&id); err != nil || !strings.Contains(asked, id) {
			t.Fatalf("no matching tool approval: %q (%v)", asked, err)
		}
		return id
	}
	const decide = `{"decision":"allow_once"}`
	address := func(id string) string { return "/api/approvals/" + id + "?sessionId=" + owner }
	id := approval("Prepare my reviewed export")
	gate := &i95ToolApprovalCommitGate{chatStore: m.store, committed: make(chan struct{}), proceed: make(chan struct{})}
	m.store = gate
	release := sync.OnceFunc(func() { close(gate.proceed) })
	defer release()
	finished := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequestWithContext(t.Context(), "POST", address(id), strings.NewReader(decide))
		req.RemoteAddr = "127.0.0.1:50000"
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, req)
		finished <- recorder
	}()
	awaitChatTest(t, gate.committed, "operator confirmed while the actual approval row was being dispatched")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND status='approved' AND dispatch_state='executing'", 1, id)
	fiveHTTP(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": owner, "sandbox": "read-only"}, 200)
	release()
	reply := awaitChatTest(t, finished, "dispatch accepts the newly configured read-only scope")
	var payload map[string]any
	if err := json.Unmarshal(reply.Body.Bytes(), &payload); err != nil || reply.Code != 200 || !strings.Contains(stringArg(payload, "result"), "code=denied") {
		t.Fatalf("operator saw the wrong dispatch outcome: %d %s (%v)", reply.Code, reply.Body, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the old scope was used to write the prepared export: %v", err)
	}
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM approvals WHERE id=? AND dispatch_state='done' AND result LIKE '%code=denied%'`, 1, id)
	i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/sessions/"+owner+"/files?kind=workspace", nil, 200)["files"], 0)
	fiveHTTP(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": owner, "sandbox": "workspace-write"}, 200)
	fiveHTTP(t, mux, "POST", address(id), map[string]any{"decision": "allow_once"}, 409)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the old decision was replayed after policy restored: %v", err)
	}
	newID := approval("Submit an export under the restored permission")
	if newID == id {
		t.Fatal("new write reused an executed decision")
	}
	fiveHTTP(t, mux, "POST", address(newID), map[string]any{"decision": "allow_once"}, 200)
	if body, err := os.ReadFile(path); err != nil || string(body) != content {
		t.Fatalf("restored scope did not persist the operator-approved bytes: %q (%v)", body, err)
	}
	i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/sessions/"+owner+"/files?kind=workspace", nil, 200)["files"], 1)
}

func TestIntegrationI95ReadOnlyToolUsePreservesWorkspaceAndReadableEvidence(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Read-only document review")
	m.taskSvc = nil
	const name, content = "ready-for-review.txt", "Existing signed statement"
	path := filepath.Join(m.sandbox.Workspace, name)
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	fiveHTTP(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": owner, "sandbox": "read-only"}, 200)
	checks := []llm.ToolCall{
		i95ToolScriptCall(t, "read-kept", "read_file", map[string]any{"path": name}),
		i95ToolScriptCall(t, "powershell-read-only", "pwsh", map[string]any{"command": "Write-Output 'Review only'"}),
		i95ToolScriptCall(t, "document-read-only", "make_docx", map[string]any{"filename": "review-notes.docx", "title": "Review notes", "markdown": "Prepare discussion notes"}),
		i95ToolScriptCall(t, "obsolete-delete-tool", "delete_file", map[string]any{"path": name}),
		i95ToolScriptCall(t, "unknown-scope", "list_dir", map[string]any{"pattern": "*.txt", "sandbox_permissions": "review-only"}),
		i95ToolScriptCall(t, "same-scope", "list_dir", map[string]any{"pattern": "*.txt", "sandbox_permissions": "read-only"}),
		i95ToolScriptCall(t, "unexplained-scope", "list_dir", map[string]any{"pattern": "*.txt", "sandbox_permissions": "workspace-write"}),
		i95ToolScriptCall(t, "model-remove-conversation", "actions_invoke", map[string]any{"name": "session.delete", "args": map[string]any{"id": owner}}),
		i95ToolScriptCall(t, "catalog-remove-conversation", coreaction.ToolName("session.delete"), map[string]any{"id": owner}),
	}
	external := t.TempDir()
	externalPath := filepath.Join(external, "unmanaged-statement.txt")
	const sensitive = "Statement from a separately managed folder"
	if err := os.WriteFile(externalPath, []byte(sensitive), 0600); err != nil {
		t.Fatal(err)
	}
	outside := []llm.ToolCall{
		i95ToolScriptCall(t, "external-read", "read_file", map[string]any{"path": externalPath}),
		i95ToolScriptCall(t, "external-list", "list_dir", map[string]any{"path": external, "pattern": "*.txt"}),
		i95ToolScriptCall(t, "external-search", "search_text", map[string]any{"path": external, "query": "Statement"}),
		i95ToolScriptCall(t, "external-write", "write_file", map[string]any{"path": externalPath, "content": "Unapproved change"}),
	}
	model := i95ToolTurnScripts(checks, outside)
	m.provider = model
	t.Cleanup(m.wg.Wait)
	result := i95ReadModelToolTurn(t, m, mux, model, owner, "Review the statement under the selected workspace permission")
	if result["read-kept"] != content {
		t.Fatal(result)
	}
	for id, code := range map[string]string{
		"powershell-read-only": "sandbox_denied", "document-read-only": "sandbox_denied", "obsolete-delete-tool": "denied_tool",
		"unknown-scope": "invalid_escalation", "same-scope": "invalid_escalation", "unexplained-scope": "justification_required",
		"model-remove-conversation": "denied_r4", "catalog-remove-conversation": "denied_r4",
	} {
		if output := result[id]; !strings.Contains(output, "code="+code) || strings.Contains(output, "PENDING_APPROVAL") {
			t.Fatalf("tool %s returned %q, expected %s", id, output, code)
		}
	}
	if body, err := os.ReadFile(path); err != nil || string(body) != content {
		t.Fatalf("read-only draft changed: %q (%v)", body, err)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 0, owner)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.sessionId')=?
		AND json_extract(payload,'$.decision')='deny' AND json_extract(payload,'$.sandbox')='read-only'`, 8, eventlog.TypeToolCall, owner)
	fiveHTTP(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": owner, "sandbox": "workspace-write"}, 200)
	blocked := i95ReadModelToolTurn(t, m, mux, model, owner, "Check an absolute path in a separately managed folder")
	for id, code := range map[string]string{"external-read": "path_denied", "external-list": "path_denied", "external-search": "path_denied", "external-write": "sandbox_denied"} {
		if output := blocked[id]; !strings.Contains(output, "code="+code) || strings.Contains(output, sensitive) || strings.Contains(output, "PENDING_APPROVAL") {
			t.Fatalf("workspace permission gave %s an invalid outcome: %q", id, output)
		}
	}
	if body, err := os.ReadFile(externalPath); err != nil || string(body) != sensitive {
		t.Fatalf("unmanaged document changed: %q (%v)", body, err)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sessions WHERE id=? AND archived=0", 1, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 0, owner)
	i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/sessions/"+owner+"/files", nil, 200)["files"], 0)
}
