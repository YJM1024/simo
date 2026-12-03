package chat

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"simo/internal/platform/llm"
)

func TestIntegrationI95ToolsWorkspaceEditUsesFreshSessionObservation(t *testing.T) {
	site := newFollowupSite(t, nil)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)

	const name = "closing.csv"
	const original = "before\nitem,item"
	const latest = "externally updated\nitem,item\nrecord kept"
	const amended = "externally updated\nchecked,checked\nrecord kept"
	path := filepath.Join(site.chat.sandbox.Workspace, name)
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	assertPath := func(want string) {
		t.Helper()
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("workspace contains %q, want %q: %v", got, want, err)
		}
	}
	getPending := func(owner string, request string) string {
		t.Helper()
		if !strings.Contains(request, "PENDING_APPROVAL") {
			t.Fatalf("editing unexpectedly bypassed approval: %q", request)
		}
		entries := fiveHTTP(t, mux, "GET", "/api/approvals?sessionId="+owner, nil, http.StatusOK)["approvals"].([]any)
		for _, item := range entries {
			row := item.(map[string]any)
			id := row["id"].(string)
			if row["status"] == "pending" && strings.Contains(request, id) {
				return id
			}
		}
		t.Fatalf("pending request missing from approval list: %s, %v", request, entries)
		return ""
	}
	edit := func(owner, oldText string, replaceAll bool) string {
		t.Helper()
		toolOut := fiveCall(t, site.chat, owner, "edit", map[string]any{
			"path": name, "old_string": oldText, "new_string": "checked", "replace_all": replaceAll,
		})
		id := getPending(owner, toolOut)
		result := fiveHTTP(t, mux, "POST", "/api/approvals/"+id+"?sessionId="+owner, map[string]string{"decision": "allow_once"}, http.StatusOK)
		return result["result"].(string)
	}

	write(original)
	if got := fiveCall(t, site.chat, site.work, "read_file", map[string]any{"path": name, "offset": 2, "limit": 1}); got != "item,item" {
		t.Fatalf("read did not honor requested line window: %q", got)
	}
	if got := edit("main", "item", true); !strings.Contains(got, "FS_NOT_OBSERVED") {
		t.Fatalf("root session reused child's read observation: %q", got)
	}
	assertPath(original)
	requested := fiveCall(t, site.chat, site.work, "edit", map[string]any{
		"path": name, "old_string": "item", "new_string": "checked", "replace_all": true,
	})
	vanished := getPending(site.work, requested)
	parked := path + ".parked"
	if err := os.Rename(path, parked); err != nil {
		t.Fatal(err)
	}
	response := fiveHTTP(t, mux, "POST", "/api/approvals/"+vanished+"?sessionId="+site.work,
		map[string]string{"decision": "allow_once"}, http.StatusOK)
	if outcome, _ := response["result"].(string); !strings.Contains(outcome, "FS_STALE_VERSION") {
		t.Fatalf("approval after removing the observed file did not report its stale version: %v", response)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("approving the stale edit recreated the original path: %v", err)
	}
	if err := os.Rename(parked, path); err != nil {
		t.Fatal(err)
	}
	assertPath(original)
	write(latest)
	if got := edit(site.work, "item", true); !strings.Contains(got, "FS_STALE_VERSION") {
		t.Fatalf("stale approval overwrote a changed file: %q", got)
	}
	assertPath(latest)
	if got := fiveCall(t, site.chat, site.work, "read_file", map[string]any{"path": name, "offset": 800, "limit": 1}); got != "" {
		t.Fatalf("out-of-range line read was not empty: %q", got)
	}
	for _, test := range []struct{ oldText, code string }{
		{"", "bad_arguments"}, {"absent text", "edit_no_match"}, {"item", "edit_ambiguous"},
	} {
		if got := edit(site.work, test.oldText, false); !strings.Contains(got, "code="+test.code) {
			t.Fatalf("edit input %q: want %q, got %q", test.oldText, test.code, got)
		}
		assertPath(latest)
	}
	if got := edit(site.work, "item", true); !strings.Contains(got, "2 处替换") {
		t.Fatalf("explicit replacement count: %q", got)
	}
	assertPath(amended)
	files := fiveHTTP(t, mux, "GET", "/api/sessions/"+site.work+"/files?kind=workspace", nil, http.StatusOK)["files"].([]any)
	if len(files) != 1 {
		t.Fatalf("failed edits leaked as deliverables or successful edit missing: %v", files)
	}
	delivery := files[0].(map[string]any)
	if delivery["name"] != name || delivery["kind"] != "workspace" || delivery["size"] != float64(len(amended)) {
		t.Fatalf("delivery projection disagrees with file: %v", delivery)
	}
	download := generationHTTP(t, mux, delivery["downloadUrl"].(string))
	if download.Body.String() != amended || !strings.HasPrefix(download.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("published file differed from approved edit: %q headers=%v", download.Body, download.Header())
	}
	foreign := fiveHTTP(t, mux, "GET", "/api/sessions/main/files?kind=workspace", nil, http.StatusOK)["files"].([]any)
	if len(foreign) != 0 {
		t.Fatalf("child deliverable visible in root list: %v", foreign)
	}
}

func TestIntegrationI95ToolsWorkspaceReadSpillsCompleteUTF8(t *testing.T) {
	m, mux := generationSite(t)
	const name = "records.txt"
	full := strings.Repeat("x", maxToolOutputBytes-1) + "票据补记。"
	path := filepath.Join(m.sandbox.Workspace, name)
	if err := os.WriteFile(path, []byte(full), 0600); err != nil {
		t.Fatal(err)
	}
	read := func() string { return fiveCall(t, m, "main", "read_file", map[string]any{"path": name}) }
	first := read()
	prefix, location, found := strings.Cut(first, "\nOmitted ")
	if !found || len(prefix) != maxToolOutputBytes-1 || !utf8.ValidString(first) {
		t.Fatalf("output truncation split UTF8 or lost receipt: length=%d", len(first))
	}
	_, artifact, found := strings.Cut(location, "full result at ")
	if !found || filepath.Dir(artifact) != filepath.Join(m.sandbox.Artifacts, "spill") {
		t.Fatalf("full result not stored in the artifact workspace: %q", location)
	}
	if persistent, err := os.ReadFile(artifact); err != nil || string(persistent) != full {
		t.Fatalf("full result was not durable: bytes=%d err=%v", len(persistent), err)
	}
	files := fiveHTTP(t, mux, "GET", "/api/sessions/main/files", nil, http.StatusOK)["files"].([]any)
	if len(files) != 0 {
		t.Fatalf("internal model spill appeared in public file list: %v", files)
	}

	if err := os.Remove(artifact); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Dir(artifact)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Dir(artifact), []byte("block spill directory"), 0600); err != nil {
		t.Fatal(err)
	}
	limited := read()
	if !utf8.ValidString(limited) || !strings.Contains(limited, "(code=output_truncated)") || strings.Contains(limited, "full result at ") {
		t.Fatalf("workspace failure advertised unavailable full result: %q", limited[max(0, len(limited)-90):])
	}
	if _, err := os.Stat(artifact); err == nil || errors.Is(err, os.ErrPermission) {
		t.Fatalf("second read wrote a hidden spill unexpectedly: %v", err)
	}
}

func TestIntegrationI95ToolsWorkspaceSearchKeepsDepthFiltersAndMatchBudget(t *testing.T) {
	m, _ := generationSite(t)
	seed := func(root, rel, content string) {
		t.Helper()
		target := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for rel, content := range map[string]string{
		"finance/monthly/march.csv":    "approved\nREVIEW: March",
		"finance/monthly/april.csv":    "REVIEW: April",
		"finance/monthly/ignore.txt":   "REVIEW: unexpected extension",
		"engineering/monthly/test.csv": "REVIEW: wrong team",
		"finance/.git/fixture.csv":     "REVIEW: repository metadata",
	} {
		seed(m.sandbox.Workspace, rel, content)
	}
	call := func(tool string, arguments map[string]any) string { return fiveCall(t, m, "main", tool, arguments) }
	seed(m.sandbox.Workspace, "finance/balance.csv", "approved opening balance")
	if flat := call("glob", map[string]any{"pattern": "finance/*.csv"}); flat != "finance/balance.csv" {
		t.Fatalf("single-level selection included another directory: %q", flat)
	}
	if nested := call("glob", map[string]any{"pattern": "finance/**/*.csv"}); nested != "finance/balance.csv\nfinance/monthly/april.csv\nfinance/monthly/march.csv" {
		t.Fatalf("recursive selection lost entries at either depth: %q", nested)
	}
	if absent := call("glob", map[string]any{"pattern": "**/*.ods", "path": "finance"}); absent != "（无匹配）" {
		t.Fatalf("wrong empty glob result: %q", absent)
	}
	seed(m.sandbox.Workspace, "finance/monthly/zz-large.csv", strings.Repeat("REVIEW: large fixture\n", int(maxGrepFileBytes/10)))
	grep := call("grep", map[string]any{"query": "^REVIEW", "path": "finance", "include": "*.csv"})
	if grep != "finance/monthly/april.csv:1: REVIEW: April\nfinance/monthly/march.csv:2: REVIEW: March\n" {
		t.Fatalf("grep did not preserve filters and source line numbers: %q", grep)
	}
	seed(m.sandbox.Artifacts, "budget/kept.csv", strings.Repeat("CLOSED ticket\n", maxGrepMatches+5))
	artifact := call("grep", map[string]any{"pattern": "CLOSED", "path": filepath.Join(m.sandbox.Artifacts, "budget"), "include": "*.csv"})
	lines := strings.Split(strings.TrimSpace(artifact), "\n")
	if len(lines) != maxGrepMatches || !strings.HasSuffix(lines[0], "budget/kept.csv:1: CLOSED ticket") {
		t.Fatalf("grep failed to read the authorized artifact root with a bounded number of lines: %d lines (%q)", len(lines), lines[0])
	}
}

func TestIntegrationI95ToolsFileDrawerKeepsAllSourcesScopedOrFailsClosed(t *testing.T) {
	site := newFollowupSite(t, nil)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	public := fiveCall(t, site.chat, site.work, "write_file", map[string]any{"path": "drawer.txt", "content": "已确认的账本"})
	pending := fiveHTTP(t, mux, "GET", "/api/approvals?sessionId="+site.work, nil, 200)["approvals"].([]any)
	if len(pending) != 1 || !strings.Contains(public, "PENDING_APPROVAL") {
		t.Fatalf("expected independent file approval: %q %v", public, pending)
	}
	id := pending[0].(map[string]any)["id"].(string)
	fiveHTTP(t, mux, "POST", "/api/approvals/"+id+"?sessionId="+site.work, map[string]string{"decision": "allow_once"}, 200)
	uploads := i95ChatUpload(t, mux, site.work, map[string]string{"provided.txt": "来自本会话的原始附件"}, 200)["attachments"].([]any)
	if len(uploads) != 1 {
		t.Fatalf("expected one uploaded input: %v", uploads)
	}

	base := "/api/sessions/" + site.work + "/files"
	read := func(suffix string) []any {
		t.Helper()
		return fiveHTTP(t, mux, "GET", base+suffix, nil, 200)["files"].([]any)
	}
	if all := read(""); len(all) != 2 {
		t.Fatalf("file drawer didn't merge both sources: %v", all)
	}
	if docs := read("?kind=workspace"); len(docs) != 1 || docs[0].(map[string]any)["name"] != "drawer.txt" {
		t.Fatalf("workspace filter lost approved file: %v", docs)
	}
	if docs := read("?kind=upload"); len(docs) != 1 || docs[0].(map[string]any)["name"] != "provided.txt" {
		t.Fatalf("attachment filter lost input: %v", docs)
	}
	fiveHTTP(t, mux, "GET", base+"?kind=unknown", nil, 400)
	fiveHTTP(t, mux, "GET", "/api/sessions/missing-drawer/files", nil, 404)

	i95ChatExec(t, site.chat, `INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope,workspace_rel_path)
		SELECT 'prior-import-copy',task_id,name,rel_path,mime,size,created_at+1,delivery_kind,storage_scope,workspace_rel_path
		FROM task_artifacts WHERE task_id=? AND name='drawer.txt'`, "session:"+site.work)
	if docs := read("?kind=workspace"); len(docs) != 1 {
		t.Fatalf("duplicate historic registration became duplicate output: %v", docs)
	}
	// A restored catalog may contain records from a removed storage provider or
	// a process file that an older version counted as a delivery.
	i95ChatExec(t, site.chat, `INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope,workspace_rel_path) VALUES
		('retired-catalogue',?,'old-backend.txt','','text/plain',1,1,'user_delivery','retired', ''),
		('unavailable-legacy-path',?,'unknown-location.txt','','text/plain',1,2,'user_delivery','legacy_artifacts',''),
		('non-delivery-work-file',?,'local-notes.txt','','text/plain',1,3,'user_delivery','workspace',?)`,
		"session:"+site.work, "session:"+site.work, "session:"+site.work, "main/conversations/"+site.work+"/code/local-notes.txt")
	if all := read(""); len(all) != 2 {
		t.Fatalf("obsolete storage records appeared in the file drawer: %v", all)
	}
	for _, fault := range []struct{ table, filter string }{
		{"task_artifacts", "?kind=artifact"}, {"uploads", ""}, {"sessions", ""},
	} {
		i95ChatExec(t, site.chat, "ALTER TABLE "+fault.table+" RENAME TO unavailable_drawer_source")
		failed := fiveHTTP(t, mux, "GET", base+fault.filter, nil, 500)
		if failed["files"] != nil || failed["total"] != nil || failed["error"] == nil {
			t.Fatalf("unavailable drawer source returned misleading partial results: %v", failed)
		}
		i95ChatExec(t, site.chat, "ALTER TABLE unavailable_drawer_source RENAME TO "+fault.table)
	}
	i95ChatExec(t, site.chat, "UPDATE task_artifacts SET size='damaged' WHERE id='prior-import-copy'")
	if failed := fiveHTTP(t, mux, "GET", base, nil, 500); failed["files"] != nil {
		t.Fatalf("malformed artifact lookup returned a partial file drawer: %v", failed)
	}
	i95ChatExec(t, site.chat, "DELETE FROM task_artifacts WHERE id='prior-import-copy'")
	// Validation errors for historical production rows are visible as read
	// failures. They should not erase a valid adjacent entry or return partial success.
	i95ChatExec(t, site.chat, "UPDATE uploads SET size='damaged' WHERE session_id=?", site.work)
	if failed := fiveHTTP(t, mux, "GET", base, nil, 500); failed["files"] != nil {
		t.Fatalf("malformed storage row returned only the first source: %v", failed)
	}
	i95ChatExec(t, site.chat, "UPDATE uploads SET size=? WHERE session_id=?", len("来自本会话的原始附件"), site.work)
	if after := read(""); len(after) != 2 {
		t.Fatalf("recovery did not restore both authorized sources: %v", after)
	}
	if root := fiveHTTP(t, mux, "GET", "/api/sessions/main/files", nil, 200)["files"].([]any); len(root) != 0 {
		t.Fatalf("root drawer exposed child record: %v", root)
	}
}

func TestIntegrationI95ToolsApprovedPublicationRecoversAfterStorageCommitFailure(t *testing.T) {
	site := newFollowupSite(t, nil)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	const filename = "monthly-reconciliation.txt"
	const original = "approved figure: 8"
	const next = "approved figure: 11"
	makeApproval := func(content string) string {
		t.Helper()
		out := fiveCall(t, site.chat, site.work, "write_file", map[string]any{"path": filename, "content": content})
		if !strings.Contains(out, "PENDING_APPROVAL") {
			t.Fatalf("write unexpectedly escaped approval: %q", out)
		}
		list := fiveHTTP(t, mux, "GET", "/api/approvals?sessionId="+site.work, nil, 200)["approvals"].([]any)
		for _, row := range list {
			item := row.(map[string]any)
			if id := item["id"].(string); item["status"] == "pending" && strings.Contains(out, id) {
				return "/api/approvals/" + id + "?sessionId=" + site.work
			}
		}
		t.Fatal("missing pending receipt")
		return ""
	}

	path := filepath.Join(site.chat.sandbox.Workspace, "main", "conversations", site.work, "output")
	base := "/api/sessions/" + site.work + "/files?kind=workspace"
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	const preserved = "existing workspace record"
	if err := os.WriteFile(path, []byte(preserved), 0600); err != nil {
		t.Fatal(err)
	}
	blocked := makeApproval(original)
	if result := fiveHTTP(t, mux, "POST", blocked, map[string]string{"decision": "allow_once"}, 200)["result"].(string); !strings.Contains(result, "artifact_failed") {
		t.Fatalf("blocked output path reported successful publication: %q", result)
	}
	if src, err := os.ReadFile(path); err != nil || string(src) != preserved {
		t.Fatalf("failed publication rewrote the pre-existing record: %q (%v)", src, err)
	}
	if entries := fiveHTTP(t, mux, "GET", base, nil, 200)["files"].([]any); len(entries) != 0 {
		t.Fatalf("failed filesystem publication became visible: %v", entries)
	}
	if err := os.Rename(path, path+".preserved"); err != nil {
		t.Fatal(err)
	}

	// A failed database commit must remove the reserved deliverable copy;
	// successful tool side effects in the editable workspace remain inspectable.
	i95ChatExec(t, site.chat, "CREATE TABLE delivery_operator(id TEXT PRIMARY KEY)")
	i95ChatExec(t, site.chat, "CREATE TABLE required_delivery_operator(id TEXT REFERENCES delivery_operator(id) DEFERRABLE INITIALLY DEFERRED)")
	i95ChatExec(t, site.chat, `CREATE TRIGGER missing_delivery_operator AFTER INSERT ON task_artifacts
		BEGIN INSERT INTO required_delivery_operator VALUES('operator temporarily missing'); END`)
	broken := makeApproval(original)
	failure := fiveHTTP(t, mux, "POST", broken, map[string]string{"decision": "allow_once"}, 200)["result"].(string)
	if !strings.Contains(failure, "artifact_failed") {
		t.Fatalf("commit refusal was reported as successful publication: %q", failure)
	}
	if content, err := os.ReadFile(filepath.Join(site.chat.sandbox.Workspace, filename)); err != nil || string(content) != original {
		t.Fatalf("logical write result lost: %q (%v)", content, err)
	}
	if entries, err := os.ReadDir(path); err != nil || len(entries) != 0 {
		t.Fatalf("failed transaction left provisional copy: %v (%v)", entries, err)
	}
	fiveHTTP(t, mux, "POST", broken, map[string]string{"decision": "allow_once"}, 409)
	if files := fiveHTTP(t, mux, "GET", base, nil, 200)["files"].([]any); len(files) != 0 {
		t.Fatalf("frontend can see an uncommitted copy: %v", files)
	}

	i95ChatExec(t, site.chat, "INSERT INTO delivery_operator VALUES('operator temporarily missing')")
	succeed := makeApproval(next)
	success := fiveHTTP(t, mux, "POST", succeed, map[string]string{"decision": "allow_once"}, 200)["result"].(string)
	if !strings.Contains(success, "OK:") {
		t.Fatalf("new user approval did not recover successful publication: %q", success)
	}
	files := fiveHTTP(t, mux, "GET", base, nil, 200)["files"].([]any)
	if len(files) != 1 || files[0].(map[string]any)["name"] != filename {
		t.Fatalf("publication did not restore original filename or invented a second copy: %v", files)
	}
	public := generationHTTP(t, mux, files[0].(map[string]any)["downloadUrl"].(string))
	if public.Body.String() != next {
		t.Fatalf("approval receipt and published content differ: %q", public.Body.String())
	}
	if content, err := os.ReadFile(filepath.Join(path, filename)); err != nil || string(content) != next {
		t.Fatalf("approved delivery was not reserved in its owning output directory: %q (%v)", content, err)
	}
	if content, err := os.ReadFile(path + ".preserved"); err != nil || string(content) != preserved {
		t.Fatalf("delivery recovery rewrote the pre-existing record: %q (%v)", content, err)
	}
	if foreign := fiveHTTP(t, mux, "GET", "/api/sessions/main/files?kind=workspace", nil, 200)["files"].([]any); len(foreign) != 0 {
		t.Fatalf("child publication leaked to the root session: %v", foreign)
	}
}

func TestIntegrationI95ToolsChatRechecksRestoredWorkspaceUnderTheSamePermissions(t *testing.T) {
	const inventory = "lot note: pending\nlot reference: ACCEPTED-43\n"
	const exportName = "batch-summary.txt"
	const exportText = "checked ACCEPTED-43"
	tools := []llm.ToolCall{
		{ID: "read-source", Type: "function", Function: llm.FunctionCall{Name: "read_file", Arguments: `{"path":"stock/ledger.txt","limit":2}`}},
		{ID: "find-source", Type: "function", Function: llm.FunctionCall{Name: "glob", Arguments: `{"path":"stock","pattern":"*.txt"}`}},
		{ID: "find-marker", Type: "function", Function: llm.FunctionCall{Name: "grep", Arguments: `{"path":"stock/ledger.txt","pattern":"ACCEPTED"}`}},
		{ID: "write-summary", Type: "function", Function: llm.FunctionCall{Name: "write_file", Arguments: `{"path":"batch-summary.txt","content":"checked ACCEPTED-43"}`}},
	}
	model := llm.NewMockWithScripts(
		llm.MockScript{ToolCalls: tools},
		llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n工作区资料暂时无法读取。"}},
		llm.MockScript{ToolCalls: tools},
		llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n找到源文件，写入仍待授权。"}},
		llm.MockScript{ToolCalls: tools[3:]},
		llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n等待确认后发布。"}},
	)
	site := newFollowupSite(t, model)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	root := site.chat.sandbox.Workspace
	if err := os.MkdirAll(filepath.Join(root, "stock"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "stock", "ledger.txt"), []byte(inventory), 0600); err != nil {
		t.Fatal(err)
	}
	settings := func(policy string) {
		t.Helper()
		out := fiveHTTP(t, mux, "POST", "/api/permissions", map[string]string{"sessionId": site.work, "mode": "workspace-write", "policy": policy}, 200)
		if out["policy"] != policy {
			t.Fatalf("tool permission did not persist in the session: %v", out)
		}
	}
	send := func(text, reply string) map[string]string {
		t.Helper()
		fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": site.work, "text": text}, 202)
		if last := loopLast(t, site, site.work); last.Status != StatusDone || last.Text != reply {
			t.Fatalf("tool result did not reach the owning conversation: %+v", last)
		}
		requests := model.Requests()
		outputs := map[string]string{}
		for _, msg := range requests[len(requests)-1].Messages {
			if msg.Role == "tool" {
				outputs[msg.ToolCallID] = msg.Content
			}
		}
		return outputs
	}
	settings("never")
	if err := os.Rename(root, root+".offline"); err != nil {
		t.Fatal(err)
	}
	failed := send("可以核对本批资料吗？", "工作区资料暂时无法读取。")
	if !strings.Contains(failed["read-source"], "code=read_failed") || !strings.Contains(failed["find-source"], "code=not_found") ||
		failed["find-marker"] != "（无匹配）" || !strings.Contains(failed["write-summary"], "code=approval_required") {
		t.Fatalf("offline workspace invented tool results: %+v", failed)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed tool queries created the offline workspace: %v", err)
	}
	if err := os.Rename(root+".offline", root); err != nil {
		t.Fatal(err)
	}
	recovered := send("现在能否核对本批资料？", "找到源文件，写入仍待授权。")
	if recovered["read-source"] != strings.TrimSuffix(inventory, "\n") || recovered["find-source"] != "stock/ledger.txt" ||
		recovered["find-marker"] != "stock/ledger.txt:2: lot reference: ACCEPTED-43\n" || !strings.Contains(recovered["write-summary"], "code=approval_required") {
		t.Fatalf("workspace recovery changed file results or permissions: %+v", recovered)
	}
	approvalList := "/api/approvals?sessionId=" + site.work
	if approvals := fiveHTTP(t, mux, "GET", approvalList, nil, 200)["approvals"].([]any); len(approvals) != 0 {
		t.Fatalf("never policy unexpectedly created approval records: %v", approvals)
	}
	if _, err := os.Stat(filepath.Join(root, exportName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tools wrote output without the user's later change of policy: %v", err)
	}
	settings("ask")
	if added := send("现在可以为本批提供摘要吗？", "等待确认后发布。"); !strings.Contains(added["write-summary"], "PENDING_APPROVAL") {
		t.Fatalf("ask policy did not request a human decision: %v", added)
	}
	approvals := fiveHTTP(t, mux, "GET", approvalList, nil, 200)["approvals"].([]any)
	if len(approvals) != 1 {
		t.Fatalf("expected one explicit request after changing policy: %v", approvals)
	}
	approved := approvals[0].(map[string]any)["id"].(string)
	fiveHTTP(t, mux, "POST", "/api/approvals/"+approved+"?sessionId="+site.work, map[string]string{"decision": "allow_once"}, 200)
	files := fiveHTTP(t, mux, "GET", "/api/sessions/"+site.work+"/files?kind=workspace", nil, 200)["files"].([]any)
	if len(files) != 1 || files[0].(map[string]any)["name"] != exportName {
		t.Fatalf("authorized operation published unexpected files: %v", files)
	}
	if body := generationHTTP(t, mux, files[0].(map[string]any)["downloadUrl"].(string)).Body.String(); body != exportText {
		t.Fatalf("approved file differs from recovered tool evidence: %q", body)
	}
}
