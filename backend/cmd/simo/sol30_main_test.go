package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"simo/internal/core/module"
	"simo/internal/platform/config"
	"simo/internal/platform/llm"
	"simo/internal/platform/sqlite"
)

func TestUnitSol30ProviderSelectionAndStartupFailure(t *testing.T) {
	mock, err := providerForConfig(config.Config{ModelMode: config.ModelMock})
	if _, ok := mock.(*llm.Mock); err != nil || !ok || mock.ModelName() != "mock-provider" {
		t.Fatalf("mock provider %T, %v", mock, err)
	}
	got, err := providerForConfig(config.Config{ModelMode: config.ModelReal, LLM: config.LLMConfig{APIKey: " "}})
	if err == nil || !strings.Contains(err.Error(), "初始化 DeepSeek provider 失败") || got != nil {
		t.Fatalf("invalid real provider %T, %v", got, err)
	}
	// An absent credential should abort composition before touching the DB path.
	dbPath := filepath.Join(t.TempDir(), "unused.db")
	app, err := buildApp(t.Context(), config.Config{ModelMode: config.ModelReal, DBPath: dbPath}, slog.New(slog.DiscardHandler))
	if err == nil || app != nil || !strings.Contains(err.Error(), "DeepSeek API key") {
		t.Fatalf("invalid provider allowed startup, app %v, error %v", app, err)
	}
	for _, path := range []string{dbPath, dbPath + ".lock"} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("provider failure changed storage path %s (%v)", path, err)
		}
	}
}

func TestUnitSol30ProviderConfigurationReachesInstrumentedTransport(t *testing.T) {
	const key = "unit-placeholder"
	cfg := config.Config{ModelMode: config.ModelReal, LLM: config.LLMConfig{
		BaseURL: " http://provider.test/v2/ ", APIKey: key, Model: " custom-model ", MaxOutputTokens: 37,
	}}
	p, err := providerForConfig(cfg)
	if _, ok := p.(*llm.DeepSeek); err != nil || !ok || p.ModelName() != "custom-model" {
		t.Fatalf("real provider %T, %v", p, err)
	}
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	called := false
	http.DefaultTransport = sol30RoundTrip(func(r *http.Request) (*http.Response, error) {
		called = true
		if r.Method != "POST" || r.URL.String() != "http://provider.test/v2/chat/completions" ||
			r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("Accept") != "text/event-stream" {
			t.Errorf("provider sent %s %s with incorrect transport headers", r.Method, r.URL)
		}
		var body struct {
			Model     string
			MaxTokens int `json:"max_tokens"`
			Stream    bool
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != "custom-model" || body.MaxTokens != 37 || !body.Stream {
			t.Errorf("provider request %#v, decode failure %v", body, err)
		}
		return &http.Response{StatusCode: 429, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("fixture quota"))}, nil
	})
	stream, err := p.Stream(t.Context(), llm.ChatRequest{})
	if !called || stream != nil || err == nil || !strings.Contains(err.Error(), "HTTP 429") {
		t.Fatalf("configured provider returned stream=%v err=%v called=%v", stream, err, called)
	}
}

type sol30AppWorker struct {
	stops int
	err   error
}

func (*sol30AppWorker) ID() string                     { return "test-worker" }
func (*sol30AppWorker) DependsOn() []string            { return nil }
func (*sol30AppWorker) Migrations() []module.Migration { return nil }
func (*sol30AppWorker) Register(*http.ServeMux)        {}
func (*sol30AppWorker) Start(context.Context) error    { return nil }
func (m *sol30AppWorker) Stop(context.Context) error {
	m.stops++
	return m.err
}

func TestUnitSol30AppClosePreservesStopFailureAndClearsRegistry(t *testing.T) {
	var nilApp *app
	empty := &app{}
	for _, a := range []*app{nilApp, empty} {
		if err := a.Stop(t.Context()); err != nil {
			t.Fatalf("stop empty app: %v", err)
		}
		if err := a.Close(); err != nil {
			t.Fatalf("close empty app: %v", err)
		}
	}

	failed := errors.New("worker flush failed")
	for _, stopFirst := range []bool{true, false} {
		registry := module.NewRegistry()
		worker := &sol30AppWorker{err: failed}
		if err := registry.Register(worker); err != nil {
			t.Fatal(err)
		}
		if err := registry.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		a := &app{registry: registry, db: new(sqlite.DB)}
		if stopFirst {
			if err := a.Stop(t.Context()); !errors.Is(err, failed) {
				t.Fatalf("stop error %v", err)
			}
		} else if err := a.Close(); !errors.Is(err, failed) {
			t.Fatalf("close error %v", err)
		}
		if err := a.Close(); err != nil || worker.stops != 1 || registry.Ready() {
			t.Fatalf("second close %v, stop calls %d, readiness %v", err, worker.stops, registry.Ready())
		}
	}
}

func TestUnitSol30MainProcess(t *testing.T) {
	const helperEnv = "SIMO_SOL30_MAIN_TEST_PROCESS"
	if os.Getenv(helperEnv) == "active" {
		boundary := slices.Index(os.Args, "--")
		if boundary < 0 || boundary+1 >= len(os.Args) {
			os.Exit(99)
		}
		os.Args = append([]string{os.Args[0]}, os.Args[boundary+1:]...)
		main()
		os.Exit(0)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, stdout, stderr string
		args                 []string
		exit                 int
	}{
		{"version", "simo m1\n", "", []string{"version"}, 0},
		{"usage", "", "simo serve", []string{"help"}, 0},
		{"unknown command", "", "未知子命令", []string{"missing-command"}, 2},
		{"unknown command JSON", "ACTION_INVALID_ARGS", "", []string{"missing-command", "--json"}, 2},
		{"action help", "", "simo CLI", []string{"task", "--help"}, 0},
		{"action validation", "ACTION_INVALID_ARGS", "", []string{"task", "list", "--json", "--pretty"}, 2},
		{"invalid serve config", "", "配置错误", []string{"serve", "-addr", "not-an-address"}, 2},
		{"invalid serve flag", "", "配置错误", []string{"-simo-sol30-invalid-flag"}, 2},
		{"occupied database lock", "", "启动失败", []string{"serve", "-addr", "127.0.0.1:0", "-model", "mock", "-db", "occupied.db"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			occupied := tc.name == "occupied database lock"
			lock := filepath.Join(home, "occupied.db.lock")
			if occupied {
				if err := os.WriteFile(lock, []byte("external owner\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, append([]string{"-test.run=^TestUnitSol30MainProcess$", "--"}, tc.args...)...)
			cmd.Dir = home
			cmd.Env = append(os.Environ(), helperEnv+"=active", "SIMO_HOME="+home, "SIMO_CONFIG=", "SIMO_API_KEY=", "DEEPSEEK_API_KEY=")
			var out, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &stderr
			err := cmd.Run()
			exit := 0
			if err != nil {
				var childErr *exec.ExitError
				if !errors.As(err, &childErr) {
					t.Fatal(err)
				}
				exit = childErr.ExitCode()
			}
			if exit != tc.exit || !sol30ContainsOrEmpty(out.String(), tc.stdout) || !sol30ContainsOrEmpty(stderr.String(), tc.stderr) {
				t.Fatalf("main %v returned %d stdout %q stderr %q", tc.args, exit, out.String(), stderr.String())
			}
			if tc.name == "unknown command JSON" {
				sol30CLIError(t, exit, out.String(), 2, "ACTION_INVALID_ARGS", "missing-command")
			}
			if occupied {
				if !strings.Contains(stderr.String(), "数据库已被另一个 simo 实例占用") {
					t.Fatalf("startup did not explain occupied lock: %s", stderr.String())
				}
				if _, err := os.Stat(filepath.Join(home, "occupied.db")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("preflight created a database: %v", err)
				}
				if got, err := os.ReadFile(lock); err != nil || string(got) != "external owner\n" {
					t.Fatalf("preflight modified occupied lock: %q (%v)", got, err)
				}
			}
		})
	}
}

func sol30ContainsOrEmpty(got, expected string) bool {
	if expected == "" {
		return got == ""
	}
	return strings.Contains(got, expected)
}
