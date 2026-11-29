//go:build unix

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIntegrationI95ProjectionNativeMainStopsOnInterruptAndRestartsFromTheSameDatabase(t *testing.T) {
	dir := t.TempDir()
	configFile := filepath.Join(dir, "integration-config.json")
	if err := os.WriteFile(configFile, []byte(`{ "accessLog": false }`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SIMO_HOME", dir)
	t.Setenv("SIMO_CONFIG", configFile)
	t.Setenv("SIMO_LLM", "mock")
	t.Setenv("SIMO_MODEL", "mock")
	t.Setenv("SIMO_ACCESS_LOG", "0")
	t.Setenv("SIMO_AUTO_ROUTE", "0")
	t.Setenv("SIMO_MODULES", "")
	t.Setenv("SIMO_DISABLE_MODULES", "")
	process, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	// Keep the current test process protected during startup and failure
	// cleanup. The production main registers its own independent subscriber.
	guard := make(chan os.Signal, 1)
	signal.Notify(guard, os.Interrupt)
	t.Cleanup(func() { signal.Stop(guard) })

	dbPath := filepath.Join(dir, "simo.db")
	type session struct{ ID, Title, ParentID string }
	type message struct{ ID, Role, Text string }
	type response struct {
		Ready     bool      `json:"ready"`
		Session   session   `json:"session"`
		Sessions  []session `json:"sessions"`
		MessageID string    `json:"messageId"`
		Messages  []message `json:"messages"`
	}
	type clientCall func(method, path, body string, wantStatus int) response
	boot := func(args []string, addr string, exercise func(clientCall)) {
		t.Helper()
		previous := os.Args
		os.Args = append([]string{previous[0]}, args...)
		done := make(chan struct{})
		go func() {
			defer close(done)
			main()
		}()
		defer func() {
			select {
			case <-done:
			default:
				// An assertion failed before normal shutdown. Send only to the
				// current package test process and still wait for graceful return.
				_ = process.Signal(os.Interrupt)
				select {
				case <-done:
				case <-time.After(12 * time.Second):
					t.Error("native service did not stop during test cleanup")
				}
			}
			os.Args = previous
		}()
		client := &http.Client{Transport: &http.Transport{}, Timeout: time.Second}
		defer client.CloseIdleConnections()
		call := func(method, path, body string) (int, response, error) {
			req, err := http.NewRequestWithContext(t.Context(), method, "http://"+addr+path, strings.NewReader(body))
			if err != nil {
				return 0, response{}, err
			}
			if body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			res, err := client.Do(req)
			if err != nil {
				return 0, response{}, err
			}
			defer res.Body.Close()
			var out response
			err = json.NewDecoder(res.Body).Decode(&out)
			return res.StatusCode, out, err
		}
		deadline := time.NewTimer(10 * time.Second)
		defer deadline.Stop()
		interval := time.NewTicker(15 * time.Millisecond)
		defer interval.Stop()
	start:
		for {
			select {
			case <-done:
				t.Fatal("native main returned before readiness")
			case <-deadline.C:
				t.Fatal("native main did not become ready on its loopback port")
			case <-interval.C:
				if status, out, err := call(http.MethodGet, "/api/health", ""); err == nil && status == http.StatusOK && out.Ready {
					break start
				}
			}
		}
		lock, err := os.ReadFile(dbPath + ".lock")
		if err != nil || !strings.HasPrefix(string(lock), fmt.Sprintf("pid=%d ", os.Getpid())) {
			t.Fatalf("the running service did not hold this test's private database lock: %q (%v)", lock, err)
		}
		exercise(func(method, path, body string, wantStatus int) response {
			t.Helper()
			status, out, err := call(method, path, body)
			if err != nil || status != wantStatus {
				t.Fatalf("native service %s %s returned %d (want %d): %v", method, path, status, wantStatus, err)
			}
			return out
		})
		if err := process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(12 * time.Second):
			t.Fatal("native signal subscriber did not finish graceful shutdown")
		}
		select {
		case sig := <-guard:
			if sig != os.Interrupt {
				t.Fatalf("unexpected signal in local guard: %v", sig)
			}
		case <-time.After(time.Second):
			t.Fatal("local guard did not observe the sent interrupt")
		}
		if _, err := os.Stat(dbPath + ".lock"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("native shutdown did not release its SQLite lock: %v", err)
		}
		if conn, err := net.DialTimeout("tcp4", addr, 250*time.Millisecond); err == nil {
			_ = conn.Close()
			t.Fatal("native listener still accepted connections after main returned")
		}
	}

	addr := i95MainLocalAddress(t)
	t.Setenv("SIMO_ADDR", addr)
	var originalID, messageID string
	const note = "记录：本期凭证已在当前会话复核。"
	title := "实际启动恢复凭证 " + filepath.Base(dir)
	boot(nil, addr, func(call clientCall) {
		body, err := json.Marshal(map[string]any{"title": title, "parentId": "main", "draft": false})
		if err != nil {
			t.Fatal(err)
		}
		created := call(http.MethodPost, "/api/sessions", string(body), http.StatusCreated).Session
		if created.ID == "" || created.Title != title || created.ParentID != "main" {
			t.Fatalf("native HTTP service did not commit the expected session: %+v", created)
		}
		originalID = created.ID
		body, err = json.Marshal(map[string]string{"sessionId": originalID, "text": note})
		if err != nil {
			t.Fatal(err)
		}
		messageID = call(http.MethodPost, "/api/chat", string(body), http.StatusAccepted).MessageID
		if messageID == "" {
			t.Fatal("native chat request did not return its persistent message identity")
		}
		// Correlate the public result with this process's real private database
		// before signalling. The production writer retains its advisory lock.
		dsn := (&url.URL{Scheme: "file", Path: dbPath, RawQuery: "mode=ro"}).String()
		reader, err := sql.Open("sqlite", dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		var stored, storedNote string
		if err := reader.QueryRowContext(ctx, `SELECT s.title,m.text FROM sessions s JOIN messages m ON m.session_id=s.id
			WHERE s.id=? AND m.id=? AND m.role='user'`, originalID, messageID).Scan(&stored, &storedNote); err != nil || stored != title || storedNote != note {
			t.Fatalf("native HTTP response did not persist in the owned database: %q %q (%v)", stored, storedNote, err)
		}
	})

	verifyOriginal := func(call clientCall) {
		t.Helper()
		for _, saved := range call(http.MethodGet, "/api/sessions", "", http.StatusOK).Sessions {
			if saved.ID == originalID && saved.Title == title && saved.ParentID == "main" {
				for _, item := range call(http.MethodGet, "/api/messages?sessionId="+originalID, "", http.StatusOK).Messages {
					if item.ID == messageID && item.Role == "user" && item.Text == note {
						return
					}
				}
				t.Fatal("reopened session is missing its original visible message")
			}
		}
		t.Fatal("equivalent startup did not publish the original session from the same database")
	}
	t.Setenv("SIMO_ADDR", "127.0.0.1:0")
	addr = i95MainLocalAddress(t)
	boot([]string{"serve", "-addr", addr}, addr, verifyOriginal)
	addr = i95MainLocalAddress(t)
	boot([]string{"-addr", addr}, addr, verifyOriginal)
}

func i95MainLocalAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}
