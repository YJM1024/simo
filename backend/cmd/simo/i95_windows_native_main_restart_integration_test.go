//go:build windows

package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"simo/internal/platform/sqlite"
)

const windowsNativeMainChildEnv = "SIMO_I95_WINDOWS_MAIN_CHILD"

// This test is re-executed in a private Windows console process group. The child
// calls main with no arguments, so it exercises the actual portable executable
// default (serve), not an injected runtime or a synthetic shutdown channel.
func TestIntegrationI95WindowsNativeMainNoArgsWritesStopsAndRestarts(t *testing.T) {
	if os.Getenv(windowsNativeMainChildEnv) == "1" {
		os.Args = []string{os.Args[0]}
		main()
		return
	}

	home := filepath.Join(t.TempDir(), "isolated-simo-home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(home, "simo.db")
	client := &http.Client{Timeout: 2 * time.Second}
	defer client.CloseIdleConnections()

	active := make(map[*exec.Cmd]bool)
	output := make(map[*exec.Cmd]struct{ stdout, stderr *bytes.Buffer })
	t.Cleanup(func() {
		for command := range active {
			if err := windowsStopPrivateConsoleProcess(command); err != nil {
				t.Errorf("stop isolated SIMO child during cleanup: %v", err)
			}
		}
	})
	start := func() *exec.Cmd {
		t.Helper()
		executable, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"-test.run=^TestIntegrationI95WindowsNativeMainNoArgsWritesStopsAndRestarts$"}
		args = append(args, windowsNativeCoverageArgs()...)
		command := exec.Command(executable, args...)
		command.Env = windowsNativeMainEnvironment(home, addr)
		command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
		var stdout, stderr bytes.Buffer
		command.Stdout, command.Stderr = &stdout, &stderr
		if err := command.Start(); err != nil {
			t.Fatalf("start isolated native test child: %v", err)
		}
		active[command] = true
		output[command] = struct{ stdout, stderr *bytes.Buffer }{&stdout, &stderr}
		return command
	}
	stop := func(command *exec.Cmd) {
		t.Helper()
		err := windowsStopPrivateConsoleProcess(command)
		delete(active, command)
		if err != nil {
			captured := output[command]
			t.Fatalf("send CTRL_BREAK to only the SIMO child's private console group: %v\nchild stdout:\n%s\nchild stderr:\n%s",
				err, captured.stdout.String(), captured.stderr.String())
		}
	}
	call := func(method, path string, body any, wantStatus int) []byte {
		t.Helper()
		var requestBody io.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			requestBody = bytes.NewReader(raw)
		}
		request, err := http.NewRequestWithContext(t.Context(), method, "http://"+addr+path, requestBody)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			request.Header.Set("Content-Type", "application/json")
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		raw, readErr := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if readErr != nil || response.StatusCode != wantStatus {
			t.Fatalf("native GET/POST %s %s returned %d (want %d): %s / %v", method, path, response.StatusCode, wantStatus, raw, readErr)
		}
		return raw
	}
	waitReady := func(command *exec.Cmd) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			response, err := client.Get("http://" + addr + "/api/health")
			if err == nil {
				raw, readErr := io.ReadAll(response.Body)
				_ = response.Body.Close()
				if readErr == nil && response.StatusCode == http.StatusOK && bytes.Contains(raw, []byte(`"ready":true`)) {
					return
				}
			}
			time.Sleep(30 * time.Millisecond)
		}
		_ = windowsStopPrivateConsoleProcess(command)
		delete(active, command)
		state := command.ProcessState
		captured := output[command]
		t.Fatalf("no-argument native service did not become healthy: process=%v\nchild stdout:\n%s\nchild stderr:\n%s",
			state, captured.stdout.String(), captured.stderr.String())
	}
	verifySession := func(id, title, messageID, messageText string) {
		t.Helper()
		var listing struct {
			Sessions []struct {
				ID, Title string
			}
		}
		if err := json.Unmarshal(call(http.MethodGet, "/api/sessions", nil, http.StatusOK), &listing); err != nil {
			t.Fatal(err)
		}
		for _, session := range listing.Sessions {
			if session.ID == id && session.Title == title {
				var history struct {
					Messages []struct {
						ID, Role, Text string
					}
				}
				path := "/api/messages?sessionId=" + url.QueryEscape(id)
				if err := json.Unmarshal(call(http.MethodGet, path, nil, http.StatusOK), &history); err != nil {
					t.Fatal(err)
				}
				for _, message := range history.Messages {
					if message.ID == messageID && message.Role == "user" && message.Text == messageText {
						return
					}
				}
				t.Fatalf("restarted native process did not publish the original user message %q in session %s: %+v", messageID, id, history.Messages)
			}
		}
		t.Fatalf("restarted native process did not publish saved session %q (%s): %+v", title, id, listing.Sessions)
	}
	verifyDatabase := func(id, title string, messageID, messageText string) {
		t.Helper()
		dsn := windowsReadOnlySQLiteURI(dbPath)
		database, err := sql.Open("sqlite", dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer database.Close()
		var stored, storedText string
		if err := database.QueryRowContext(t.Context(), `SELECT s.title,m.text FROM sessions s
			JOIN messages m ON m.session_id=s.id WHERE s.id=? AND m.id=? AND m.role='user'`, id, messageID).Scan(&stored, &storedText); err != nil || stored != title || storedText != messageText {
			t.Fatalf("native service response was not committed to its own SQLite file: title=%q text=%q err=%v", stored, storedText, err)
		}
	}

	first := start()
	waitReady(first)
	lock, err := os.ReadFile(dbPath + ".lock")
	if err != nil || !strings.HasPrefix(string(lock), fmt.Sprintf("pid=%d ", first.Process.Pid)) {
		t.Fatalf("native service did not hold the isolated home DB lock: %q / %v", lock, err)
	}
	call(http.MethodGet, "/api/sessions", nil, http.StatusOK)
	title := "portable native boot " + filepath.Base(home)
	var created struct {
		Session struct {
			ID, Title, ParentID string
		}
	}
	if err := json.Unmarshal(call(http.MethodPost, "/api/sessions", map[string]any{"title": title, "parentId": "main", "draft": false}, http.StatusCreated), &created); err != nil {
		t.Fatal(err)
	}
	if created.Session.ID == "" || created.Session.Title != title || created.Session.ParentID != "main" {
		t.Fatalf("native no-argument service did not create the user session: %+v", created.Session)
	}
	messageText := "Persist this native restart receipt " + filepath.Base(home)
	var accepted struct {
		MessageID string `json:"messageId"`
	}
	if err := json.Unmarshal(call(http.MethodPost, "/api/chat", map[string]string{"sessionId": created.Session.ID, "text": messageText}, http.StatusAccepted), &accepted); err != nil {
		t.Fatal(err)
	}
	if accepted.MessageID == "" {
		t.Fatal("native chat request did not return its persistent message identity")
	}
	verifyDatabase(created.Session.ID, title, accepted.MessageID, messageText)
	if opened, err := openWindowsNativeDatabaseWhileOwned(dbPath); opened || !errors.Is(err, sqlite.ErrLocked) {
		t.Fatalf("second process did not respect the native DB lease: opened=%v err=%v", opened, err)
	}

	stop(first)
	client.CloseIdleConnections()
	if _, err := os.Stat(dbPath + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("CTRL_BREAK graceful shutdown left the native DB lock: %v", err)
	}
	if response, err := client.Get("http://" + addr + "/api/health"); err == nil {
		_ = response.Body.Close()
		t.Fatalf("listener remained available after native console shutdown: %d", response.StatusCode)
	}
	verifyDatabase(created.Session.ID, title, accepted.MessageID, messageText)

	second := start()
	waitReady(second)
	verifySession(created.Session.ID, title, accepted.MessageID, messageText)
	stop(second)
	if _, err := os.Stat(dbPath + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("second normal console shutdown left the native DB lock: %v", err)
	}
}

func windowsNativeCoverageArgs() []string {
	if testing.CoverMode() == "" {
		return nil
	}
	coverageDir := flag.Lookup("test.gocoverdir")
	if coverageDir == nil || coverageDir.Value.String() == "" {
		return nil
	}
	directory := coverageDir.Value.String()
	info, err := os.Stat(directory)
	if err != nil || !info.IsDir() {
		return nil
	}
	return []string{"-test.gocoverdir=" + directory}
}

func windowsReadOnlySQLiteURI(path string) string {
	portable := filepath.ToSlash(path)
	if len(portable) >= 2 && portable[1] == ':' && portable[0] != '/' {
		portable = "/" + portable
	}
	return (&url.URL{Scheme: "file", Path: portable, RawQuery: "mode=ro"}).String()
}

func windowsNativeMainEnvironment(home, addr string) []string {
	env := make([]string, 0, len(os.Environ())+8)
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if strings.HasPrefix(key, "SIMO_") || strings.HasPrefix(key, "DEEPSEEK_") {
			continue
		}
		env = append(env, item)
	}
	env = append(env,
		windowsNativeMainChildEnv+"=1",
		"SIMO_HOME="+home,
		"SIMO_CONFIG=",
		"SIMO_ADDR="+addr,
		"SIMO_MODEL=mock",
		"SIMO_LLM=mock",
		"SIMO_ACCESS_TOKEN=",
		"SIMO_AUTO_ROUTE=0",
	)
	return env
}

func windowsStopPrivateConsoleProcess(command *exec.Cmd) error {
	if command == nil || command.Process == nil {
		return nil
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(command.Process.Pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	state, err := windows.WaitForSingleObject(handle, 0)
	if err != nil {
		return err
	}
	if state == windows.WAIT_OBJECT_0 {
		return command.Wait()
	}
	if state != uint32(windows.WAIT_TIMEOUT) {
		return fmt.Errorf("unexpected child wait state %d", state)
	}
	if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(command.Process.Pid)); err != nil {
		signalErr := fmt.Errorf("signal private console group %d: %w", command.Process.Pid, err)
		killErr := command.Process.Kill()
		waitErr := command.Wait()
		return errors.Join(signalErr, killErr, waitErr)
	}
	finished := make(chan error, 1)
	go func() { finished <- command.Wait() }()
	select {
	case err := <-finished:
		return err
	case <-time.After(15 * time.Second):
		// Last-resort cleanup is restricted to this test's child process handle;
		// no CTRL+C or signal is broadcast to the runner's console/process group.
		_ = command.Process.Kill()
		return <-finished
	}
}

func openWindowsNativeDatabaseWhileOwned(path string) (bool, error) {
	// Opening through the production API must fail at its existing PID lease.
	database, err := sqlite.Open(path)
	if err == nil {
		_ = database.Close()
		return true, nil
	}
	return false, err
}
