package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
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

	coretask "simo/internal/core/task"
	"simo/internal/modules/chat"
)

func TestIntegrationCLIPublishedActionsReachTheirDurableBackend(t *testing.T) {
	const nativeCLI = "SIMO_TEST_PUBLISHED_ACTION_CLI"
	if os.Getenv(nativeCLI) == "yes" {
		boundary := slices.Index(os.Args, "--")
		if boundary < 0 || boundary+1 >= len(os.Args) {
			t.Fatal("native command arguments are missing")
		}
		os.Args = append([]string{os.Args[0]}, os.Args[boundary+1:]...)
		main()
		os.Exit(0)
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, baseURL string, args ...string) i95CLIResult {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		argv := []string{"-test.run=^TestIntegrationCLIPublishedActionsReachTheirDurableBackend$"}
		if coverage := flag.Lookup("test.gocoverdir"); coverage != nil && coverage.Value.String() != "" {
			argv = append(argv, "-test.gocoverdir="+coverage.Value.String())
		}
		argv = append(append(argv, "--"), args...)
		child := exec.CommandContext(ctx, program, argv...)
		child.Env = append(os.Environ(), nativeCLI+"=yes", "SIMO_BASE_URL="+baseURL)
		var stdout, stderr bytes.Buffer
		child.Stdout, child.Stderr = &stdout, &stderr
		var exit *exec.ExitError
		var code int
		if err := child.Run(); errors.As(err, &exit) {
			code = exit.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return i95CLIResult{exit: code, stdout: stdout.String(), stderr: stderr.String()}
	}
	newSession := func(t *testing.T, site i95LiveSite, title string) string {
		t.Helper()
		result := i95Decode[struct{ Session struct{ ID string } }](t, i95HTTP(t, site, http.MethodPost, "/api/sessions",
			map[string]any{"parentId": "main", "title": title, "draft": false}, http.StatusCreated))
		if result.Session.ID == "" || result.Session.ID == "main" {
			t.Fatalf("child session was not created: %+v", result)
		}
		return result.Session.ID
	}
	t.Run("repeated operation keys", func(t *testing.T) {
		site := i95OpenSite(t, i95IsolatedConfig(t))
		create := func(title string) i95CLIResult {
			return run(t, site.URL, "session", "create", "--title", title, "--idempotency-key", "cli-retry", "--json")
		}
		first, second := create("Recurring report"), create("Recurring report")
		first.require(t, 0, "session.create")
		second.require(t, 0, "session.create")
		if first.stdout != second.stdout {
			t.Fatalf("different CLI receipts %q / %q", first.stdout, second.stdout)
		}
		var count int
		if err := site.db.QueryRow(t.Context(), "SELECT count(*) FROM sessions WHERE title=?", "Recurring report").Scan(&count); err != nil || count != 1 {
			t.Fatal(count, err)
		}
	})
	t.Run("typed actions and team namespace", func(t *testing.T) {
		site := i95OpenSite(t, i95IsolatedConfig(t))
		body := filepath.Join(t.TempDir(), "team.json")
		if err := os.WriteFile(body, []byte(`{"name":"Review template","roles":[{"roleKey":"editor","title":"Editor"}]}`), 0600); err != nil {
			t.Fatal(err)
		}
		save := run(t, site.URL, "team", "template.upsert", "--body", body, "--json")
		save.require(t, 0, "Review template")
		id := i95Decode[struct{ Data struct{ ID string } }](t, []byte(save.stdout)).Data.ID
		if id == "" {
			t.Fatal("team template creation returned no ID")
		}
		run(t, site.URL, "team", "template.get", id, "--json").require(t, 0, "Editor")

		run(t, site.URL, "config", "set", "--key", "workflowTokenBudget", "--value", "8701", "--json").require(t, 0, "config.set")
		run(t, site.URL, "config", "set", "--approval-ttl-ms", "2028", "--json").require(t, 0, "config.set")
		run(t, site.URL, "config", "set", "--workflow-token-budget", "2.9", "--json").require(t, 2, "ACTION_INVALID_ARGS")
		run(t, site.URL, "config", "set", "--key", "someOtherKey", "--value", "10", "--json").require(t, 2, "INVALID_ACTION_ARGS")
		settings := run(t, site.URL, "config", "get", "--json")
		settings.require(t, 0, "8701")
		settings.require(t, 0, "2028")

		i95HTTP(t, site, "POST", "/api/actions/ui.set_view", map[string]any{
			"sessionId": "main", "pageId": "view-preview", "mode": "create", "reason": "preview",
			"schema": map[string]any{"schemaVersion": 1, "title": "Versioned preview", "layout": map[string]any{"kind": "rows"}, "meta": map[string]any{"createdBy": "agent"}, "blocks": []any{map[string]any{"id": "note", "type": "text", "props": map[string]any{"text": "release note"}}}},
		}, 200)
		run(t, site.URL, "ui", "view.version", "--page-id", "view-preview", "--version", "1", "--json").require(t, 0, "release note")
		run(t, site.URL, "ui", "view.version", "--page-id", "view-preview", "--version", "0", "--json").require(t, 2, "ACTION_INVALID_ARGS")
	})
	t.Run("schedule", func(t *testing.T) {
		site := i95OpenSite(t, i95IsolatedConfig(t))
		owner := newSession(t, site, "Schedule owner")
		archived := newSession(t, site, "Archive for CLI rejection")
		i95HTTP(t, site, http.MethodPost, "/api/actions/session.archive", map[string]string{"id": archived}, http.StatusOK)
		var sessionsBefore int
		if err := site.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM sessions`).Scan(&sessionsBefore); err != nil {
			t.Fatal(err)
		}
		const prompt = "Remind me to reconcile the receipts"
		create := func(session, trigger string, extra ...string) i95CLIResult {
			return run(t, site.URL, append([]string{"schedule", "create", "--session", session, "--trigger", trigger, "--prompt", prompt, "--json"}, extra...)...)
		}
		create(owner, "every 500ms").require(t, 2, "INVALID_ACTION_ARGS")
		create("missing-session", "every 1h").require(t, 2, "session_not_found")
		create(archived, "every 1h").require(t, 1, "session_archived")
		create(owner, "every 1h", "--dry-run").require(t, 0, `"dryRun":true`)
		var count, sessionsAfter int
		if err := site.db.QueryRow(t.Context(), `SELECT (SELECT COUNT(*) FROM schedules), (SELECT COUNT(*) FROM sessions)`).Scan(&count, &sessionsAfter); err != nil || count != 0 || sessionsAfter != sessionsBefore {
			t.Fatalf("rejected CLI schedule changed the catalogue: %d schedules, %d/%d sessions (%v)", count, sessionsAfter, sessionsBefore, err)
		}
		created := create(owner, "every 1h", "--title", "Receipt reconciliation", "--timezone", "UTC")
		created.require(t, 0, "schedule.create")
		item := i95Decode[struct{ Data chat.Schedule }](t, []byte(created.stdout)).Data
		if item.ID == "" || item.SessionID != owner || item.Prompt != prompt || item.Title != "Receipt reconciliation" ||
			item.Trigger.Type != "interval" || item.Trigger.Expr != "3600" || item.Trigger.Timezone != "UTC" || !item.Enabled || item.NextRunAt <= item.CreatedAt {
			t.Fatalf("schedule receipt does not reflect the accepted request: %+v", item)
		}
		reloaded := run(t, site.URL, "schedule", "list", "--session", owner, "--json")
		reloaded.require(t, 0, item.ID)
		listed := i95Decode[struct{ Data []chat.Schedule }](t, []byte(reloaded.stdout)).Data
		if len(listed) != 1 || listed[0].ID != item.ID || listed[0].Prompt != prompt || listed[0].SessionID != owner {
			t.Fatalf("CLI did not reload the sole persisted schedule: %+v", listed)
		}
		disabled := run(t, site.URL, "schedule", "create", "--session", owner, "--prompt", "Weekday review",
			"--trigger-type", "weekly", "--trigger-expr", "fri 08:00", "--enabled", "false", "--json")
		disabled.require(t, 0, "schedule.create")
		typed := i95Decode[struct{ Data chat.Schedule }](t, []byte(disabled.stdout)).Data
		if typed.ID == "" || typed.ID == item.ID || typed.SessionID != owner || typed.Enabled || typed.NextRunAt != 0 ||
			typed.Trigger.Type != "weekly" || typed.Trigger.Expr != "fri 08:00" {
			t.Fatalf("typed CLI flags did not create a disabled schedule in the selected scope: %+v", typed)
		}
	})
	t.Run("task status", func(t *testing.T) {
		site := i95OpenSite(t, i95IsolatedConfig(t))
		i95WorkflowService(t, site).StartDelay = time.Hour
		owner, foreign := newSession(t, site, "Task owner"), newSession(t, site, "Other task owner")
		seed := func(session, title, status string) string {
			t.Helper()
			created := i95Decode[coretask.BatchCreateResult](t, i95HTTP(t, site, http.MethodPost, "/api/sessions/"+session+"/tasks",
				coretask.BatchCreateInput{Mode: "react", Title: title, Goal: title, Payload: title}, http.StatusCreated))
			if len(created.Tasks) != 1 || created.Tasks[0].ID == "" {
				t.Fatalf("task fixture was not admitted: %+v", created)
			}
			id := created.Tasks[0].ID
			i95ExecSQL(t, site.db, `UPDATE tasks SET status=? WHERE id=? AND session_id=?`, status, id, session)
			return id
		}
		running := seed(owner, "Owner active work", coretask.StatusRunning)
		finished := seed(owner, "Owner finished work", coretask.StatusDone)
		other := seed(foreign, "Foreign active work", coretask.StatusRunning)
		run(t, site.URL, "task", "list", "--session", owner, "--status", "unexpected", "--json").require(t, 2, "invalid_task_status")
		for _, sample := range []struct{ owner, status, id string }{
			{owner, coretask.StatusRunning, running}, {owner, coretask.StatusDone, finished}, {foreign, coretask.StatusRunning, other},
		} {
			response := run(t, site.URL, "task", "list", "--session", sample.owner, "--status", sample.status, "--json")
			response.require(t, 0, "task.list")
			rows := i95Decode[struct{ Data []coretask.Task }](t, []byte(response.stdout)).Data
			if len(rows) != 1 || rows[0].ID != sample.id || rows[0].SessionID != sample.owner || rows[0].Status != sample.status {
				t.Fatalf("filtered task roster crossed status or session: %+v", rows)
			}
		}
		empty := run(t, site.URL, "task", "list", "--session", owner, "--status", "failed", "--json")
		empty.require(t, 0, `"data":[]`)
		all := run(t, site.URL, "task", "list", "--session", owner, "--json")
		all.require(t, 0, running)
		all.require(t, 0, finished)
		if strings.Contains(all.stdout, other) {
			t.Fatalf("unfiltered roster crossed sessions: %s", all.stdout)
		}
	})
	t.Run("file upload", func(t *testing.T) {
		const token = "fixture-cli-upload-operator"
		t.Setenv("SIMO_ACCESS_TOKEN", token)
		site := i95OpenSite(t, i95IsolatedConfig(t))
		owner, archived := newSession(t, site, "File owner"), newSession(t, site, "Read-only file scope")
		i95HTTP(t, site, http.MethodPost, "/api/actions/session.archive", map[string]string{"id": archived}, http.StatusOK)
		const (
			redirectedUpload int32 = iota + 1
			closedConnection
			truncatedReceipt
			missingReceipt
		)
		var redirected, authorized atomic.Int32
		var fault atomic.Int32
		destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			redirected.Add(1)
			w.WriteHeader(http.StatusNoContent)
		}))
		t.Cleanup(destination.Close)
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && r.URL.Path == "/api/uploads" {
				if r.Header.Get("Authorization") != "Bearer "+token {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				authorized.Add(1)
				switch fault.Load() {
				case redirectedUpload:
					http.Redirect(w, r, destination.URL+"/elsewhere", http.StatusTemporaryRedirect)
					return
				case closedConnection:
					if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
						_ = conn.Close()
					}
					return
				case truncatedReceipt:
					w.Header().Set("Content-Length", "1024")
					_, _ = w.Write([]byte(`{"ok":true`))
					return
				case missingReceipt:
					_, _ = w.Write([]byte(`{"ok":true}`))
					return
				}
			}
			site.app.handler.ServeHTTP(w, r)
		}))
		t.Cleanup(upstream.Close)
		private := t.TempDir()
		const note = "actual selected local content\n"
		selected := filepath.Join(private, "selected.txt")
		unsupported := filepath.Join(private, "unknown.unsupported")
		empty := filepath.Join(private, "empty.txt")
		oversized := filepath.Join(private, "oversized.txt")
		bodyOnly := filepath.Join(private, "params.json")
		for _, file := range []string{selected, unsupported} {
			if err := os.WriteFile(file, []byte(note), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		raw, err := json.Marshal(map[string]string{"path": unsupported})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bodyOnly, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(empty, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		file, err := os.Create(oversized)
		if err != nil {
			t.Fatal(err)
		}
		err = file.Truncate(chat.MaxUploadFileBytes + 1)
		if closeErr := file.Close(); err != nil || closeErr != nil {
			t.Fatalf("prepare upload size fixture: %v / %v", err, closeErr)
		}
		const upload = "file.upload"
		run(t, upstream.URL, "file", "upload", "--session", owner, "--path", selected, "--idempotency-key", "unsigned", "--json").require(t, 2, "不支持 --idempotency-key")
		if authorized.Load() != 0 {
			t.Fatal("unkeyed upload was sent for an unsupported keyed request")
		}
		i95HTTP(t, site, http.MethodPost, "/api/actions/"+upload, map[string]string{"path": selected, "sessionId": owner}, http.StatusUnsupportedMediaType)
		run(t, upstream.URL, "file", "upload", "--session", owner, "--body", bodyOnly, "--json").require(t, 2, "明确指定本地文件")
		run(t, upstream.URL, "file", "upload", "--session", owner, "--path", selected, "--body", bodyOnly, "--json").require(t, 2, "明确指定本地文件")
		run(t, upstream.URL, "file", "upload", "--session", owner, "--path", selected, "--dry-run", "--json").require(t, 0, `"dryRun":true`)
		for _, sample := range []struct{ file, diagnostic string }{
			{filepath.Join(private, "missing.txt"), "读取选定文件失败"},
			{empty, "非空普通文件"}, {oversized, "20 MiB"}, {filepath.Join(private, "invalid\npart.txt"), "附件文件名非法"},
		} {
			run(t, upstream.URL, "file", "upload", "--session", owner, "--path", sample.file, "--json").require(t, 2, sample.diagnostic)
		}
		run(t, upstream.URL, "file", "upload", "--session", owner, "--path", unsupported, "--json").require(t, 1, "unsupported_type")
		run(t, upstream.URL, "file", "upload", "--session", archived, "--path", selected, "--json").require(t, 1, "session_archived")
		for _, sample := range []struct {
			fault      int32
			diagnostic string
		}{
			{redirectedUpload, "不跟随重定向"}, {closedConnection, "上传请求失败"},
			{truncatedReceipt, "无法读取上传结果"}, {missingReceipt, "上传服务未返回单文件回执"},
		} {
			fault.Store(sample.fault)
			run(t, upstream.URL, "file", "upload", "--session", owner, "--path", selected, "--json").require(t, 1, sample.diagnostic)
		}
		fault.Store(0)
		var count int
		if err := site.db.QueryRow(t.Context(), `SELECT COUNT(*) FROM uploads`).Scan(&count); err != nil || count != 0 || redirected.Load() != 0 {
			t.Fatalf("rejected upload changed storage: %d uploads, %d redirects followed (%v)", count, redirected.Load(), err)
		}
		if entries, err := os.ReadDir(filepath.Join(site.cfg.WorkspaceDir, "uploads")); !errors.Is(err, os.ErrNotExist) && (err != nil || len(entries) != 0) {
			t.Fatalf("rejected upload wrote staged files: %v (%v)", entries, err)
		}
		sent := run(t, upstream.URL, "file", "upload", "--session", owner, "--file", selected, "--json")
		sent.require(t, 0, upload)
		if strings.Contains(sent.stdout+sent.stderr, private) || strings.Contains(sent.stdout+sent.stderr, token) {
			t.Fatalf("upload reply exposed the local filename path or operator credential: %s", sent.stdout)
		}
		files := i95Decode[struct {
			Data struct{ Attachments []chat.Attachment }
		}](t, []byte(sent.stdout)).Data.Attachments
		if len(files) != 1 || files[0].ID == "" || files[0].Name != "selected.txt" || files[0].Size != int64(len(note)) || authorized.Load() != 7 {
			t.Fatalf("unexpected upload receipt or authentication count: %+v / %d", files, authorized.Load())
		}
		var scope string
		if err := site.db.QueryRow(t.Context(), `SELECT session_id FROM uploads WHERE id=?`, files[0].ID).Scan(&scope); err != nil || scope != owner {
			t.Fatalf("upload escaped its selected session: %q (%v)", scope, err)
		}
		if content := i95HTTP(t, site, http.MethodGet, "/api/uploads/"+files[0].ID, nil, http.StatusOK); !bytes.Equal(content, []byte(note)) {
			t.Fatalf("download does not match selected file: %q", content)
		}
	})
}
