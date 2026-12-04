package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
)

type sol30RoundTrip func(*http.Request) (*http.Response, error)

func (f sol30RoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type sol30CLIExchange struct {
	method, path, response string
	status                 int
	request                func(*http.Request)
	err                    error
	readErr                error
}

func sol30Describe(path, action string) sol30CLIExchange {
	return sol30CLIExchange{method: "GET", path: path, status: 200, response: `{"action":` + action + `}`}
}

func sol30RunCLI(t *testing.T, args []string, exchanges ...sol30CLIExchange) (int, string, string) {
	t.Helper()
	return sol30RunCLIWithBaseURL(t, "http://default.test", args, exchanges...)
}

func sol30RunCLIWithBaseURL(t *testing.T, envURL string, args []string, exchanges ...sol30CLIExchange) (int, string, string) {
	t.Helper()
	t.Setenv("SIMO_BASE_URL", envURL)
	dir := t.TempDir()
	out, err := os.Create(filepath.Join(dir, "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	stderr, err := os.Create(filepath.Join(dir, "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	origOut, origErr, origTransport := os.Stdout, os.Stderr, http.DefaultTransport
	defer func() {
		os.Stdout, os.Stderr, http.DefaultTransport = origOut, origErr, origTransport
	}()
	os.Stdout, os.Stderr = out, stderr
	next := 0
	http.DefaultTransport = sol30RoundTrip(func(r *http.Request) (*http.Response, error) {
		if next >= len(exchanges) {
			t.Errorf("unexpected CLI request %s %s", r.Method, r.URL)
			return nil, errors.New("unexpected request")
		}
		want := exchanges[next]
		next++
		if r.Method != want.method || r.URL.RequestURI() != want.path {
			t.Errorf("CLI request %s %s, want %s %s", r.Method, r.URL.RequestURI(), want.method, want.path)
		}
		if want.request != nil {
			want.request(r)
		}
		if want.err != nil {
			return nil, want.err
		}
		var body io.Reader = strings.NewReader(want.response)
		if want.readErr != nil {
			body = iotest.ErrReader(want.readErr)
		}
		return &http.Response{StatusCode: want.status, Header: make(http.Header), Body: io.NopCloser(body)}, nil
	})

	code := runCLI(args)
	if next != len(exchanges) {
		t.Errorf("CLI made %d requests, want %d", next, len(exchanges))
	}
	stdoutBytes, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	stderrBytes, err := os.ReadFile(stderr.Name())
	if err != nil {
		t.Fatal(err)
	}
	return code, string(stdoutBytes), string(stderrBytes)
}

func sol30CLIRequestBody(t *testing.T, want map[string]any) func(*http.Request) {
	t.Helper()
	return func(r *http.Request) {
		var got map[string]any
		if r.Header.Get("Content-Type") != "application/json" || r.Body == nil {
			t.Errorf("missing JSON body for %s %s", r.Method, r.URL)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("CLI request body %#v, want %#v, decode error %v", got, want, err)
		}
	}
}

func sol30CLIError(t *testing.T, status int, stdout string, wantStatus int, code, messagePart string) {
	t.Helper()
	var envelope struct {
		OK    *bool `json:"ok"`
		Error struct {
			Code, Message string
		}
	}
	err := json.Unmarshal([]byte(stdout), &envelope)
	if status != wantStatus || err != nil || envelope.OK == nil || *envelope.OK ||
		envelope.Error.Code != code || !strings.Contains(envelope.Error.Message, messagePart) {
		t.Fatalf("CLI status %d, stdout %q, want %d/%s with %q (parse failure %v)", status, stdout, wantStatus, code, messagePart, err)
	}
}

func TestUnitSol30CLIActionNormalizesArgNamesAndMergesBody(t *testing.T) {
	body := filepath.Join(t.TempDir(), "change.json")
	if err := os.WriteFile(body, []byte(`{"title":"from body","custom_setting":42}`), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"session", "set-owner", "--session", "project", "--agent=agent:keeper",
		"--file", "notes.md", "--title=from flag", "--body", body, "--base-url", "http://override.test/v1/", "--json"}
	const path = "/v1/api/actions/session.set-owner"
	describe := sol30Describe(path, `{"risk":"R1","params":{"required":["sessionId","agentId"],"properties":{"custom_setting":{}}}}`)
	describe.request = func(r *http.Request) {
		if r.URL.Host != "override.test" {
			t.Errorf("base URL override sent to %q", r.URL.Host)
		}
	}
	want := map[string]any{"sessionId": "project", "id": "project", "agentId": "agent:keeper", "path": "notes.md", "title": "from body", "custom_setting": float64(42)}
	const receipt = `{"ok":true,"data":{"receiptId":"r-1","status":"applied"}}`
	code, out, stderr := sol30RunCLI(t, args, describe, sol30CLIExchange{method: "POST", path: path, status: 201,
		response: receipt, request: sol30CLIRequestBody(t, want)})
	if code != 0 || out != receipt+"\n" || stderr != "" {
		t.Fatalf("CLI returned %d stdout %q stderr %q", code, out, stderr)
	}
}

func TestUnitSol30CLIPositionalArgumentsFollowActionAndOptionBoundary(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		path string
		want map[string]any
	}{
		{"theme", []string{"ui", "theme", "set", "dark", "--pretty"}, "/api/actions/ui.theme.set", map[string]any{"theme": "dark", "_positional": []any{"dark"}}},
		{"layout", []string{"ui", "layout", "set", "wide"}, "/api/actions/ui.layout.set", map[string]any{"layout": "wide", "_positional": []any{"wide"}}},
		{"panel", []string{"ui", "panel", "toggle", "task"}, "/api/actions/ui.panel.toggle", map[string]any{"panel": "task", "_positional": []any{"task"}}},
		{"page", []string{"ui", "open", "settings"}, "/api/actions/ui.open", map[string]any{"page": "settings", "_positional": []any{"settings"}}},
		{"literal option after terminator", []string{"schedule", "run-now", "--", "--reserved"}, "/api/actions/schedule.run-now", map[string]any{"id": "--reserved", "_positional": []any{"--reserved"}}},
		{"explicit ID", []string{"session", "rename", "--session", "project", "--id", "selected"}, "/api/actions/session.rename", map[string]any{"id": "selected", "sessionId": "project"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, stderr := sol30RunCLI(t, tc.args, sol30Describe(tc.path, `{}`),
				sol30CLIExchange{method: "POST", path: tc.path, status: 200, response: `{"ok":true,"data":{"receiptId":"r"}}`, request: sol30CLIRequestBody(t, tc.want)})
			if code != 0 || out != "{\n  \"receiptId\": \"r\"\n}\n" || stderr != "" {
				t.Fatalf("CLI receipt returned %d stdout %q stderr %q", code, out, stderr)
			}
		})
	}
}

func TestUnitCLIActionUsesTheRegisteredSpellingBeforeLegacyAliases(t *testing.T) {
	const file = "/api/actions/file.session-list"
	const chatDashed = "/api/actions/chat.send-card"
	const chatCanonical = "/api/actions/chat.send_card"
	result := sol30CLIExchange{method: http.MethodPost, path: file, status: 200, response: `{"ok":true}`}
	code, output, _ := sol30RunCLI(t, []string{"file", "session-list", "--id", "owner", "--json"}, sol30Describe(file, `{}`), result)
	if code != 0 || !strings.Contains(output, `"ok":true`) {
		t.Fatalf("registered spelling failed: exit=%d, output=%q", code, output)
	}
	args := []string{"chat", "send-card", "--session", "owner", "--dry-run", "--json"}
	code, output, _ = sol30RunCLI(t, args,
		sol30CLIExchange{method: http.MethodGet, path: chatDashed, status: 404}, sol30Describe(chatCanonical, `{}`))
	if code != 0 || !strings.Contains(output, `"action":"chat.send_card"`) {
		t.Fatalf("legacy alias failed: exit=%d, output=%q", code, output)
	}
	code, output, _ = sol30RunCLI(t, args,
		sol30CLIExchange{method: http.MethodGet, path: chatDashed, status: 403, response: `{"ok":false}`})
	sol30CLIError(t, code, output, 2, "UNKNOWN_ACTION", "chat.send-card")
}

func TestUnitSol30CLIRejectsInvalidArgumentsBeforeExecution(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		args          []string
	}{
		{"mutually exclusive output", "互斥", []string{"task", "list", "--json", "--pretty"}},
		{"missing URL", "--base-url", []string{"task", "list", "--base-url"}},
		{"missing JSON body path", "--body", []string{"task", "list", "--body"}},
		{"missing flag value", "--workspace-root", []string{"task", "list", "--workspace-root", "--"}},
		{"unknown namespace", "未知命名空间", []string{"unknown", "list"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, _ := sol30RunCLI(t, tc.args)
			sol30CLIError(t, code, out, 2, "ACTION_INVALID_ARGS", tc.message)
		})
	}

	const path = "/api/actions/chat.send"
	for _, tc := range []struct {
		name, message, definition string
		args                      []string
	}{
		{"unknown flag", "--unknown_option", `{"params":{"properties":{"custom":{}}}}`, []string{"--unknown-option=1"}},
		{"missing required property", "--text", `{"params":{"required":["text"]}}`, nil},
		{"blank required property", "--text", `{"params":{"required":[null,"text"]}}`, []string{"--text", "  "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"chat", "send"}, tc.args...)
			code, out, _ := sol30RunCLI(t, args, sol30Describe(path, tc.definition))
			sol30CLIError(t, code, out, 2, "ACTION_INVALID_ARGS", tc.message)
		})
	}
	t.Run("file errors are actionable", func(t *testing.T) {
		bad := filepath.Join(t.TempDir(), "bad.json")
		if err := os.WriteFile(bad, []byte("["), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out, _ := sol30RunCLI(t, []string{"chat", "send", "--body", bad})
		sol30CLIError(t, code, out, 2, "ACTION_INVALID_ARGS", "合法 JSON")
		code, out, _ = sol30RunCLI(t, []string{"chat", "send", "--body", bad + ".missing"})
		sol30CLIError(t, code, out, 1, "ACTION_TRANSPORT", "读取 --body 失败")
	})
}

func TestUnitSol30CLIDryRunAndRiskGatesControlSideEffects(t *testing.T) {
	const path = "/api/actions/task.launch"
	for _, tc := range []struct {
		risk string
		args []string
		exit int
	}{
		{"R2", []string{"--dry-run", "--json"}, 0},
		{"R3", []string{"--dry-run", "--json"}, 3},
		{"R3", []string{"--dry-run"}, 3},
		{"R4", []string{"--dry-run", "--json", "--yes"}, 4},
		{"R5", []string{"--json", "-y"}, 4},
	} {
		t.Run(tc.risk+strings.Join(tc.args, "/"), func(t *testing.T) {
			args := append([]string{"task", "launch", "plan-1"}, tc.args...)
			code, out, _ := sol30RunCLI(t, args, sol30Describe(path, fmt.Sprintf(`{"risk":%q}`, tc.risk)))
			if tc.exit == 4 {
				sol30CLIError(t, code, out, 4, "DENIED_R4", "破坏性动作")
				return
			}
			if code != tc.exit {
				t.Fatalf("dry run returned %d, stdout %q", code, out)
			}
			if !cliHasJSON(args) {
				if !strings.Contains(out, "dry-run: task.launch (risk=R3") {
					t.Fatalf("human preview %s", out)
				}
				return
			}
			var got struct {
				OK   bool
				Data struct {
					DryRun       bool
					Action, Risk string
					Args         map[string]any
					WouldDo      string
				}
			}
			err := json.Unmarshal([]byte(out), &got)
			if err != nil || !got.OK || !got.Data.DryRun || got.Data.Action != "task.launch" ||
				got.Data.Risk != tc.risk || got.Data.Args["id"] != "plan-1" || got.Data.WouldDo == "" {
				t.Fatalf("dry-run receipt %s (%v)", out, err)
			}
		})
	}
}

func TestUnitSol30CLIR3PermissionPolicyAndApprovalReceipt(t *testing.T) {
	const path = "/api/actions/workflow.start"
	const pending = `{"ok":false,"error":{"code":"APPROVAL_PENDING"},"data":{"receiptId":"approval-1"}}`
	for _, tc := range []struct {
		name, session, permissions string
		status                     int
		deny                       bool
	}{
		{"default session never policy", "", `{"permissions":{"approval":"never"}}`, 200, true},
		{"explicit session requires approval", "review", `{"permissions":{"approval":"on-request"}}`, 200, false},
		{"malformed policy leaves server in control", "review", "{", 200, false},
		{"unavailable policy leaves server in control", "review", `{"ok":false}`, 503, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"workflow", "start", "--json", "--yes"}
			reqBody := map[string]any{}
			session := "main"
			if tc.session != "" {
				session = tc.session
				args = append(args, "--session", session)
				reqBody = map[string]any{"sessionId": session, "id": session}
			}
			exchanges := []sol30CLIExchange{
				sol30Describe(path, `{"risk":"R3"}`),
				{method: "GET", path: "/api/permissions?sessionId=" + session, status: tc.status, response: tc.permissions},
			}
			if !tc.deny {
				exchanges = append(exchanges, sol30CLIExchange{method: "POST", path: path, status: 409, response: pending, request: sol30CLIRequestBody(t, reqBody)})
			}
			code, out, stderr := sol30RunCLI(t, args, exchanges...)
			if tc.deny {
				sol30CLIError(t, code, out, 4, "DENIED_NEVER", "never")
			} else if code != 3 || out != pending+"\n" || stderr != "" {
				t.Fatalf("approval returned %d stdout %q stderr %q", code, out, stderr)
			}
		})
	}
}

func TestUnitSol30CLIMapsActionServerFailuresAndPreservesEnvelope(t *testing.T) {
	const path = "/api/actions/file.read"
	for _, tc := range []struct {
		status, exit int
		code         string
	}{
		{400, 2, "BAD_REQUEST"},
		{422, 2, "ACTION_INVALID_ARGS"},
		{401, 4, "AUTH_REQUIRED"},
		{403, 5, "PERMISSION_DENIED"},
		{404, 2, "NOT_FOUND"},
		{409, 1, "ALREADY_EXISTS"},
		{500, 1, "ACTION_INTERNAL"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			receipt := fmt.Sprintf(`{"ok":false,"error":{"code":%q,"message":"request failed"}}`, tc.code)
			code, out, stderr := sol30RunCLI(t, []string{"file", "read", "--json"},
				sol30Describe(path, `{"risk":"R1"}`),
				sol30CLIExchange{method: "POST", path: path, status: tc.status, response: receipt},
			)
			if code != tc.exit || out != receipt+"\n" || stderr != "" {
				t.Fatalf("HTTP %d returned %d stdout %q stderr %q, want exit %d", tc.status, code, out, stderr, tc.exit)
			}
		})
	}
}

func TestUnitSol30CLIUnknownActionAndTransportErrors(t *testing.T) {
	const path = "/api/actions/chat.send"
	cause := errors.New("fixture interrupted")
	for _, tc := range []struct {
		name, code, message string
		exit                int
		exchanges           []sol30CLIExchange
	}{
		{"description not found", "UNKNOWN_ACTION", "chat.send", 2, []sol30CLIExchange{
			{method: "GET", path: path, status: 404, response: `{"ok":false}`},
		}},
		{"description not JSON", "ACTION_TRANSPORT", "invalid character", 1, []sol30CLIExchange{
			{method: "GET", path: path, status: 200, response: "not JSON"},
		}},
		{"description transport", "ACTION_TRANSPORT", cause.Error(), 1, []sol30CLIExchange{
			{method: "GET", path: path, err: cause},
		}},
		{"execution transport", "ACTION_TRANSPORT", "服务不可达", 1, []sol30CLIExchange{
			sol30Describe(path, `{}`), {method: "POST", path: path, err: cause},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, _ := sol30RunCLI(t, []string{"chat", "send", "--text", "hello"}, tc.exchanges...)
			sol30CLIError(t, code, out, tc.exit, tc.code, tc.message)
		})
	}
}

func TestUnitSol30CLIActionsCatalogResponses(t *testing.T) {
	const catalog = `{"ok":true,"actions":[{"name":"system.health"}]}`
	const action = `{"ok":true,"action":{"name":"system.health","risk":"R0"}}`
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"list", []string{"actions", "list", "--json"}, catalog},
		{"describe", []string{"actions", "describe", "system.health"}, action},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := "/api/actions"
			if tc.name == "describe" {
				path += "/system.health"
			}
			code, out, stderr := sol30RunCLI(t, tc.args, sol30CLIExchange{method: "GET", path: path, status: 200, response: tc.want})
			if code != 0 || out != tc.want+"\n" || stderr != "" {
				t.Fatalf("actions %s returned %d stdout %q stderr %q", tc.name, code, out, stderr)
			}
		})
	}

	for _, tc := range []struct {
		name, code, message string
		exit                int
		args                []string
		exchanges           []sol30CLIExchange
	}{
		{"list service failure", "ACTION_INTERNAL", "catalog unavailable", 1, []string{"actions", "list"},
			[]sol30CLIExchange{{method: "GET", path: "/api/actions", status: 503, response: "catalog unavailable"}}},
		{"list network failure", "ACTION_TRANSPORT", "unavailable", 1, []string{"actions", "list"},
			[]sol30CLIExchange{{method: "GET", path: "/api/actions", err: errors.New("unavailable")}}},
		{"describe network failure", "ACTION_TRANSPORT", "unavailable", 1, []string{"actions", "describe", "system.health"},
			[]sol30CLIExchange{{method: "GET", path: "/api/actions/system.health", err: errors.New("unavailable")}}},
		{"describe missing action", "UNKNOWN_ACTION", "未知动作", 2, []string{"actions", "describe", "system.missing"},
			[]sol30CLIExchange{{method: "GET", path: "/api/actions/system.missing", status: 404}}},
		{"describe needs a name", "ACTION_INVALID_ARGS", "缺少动作名", 2, []string{"actions", "describe"}, nil},
		{"unsupported subcommand", "ACTION_INVALID_ARGS", "只支持", 2, []string{"actions", "modify"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, _ := sol30RunCLI(t, tc.args, tc.exchanges...)
			sol30CLIError(t, code, out, tc.exit, tc.code, tc.message)
		})
	}
}

func TestUnitSol30CLIHelpAndMissingSubcommandPrintUsage(t *testing.T) {
	for _, tc := range []struct {
		args []string
		exit int
	}{
		{[]string{}, 2},
		{[]string{"actions"}, 2},
		{[]string{"task", "--help"}, 0},
	} {
		code, out, stderr := sol30RunCLI(t, tc.args)
		if code != tc.exit || out != "" || !strings.Contains(stderr, "simo CLI（动作层）") || !strings.Contains(stderr, "actions list|describe") {
			t.Fatalf("usage for %v returned %d stdout %q stderr %q", tc.args, code, out, stderr)
		}
	}
}

func TestUnitSol30CLIUsesDefaultLoopbackAndFormatsActionError(t *testing.T) {
	const path = "/api/actions/system.health"
	describe := sol30Describe(path, `{}`)
	describe.request = func(r *http.Request) {
		if r.URL.Scheme != "http" || r.URL.Host != "127.0.0.1:8787" {
			t.Errorf("default action metadata URL %s", r.URL)
		}
	}
	code, out, stderr := sol30RunCLIWithBaseURL(t, "", []string{"system", "health", "--pretty"},
		describe, sol30CLIExchange{method: "POST", path: path, status: 403,
			response: `{"ok":false,"error":{"code":"PERMISSION_DENIED","message":"permission missing"}}`})
	sol30CLIError(t, code, out, 5, "PERMISSION_DENIED", "permission missing")
	if stderr != "" || !strings.Contains(out, "\n  \"error\": {") {
		t.Fatalf("formatted error stdout %q stderr %q", out, stderr)
	}
}
