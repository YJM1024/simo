package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/core/action"
)

func TestUnitP9CLIViewSchemaFileUsesThePublishedActionAndKeepsTheLocalPathPrivate(t *testing.T) {
	const actionName, route = "ui.set_view", "/api/actions/ui.set_view"
	definition, found := action.Find(actionName)
	if !found || definition.Risk != "R2" || definition.Confirmation != "none" {
		t.Fatalf("view action declaration changed: %+v", definition)
	}
	raw, err := json.Marshal(definition)
	if err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(t.TempDir(), "view.json")
	if err := os.WriteFile(fixture, []byte(`{"id":"view-note","schemaVersion":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		flag, reason string
	}{
		{"", "从 CLI 导入视图文件"},
		{"--reason=核对报表", "核对报表"},
	} {
		args := []string{"ui", "set_view", "--session=owner", "--file=" + fixture, "--json"}
		if tc.flag != "" {
			args = append(args, tc.flag)
		}
		want := map[string]any{"sessionId": "owner", "id": "owner", "reason": tc.reason,
			"schema": map[string]any{"id": "view-note", "schemaVersion": float64(1)}}
		exit, output, errOutput := sol30RunCLI(t, args, sol30Describe(route, string(raw)), sol30CLIExchange{
			method: http.MethodPost, path: route, status: http.StatusOK, request: sol30CLIRequestBody(t, want),
			response: `{"ok":true,"data":{"version":1}}`,
		})
		if exit != 0 || errOutput != "" || !strings.Contains(output, `"version":1`) {
			t.Fatalf("registered view received the wrong file-based action response: %d %q %q", exit, output, errOutput)
		}
	}
	args := []string{"ui", "set_view", "--session=owner", "--file=" + fixture, "--json"}
	code, output, _ := sol30RunCLI(t, append(append([]string{}, args...), "--body", fixture))
	sol30CLIError(t, code, output, 2, "ACTION_INVALID_ARGS", "--file 与 --body")
	code, output, _ = sol30RunCLI(t, append(append([]string{}, args...), "--unknown-option=ignored"), sol30Describe(route, string(raw)))
	sol30CLIError(t, code, output, 2, "ACTION_INVALID_ARGS", "未知参数")
	if err := os.WriteFile(fixture, []byte("null"), 0600); err != nil {
		t.Fatal(err)
	}
	code, output, _ = sol30RunCLI(t, args)
	sol30CLIError(t, code, output, 2, "ACTION_INVALID_ARGS", "合法 JSON")
	if err := os.Remove(fixture); err != nil {
		t.Fatal(err)
	}
	code, output, _ = sol30RunCLI(t, args)
	sol30CLIError(t, code, output, 1, "ACTION_TRANSPORT", "读取 --file 失败")
}
