package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"simo/internal/platform/config"
	platformlog "simo/internal/platform/log"
	"simo/internal/platform/sqlite"
)

func TestIntegrationConfiguredServiceMigratesLiveLegacyWALAndReleasesDatabase(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SIMO_HOME", dir)
	homeConfig := filepath.Join(dir, "config.local.json")
	userConfig := filepath.Join(dir, "explicit.json")
	if err := os.WriteFile(homeConfig, []byte(`{
		"addr":"127.0.0.1:8787", "modelMode":" real ", "model":"archive-model", "llm":"deepseek",
		"modules":{"tasks":false}, "provider":"deepseek", "debug":true,"accessLog":false,
		"baseURL":"http://127.0.0.1:1/v1", "apiKey":"unused-local-fixture", "maxOutputTokens":128,
		"reasoning":{"default":"low", "byRole":{" reviewer ":" high "}},
		"tools":{"chrome":"file-chrome", "python":"file-python", "scripts":"file-scripts"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userConfig, []byte(`{"llm":"mock","model":"explicit-model","maxOutputTokens":256}`), 0600); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		"SIMO_CONFIG": userConfig, "SIMO_ADDR": "127.0.0.1:8788", "SIMO_MODEL": "real", "SIMO_LLM": "mock",
		"SIMO_LLM_MODEL": "environment-model", "SIMO_DEBUG": "false", "SIMO_ACCESS_LOG": "true", "SIMO_PROVIDER": "deepseek",
		"SIMO_BASE_URL": "http://127.0.0.1:1/v1", "SIMO_API_KEY": "unused-env-fixture", "SIMO_MAX_OUTPUT_TOKENS": "512",
		"SIMO_CHROME": "env-chrome", "SIMO_PYTHON": "env-python", "SIMO_SCRIPTS": "env-scripts", "SIMO_REASONING_DEFAULT": "high",
		"SIMO_MODULES": "sessions,chat", "SIMO_DISABLE_MODULES": "memory",
	} {
		t.Setenv(name, value)
	}
	legacy, err := sqlite.Open(filepath.Join(dir, "agentd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = legacy.Close() })
	if err := legacy.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`CREATE TABLE migrated_receipt (label TEXT PRIMARY KEY, value INTEGER)`); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO migrated_receipt VALUES ('winter-record', 451)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(dir, "agentd.db-wal")); err != nil || info.Size() == 0 {
		t.Fatalf("legacy write did not retain a WAL: %v / %v", info, err)
	}
	address := make(chan string, 1)
	interrupt := make(chan os.Signal, 1)
	done := make(chan int, 1)
	stopped := false
	t.Cleanup(func() {
		if stopped {
			return
		}
		select {
		case interrupt <- os.Interrupt:
		default:
		}
		select {
		case <-done:
		case <-time.After(6 * time.Second):
			t.Error("configured application did not shut down")
		}
	})
	var application *app
	runtime := serveRuntime{
		build: func(ctx context.Context, cfg config.Config, logger *slog.Logger) (*app, error) {
			if cfg.Addr != "127.0.0.1:0" || cfg.ModelMode != "mock" || cfg.LLM.Model != "flag-model" || cfg.LLM.MaxOutputTokens != 512 ||
				!cfg.Debug || !cfg.AccessLog || cfg.Tools.Chrome != "env-chrome" || cfg.Tools.Python != "env-python" ||
				cfg.Tools.Scripts != "env-scripts" || cfg.LLM.ReasoningDefault != "high" || cfg.LLM.ReasoningByRole["reviewer"] != "high" ||
				!cfg.Modules["tasks"] || cfg.Modules["memory"] {
				t.Errorf("startup used unexpected config: addr=%q modules=%v model=%q", cfg.Addr, cfg.Modules, cfg.LLM.Model)
				return nil, fmt.Errorf("failed to apply startup configuration")
			}
			a, err := buildApp(ctx, cfg, logger)
			application = a
			return a, err
		},
		listen: func(server *http.Server) error {
			l, err := net.Listen("tcp", server.Addr)
			if err != nil {
				return err
			}
			address <- "http://" + l.Addr().String()
			return server.Serve(l)
		},
		shutdown:            (*http.Server).Shutdown,
		subscribeInterrupts: func() (<-chan os.Signal, func()) { return interrupt, func() {} },
	}
	go func() {
		done <- serveWithRuntime([]string{"-addr", "127.0.0.1:0", "-db", "simo.db", "-model", "mock", "-llm-model", "flag-model", "-debug",
			"-enable-modules", "sessions,chat,tasks,memory", "-disable-modules", "memory"}, platformlog.Discard(), runtime)
	}()
	var base string
	select {
	case base = <-address:
	case exit := <-done:
		stopped = true
		t.Fatalf("startup finished before listening: %d", exit)
	case <-time.After(5 * time.Second):
		t.Fatal("startup did not bind the configured listener")
	}
	get := func(path string, status int) (http.Header, []byte) {
		t.Helper()
		client := &http.Client{Timeout: 3 * time.Second}
		reply, err := client.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer reply.Body.Close()
		body, err := io.ReadAll(reply.Body)
		if err != nil || reply.StatusCode != status {
			t.Fatalf("GET %s status=%d body=%s err=%v", path, reply.StatusCode, body, err)
		}
		return reply.Header, body
	}
	_, raw := get("/api/health", 200)
	health := i95Decode[struct{ Ready bool }](t, raw)
	if !health.Ready {
		t.Fatalf("healthy listener lacks module readiness: %s", raw)
	}
	_, raw = get("/api/sessions", 200)
	if !strings.Contains(string(raw), `"id":"main"`) {
		t.Fatalf("startup failed to provision main session: %s", raw)
	}
	if headers, raw := get("/workspace/session", 200); !strings.Contains(headers.Get("Content-Type"), "text/html") || !strings.Contains(string(raw), "<html") {
		t.Fatalf("embedded application was not served on client route: %v", headers)
	}
	get("/api/nonexistent", 404)
	var number int
	if err := application.db.QueryRow(t.Context(), `SELECT value FROM migrated_receipt WHERE label = 'winter-record'`).Scan(&number); err != nil || number != 451 {
		t.Fatalf("new DB missed the live WAL record: %d / %v", number, err)
	}
	for _, name := range []string{"workspace", "artifacts", "tmp", "logs"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || !info.IsDir() {
			t.Fatalf("startup did not initialize %s: %v", name, err)
		}
	}
	interrupt <- os.Interrupt
	select {
	case exit := <-done:
		stopped = true
		if exit != 0 {
			t.Fatalf("graceful stop returned %d", exit)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("interrupt did not close the application")
	}
	if _, err := os.Stat(filepath.Join(dir, "simo.db.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("database lock after service exit = %v", err)
	}
	fresh, err := sqlite.Open(filepath.Join(dir, "simo.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if err := fresh.QueryRow(t.Context(), `SELECT value FROM migrated_receipt WHERE label='winter-record'`).Scan(&number); err != nil || number != 451 {
		t.Fatalf("database reopen lost the migrated record: %d / %v", number, err)
	}
}

func TestIntegrationSecondConfiguredServiceOnBusyAddressReleasesOnlyItsResources(t *testing.T) {
	existing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "first service remains live")
	}))
	t.Cleanup(existing.Close)
	cfg := i95IsolatedConfig(t)
	var recorded strings.Builder
	logger := slog.New(slog.NewTextHandler(&recorded, nil))
	runtime := serveRuntime{
		build: buildApp, listen: (*http.Server).ListenAndServe, shutdown: (*http.Server).Shutdown,
		subscribeInterrupts: func() (<-chan os.Signal, func()) { return nil, func() {} },
	}
	code := serveWithRuntime([]string{"-model", "mock", "-addr", existing.Listener.Addr().String()}, logger, runtime)
	if code != 1 || !strings.Contains(recorded.String(), "HTTP 服务异常") {
		t.Fatalf("address collision did not report a failed startup: %d / %s", code, &recorded)
	}
	reply, err := existing.Client().Get(existing.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, readErr := io.ReadAll(reply.Body)
	reply.Body.Close()
	if readErr != nil || reply.StatusCode != 200 || string(body) != "first service remains live" {
		t.Fatalf("existing service response after collision = %q / %v", body, readErr)
	}
	reopen, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("failed service left its DB locked: %v", err)
	}
	defer reopen.Close()
	var title string
	if err := reopen.QueryRow(t.Context(), "SELECT title FROM sessions WHERE id='main'").Scan(&title); err != nil || title == "" {
		t.Fatalf("application failed to persist its initialized database: %q / %v", title, err)
	}
}

func TestIntegrationSecondApplicationCannotTakeActiveDatabaseAndCanStartAfterRelease(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	first := i95OpenSite(t, cfg)
	existing := i95Decode[struct {
		Session struct{ ID, Title string }
	}](t, i95HTTP(t, first, "POST", "/api/sessions", map[string]any{"title": "已登记的交割凭证", "draft": false}, 201)).Session
	if existing.ID == "" {
		t.Fatal("first application did not persist its database record")
	}
	const retainedText = "这是已经存档的交割索引"
	i95HTTP(t, first, "POST", "/api/chat", map[string]string{"sessionId": existing.ID, "text": retainedText}, 202)
	var output strings.Builder
	runtime := serveRuntime{
		build: buildApp,
		listen: func(*http.Server) error {
			t.Error("another application reached the listener while the original DB owner was active")
			return errors.New("unexpected listener")
		},
		shutdown:            (*http.Server).Shutdown,
		subscribeInterrupts: func() (<-chan os.Signal, func()) { return nil, func() {} },
	}
	if exit := serveWithRuntime([]string{"-addr", "127.0.0.1:0", "-model", "mock"}, slog.New(slog.NewTextHandler(&output, nil)), runtime); exit != 1 ||
		!strings.Contains(output.String(), sqlite.ErrLocked.Error()) {
		t.Fatalf("second entrypoint returned %d / %s", exit, &output)
	}
	health := i95Decode[struct{ Ready bool }](t, i95HTTP(t, first, "GET", "/api/health", nil, 200))
	if !health.Ready {
		t.Fatal("failed startup disrupted the first live owner")
	}
	first.Server.Close()
	if err := first.app.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := i95OpenSite(t, cfg)
	if data := i95HTTP(t, reopened, "GET", "/api/sessions", nil, 200); !strings.Contains(string(data), existing.ID) || !strings.Contains(string(data), existing.Title) {
		t.Fatalf("the next owner did not read the original session after lock release: %s", data)
	}
	if data := i95HTTP(t, reopened, "GET", "/api/messages?sessionId="+existing.ID, nil, 200); !strings.Contains(string(data), retainedText) {
		t.Fatalf("the next owner did not read the committed conversation: %s", data)
	}
}

func TestIntegrationConfiguredServiceRejectsNewerDatabaseAndPreservesCommittedRows(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	db, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("CREATE TABLE future_version_receipt (status TEXT)"); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO future_version_receipt VALUES ('retained')"); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO schema_migrations (module, version) VALUES ('sessions',9000)`)
		return err
	}); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	var recorded strings.Builder
	logger := slog.New(slog.NewTextHandler(&recorded, nil))
	runtime := serveRuntime{
		build: buildApp,
		listen: func(*http.Server) error {
			t.Error("a newer incompatible database reached the HTTP startup")
			return errors.New("unexpected listen")
		},
		shutdown:            (*http.Server).Shutdown,
		subscribeInterrupts: func() (<-chan os.Signal, func()) { return nil, func() {} },
	}
	if code := serveWithRuntime([]string{"-model", "mock"}, logger, runtime); code != 1 ||
		!strings.Contains(recorded.String(), "模块迁移失败") || !strings.Contains(recorded.String(), "9000") {
		t.Fatalf("newer schema startup = %d / %s", code, &recorded)
	}
	reopen, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("incompatible startup retained the live database owner lock: %v", err)
	}
	defer reopen.Close()
	var value string
	if err := reopen.QueryRow(t.Context(), "SELECT status FROM future_version_receipt").Scan(&value); err != nil || value != "retained" {
		t.Fatalf("newer data changed under unsuccessful startup: %q / %v", value, err)
	}
	if version, err := reopen.CurrentVersion(t.Context(), "sessions"); err != nil || version != 9000 {
		t.Fatalf("newer schema marker changed: %d / %v", version, err)
	}
}

func TestIntegrationMisconfiguredServiceDoesNotClaimNetworkOrLeaveStorageLocked(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		code int
		want string
	}{
		{"invalid address", []string{"-addr", "127.0.0.1:70000"}, 2, "addr 端口非法"},
		{"unknown flag", []string{"-missing-serve-option"}, 2, "参数错误"},
		{"directory assigned to explicit config", nil, 2, "读取"},
		{"invalid local config", nil, 2, "解析"},
		{"blocked database parent", []string{"-db", "reserved/testing.db"}, 2, "创建目录"},
		{"unknown module", []string{"-enable-modules", "sessions,unknown-addon"}, 1, "未知模块"},
		{"missing chat dependency", []string{"-enable-modules", "chat"}, 1, "模块依赖校验失败"},
	} {
		t.Run(test.name, func(t *testing.T) {
			base := t.TempDir()
			t.Setenv("SIMO_HOME", base)
			t.Setenv("SIMO_CONFIG", "")
			t.Setenv("SIMO_ADDR", "")
			t.Setenv("SIMO_DISABLE_MODULES", "")
			reserved := filepath.Join(base, "reserved")
			switch test.name {
			case "directory assigned to explicit config":
				t.Setenv("SIMO_CONFIG", base)
			case "invalid local config":
				if err := os.WriteFile(filepath.Join(base, "config.local.json"), []byte(`{"modelMode": `), 0600); err != nil {
					t.Fatal(err)
				}
			case "blocked database parent":
				if err := os.WriteFile(reserved, []byte("user-owned file"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			baseArgs := []string{"-model", "mock", "-addr", "127.0.0.1:0"}
			var recorded strings.Builder
			logger := slog.New(slog.NewTextHandler(&recorded, nil))
			runtime := serveRuntime{
				build: buildApp,
				listen: func(*http.Server) error {
					t.Error("misconfiguration reached the network listener")
					return errors.New("unexpected listen")
				},
				shutdown:            (*http.Server).Shutdown,
				subscribeInterrupts: func() (<-chan os.Signal, func()) { return nil, func() {} },
			}
			if code := serveWithRuntime(append(baseArgs, test.args...), logger, runtime); code != test.code || !strings.Contains(recorded.String(), test.want) {
				t.Fatalf("startup returned %d / %s, want %d and %q", code, &recorded, test.code, test.want)
			}
			dbPath := filepath.Join(base, "simo.db")
			if test.code == 2 {
				if _, err := os.Stat(dbPath); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("invalid settings provisioned a database: %v", err)
				}
			} else {
				db, err := sqlite.Open(dbPath)
				if err != nil {
					t.Fatalf("failed module assembly retained its DB lock: %v", err)
				}
				defer db.Close()
				for _, module := range []string{"sessions", "chat"} {
					if version, err := db.CurrentVersion(t.Context(), module); err != nil || version != 0 {
						t.Fatalf("invalid module set installed %s migrations: %d / %v", module, version, err)
					}
				}
			}
			if test.name == "blocked database parent" {
				if contents, err := os.ReadFile(reserved); err != nil || string(contents) != "user-owned file" {
					t.Fatalf("startup overwrote an existing non-directory: %q / %v", contents, err)
				}
			}
		})
	}
}

func TestIntegrationReadinessReportsActualRegistryAndDatabaseLifecycle(t *testing.T) {
	cfg := i95IsolatedConfig(t, "-enable-modules", "sessions,chat,tasks,memory")
	application, err := buildApp(t.Context(), cfg, platformlog.Discard())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Close() })
	server := httptest.NewServer(application.handler)
	t.Cleanup(server.Close)
	site := i95LiveSite{app: application, Server: server}
	type readiness struct {
		Ready  bool
		Error  string
		Checks struct {
			DB      string
			Modules []string
		}
	}
	status := func(httpStatus int) readiness {
		t.Helper()
		return i95Decode[readiness](t, i95HTTP(t, site, "GET", "/api/health", nil, httpStatus))
	}
	if before := status(503); before.Ready || before.Checks.DB != "ok" || len(before.Checks.Modules) != 0 || !strings.Contains(before.Error, "模块未全部启动") {
		t.Fatalf("pre-start readiness = %+v", before)
	}
	if err := application.registry.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if ready := status(200); !ready.Ready || ready.Checks.DB != "ok" || len(ready.Checks.Modules) != 4 || ready.Error != "" {
		t.Fatalf("started readiness = %+v", ready)
	}
	if err := application.Close(); err != nil {
		t.Fatal(err)
	}
	if closed := status(503); closed.Ready || closed.Checks.DB != "error" || len(closed.Checks.Modules) != 0 || !strings.Contains(closed.Error, "数据库不可用") {
		t.Fatalf("closed readiness = %+v", closed)
	}
}

type i95LogCapture struct {
	mu   sync.Mutex
	text strings.Builder
}

func (log *i95LogCapture) Write(p []byte) (int, error) {
	log.mu.Lock()
	defer log.mu.Unlock()
	return log.text.Write(p)
}

func (log *i95LogCapture) snapshot() string {
	log.mu.Lock()
	defer log.mu.Unlock()
	return log.text.String()
}

func TestIntegrationAccessLoggingRedactsRequestsAndPreservesLiveSocket(t *testing.T) {
	cfg := i95IsolatedConfig(t, "-access-log=true")
	var log i95LogCapture
	application, err := buildApp(t.Context(), cfg, slog.New(slog.NewJSONHandler(&log, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Close() })
	if err := application.registry.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(application.handler)
	t.Cleanup(server.Close)
	site := i95LiveSite{app: application, Server: server}

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(site.URL, "http")+"/api/ws?sessionId=main&since=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	var welcome struct{ Type string }
	if err := wsjson.Read(ctx, conn, &welcome); err != nil || welcome.Type != "hello" {
		t.Fatalf("WebSocket with access logging = %+v / %v", welcome, err)
	}

	const queryMarker = "must-not-log-freeform-query"
	const headerMarker = "must-not-log-auth-header"
	request, err := http.NewRequestWithContext(ctx, "GET", site.URL+"/api/sessions/main/tasks?status=done&limit=5&token="+queryMarker, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-Session-Id", "ops+review")
	request.Header.Set("Authorization", "Bearer "+headerMarker)
	response, err := site.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if _, err := io.Copy(io.Discard, response.Body); err != nil || response.StatusCode != 200 {
		t.Fatalf("logged task request status = %d / %v", response.StatusCode, err)
	}
	const userText = "请确认月末审核已安排"
	reply := i95Decode[struct{ MessageID string }](t, i95HTTP(t, site, "POST", "/api/chat", map[string]string{"sessionId": "main", "text": userText}, 202))
	if reply.MessageID == "" {
		t.Fatal("chat did not return a user message identity")
	}
	sawCreated := false
	for {
		var frame struct {
			Type string
			Data struct{ ID, SessionID string }
		}
		if err := wsjson.Read(ctx, conn, &frame); err != nil {
			t.Fatal(err)
		}
		if frame.Type == "message.created" && frame.Data.ID == reply.MessageID && frame.Data.SessionID == "main" {
			sawCreated = true
		}
		if frame.Type == "reply.done" && frame.Data.SessionID == "main" {
			if !sawCreated || frame.Data.ID == "" {
				t.Fatalf("stream missed the admitted turn: %+v", frame)
			}
			break
		}
	}
	i95Await(t, "access audit for both real HTTP requests", func() bool {
		logs := log.snapshot()
		return strings.Contains(logs, `"path":"/api/sessions/main/tasks","status":200`) &&
			strings.Contains(logs, `"path":"/api/chat","status":202`)
	})
	logs := log.snapshot()
	if !strings.Contains(logs, `"session_id":"ops_review","query":"status=done&limit=5"`) ||
		strings.Contains(logs, queryMarker) || strings.Contains(logs, headerMarker) ||
		strings.Contains(logs, userText) || strings.Contains(logs, `"path":"/api/ws"`) {
		t.Fatalf("access audit exposed request content or dropped allowed metadata: %s", logs)
	}
}

func TestIntegrationSocketProtocolMismatchLeavesConversationAvailableAfterReconnect(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	address := "ws" + strings.TrimPrefix(site.URL, "http") + "/api/ws"
	connect := func() *websocket.Conn {
		t.Helper()
		socket, _, err := websocket.Dial(ctx, address, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = socket.CloseNow() })
		var hello struct{ Type string }
		if err := wsjson.Read(ctx, socket, &hello); err != nil || hello.Type != "hello" {
			t.Fatalf("socket handshake = %+v / %v", hello, err)
		}
		return socket
	}
	first := connect()
	binary := []byte(`{"type":"chat","data":{"text":"仅二进制的无效消息","sessionId":"main"}}`)
	if err := first.Write(ctx, websocket.MessageBinary, binary); err != nil {
		t.Fatal(err)
	}
	if _, _, err := first.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatalf("unsupported binary input did not close its own socket: %v", err)
	}
	second := connect()
	if err := second.Write(ctx, websocket.MessageText, []byte("{")); err != nil {
		t.Fatal(err)
	}
	type wireMessage struct {
		Type string
		Data struct{ Code, SessionID string }
	}
	var response wireMessage
	if err := wsjson.Read(ctx, second, &response); err != nil || response.Type != "error" || response.Data.Code != "bad_request" {
		t.Fatalf("malformed client frame response = %+v / %v", response, err)
	}
	const userText = "重新连接后的有效凭证请求"
	if err := wsjson.Write(ctx, second, map[string]any{"type": "chat", "data": map[string]string{"sessionId": "main", "text": userText}}); err != nil {
		t.Fatal(err)
	}
	for {
		var event wireMessage
		if err := wsjson.Read(ctx, second, &event); err != nil {
			t.Fatal(err)
		}
		if event.Type == "reply.done" && event.Data.SessionID == "main" {
			break
		}
	}
	var count int
	if err := site.db.QueryRow(t.Context(), "SELECT count(*) FROM messages WHERE session_id='main' AND role='user' AND text=?", userText).Scan(&count); err != nil || count != 1 {
		t.Fatalf("reconnected client failed to persist its permitted request: %d / %v", count, err)
	}
	if data := i95HTTP(t, site, "GET", "/api/messages?sessionId=main", nil, 200); strings.Contains(string(data), "仅二进制的无效消息") {
		t.Fatalf("first connection stored an unsupported frame: %s", data)
	}
}

func TestIntegrationServiceShutdownDeadlineStillPreservesCommittedData(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	address := make(chan string, 1)
	interrupt := make(chan os.Signal, 1)
	unsubscribed := make(chan struct{})
	shutdownError := make(chan error, 1)
	exit := make(chan int, 1)
	var logs i95LogCapture
	runtime := serveRuntime{
		build: buildApp,
		listen: func(server *http.Server) error {
			listener, err := net.Listen("tcp", server.Addr)
			if err != nil {
				return err
			}
			address <- "http://" + listener.Addr().String()
			return server.Serve(listener)
		},
		shutdown: func(server *http.Server, runCtx context.Context) error {
			// Use the actual HTTP shutdown on the pending connection with a shorter clock budget.
			ctx, cancel := context.WithTimeout(runCtx, 150*time.Millisecond)
			defer cancel()
			err := server.Shutdown(ctx)
			shutdownError <- err
			return err
		},
		subscribeInterrupts: func() (<-chan os.Signal, func()) { return interrupt, func() { close(unsubscribed) } },
	}
	go func() {
		exit <- serveWithRuntime([]string{"-model", "mock", "-addr", "127.0.0.1:0"}, slog.New(slog.NewTextHandler(&logs, nil)), runtime)
	}()
	var base string
	select {
	case base = <-address:
	case code := <-exit:
		t.Fatalf("configured service exited before listening: %d", code)
	case <-time.After(8 * time.Second):
		t.Fatal("configured service did not open its actual listener")
	}
	defer func() {
		select {
		case interrupt <- os.Interrupt:
		default:
		}
	}()
	client := &http.Client{Timeout: 5 * time.Second}
	created, err := client.Post(base+"/api/sessions", "application/json", strings.NewReader(`{"title":"关停前已确认的凭证","draft":false}`))
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct{ Session struct{ ID string } }
	decodeErr := json.NewDecoder(created.Body).Decode(&envelope)
	_ = created.Body.Close()
	if created.StatusCode != http.StatusCreated || decodeErr != nil || envelope.Session.ID == "" {
		t.Fatalf("real session was not accepted before shutdown: %d / %+v / %v", created.StatusCode, envelope, decodeErr)
	}
	socketCtx, cancelSocket := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancelSocket()
	socket, _, err := websocket.Dial(socketCtx, "ws"+strings.TrimPrefix(base, "http")+"/api/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.CloseNow()
	var hello struct{ Type string }
	if err := wsjson.Read(socketCtx, socket, &hello); err != nil || hello.Type != "hello" {
		t.Fatalf("real websocket did not complete its handshake: %+v (%v)", hello, err)
	}
	host := strings.TrimPrefix(base, "http://")
	unfinished, err := net.DialTimeout("tcp", host, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer unfinished.Close()
	if err := unfinished.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	contentLength := len(`{"sessionId":"` + envelope.Session.ID + `","text":"客户尚未提交的正文"}`)
	if _, err := fmt.Fprintf(unfinished, "POST /api/chat HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nExpect: 100-continue\r\nContent-Length: %d\r\n\r\n",
		host, contentLength); err != nil {
		t.Fatal(err)
	}
	var reader = bufio.NewReader(unfinished)
	continued, err := http.ReadResponse(reader, &http.Request{Method: http.MethodPost})
	if err != nil {
		t.Fatalf("service did not acknowledge the unfinished body: %v", err)
	}
	_ = continued.Body.Close()
	if continued.StatusCode != http.StatusContinue {
		t.Fatalf("expected the service to begin reading the outstanding body: %s", continued.Status)
	}
	interrupt <- os.Interrupt
	select {
	case err := <-shutdownError:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("actual HTTP shutdown finished without its active client or timeout: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("HTTP shutdown did not acknowledge its deadline")
	}
	select {
	case code := <-exit:
		if code != 0 || !strings.Contains(logs.snapshot(), "HTTP 关闭时出错") {
			t.Fatalf("shutdown failed to settle the application: %d / %s", code, logs.snapshot())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("application did not release after the listener reached its deadline: %s", logs.snapshot())
	}
	select {
	case <-unsubscribed:
	default:
		t.Fatal("application did not release its interrupt subscription")
	}
	if err := unfinished.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.ReadByte(); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("service did not close the unfinished HTTP connection: %v", err)
	}
	readCtx, cancelRead := context.WithTimeout(socketCtx, 2*time.Second)
	defer cancelRead()
	if _, _, err := socket.Read(readCtx); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("service did not close the upgraded websocket: %v", err)
	}
	reopened, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("application left its database locked after the HTTP deadline: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	var title string
	var messages int
	if err := reopened.QueryRow(t.Context(), `SELECT title,(SELECT count(*) FROM messages WHERE session_id=sessions.id AND role='user')
		FROM sessions WHERE id=?`, envelope.Session.ID).Scan(&title, &messages); err != nil || title != "关停前已确认的凭证" || messages != 0 {
		t.Fatalf("HTTP deadline changed committed data or admitted the pending request: %q / %d / %v", title, messages, err)
	}
}
