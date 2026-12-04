package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	coresession "simo/internal/core/session"
	coretask "simo/internal/core/task"
	"simo/internal/modules/chat"
	"simo/internal/platform/config"
	platformlog "simo/internal/platform/log"
)

type i95LiveSite struct {
	*app
	*httptest.Server
}

func i95OpenSite(t *testing.T, cfg config.Config) i95LiveSite {
	t.Helper()
	return i95OpenSiteWithLogger(t, cfg, platformlog.Discard())
}

func i95OpenSiteWithLogger(t *testing.T, cfg config.Config, logger *slog.Logger) i95LiveSite {
	t.Helper()
	a, err := buildApp(t.Context(), cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := a.registry.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(a.handler)
	t.Cleanup(server.Close)
	return i95LiveSite{app: a, Server: server}
}

func i95IsolatedConfig(t *testing.T, arguments ...string) config.Config {
	t.Helper()
	t.Setenv("SIMO_HOME", t.TempDir())
	t.Setenv("SIMO_CONFIG", "")
	t.Setenv("SIMO_BASE_URL", "")
	t.Setenv("SIMO_DISABLE_MODULES", "")
	cfg, err := config.Parse(append([]string{"-addr", "127.0.0.1:0", "-model", "mock", "-access-log=false"}, arguments...))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func i95HTTP(t *testing.T, site i95LiveSite, method, target string, body any, status int) []byte {
	t.Helper()
	code, data, err := i95HTTPCall(t.Context(), site, method, target, body)
	if err != nil || code != status {
		t.Fatalf("%s %s returned %d / %v: %s", method, target, code, err, data)
	}
	return data
}

func i95HTTPCall(ctx context.Context, site i95LiveSite, method, target string, body any) (int, []byte, error) {
	var source io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		source = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, site.URL+target, source)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	reply, err := site.Client().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer reply.Body.Close()
	data, err := io.ReadAll(reply.Body)
	return reply.StatusCode, data, err
}

type i95CLIResult struct {
	exit           int
	stdout, stderr string
}

func i95Command(t *testing.T, cliArgs ...string) i95CLIResult {
	t.Helper()
	dir := t.TempDir()
	stdout, err := os.Create(filepath.Join(dir, "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	defer stdout.Close()
	stderr, err := os.Create(filepath.Join(dir, "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	oldOut, oldErr := os.Stdout, os.Stderr
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()
	os.Stdout, os.Stderr = stdout, stderr
	code := runCLI(cliArgs)
	read := func(file *os.File) string {
		data, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	return i95CLIResult{exit: code, stdout: read(stdout), stderr: read(stderr)}
}

func (r i95CLIResult) require(t *testing.T, status int, text string) {
	t.Helper()
	if r.exit != status || !strings.Contains(r.stdout+r.stderr, text) {
		t.Fatalf("CLI returned %d, stdout=%q, stderr=%q. Want exit %d and %q", r.exit, r.stdout, r.stderr, status, text)
	}
}

func TestIntegrationCLIControlsDurableSessionsThroughRunningApplication(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	site := i95OpenSite(t, cfg)
	t.Setenv("SIMO_BASE_URL", site.URL)
	i95Command(t, "actions", "list", "--json").require(t, 0, `"name":"session.create"`)
	i95Command(t, "actions", "describe", "session.create", "--base-url", site.URL).require(t, 0, `"risk":"R2"`)
	i95Command(t, "actions", "describe", "missing.action").require(t, 2, "UNKNOWN_ACTION")
	i95Command(t, "system", "health", "--pretty").require(t, 0, `"ready": true`)
	createdBody := filepath.Join(cfg.Home, "create-session.json")
	if err := os.WriteFile(createdBody, []byte(`{"title":"线下票据追踪"}`), 0600); err != nil {
		t.Fatal(err)
	}
	dry := i95Command(t, "session", "create", "--body", createdBody, "--dry-run", "--json")
	dry.require(t, 0, `"dryRun":true`)
	dry.require(t, 0, "线下票据追踪")
	var existing int
	if err := site.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM sessions WHERE title=?`, "线下票据追踪").Scan(&existing); err != nil || existing != 0 {
		t.Fatalf("dry-run persisted a session: count=%d / %v", existing, err)
	}
	created := i95Command(t, "session", "create", "--title=overridden", "--body", createdBody, "--json")
	created.require(t, 0, "线下票据追踪")
	var result struct{ Data coresession.Session }
	if err := json.Unmarshal([]byte(created.stdout), &result); err != nil || result.Data.ID == "" || result.Data.ParentID != "main" {
		t.Fatalf("creation receipt = %+v / %v", result.Data, err)
	}
	id := result.Data.ID
	i95Command(t, "session", "rename", "--title", "已审核票据", "--", id).require(t, 0, "已审核票据")
	i95Command(t, "agent", "set-owner", "--session", id, "--agent", "builder").require(t, 0, "builder")
	i95Command(t, "session", "pin", id, "--yes").require(t, 0, `"pinned": true`)
	i95Command(t, "session", "list", "--q", "已审核", "--json").require(t, 0, id)
	i95Command(t, "session", "delete", id, "--yes").require(t, 4, "DENIED_R4")
	i95Command(t, "session", "archive", id).require(t, 0, `"archived": 1`)
	i95Command(t, "session", "unarchive", id).require(t, 0, `"archived": 0`)
	var title, owner string
	var pinned, archived int
	if err := site.db.QueryRow(t.Context(), `SELECT title, owner_agent_id, pinned, archived FROM sessions WHERE id=?`, id).
		Scan(&title, &owner, &pinned, &archived); err != nil || title != "已审核票据" || owner != "builder" || pinned != 1 || archived != 0 {
		t.Fatalf("session persisted as %q / %q / %d / %d: %v", title, owner, pinned, archived, err)
	}
	i95Command(t, "workflow", "start", "--session", id, "--plan", "生成每月汇总", "--dry-run").require(t, 3, "risk=R3")
	const workflowTitle = "生成每月汇总"
	i95Command(t, "workflow", "start", "--session", id, "--title", workflowTitle, "--plan", workflowTitle, "--json").require(t, 3, "APPROVAL")
	policy := map[string]any{"sessionId": id, "approval": "never", "sandbox": "workspace-write"}
	i95HTTP(t, site, http.MethodPost, "/api/permissions", policy, 200)
	i95Command(t, "workflow", "start", "--session", id, "--plan", "未获授权的第二份汇总").require(t, 4, "DENIED_NEVER")
	var approvals, workflows int
	if err := site.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM approvals WHERE session_id=?`, id).Scan(&approvals); err != nil || approvals != 1 {
		t.Fatalf("workflow approval cardinality = %d / %v", approvals, err)
	}
	if err := site.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM workflows WHERE session_id=?`, id).Scan(&workflows); err != nil || workflows != 0 {
		t.Fatalf("unapproved workflow started: %d / %v", workflows, err)
	}
	var approvalID string
	if err := site.db.QueryRow(t.Context(), "SELECT id FROM approvals WHERE session_id=? AND status='pending'", id).Scan(&approvalID); err != nil {
		t.Fatal(err)
	}
	decision := map[string]string{"decision": "allow_once"}
	i95HTTP(t, site, "POST", "/api/approvals/"+approvalID+"?sessionId=main", decision, 404)
	i95HTTP(t, site, "POST", "/api/approvals/"+approvalID+"?sessionId="+id, decision, 403)
	policy["approval"] = "ask"
	i95HTTP(t, site, "POST", "/api/permissions", policy, 200)
	approval := i95Decode[struct{ Approval chat.Approval }](t,
		i95HTTP(t, site, "POST", "/api/approvals/"+approvalID+"?sessionId="+id, decision, 200)).Approval
	if approval.ID != approvalID || approval.Status != "approved" || approval.Decision != "allow_once" {
		t.Fatalf("CLI-started workflow approval = %+v", approval)
	}
	workflow := i95Decode[coretask.Workflow](t, []byte(approval.Result))
	if workflow.ID == "" || workflow.SessionID != id || workflow.Title != workflowTitle || len(workflow.Tasks) != 1 {
		t.Fatalf("approved workflow = %+v", workflow)
	}
	i95HTTP(t, site, "POST", "/api/approvals/"+approvalID+"?sessionId="+id, decision, 409)
	i95Command(t, "workflow", "get", workflow.ID, "--session", id, "--json").require(t, 0, workflowTitle)
	i95Command(t, "workflow", "pause", workflow.ID, "--session", id, "--json").require(t, 0, `"status":"paused"`)
	i95Command(t, "workflow", "resume", workflow.ID, "--session", id, "--json").require(t, 0, `"status":"running"`)
	i95Command(t, "workflow", "cancel", workflow.ID, "--session", id, "--json").require(t, 0, `"status":"cancelled"`)
	var status string
	if err := site.db.QueryRow(t.Context(), "SELECT status FROM workflows WHERE id=? AND session_id=?", workflow.ID, id).Scan(&status); err != nil || status != "cancelled" {
		t.Fatalf("owner's workflow stop was not durable: %q / %v", status, err)
	}
	if err := site.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM workflows WHERE session_id=?`, id).Scan(&workflows); err != nil || workflows != 1 {
		t.Fatalf("approval replay started extra workflows: %d / %v", workflows, err)
	}
}

func TestIntegrationCLIPositionalUIAndTextArgumentsReachRegisteredActions(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	t.Setenv("SIMO_BASE_URL", site.URL)
	for _, item := range []struct {
		args        []string
		action, key string
		value       string
	}{
		{[]string{"ui", "theme", "set", "dark"}, "ui.theme.set", "theme", "dark"},
		{[]string{"ui", "theme", "set", "--theme", "light"}, "ui.theme.set", "theme", "light"},
		{[]string{"ui", "layout", "set", "compact"}, "ui.layout.set", "layout", "compact"},
		{[]string{"ui", "panel", "toggle", "tasks"}, "ui.panel.toggle", "panel", "tasks"},
		{[]string{"ui", "open", "workbench"}, "ui.open", "page", "workbench"},
	} {
		r := i95Command(t, append(item.args, "--json")...)
		r.require(t, 0, item.action)
		receipt := i95Decode[struct {
			OK     bool
			Action string
			Data   struct{ Value map[string]any }
		}](t, []byte(r.stdout))
		if !receipt.OK || receipt.Action != item.action || receipt.Data.Value[item.key] != item.value {
			t.Fatalf("CLI arguments did not reach %s: %+v", item.action, receipt)
		}
		var action, risk, session string
		if err := site.db.QueryRow(t.Context(), `SELECT json_extract(payload,'$.action'),json_extract(payload,'$.risk'),json_extract(payload,'$.sessionId')
				FROM events WHERE type='action.executed' ORDER BY id DESC LIMIT 1`).Scan(&action, &risk, &session); err != nil ||
			action != item.action || risk != "R2" || session != "main" {
			t.Fatalf("unexpected action audit for %s: %s/%s/%s / %v", item.action, action, risk, session, err)
		}
	}
	const userText = "请确认四季度通勤记录"
	events, unsubscribe := site.events.Subscribe(t.Context())
	defer unsubscribe()
	submittedAt := time.Now()
	send := i95Command(t, "chat", "send", "--session=main", "--text", userText, "--json")
	send.require(t, 0, "messageId")
	receipt := i95Decode[struct{ Data struct{ MessageID string } }](t, []byte(send.stdout))
	if receipt.Data.MessageID == "" {
		t.Fatalf("send did not return a message reference: %s", send.stdout)
	}
	i95RequirePersistedCLIReply(t, site, events, receipt.Data.MessageID, submittedAt)
	i95Command(t, "chat", "list", "--session", "main", "--json").require(t, 0, userText)
	i95Command(t, "chat", "correct", "--id", receipt.Data.MessageID, "--text", "不会更改", "--json").require(t, 2, "edit_disabled")
	var retained string
	if err := site.db.QueryRow(t.Context(), "SELECT text FROM messages WHERE id=?", receipt.Data.MessageID).Scan(&retained); err != nil || retained != userText {
		t.Fatalf("rejected correction changed the CLI message: %q / %v", retained, err)
	}
}

func i95RequirePersistedCLIReply(t *testing.T, site i95LiveSite, events <-chan eventlog.Event, userID string, submittedAt time.Time) {
	t.Helper()
	t.Logf("CLI send accepted user=%s in %s", userID, time.Since(submittedAt))
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var userEventID int64
	var replyID string
	var deltas int
	var lastDelta time.Duration
	for {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for persisted CLI reply: user=%s creationEvent=%d reply=%q deltas=%d lastDelta=%s",
				userID, userEventID, replyID, deltas, lastDelta)
		case event, open := <-events:
			if !open {
				t.Fatalf("event stream closed waiting for CLI reply to %s", userID)
			}
			switch event.Type {
			case eventlog.TypeMessageCreated, eventlog.TypeReplyCreated, eventlog.TypeReplyDelta,
				eventlog.TypeReplyDone, eventlog.TypeReplyRetracted:
			default:
				continue
			}
			payload := i95Decode[struct {
				ID, SessionID, Status string
			}](t, event.Payload)
			if payload.SessionID != "main" || payload.ID == "" {
				continue
			}
			elapsed := time.UnixMilli(event.At).Sub(submittedAt).Round(time.Millisecond)
			switch {
			case event.Type == eventlog.TypeMessageCreated && payload.ID == userID:
				userEventID = event.ID
			case event.Type == eventlog.TypeReplyCreated && userEventID != 0 && event.ID == userEventID+1:
				// Admission commits the user's creation and the corresponding reply creation consecutively.
				replyID = payload.ID
				t.Logf("CLI reply admitted user=%s reply=%s in %s", userID, replyID, elapsed)
			case payload.ID != replyID:
				continue
			case event.Type == eventlog.TypeReplyDelta:
				deltas++
				lastDelta = elapsed
			case event.Type == eventlog.TypeReplyDone || event.Type == eventlog.TypeReplyRetracted:
				if event.Type != eventlog.TypeReplyDone || payload.Status != chat.StatusDone {
					t.Fatalf("CLI reply %s reached %s with status %q in %s", replyID, event.Type, payload.Status, elapsed)
				}
				var persistedID string
				var count int
				err := site.db.QueryRow(ctx, `SELECT count(*), COALESCE(MIN(reply.id), '')
					FROM messages reply JOIN messages user
					ON user.id=? AND user.role='user' AND user.session_id=reply.session_id AND reply.at>=user.at
					WHERE reply.session_id='main' AND reply.status='done' AND reply.role='agent' AND reply.text<>''`,
					userID).Scan(&count, &persistedID)
				if err != nil || count != 1 || persistedID != replyID {
					t.Fatalf("CLI reply %s settled in %s, durable lookup found %d replies (ID=%q): %v",
						replyID, elapsed, count, persistedID, err)
				}
				t.Logf("CLI reply persisted user=%s reply=%s elapsed=%s deltas=%d", userID, replyID, elapsed, deltas)
				return
			}
		}
	}
}

func TestIntegrationCLIUsageAndTransportErrorsHaveDistinctReceipts(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	t.Setenv("SIMO_BASE_URL", site.URL)
	invalidBody := filepath.Join(t.TempDir(), "malformed.json")
	if err := os.WriteFile(invalidBody, []byte(`{"title":`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{}, 2, "simo CLI"},
		{[]string{"actions"}, 2, "simo CLI"},
		{[]string{"task", "--help"}, 0, "simo CLI"},
		{[]string{"session", "list", "--json", "--pretty"}, 2, "互斥"},
		{[]string{"session", "list", "--base-url"}, 2, "缺少值"},
		{[]string{"session", "create", "--body"}, 2, "缺少值"},
		{[]string{"session", "create", "--title"}, 2, "缺少值"},
		{[]string{"session", "create", "--body", invalidBody}, 2, "不是合法 JSON"},
		{[]string{"session", "create", "--body", invalidBody + ".missing"}, 1, "读取 --body 失败"},
		{[]string{"session", "create", "--bogus", "argument"}, 2, "未知参数"},
		{[]string{"session", "create"}, 2, "缺少必填参数"},
		{[]string{"ui", "theme"}, 2, "缺少动作"},
		{[]string{"actions", "describe"}, 2, "缺少动作名"},
		{[]string{"actions", "edit"}, 2, "只支持"},
		{[]string{"other", "show"}, 2, "未知命名空间"},
		{[]string{"session", "nonexistent"}, 2, "UNKNOWN_ACTION"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) { i95Command(t, tc.args...).require(t, tc.code, tc.want) })
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code := 503
		if r.Method == http.MethodGet && r.URL.Path == "/api/actions/system.health" {
			code = 401
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		fmt.Fprintf(w, `{"ok":false,"error":{"code":"UNAVAILABLE","message":"local proxy HTTP %d"}}`, code)
	}))
	t.Cleanup(upstream.Close)
	i95Command(t, "actions", "describe", "system.health", "--base-url", upstream.URL, "--json").require(t, 4, "local proxy HTTP 401")
	i95Command(t, "actions", "list", "--base-url", upstream.URL, "--json").require(t, 1, "local proxy HTTP 503")
	upstream.Close()
	i95Command(t, "actions", "list", "--base-url", upstream.URL).require(t, 1, "ACTION_TRANSPORT")
	i95Command(t, "actions", "describe", "system.health", "--base-url", upstream.URL).require(t, 1, "ACTION_TRANSPORT")
	i95Command(t, "session", "list", "--base-url", upstream.URL).require(t, 1, "ACTION_TRANSPORT")
}

func TestIntegrationCLIMutationCanRetryAfterTransportClosesAndMissingReadStaysFailed(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	origin, err := url.Parse(site.URL)
	if err != nil {
		t.Fatal(err)
	}
	forward := httputil.NewSingleHostReverseProxy(origin)
	var rejected atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/actions/session.create" && !rejected.Swap(true) {
			// The local intermediary discards just this write before the application receives it.
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
			return
		}
		forward.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)
	t.Setenv("SIMO_BASE_URL", proxy.URL)
	const name = "重连后补登记"
	assertCount := func(want int) {
		t.Helper()
		var count int
		if err := site.db.QueryRow(t.Context(), "SELECT count(*) FROM sessions WHERE title=?", name).Scan(&count); err != nil || count != want {
			t.Fatalf("interrupted CLI write persisted %d sessions, want %d / %v", count, want, err)
		}
	}
	i95Command(t, "session", "create", "--title", name, "--json").require(t, 1, "服务不可达")
	assertCount(0)
	i95Command(t, "session", "create", "--title", name, "--json").require(t, 0, name)
	assertCount(1)
	i95Command(t, "memory", "get", "--id", "missing-local-item").require(t, 2, "NOT_FOUND")
}
