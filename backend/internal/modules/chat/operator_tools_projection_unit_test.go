package chat

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type operatorToolsHandshakeTimeout struct{}

func (operatorToolsHandshakeTimeout) Error() string   { return "net/http: TLS handshake timeout" }
func (operatorToolsHandshakeTimeout) Timeout() bool   { return true }
func (operatorToolsHandshakeTimeout) Temporary() bool { return true }

func TestUnitOperatorToolsKeepFailureStageWithoutUserQuery(t *testing.T) {
	const target = "https://public.fixture.test/report?ref=temporary-query-value"
	wrap := func(err error) error { return &url.Error{Op: "Get", URL: target, Err: err} }
	for _, tc := range []struct {
		err  error
		want string
	}{
		{wrap(operatorToolsHandshakeTimeout{}), "public.fixture.test TLS 握手超时"},
		{wrap(context.DeadlineExceeded), "public.fixture.test 请求超时"},
		{wrap(wrap(errors.New("offline"))), "public.fixture.test offline"},
		{wrap(errors.New("rejected " + target)), "public.fixture.test rejected [URL]"},
		{&url.Error{Op: "Get", URL: "not a URL", Err: errors.New("HTTP 503")}, "HTTP 503"},
		{errors.New("upstream cut short"), "upstream cut short"},
	} {
		detail := webFailureDetail(tc.err)
		if !strings.Contains(detail, tc.want) || strings.Contains(detail, "temporary-query-value") {
			t.Fatalf("network report: %q", detail)
		}
	}
}

func TestUnitOperatorToolsDirectoryNameIsNotAFileFilter(t *testing.T) {
	m := unitToolModule(t)
	dir := filepath.Join(m.sandbox.Workspace, "reports")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "review.md"), []byte("Ready"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"path": "reports"}, "reports/review.md"},
		{map[string]any{"path": "reports", "pattern": "*.png"}, "（无匹配）"},
		{map[string]any{"path": "reports", "pattern": ""}, "code=bad_arguments"},
		{map[string]any{}, "code=bad_arguments"},
		{map[string]any{"path": t.TempDir()}, "code=path_denied"},
	} {
		got := fiveCall(t, m, "main", "list_dir", tc.args)
		if !strings.Contains(got, tc.want) {
			t.Fatalf("%v returned %q", tc.args, got)
		}
	}
}

func TestUnitOperatorToolsRequireCurrentArgumentsAndCurrentCatalog(t *testing.T) {
	m := unitToolModule(t)
	m.capabilities = newCapabilityStore(m.sandbox.Home, m.sandbox.Workspace)
	mux := http.NewServeMux()
	m.registerCapabilities(mux)
	const read = "/api/capabilities/read"
	invalid := p9Request(t, mux, "POST", read+"/run", map[string]any{}, 400)
	if !strings.Contains(sol30JSON(t, invalid), "file_path") {
		t.Fatal(invalid)
	}
	if err := os.WriteFile(filepath.Join(m.sandbox.Workspace, "schedule.md"), []byte("Public minutes"), 0600); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"arguments": map[string]any{"file_path": "schedule.md"}}
	p9Request(t, mux, "PUT", read, map[string]bool{"enabled": false}, 200)
	missing := p9Request(t, mux, "POST", read+"/run", args, 404)
	if missing["result"] != nil || strings.Contains(sol30JSON(t, missing), "Public minutes") {
		t.Fatal(missing)
	}
	p9Request(t, mux, "PUT", read, map[string]bool{"enabled": true}, 200)
	if result := p9Request(t, mux, "POST", read+"/run", args, 200); result["result"] != "Public minutes" {
		t.Fatal(result)
	}
}

func TestUnitOperatorToolsRejectReusableApprovalForPerCallCapabilities(t *testing.T) {
	for _, name := range []string{"mcp.local.review", "cli_local_review"} {
		t.Run(name, func(t *testing.T) {
			f := unitLoop(t)
			f.sql.ExpectQuery("FROM approvals WHERE id =").WithArgs("appr-unit").WillReturnRows(sol30ApprovalRows(name, "{}", "owner", "", 0))
			_, err := f.m.resolveApproval(t.Context(), "appr-unit", "allow_session", "user", "owner")
			var refusal *actionError
			if !errors.As(err, &refusal) || refusal.Status != 400 || refusal.Code != "APPROVAL_ONCE_REQUIRED" || len(f.events.entries) > 0 {
				t.Fatal(err, f.events.entries)
			}
		})
	}
}
