package main

import (
	"errors"
	"net/http"
	"testing"
)

func TestUnitCLINeverPolicyChecksOnlyDedicatedReceiptAndPreservesLocalRefusal(t *testing.T) {
	const action = "/api/actions/workflow.start"
	for _, tc := range []struct {
		label          string
		status         int
		body, expected string
		offline        bool
	}{
		{"recorded", 403, `{"auditRecorded":true,"error":{"code":"DENIED_NEVER"}}`, "已记录拒绝审计", false},
		{"policy changed", 409, "", "已变化", false},
		{"unconfirmed", 403, `{"auditRecorded":false,"error":{"code":"DENIED_NEVER"}}`, "未确认", false},
		{"wrong refusal", 403, `{"auditRecorded":true,"error":{"code":"DENIED_R4"}}`, "未确认", false},
		{"malformed", 403, `{`, "未确认", false},
		{"offline", 0, "", "未确认", true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			receipt := sol30CLIExchange{method: "POST", path: action + "/refusal?sessionId=proposal", response: tc.body, status: tc.status, request: func(req *http.Request) {
				if req.Body != nil || req.ContentLength != 0 {
					t.Error("received business parameters")
				}
			}}
			if tc.offline {
				receipt.err = errors.New("offline")
			}
			code, out, _ := sol30RunCLIWithBaseURL(t, "http://127.0.0.1:8787", []string{"workflow", "start", "--session", "proposal", "--plan", "Private notes", "--json"},
				sol30Describe(action, `{"risk":"R3","policyRefusalReceipt":true}`),
				sol30CLIExchange{method: "GET", path: "/api/permissions?sessionId=proposal", status: 200, response: `{"permissions":{"approval":"never"}}`}, receipt)
			sol30CLIError(t, code, out, 4, "DENIED_NEVER", tc.expected)
		})
	}
}
