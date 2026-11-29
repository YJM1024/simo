package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"simo/internal/modules/chat"
	"simo/internal/platform/config"
)

func TestIntegrationI95ProjectionDeploymentPrecedenceKeepsExistingWorkspaceAndHistory(t *testing.T) {
	root := t.TempDir()
	settings := filepath.Join(root, "config.local.json")
	const originalSettings = `{"model":"MoCk","addr":"127.0.0.1:0","baseURL":"http://127.0.0.1:1/v1"}`
	if err := os.WriteFile(settings, []byte(originalSettings), 0600); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"SIMO_HOME": root, "SIMO_CONFIG": settings, "SIMO_MODEL": "", "SIMO_LLM": "", "SIMO_ADDR": "", "SIMO_BASE_URL": "",
		"SIMO_MODULES": "", "SIMO_DISABLE_MODULES": "", "SIMO_AUTO_ROUTE": "0", "SIMO_ACCESS_LOG": "0",
	} {
		t.Setenv(key, value)
	}
	args := []string{"-db", "receipts.sqlite"}
	legacy, err := config.Parse(args)
	if err != nil || legacy.ModelMode != config.ModelMock || legacy.DBPath != filepath.Join(root, "receipts.sqlite") {
		t.Fatalf("legacy deployment could not open its original mock profile: %+v (%v)", legacy, err)
	}
	old := i95OpenSite(t, legacy)
	const original = "历史确认的部署复核单号 WX-51。"
	oldID := i95Decode[struct{ MessageID string }](t, i95HTTP(t, old, "POST", "/api/chat", map[string]string{
		"sessionId": "main", "text": original,
	}, http.StatusAccepted)).MessageID
	if oldID == "" {
		t.Fatal("old configuration did not persist a user message")
	}
	const originalBytes = "owner kept original deployment file"
	file := filepath.Join(legacy.WorkspaceDir, "original.txt")
	if err := os.WriteFile(file, []byte(originalBytes), 0600); err != nil {
		t.Fatal(err)
	}
	old.Server.Close()
	if err := old.app.Close(); err != nil {
		t.Fatal(err)
	}

	const chosenModel = "deployment-review-cli-model"
	const upgradedReply = "已读回旧部署历史，继续核对当前配置。"
	var actualCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || r.URL.Path != "/chat/completions" ||
			request.Model != chosenModel || r.Header.Get("Authorization") != "Bearer loopback-credential-fixture" || len(request.Messages) == 0 {
			t.Errorf("new configuration failed to select the expected local model request: model=%q path=%q (%v)", request.Model, r.URL.Path, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if strings.Contains(request.Messages[0].Content, "判断用户消息是否已引出") {
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"{}"}}]}`, "[DONE]")
			return
		}
		actualCalls.Add(1)
		var kept bool
		for _, message := range request.Messages {
			kept = kept || (message.Role == "user" && message.Content == original)
		}
		if !kept {
			t.Error("selected deployment cannot read its real previous user history")
		}
		data, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"delta": map[string]string{"content": "@@CATEGORY: consultation\n" + upgradedReply}}}})
		i95ModelEvents(w, string(data), "[DONE]")
	}))
	t.Cleanup(upstream.Close)
	for key, value := range map[string]string{
		"SIMO_MODEL": "mock", "SIMO_LLM": "deepseek", "SIMO_LLM_MODEL": "environment-model",
		"SIMO_API_KEY": "loopback-credential-fixture", "DEEPSEEK_BASE_URL": upstream.URL,
	} {
		t.Setenv(key, value)
	}
	var failure strings.Builder
	faultyRuntime := serveRuntime{build: func(context.Context, config.Config, *slog.Logger) (*app, error) {
		t.Error("empty explicit listener address reached application startup")
		return nil, errors.New("unexpected application builder")
	}}
	bad := append([]string{"-addr", ""}, args...)
	if status := serveWithRuntime(bad, slog.New(slog.NewTextHandler(&failure, nil)), faultyRuntime); status != 2 ||
		!strings.Contains(failure.String(), "addr 不能为空") || actualCalls.Load() != 0 {
		t.Fatalf("bad CLI override did not stop before opening the profile: exit=%d log=%s", status, failure.String())
	}
	if _, err := os.Stat(legacy.DBPath + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed deployment unexpectedly claimed the old database: %v", err)
	}
	fresh, err := config.Parse(append(args, "-llm-model", chosenModel))
	if err != nil || fresh.ModelMode != config.ModelReal || fresh.LLM.BaseURL != upstream.URL || fresh.LLM.Model != chosenModel || fresh.DBPath != legacy.DBPath {
		t.Fatalf("deployment aliases and CLI precedence did not select the corrected profile: mode=%q model=%q url=%q (%v)", fresh.ModelMode, fresh.LLM.Model, fresh.LLM.BaseURL, err)
	}
	ready := i95OpenSite(t, fresh)
	secondID := i95Decode[struct{ MessageID string }](t, i95HTTP(t, ready, "POST", "/api/chat", map[string]string{
		"sessionId": "main", "text": "现在能继续核对这条旧记录吗？",
	}, http.StatusAccepted)).MessageID
	if secondID == "" || secondID == oldID {
		t.Fatalf("restored deployment did not admit a distinct turn: %q", secondID)
	}
	i95Await(t, "recovered model reply and original user history", func() bool {
		var originalReadable, upgradeComplete bool
		messages := i95Decode[struct{ Messages []chat.Message }](t, i95HTTP(t, ready, "GET", "/api/messages?sessionId=main", nil, http.StatusOK)).Messages
		for _, message := range messages {
			originalReadable = originalReadable || (message.ID == oldID && message.Role == chat.RoleUser && message.Text == original)
			upgradeComplete = upgradeComplete || (message.Role == chat.RoleAgent && message.Status == chat.StatusDone && message.Text == upgradedReply)
		}
		return originalReadable && upgradeComplete
	})
	if actualCalls.Load() != 1 {
		t.Fatalf("corrected local model served %d user replies", actualCalls.Load())
	}
	for path, expected := range map[string]string{settings: originalSettings, file: originalBytes} {
		if body, err := os.ReadFile(path); err != nil || string(body) != expected {
			t.Fatalf("changing deploy mode mutated a retained input at %s: %q (%v)", path, body, err)
		}
	}
}
