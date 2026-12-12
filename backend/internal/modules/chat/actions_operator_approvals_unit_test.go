package chat

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
)

func TestUnitOperatorApprovalReadRequiresAuthorityBeforeAnyLookup(t *testing.T) {
	f := unitLoop(t)
	for _, name := range []string{"permission.approvals", "permission.approval.get"} {
		if _, err := f.m.executeAction(t.Context(), "main", name, map[string]any{"id": "appr-unit"}); err == nil || err.(*actionError).Code != "OPERATOR_REQUIRED" {
			t.Fatal(name, err)
		}
		path := "/api/actions/" + name
		sol30ErrorCode(t, sol30Request(t, f.m, "POST", path, `{"id":"appr-unit"}`, "", 403), "OPERATOR_REQUIRED")
		for _, raw := range []string{`{"sessionId":""}`, `{"sessionId":"owner","session":"other"}`} {
			sol30ErrorCode(t, sol30Request(t, f.m, "POST", path, raw, sol30Loopback, 400), "INVALID_ACTION_ARGS")
		}
		f.sql.ExpectQuery("FROM approvals WHERE").WillReturnError(errors.New("private storage path"))
		err := sol30ErrorCode(t, sol30Request(t, f.m, "POST", path, `{"id":"appr-unit"}`, sol30Loopback, 503), "APPROVAL_UNAVAILABLE")
		if strings.Contains(stringArg(err, "message"), "private") {
			t.Fatal(err)
		}
	}
	f.sql.ExpectQuery("FROM approvals WHERE session_id =").WithArgs("owner").WillReturnRows(sol30ApprovalRows("read", "{}", "owner", "", 0))
	got := sol30Request(t, f.m, "POST", "/api/actions/permission.approvals", `{"session":"owner"}`, sol30Loopback, 200)
	if rows := got["data"].([]any); len(rows) != 1 || rows[0].(map[string]any)["id"] != "appr-unit" {
		t.Fatal(got)
	}
	for _, scope := range []string{"owner", "other", "absent"} {
		query := f.sql.ExpectQuery("FROM approvals WHERE id =").WithArgs("appr-unit")
		if scope == "absent" {
			query.WillReturnError(sql.ErrNoRows)
		} else {
			query.WillReturnRows(sol30ApprovalRows("read", "{}", "owner", "", 0))
		}
		status := 404
		if scope == "owner" {
			status = 200
		}
		got = sol30Request(t, f.m, "POST", "/api/actions/permission.approval.get", `{"id":"appr-unit","sessionId":"`+scope+`"}`, sol30Loopback, status)
		if status == 404 {
			sol30ErrorCode(t, got, "APPROVAL_NOT_FOUND")
		} else if got["data"].(map[string]any)["id"] != "appr-unit" {
			t.Fatal(got)
		}
	}
}
