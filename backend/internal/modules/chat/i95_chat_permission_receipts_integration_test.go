package chat

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	coreaction "simo/internal/core/action"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

func TestIntegrationI95TaskDenialsAppearInTraceWhileAuthorizedInputCompletes(t *testing.T) {
	const privateContents = "Unrelated workspace notes"
	external := filepath.Join(t.TempDir(), "pre-admission-notes.txt")
	if err := os.WriteFile(external, []byte(privateContents), 0600); err != nil {
		t.Fatal(err)
	}
	const allowedPath, allowedText = "reviewed-inventory.txt", "Inventory reconciled: 8 cases"
	const output, summary = "new-inventory.txt", "已根据本工作区的盘点记录完成核对。"
	const workflow = "workflow.start"
	actionTool := coreaction.ToolName(workflow)
	model := llm.NewMockWithScripts(
		llm.MockScript{ToolCalls: []llm.ToolCall{
			i95ToolScriptCall(t, "outside-note", "read_file", map[string]any{"path": external}),
			i95ToolScriptCall(t, "workflow-creation", actionTool, map[string]any{"title": "Inventory follow-up"}),
			i95ToolScriptCall(t, "read-only-output", "write_file", map[string]any{"path": output, "content": "Inventory report"}),
			{ID: "broken-reader-input", Type: "function", Function: llm.FunctionCall{Name: "read_file", Arguments: `{"path":`}},
			i95ToolScriptCall(t, "inside-note", "read_file", map[string]any{"path": allowedPath}),
		}},
		llm.MockScript{Deltas: []string{summary}},
	)
	site := newFollowupSite(t, model)
	site.tasks.SetExecutor(site.chat)
	site.tasks.StartDelay = 0
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	if err := os.WriteFile(filepath.Join(site.chat.sandbox.Workspace, allowedPath), []byte(allowedText), 0600); err != nil {
		t.Fatal(err)
	}
	fiveHTTP(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": site.work, "sandbox": "read-only", "approval": "never"}, 200)
	base := "/api/sessions/" + site.work
	created := fiveHTTP(t, mux, "POST", base+"/tasks", map[string]any{"mode": "react", "title": "核对库存文件", "payload": "读取工作区的盘点文件，核对库存"}, 201)
	id := stringArg(sol30Object(t, i95ChatItems(t, created["tasks"], 1)[0]), "id")
	if id == "" {
		t.Fatal(created)
	}
	complete := waitI95ToolTask(t, site, id, func(task coretask.Task) bool {
		return task.Status == coretask.StatusDone && task.EndMessageID != ""
	})
	if complete.Summary != summary {
		t.Fatal(complete)
	}
	requests := model.Requests()
	if len(requests) != 2 {
		t.Fatalf("wanted a completed check after the denied requests, got %d model calls", len(requests))
	}
	results := map[string]string{}
	for _, message := range requests[1].Messages {
		if message.Role == "tool" {
			results[message.ToolCallID] = message.Content
		}
	}
	if len(results) != 5 || !strings.Contains(results["outside-note"], "code=path_denied") || strings.Contains(results["outside-note"], privateContents) ||
		!strings.Contains(results["workflow-creation"], "code=denied)") || !strings.Contains(results["read-only-output"], "code=sandbox_denied") ||
		!strings.Contains(results["broken-reader-input"], "code=bad_arguments") || results["inside-note"] != allowedText {
		t.Fatal(results)
	}
	detail := fiveHTTP(t, mux, "GET", base+"/tasks/"+id, nil, 200)
	traces, ok := detail["traces"].([]any)
	if !ok {
		t.Fatal(detail)
	}
	want := map[string]string{
		"read":     "403 permission_denied: 路径越出工作区 tool=read path=" + external,
		actionTool: "403 permission_denied: 未授权操作 tool=" + actionTool,
		"write":    "403 permission_denied: 沙盒拒绝访问 tool=write path=" + output,
	}
	for _, row := range traces {
		trace := sol30Object(t, row)
		message := stringArg(trace, "text")
		if !strings.HasPrefix(message, "403 permission_denied:") {
			continue
		}
		tool := stringArg(trace, "tool")
		if trace["category"] != "observe" || message != want[tool] {
			t.Fatalf("unexpected task denial: %v", trace)
		}
		delete(want, tool)
	}
	if len(want) != 0 {
		t.Fatalf("missing persisted permissions trace: %v", want)
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 0, site.work)
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, site.work)
	if _, err := os.Stat(filepath.Join(site.chat.sandbox.Workspace, output)); !os.IsNotExist(err) {
		t.Fatalf("denied output was written: %v", err)
	}
}

func TestIntegrationI95LegacyApprovalAliasRemainsReviewableButNeverRunsOnDenial(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Historic approval client")
	const name = "inventory-handoff.txt"
	const content = "Draft inventory handoff"
	calls := []llm.ToolCall{i95ToolScriptCall(t, "legacy-alias", "write_file", map[string]any{"path": name, "content": content})}
	model := i95ToolTurnScripts(calls)
	m.provider = model
	t.Cleanup(m.wg.Wait)
	result := i95ReadModelToolTurn(t, m, mux, model, owner, "请将盘点交接存为文件。这次依旧使用旧版的超时审批流程。")
	listed := fiveHTTP(t, mux, "GET", "/api/approvals?sessionId="+owner, nil, 200)
	pending := sol30Object(t, i95ChatItems(t, listed["approvals"], 1)[0])
	id := stringArg(pending, "id")
	if id == "" || pending["status"] != "pending" || pending["tool"] != "write" || !strings.Contains(result["legacy-alias"], "PENDING_APPROVAL approvalId="+id) {
		t.Fatal(pending, result)
	}
	path := "/api/approvals/" + id + "?sessionId=" + owner
	decision := fiveHTTP(t, mux, "POST", path, map[string]any{"decision": "deny"}, 200)
	if decision["status"] != "denied" || decision["result"] != "denied by user" {
		t.Fatal(decision)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE approval_id=? AND session_id=? AND category='progress' AND tool='write'", 1, id, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants WHERE session_id=?", 0, owner)
	if _, err := os.Stat(filepath.Join(m.sandbox.Workspace, name)); !os.IsNotExist(err) {
		t.Fatalf("legacy operation was executed after denial: %v", err)
	}
}

func TestIntegrationI95HistoricalViewReplaysRecordedTextWithoutRepeatingApprovedWork(t *testing.T) {
	db, _, journal := preparedPlatformMetricsDB(t, 30)
	m, mux := i95ReopenUpgradedChat(t, db, journal)
	const page, actionTitle = "view-imported-workflow-receipt", "Reconcile first-quarter dispatches"
	const legacyText = "Reconcile first-quarter dispatches was accepted by the earlier operator"
	const name = "workflow.start"
	const actionPath = "/api/actions/" + name
	block := i95ViewBlock("workflow", "action", nil)
	block["actions"] = []any{map[string]any{"id": "start", "action": name, "confirm": "risk"}}
	schema := i95ViewSchema(block)
	schema["equivalence"] = map[string]any{"chatPrompt": "Start reconciliation for the quarter"}
	i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": "main", "pageId": page, "reason": "Keep earlier settlement", "schema": schema})
	args := map[string]any{"sessionId": "main", "title": actionTitle, "idempotencyKey": "original-dispatch",
		"source": map[string]any{"kind": "view", "pageId": page, "blockId": "workflow", "actionId": "start"}}
	admitted := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", actionPath, args, 409), "APPROVAL_REQUIRED")
	id := stringArg(admitted, "approvalId")
	if id == "" {
		t.Fatal(admitted)
	}
	decision := fiveHTTP(t, mux, "POST", "/api/approvals/"+id+"?sessionId=main", map[string]any{"decision": "allow_once"}, 200)
	if decision["status"] != "approved" || !strings.Contains(stringArg(decision, "result"), actionTitle) {
		t.Fatal(decision)
	}
	var workflowID string
	if err := m.store.QueryRow(t.Context(), "SELECT id FROM workflows WHERE session_id='main' AND title=?", actionTitle).Scan(&workflowID); err != nil || workflowID == "" {
		t.Fatalf("operator approval had no original workflow: %q (%v)", workflowID, err)
	}
	// Model a completed archived receipt imported with human-readable results.
	// The settled decision, workflow ID and view action request identity remain.
	i95ChatExec(t, m, "UPDATE approvals SET result=? WHERE id=?", legacyText, id)
	if read := i95ChatAction(t, mux, name, args); read != legacyText {
		t.Fatalf("historical text result was replaced: %v", read)
	}
	if read := i95ChatAction(t, mux, name, args); read != legacyText {
		t.Fatalf("repeated submission replaced the historical text: %v", read)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_action_receipts WHERE page_id=? AND response_status=409", 1, page)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND status='approved' AND dispatch_state='done'", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id='main' AND title=?", 1, actionTitle)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE id=? AND title=?", 1, workflowID, actionTitle)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.approvalId')=?", 1, eventlog.TypeMessageCreated, id)
}

func TestIntegrationI95TaskKeepsPublicReportAccessBoundToCurrentNetworkPolicy(t *testing.T) {
	const host, publicBody = "dispatch-report.example.test", "Published inventory totals: 8 cases"
	const reportURL = "https://" + host + "/dispatch-report"
	const summary = "公开报告地址已变化，继续使用已确认的库存记录。"
	first := i95ToolScriptCall(t, "original-retrieval", "web_fetch", map[string]any{"url": reportURL})
	second := i95ToolScriptCall(t, "task-retrieval", "web_fetch", map[string]any{"url": reportURL})
	model := llm.NewMockWithScripts(
		llm.MockScript{ToolCalls: []llm.ToolCall{first}},
		llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已记录本次工具回执。"}},
		llm.MockScript{ToolCalls: []llm.ToolCall{second}},
		llm.MockScript{Deltas: []string{summary}},
	)
	site := newFollowupSite(t, model)
	site.tasks.SetExecutor(site.chat)
	site.tasks.StartDelay = 0
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	var addressChanged atomic.Bool
	var requests atomic.Int64
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/dispatch-report" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(publicBody))
	}))
	t.Cleanup(local.Close)
	site.chat.webResolver = webResolveFunc(func(_ context.Context, name string) ([]net.IPAddr, error) {
		if name != host {
			return nil, errors.New("origin outside the local report fixture")
		}
		address := "192.0.2.40"
		if addressChanged.Load() {
			address = "127.0.0.1"
		}
		return []net.IPAddr{{IP: net.ParseIP(address)}}, nil
	})
	sol30SetToolTransport(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() != host {
			return nil, errors.New("unmapped fixture origin")
		}
		mapped := r.Clone(r.Context())
		mapped.URL.Scheme, mapped.URL.Host = "http", local.Listener.Addr().String()
		return local.Client().Transport.RoundTrip(mapped)
	})
	requested := i95ReadModelToolTurn(t, site.chat, mux, model, site.work, "请读取公开的盘点记录。")
	approvals := fiveHTTP(t, mux, "GET", "/api/approvals?sessionId="+site.work, nil, 200)
	pending := sol30Object(t, i95ChatItems(t, approvals["approvals"], 1)[0])
	approval := stringArg(pending, "id")
	if approval == "" || pending["tool"] != "web_fetch" || !strings.Contains(requested[first.ID], "PENDING_APPROVAL approvalId="+approval) || requests.Load() != 0 {
		t.Fatal(pending, requested, requests.Load())
	}
	address := "/api/approvals/" + approval + "?sessionId=" + site.work
	decision := fiveHTTP(t, mux, "POST", address, map[string]any{"decision": "allow_session"}, 200)
	if captured := sol30ToolResult(t, stringArg(decision, "result")); decision["status"] != "approved" || captured["text"] != publicBody || requests.Load() != 1 {
		t.Fatal(decision, captured, requests.Load())
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM approval_grants WHERE session_id=? AND tool='web_fetch' AND grant_key=?", 1, site.work, "host:"+host)
	addressChanged.Store(true)
	base := "/api/sessions/" + site.work
	created := fiveHTTP(t, mux, "POST", base+"/tasks", map[string]any{"mode": "react", "title": "复核公开库存报告", "payload": "读取公开网页并核对库存摘要"}, 201)
	id := stringArg(sol30Object(t, i95ChatItems(t, created["tasks"], 1)[0]), "id")
	if id == "" {
		t.Fatal(created)
	}
	done := waitI95ToolTask(t, site, id, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
	if done.Summary != summary || requests.Load() != 1 {
		t.Fatal(done, requests.Load())
	}
	all := model.Requests()
	if len(all) != 4 {
		t.Fatalf("task did not receive the current network-policy result: %d model calls", len(all))
	}
	var denial string
	for _, message := range all[3].Messages {
		if message.Role == "tool" && message.ToolCallID == second.ID {
			denial = message.Content
		}
	}
	if !strings.Contains(denial, "code=ssrf_denied") || strings.Contains(denial, publicBody) {
		t.Fatal(denial)
	}
	detail := fiveHTTP(t, mux, "GET", base+"/tasks/"+id, nil, 200)
	traces, ok := detail["traces"].([]any)
	if !ok {
		t.Fatal(detail)
	}
	var networkRefusals int
	for _, row := range traces {
		trace := sol30Object(t, row)
		if trace["category"] == "observe" && trace["tool"] == "web_fetch" && trace["text"] == "403 permission_denied: 网络访问未授权 tool=web_fetch" {
			networkRefusals++
		}
	}
	if networkRefusals != 1 {
		t.Fatalf("network policy should produce one visible observe trace: %v", traces)
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 1, site.work)
}

func TestIntegrationI95FileActionRejectsPartialMetadataAndReadsTheSameFilesAfterRepair(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Review imported inventory attachments")
	const firstName, secondName = "current-inventory.txt", "earlier-inventory.txt"
	const firstText, secondText = "Current inventory: 8 cases", "Earlier inventory: 7 cases"
	first := sol30Object(t, i95ChatItems(t, i95ChatUpload(t, mux, owner, map[string]string{firstName: firstText}, 200)["attachments"], 1)[0])
	second := sol30Object(t, i95ChatItems(t, i95ChatUpload(t, mux, owner, map[string]string{secondName: secondText}, 200)["attachments"], 1)[0])
	firstID, secondID := stringArg(first, "id"), stringArg(second, "id")
	if firstID == "" || secondID == "" || firstID == secondID {
		t.Fatal(first, second)
	}
	i95ChatExec(t, m, "UPDATE uploads SET created_at=CASE id WHEN ? THEN 100 ELSE 200 END WHERE session_id=?", firstID, owner)
	i95ChatExec(t, m, "CREATE INDEX fixture_imported_upload_order ON uploads(session_id,created_at,id)")
	address := "/api/sessions/" + owner + "/files?kind=upload"
	args := map[string]any{"sessionId": owner, "id": firstID}
	if before := i95ChatObjectAction(t, mux, "file.get", args); before["id"] != "file-upload-"+firstID || before["name"] != firstName {
		t.Fatal(before)
	}
	i95ChatExec(t, m, "ALTER TABLE uploads RENAME TO stored_inventory_uploads")
	// In the imported catalog the first row is valid, while the later record
	// uses a nullable MIME column. An action resolving the first file must still
	// report an invalid catalog instead of returning a misleading partial result.
	i95ChatExec(t, m, `CREATE VIEW uploads AS SELECT id, session_id, name, rel_path,
		CASE WHEN name='earlier-inventory.txt' THEN NULL ELSE mime END AS mime, size, created_at FROM stored_inventory_uploads`)
	if failed := fiveHTTP(t, mux, "POST", "/api/actions/file.get", args, 500); failed["data"] != nil || failed["ok"] != false {
		t.Fatal(failed)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM stored_inventory_uploads WHERE session_id=?", 2, owner)
	i95ChatExec(t, m, "DROP VIEW uploads")
	i95ChatExec(t, m, "ALTER TABLE stored_inventory_uploads RENAME TO uploads")
	visible := i95ChatItems(t, fiveHTTP(t, mux, "GET", address, nil, 200)["files"], 2)
	for position, file := range []struct{ id, name, body string }{{firstID, firstName, firstText}, {secondID, secondName, secondText}} {
		listed := sol30Object(t, visible[position])
		if listed["id"] != "file-upload-"+file.id || listed["name"] != file.name || listed["mime"] != "text/plain" || listed["size"] != float64(len(file.body)) {
			t.Fatal(visible)
		}
		download := i95ChatObjectAction(t, mux, "file.download", map[string]any{"sessionId": owner, "id": file.id})
		url := stringArg(download, "url")
		if url == "" || url != listed["downloadUrl"] {
			t.Fatal(download)
		}
		if got := generationHTTP(t, mux, url); got.Code != 200 || got.Body.String() != file.body {
			t.Fatalf("recovered attachment body changed: %d %q", got.Code, got.Body.String())
		}
	}
}
