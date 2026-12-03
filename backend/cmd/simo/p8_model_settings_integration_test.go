package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"simo/internal/platform/config"
)

func TestIntegrationP8ModelSettingsApplyTheSavedProviderOnRestart(t *testing.T) {
	const credential = "approved-loopback-fixture"
	const selected = "ledger-review-fixture"
	upstream := make(chan i95ModelRequest, 2)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+credential ||
			json.NewDecoder(r.Body).Decode(&request) != nil {
			http.Error(w, "invalid test provider request", 400)
			return
		}
		select {
		case upstream <- request:
		default:
			http.Error(w, "unexpected provider request", 500)
			return
		}
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"已使用保存后的测试模型查阅凭证。"}}]}`, "[DONE]")
	}))
	t.Cleanup(provider.Close)
	home := t.TempDir()
	for _, key := range []string{"SIMO_CONFIG", "SIMO_LLM", "SIMO_MODEL", "SIMO_LLM_MODEL", "SIMO_BASE_URL",
		"DEEPSEEK_BASE_URL", "SIMO_API_KEY", "DEEPSEEK_API_KEY", "SIMO_DISABLE_MODULES"} {
		t.Setenv(key, "")
	}
	t.Setenv("SIMO_HOME", home)
	t.Setenv("SIMO_AUTO_ROUTE", "0")
	cfgPath := filepath.Join(home, "config.local.json")
	rawConfig, err := json.Marshal(map[string]string{"llm": "mock", "baseUrl": provider.URL + "/v1", "apiKey": credential})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, rawConfig, 0o600); err != nil {
		t.Fatal(err)
	}
	parse := func() config.Config {
		t.Helper()
		cfg, err := config.Parse([]string{"-addr", "127.0.0.1:0", "-access-log=false"})
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	site := i95OpenSite(t, parse())
	type settings struct {
		Model struct {
			Mode, Name           string
			RestartRequired      bool
			CredentialConfigured bool
			ModeEditable         bool
			NameEditable         bool
			Pending              *config.ModelSelection
		}
	}
	const route = "/api/settings/model"
	initial := i95Decode[settings](t, i95HTTP(t, site, "GET", route, nil, 200)).Model
	if initial.Mode != "mock" || initial.Name != "mock-provider" || initial.Pending != nil || !initial.ModeEditable || !initial.NameEditable {
		t.Fatalf("startup did not present the editable provider: %+v", initial)
	}
	if err := os.WriteFile(filepath.Join(home, config.ModelSelectionFile), []byte(`{"mode":"real",`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Parse([]string{"-addr", "127.0.0.1:0", "-access-log=false"}); err == nil {
		t.Fatal("startup silently replaced malformed saved model settings")
	}
	failed := i95HTTP(t, site, "GET", route, nil, 500)
	if !strings.Contains(string(failed), "读取模型设置失败") || strings.Contains(string(failed), credential) {
		t.Fatalf("running settings did not report the malformed file privately: %s", failed)
	}
	modelBody := i95HTTP(t, site, "PUT", route, map[string]string{"mode": "real", "name": selected}, 200)
	staged := i95Decode[settings](t, modelBody).Model
	if staged.Mode != "mock" || staged.Pending == nil || *staged.Pending != (config.ModelSelection{Mode: "real", Name: selected}) ||
		!staged.RestartRequired || !staged.CredentialConfigured || strings.Contains(string(modelBody), credential) {
		t.Fatalf("save did not schedule the selected provider safely: %s", modelBody)
	}
	if len(upstream) != 0 {
		t.Fatal("save tried to switch or call a new provider before restart")
	}
	const permission = "/api/permissions?sessionId=main"
	selectedPermission := i95Decode[struct{ Sandbox, Approval string }](t, i95HTTP(t, site, "POST", "/api/permissions",
		map[string]string{"sessionId": "main", "sandbox": "read-only", "approval": "never"}, 200))
	if selectedPermission.Sandbox != "read-only" || selectedPermission.Approval != "never" {
		t.Fatalf("running process did not apply local policy: %+v", selectedPermission)
	}
	site.Server.Close()
	if err := site.app.Close(); err != nil {
		t.Fatal(err)
	}
	site = i95OpenSite(t, parse())
	live := i95Decode[settings](t, i95HTTP(t, site, "GET", route, nil, 200)).Model
	if live.Mode != "real" || live.Name != selected || live.Pending != nil || live.RestartRequired || !live.CredentialConfigured {
		t.Fatalf("restart did not activate the persisted provider: %+v", live)
	}
	defaults := i95Decode[struct{ Sandbox, Approval string }](t, i95HTTP(t, site, "GET", permission, nil, 200))
	if defaults.Sandbox != "workspace-write" || defaults.Approval != "auto" {
		t.Fatalf("restart retained an in-process permission selection: %+v", defaults)
	}
	audit := i95Decode[struct {
		Events []struct{ Type, SessionID string }
	}](t, i95HTTP(t, site, "GET", "/api/system/audit", nil, 200))
	var recorded bool
	for _, event := range audit.Events {
		if event.Type == "permission.changed" && event.SessionID == "main" {
			recorded = true
		}
	}
	if !recorded {
		t.Fatalf("restart lost the durable receipt for the earlier permission selection: %+v", audit)
	}
	i95HTTP(t, site, "POST", "/api/chat", map[string]string{"sessionId": "main", "text": "请给出凭证核对结果"}, 202)
	select {
	case request := <-upstream:
		if request.Model != selected || !request.Stream {
			t.Fatalf("effective provider received the wrong selection or protocol: %+v", request)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("activated provider never received the actual conversation request")
	}
	i95AwaitWithin(t, "保存后的 Provider 回复已落库", 30*time.Second, func() bool {
		history := i95HTTP(t, site, "GET", "/api/messages?sessionId=main", nil, 200)
		return strings.Contains(string(history), "已使用保存后的测试模型查阅凭证。")
	})
	if after, err := os.ReadFile(cfgPath); err != nil || string(after) != string(rawConfig) {
		t.Fatalf("model selection rewrote the provisioned credential configuration: %v", err)
	}
}
