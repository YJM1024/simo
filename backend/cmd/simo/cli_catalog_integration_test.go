package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestIntegrationCLICatalogValidatesTypedActionsBeforeSubmission(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	t.Setenv("SIMO_BASE_URL", site.URL)
	body := filepath.Join(t.TempDir(), "options.json")
	write := func(data string) {
		if err := os.WriteFile(body, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"enabled":false}`)
	i95Command(t, "schedule", "create", "--body", body, "--prompt", "Prepare weekly report", "--dry-run", "--json").require(t, 0, `"enabled":false`)
	i95Command(t, "schedule", "create", "--prompt", "Prepare weekly report", "--enabled", "sometimes").require(t, 2, "必须为布尔值")
	i95Command(t, "file", "deliverables", "--offset", "9007199254740992").require(t, 2, "可精确表示的整数")
	i95Command(t, "file", "deliverables", "--limit", "101").require(t, 2, "不得超过 100")
	write(`{"limit":true}`)
	i95Command(t, "file", "deliverables", "--body", body).require(t, 2, "必须为整数")
	write(`{"trace_limit":1,"traceLimit":10}`)
	i95Command(t, "session", "task.get", "--session", "main", "--task-id", "one", "--body", body).require(t, 2, "重复参数")
	i95Command(t, "session", "delete", "main", "--dry-run", "--json").require(t, 4, "DENIED_R4")
	i95Command(t, "schedule", "list", "--json").require(t, 0, `"data":[]`)
	i95Command(t, "file", "deliverables", "--offset", "0", "--limit", "100", "--json").require(t, 0, `"ok":true`)
}

func TestIntegrationCLICatalogRejectsUnconfirmedDenialsDuringStorageFaults(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	t.Setenv("SIMO_BASE_URL", site.URL)
	call := func(code string) {
		i95Command(t, "session", "delete", "main", "--yes", "--json").require(t, 4, code)
	}
	i95HTTP(t, site, "POST", "/api/permissions", map[string]string{"sessionId": "main", "approval": "never", "sandbox": "workspace-write"}, 200)
	i95ExecSQL(t, site.db, `CREATE TRIGGER offline_refusal BEFORE INSERT ON events WHEN NEW.type='action.executed' BEGIN SELECT RAISE(ABORT,'maintenance');END`)
	call("DENIED_R4_AUDIT_UNCONFIRMED")
	i95Command(t, "workflow", "start", "--plan", "Review orders", "--json").require(t, 4, "未确认审计记录")
	i95ExecSQL(t, site.db, "DROP TRIGGER offline_refusal")
	call("DENIED_R4")
	i95Command(t, "workflow", "start", "--plan", "Review orders", "--json").require(t, 4, "已记录拒绝审计")
	var count, workflows, approvals, sessions int
	err := site.db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM events WHERE type='action.executed' AND json_extract(payload,'$.decision')='deny'),(SELECT count(*) FROM workflows),(SELECT count(*) FROM approvals),(SELECT count(*) FROM sessions WHERE id='main')`).Scan(&count, &workflows, &approvals, &sessions)
	if err != nil || count != 2 || workflows != 0 || approvals != 0 || sessions != 1 {
		t.Fatal(count, workflows, approvals, sessions, err)
	}
}

func TestIntegrationCLICatalogDoesNotFollowRedirectedDescriptionsOrReceipts(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	var forwards atomic.Int32
	// Preserve real metadata, permission reads and the operator service. Replace
	// only the response at the boundary of an interrupted deployment.
	for _, tc := range []struct {
		operation    string
		method, path string
		exit         int
		text         string
	}{
		{"session delete main --yes", "GET", "/api/actions/session.delete", 1, "HTTP 307"},
		{"session delete main --yes", "POST", "/api/actions/session.delete", 4, "未确认拒绝审计"},
		{"workflow start --plan Review", "POST", "/api/actions/workflow.start/refusal", 4, "未确认审计记录"},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			i95HTTP(t, site, "POST", "/api/permissions", map[string]string{"sessionId": "main", "approval": "never", "sandbox": "workspace-write"}, 200)
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/replacement" {
					forwards.Add(1)
					http.Error(w, "unexpected follow", 500)
					return
				}
				if r.Method == tc.method && r.URL.Path == tc.path {
					http.Redirect(w, r, "/replacement", http.StatusTemporaryRedirect)
					return
				}
				site.handler.ServeHTTP(w, r)
			}))
			defer proxy.Close()
			t.Setenv("SIMO_BASE_URL", proxy.URL)
			i95Command(t, strings.Fields(tc.operation)...).require(t, tc.exit, tc.text)
			if forwards.Load() != 0 {
				t.Fatal("request was replayed at redirect target")
			}
		})
	}
}
