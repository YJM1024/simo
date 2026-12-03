package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	coreaction "simo/internal/core/action"
	"simo/internal/platform/llm"
)

func TestIntegrationP9ModelCannotBypassCurrentCapabilityAndHumanApprovalRules(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "0")
	makeCall := func(id, name, arguments string) llm.ToolCall {
		return llm.ToolCall{ID: id, Type: "function", Function: llm.FunctionCall{Name: name, Arguments: arguments}}
	}
	model := llm.NewMockWithScripts(
		llm.MockScript{ToolCalls: []llm.ToolCall{
			makeCall("disabled-catalogued", "actions_invoke", `{"name":"system.stats"}`),
			makeCall("disabled-direct", coreaction.ToolName("system.stats"), `{}`),
			makeCall("permission-catalogued", "actions_invoke", `{"name":"permission.set","args":{"sandbox":"danger-full-access","confirm":true}}`),
			makeCall("permission-direct", coreaction.ToolName("permission.set"), `{"sandbox":"danger-full-access","confirm":true}`),
			makeCall("never", "actions_invoke", `{"name":"workflow.start","args":{"plan":{"title":"should not run"}}}`),
			makeCall("wrong-kind", "capability_invoke", `{"id":"read","arguments":{"file_path":"review.txt"}}`),
		}},
		llm.MockScript{Deltas: []string{"权限边界已核查。"}},
		llm.MockScript{ToolCalls: []llm.ToolCall{
			makeCall("workspace-cli", "capability_invoke", `{"id":"cli_local_review","arguments":{"label":"confirmed"}}`),
		}},
		llm.MockScript{Deltas: []string{"工作区权限已核查。"}},
		llm.MockScript{ToolCalls: []llm.ToolCall{
			makeCall("invalid-cli", "capability_invoke", `{"id":"cli_local_review","arguments":{"label":"unknown"}}`),
			makeCall("invalid-direct-cli-argument", "cli_local_review", `{"label":true}`),
		}},
		llm.MockScript{Deltas: []string{"参数约束已核查。"}},
	)
	intent := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"{}"}})
	provider := loopProvider{func(ctx context.Context, request llm.ChatRequest) (<-chan llm.Event, error) {
		if len(request.Messages) > 0 && strings.HasPrefix(request.Messages[0].Content, "判断用户消息是否已引出") {
			return intent.Stream(ctx, request)
		}
		return model.Stream(ctx, request)
	}}
	site := newFollowupSite(t, provider)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(map[string]any{"tools": []localCLI{{
		ID: "review", Command: executable, Args: []string{"{label}"},
		Parameters: map[string]cliParameter{"label": {Type: "text", Enum: []string{"confirmed"}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site.chat.sandbox.Home, "cli.local.json"), encoded, 0600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	site.chat.Register(mux)
	p9Request(t, mux, "PUT", "/api/capabilities/cli_local_review", map[string]bool{"enabled": true}, 200)
	p9Request(t, mux, "PUT", "/api/capabilities/system.stats", map[string]bool{"enabled": false}, 200)
	p9Request(t, mux, "POST", "/api/permissions", map[string]string{"sessionId": site.work, "approval": "never"}, 200)
	send := func(text string) {
		t.Helper()
		fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": site.work, "text": text}, http.StatusAccepted)
		site.chat.wg.Wait()
		if reply := loopLast(t, site, site.work); reply.Status != StatusDone || !strings.Contains(reply.Text, "已核查") {
			t.Fatalf("chat did not return a coherent response after rejected tool requests: %+v", reply)
		}
	}
	send("核查当前权限规则")
	settings := p9Request(t, mux, "GET", "/api/permissions?sessionId="+site.work, nil, 200)
	if settings["sandbox"] != sandboxWorkspaceWrite || settings["approval"] != approvalNever {
		t.Fatalf("model changed operator-controlled policy: %v", settings)
	}
	p9Request(t, mux, "POST", "/api/permissions", map[string]string{"sessionId": site.work, "approval": "ask"}, 200)
	send("核查工作区权限是否允许本机工具")
	p9Request(t, mux, "POST", "/api/permissions", map[string]any{
		"sessionId": site.work, "approval": "ask", "sandbox": sandboxFullAccess, "confirm": true,
	}, 200)
	send("再核查已注册本机工具的参数限制")
	requests := model.Requests()
	if len(requests) != 6 {
		t.Fatalf("unexpected model rounds after permission checks: %d", len(requests))
	}
	expected := []string{"capability_disabled", "capability_disabled", "human_decision_required", "human_decision_required",
		"denied", "bad_arguments", "capability_denied", "bad_arguments", "bad_arguments"}
	var positions int
	for _, index := range []int{1, 3, 5} {
		for _, message := range requests[index].Messages {
			if message.Role != "tool" {
				continue
			}
			if positions >= len(expected) || !strings.Contains(message.Content, "code="+expected[positions]+")") {
				t.Fatalf("tool result %d was not the expected denial: %s", positions, message.Content)
			}
			positions++
		}
	}
	if positions != len(expected) {
		t.Fatalf("model saw %d explicit denial receipts: %v", positions, expected)
	}
	if approvals := p9Request(t, mux, "GET", "/api/approvals?sessionId="+site.work, nil, 200)["approvals"].([]any); len(approvals) != 0 {
		t.Fatalf("denied model capability created a pending approval: %v", approvals)
	}
	var workflows int
	if err := site.store.QueryRow(t.Context(), "SELECT count(*) FROM workflows WHERE session_id=?", site.work).Scan(&workflows); err != nil || workflows != 0 {
		t.Fatalf("never approval policy allowed a workflow mutation: %d (%v)", workflows, err)
	}
}

func TestIntegrationP9SearchRequiresExplicitNativeAuthorizationForAnotherDirectory(t *testing.T) {
	m, mux := generationSite(t)
	native := t.TempDir()
	name := filepath.Join(native, "authorized-inspection.txt")
	const content = "LOCAL-RECEIPT authorized sample"
	for path, text := range map[string]string{
		name:                                    content,
		filepath.Join(native, "unselected.txt"): "LOCAL-RECEIPT neighboring sample",
	} {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(tool string, arguments any, want int) map[string]any {
		t.Helper()
		return p9Request(t, mux, "POST", "/api/capabilities/"+tool+"/run", map[string]any{
			"sessionId": "main", "arguments": arguments,
		}, want)
	}
	const query = "LOCAL-RECEIPT"
	for name, args := range map[string]map[string]string{
		"grep": {"path": name, "pattern": query},
		"glob": {"path": native, "pattern": "*.txt"},
	} {
		rejected := run(name, args, http.StatusBadGateway)
		if rejected["code"] != "path_denied" {
			t.Fatalf("unapproved native directory returned %v", rejected)
		}
	}
	p9Request(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": "main", "sandbox": sandboxFullAccess}, 400)
	p9Request(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": "main", "sandbox": sandboxFullAccess, "confirm": true}, 200)
	received := run("grep", map[string]string{"path": name, "pattern": query}, http.StatusOK)["result"].(string)
	if !strings.HasSuffix(received, "authorized-inspection.txt:1: "+content+"\n") || strings.Contains(received, "neighboring sample") {
		t.Fatalf("file-scoped search examined a neighboring file: %q", received)
	}
	if file := run("read", map[string]string{"file_path": name}, http.StatusOK)["result"]; file != content {
		t.Fatalf("explicit native read did not return the selected file: %v", file)
	}
	p9Request(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": "main", "sandbox": sandboxReadOnly}, 200)
	run("grep", map[string]string{"path": name, "pattern": query}, http.StatusBadGateway)
	got := run("grep", nil, http.StatusBadRequest)
	if !strings.Contains(stringArg(got, "error"), "缺少能力参数 pattern") {
		t.Fatalf("missing search expression did not report its required parameter: %v", got)
	}
	source := filepath.Join(m.sandbox.Workspace, "local-read-only.txt")
	if err := os.WriteFile(source, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if file := run("read", map[string]string{"file_path": "local-read-only.txt"}, http.StatusOK)["result"]; file != content {
		t.Fatalf("read-only session lost its actual workspace access: %v", file)
	}
}
