package chat

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/platform/llm"
)

func TestIntegrationI95ToolsIntentRoutesTheApprovalToItsCreatedSession(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "1")
	t.Setenv("SIMO_AUTO_ROUTE_CONFIDENCE", "0.85")
	const report = "scoped-supplier-report.csv"
	model := llm.NewMockWithScripts(
		llm.MockScript{Deltas: []string{"```json\n{\"route\":\"new:结算差额核查\",\"confidence\":0.95}\n```"}},
		llm.MockScript{ToolCalls: []llm.ToolCall{{ID: "prepare-own-file", Type: "function", Function: llm.FunctionCall{
			Name: "write_file", Arguments: `{"path":"scoped-supplier-report.csv","content":"supplier,total\nA,25"}`,
		}}}},
		llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n结算记录等待批准后生成"}},
	)
	site := newFollowupSite(t, loopProvider{model.Stream})
	site.chat.taskSvc = nil
	mux := http.NewServeMux()
	site.sessions.Register(mux)
	site.chat.Register(mux)
	site.tasks.Register(mux)

	routed := loopHTTP(t, site, map[string]any{"text": "请就结算差额整理一份报告"}, http.StatusAccepted)
	site.chat.wg.Wait()
	msgID := routed["messageId"].(string)
	var sessionID string
	if err := site.store.QueryRow(t.Context(), "SELECT session_id FROM messages WHERE id=?", msgID).Scan(&sessionID); err != nil {
		t.Fatal(err)
	}
	session, err := site.sessions.Get(t.Context(), sessionID)
	if err != nil || session.ID == "main" || session.ParentID != "main" || session.Title != "结算差额核查" {
		t.Fatalf("action landed outside the classified session: %+v err=%v", session, err)
	}
	if reply := loopLast(t, site, session.ID); reply.Status != StatusDone || reply.Text != "结算记录等待批准后生成" {
		t.Fatalf("wrong in-session reply: %+v", reply)
	}
	root := fiveHTTP(t, mux, "GET", "/api/approvals?sessionId=main", nil, http.StatusOK)
	waiting := fiveHTTP(t, mux, "GET", "/api/approvals?sessionId="+session.ID, nil, http.StatusOK)["approvals"].([]any)
	if len(waiting) != 1 || len(root["approvals"].([]any)) != 0 {
		t.Fatalf("approval is not scoped to routed session: child=%v parent=%v", waiting, root)
	}
	approval := waiting[0].(map[string]any)
	route := "/api/approvals/" + approval["id"].(string)
	for _, state := range []struct {
		owner  string
		status int
	}{{"main", http.StatusNotFound}, {session.ID, http.StatusOK}} {
		path := filepath.Join(site.chat.sandbox.Workspace, report)
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("unapproved file already exists: %v", err)
		}
		result := fiveHTTP(t, mux, "POST", route+"?sessionId="+state.owner, map[string]string{"decision": "allow_once"}, state.status)
		if state.status == http.StatusOK && !strings.Contains(result["result"].(string), "OK:") {
			t.Fatalf("user approval did not produce scoped output: %v", result)
		}
	}
	files := fiveHTTP(t, mux, "GET", "/api/sessions/"+session.ID+"/files?kind=workspace", nil, http.StatusOK)["files"].([]any)
	if len(files) != 1 || files[0].(map[string]any)["name"] != report {
		t.Fatalf("routed report missing from its workspace: %v", files)
	}
	if got := generationHTTP(t, mux, files[0].(map[string]any)["downloadUrl"].(string)).Body.String(); got != "supplier,total\nA,25" {
		t.Fatalf("download returned a different scoped file: %q", got)
	}
	if len(model.Requests()) != 3 {
		t.Fatalf("expected the route, gated tool call, and reporting request, got %d calls", len(model.Requests()))
	}
}
