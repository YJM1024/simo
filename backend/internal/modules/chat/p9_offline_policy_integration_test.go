package chat

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/platform/llm"
)

func TestIntegrationP9OfflineProviderStillUsesTheActualSandboxAndApprovalLedger(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "0")
	provider := llm.NewMock()
	site := newFollowupSite(t, provider)
	site.chat.mockMode = true
	mux := http.NewServeMux()
	site.chat.Register(mux)
	protected := filepath.Join(site.chat.sandbox.Home, "outside-m9.txt")
	if err := os.WriteFile(protected, []byte("outside user file"), 0600); err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(site.chat.sandbox.Workspace, "secret.txt")
	if err := os.WriteFile(private, []byte("operator-fixture ledger"), 0600); err != nil {
		t.Fatal(err)
	}
	ask := func(prompt, expected string) string {
		t.Helper()
		fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": site.work, "text": prompt}, http.StatusAccepted)
		site.chat.wg.Wait()
		requests := provider.Requests()
		if len(requests) == 0 {
			t.Fatal("offline app did not send the user turn to its installed provider")
		}
		for _, message := range requests[len(requests)-1].Messages {
			if message.Role == "tool" && strings.Contains(message.Content, expected) {
				return message.Content
			}
		}
		t.Fatalf("offline app did not return %q to the model for %q", expected, prompt)
		return ""
	}
	for _, test := range [][2]string{
		{"mock:write-outside", "code=sandbox_denied"},
		{"mock:escalate-jump", "code=invalid_escalation"},
		{"mock:delete", "code=denied_tool"},
	} {
		ask(test[0], test[1])
	}
	approvalEndpoint := "/api/approvals?sessionId=" + site.work
	if rows := p9Request(t, mux, "GET", approvalEndpoint, nil, 200)["approvals"].([]any); len(rows) != 0 {
		t.Fatalf("sandbox denials left approvals or ran a tool: %v", rows)
	}
	for _, test := range []struct {
		prompt, decision, output string
	}{
		{"mock:pwsh", "deny", "denied by user"},
		{"mock:escalate", "deny", "denied by user"},
		{"mock:web-fetch", "allow_once", "https://example.com"},
		{"mock:web-search", "allow_once", `"source":"mock"`},
	} {
		notice := ask(test.prompt, "PENDING_APPROVAL")
		var pending string
		for _, item := range p9Request(t, mux, "GET", approvalEndpoint, nil, 200)["approvals"].([]any) {
			row := item.(map[string]any)
			if id := stringArg(row, "id"); row["status"] == "pending" && id != "" && strings.Contains(notice, id) {
				pending = id
			}
		}
		if pending == "" {
			t.Fatalf("offline request offered no usable approval id for %s", test.prompt)
		}
		decision := p9Request(t, mux, "POST", "/api/approvals/"+pending+"?sessionId="+site.work,
			map[string]string{"decision": test.decision}, 200)
		if !strings.Contains(stringArg(decision, "result"), test.output) {
			t.Fatalf("offline approval changed its declared outcome: %+v", decision)
		}
	}
	for path, expected := range map[string]string{protected: "outside user file", private: "operator-fixture ledger"} {
		if body, err := os.ReadFile(path); err != nil || string(body) != expected {
			t.Fatalf("unapproved offline tool mutated a fixture file: %q (%v)", body, err)
		}
	}
	if _, err := os.Stat(filepath.Join(site.chat.sandbox.Workspace, "escalated.txt")); !os.IsNotExist(err) {
		t.Fatalf("denied escalation ran an actual write: %v", err)
	}
}
