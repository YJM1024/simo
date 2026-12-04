package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/module"
	"simo/internal/modules/memory"
	"simo/internal/modules/tasks"
	"simo/internal/platform/config"
	"simo/internal/platform/llm"
	"simo/internal/platform/sqlite"
	"simo/internal/platform/workspace"
)

func sol95AppStorage(t *testing.T) (func(string) (*sqlite.DB, error), sqlmock.Sqlmock) {
	t.Helper()
	raw, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectPing()
	mock.ExpectBegin()
	mock.ExpectExec("CREATE TABLE IF NOT EXISTS schema_migrations").WithoutArgs().WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT OR IGNORE INTO schema_migrations").WithoutArgs().WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	calls := 0
	open := func(path string) (*sqlite.DB, error) {
		return sqlite.OpenWithConnector(path, func(driver, _ string) (*sql.DB, error) {
			calls++
			if driver != "sqlite" || calls != 1 {
				t.Errorf("unexpected storage connector call %d for driver %q", calls, driver)
			}
			return raw, nil
		})
	}
	t.Cleanup(func() {
		_ = raw.Close()
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	return open, mock
}

func sol95AppConfig(t *testing.T, enabled map[string]bool) config.Config {
	t.Helper()
	home := t.TempDir()
	return config.Config{
		Home: home, DBPath: filepath.Join(home, "unit.db"),
		WorkspaceDir: filepath.Join(home, "workspace"), ArtifactsDir: filepath.Join(home, "artifacts"),
		Addr: "127.0.0.1:0", Modules: enabled, ModelMode: config.ModelMock,
	}
}

func sol95Schema(mock sqlmock.Sqlmock, id string, version int) {
	mock.ExpectQuery("SELECT COALESCE.*FROM schema_migrations WHERE module").WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(version))
}

func TestUnitAppCompositionRejectsIncompleteStorageWorkspaceAndModuleSetup(t *testing.T) {
	for _, stage := range []string{"open", "core migration", "workspace", "unknown module", "missing dependency", "schema preflight", "module migration"} {
		t.Run(stage, func(t *testing.T) {
			cfg := sol95AppConfig(t, nil)
			fault := errors.New("storage unavailable")
			open := func(path string) (*sqlite.DB, error) {
				if path != cfg.DBPath {
					t.Errorf("opening %q, want %q", path, cfg.DBPath)
				}
				return nil, fault
			}
			var recorded bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&recorded, nil))
			want := ""
			if stage != "open" {
				var mock sqlmock.Sqlmock
				open, mock = sol95AppStorage(t)
				if stage == "core migration" {
					mock.ExpectQuery("SELECT COALESCE.*FROM schema_migrations").WithArgs("core/eventlog").WillReturnError(fault)
					want = "核心迁移失败"
				} else {
					sol95Schema(mock, "core/eventlog", 1)
					switch stage {
					case "workspace":
						cfg.Home = ""
						want = "SIMO_HOME 不能为空"
					case "unknown module":
						cfg.Modules = map[string]bool{"outside": false}
						want = `未知模块 "outside"`
					case "missing dependency":
						cfg.Modules = map[string]bool{"chat": true}
						want = "模块依赖校验失败"
					case "schema preflight":
						cfg.Modules = map[string]bool{"tasks": true}
						mock.ExpectQuery("SELECT COALESCE.*FROM schema_migrations").WithArgs("tasks").WillReturnError(fault)
						want = "读取 tasks schema 版本失败"
					case "module migration":
						cfg.Modules = map[string]bool{"tasks": true}
						sol95Schema(mock, "tasks", 13)
						mock.ExpectQuery("SELECT COALESCE.*FROM schema_migrations").WithArgs("tasks").WillReturnError(fault)
						want = "模块迁移失败"
					}
				}
				mock.ExpectClose()
			}
			got, err := buildAppWithDatabaseOpener(t.Context(), cfg, logger, llm.NewMock(), open)
			if got != nil || err == nil || (want != "" && !strings.Contains(err.Error(), want)) {
				t.Fatalf("composition %s = %v, %v", stage, got, err)
			}
			if (stage == "open" || stage == "core migration" || stage == "schema preflight" || stage == "module migration") && !errors.Is(err, fault) {
				t.Errorf("composition lost failure cause: %v", err)
			}
			if stage == "module migration" && !strings.Contains(recorded.String(), "schema 将升级") {
				t.Errorf("schema upgrade was not announced: %s", recorded.String())
			}
			if _, err := os.Stat(cfg.DBPath + ".lock"); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("failed composition leaked a lock: %v", err)
			}
		})
	}
}

func TestUnitAppCompositionRegistersOnlyConfiguredModulesAndKeepsReadinessSeparate(t *testing.T) {
	cfg := sol95AppConfig(t, map[string]bool{"tasks": true, "memory": true})
	// The application uses the provider interface. The fake never needs to stream.
	cfg.ModelMode = config.ModelReal
	open, mock := sol95AppStorage(t)
	sol95Schema(mock, "core/eventlog", 1)
	taskMigrations := (&tasks.Module{}).Migrations()
	memoryMigrations := (&memory.Module{}).Migrations()
	for range 2 {
		sol95Schema(mock, "tasks", taskMigrations[len(taskMigrations)-1].Version)
		sol95Schema(mock, "memory", memoryMigrations[len(memoryMigrations)-1].Version)
	}
	a, err := buildAppWithDatabaseOpener(t.Context(), cfg, slog.New(slog.DiscardHandler), llm.NewMock(), open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	if !reflect.DeepEqual(a.registry.IDs(), []string{"tasks", "memory"}) ||
		a.db.Path() != cfg.DBPath || a.sandbox.Home != cfg.Home {
		t.Fatalf("application modules = %v, storage = %q, workspace = %+v", a.registry.IDs(), a.db.Path(), a.sandbox)
	}
	mock.ExpectQuery("FROM tasks ORDER BY created_at ASC").WithoutArgs().WillReturnRows(sqlmock.NewRows([]string{"id"}))
	r := httptest.NewRecorder()
	a.handler.ServeHTTP(r, httptest.NewRequest("GET", "/api/tasks", nil))
	var taskPage struct{ Tasks []json.RawMessage }
	if err := json.Unmarshal(r.Body.Bytes(), &taskPage); err != nil || r.Code != 200 || taskPage.Tasks == nil || len(taskPage.Tasks) != 0 {
		t.Fatalf("configured tasks route = %d %s, parse error %v", r.Code, r.Body.String(), err)
	}
	r = httptest.NewRecorder()
	a.handler.ServeHTTP(r, httptest.NewRequest("GET", "/api/sessions", nil))
	if r.Code != http.StatusNotFound {
		t.Fatalf("disabled sessions route returned %d", r.Code)
	}
	mock.ExpectQuery("SELECT 1").WithoutArgs().WillReturnRows(sqlmock.NewRows([]string{"ok"}).AddRow(1))
	got := sol95Health(t, a, 503)
	if got.Ready || got.OK || got.Checks.DB != "ok" || len(got.Checks.Modules) != 0 || got.Error != "模块未全部启动" {
		t.Fatalf("before workers start = %+v", got)
	}
	mock.ExpectClose()
}

func TestUnitAppCompositionPreservesDemoTimingAndDispatchesRealTasksImmediately(t *testing.T) {
	for _, mode := range []struct {
		name  string
		delay time.Duration
	}{
		{config.ModelMock, 3 * time.Second},
		{config.ModelReal, 0},
	} {
		t.Run(mode.name, func(t *testing.T) {
			cfg := sol95AppConfig(t, map[string]bool{"tasks": true})
			cfg.ModelMode = mode.name
			open, mock := sol95AppStorage(t)
			sol95Schema(mock, "core/eventlog", 1)
			migrations := (&tasks.Module{}).Migrations()
			for range 2 {
				sol95Schema(mock, "tasks", migrations[len(migrations)-1].Version)
			}
			a, err := buildAppWithDatabaseOpener(t.Context(), cfg, slog.New(slog.DiscardHandler), llm.NewMock(), open)
			if err != nil {
				t.Fatal(err)
			}
			mock.ExpectClose()
			t.Cleanup(func() { _ = a.Close() })
			modules := a.registry.Modules()
			if len(modules) != 1 {
				t.Fatalf("task runtime was not configured: %v", a.registry.IDs())
			}
			worker, ok := modules[0].(*tasks.Module)
			if !ok || worker.StartDelay != mode.delay || worker.RunDelay != 5*time.Second {
				t.Fatalf("configured mode %s produced incorrect task timing: %+v", mode.name, worker)
			}
		})
	}
}

type sol95HealthPayload struct {
	OK, Ready bool
	Error     string
	Checks    struct {
		DB      string
		Modules []string
	}
}

func sol95Health(t *testing.T, a *app, status int) sol95HealthPayload {
	t.Helper()
	out := httptest.NewRecorder()
	a.handler.ServeHTTP(out, httptest.NewRequest("GET", "/api/health", nil))
	var result sol95HealthPayload
	if err := json.Unmarshal(out.Body.Bytes(), &result); err != nil || out.Code != status {
		t.Fatalf("health response = %d %s, parse error %v", out.Code, out.Body.String(), err)
	}
	return result
}

type sol95AppModule struct {
	id    string
	start func(context.Context) error
	stop  func(context.Context) error
}

func (m *sol95AppModule) ID() string                   { return m.id }
func (*sol95AppModule) DependsOn() []string            { return nil }
func (*sol95AppModule) Migrations() []module.Migration { return nil }
func (*sol95AppModule) Register(*http.ServeMux)        {}
func (m *sol95AppModule) Start(ctx context.Context) error {
	if m.start == nil {
		return nil
	}
	return m.start(ctx)
}
func (m *sol95AppModule) Stop(ctx context.Context) error {
	if m.stop == nil {
		return nil
	}
	return m.stop(ctx)
}

func TestUnitAppHealthRequiresBothReadyModulesAndHealthyStorage(t *testing.T) {
	cfg := sol95AppConfig(t, nil)
	open, mock := sol95AppStorage(t)
	sol95Schema(mock, "core/eventlog", 1)
	a, err := buildAppWithDatabaseOpener(t.Context(), cfg, slog.New(slog.DiscardHandler), llm.NewMock(), open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	if err := a.registry.Register(&sol95AppModule{id: "fixture-worker"}); err != nil {
		t.Fatal(err)
	}
	if err := a.registry.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery("SELECT 1").WithoutArgs().WillReturnRows(sqlmock.NewRows([]string{"ok"}).AddRow(1))
	ready := sol95Health(t, a, 200)
	if !ready.Ready || !ready.OK || ready.Error != "" || ready.Checks.DB != "ok" ||
		!reflect.DeepEqual(ready.Checks.Modules, []string{"fixture-worker"}) {
		t.Fatalf("healthy running app = %+v", ready)
	}
	mock.ExpectQuery("SELECT 1").WithoutArgs().WillReturnError(errors.New("disconnected"))
	down := sol95Health(t, a, 503)
	if down.Ready || down.OK || down.Checks.DB != "error" ||
		!strings.Contains(down.Error, "disconnected") || !reflect.DeepEqual(down.Checks.Modules, []string{"fixture-worker"}) {
		t.Fatalf("running app with dead storage = %+v", down)
	}
	mock.ExpectClose()
}

func sol95ServeArgs(t *testing.T) []string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("SIMO_HOME", home)
	t.Setenv("SIMO_CONFIG", "")
	t.Chdir(home)
	return []string{"-model", "mock", "-db", "unit.db", "-addr", "127.0.0.1:0"}
}

func TestUnitServeRuntimeStopsBuiltApplicationWhenModuleOrListenerFails(t *testing.T) {
	for _, stage := range []string{"build", "module", "listener"} {
		t.Run(stage, func(t *testing.T) {
			args := sol95ServeArgs(t)
			fault := errors.New("bootstrap interrupted")
			var logBuffer bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logBuffer, nil))
			var db *sqlite.DB
			if stage != "build" {
				open, mock := sol95AppStorage(t)
				var err error
				db, err = open(filepath.Join(os.Getenv("SIMO_HOME"), "unit.db"))
				if err != nil {
					t.Fatal(err)
				}
				mock.ExpectClose()
			}
			registry := module.NewRegistry()
			stops := 0
			worker := &sol95AppModule{
				id:   "running",
				stop: func(context.Context) error { stops++; return nil },
			}
			if err := registry.Register(worker); err != nil {
				t.Fatal(err)
			}
			if stage == "module" {
				if err := registry.Register(&sol95AppModule{id: "failed", start: func(context.Context) error { return fault }}); err != nil {
					t.Fatal(err)
				}
			}
			subscriptions, unsubscribes, listened := 0, 0, make(chan struct{}, 1)
			runtime := serveRuntime{
				build: func(ctx context.Context, cfg config.Config, _ *slog.Logger) (*app, error) {
					if _, ok := ctx.Deadline(); !ok || cfg.ModelMode != config.ModelMock {
						t.Errorf("startup context %v, mode %q", ctx, cfg.ModelMode)
					}
					if stage == "build" {
						return nil, fault
					}
					return &app{cfg: cfg, db: db, registry: registry, handler: http.NewServeMux(), sandbox: &workspace.Policy{}}, nil
				},
				listen: func(_ *http.Server) error {
					listened <- struct{}{}
					return fault
				},
				shutdown: func(*http.Server, context.Context) error {
					t.Error("graceful shutdown called after startup failure")
					return nil
				},
				subscribeInterrupts: func() (<-chan os.Signal, func()) {
					subscriptions++
					return nil, func() { unsubscribes++ }
				},
			}
			if code := serveWithRuntime(args, logger, runtime); code != 1 || !strings.Contains(logBuffer.String(), fault.Error()) {
				t.Fatalf("serve exit %d, logs %s", code, logBuffer.String())
			}
			wantStops, wantListen := 1, 0
			if stage == "build" {
				wantStops = 0
			}
			if stage == "listener" {
				wantListen = 1
			}
			if stops != wantStops || registry.Ready() || len(listened) != wantListen ||
				subscriptions != wantListen || unsubscribes != wantListen {
				t.Fatalf("stops=%d, listeners=%d, subscribed=%d, unsubscribed=%d", stops, len(listened), subscriptions, unsubscribes)
			}
			if _, err := os.Stat(filepath.Join(os.Getenv("SIMO_HOME"), "unit.db.lock")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("failed serve leaked its lock: %v", err)
			}
		})
	}
}

func TestUnitServeRuntimeShutsListenerDownBeforeStoppingModulesAndReleasingDatabase(t *testing.T) {
	for _, stage := range []string{"http closed", "signal", "shutdown failures"} {
		t.Run(stage, func(t *testing.T) {
			args := sol95ServeArgs(t)
			path := filepath.Join(os.Getenv("SIMO_HOME"), "unit.db")
			open, mock := sol95AppStorage(t)
			db, err := open(path)
			if err != nil {
				t.Fatal(err)
			}
			closeDB := mock.ExpectClose()
			fault := errors.New("injected shutdown failure")
			if stage == "shutdown failures" {
				closeDB.WillReturnError(fault)
			}
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))
			started, listening, stopped := false, make(chan *http.Server, 1), make(chan struct{})
			serverFinished := make(chan struct{})
			cleanup, workerStops := 0, 0
			shutdownRan := false
			registry := module.NewRegistry()
			if err := registry.Register(&sol95AppModule{
				id:    "worker",
				start: func(ctx context.Context) error { started = ctx.Err() == nil; return nil },
				stop: func(ctx context.Context) error {
					workerStops++
					if _, err := os.Stat(path + ".lock"); err != nil || !shutdownRan || ctx.Err() != nil {
						t.Errorf("stop ordering: lock=%v, HTTP shutdown=%v, context=%v", err, shutdownRan, ctx.Err())
					}
					if stage == "shutdown failures" {
						return fault
					}
					return nil
				},
			}); err != nil {
				t.Fatal(err)
			}
			signals := make(chan os.Signal, 1)
			if stage != "http closed" {
				signals <- syscall.SIGTERM
			}
			runtime := serveRuntime{
				build: func(context.Context, config.Config, *slog.Logger) (*app, error) {
					return &app{db: db, registry: registry, handler: http.NewServeMux(), sandbox: &workspace.Policy{}}, nil
				},
				listen: func(server *http.Server) error {
					defer close(serverFinished)
					listening <- server
					if stage != "http closed" {
						<-stopped
					}
					return http.ErrServerClosed
				},
				shutdown: func(server *http.Server, ctx context.Context) error {
					if other := <-listening; server != other || !started || server.Addr != "127.0.0.1:0" ||
						server.ReadHeaderTimeout <= 0 || server.IdleTimeout <= 0 || server.MaxHeaderBytes <= 0 || server.Handler == nil {
						t.Errorf("server settings = %+v, started = %t", server, started)
					}
					if _, ok := ctx.Deadline(); !ok {
						t.Error("graceful HTTP shutdown had no deadline")
					}
					shutdownRan = true
					close(stopped)
					if stage == "shutdown failures" {
						return fault
					}
					return nil
				},
				subscribeInterrupts: func() (<-chan os.Signal, func()) {
					return signals, func() { cleanup++ }
				},
			}
			exit := serveWithRuntime(args, logger, runtime)
			<-serverFinished
			if exit != 0 || cleanup != 1 || workerStops != 1 || registry.Ready() ||
				!strings.Contains(logs.String(), "已退出") {
				t.Fatalf("serve exit=%d, cleanup=%d, module stops=%d, log=%s", exit, cleanup, workerStops, logs.String())
			}
			if stage == "shutdown failures" {
				for _, warning := range []string{"HTTP 关闭时出错", "模块关闭时出错", "资源关闭时出错"} {
					if !strings.Contains(logs.String(), warning) {
						t.Errorf("shutdown did not report %q: %s", warning, logs.String())
					}
				}
			}
			if _, err := os.Stat(path + ".lock"); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("serve retained lock after shutdown: %v", err)
			}
		})
	}
}
