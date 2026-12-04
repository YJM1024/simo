package main

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"simo/internal/modules/chat"
)

func TestUnitCLIScheduleSendsTypedSettingsForTheExistingAction(t *testing.T) {
	const schema = `{"risk":"R2","params":{"properties":{"enabled":{"type":"boolean"},"triggerType":{"type":"string"},"triggerExpr":{"type":"string"}}}}`
	describe := sol30Describe("/api/actions/schedule.create", schema)
	call := []string{"schedule", "create", "--session", "chosen", "--prompt", "review", "--trigger-type", "weekly", "--trigger-expr", "fri 08:00", "--json"}
	code, stdout, _ := sol30RunCLI(t, append(call, "--enabled", "indeterminate"), describe)
	sol30CLIError(t, code, stdout, 2, "ACTION_INVALID_ARGS", "--enabled 必须为布尔值")
	code, stdout, _ = sol30RunCLI(t, append(call, "--enabled", "false"), describe, sol30CLIExchange{
		method: http.MethodPost, path: "/api/actions/schedule.create", status: http.StatusOK, response: `{"ok":true}`,
		request: sol30CLIRequestBody(t, map[string]any{"sessionId": "chosen", "id": "chosen", "prompt": "review",
			"triggerType": "weekly", "triggerExpr": "fri 08:00", "enabled": false}),
	})
	if code != 0 || !strings.Contains(stdout, `"ok":true`) {
		t.Fatalf("CLI rejected valid typed schedule settings: %d %q", code, stdout)
	}
}

func TestUnitCLIUploadPreservesTheRouteResultAndDoesNotReadBodyOnlyPaths(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "selected.txt")
	if err := os.WriteFile(filename, []byte("local note"), 0o600); err != nil {
		t.Fatal(err)
	}
	const definition = `{"risk":"R2","params":{"properties":{"path":{"type":"string"}},"required":["path"]}}`
	describe := sol30Describe("/api/actions/file.upload", definition)
	selected := []string{"file", "upload", "--path", filename, "--json"}
	for _, test := range []struct {
		name, body, detail string
		status, code       int
		upstream, readErr  error
	}{
		{"ready", `{"ok":true,"attachments":[{"id":"att-fixture"}]}`, "att-fixture", 200, 0, nil, nil},
		{"forbidden", `{"ok":false,"error":{"code":"local_only"}}`, "local_only", 403, 4, nil, nil},
		{"transport", "", "上传请求失败", 0, 1, errors.New("client transport unavailable"), nil},
		{"redirect response", "", "不跟随重定向", 307, 1, nil, nil},
		{"missing receipt", `{"ok":true}`, "上传服务未返回单文件回执", 200, 1, nil, nil},
		{"interrupted receipt", "", "无法读取上传结果", 200, 1, nil, io.ErrUnexpectedEOF},
	} {
		t.Run(test.name, func(t *testing.T) {
			code, stdout, stderr := sol30RunCLI(t, selected, describe, sol30CLIExchange{
				method: http.MethodPost, path: "/api/uploads?sessionId=main", status: test.status, response: test.body, err: test.upstream, readErr: test.readErr,
			})
			if code != test.code || !strings.Contains(stdout+stderr, test.detail) {
				t.Fatalf("upload result = %d %q %q, want %d %q", code, stdout, stderr, test.code, test.detail)
			}
		})
	}
	body := filepath.Join(t.TempDir(), "request.json")
	if err := os.WriteFile(body, []byte(`{"path":"unselected.txt"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, _ := sol30RunCLI(t, []string{"file", "upload", "--body", body, "--json"}, describe)
	sol30CLIError(t, code, stdout, 2, "ACTION_INVALID_ARGS", "明确指定本地文件")
}

func TestUnitCLIUploadRequestSharesOnlySelectedFileContents(t *testing.T) {
	root := t.TempDir()
	filename := filepath.Join(root, "复核记录.txt")
	const content = "Approved note\n"
	if err := os.WriteFile(filename, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	req, err := cliUploadRequest("https://local-fixture.test/prefix/", filename, "selected+session")
	if err != nil {
		t.Fatal(err)
	}
	if req.Method != http.MethodPost || req.URL.Path != "/prefix/api/uploads" || req.URL.Query().Get("sessionId") != "selected+session" {
		t.Fatalf("unexpected upload target: %s %s", req.Method, req.URL)
	}
	encoded, err := io.ReadAll(req.Body)
	if err != nil || strings.Contains(string(encoded), root) {
		t.Fatalf("multipart used the private path: %s (%v)", encoded, err)
	}
	req.Body = io.NopCloser(bytes.NewReader(encoded))
	reader, err := req.MultipartReader()
	if err != nil {
		t.Fatal(err)
	}
	file, err := reader.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	if body, err := io.ReadAll(file); err != nil || string(body) != content || file.FormName() != "file" || file.FileName() != filepath.Base(filename) {
		t.Fatalf("multipart part = %q %q %q (%v)", file.FormName(), file.FileName(), body, err)
	}
	if _, err := reader.NextPart(); err != io.EOF {
		t.Fatalf("unexpected second multipart part: %v", err)
	}
}

func TestUnitCLIUploadRejectsUnreadableSelectionsBeforeSending(t *testing.T) {
	root := t.TempDir()
	empty := filepath.Join(root, "empty.txt")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	large := filepath.Join(root, "large.txt")
	file, err := os.Create(large)
	if err != nil {
		t.Fatal(err)
	}
	err = file.Truncate(chat.MaxUploadFileBytes + 1)
	if closeErr := file.Close(); err != nil || closeErr != nil {
		t.Fatalf("prepare upload size fixture: %v / %v", err, closeErr)
	}
	for _, sample := range []struct{ filename, diagnostic string }{
		{root, "非空普通文件"}, {empty, "非空普通文件"}, {large, "20 MiB"}, {filepath.Join(root, "missing.txt"), "读取选定文件失败"},
		{filepath.Join(root, "invalid\npart.txt"), "附件文件名非法"},
	} {
		if req, err := cliUploadRequest("http://local-fixture.test", sample.filename, ""); req != nil || err == nil || !strings.Contains(err.Error(), sample.diagnostic) {
			t.Errorf("invalid selection %q constructed a request: %v (%v)", sample.filename, req, err)
		}
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		unreadable := filepath.Join(root, "unreadable.txt")
		if err := os.WriteFile(unreadable, []byte("local note"), 0o200); err != nil {
			t.Fatal(err)
		}
		if req, err := cliUploadRequest("http://local-fixture.test", unreadable, ""); req != nil || !errors.Is(err, os.ErrPermission) {
			t.Fatalf("inaccessible selected file supplied upload bytes: %v (%v)", req, err)
		}
	}
}
