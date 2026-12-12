package main

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnitCLIR4YesOnlyPostsEmptyAuditableRefusalToTrustedService(t *testing.T) {
	const describe = `{"name":"session.delete","risk":"R4","refusalReceipt":true,"params":{"required":["id"],"properties":{"id":{"type":"string"}}}}`
	const denied = `{"ok":false,"error":{"code":"DENIED_R4","message":"destructive action denied"}}`
	code, output, stderr := sol30RunCLIWithBaseURL(t, "http://127.0.0.1:8787",
		[]string{"session", "delete", "target-session", "--yes", "--json"},
		sol30Describe("/api/actions/session.delete", describe),
		sol30CLIExchange{method: "POST", path: "/api/actions/session.delete", status: http.StatusForbidden, response: denied,
			request: func(request *http.Request) {
				body, err := io.ReadAll(request.Body)
				if err != nil || string(body) != "{}" {
					t.Errorf("refusal request body = %q / %v, want empty-object receipt", body, err)
				}
			}})
	if code != 4 || stderr != "" || !strings.Contains(output, `"code":"DENIED_R4"`) {
		t.Fatalf("R4 --yes refusal returned %d stdout=%q stderr=%q", code, output, stderr)
	}
}

func TestUnitCLIR4DoesNotContactLegacyOrUntrustedServicesForReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, baseURL, action string
	}{
		{"legacy description", "http://127.0.0.1:8787", `{"name":"session.delete","risk":"R4"}`},
		{"nonloopback service", "https://service.example.test", `{"name":"session.delete","risk":"R4","refusalReceipt":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, output, stderr := sol30RunCLIWithBaseURL(t, tc.baseURL,
				[]string{"session", "delete", "target-session", "--yes", "--json"},
				sol30Describe("/api/actions/session.delete", tc.action))
			if code != 4 || stderr != "" || !strings.Contains(output, `"code":"DENIED_R4"`) {
				t.Fatalf("unsafe refusal attempt returned %d stdout=%q stderr=%q", code, output, stderr)
			}
		})
	}
}

func TestUnitCLIR4RequiresServerConfirmationAndNeverFollowsRedirects(t *testing.T) {
	const describe = `{"name":"session.delete","risk":"R4","refusalReceipt":true,"params":{"required":["id"],"properties":{"id":{"type":"string"}}}}`
	for _, tc := range []struct {
		name, actionResponse, want string
		status                     int
	}{
		{"non-denial response", `{"ok":true,"data":{"deleted":true}}`, "DENIED_R4_AUDIT_UNCONFIRMED", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, output, _ := sol30RunCLIWithBaseURL(t, "http://127.0.0.1:8787",
				[]string{"session", "delete", "target-session", "--yes", "--json"},
				sol30Describe("/api/actions/session.delete", describe),
				sol30CLIExchange{method: "POST", path: "/api/actions/session.delete", status: tc.status, response: tc.actionResponse,
					request: sol30CLIRequestBody(t, map[string]any{})})
			if code != 4 || !strings.Contains(output, tc.want) {
				t.Fatalf("unconfirmed receipt returned %d: %q", code, output)
			}
		})
	}
}

func TestUnitCLIDescribeDoesNotFollowRedirectedCapabilities(t *testing.T) {
	requests := 0
	code, output, _ := runCLIR4WithTransport(t, "http://127.0.0.1:8787", []string{"session", "delete", "target-session", "--yes", "--json"},
		func(request *http.Request) (*http.Response, error) {
			requests++
			if requests > 1 {
				t.Errorf("CLI followed an action-description redirect to %s", request.URL)
			}
			return &http.Response{
				StatusCode: http.StatusFound, Header: http.Header{"Location": []string{"http://redirect.invalid/api/actions/session.delete"}},
				Body: io.NopCloser(strings.NewReader(`{"action":{"name":"session.delete","risk":"R4","refusalReceipt":true}}`)),
			}, nil
		})
	if code != 1 || requests != 1 || !strings.Contains(output, "ACTION_TRANSPORT") {
		t.Fatalf("redirected action description was trusted: exit=%d requests=%d output=%q", code, requests, output)
	}
}

func TestUnitCLIR4RefusalPostDoesNotFollowRedirect(t *testing.T) {
	requests := 0
	code, output, _ := runCLIR4WithTransport(t, "http://127.0.0.1:8787", []string{"session", "delete", "target-session", "--yes", "--json"},
		func(request *http.Request) (*http.Response, error) {
			requests++
			if requests == 1 {
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
					Body: io.NopCloser(strings.NewReader(`{"action":{"name":"session.delete","risk":"R4","refusalReceipt":true,"params":{"required":["id"],"properties":{"id":{"type":"string"}}}}}`))}, nil
			}
			if request.Method != http.MethodPost || request.URL.Host != "127.0.0.1:8787" {
				t.Errorf("unexpected refusal request: %s %s", request.Method, request.URL)
			}
			return &http.Response{StatusCode: http.StatusFound,
				Header: http.Header{"Location": []string{"http://redirect.invalid/destructive-endpoint"}},
				Body:   io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
		},
	)
	if code != 4 || requests != 2 || !strings.Contains(output, "DENIED_R4_AUDIT_UNCONFIRMED") {
		t.Fatalf("refusal redirect was followed or accepted: exit=%d requests=%d output=%q", code, requests, output)
	}
}

func TestUnitCLIR4RefusalReceiptRequiresExplicitCapabilityAndLoopback(t *testing.T) {
	for _, tc := range []struct {
		name, baseURL, description string
		wantPost                   bool
	}{
		{"missing capability", "http://127.0.0.1:8787", `{"name":"session.delete","risk":"R4"}`, false},
		{"https localhost", "https://localhost:8787", `{"name":"session.delete","risk":"R4","refusalReceipt":true}`, true},
		{"IPv6 loopback", "http://[::1]:8787", `{"name":"session.delete","risk":"R4","refusalReceipt":true}`, true},
		{"userinfo", "http://user@127.0.0.1:8787", `{"name":"session.delete","risk":"R4","refusalReceipt":true}`, false},
		{"query", "http://127.0.0.1:8787?token=x", `{"name":"session.delete","risk":"R4","refusalReceipt":true}`, false},
		{"fragment", "http://127.0.0.1:8787#target", `{"name":"session.delete","risk":"R4","refusalReceipt":true}`, false},
		{"remote host", "https://service.example.test", `{"name":"session.delete","risk":"R4","refusalReceipt":true}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			transport := func(request *http.Request) (*http.Response, error) {
				requests++
				if requests == 1 {
					return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"action":` + tc.description + `}`))}, nil
				}
				if !tc.wantPost {
					t.Errorf("untrusted/legacy endpoint received refusal POST %s", request.URL)
				}
				return &http.Response{StatusCode: http.StatusForbidden, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"ok":false,"error":{"code":"DENIED_R4"}}`))}, nil
			}
			code, output, _ := runCLIR4WithTransport(t, tc.baseURL, []string{"session", "delete", "target", "--yes", "--json"}, transport)
			if tc.wantPost {
				if code != 4 || requests != 2 || !strings.Contains(output, `"code":"DENIED_R4"`) {
					t.Fatalf("trusted refusal = exit %d, requests %d, output %q", code, requests, output)
				}
			} else if code != 4 || requests != 1 || !strings.Contains(output, `"code":"DENIED_R4"`) {
				t.Fatalf("refusal receipt was not kept local: exit %d, requests %d, output %q", code, requests, output)
			}
		})
	}
}

func TestUnitCLIR4RefusalReceiptReportsTransportAndMalformedDenial(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		body      string
		want      string
		transport error
	}{
		{name: "wrong server denial code", status: http.StatusForbidden, body: `{"error":{"code":"DENIED_NEVER"}}`, want: "DENIED_R4_AUDIT_UNCONFIRMED"},
		{name: "audit service error", status: http.StatusServiceUnavailable, body: `{"error":{"code":"DENIED_R4_AUDIT_UNAVAILABLE"}}`, want: "DENIED_R4_AUDIT_UNCONFIRMED"},
		{name: "offline after description", want: "DENIED_R4_AUDIT_UNAVAILABLE", transport: errors.New("connection refused")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			code, output, _ := runCLIR4WithTransport(t, "http://127.0.0.1:8787", []string{"session", "delete", "target", "--yes", "--json"},
				func(request *http.Request) (*http.Response, error) {
					requests++
					if requests == 1 {
						return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"action":{"name":"session.delete","risk":"R4","refusalReceipt":true,"params":{"required":["id"],"properties":{"id":{"type":"string"}}}}}`))}, nil
					}
					if tc.transport != nil {
						return nil, tc.transport
					}
					return &http.Response{StatusCode: tc.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.body))}, nil
				})
			if code != 4 || !strings.Contains(output, tc.want) || requests != 2 {
				t.Fatalf("unconfirmed refusal = exit %d requests %d output %q; want %s", code, requests, output, tc.want)
			}
		})
	}
}

func runCLIR4WithTransport(t *testing.T, baseURL string, args []string, transport sol30RoundTrip) (int, string, string) {
	t.Helper()
	t.Setenv("SIMO_BASE_URL", baseURL)
	directory := t.TempDir()
	stdout, err := os.Create(filepath.Join(directory, "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	defer stdout.Close()
	stderr, err := os.Create(filepath.Join(directory, "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	oldOut, oldErr, oldTransport := os.Stdout, os.Stderr, http.DefaultTransport
	t.Cleanup(func() {
		os.Stdout, os.Stderr, http.DefaultTransport = oldOut, oldErr, oldTransport
	})
	os.Stdout, os.Stderr, http.DefaultTransport = stdout, stderr, transport
	code := runCLI(args)
	read := func(file *os.File) string {
		t.Helper()
		data, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	return code, read(stdout), read(stderr)
}
