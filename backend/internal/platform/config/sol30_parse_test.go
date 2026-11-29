package config

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Parse can inspect the environment and perform a writable-directory check. Each
// test owns its current directory and home and uses a non-migrating database name.
func sol30ConfigEnv(t *testing.T) string {
	t.Helper()
	for _, key := range []string{
		"SIMO_HOME", "SIMO_CONFIG", "SIMO_ADDR", "SIMO_MODEL", "SIMO_LLM_MODEL", "SIMO_LLM",
		"SIMO_DEBUG", "SIMO_ACCESS_LOG", "SIMO_PROVIDER", "SIMO_BASE_URL", "DEEPSEEK_BASE_URL",
		"SIMO_API_KEY", "DEEPSEEK_API_KEY", "SIMO_MAX_OUTPUT_TOKENS", "SIMO_CHROME", "SIMO_PYTHON",
		"SIMO_SCRIPTS", "SIMO_REASONING_DEFAULT", "SIMO_MODULES", "SIMO_DISABLE_MODULES",
	} {
		t.Setenv(key, "")
	}
	t.Chdir(t.TempDir())
	home := t.TempDir()
	t.Setenv("SIMO_HOME", home)
	return home
}

func sol30WriteConfig(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestUnitSol30ConfigParsePrecedenceAndDerivedPaths(t *testing.T) {
	home := sol30ConfigEnv(t)
	sol30WriteConfig(t, filepath.Join(home, "config.local.json"), `{
		"addr":" 127.0.0.1:1900 ", "model":" legacy-model ", "modules":{" memory ":false},
		"debug":true, "accessLog":false, "provider":" legacy-provider ",
		"baseURL":" https://legacy.example ", "apiKey":" fixture-file-key ",
		"maxOutputTokens":123, "tools":{"chrome":" file-chrome ","python":" file-python ","scripts":" file-scripts "},
		"reasoning":{"default":" low ","byRole":{" expert ":" medium "}}
	}`)
	sol30WriteConfig(t, "config.local.json", `{"addr":"127.0.0.1:2000","provider":"cwd-provider","reasoning":{"byRole":{"reviewer":"low"}}}`)
	explicit := filepath.Join(t.TempDir(), "override.json")
	sol30WriteConfig(t, explicit, `{"provider":"explicit-provider","reasoning":{"default":"medium"},"modelMode":"real"}`)
	t.Setenv("SIMO_CONFIG", explicit)
	t.Setenv("SIMO_ADDR", " 127.0.0.1:3000 ")
	t.Setenv("SIMO_MODEL", "real")
	t.Setenv("SIMO_LLM", " mock ")
	t.Setenv("SIMO_LLM_MODEL", " env-model ")
	t.Setenv("SIMO_BASE_URL", " https://preferred.example ")
	t.Setenv("DEEPSEEK_BASE_URL", "https://fallback.example")
	t.Setenv("SIMO_API_KEY", " fixture-preferred-key ")
	t.Setenv("DEEPSEEK_API_KEY", "fixture-fallback-key")
	t.Setenv("SIMO_DEBUG", " yes ")
	t.Setenv("SIMO_ACCESS_LOG", " TRUE ")
	t.Setenv("SIMO_MAX_OUTPUT_TOKENS", " 234 ")
	t.Setenv("SIMO_CHROME", " env-chrome ")
	t.Setenv("SIMO_PYTHON", " env-python ")
	t.Setenv("SIMO_SCRIPTS", " env-scripts ")
	t.Setenv("SIMO_REASONING_DEFAULT", " high ")
	t.Setenv("SIMO_MODULES", " chat, , memory ")
	t.Setenv("SIMO_DISABLE_MODULES", "memory")
	cfg, err := Parse([]string{
		"-addr", "[::1]:0", "-db", "private/app.sqlite", "-llm-model", " flag-model ",
		"-debug=false", "-access-log=false", "-enable-modules=tasks,memory,", "-disable-modules=memory",
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != "[::1]:0" || cfg.Debug || cfg.AccessLog || cfg.ModelMode != ModelMock || cfg.LLM.Model != "flag-model" {
		t.Fatalf("unexpected command-line settings: addr=%q debug=%v access=%v mode=%q model=%q", cfg.Addr, cfg.Debug, cfg.AccessLog, cfg.ModelMode, cfg.LLM.Model)
	}
	if want := (map[string]bool{"tasks": true, "memory": false}); !maps.Equal(cfg.Modules, want) {
		t.Errorf("modules = %v, want %v", cfg.Modules, want)
	}
	if cfg.LLM.Provider != "explicit-provider" || cfg.LLM.BaseURL != "https://preferred.example" || cfg.LLM.APIKey != "fixture-preferred-key" || cfg.LLM.MaxOutputTokens != 234 {
		t.Error("file and environment precedence selected wrong provider, endpoint, credentials, or token limit")
	}
	if cfg.LLM.ReasoningDefault != "high" || cfg.LLM.ReasoningByRole["expert"] != "medium" || cfg.LLM.ReasoningByRole["reviewer"] != "low" || cfg.LLM.ReasoningByRole["summarizer"] != "low" {
		t.Errorf("merged reasoning settings = %q, %v", cfg.LLM.ReasoningDefault, cfg.LLM.ReasoningByRole)
	}
	if cfg.Tools != (ToolsConfig{Chrome: "env-chrome", Python: "env-python", Scripts: "env-scripts"}) {
		t.Errorf("tool settings = %+v", cfg.Tools)
	}
	wantDB := filepath.Join(home, "private", "app.sqlite")
	if cfg.DBPath != wantDB || cfg.ConfigPath != filepath.Join(home, "config.local.json") {
		t.Errorf("derived paths: DB=%q config=%q", cfg.DBPath, cfg.ConfigPath)
	}
	if _, err := os.Stat(wantDB); !os.IsNotExist(err) {
		t.Errorf("configuration parse created or accessed a database: %v", err)
	}
	for _, dir := range []string{cfg.ArtifactsDir, cfg.WorkspaceDir, cfg.LogsDir, filepath.Join(home, "tmp"), filepath.Dir(wantDB)} {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			t.Errorf("preflight should leave an empty directory %q: entries=%v, err=%v", dir, entries, err)
		}
	}
}

func TestUnitSol30ConfigLegacyEnvironmentAndFileFallbacks(t *testing.T) {
	sol30ConfigEnv(t)
	cfg := defaultForHome(t.TempDir())
	var file fileConfig
	file.Model = " MOCK "
	file.LLM = "deepseek"
	file.MaxOutputTokens = -1
	file.Tools = ToolsConfig{Chrome: " configured-path "}
	file.Modules = map[string]bool{" tasks ": false}
	applyFileConfig(&cfg, file)
	if cfg.ModelMode != ModelReal || cfg.LLM.Model != DefaultLLMModel || cfg.LLM.MaxOutputTokens != DefaultMaxOutput || cfg.Modules["tasks"] {
		t.Fatalf("legacy file aliases or invalid token floor changed selection: mode=%q model=%q tokens=%d modules=%v", cfg.ModelMode, cfg.LLM.Model, cfg.LLM.MaxOutputTokens, cfg.Modules)
	}
	file.LLM = "mock"
	applyFileConfig(&cfg, file)
	if cfg.ModelMode != ModelMock || cfg.Tools.Chrome != "configured-path" {
		t.Fatalf("offline alias or configured tool ignored: mode=%q tools=%+v", cfg.ModelMode, cfg.Tools)
	}
	t.Setenv("SIMO_LLM", " DeepSeek ")
	t.Setenv("DEEPSEEK_BASE_URL", " https://legacy.example ")
	t.Setenv("DEEPSEEK_API_KEY", " fixture-legacy ")
	t.Setenv("SIMO_PROVIDER", " provider-env ")
	t.Setenv("SIMO_MAX_OUTPUT_TOKENS", "bogus")
	t.Setenv("SIMO_ACCESS_LOG", "NO")
	t.Setenv("SIMO_DEBUG", "0")
	t.Setenv("SIMO_MODULES", "chat, memory, chat")
	t.Setenv("SIMO_DISABLE_MODULES", "memory, ,tasks")
	applyEnv(&cfg)
	if cfg.ModelMode != ModelReal || cfg.LLM.BaseURL != "https://legacy.example" || cfg.LLM.APIKey != "fixture-legacy" || cfg.LLM.Provider != "provider-env" {
		t.Error("legacy model, endpoint, key, or provider fallback was lost")
	}
	if cfg.AccessLog || cfg.Debug || cfg.LLM.MaxOutputTokens != DefaultMaxOutput || !maps.Equal(cfg.Modules, map[string]bool{"chat": true, "memory": false, "tasks": false}) {
		t.Errorf("environment did not preserve defaults or honor disables: access=%v debug=%v tokens=%d modules=%v", cfg.AccessLog, cfg.Debug, cfg.LLM.MaxOutputTokens, cfg.Modules)
	}
}

func TestUnitSol30ConfigRejectsInvalidStartupInputsBeforePreflight(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"unknown flag", []string{"-unknown"}, "参数错误"},
		{"empty address", []string{"-addr", " "}, "addr 不能为空"},
		{"missing port", []string{"-addr", "localhost"}, "addr 格式非法"},
		{"text port", []string{"-addr", "localhost:http"}, "addr 端口非法"},
		{"negative port", []string{"-addr", "localhost:-1"}, "addr 端口非法"},
		{"out of range port", []string{"-addr", "localhost:65536"}, "addr 端口非法"},
		{"invalid model", []string{"-model", "unsupported"}, `model 只支持 "mock" 或 "real"`},
		{"absent real credentials", []string{"-model", "real"}, "real 模式需要 API key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := sol30ConfigEnv(t)
			args := append([]string{"-db=preflight.sqlite"}, tc.args...)
			if _, err := Parse(args); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse error = %v, want %q", err, tc.want)
			}
			if _, err := os.Stat(filepath.Join(home, "workspace")); !os.IsNotExist(err) {
				t.Errorf("invalid configuration did not stop before writable preflight: %v", err)
			}
		})
	}
}

func TestUnitSol30ConfigBadFilesAndPathsReportSourceWithoutPrintingKey(t *testing.T) {
	for _, tc := range []struct{ name, marker string }{
		{"malformed configuration", "解析"}, {"unreadable configuration", "读取"}, {"blocked workspace", "创建目录"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := sol30ConfigEnv(t)
			key := "synthetic-private-fixture"
			source := filepath.Join(home, "config.local.json")
			switch tc.name {
			case "malformed configuration":
				sol30WriteConfig(t, source, fmt.Sprintf(`{"apiKey":%q,"tools":`, key))
			case "unreadable configuration":
				if err := os.Mkdir(source, 0700); err != nil {
					t.Fatal(err)
				}
			case "blocked workspace":
				sol30WriteConfig(t, source, fmt.Sprintf(`{"apiKey":%q}`, key))
				source = filepath.Join(home, "workspace")
				sol30WriteConfig(t, source, "ordinary file blocks directory creation")
			}
			_, err := Parse([]string{"-db=isolated.sqlite"})
			if err == nil || !strings.Contains(err.Error(), tc.marker) || !strings.Contains(err.Error(), source) {
				t.Fatalf("configuration failure did not identify %s at %q", tc.marker, source)
			}
			if strings.Contains(err.Error(), key) {
				t.Error("configuration failure printed API key")
			}
		})
	}
}

func TestUnitSol30ConfigHomeAndCandidatePathsAreIsolated(t *testing.T) {
	home := sol30ConfigEnv(t)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SIMO_HOME", " relative-data ")
	if got, err := HomeDir(); err != nil || got != filepath.Join(cwd, "relative-data") {
		t.Fatalf("relative SIMO_HOME = %q, error %v", got, err)
	}
	config := filepath.Join(home, "config.local.json")
	t.Setenv("SIMO_CONFIG", " "+config+" ")
	paths := configCandidates(config)
	if len(paths) < 2 || paths[0] != config || paths[1] != filepath.Join(cwd, "config.local.json") || len(slices.Compact(slices.Sorted(slices.Values(paths)))) != len(paths) {
		t.Fatalf("candidate paths out of precedence or repeated: %v", paths)
	}
	t.Setenv("SIMO_HOME", home)
	if got := Default(); got.Home != home || got.DBPath != filepath.Join(home, "simo.db") || got.ModelMode != ModelReal || !got.AccessLog {
		t.Errorf("default config did not honor SIMO_HOME or defaults: home=%q DB=%q mode=%q access=%v", got.Home, got.DBPath, got.ModelMode, got.AccessLog)
	}
}
