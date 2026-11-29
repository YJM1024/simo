package chat

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionApprovedEditSeparatesFileMutationFromPublication(t *testing.T) {
	const name = "warehouse-ledger.txt"
	for _, failure := range []struct {
		stage string
		code  string
		mode  os.FileMode
	}{
		{stage: "read", code: "read_failed", mode: 0o000},
		{stage: "write", code: "write_failed", mode: 0o400},
		{stage: "publish", code: "artifact_failed"},
	} {
		t.Run(failure.stage, func(t *testing.T) {
			from := "accepted"
			if failure.stage == "publish" {
				from = "reviewed"
			}
			script := func(oldText, newText string) llm.MockScript {
				t.Helper()
				args, err := json.Marshal(map[string]string{"file_path": name, "old_string": oldText, "new_string": newText})
				if err != nil {
					t.Fatal(err)
				}
				return llm.MockScript{ToolCalls: []llm.ToolCall{
					{ID: "observed-ledger-" + newText, Type: "function", Function: llm.FunctionCall{Name: "read", Arguments: `{"file_path":"warehouse-ledger.txt"}`}},
					{ID: "amended-ledger-" + newText, Type: "function", Function: llm.FunctionCall{Name: "edit", Arguments: string(args)}},
				}}
			}
			reply := llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已申请编辑回单。"}}
			model := llm.NewMockWithScripts(script("draft", "accepted"), reply, script("accepted", "reviewed"), reply, script(from, "verified"), reply)
			site := newFollowupSite(t, model)
			mux := http.NewServeMux()
			site.chat.Register(mux)
			site.tasks.Register(mux)
			local := filepath.Join(site.chat.sandbox.Workspace, name)
			content := func(status string) string { return "stock position: 43\nentry: " + status + "\n" }
			if err := os.WriteFile(local, []byte(content("draft")), 0600); err != nil {
				t.Fatal(err)
			}

			submit := func(mutation, observed, desired string) string {
				t.Helper()
				fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{
					"sessionId": site.work, "text": "能否修改仓储账本？", "clientMutationId": mutation,
				}, http.StatusAccepted)
				if last := loopLast(t, site, site.work); last.Status != StatusDone {
					t.Fatalf("edit request did not remain in the owning conversation: %+v", last)
				}
				calls := model.Requests()
				last := calls[len(calls)-1].Messages
				if !slices.ContainsFunc(last, func(message llm.Message) bool {
					return message.Role == "tool" && message.ToolCallID == "observed-ledger-"+desired && message.Content == content(observed)
				}) {
					t.Fatalf("edit lacked a fresh observation of %q: %+v", observed, last)
				}
				approvals := fiveHTTP(t, mux, "GET", "/api/approvals?sessionId="+site.work, nil, http.StatusOK)["approvals"].([]any)
				var pending string
				for _, value := range approvals {
					approval := value.(map[string]any)
					if approval["status"] == "pending" {
						if pending != "" {
							t.Fatalf("edit created multiple pending approvals: %v", approvals)
						}
						pending = approval["id"].(string)
					}
				}
				if pending == "" {
					t.Fatalf("tool did not ask for user approval: %v", approvals)
				}
				return pending
			}
			approve := func(id string) string {
				t.Helper()
				result := fiveHTTP(t, mux, "POST", "/api/approvals/"+id+"?sessionId="+site.work, map[string]string{
					"decision": "allow_once",
				}, http.StatusOK)["result"].(string)
				receipt := fiveHTTP(t, mux, "GET", "/api/approvals/"+id, nil, http.StatusOK)["approval"].(map[string]any)
				if receipt["result"] != result {
					t.Fatalf("saved edit receipt disagrees with its response: %v", receipt)
				}
				return result
			}
			drawer := func() []any {
				t.Helper()
				return fiveHTTP(t, mux, "GET", "/api/sessions/"+site.work+"/files?kind=workspace", nil, http.StatusOK)["files"].([]any)
			}
			assertLocal := func(status string) {
				t.Helper()
				got, err := os.ReadFile(local)
				if err != nil || string(got) != content(status) {
					t.Fatalf("local edit bytes changed unexpectedly: %q (%v)", got, err)
				}
			}
			if got := approve(submit("baseline-"+failure.stage, "draft", "accepted")); !strings.Contains(got, "1 处替换") {
				t.Fatalf("baseline review was not approved: %q", got)
			}
			assertLocal("accepted")
			first := i95ChatItems(t, drawer(), 1)[0].(map[string]any)
			firstURL := first["downloadUrl"].(string)
			pending := submit("failed-"+failure.stage, "accepted", "reviewed")
			assertLocal("accepted")
			if failure.stage == "publish" {
				i95ChatExec(t, site.chat, `CREATE TRIGGER unavailable_delivery_registry BEFORE INSERT ON task_artifacts
					BEGIN SELECT RAISE(ABORT, 'delivery index temporarily unwritable'); END`)
			} else {
				if err := os.Chmod(local, failure.mode); err != nil {
					t.Fatal(err)
				}
				defer func() { _ = os.Chmod(local, 0600) }()
				if failure.stage == "read" {
					if _, err := os.ReadFile(local); err == nil {
						t.Skip("workspace permissions allow native reads despite the file mode")
					}
				} else if file, err := os.OpenFile(local, os.O_WRONLY, 0); err == nil {
					_ = file.Close()
					t.Skip("workspace permissions allow native writes despite the file mode")
				}
			}
			if got := approve(pending); !strings.Contains(got, "code="+failure.code) ||
				(failure.stage == "publish" && !strings.Contains(got, "文件已写入，但登记交付物失败")) {
				t.Fatalf("approval misreported %s status: %q", failure.stage, got)
			}
			if failure.stage == "publish" {
				i95ChatExec(t, site.chat, "DROP TRIGGER unavailable_delivery_registry")
			} else if err := os.Chmod(local, 0600); err != nil {
				t.Fatal(err)
			}
			assertLocal(from)
			if files := drawer(); len(files) != 1 || files[0].(map[string]any)["id"] != first["id"] {
				t.Fatalf("failed edit changed the visible publication: %v", files)
			}
			if original := generationHTTP(t, mux, firstURL).Body.String(); original != content("accepted") {
				t.Fatalf("an unsuccessful revision changed the approved snapshot: %q", original)
			}
			fiveHTTP(t, mux, "POST", "/api/approvals/"+pending+"?sessionId="+site.work, map[string]string{
				"decision": "allow_once",
			}, http.StatusConflict)
			if got := approve(submit("recovered-"+failure.stage, from, "verified")); !strings.Contains(got, "1 处替换") {
				t.Fatalf("fresh approval after repair did not publish: %q", got)
			}
			assertLocal("verified")
			versions := map[string]string{name: "accepted", "warehouse-ledger-2.txt": "verified"}
			for _, value := range i95ChatItems(t, drawer(), 2) {
				delivery := value.(map[string]any)
				filename := delivery["name"].(string)
				status, ok := versions[filename]
				if body := generationHTTP(t, mux, delivery["downloadUrl"].(string)).Body.String(); !ok || body != content(status) {
					t.Fatalf("published revision %s had wrong bytes: %q", filename, body)
				}
				delete(versions, filename)
			}
		})
	}
}
