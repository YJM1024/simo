package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"simo/internal/platform/config"
	"simo/internal/platform/httpserver"
	"simo/internal/platform/sqlite"
)

func TestIntegrationI95ConfiguredStartupRepairsLegacySQLiteAndServesImportedHistory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SIMO_HOME", home)
	t.Setenv("SIMO_CONFIG", "")
	for _, key := range []string{"SIMO_ADDR", "SIMO_MODEL", "SIMO_LLM", "SIMO_LLM_MODEL", "SIMO_MODULES", "SIMO_DISABLE_MODULES"} {
		t.Setenv(key, "")
	}
	legacyPath := filepath.Join(home, "agentd.db")
	targetPath := filepath.Join(home, "active", "simo.db")
	args := []string{"-addr", "127.0.0.1:0", "-model", "mock", "-db", "active/simo.db"}
	damaged := []byte("interrupted legacy archive; keep until operator repairs it")
	if err := os.WriteFile(legacyPath, damaged, 0600); err != nil {
		t.Fatal(err)
	}

	var firstStartupLog bytes.Buffer
	buildWasCalled := false
	noService := serveRuntime{
		build: func(context.Context, config.Config, *slog.Logger) (*app, error) {
			buildWasCalled = true
			return nil, errors.New("unexpected service build on invalid archive")
		},
		listen:              func(*http.Server) error { return errors.New("invalid archive reached listener") },
		shutdown:            (*http.Server).Shutdown,
		subscribeInterrupts: func() (<-chan os.Signal, func()) { return make(chan os.Signal), func() {} },
	}
	firstCode := serveWithRuntime(args, slog.New(slog.NewTextHandler(&firstStartupLog, nil)), noService)
	if firstCode != 2 || buildWasCalled || !strings.Contains(firstStartupLog.String(), "迁移旧数据库失败") {
		t.Fatalf("startup did not stop on the damaged legacy database: code=%d build=%v log=%s", firstCode, buildWasCalled, firstStartupLog.String())
	}
	if raw, err := os.ReadFile(legacyPath); err != nil || !bytes.Equal(raw, damaged) {
		t.Fatalf("failed startup changed the operator's only archive: %q / %v", raw, err)
	}
	if _, err := os.Stat(targetPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed migration published a partial database: %v", err)
	}
	if staged, err := filepath.Glob(filepath.Join(filepath.Dir(targetPath), ".simo-db-*")); err != nil || len(staged) != 0 {
		t.Fatalf("failed startup left provisional SQLite images: %v / %v", staged, err)
	}

	// An operator replaces the damaged legacy image with a real committed DB;
	// the next normal startup must import it and serve the same receipt.
	if err := os.Remove(legacyPath); err != nil {
		t.Fatal(err)
	}
	legacy, err := sqlite.Open(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `CREATE TABLE imported_receipt(id TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO imported_receipt VALUES('REC-58', 'approved after archive repair')`)
		return err
	}); err != nil {
		_ = legacy.Close()
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	address := make(chan string, 1)
	interrupt := make(chan os.Signal, 1)
	done := make(chan int, 1)
	var repairedStartupLog bytes.Buffer
	var running *app
	runtime := serveRuntime{
		build: func(ctx context.Context, cfg config.Config, logger *slog.Logger) (*app, error) {
			if cfg.DBPath != targetPath || cfg.ModelMode != config.ModelMock {
				return nil, errors.New("repaired startup selected an unexpected database or model")
			}
			built, err := buildApp(ctx, cfg, logger)
			running = built
			return built, err
		},
		listen: func(server *http.Server) error {
			listener, err := net.Listen("tcp", server.Addr)
			if err != nil {
				return err
			}
			address <- "http://" + listener.Addr().String()
			return server.Serve(listener)
		},
		shutdown:            (*http.Server).Shutdown,
		subscribeInterrupts: func() (<-chan os.Signal, func()) { return interrupt, func() {} },
	}
	go func() {
		done <- serveWithRuntime(args, slog.New(slog.NewTextHandler(&repairedStartupLog, nil)), runtime)
	}()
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
		case <-time.After(8 * time.Second):
			t.Error("repaired service did not stop during cleanup")
		}
	})
	var base string
	select {
	case base = <-address:
	case code := <-done:
		stopped = true
		t.Fatalf("repaired archive did not reach listener startup: exit=%d log=%s", code, repairedStartupLog.String())
	case <-time.After(5 * time.Second):
		t.Fatal("repaired archive did not start the service")
	}

	client := &http.Client{Timeout: 2 * time.Second}
	defer client.CloseIdleConnections()
	deadline := time.Now().Add(5 * time.Second)
	var healthBody []byte
	for time.Now().Before(deadline) {
		response, err := client.Get(base + "/api/health")
		if err == nil {
			healthBody, _ = io.ReadAll(response.Body)
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK && bytes.Contains(healthBody, []byte(`"ready":true`)) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !bytes.Contains(healthBody, []byte(`"ready":true`)) {
		t.Fatalf("service did not report ready after the same archive was repaired: %s", healthBody)
	}
	response, err := client.Get(base + "/api/sessions")
	if err != nil {
		t.Fatal(err)
	}
	sessionsBody, readErr := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if readErr != nil || response.StatusCode != http.StatusOK || !bytes.Contains(sessionsBody, []byte(`"id":"main"`)) {
		t.Fatalf("repaired service did not expose its ready session: status=%d body=%s err=%v", response.StatusCode, sessionsBody, readErr)
	}

	// A local model setting path can fail independently of the running service.
	// The failed save must leave the obstruction intact and remove its temporary
	// file; after operator repair, the same public control must persist normally.
	selectionPath := filepath.Join(home, config.ModelSelectionFile)
	if err := os.Mkdir(selectionPath, 0700); err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPut, base+"/api/settings/model",
		strings.NewReader(`{"mode":"mock","name":"repaired-local-setting"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	failedSave, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	failedBody, _ := io.ReadAll(failedSave.Body)
	_ = failedSave.Body.Close()
	if failedSave.StatusCode != http.StatusInternalServerError || !bytes.Contains(failedBody, []byte("保存模型设置失败")) {
		t.Fatalf("blocked settings storage did not return an actionable error: status=%d body=%s", failedSave.StatusCode, failedBody)
	}
	if info, err := os.Stat(selectionPath); err != nil || !info.IsDir() {
		t.Fatalf("failed settings write replaced the operator-owned obstruction: %v", err)
	}
	if leaked, err := filepath.Glob(filepath.Join(home, ".simo-setting-*")); err != nil || len(leaked) != 0 {
		t.Fatalf("failed settings write leaked a partial temporary file: %v / %v", leaked, err)
	}
	if err := os.Remove(selectionPath); err != nil {
		t.Fatal(err)
	}
	request, err = http.NewRequestWithContext(t.Context(), http.MethodPut, base+"/api/settings/model",
		strings.NewReader(`{"mode":"mock","name":"repaired-local-setting"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	repairedSave, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	repairedBody, _ := io.ReadAll(repairedSave.Body)
	_ = repairedSave.Body.Close()
	if repairedSave.StatusCode != http.StatusOK || !bytes.Contains(repairedBody, []byte(`"restartRequired":true`)) {
		t.Fatalf("settings save did not recover after storage repair: status=%d body=%s", repairedSave.StatusCode, repairedBody)
	}
	var imported string
	if running == nil || running.db.QueryRow(t.Context(), `SELECT value FROM imported_receipt WHERE id='REC-58'`).Scan(&imported) != nil || imported != "approved after archive repair" {
		t.Fatalf("running app did not retain the repaired archive receipt: %q", imported)
	}
	if sourceValue, err := readArchiveReceiptValue(t, legacyPath); err != nil || sourceValue != imported {
		t.Fatalf("migration did not preserve the original repaired archive: %q / %v", sourceValue, err)
	}

	interrupt <- os.Interrupt
	select {
	case code := <-done:
		stopped = true
		if code != 0 {
			t.Fatalf("repaired service shutdown returned %d", code)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("repaired service did not complete graceful shutdown")
	}
	if _, err := os.Stat(targetPath + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("repaired service retained its SQLite lock: %v", err)
	}

	// Re-parse and rebuild through the same production startup path. The new
	// process must read the durable selection and the imported receipt together.
	restartedConfig, err := config.Parse(args)
	if err != nil || restartedConfig.LLM.Model != "repaired-local-setting" {
		t.Fatalf("next startup did not read the saved selection: model=%q err=%v", restartedConfig.LLM.Model, err)
	}
	restarted, err := buildApp(t.Context(), restartedConfig, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	restartedServer := httptest.NewServer(restarted.handler)
	settingsResponse, err := restartedServer.Client().Get(restartedServer.URL + "/api/settings/model")
	if err != nil {
		restartedServer.Close()
		_ = restarted.Close()
		t.Fatal(err)
	}
	settingsBody, readErr := io.ReadAll(settingsResponse.Body)
	_ = settingsResponse.Body.Close()
	restartedServer.Close()
	if err := restarted.Close(); err != nil {
		t.Fatal(err)
	}
	if readErr != nil || settingsResponse.StatusCode != http.StatusOK || !bytes.Contains(settingsBody, []byte(`"provider":"mock"`)) ||
		!bytes.Contains(settingsBody, []byte(`"restartRequired":false`)) {
		t.Fatalf("restarted composition root did not expose the persisted settings: status=%d body=%s err=%v", settingsResponse.StatusCode, settingsBody, readErr)
	}
	reopened, err := sqlite.Open(targetPath)
	if err != nil {
		t.Fatalf("a later startup could not reopen the migrated database: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationI95OperatorTokenProtectsRealSystemRoutesForNonLoopbackPeers(t *testing.T) {
	const token = "operator-http-integration-fixture"
	noTokenHome := filepath.Join(t.TempDir(), "local-only")
	t.Setenv("SIMO_CONFIG", "")
	t.Setenv("SIMO_ACCESS_TOKEN", "")
	for _, key := range []string{"SIMO_ADDR", "SIMO_MODEL", "SIMO_LLM", "SIMO_LLM_MODEL", "SIMO_MODULES", "SIMO_DISABLE_MODULES"} {
		t.Setenv(key, "")
	}
	t.Setenv("SIMO_HOME", noTokenHome)
	noTokenConfig, err := config.Parse([]string{"-addr", "127.0.0.1:0", "-model", "mock"})
	if err != nil {
		t.Fatal(err)
	}
	noTokenApp, err := buildApp(t.Context(), noTokenConfig, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := noTokenApp.registry.Start(context.Background()); err != nil {
		_ = noTokenApp.Close()
		t.Fatal(err)
	}
	noTokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "198.51.100.24:43118"
		httpserver.ProtectOperator(noTokenApp.handler, "").ServeHTTP(w, r)
	}))
	for _, path := range []struct {
		path   string
		status int
		body   string
	}{
		{"/api/health", http.StatusOK, `"ready":true`},
		{"/api/system/info", http.StatusForbidden, `"code":"local_only"`},
	} {
		response, err := noTokenServer.Client().Get(noTokenServer.URL + path.path)
		if err != nil {
			noTokenServer.Close()
			_ = noTokenApp.Close()
			t.Fatal(err)
		}
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if response.StatusCode != path.status || !bytes.Contains(body, []byte(path.body)) {
			noTokenServer.Close()
			_ = noTokenApp.Close()
			t.Fatalf("token-free service route %s = %d %s, want %d containing %s", path.path, response.StatusCode, body, path.status, path.body)
		}
	}
	noTokenServer.Close()
	// The maintenance router also enforces its own operator requirement when
	// mounted without the listener wrapper, so a remote peer still cannot read
	// local system paths through an alternate mux composition.
	directServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "198.51.100.24:43118"
		noTokenApp.handler.ServeHTTP(w, r)
	}))
	directResponse, err := directServer.Client().Get(directServer.URL + "/api/system/info")
	if err != nil {
		directServer.Close()
		_ = noTokenApp.Close()
		t.Fatal(err)
	}
	directBody, _ := io.ReadAll(directResponse.Body)
	_ = directResponse.Body.Close()
	directServer.Close()
	if directResponse.StatusCode != http.StatusForbidden || !bytes.Contains(directBody, []byte(`"code":"local_only"`)) {
		_ = noTokenApp.Close()
		t.Fatalf("system router without listener wrapper exposed local paths: status=%d body=%s", directResponse.StatusCode, directBody)
	}
	if err := noTokenApp.Close(); err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	t.Setenv("SIMO_HOME", home)
	t.Setenv("SIMO_ACCESS_TOKEN", token)
	cfg, err := config.Parse([]string{"-addr", "127.0.0.1:0", "-model", "mock"})
	if err != nil {
		t.Fatal(err)
	}
	application, err := buildApp(t.Context(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := application.registry.Start(context.Background()); err != nil {
		_ = application.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := application.Close(); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// httptest provides a real HTTP connection while this transport adapter
		// supplies an external peer address to the same production listener gate.
		r.RemoteAddr = "198.51.100.23:43117"
		httpserver.ProtectOperator(application.handler, cfg.AccessToken).ServeHTTP(w, r)
	}))
	defer server.Close()
	client := server.Client()
	defer client.CloseIdleConnections()
	origin := server.URL
	request := func(path, authorization, requestOrigin string) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		if requestOrigin != "" {
			req.Header.Set("Origin", requestOrigin)
		}
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		return response, body
	}

	probe, body := request("/api/health", "", "")
	if probe.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"ready":true`)) {
		t.Fatalf("external process supervisor could not read health: status=%d body=%s", probe.StatusCode, body)
	}
	unauthorized, body := request("/api/system/info", "", origin)
	if unauthorized.StatusCode != http.StatusUnauthorized || unauthorized.Header.Get("WWW-Authenticate") == "" ||
		!bytes.Contains(body, []byte(`"code":"operator_auth_required"`)) {
		t.Fatalf("external operator request without a credential was not rejected with a challenge: status=%d headers=%v body=%s", unauthorized.StatusCode, unauthorized.Header, body)
	}
	wrong, body := request("/api/system/info", "Bearer wrong-fixture", origin)
	if wrong.StatusCode != http.StatusUnauthorized || !bytes.Contains(body, []byte(`"code":"operator_auth_required"`)) {
		t.Fatalf("invalid bearer credential reached system information: status=%d body=%s", wrong.StatusCode, body)
	}
	wrongBasicRequest, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/api/system/info", nil)
	if err != nil {
		t.Fatal(err)
	}
	wrongBasicRequest.Header.Set("Origin", origin)
	wrongBasicRequest.SetBasicAuth("not-simo", token)
	wrongBasicResponse, err := client.Do(wrongBasicRequest)
	if err != nil {
		t.Fatal(err)
	}
	wrongBasicResponse.Body.Close()
	if wrongBasicResponse.StatusCode != http.StatusUnauthorized {
		t.Fatalf("non-operator Basic Auth user was accepted: %d", wrongBasicResponse.StatusCode)
	}
	acceptedBasic, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/api/system/info", nil)
	if err != nil {
		t.Fatal(err)
	}
	acceptedBasic.Header.Set("Origin", origin)
	acceptedBasic.SetBasicAuth("simo", token)
	acceptedResponse, err := client.Do(acceptedBasic)
	if err != nil {
		t.Fatal(err)
	}
	acceptedBody, err := io.ReadAll(acceptedResponse.Body)
	_ = acceptedResponse.Body.Close()
	if err != nil || acceptedResponse.StatusCode != http.StatusOK || !bytes.Contains(acceptedBody, []byte(`"localOnly":false`)) ||
		acceptedResponse.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("valid Basic Auth did not open the real operator route safely: status=%d body=%s err=%v", acceptedResponse.StatusCode, acceptedBody, err)
	}
	acceptedBearer, body := request("/api/system/info", "Bearer "+token, origin)
	if acceptedBearer.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"databasePath"`)) {
		t.Fatalf("valid bearer did not read current service information: status=%d body=%s", acceptedBearer.StatusCode, body)
	}
	crossSite, body := request("/api/system/info", "Bearer "+token, "https://attacker.example")
	if crossSite.StatusCode != http.StatusForbidden || !bytes.Contains(body, []byte(`"code":"origin_denied"`)) {
		t.Fatalf("credential did not remain origin-bound: status=%d body=%s", crossSite.StatusCode, body)
	}
}

func readArchiveReceiptValue(t *testing.T, path string) (string, error) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return "", err
	}
	defer db.Close()
	var value string
	err = db.QueryRowContext(t.Context(), `SELECT value FROM imported_receipt WHERE id='REC-58'`).Scan(&value)
	return value, err
}
