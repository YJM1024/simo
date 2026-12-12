package chat

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	coreaction "simo/internal/core/action"
	"simo/internal/core/eventlog"
	coresession "simo/internal/core/session"
)

func TestUnitNeverPolicyRefusalChecksAuthoritySessionAndCurrentPolicy(t *testing.T) {
	f := unitLoop(t)
	const route = "/api/actions/workflow.start/refusal?sessionId=owner"
	mux := http.NewServeMux()
	f.m.Register(mux)
	sol30Request(t, f.m, "POST", route, "", "", 403)
	p9RawRequest(t, mux, "POST", route, nil, 503)
	f.m.sessions = unitP9Sessions{err: coresession.ErrNotFound}
	p9RawRequest(t, mux, "POST", route, nil, 404)
	f.m.sessions = unitP9Sessions{session: coresession.Session{ID: "owner"}}
	p9RawRequest(t, mux, "POST", route, nil, 409)
	f.m.perms.set("owner", permissionSettings{Approval: approvalNever, Sandbox: sandboxReadOnly})
	p9RawRequest(t, mux, "POST", route, []byte(`{"title":"a plan"}`), 400)
	p9RawRequest(t, mux, "POST", route+"&sessionId=second", nil, 400)
	p9RawRequest(t, mux, "POST", "/api/actions/session.delete/refusal?sessionId=owner", nil, 400)
	if len(f.events.entries) != 0 {
		t.Fatal("invalid receipt request recorded an action", f.events.entries)
	}
	for _, failure := range []string{"", eventlog.TypeActionExecuted} {
		f.events.fail = failure
		reply := p9RawRequest(t, mux, "POST", route, nil, 403)
		sol30ErrorCode(t, reply, "DENIED_NEVER")
		if reply["auditRecorded"] != (failure == "") || len(f.events.entries) != 1 {
			t.Fatal(reply, f.events.entries)
		}
	}
	f.m.events = nil
	if reply := p9RawRequest(t, mux, "POST", route, nil, 403); reply["auditRecorded"] != false {
		t.Fatal(reply)
	}
}

func TestUnitNeverPolicyChangeBeforeClaimHasOneRefusalAndNoApproval(t *testing.T) {
	f := unitLoop(t)
	const scope = "main"
	def, _ := coreaction.Find("workflow.start")
	if f.m.currentPermissions(scope).Approval == approvalNever {
		t.Fatal("invalid initial policy")
	}
	// The operator changes policy after the initial HTTP check and before
	// the second check next to the approval claim. No SQL is expected.
	f.m.perms.set(scope, permissionSettings{Approval: approvalNever, Sandbox: sandboxWorkspaceWrite})
	r := httptest.NewRequest("POST", "/api/actions/workflow.start", nil)
	w := httptest.NewRecorder()
	retry := f.m.executeKeyedApprovalAction(w, r, def, scope, map[string]any{"title": "Private notes", "idempotencyKey": "same-attempt"}, "http", false)
	if retry || w.Code != 403 || !strings.Contains(w.Body.String(), "DENIED_NEVER") || len(f.events.entries) != 1 || f.events.entries[0].typ != eventlog.TypeActionExecuted {
		t.Fatal(retry, w.Code, w.Body, f.events.entries)
	}
	audit := f.events.entries[0].data.(map[string]any)
	if len(audit) != 5 || audit["decision"] != "deny" || audit["reason"] != "DENIED_NEVER" || audit["sessionId"] != scope || audit["action"] != def.Name || audit["risk"] != "R3" {
		t.Fatal(audit)
	}
}
