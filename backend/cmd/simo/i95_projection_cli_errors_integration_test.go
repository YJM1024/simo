package main

import (
	"database/sql"
	"errors"
	"fmt"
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

	"simo/internal/modules/chat"
	"simo/internal/platform/sqlite"
)

func TestIntegrationI95ProjectionCLIDoesNotSubmitMutationUsingUnreadableActionCatalogue(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	origin, err := url.Parse(site.URL)
	if err != nil {
		t.Fatal(err)
	}
	forward := httputil.NewSingleHostReverseProxy(origin)
	var unreadable atomic.Bool
	var submissions atomic.Int32
	unreadable.Store(true)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/api/actions/session.create" {
			switch req.Method {
			case http.MethodGet:
				if unreadable.Load() {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"action":`)
					return
				}
			case http.MethodPost:
				submissions.Add(1)
			}
		}
		forward.ServeHTTP(w, req)
	}))
	t.Cleanup(proxy.Close)
	t.Setenv("SIMO_BASE_URL", proxy.URL)

	const title = "月结核对"
	args := []string{"session", "create", "--title", title, "--json"}
	failed := i95Command(t, args...)
	failed.require(t, 1, "ACTION_TRANSPORT")
	var rows int
	if err := site.db.QueryRow(t.Context(), "SELECT COUNT(*) FROM sessions WHERE title=?", title).Scan(&rows); err != nil || rows != 0 || submissions.Load() != 0 {
		t.Fatalf("unreadable action metadata still performed a write: rows=%d submissions=%d err=%v", rows, submissions.Load(), err)
	}
	unknown := i95Command(t, "actions", "describe", "session.not-present", "--json")
	unknown.require(t, 2, "UNKNOWN_ACTION")
	unreadable.Store(false)
	success := i95Command(t, args...)
	success.require(t, 0, title)
	actual := i95Decode[struct {
		OK   bool
		Data struct{ ID, Title string }
	}](t, []byte(success.stdout))
	if !actual.OK || actual.Data.ID == "" || actual.Data.Title != title || submissions.Load() != 1 {
		t.Fatalf("catalogue recovery did not return one real user mutation: %+v, submissions=%d", actual, submissions.Load())
	}
	options := i95Command(t, "session", "list", "--q", title, "--json")
	options.require(t, 0, actual.Data.ID)
}

func TestIntegrationI95ProjectionCLIServerDeniesWorkflowWhenPermissionLookupIsUnavailable(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	origin, err := url.Parse(site.URL)
	if err != nil {
		t.Fatal(err)
	}
	forward := httputil.NewSingleHostReverseProxy(origin)
	var mode, submitted atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet && req.URL.Path == "/api/permissions" {
			switch mode.Load() {
			case 1:
				http.Error(w, "permission status temporarily unavailable", http.StatusServiceUnavailable)
				return
			case 2:
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"permissions":`)
				return
			}
		}
		if req.Method == http.MethodPost && req.URL.Path == "/api/actions/workflow.start" {
			submitted.Add(1)
		}
		forward.ServeHTTP(w, req)
	}))
	t.Cleanup(proxy.Close)
	t.Setenv("SIMO_BASE_URL", proxy.URL)
	i95HTTP(t, site, http.MethodPost, "/api/permissions", map[string]string{"sessionId": "main", "approval": "never", "sandbox": "workspace-write"}, 200)

	args := []string{"workflow", "start", "--plan", "对账资料汇总", "--json"}
	for _, failedLookup := range []int32{1, 2} {
		mode.Store(failedLookup)
		result := i95Command(t, args...)
		result.require(t, 4, "DENIED_NEVER")
	}
	mode.Store(0)
	// Recovered lookup refuses before POST. A failed lookup must not override the real service policy.
	i95Command(t, args...).require(t, 4, "DENIED_NEVER")
	if count := submitted.Load(); count != 2 {
		t.Fatalf("wanted server policy under two lookup failures, then local refusal: submitted=%d", count)
	}
	var workflows, receipts int
	if err := site.db.QueryRow(t.Context(), "SELECT (SELECT COUNT(*) FROM workflows), (SELECT COUNT(*) FROM approvals)").Scan(&workflows, &receipts); err != nil || workflows != 0 || receipts != 0 {
		t.Fatalf("unavailable policy lookup dispatched work or created a receipt: workflows=%d approvals=%d (%v)", workflows, receipts, err)
	}
}

func TestIntegrationI95ProjectionStartupReportsUnreadableModuleVersionWithoutReplacingHistory(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	original := i95OpenSite(t, cfg)
	const title = "恢复前的交付记录"
	created := i95Decode[struct{ Session struct{ ID string } }](t, i95HTTP(t, original, "POST", "/api/sessions", map[string]any{
		"parentId": "main", "title": title, "draft": false,
	}, 201)).Session
	if created.ID == "" {
		t.Fatal("could not persist the original session")
	}
	const saved = "批准的原始摘录 314"
	sent := i95Decode[struct{ MessageID string }](t, i95HTTP(t, original, "POST", "/api/chat", map[string]string{
		"sessionId": created.ID, "text": saved,
	}, 202))
	original.Server.Close()
	if err := original.app.Close(); err != nil {
		t.Fatal(err)
	}
	editSchemaRecord := func(statement string) {
		t.Helper()
		opened, err := sqlite.Open(cfg.DBPath)
		if err != nil {
			t.Fatalf("startup did not release the database: %v", err)
		}
		defer opened.Close()
		if err := opened.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.Exec(statement)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		var preserved string
		if err := opened.QueryRow(t.Context(), "SELECT text FROM messages WHERE id=? AND session_id=?", sent.MessageID, created.ID).Scan(&preserved); err != nil || preserved != saved {
			t.Fatalf("interrupted startup changed persisted conversation history: %q (%v)", preserved, err)
		}
	}
	editSchemaRecord(`INSERT INTO schema_migrations(module,version) VALUES('chat','unreadable-legacy-version')`)
	var records strings.Builder
	logger := slog.New(slog.NewTextHandler(&records, nil))
	runtime := serveRuntime{
		build: buildApp,
		listen: func(*http.Server) error {
			t.Error("unreadable database version reached the public listener")
			return errors.New("unexpected listen")
		},
		shutdown:            (*http.Server).Shutdown,
		subscribeInterrupts: func() (<-chan os.Signal, func()) { return nil, func() {} },
	}
	if code := serveWithRuntime([]string{"-model", "mock"}, logger, runtime); code != 1 || !strings.Contains(records.String(), "读取 chat schema 版本失败") {
		t.Fatalf("invalid recorded module version gave an imprecise startup outcome: exit=%d log=%s", code, records.String())
	}
	editSchemaRecord(`DELETE FROM schema_migrations WHERE module='chat' AND version='unreadable-legacy-version'`)
	repaired := i95OpenSite(t, cfg)
	data := i95HTTP(t, repaired, "GET", "/api/messages?sessionId="+created.ID, nil, 200)
	if !strings.Contains(string(data), saved) || !strings.Contains(string(data), sent.MessageID) {
		t.Fatalf("repair did not restore access to the original message: %s", data)
	}
}

func TestIntegrationI95ProjectionCLICardSchemaErrorLeavesConversationUnchanged(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	t.Setenv("SIMO_BASE_URL", site.URL)
	input := filepath.Join(t.TempDir(), "release-card.json")
	const fallback = "确认四月清单"
	write := func(schema string) {
		t.Helper()
		body := `{"fallbackText":"` + fallback + `","schema":` + schema + `}`
		if err := os.WriteFile(input, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	list := func() []chat.Message {
		t.Helper()
		return i95Decode[struct{ Messages []chat.Message }](t, i95HTTP(t, site, "GET", "/api/messages?sessionId=main", nil, 200)).Messages
	}
	args := []string{"chat", "send-card", "--session", "main", "--body", input, "--json"}
	write("42")
	i95Command(t, args...).require(t, 2, "CARD_SCHEMA_INVALID")
	if rows := list(); len(rows) != 0 {
		t.Fatalf("failed CLI card left incomplete conversation history: %+v", rows)
	}
	write(`{"schemaVersion":1,"title":"订单核对","meta":{"createdBy":"user"},"layout":{"kind":"rows"},` +
		`"blocks":[{"id":"summary","type":"text","props":{"text":"四月清单只有一个变更"}}]}`)
	resp := i95Command(t, args...)
	resp.require(t, 0, fallback)
	result := i95Decode[struct{ Data struct{ Card chat.Card } }](t, []byte(resp.stdout)).Data.Card
	rows := list()
	if result.ID == "" || result.SessionID != "main" || len(rows) != 1 || rows[0].ID != result.MessageID ||
		rows[0].Text != fallback || len(rows[0].Cards) != 1 || rows[0].Cards[0].ID != result.ID {
		t.Fatalf("retry did not publish exactly one card and its fallback: receipt=%+v messages=%+v", result, rows)
	}
}
