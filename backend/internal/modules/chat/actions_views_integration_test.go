package chat

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestIntegrationActionViewReadersMatchTheSameSessionAndSelectedRevision(t *testing.T) {
	_, mux := setupWorkbench(t)
	const id = "view-overview"
	save := func(session, page, title string) {
		t.Helper()
		schema := workbenchSchema()
		schema["title"] = title
		workbenchRequest(t, mux, "POST", "/api/actions/ui.set_view", map[string]any{"sessionId": session, "pageId": page, "mode": "create", "schema": schema, "reason": "工作台检查"}, 200)
	}
	save("owner", id, "original")
	save("other", "view-private", "private")
	next := workbenchSchema()
	next["title"] = "updated"
	workbenchRequest(t, mux, "POST", "/api/actions/ui.set_view", map[string]any{"sessionId": "owner", "pageId": id, "mode": "replace", "schema": next, "baseVersion": 1, "reason": "修改标题"}, 200)
	for _, tc := range []struct {
		action, path string
		fields       []string
	}{
		{"ui.list_views", "", []string{"total", "views"}},
		{"ui.get_view", "/" + id, []string{"sessionId", "version", "schema"}},
		{"ui.view.versions", "/" + id + "/versions", []string{"versions", "total"}},
		{"ui.view.version", "/" + id + "/versions/1", []string{"version", "schema", "createdAt", "baseVersion"}},
	} {
		want := workbenchRequest(t, mux, "GET", "/api/views"+tc.path+"?sessionId=owner", nil, 200)
		args := map[string]any{"sessionId": "owner", "pageId": id, "version": 1}
		got := workbenchRequest(t, mux, "POST", "/api/actions/"+tc.action, args, 200)["data"].(map[string]any)
		for _, key := range tc.fields {
			if got[key] == nil || !reflect.DeepEqual(got[key], want[key]) {
				t.Fatalf("%s: %s differs from GET: %+v vs %+v", tc.action, key, got, want)
			}
		}
		if tc.action == "ui.list_views" {
			if got["total"] != float64(1) {
				t.Fatalf("foreign view included: %+v", got)
			}
			continue
		}
		args["sessionId"] = "other"
		workbenchRequest(t, mux, "POST", "/api/actions/"+tc.action, args, 403)
	}
	for _, bad := range []any{0, -1, 1.5, "invalid"} {
		workbenchRequest(t, mux, "POST", "/api/actions/ui.view.version", map[string]any{"sessionId": "owner", "pageId": id, "version": bad}, 400)
	}
	workbenchRequest(t, mux, "POST", "/api/actions/ui.view.versions", map[string]any{"sessionId": "owner"}, 400)
	workbenchRequest(t, mux, "POST", "/api/actions/ui.view.version", map[string]any{"sessionId": "owner", "pageId": id, "version": 3}, 404)
}

func TestIntegrationActionMetricsUseBothDashboardPathsAndRespectAgentScope(t *testing.T) {
	m, mux := setupWorkbench(t)
	mux.HandleFunc("GET /api/metrics", m.handleMetrics)
	mux.HandleFunc("GET /api/metrics/dashboard", m.handleMetrics)
	if err := m.store.Write(t.Context(), func(tx *sql.Tx) error {
		for _, q := range []string{
			"CREATE TABLE tasks(id TEXT PRIMARY KEY, session_id TEXT, status TEXT, attempt INTEGER, created_at INTEGER, updated_at INTEGER)",
			"CREATE TABLE sessions(id TEXT PRIMARY KEY,title TEXT,archived INTEGER,created_at INTEGER)",
			"INSERT INTO sessions VALUES('owner','My session',0,1),('other','Private session',0,1)",
		} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		at := time.Now().Add(-time.Minute).UnixMilli()
		_, err := tx.Exec("INSERT INTO tasks VALUES ('home','owner','done',1,?,?),('foreign','other','queued',1,?,?)", at, at, at, at)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	operator := func(raw string, status int) map[string]any {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/actions/system.metrics", strings.NewReader(raw))
		req.RemoteAddr = "127.0.0.1:4000"
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%d %s", res.Code, res.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	result := operator(`{"window":"30d","timezone":"UTC"}`, 200)["data"].(map[string]any)
	for _, path := range []string{"/api/metrics?range=30d&tz=UTC", "/api/metrics/dashboard?window=30d&timezone=UTC"} {
		get := workbenchRequest(t, mux, "GET", path, nil, 200)
		for _, key := range []string{"range", "timezone", "totals", "sessions", "tables", "taskQuality"} {
			if result[key] == nil || !reflect.DeepEqual(get[key], result[key]) {
				t.Fatalf("metrics %s mismatch: %+v vs %+v", key, result[key], get[key])
			}
		}
	}
	if result["totals"].(map[string]any)["tasks"] != float64(2) {
		t.Fatalf("operator saw incomplete total: %+v", result)
	}
	raw, err := m.executeAction(t.Context(), "owner", "system.metrics", map[string]any{"range": "30d", "tz": "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	agent := raw.(metricsPayload)
	if agent.Totals.Tasks != 1 || agent.Sessions.Total != 1 {
		t.Fatalf("agent saw a foreign session: %+v", agent)
	}
	for body, code := range map[string]string{`{"range":"2d"}`: "invalid_range", `{"tz":"Invalid/Zone"}`: "invalid_timezone"} {
		sol30ErrorCode(t, operator(body, 400), code)
	}
}
