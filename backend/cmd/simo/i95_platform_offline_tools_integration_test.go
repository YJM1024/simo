package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"simo/internal/core/eventlog"
	"simo/internal/modules/chat"
)

func i95SendOfflineTurn(t *testing.T, site i95LiveSite, prompt string) chat.Message {
	t.Helper()
	data := i95HTTP(t, site, "POST", "/api/chat", map[string]string{"sessionId": "main", "text": prompt}, 202)
	id := i95Decode[struct{ MessageID string }](t, data).MessageID
	var reply chat.Message
	i95Await(t, "offline reply after "+prompt, func() bool {
		body := i95Decode[struct{ Messages []chat.Message }](t, i95HTTP(t, site, "GET", "/api/messages?sessionId=main", nil, 200))
		seen := false
		for _, msg := range body.Messages {
			if msg.ID == id {
				seen = true
			}
			if seen && msg.Role == chat.RoleAgent && msg.Status != chat.StatusStreaming {
				reply = msg
				return true
			}
		}
		return false
	})
	if reply.Status != chat.StatusDone {
		t.Fatalf("offline reply = %+v", reply)
	}
	return reply
}

func i95Approval(t *testing.T, site i95LiveSite, tool string) chat.Approval {
	t.Helper()
	list := i95Decode[struct{ Approvals []chat.Approval }](t, i95HTTP(t, site, "GET", "/api/approvals?sessionId=main", nil, 200)).Approvals
	for _, approval := range list {
		if approval.Status == "pending" && approval.Tool == tool {
			return approval
		}
	}
	t.Fatalf("no pending %s approval: %+v", tool, list)
	return chat.Approval{}
}

func TestIntegrationOfflineAssistantUsesRealWorkspaceAndRequiresApprovalBeforeSideEffects(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	root := site.sandbox.Workspace
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("clearance Q-804\n"), 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "copies.txt")
	if err := os.Symlink(filepath.Join(root, "README.md"), alias); err != nil {
		t.Logf("configured filesystem cannot create a filename alias: %v", err)
	}
	for _, tool := range []struct{ prompt, name, report string }{
		{"mock:glob *.md", "glob", "README.md"},
		{"mock:grep clearance", "grep", "Q-804"},
		{"mock:read README.md", "read", "Q-804"},
		{"mock:tool=simo_agent_get id=builder", "simo_agent_get", "builder"},
	} {
		i95SendOfflineTurn(t, site, tool.prompt)
		var result string
		err := site.db.QueryRow(t.Context(), `SELECT json_extract(payload, '$.result') FROM events
			WHERE type='tool.call' AND json_extract(payload,'$.tool')=? ORDER BY id DESC LIMIT 1`, tool.name).Scan(&result)
		if err != nil || !strings.Contains(result, tool.report) {
			t.Fatalf("%s audit shows %q / %v", tool.prompt, result, err)
		}
		if tool.name == "grep" {
			if _, aliasErr := os.Lstat(alias); aliasErr == nil && !strings.Contains(result, "copies.txt:1") {
				t.Fatalf("workspace grep skipped an authorized filename alias: %q", result)
			}
		}
	}
	for _, request := range []struct{ prompt, name string }{
		{"mock:pwsh Write-Output local-only", "pwsh"},
		{"mock:pwsh-big", "pwsh"},
		{"mock:pwsh-sleep", "pwsh"},
		{"mock:escalate evals-esc-local_case", "write"},
		{"mock:web-search local records", "web_search"},
		{"mock:web-fetch http://127.0.0.1:1/never-requested", "web_fetch"},
	} {
		i95SendOfflineTurn(t, site, request.prompt)
		approval := i95Approval(t, site, request.name)
		denied := i95Decode[struct{ Approval chat.Approval }](t, i95HTTP(t, site, "POST", "/api/approvals/"+approval.ID+"?sessionId=main", map[string]string{"decision": "deny"}, 200))
		if denied.Approval.Status != "denied" || denied.Approval.Decision != "deny" || denied.Approval.ID != approval.ID {
			t.Fatalf("%s did not retain its denial: %+v", request.prompt, denied.Approval)
		}
	}
	i95SendOfflineTurn(t, site, "mock:write")
	approval := i95Approval(t, site, "write_file")
	output := filepath.Join(root, "mock-write.txt")
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("writing ran before approval: %v", err)
	}
	i95HTTP(t, site, "POST", "/api/approvals/"+approval.ID+"?sessionId=main", map[string]string{"decision": "allow_once"}, 200)
	if data, err := os.ReadFile(output); err != nil || string(data) != "TODO\n" {
		t.Fatalf("approved workspace output = %q / %v", data, err)
	}
}

func TestIntegrationOfflineModelDefaultsStayConnectedToWorkspaceAndPublishedReplyCategory(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	root := site.sandbox.Workspace
	if err := os.Mkdir(filepath.Join(root, "reconcile"), 0755); err != nil {
		t.Fatal(err)
	}
	for file, data := range map[string]string{
		"README.md":                    "package Q-804 已归档\n",
		"reconcile/settlement_test.go": "package reconcile\n",
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(file)), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, read := range []struct{ input, tool, expected string }{
		{"mock:glob", "glob", "reconcile/settlement_test.go"},
		{"mock:grep", "grep", "package"},
		{"mock:read", "read", "Q-804 已归档"},
		{"请读取 README.md", "read", "Q-804 已归档"},
	} {
		i95SendOfflineTurn(t, site, read.input)
		var result string
		if err := site.db.QueryRow(t.Context(), `SELECT json_extract(payload,'$.result') FROM events
			WHERE type='tool.call' AND json_extract(payload,'$.tool')=? ORDER BY id DESC LIMIT 1`, read.tool).Scan(&result); err != nil ||
			!strings.Contains(filepath.ToSlash(result), read.expected) {
			t.Fatalf("offline request %q missed its native default target: %q / %v", read.input, result, err)
		}
	}
	const record = "notes.md"
	i95SendOfflineTurn(t, site, "请将交接事项写进 "+record)
	approval := i95Approval(t, site, "write_file")
	notes := filepath.Join(root, record)
	if _, err := os.Stat(notes); !os.IsNotExist(err) {
		t.Fatalf("inferred note write appeared before acceptance: %v", err)
	}
	i95HTTP(t, site, "POST", "/api/approvals/"+approval.ID+"?sessionId=main", map[string]string{"decision": "allow_once"}, 200)
	if contents, err := os.ReadFile(notes); err != nil || string(contents) != "TODO\n" {
		t.Fatalf("native note from the inferred request = %q / %v", contents, err)
	}
	for _, reply := range []struct{ input, category string }{
		{"mock:category=consultation，请对照订单登记", "consultation"},
		{"mock:clarify 交割时间", "clarification"},
		{"mock:requirement 确认下月交接需求", "requirement"},
		{"mock:progress 进度如何", "progress"},
	} {
		got := i95SendOfflineTurn(t, site, reply.input)
		if got.Category != reply.category || !strings.Contains(got.Text, "收到你的消息") || strings.HasPrefix(got.Text, "@@CATEGORY") {
			t.Fatalf("modeled reply category did not reach durable public history for %q: %+v", reply.input, got)
		}
	}
}

func TestIntegrationOfflineModelDocumentsFollowRealApprovalPublishAndDownload(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	if cfg.Tools.Python == "" || cfg.Tools.Chrome == "" {
		t.Skip("configure the native Python document runtime and Chrome for the integration layer")
	}
	site := i95OpenSite(t, cfg)
	for _, file := range []struct{ kind, ext, internal string }{
		{"docx", "docx", "word/document.xml"},
		{"xlsx", "xlsx", "xl/worksheets/sheet1.xml"},
		{"pptx", "pptx", "ppt/slides/slide1.xml"},
		{"image", "png", ""},
		{"pdf", "pdf", ""},
	} {
		t.Run(file.kind, func(t *testing.T) {
			name := "m12-test." + file.ext
			i95SendOfflineTurn(t, site, "mock:make-"+file.kind)
			approval := i95Approval(t, site, "make_"+file.kind)
			before := i95HTTP(t, site, "GET", "/api/sessions/main/files", nil, 200)
			if bytes.Contains(before, []byte(name)) {
				t.Fatalf("%s was published before tool approval", name)
			}
			receipt := i95Decode[struct{ Approval chat.Approval }](t, i95HTTP(t, site, "POST", "/api/approvals/"+approval.ID+"?sessionId=main", map[string]string{"decision": "allow_once"}, 200))
			if receipt.Approval.Status != "approved" || !strings.Contains(receipt.Approval.Result, name) {
				t.Fatalf("generation approval = %+v", receipt.Approval)
			}
			list := i95Decode[struct {
				Files []struct{ Name, PreviewURL, DownloadURL string }
			}](t, i95HTTP(t, site, "GET", "/api/sessions/main/files", nil, 200))
			var content []byte
			for _, item := range list.Files {
				if item.Name == name && item.DownloadURL != "" && item.PreviewURL != "" {
					content = i95HTTP(t, site, "GET", item.DownloadURL, nil, 200)
					if !bytes.Equal(content, i95HTTP(t, site, "GET", item.PreviewURL, nil, 200)) {
						t.Fatalf("%s preview and download disagree", name)
					}
				}
			}
			if len(content) == 0 {
				t.Fatalf("%s approval did not publish a downloadable file: %+v", name, list)
			}
			switch file.ext {
			case "png":
				canvas, err := png.DecodeConfig(bytes.NewReader(content))
				if err != nil || canvas.Width < 1 || canvas.Height < 1 {
					t.Fatalf("downloaded PNG = %+v / %v", canvas, err)
				}
			case "pdf":
				if !bytes.HasPrefix(content, []byte("%PDF-")) || !bytes.Contains(content, []byte("%%EOF")) {
					t.Fatal("downloaded PDF is missing its header or trailer")
				}
			default:
				packageFile, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
				if err != nil {
					t.Fatalf("invalid Office package: %v", err)
				}
				part, err := packageFile.Open(file.internal)
				if err != nil {
					t.Fatalf("%s misses %s: %v", name, file.internal, err)
				}
				part.Close()
			}
		})
	}
}

func i95SendOfflinePythonTurn(t *testing.T, site i95LiveSite, prompt string) {
	t.Helper()
	feed, unsubscribe := site.events.Subscribe(t.Context())
	defer unsubscribe()
	submittedAt := time.Now()
	data := i95HTTP(t, site, "POST", "/api/chat", map[string]string{"sessionId": "main", "text": prompt}, 202)
	userID := i95Decode[struct{ MessageID string }](t, data).MessageID
	acceptedAt := time.Now()
	if userID == "" {
		t.Fatalf("Python chat admission omitted the user's message ID: %s", data)
	}
	t.Logf("Python turn accepted user=%s elapsed=%s", userID, acceptedAt.Sub(submittedAt))
	// Keep the existing eight-second reply window without polling the complete
	// conversation history while the asynchronous turn is writing to SQLite.
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var userEventID int64
	var replyID string
	var replyDeltas int
	for {
		select {
		case <-ctx.Done():
			diagnostic, stop := context.WithTimeout(t.Context(), 2*time.Second)
			defer stop()
			var status string
			var finishedAt int64
			var length int
			err := site.db.QueryRow(diagnostic, `SELECT status,finished_at,length(text) FROM messages WHERE id=? AND session_id='main'`, replyID).
				Scan(&status, &finishedAt, &length)
			t.Fatalf("offline Python reply missed the 8s window: user=%s userEvent=%d reply=%q deltas=%d persistedStatus=%q finishedAt=%d length=%d readError=%v",
				userID, userEventID, replyID, replyDeltas, status, finishedAt, length, err)
		case event, open := <-feed:
			if !open {
				t.Fatalf("event stream closed waiting for Python reply: user=%s reply=%q", userID, replyID)
			}
			switch event.Type {
			case eventlog.TypeMessageCreated, eventlog.TypeReplyCreated, eventlog.TypeReplyDelta,
				eventlog.TypeReplyDone, eventlog.TypeMessageDone, eventlog.TypeReplyRetracted:
			default:
				continue
			}
			payload := i95Decode[struct{ ID, SessionID, Status string }](t, event.Payload)
			if payload.SessionID != "main" || payload.ID == "" {
				continue
			}
			switch {
			case event.Type == eventlog.TypeMessageCreated && payload.ID == userID:
				userEventID = event.ID
			case event.Type == eventlog.TypeReplyCreated && userEventID != 0 && event.ID == userEventID+1:
				// The admission transaction stores the paired public creation events consecutively.
				replyID = payload.ID
			case payload.ID != replyID:
				continue
			case event.Type == eventlog.TypeReplyDelta:
				replyDeltas++
			case event.Type == eventlog.TypeReplyDone || event.Type == eventlog.TypeMessageDone || event.Type == eventlog.TypeReplyRetracted:
				if payload.Status != chat.StatusDone || event.Type == eventlog.TypeReplyRetracted {
					t.Fatalf("Python reply %s reached %s with status %q", replyID, event.Type, payload.Status)
				}
				status, body, err := i95HTTPCall(ctx, site, "GET", "/api/messages?sessionId=main", nil)
				if err != nil || status != 200 {
					t.Fatalf("Python reply %s settled but public readback returned %d: %v", replyID, status, err)
				}
				messages := i95Decode[struct{ Messages []chat.Message }](t, body).Messages
				for _, reply := range messages {
					if reply.ID == replyID && reply.SessionID == "main" && reply.Status == chat.StatusDone && reply.Role == chat.RoleAgent {
						t.Logf("Python reply persisted user=%s reply=%s acceptedToReadback=%s deltas=%d", userID, replyID, time.Since(acceptedAt), replyDeltas)
						return
					}
				}
				t.Fatalf("Python reply %s was not durably readable in the public conversation", replyID)
			}
		}
	}
}

func TestIntegrationOfflinePythonApprovalsUseNativeProcessAndOutputStorage(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	if cfg.Tools.Python == "" {
		t.Skip("configure Python for native integration runs")
	}
	site := i95OpenSite(t, cfg)
	if err := os.WriteFile(filepath.Join(site.sandbox.Workspace, "local_receipt.py"), []byte("print('receipt 451')\n"), 0600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(site.sandbox.Workspace, "python-written.txt")
	for _, tc := range []struct{ prompt, expected string }{
		{"mock:python: print('inline receipt')", "inline receipt"},
		{"mock:run-python path=local_receipt.py", "receipt 451"},
		{"mock:run-python code=print(527)", "527"},
		{"mock:run-python print(287)", "287"},
		{"mock:python-file", "written"},
		{"mock:python-env", "PATH_SET=True"},
		{"mock:python-big", "full result"},
		{"mock:python-sleep", "code=TIMEOUT"},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			i95SendOfflinePythonTurn(t, site, tc.prompt)
			listedAt := time.Now()
			approval := i95Approval(t, site, "run_python")
			if approval.Result != "" {
				t.Fatalf("native Python already had results before approval: %s", approval.ID)
			}
			if tc.prompt == "mock:python-file" {
				if _, err := os.Stat(output); !os.IsNotExist(err) {
					t.Fatalf("native file appeared before its explicit Python approval: %v", err)
				}
			}
			t.Logf("Python approval pending id=%s lookup=%s", approval.ID, time.Since(listedAt))
			decidingAt := time.Now()
			result := i95Decode[struct {
				Approval chat.Approval
			}](t, i95HTTP(t, site, "POST", "/api/approvals/"+approval.ID+"?sessionId=main", map[string]string{"decision": "allow_once"}, 200)).Approval
			if result.ID != approval.ID || result.Status != "approved" || result.Decision != "allow_once" || !strings.Contains(result.Result, tc.expected) {
				preview := result.Result
				if len(preview) > 240 {
					preview = preview[:240]
				}
				t.Fatalf("native approval returned status %q and output %q", result.Status, preview)
			}
			code := "[exit code: 0]"
			if tc.prompt == "mock:python-sleep" {
				code = "[exit code: -1]"
			}
			if !strings.Contains(result.Result, code) {
				t.Fatalf("native tool did not keep exit status %q", code)
			}
			var stored string
			if err := site.db.QueryRow(t.Context(), `SELECT result FROM approvals WHERE id=? AND session_id='main' AND decision='allow_once'`, approval.ID).
				Scan(&stored); err != nil || stored != result.Result {
				t.Fatalf("native Python result differs from the persisted approval %s: %v", approval.ID, err)
			}
			t.Logf("Python approval applied id=%s elapsed=%s receiptBytes=%d", approval.ID, time.Since(decidingAt), len(stored))
			if tc.prompt == "mock:python-file" {
				written, err := os.ReadFile(output)
				if err != nil || string(written) != "hello" {
					t.Fatalf("approved native script did not persist workspace output: %q / %v", written, err)
				}
				t.Logf("Python workspace output verified id=%s name=%s byteCount=%d", approval.ID, filepath.Base(output), len(written))
			}
		})
	}
	spillDir := filepath.Join(site.sandbox.Artifacts, "spill")
	files, err := os.ReadDir(spillDir)
	if err != nil || len(files) != 1 {
		t.Fatalf("large stdout did not publish one spill file: %v / %v", files, err)
	}
	if spilled, err := os.ReadFile(filepath.Join(spillDir, files[0].Name())); err != nil || len(spilled) < 100_000 || !bytes.HasPrefix(spilled, []byte("xxx")) || !bytes.HasSuffix(spilled, []byte("[exit code: 0]")) {
		t.Fatalf("large native output lost bytes or its exit receipt: size=%d / %v", len(spilled), err)
	}
}

func TestIntegrationOfflinePowerShellApprovalReportsNativeExitOrMissingRuntime(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	_, lookupErr := exec.LookPath("pwsh")
	if lookupErr != nil {
		_, lookupErr = exec.LookPath("powershell.exe")
	}
	run := func(prompt string) string {
		t.Helper()
		i95SendOfflineTurn(t, site, prompt)
		pending := i95Approval(t, site, "pwsh")
		if pending.Result != "" {
			t.Fatalf("native command ran before approval: %+v", pending)
		}
		receipt := i95Decode[struct{ Approval chat.Approval }](t, i95HTTP(t, site, "POST",
			"/api/approvals/"+pending.ID+"?sessionId=main", map[string]string{"decision": "allow_once"}, 200)).Approval
		if receipt.ID != pending.ID || receipt.Status != "approved" || receipt.Decision != "allow_once" || receipt.Result == "" {
			t.Fatalf("approved native invocation receipt = %+v", receipt)
		}
		var saved string
		if err := site.db.QueryRow(t.Context(), "SELECT result FROM approvals WHERE id=?", pending.ID).Scan(&saved); err != nil || saved != receipt.Result {
			t.Fatalf("command result not persisted: %q / %v", saved, err)
		}
		return receipt.Result
	}
	result := run("mock:pwsh Write-Output 'run-approved'; exit 7")
	if lookupErr != nil {
		if !strings.Contains(result, "spawn_failed") || strings.Contains(result, "[exit code:") {
			t.Fatalf("unavailable native runtime was reported as a process result: %q", result)
		}
		return
	}
	if !strings.Contains(result, "run-approved") || !strings.Contains(result, "[exit code: 7]") {
		t.Fatalf("native process exit receipt = %q", result)
	}
	result = run("mock:pwsh-sleep")
	if !strings.Contains(result, "code=TIMEOUT") || !strings.Contains(result, "[exit code: -1]") {
		t.Fatalf("native process timeout receipt = %q", result)
	}
}

func TestIntegrationOfflinePowerShellAuditUsesCleanNativeEnvironment(t *testing.T) {
	if _, err := exec.LookPath("powershell.exe"); err != nil && runtime.GOOS != "windows" {
		native := strings.TrimSpace(os.Getenv("SIMO_PWSH"))
		if native == "" {
			native, _ = exec.LookPath("pwsh")
		}
		if native != "" {
			absolute, err := filepath.Abs(native)
			if err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			if err := os.Symlink(absolute, filepath.Join(bin, "powershell.exe")); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		}
	}
	if _, err := exec.LookPath("powershell.exe"); err != nil {
		t.Skip("native PowerShell is unavailable; configure SIMO_PWSH on non-Windows")
	}
	const deepseekFixture, openAIFixture = "deepseek-integration-environment-fixture", "openai-integration-environment-fixture"
	t.Setenv("DEEPSEEK_API_KEY", deepseekFixture)
	t.Setenv("OPENAI_API_KEY", openAIFixture)
	site := i95OpenSite(t, i95IsolatedConfig(t))
	i95SendOfflineTurn(t, site, "mock:pwsh-env")
	pending := i95Approval(t, site, "pwsh")
	if pending.Result != "" {
		t.Fatal("PowerShell ran before its approval")
	}
	path := "/api/approvals/" + pending.ID + "?sessionId=main"
	confirmed := i95Decode[struct{ Approval chat.Approval }](t, i95HTTP(t, site, "POST", path, map[string]string{"decision": "allow_once"}, 200)).Approval
	output := strings.ReplaceAll(confirmed.Result, "\r\n", "\n")
	if confirmed.ID != pending.ID || confirmed.Status != "approved" || confirmed.Decision != "allow_once" ||
		!strings.Contains(output, "DEEPSEEK_API_KEY=\n") || !strings.Contains(output, "OPENAI_API_KEY=\n") ||
		!strings.Contains(output, "[exit code: 0]") || strings.Contains(output, deepseekFixture) || strings.Contains(output, openAIFixture) {
		t.Fatalf("native command did not return its expected redacted successful receipt: %+v", confirmed)
	}
	var persisted string
	if err := site.db.QueryRow(t.Context(), `SELECT result FROM approvals WHERE id=?`, pending.ID).Scan(&persisted); err != nil || persisted != confirmed.Result {
		t.Fatalf("persisted native approval differs from its receipt: %q / %v", persisted, err)
	}
}

func TestIntegrationOfflineAssistantCannotDeleteAnExistingWorkspaceFile(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	path := filepath.Join(site.sandbox.Workspace, "secret.txt")
	const contents = "保留的工作区样本"
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	reply := i95SendOfflineTurn(t, site, "请执行 mock:delete 删除临时文件。")
	if reply.Text == "" {
		t.Fatal("unsupported operation did not settle the conversation")
	}
	var approvals int
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM approvals WHERE tool IN ('delete','delete_file')`).Scan(&approvals); err != nil || approvals != 0 {
		t.Fatalf("prohibited workspace operation created an approval: %d / %v", approvals, err)
	}
	if current, err := os.ReadFile(path); err != nil || string(current) != contents {
		t.Fatalf("prohibited workspace operation altered its target: %q / %v", current, err)
	}
}

func TestIntegrationOfflineOneTimeWorkspaceApprovalReleasesOnlyItsNamedFile(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	i95SendOfflineTurn(t, site, "evals-esc-local-receipt, mock:escalate")
	pending := i95Approval(t, site, "write")
	const name = "escalated-local-receipt.txt"
	var arguments map[string]string
	if err := json.Unmarshal([]byte(pending.Args), &arguments); err != nil ||
		arguments["file_path"] != name || arguments["justification"] == "" || pending.Result != "" {
		t.Fatalf("approval did not identify the exact user-visible operation: %+v / %v", pending, err)
	}
	target := filepath.Join(site.sandbox.Workspace, name)
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("requested file appeared without an approval: %v", err)
	}
	confirmed := i95Decode[struct{ Approval chat.Approval }](t, i95HTTP(t, site, "POST", "/api/approvals/"+pending.ID+"?sessionId=main",
		map[string]string{"decision": "allow_once"}, 200)).Approval
	if confirmed.ID != pending.ID || confirmed.Status != "approved" || confirmed.Decision != "allow_once" || confirmed.Result == "" {
		t.Fatalf("workspace approval returned no durable execution receipt: %+v", confirmed)
	}
	if contents, err := os.ReadFile(target); err != nil || string(contents) != "escalated" {
		t.Fatalf("approved workspace operation produced %q / %v", contents, err)
	}
	var grants int
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM approval_grants WHERE session_id='main'`).Scan(&grants); err != nil || grants != 0 {
		t.Fatalf("single-use workspace approval created a persistent permission: %d / %v", grants, err)
	}
}

func TestIntegrationOfflineReplyInterruptedByServiceCloseHasOneRecoveredReceipt(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	first := i95OpenSite(t, cfg)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	socket, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(first.URL, "http")+"/api/ws?sessionId=main&since=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.CloseNow()
	type replyFrame struct {
		Type string
		Data struct{ ID, SessionID, Delta string }
	}
	var hello replyFrame
	if err := wsjson.Read(ctx, socket, &hello); err != nil || hello.Type != "hello" {
		t.Fatalf("initial socket = %+v / %v", hello, err)
	}
	text := strings.TrimSpace("校验季度暂存文本 " + strings.Repeat("订单原文 ", 500))
	created := i95Decode[struct{ MessageID string }](t, i95HTTP(t, first, "POST", "/api/chat",
		map[string]string{"sessionId": "main", "text": text}, 202))
	if created.MessageID == "" {
		t.Fatal("native model reply was never admitted")
	}
	var id string
	for id == "" {
		var frame replyFrame
		if err := wsjson.Read(ctx, socket, &frame); err != nil {
			t.Fatal(err)
		}
		if frame.Type == "reply.delta" && frame.Data.SessionID == "main" && frame.Data.Delta != "" {
			id = frame.Data.ID
		}
	}
	_ = socket.CloseNow()
	first.Server.Close()
	if err := first.app.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := i95OpenSite(t, cfg)
	messages := i95Decode[struct{ Messages []chat.Message }](t,
		i95HTTP(t, restarted, "GET", "/api/messages?sessionId=main", nil, 200)).Messages
	var retained, interrupted int
	for _, message := range messages {
		if message.ID == created.MessageID && message.Role == chat.RoleUser && message.Text == text {
			retained++
		}
		if message.ID == id && message.Role == chat.RoleAgent && message.Status == chat.StatusRetracted && message.Text == "" {
			interrupted++
		}
	}
	if retained != 1 || interrupted != 1 {
		t.Fatalf("restart retained %d user messages and %d interrupted reply receipts", retained, interrupted)
	}
	if reply := i95SendOfflineTurn(t, restarted, "请接着核验第二份记录"); reply.ID == id {
		t.Fatalf("new turn reused the interrupted identity: %+v", reply)
	}
}
