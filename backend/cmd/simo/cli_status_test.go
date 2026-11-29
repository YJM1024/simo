package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestUnitCLIProcessPreservesUsageAndUpstreamFailureExitStatus(t *testing.T) {
	const (
		statusEnv = "SIMO_CLI_STATUS_TEST_HTTP"
		bodyEnv   = "SIMO_CLI_STATUS_TEST_BODY"
	)
	if value := os.Getenv(statusEnv); value != "" {
		status, _ := strconv.Atoi(value)
		boundary := slices.Index(os.Args, "--")
		if boundary < 0 {
			os.Exit(98)
		}
		http.DefaultTransport = sol30RoundTrip(func(r *http.Request) (*http.Response, error) {
			if status == 0 || r.Method != http.MethodGet || r.URL.Path != "/api/actions/system.health" {
				return nil, errors.New("unexpected CLI request")
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(os.Getenv(bodyEnv)))}, nil
		})
		os.Args = append([]string{os.Args[0]}, os.Args[boundary+1:]...)
		main()
		os.Exit(0)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, args []string, status int, data string) (string, int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, append([]string{"-test.run=^TestUnitCLIProcessPreservesUsageAndUpstreamFailureExitStatus$", "--"}, args...)...)
		cmd.Env = append(os.Environ(), statusEnv+"="+strconv.Itoa(status), bodyEnv+"="+data, "SIMO_BASE_URL=http://cli-fixture.test")
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return string(out), exit.ExitCode()
		}
		if err != nil {
			t.Fatal(err)
		}
		return string(out), 0
	}
	for _, group := range []string{"theme", "layout", "panel"} {
		t.Run(group, func(t *testing.T) {
			out, exit := run(t, []string{"ui", group}, 0, "")
			sol30CLIError(t, exit, out, 2, "ACTION_INVALID_ARGS", "ui "+group+" 缺少动作")
		})
	}
	for _, tc := range []struct {
		status, exit int
		body         string
	}{
		{200, 0, `{"ok":true,"action":{"name":"system.health"}}`},
		{401, 4, `{"ok":false,"error":{"code":"AUTH_REQUIRED","message":"登录后查看"}}`},
		{500, 1, `{"ok":false,"error":{"code":"ACTION_INTERNAL","message":"读取目录失败"}}`},
		{503, 1, `{"ok":false,"error":{"code":"UNAVAILABLE","message":"服务暂不可用"}}`},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			out, exit := run(t, []string{"actions", "describe", "system.health", "--json"}, tc.status, tc.body)
			if exit != tc.exit || out != tc.body+"\n" {
				t.Fatalf("describe HTTP %d returned exit %d with output %q", tc.status, exit, out)
			}
		})
	}
}
