package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"simo/internal/platform/config"
)

func TestIntegrationI95LegacyWorkspaceAmbiguityBlocksStartupUntilTheArchiveIsReconciled(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	old := i95IsolatedConfig(t, "-debug")
	old.DBPath = filepath.Join(old.Home, "annual review", "simo.db")
	active := i95OpenSite(t, old)
	stored := i95Decode[struct{ Session struct{ ID, Title string } }](t, i95HTTP(t, active, http.MethodPost,
		"/api/sessions", map[string]any{"title": "已批准的年度结项", "draft": false}, http.StatusCreated)).Session
	if stored.ID == "" || stored.Title != "已批准的年度结项" {
		t.Fatalf("original workspace did not persist the historical session: %+v", stored)
	}
	const originalMessage = "这条年度结项的签收单已存档"
	i95HTTP(t, active, http.MethodPost, "/api/chat", map[string]string{"sessionId": stored.ID, "text": originalMessage}, http.StatusAccepted)
	const memoryID, content = "archived-receipt", "结项已核对签名编号"
	i95HTTP(t, active, http.MethodPost, "/api/debug/recall/seed", map[string]any{
		"memoryItems": []map[string]string{{"id": memoryID, "content": content}},
	}, http.StatusOK)
	active.Server.Close()
	if err := active.app.Close(); err != nil {
		t.Fatal(err)
	}
	const relative = "annual%20review/simo.db"
	target := filepath.Join(old.Home, relative)
	args := []string{"-model", "mock", "-addr", "127.0.0.1:0", "-db", relative, "-debug"}
	var diagnostic strings.Builder
	listened := false
	runtime := serveRuntime{
		build: buildApp,
		listen: func(*http.Server) error {
			listened = true
			return errors.New("unexpected listener for unreconciled database")
		},
		shutdown:            (*http.Server).Shutdown,
		subscribeInterrupts: func() (<-chan os.Signal, func()) { return nil, func() {} },
	}
	exit := serveWithRuntime(args, slog.New(slog.NewJSONHandler(&diagnostic, nil)), runtime)
	var failure struct{ Err string }
	logErr := json.NewDecoder(strings.NewReader(diagnostic.String())).Decode(&failure)
	if exit != 1 || listened || logErr != nil ||
		!strings.Contains(failure.Err, strconv.Quote(old.DBPath)) || !strings.Contains(failure.Err, strconv.Quote(target)) {
		t.Fatalf("startup did not identify the conflicting physical archive before listening: exit=%d listened=%v %s",
			exit, listened, diagnostic.String())
	}
	for _, file := range []string{target, target + ".lock"} {
		if _, err := os.Lstat(file); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("startup wrote to its unresolved destination %s: %v", file, err)
		}
	}
	// The confirmed archive now uses the supported legacy import name. The product
	// takes and publishes the SQLite snapshot when it parses the very same flags.
	source := filepath.Join(old.Home, "agentd.db")
	if err := os.Rename(old.DBPath, source); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse(args)
	if err != nil || cfg.DBPath != target {
		t.Fatalf("same profile selection did not recover via config migration: %q / %v", cfg.DBPath, err)
	}
	restored := i95OpenSite(t, cfg)
	health := i95Decode[struct{ Ready bool }](t, i95HTTP(t, restored, http.MethodGet, "/api/health", nil, http.StatusOK))
	sessions := string(i95HTTP(t, restored, http.MethodGet, "/api/sessions", nil, http.StatusOK))
	transcript := string(i95HTTP(t, restored, http.MethodGet, "/api/messages?sessionId="+stored.ID, nil, http.StatusOK))
	memory := i95Decode[struct{ Item struct{ ID, Content string } }](t, i95HTTP(t, restored,
		http.MethodGet, "/api/memory/items/"+memoryID, nil, http.StatusOK))
	if !health.Ready || !strings.Contains(sessions, stored.ID) || !strings.Contains(sessions, stored.Title) || !strings.Contains(transcript, originalMessage) ||
		memory.Item.ID != memoryID || memory.Item.Content != content {
		t.Fatalf("recovered service lost session, transcript or evidence: ready=%v sessions=%s messages=%s memory=%+v",
			health.Ready, sessions, transcript, memory)
	}
	if state, err := os.Stat(source); err != nil || state.Size() == 0 {
		t.Fatalf("successful startup consumed the original archive: %v / %v", state, err)
	}
}
