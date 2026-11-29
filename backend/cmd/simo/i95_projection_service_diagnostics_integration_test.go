package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestIntegrationI95ProjectionServingBoundsAccessLogAndKeepsReadOnlyDiagnostics(t *testing.T) {
	cfg := i95IsolatedConfig(t, "-access-log=true", "-debug")
	var captured i95LogCapture
	application, err := buildApp(t.Context(), cfg, slog.New(slog.NewJSONHandler(&captured, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Close() })
	if err := application.registry.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(application.handler)
	t.Cleanup(server.Close)
	site := i95LiveSite{app: application, Server: server}

	const headerSuffix = "private-session-trailing-data"
	const filterSuffix = "private-filter-trailing-data"
	const ignoredQuery = "private-query-field"
	const authorization = "private-auth-header"
	headerPrefix := "team." + strings.Repeat("x", 59)
	filterPrefix := "batch:" + strings.Repeat("y", 58)
	const taskPath = "/api/tasks"
	q := url.Values{
		"batchId": {filterPrefix + filterSuffix},
		"limit":   {"5"},
		"token":   {ignoredQuery},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+taskPath+"?"+q.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Session-Id", headerPrefix+headerSuffix)
	req.Header.Set("Authorization", "Bearer "+authorization)
	response, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	var taskList struct{ Tasks []json.RawMessage }
	if err != nil || response.StatusCode != http.StatusOK || json.Unmarshal(body, &taskList) != nil ||
		taskList.Tasks == nil || len(taskList.Tasks) != 0 {
		t.Fatalf("task filter did not preserve the normal array response: %d %s (%v)", response.StatusCode, body, err)
	}
	const diagnosticPath = "/api/debug/runtime"
	diagnostic := i95Decode[struct{ SessionID string }](t,
		i95HTTP(t, site, http.MethodGet, diagnosticPath+"?sessionId=main", nil, http.StatusOK))
	if diagnostic.SessionID != "main" {
		t.Fatalf("operator could not read scoped runtime diagnostics: %+v", diagnostic)
	}

	type entry struct {
		Message   string `json:"msg"`
		Path      string `json:"path"`
		Method    string `json:"method"`
		Status    int    `json:"status"`
		SessionID string `json:"session_id"`
		Query     string `json:"query"`
	}
	reads := func(snapshot string) map[string]entry {
		result := make(map[string]entry)
		for line := range strings.SplitSeq(strings.TrimSpace(snapshot), "\n") {
			var log entry
			if json.Unmarshal([]byte(line), &log) == nil && log.Message == "http_access" {
				result[log.Path] = log
			}
		}
		return result
	}
	i95Await(t, "access records for task and diagnostic reads", func() bool {
		all := reads(captured.snapshot())
		return all[taskPath].Status != 0 && all[diagnosticPath].Status != 0
	})
	snapshot := captured.snapshot()
	logs := reads(snapshot)
	taskLog, diagnosticLog := logs[taskPath], logs[diagnosticPath]
	if taskLog.Status != http.StatusOK || taskLog.Method != http.MethodGet || taskLog.SessionID != headerPrefix ||
		taskLog.Query != "limit=5&batchId="+filterPrefix ||
		diagnosticLog.Status != http.StatusOK || diagnosticLog.Method != http.MethodGet || diagnosticLog.SessionID != "main" || diagnosticLog.Query != "" {
		t.Fatalf("access logs omitted permitted context or exceeded its 64-byte bound: %v", logs)
	}
	for _, marker := range []string{headerSuffix, filterSuffix, ignoredQuery, authorization} {
		if strings.Contains(snapshot, marker) {
			t.Fatalf("access log exposed excluded metadata: %s", snapshot)
		}
	}
}

func TestIntegrationI95ProjectionRuntimeDiagnosticsRetainIndependentHistoryDuringRepair(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t, "-debug"))
	other := i95Decode[struct{ Session struct{ ID string } }](t,
		i95HTTP(t, site, http.MethodPost, "/api/sessions",
			map[string]any{"title": "Restored warehouse records", "draft": false}, http.StatusCreated)).Session.ID
	if other == "" || other == "main" {
		t.Fatalf("invalid comparison session %q", other)
	}
	// An imported runtime journal can restore checkpoints and recovery
	// actions separately. The public diagnostic reader must keep their ownership.
	for _, row := range []struct{ session, checkpoint, recovery string }{
		{"main", "legacy-checkpoint", "legacy-recovery"},
		{other, "other-checkpoint", "other-recovery"},
	} {
		i95ExecSQL(t, site.db, `INSERT INTO runtime_checkpoints(id,scope,ref_id,attempt,at,event_seq,state_json,reason,created_at)
			VALUES (?,'session',?,1,32,0,'{}','restored_snapshot',32)`, row.checkpoint, row.session)
		i95ExecSQL(t, site.db, `INSERT INTO recovery_actions(id,at,scope,ref_id,action,detail_json,event_seq)
			VALUES (?,33,'session',?,'recovered','{}',0)`, row.recovery, row.session)
	}
	type item struct{ ID, RefID string }
	type diagnostic struct {
		Checkpoints []item
		Recoveries  []item
	}
	const path = "/api/debug/runtime?sessionId=main"
	read := func() diagnostic {
		t.Helper()
		return i95Decode[diagnostic](t, i95HTTP(t, site, http.MethodGet, path, nil, http.StatusOK))
	}
	checkpoint := item{ID: "legacy-checkpoint", RefID: "main"}
	recovery := item{ID: "legacy-recovery", RefID: "main"}
	checkComplete := func() {
		t.Helper()
		result := read()
		if len(result.Checkpoints) != 1 || result.Checkpoints[0] != checkpoint ||
			len(result.Recoveries) != 1 || result.Recoveries[0] != recovery {
			t.Fatalf("restored diagnostics gave the wrong scoped durable records: %+v", result)
		}
	}
	checkComplete()

	i95ExecSQL(t, site.db, "ALTER TABLE recovery_actions RENAME TO offline_recovery_history")
	if result := read(); len(result.Checkpoints) != 1 || result.Checkpoints[0] != checkpoint {
		t.Fatalf("independent checkpoint became unreadable during journal repair: %+v", result)
	}
	i95ExecSQL(t, site.db, "ALTER TABLE offline_recovery_history RENAME TO recovery_actions")
	checkComplete()
}
