//go:build unix

package main

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"simo/internal/platform/sqlite"
)

func TestIntegrationP8NativeShutdownReportsAnUnreleasedLeaseAndPreservesData(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	const title = "data persisted before the interrupted lease cleanup"
	previous := i95OpenSite(t, cfg)
	session := i95Decode[struct{ Session struct{ ID string } }](t, i95HTTP(t, previous, "POST", "/api/sessions",
		map[string]any{"title": title, "draft": false}, http.StatusCreated))
	if session.Session.ID == "" {
		t.Fatal("expected a real persisted session")
	}
	i95HTTP(t, previous, "POST", "/api/chat", map[string]string{"sessionId": session.Session.ID, "text": "keep this durable receipt"}, http.StatusAccepted)
	i95AwaitWithin(t, "a completed conversation before shutdown", 30*time.Second, func() bool {
		var count int
		return previous.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM messages WHERE session_id=? AND role='agent' AND status='done'`,
			session.Session.ID).Scan(&count) == nil && count > 0
	})
	previous.Server.Close()
	if err := previous.app.Close(); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var logs i95LogCapture
	interrupt := make(chan os.Signal, 1)
	exit := make(chan int, 1)
	go func() {
		exit <- serveWithRuntime([]string{"-model", "mock", "-addr", listener.Addr().String()}, slog.New(slog.NewTextHandler(&logs, nil)), serveRuntime{
			build: buildApp,
			listen: func(server *http.Server) error {
				return server.Serve(listener)
			},
			shutdown:            (*http.Server).Shutdown,
			subscribeInterrupts: func() (<-chan os.Signal, func()) { return interrupt, func() {} },
		})
	}()
	defer func() {
		select {
		case interrupt <- os.Interrupt:
		default:
		}
	}()
	base := "http://" + listener.Addr().String()
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	i95AwaitWithin(t, "an actual serving process", 15*time.Second, func() bool {
		response, err := client.Get(base + "/api/health")
		if err != nil {
			return false
		}
		_ = response.Body.Close()
		return response.StatusCode == http.StatusOK
	})

	lockPath := cfg.DBPath + ".lock"
	// Unix allows moving the pathname while SQLite retains the original lease handle.
	if err := os.Rename(lockPath, lockPath+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(lockPath, 0700); err != nil {
		t.Fatal(err)
	}
	const note = "unrelated operator file which must survive shutdown"
	marker := filepath.Join(lockPath, "note.txt")
	if err := os.WriteFile(marker, []byte(note), 0600); err != nil {
		t.Fatal(err)
	}
	interrupt <- os.Interrupt
	select {
	case code := <-exit:
		log := logs.snapshot()
		if code != 0 || !strings.Contains(log, "资源关闭时出错") || !strings.Contains(log, "lockReleased=false") {
			t.Fatalf("shutdown concealed a failed lease cleanup: exit=%d / %s", code, log)
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("service did not finish shutdown: %s", logs.snapshot())
	}
	if response, err := client.Get(base + "/api/health"); err == nil {
		_ = response.Body.Close()
		t.Fatal("closed service still accepted HTTP requests")
	}
	if blocked, err := sqlite.Open(cfg.DBPath); blocked != nil || !errors.Is(err, sqlite.ErrLocked) {
		if blocked != nil {
			_ = blocked.Close()
		}
		t.Fatalf("the next service could not identify the blocked lease path: %v", err)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != note {
		t.Fatalf("shutdown touched the operator's file: %q (%v)", data, err)
	}
	if err := os.Rename(lockPath, lockPath+"-operator-note"); err != nil {
		t.Fatal(err)
	}
	restarted := i95OpenSite(t, cfg)
	raw := i95HTTP(t, restarted, "GET", "/api/messages?sessionId="+session.Session.ID, nil, http.StatusOK)
	if !strings.Contains(string(raw), "keep this durable receipt") {
		t.Fatalf("lease repair did not reopen the original persisted data: %s", raw)
	}
}
