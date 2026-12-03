package chat

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestIntegrationI95ToolsPythonApprovalRechecksPermissionAndPreservesTimeout(t *testing.T) {
	m, mux := generationSite(t)
	if m.pythonExecutable() == "" {
		t.Skip("Python not installed")
	}
	const session = "main"
	marker := filepath.Join(m.sandbox.Workspace, "started.txt")
	script := `import pathlib, sys, time
pathlib.Path("started.txt").write_text("entered", encoding="utf-8")
print("核对 " + sys.argv[1], flush=True)
print("还在等待", file=sys.stderr, flush=True)
time.sleep(6)
pathlib.Path("finished.txt").write_text("should not complete")
`
	start := fiveCall(t, m, session, "run_python", map[string]any{
		"code": script, "args": "invoice-41 extra", "timeout_ms": 20,
	})
	if !strings.Contains(start, "PENDING_APPROVAL") {
		t.Fatalf("Python process ran before user decision: %q", start)
	}
	entries := fiveHTTP(t, mux, "GET", "/api/approvals?sessionId=main", nil, http.StatusOK)["approvals"].([]any)
	if len(entries) != 1 {
		t.Fatalf("invalid pending approvals: %v", entries)
	}
	approvalID := entries[0].(map[string]any)["id"].(string)
	route := "/api/approvals/" + approvalID
	current := func() map[string]any {
		return fiveHTTP(t, mux, "GET", route, nil, http.StatusOK)["approval"].(map[string]any)
	}
	assertMarkerAbsent := func(path string) {
		t.Helper()
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("unexpected process side effect %s: %v", path, err)
		}
	}
	assertMarkerAbsent(marker)

	fiveHTTP(t, mux, "POST", "/api/permissions", map[string]string{"sessionId": session, "mode": "read-only"}, http.StatusOK)
	fiveHTTP(t, mux, "POST", route+"?sessionId=main", map[string]string{"decision": "allow_once"}, http.StatusForbidden)
	assertMarkerAbsent(marker)
	if row := current(); row["status"] != "pending" {
		t.Fatalf("rejected policy changed approval receipt: %v", row)
	}

	fiveHTTP(t, mux, "POST", "/api/permissions", map[string]string{"sessionId": session, "mode": "workspace-write"}, http.StatusOK)
	completed := fiveHTTP(t, mux, "POST", route+"?sessionId=main", map[string]string{"decision": "allow_once"}, http.StatusOK)
	result := completed["result"].(string)
	for _, want := range []string{"核对 invoice-41", "[stderr]", "还在等待", "code=TIMEOUT", "[exit code: -1]"} {
		if !strings.Contains(result, want) {
			t.Fatalf("approved process lost %q: %q", want, result)
		}
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "entered" {
		t.Fatalf("local process did not start in actual temporary workspace: %q %v", got, err)
	}
	assertMarkerAbsent(filepath.Join(m.sandbox.Workspace, "finished.txt"))
	fiveHTTP(t, mux, "POST", route+"?sessionId=main", map[string]string{"decision": "allow_once"}, http.StatusConflict)
	if row := current(); row["status"] != "approved" || row["result"] != result {
		t.Fatalf("timed out result not persisted: %v", row)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants WHERE session_id=? AND tool='run_python'", 0, session)
}

func TestIntegrationI95ToolsNativePowerShellApprovalCreatesOnlyOwnedWorkspaceFile(t *testing.T) {
	_, runnerErr := exec.LookPath("powershell.exe")
	if runnerErr != nil && runtime.GOOS != "windows" {
		path := strings.TrimSpace(os.Getenv("SIMO_PWSH"))
		if path == "" {
			path, _ = exec.LookPath("pwsh")
		}
		if path != "" {
			path, err := filepath.Abs(path)
			if err != nil {
				t.Fatal(err)
			}
			isolated := t.TempDir()
			if err := os.Symlink(path, filepath.Join(isolated, "powershell.exe")); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", isolated+string(os.PathListSeparator)+os.Getenv("PATH"))
			_, runnerErr = exec.LookPath("powershell.exe")
		}
	}
	site := newFollowupSite(t, nil)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	const name = "powershell-approved.txt"
	const content = "approved ledger 43"
	script := `Set-Content -LiteralPath 'powershell-approved.txt' -Value 'approved ledger 43' -Encoding UTF8; [Console]::Write('native output'); [Console]::Error.Write('native diagnostic'); exit 7`
	out := fiveCall(t, site.chat, site.work, "pwsh", map[string]any{"command": script, "timeout_ms": 120001})
	if !strings.Contains(out, "PENDING_APPROVAL") {
		t.Fatalf("script was not held pending: %q", out)
	}
	localPath := filepath.Join(site.chat.sandbox.Workspace, name)
	if _, err := os.Stat(localPath); !os.IsNotExist(err) {
		t.Fatalf("artifact existed before approval: %v", err)
	}
	approvals := fiveHTTP(t, mux, "GET", "/api/approvals?sessionId="+site.work, nil, 200)["approvals"].([]any)
	if len(approvals) != 1 {
		t.Fatalf("expected one script receipt: %v", approvals)
	}
	id := approvals[0].(map[string]any)["id"].(string)
	route := "/api/approvals/" + id
	fiveHTTP(t, mux, "POST", route+"?sessionId=main", map[string]string{"decision": "allow_once"}, 404)
	if _, err := os.Stat(localPath); !os.IsNotExist(err) {
		t.Fatalf("out-of-scope approval executed a script: %v", err)
	}
	result := fiveHTTP(t, mux, "POST", route+"?sessionId="+site.work, map[string]string{"decision": "allow_once"}, 200)["result"].(string)
	saved := fiveHTTP(t, mux, "GET", route, nil, 200)["approval"].(map[string]any)
	if saved["status"] != "approved" || saved["result"] != result {
		t.Fatalf("runtime response and approval history diverged: %v", saved)
	}
	fiveHTTP(t, mux, "POST", route+"?sessionId="+site.work, map[string]string{"decision": "allow_once"}, 409)
	runApproved := func(command string, timeout int) string {
		t.Helper()
		request := fiveCall(t, site.chat, site.work, "pwsh", map[string]any{"command": command, "timeout_ms": timeout})
		if !strings.Contains(request, "PENDING_APPROVAL") {
			t.Fatalf("script bypassed approval: %q", request)
		}
		receipts := fiveHTTP(t, mux, "GET", "/api/approvals?sessionId="+site.work, nil, 200)["approvals"].([]any)
		for _, receipt := range receipts {
			item := receipt.(map[string]any)
			if key := item["id"].(string); item["status"] == "pending" && strings.Contains(request, key) {
				return fiveHTTP(t, mux, "POST", "/api/approvals/"+key+"?sessionId="+site.work, map[string]string{"decision": "allow_once"}, 200)["result"].(string)
			}
		}
		t.Fatalf("script receipt not found: %v", receipts)
		return ""
	}
	if blank := runApproved(" ", 1000); !strings.Contains(blank, "code=bad_arguments") || strings.Contains(blank, "[exit code:") {
		t.Fatalf("blank approved command launched a native process: %q", blank)
	}
	if runnerErr != nil {
		if !strings.Contains(result, "code=spawn_failed") || strings.Contains(result, "[exit code:") {
			t.Fatalf("unavailable runner advertised native execution: %q", result)
		}
		if _, err := os.Stat(localPath); !os.IsNotExist(err) {
			t.Fatalf("missing runner left a workspace output: %v", err)
		}
		return
	}
	const wantReceipt = "native output\n[stderr]\nnative diagnostic\n[exit code: 7]"
	if result != wantReceipt {
		t.Fatalf("native receipt did not delimit output, diagnostics, and exit: %q", result)
	}
	if got := fiveCall(t, site.chat, site.work, "read_file", map[string]any{"path": name}); strings.TrimSpace(strings.TrimPrefix(got, "\ufeff")) != content {
		t.Fatalf("approved process did not publish the expected workspace file: %q", got)
	}
	const delayed = "powershell-late-write.txt"
	timeout := runApproved(`Start-Sleep -Seconds 5; Set-Content -LiteralPath 'powershell-late-write.txt' -Value 'must not reach this statement'`, 20)
	if !strings.Contains(timeout, "timed out after 1s (code=TIMEOUT)") || !strings.HasSuffix(timeout, "[exit code: -1]") {
		t.Fatalf("process did not respect bounded timeout or lost native status: %q", timeout)
	}
	if _, err := os.Stat(filepath.Join(site.chat.sandbox.Workspace, delayed)); !os.IsNotExist(err) {
		t.Fatalf("timeout left a work product: %v", err)
	}
	spill := filepath.Join(site.chat.sandbox.Artifacts, "spill")
	if err := os.WriteFile(spill, []byte("operator-owned file"), 0600); err != nil {
		t.Fatal(err)
	}
	truncated := runApproved("Write-Output ('x' * "+strconv.Itoa(maxToolOutputBytes+1000)+"); exit 9", 5000)
	if !strings.Contains(truncated, "code=output_truncated") || !strings.HasSuffix(truncated, "[exit code: 9]") ||
		strings.Contains(truncated, "full result at") {
		t.Fatalf("blocked spill concealed the actual process status: %q", truncated[max(0, len(truncated)-180):])
	}
	if content, err := os.ReadFile(spill); err != nil || string(content) != "operator-owned file" {
		t.Fatalf("temporary output replaced the existing path: %q (%v)", content, err)
	}
}

func TestIntegrationI95ToolsApprovedPythonScriptCanBeRestoredAndResubmitted(t *testing.T) {
	m, mux := generationSite(t)
	if m.pythonExecutable() == "" {
		t.Skip("Python not installed")
	}
	const name = "ledger.py"
	const resultName = "ledger-confirmed.txt"
	const content = "reconciled plan 17"
	script := "from pathlib import Path\nimport sys\nPath('ledger-confirmed.txt').write_text(sys.argv[1], encoding='utf-8')\nprint(sys.argv[1])\n"
	source := filepath.Join(m.sandbox.Workspace, name)
	output := filepath.Join(m.sandbox.Workspace, resultName)
	if err := os.WriteFile(source, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	pending := func(args map[string]any) string {
		t.Helper()
		out := fiveCall(t, m, "main", "run_python", args)
		if !strings.Contains(out, "PENDING_APPROVAL") {
			t.Fatalf("runtime request did not wait for approval: %q", out)
		}
		for _, raw := range fiveHTTP(t, mux, "GET", "/api/approvals?sessionId=main", nil, 200)["approvals"].([]any) {
			row := raw.(map[string]any)
			id := row["id"].(string)
			if row["status"] == "pending" && strings.Contains(out, id) {
				return "/api/approvals/" + id + "?sessionId=main"
			}
		}
		t.Fatal("expected pending script receipt")
		return ""
	}
	decide := func(path string) string {
		t.Helper()
		return fiveHTTP(t, mux, "POST", path, map[string]string{"decision": "allow_once"}, 200)["result"].(string)
	}
	fileArgs := map[string]any{"path": name, "args": []string{content}, "timeout_ms": 3000}
	removed := pending(fileArgs)
	if err := os.Rename(source, source+".unavailable"); err != nil {
		t.Fatal(err)
	}
	if result := decide(removed); !strings.Contains(result, "code=path_not_found") {
		t.Fatalf("operator did not receive the missing-script outcome: %q", result)
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("absent approved script still produced a local result: %v", err)
	}
	if err := os.Rename(source+".unavailable", source); err != nil {
		t.Fatal(err)
	}
	fiveHTTP(t, mux, "POST", removed, map[string]string{"decision": "allow_once"}, 409)
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("replayed old authorization ran the restored script: %v", err)
	}
	next := pending(fileArgs)
	if next == removed {
		t.Fatal("resubmission reused the previous script decision")
	}
	if result := decide(next); !strings.Contains(result, content) || !strings.HasSuffix(result, "[exit code: 0]") {
		t.Fatalf("successful resubmission did not return the native result: %q", result)
	}
	if data, err := os.ReadFile(output); err != nil || string(data) != content {
		t.Fatalf("restored execution did not persist its output in the workspace: %q (%v)", data, err)
	}
	if restored, err := os.ReadFile(source); err != nil || string(restored) != script {
		t.Fatalf("executing the recovered script handed back changed source code: %q (%v)", restored, err)
	}

	const priorTemp = "user document occupying the temporary directory"
	staging := filepath.Join(m.sandbox.Home, "tmp")
	if err := os.WriteFile(staging, []byte(priorTemp), 0600); err != nil {
		t.Fatal(err)
	}
	inlineArgs := map[string]any{"code": "from pathlib import Path\nPath('inline-history.txt').write_text('approved inline', encoding='utf-8')"}
	denied := decide(pending(inlineArgs))
	if !strings.Contains(denied, "code=io_error") {
		t.Fatalf("temporary workspace error did not reach the user: %q", denied)
	}
	inline := filepath.Join(m.sandbox.Workspace, "inline-history.txt")
	if _, err := os.Stat(inline); !os.IsNotExist(err) {
		t.Fatalf("temporary script failed but still executed: %v", err)
	}
	if err := os.Rename(staging, staging+".preserved"); err != nil {
		t.Fatal(err)
	}
	if receipt := decide(pending(inlineArgs)); !strings.HasSuffix(receipt, "[exit code: 0]") {
		t.Fatalf("resubmission after staging repair did not launch the native script: %q", receipt)
	}
	if contents, err := os.ReadFile(inline); err != nil || string(contents) != "approved inline" {
		t.Fatalf("restored staging produced no workspace result: %q (%v)", contents, err)
	}
	if contents, err := os.ReadFile(staging + ".preserved"); err != nil || string(contents) != priorTemp {
		t.Fatalf("preparation erased the original staging occupant: %q (%v)", contents, err)
	}
	if entries, err := os.ReadDir(staging); err != nil || len(entries) != 0 {
		t.Fatalf("approved inline execution left a temporary script behind: %v (%v)", entries, err)
	}
}
