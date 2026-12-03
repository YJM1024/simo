package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestIntegrationP9CLIUsesTheOperatorPermissionContract(t *testing.T) {
	const nativeCLI = "SIMO_TEST_NATIVE_OPERATOR_CLI"
	if os.Getenv(nativeCLI) == "yes" {
		boundary := slices.Index(os.Args, "--")
		if boundary < 0 || boundary+1 >= len(os.Args) {
			t.Fatal("native command arguments are missing")
		}
		os.Args = append([]string{os.Args[0]}, os.Args[boundary+1:]...)
		main()
		os.Exit(0)
	}
	const token = "isolated-local-operator-fixture"
	t.Setenv("SIMO_ACCESS_TOKEN", token)
	site := i95OpenSite(t, i95IsolatedConfig(t))
	var authenticated, unauthenticated atomic.Int64
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer "+token {
			authenticated.Add(1)
		} else {
			unauthenticated.Add(1)
		}
		site.app.handler.ServeHTTP(w, r)
	}))
	t.Cleanup(local.Close)
	t.Setenv("SIMO_BASE_URL", local.URL)
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) i95CLIResult {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		child := exec.CommandContext(ctx, program, append([]string{"-test.run=^TestIntegrationP9CLIUsesTheOperatorPermissionContract$", "--"}, args...)...)
		child.Env = append(os.Environ(), nativeCLI+"=yes")
		var stdout, stderr bytes.Buffer
		child.Stdout, child.Stderr = &stdout, &stderr
		err := child.Run()
		var exit *exec.ExitError
		var code int
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return i95CLIResult{exit: code, stdout: stdout.String(), stderr: stderr.String()}
	}
	run("missing-operator-command", "--json").require(t, 2, "ACTION_INVALID_ARGS")
	run("missing-operator-command").require(t, 2, "未知子命令")
	type policy struct{ Sandbox, Approval string }
	current := func() policy {
		t.Helper()
		read := run("permission", "get", "--session=main", "--json")
		read.require(t, 0, "permission.get")
		return i95Decode[struct{ Data policy }](t, []byte(read.stdout)).Data
	}
	before := current()
	const permission = "/api/permissions?sessionId=main"
	if live := i95Decode[policy](t, i95HTTP(t, site, http.MethodGet, permission, nil, 200)); before != live {
		t.Fatalf("CLI policy %+v does not match live API policy %+v", before, live)
	}
	for _, invalid := range []struct{ flag, value, code string }{
		{"--sandbox", "unsupported", "invalid_sandbox"},
		{"--approval", "unsupported", "invalid_approval"},
		{"--sandbox", "danger-full-access", "confirmation_required"},
	} {
		refused := run("permission", "set", "--session=main", invalid.flag, invalid.value, "--json")
		refused.require(t, 2, invalid.code)
		if strings.Contains(refused.stdout+refused.stderr, token) || current() != before {
			t.Fatalf("rejected local operator request changed policy or exposed its credential")
		}
	}
	run("permission", "set", "--session=main", "--sandbox", "read-only", "--approval", "never", "--json").require(t, 0, "permission.set")
	want := policy{Sandbox: "read-only", Approval: "never"}
	if after, live := current(), i95Decode[policy](t, i95HTTP(t, site, http.MethodGet, permission, nil, 200)); after != want || live != want {
		t.Fatalf("operator changes did not take effect: CLI %+v / API %+v", after, live)
	}
	if authenticated.Load() != 18 || unauthenticated.Load() != 0 {
		t.Fatalf("the loopback service saw %d authenticated and %d unauthenticated CLI requests", authenticated.Load(), unauthenticated.Load())
	}
	// A local CLI user can also start the service. A command using the same
	// temporary live database must exit without taking over its lease.
	run("serve", "-addr", "invalid-listen-address", "-model", "mock").require(t, 2, "配置错误")
	competing := run("-addr", "127.0.0.1:0", "-model", "mock", "-db", site.cfg.DBPath)
	competing.require(t, 1, "启动失败")
	competing.require(t, 1, "锁")
	if live := i95Decode[policy](t, i95HTTP(t, site, http.MethodGet, permission, nil, 200)); live != want {
		t.Fatalf("another process disturbed the active owner's policy: %+v", live)
	}
	owner := i95Decode[struct{ Session struct{ ID string } }](t, i95HTTP(t, site, http.MethodPost, "/api/sessions",
		map[string]any{"parentId": "main", "title": "Private filesystem review", "draft": false}, 201)).Session.ID
	if owner == "" || owner == "main" {
		t.Fatalf("invalid file owner session %q", owner)
	}
	files := p4Site{app: site.app, t: t}
	const filename = "owner-quarterly-note.md"
	if uploaded := files.upload(owner, p4Upload{name: filename, data: []byte("Owner's receipt")}); uploaded.Code != http.StatusOK {
		t.Fatalf("file fixture did not upload to its actual owner: %d %s", uploaded.Code, uploaded.Body)
	}
	result := run("file", "session-list", "--session", owner, "--json")
	result.require(t, 0, filename)
	denied := run("file", "session-list", "--session", "main", "--id", owner, "--json")
	denied.require(t, 4, "VIEW_CROSS_SESSION_DENIED")
	if strings.Contains(denied.stdout+denied.stderr, filename) {
		t.Fatalf("denied file listing exposed the owner file: %s", denied.stdout)
	}
	card := filepath.Join(t.TempDir(), "review-card.json")
	if err := os.WriteFile(card, []byte(`{"fallbackText":"Review","schema":{"schemaVersion":1,"title":"Review",
		"layout":{"kind":"rows"},"blocks":[{"id":"summary","type":"text","props":{"text":"Review the note"}}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"send_card", "send-card"} {
		run("chat", action, "--session", owner, "--body", card, "--dry-run", "--json").require(t, 0, "chat.send_card")
	}
	run("agent", "set_owner", "--session", owner, "--agent", "builder", "--json").require(t, 0, "builder")
	run("schedule", "run_now", "--id", "review-schedule", "--dry-run", "--json").require(t, 0, "schedule.run-now")
}
