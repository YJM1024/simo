package sessions

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"simo/internal/core/eventlog"
	corespec "simo/internal/core/spec"
)

func TestIntegrationI95DebugSpecLocalPeerGatePreservesSessionAndAudit(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	session := a.create(t, "main", "签收单交付规格", false)
	// Both connections use loopback transport. Only the second service boundary
	// supplies a documentation-range peer identity to the registered handler.
	remote := &i95SessionApp{server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "192.0.2.32:50432"
		a.server.Config.Handler.ServeHTTP(w, r)
	}))}
	t.Cleanup(remote.server.Close)
	query := "?sessionId=" + session.ID
	const deniedMessage = "debug 端点仅允许本机访问"
	deny := func(method, path, payload string) {
		t.Helper()
		var response struct {
			OK    bool
			Error string
			Spec  *corespec.Spec
		}
		remote.request(t, method, path, payload, http.StatusForbidden, &response)
		if response.OK || response.Error != deniedMessage || response.Spec != nil {
			t.Fatalf("unexpected rejection or spec disclosure: %+v", response)
		}
	}
	read := func() corespec.Spec {
		t.Helper()
		var response struct {
			OK   bool
			Spec corespec.Spec
		}
		a.request(t, http.MethodGet, "/api/debug/spec"+query, "", http.StatusOK, &response)
		if !response.OK || response.Spec.SessionID != session.ID {
			t.Fatalf("loopback request lost its session: %+v", response)
		}
		return response.Spec
	}
	journal := func() []eventlog.Event {
		t.Helper()
		events, err := a.journal.Replay(t.Context(), 0)
		if err != nil {
			t.Fatal(err)
		}
		return events
	}
	projection := func(wantStatus string, revision int) {
		t.Helper()
		var got struct {
			SessionID, Status string
			Revision          int
		}
		a.request(t, http.MethodGet, "/api/sessions/"+session.ID+"/spec-projection", "", http.StatusOK, &got)
		if got.SessionID != session.ID || got.Status != wantStatus || got.Revision != revision {
			t.Fatalf("ordinary session projection drifted from the committed spec: %+v / expected %s revision %d", got, wantStatus, revision)
		}
	}
	initial, events := read(), journal()
	for _, route := range []string{"/api/debug/spec", "/api/debug/specs"} {
		deny(http.MethodGet, route+query, "")
	}
	if initial.Status != corespec.StatusDraft || initial.Version != 1 || !reflect.DeepEqual(read(), initial) || !reflect.DeepEqual(journal(), events) {
		t.Fatalf("a refused read altered the initial session or audit: %+v", initial)
	}
	projectionStatus := "draft"
	for _, operation := range []struct {
		route, fields, status, executor, eventType string
	}{
		{"transition", `"to":"confirmed","reason":"已确认清单","actor":"owner"`, corespec.StatusConfirmed, corespec.ExecutorTaskNPC, eventlog.TypeSpecStateChanged},
		{"reopen", `"reason":"补充留档照片","actor":"owner"`, corespec.StatusExecuting, corespec.ExecutorTaskNPC, eventlog.TypeSpecReopened},
		{"executor", `"agentId":"simo"`, corespec.StatusExecuting, corespec.ExecutorSimo, eventlog.TypeSpecUpdated},
	} {
		before, audit := read(), journal()
		beforeTransitions := i95RowCount(t, a, `SELECT count(*) FROM spec_transitions WHERE session_id=?`, session.ID)
		path := "/api/debug/spec/" + operation.route
		body := fmt.Sprintf(`{"sessionId":%q,%s}`, session.ID, operation.fields)
		deny(http.MethodPost, path, body)
		if got := read(); !reflect.DeepEqual(got, before) || !reflect.DeepEqual(journal(), audit) ||
			i95RowCount(t, a, `SELECT count(*) FROM spec_transitions WHERE session_id=?`, session.ID) != beforeTransitions {
			t.Fatalf("rejected %s changed a stored version, transition or event: %+v / %+v", operation.route, before, got)
		}
		projection(projectionStatus, before.Version)
		var receipt struct {
			OK   bool
			Spec corespec.Spec
		}
		a.request(t, http.MethodPost, path, body, http.StatusOK, &receipt)
		after := read()
		if !receipt.OK || !reflect.DeepEqual(receipt.Spec, after) || after.Version != before.Version+1 ||
			after.Status != operation.status || after.ExecutorAgentID != operation.executor {
			t.Fatalf("same loopback request failed to commit the expected state: %+v / %+v", receipt, after)
		}
		projectionStatus = "active"
		projection(projectionStatus, after.Version)
		published := journal()
		if len(published) != len(audit)+1 || published[len(audit)].Type != operation.eventType {
			t.Fatalf("committed %s did not publish a single matching audit event: %+v", operation.route, published)
		}
		var event struct {
			SessionID           string
			Version, NewVersion int
		}
		if err := json.Unmarshal(published[len(audit)].Payload, &event); err != nil || event.SessionID != session.ID ||
			(event.Version != after.Version && event.NewVersion != after.Version) {
			t.Fatalf("audit does not identify the committed session and revision: %+v / %v", event, err)
		}
	}
}

func TestIntegrationI95DebugSpecArchiveGateReadFailureDoesNotPublishAnAllowedResult(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	session := a.create(t, "main", "历史签收规格", false)
	route := "/api/debug/spec?sessionId=" + session.ID
	var before map[string]any
	a.request(t, http.MethodGet, route, "", http.StatusOK, &before)
	// Restore a retained row whose imported spec ID differs from its canonical
	// session ID. The spec can still be found by session, but its gate cannot.
	id := before["spec"].(map[string]any)["id"].(string)
	a.exec(t, `UPDATE specs SET id='legacy-import-id' WHERE session_id=?`, session.ID)
	var failure map[string]any
	a.request(t, http.MethodGet, route, "", http.StatusInternalServerError, &failure)
	if failure["ok"] != false || failure["error"] != "canArchive 失败" || failure["spec"] != nil || failure["canArchive"] != nil ||
		i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=? AND archived=0`, session.ID) != 1 ||
		i95RowCount(t, a, `SELECT count(*) FROM events`) != 0 {
		t.Fatalf("broken archive gate returned authoritative partial read or affected the conversation: %#v", failure)
	}
	a.exec(t, `UPDATE specs SET id=? WHERE session_id=?`, id, session.ID)
	var after map[string]any
	a.request(t, http.MethodGet, route, "", http.StatusOK, &after)
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("repair changed the prior spec or archive result: %#v / %#v", before, after)
	}
}
