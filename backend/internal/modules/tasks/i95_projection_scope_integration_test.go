package tasks_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
	"simo/internal/modules/tasks"
)

func TestIntegrationI95ProjectionUnavailableScopesReturnNoTaskOrDeliveryData(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("在册任务")
	task := s.launch(owner)
	const absent = "unknown-at-first"
	work := "/api/sessions/" + owner + "/tasks"
	missing := "/api/sessions/" + absent
	original := s.request("GET", work+"/"+task.ID, nil, 200).Task

	check := func(method, path, body string, status int, expected string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:2110"
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s got %d, want %d: %s", method, path, w.Code, status, w.Body.String())
		}
		var response map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if expected != "" && response["code"] != expected {
			t.Fatalf("%s returned wrong error: %v", path, response)
		}
		for _, field := range []string{"task", "tasks", "nodes", "edges", "groups", "deliverables", "traces", "artifacts"} {
			if _, exists := response[field]; exists {
				t.Fatalf("%s exposed %s on failure: %s", path, field, w.Body.String())
			}
		}
	}
	for _, item := range []struct{ read, code string }{
		{missing + "/tasks", "task_not_found"},
		{missing + "/tasks/graph", "task_not_found"},
		{missing + "/deliverables", "task_not_found"},
		{missing + "/tasks/" + task.ID, "task_not_found"},
	} {
		check("GET", item.read, "", 404, item.code)
	}
	check("POST", missing+"/tasks", `{"title":"不产生任务"}`, 404, "task_not_found")
	for _, action := range []string{"cancel", "retry", "confirmation", "resume"} {
		check("POST", missing+"/tasks/"+task.ID+"/"+action, `{}`, 404, "task_not_found")
	}
	check("POST", work, `{"tasks":[`, 400, "invalid_task_mode")
	check("POST", work+"/"+task.ID+"/confirmation", `{"decision":`, 400, "invalid_task_status")
	check("GET", work+"/"+task.ID+"?traceLimit=501", "", 400, "invalid_task_limit")
	check("GET", work+"/"+task.ID+"?traceBefore=invalid", "", 400, "invalid_task_limit")
	check("GET", work+"?limit=101", "", 400, "invalid_task_limit")
	check("GET", "/api/sessions/"+owner+"/deliverables?limit=0", "", 400, "invalid_task_limit")

	if latest := s.request("GET", work+"/"+task.ID+"?traceBefore=0&traceLimit=1", nil, 200).Task; !reflect.DeepEqual(original, latest) {
		t.Fatalf("bad HTTP inputs changed stored task: before=%+v after=%+v", original, latest)
	}
	if count := s.number("SELECT COUNT(*) FROM tasks"); count != 1 {
		t.Fatalf("denied admissions produced extra rows: %d", count)
	}
}

func TestIntegrationI95ProjectionGraphAndTraceServedAfterStorageRestoration(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("可恢复的归档报告")
	base := "/api/sessions/" + owner + "/tasks"
	batch := convStoreRequest[coretask.BatchCreateResult](t, s, "POST", base, coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{
		{Title: "原始提取", Key: "collect", Steps: []string{"获取原始数据"}},
		{Title: "交付报表", Key: "deliver", DependsOn: []string{"collect"}},
	}}, http.StatusCreated)
	task := batch.Tasks[0]
	step := convStoreRequest[tasks.ConvDetail](t, s, "GET", base+"/"+task.ID, nil, 200).Steps[0]
	planSQL(t, s, `INSERT INTO task_traces(id,task_id,step_id,seq,category,text,at) VALUES('archived-trace',?, ?, 1,'observe','回执 91',5)`, task.ID, step.ID)
	// An unavailable session catalogue prevents task reads until it is restored.
	planSQL(t, s, "ALTER TABLE sessions RENAME TO unavailable_session_catalog")
	modernDetail := i95TaskHTTP(t, s, "GET", base+"/"+task.ID, "", 500, map[string]string{"Accept": "application/vnd.simo.task-detail+json"})
	planSQL(t, s, "ALTER TABLE unavailable_session_catalog RENAME TO sessions")
	planSQL(t, s, "ALTER TABLE task_artifacts RENAME TO unavailable_legacy_artifacts")
	legacyDetail := i95TaskHTTP(t, s, "GET", "/api/tasks/"+task.ID+"?sessionId="+url.QueryEscape(owner), "", 500, nil)
	for _, w := range []*httptest.ResponseRecorder{modernDetail, legacyDetail} {
		if strings.Contains(w.Body.String(), task.Title) || strings.Contains(w.Body.String(), task.ID) || strings.Contains(w.Header().Get("Content-Type"), "vnd.simo") {
			t.Fatalf("storage fault leaked task data or serialized as negotiated missing: %s", w.Body.String())
		}
	}
	planSQL(t, s, "ALTER TABLE unavailable_legacy_artifacts RENAME TO task_artifacts")
	// Failed graph reads preserve the stored graph and must recover without
	// creating a second user batch or a placeholder graph.
	planSQL(t, s, "ALTER TABLE task_deps RENAME TO unavailable_edges")
	i95TaskHTTP(t, s, "GET", base+"/graph?batchId="+batch.BatchID, "", 500, nil)
	planSQL(t, s, "ALTER TABLE unavailable_edges RENAME TO task_deps")
	graph := convStoreRequest[tasks.ConvGraph](t, s, "GET", base+"/graph?batchId="+batch.BatchID, nil, 200)
	if graph.Total != 2 || len(graph.Edges) != 1 || graph.Edges[0].From != task.ID || graph.Edges[0].To != batch.Tasks[1].ID {
		t.Fatalf("restored dependency read returned %+v", graph)
	}
	restored := convStoreRequest[tasks.ConvDetail](t, s, "GET", base+"/"+task.ID+"?traceLimit=1", nil, 200)
	if restored.Task.ID != task.ID || len(restored.Traces) != 1 || restored.Traces[0].StepID != step.ID || restored.Traces[0].Text != "回执 91" {
		t.Fatalf("restored details disagree with committed trace: %+v", restored)
	}
}

func TestIntegrationI95ProjectionImportedGraphNeverPublishesPartialDependencies(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("迁移依赖图")
	route := "/api/sessions/" + owner + "/tasks"
	batch := convStoreRequest[coretask.BatchCreateResult](t, s, "POST", route, coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{
		{Key: "a", Title: "营业凭证"},
		{Key: "b", Title: "税务凭证"},
		{Key: "c", Title: "汇总", DependsOn: []string{"a", "b"}, JoinMode: "any"},
	}}, 201)
	target := route + "/graph?batchId=" + batch.BatchID
	if first := convStoreRequest[tasks.ConvGraph](t, s, "GET", target, nil, 200); first.Total != 3 || len(first.Edges) != 2 {
		t.Fatalf("initial graph had no shared dependent: %+v", first)
	}
	i95TaskHTTP(t, s, "GET", route+"/graph?batchId=unsupported-import", "", 400, nil)
	planSQL(t, s, "ALTER TABLE task_deps RENAME TO valid_project_edges")
	for _, value := range []string{"NULL", `json_extract('damaged just before importing the second record', '$')`} {
		// The earliest prerequisite remains valid. The second persisted
		// prerequisite has an unreadable legacy join mode.
		planSQL(t, s, `CREATE VIEW task_deps AS SELECT task_id, dep_id, created_at,
			CASE WHEN dep_id='`+batch.Tasks[1].ID+`' THEN `+value+` ELSE join_mode END AS join_mode
			FROM valid_project_edges`)
		w := i95TaskHTTP(t, s, "GET", target, "", 500, nil)
		for _, text := range []string{batch.Tasks[0].ID, "nodes", "edges", "layers"} {
			if strings.Contains(w.Body.String(), text) {
				t.Fatalf("failed graph published incomplete result: %s", w.Body.String())
			}
		}
		planSQL(t, s, "DROP VIEW task_deps")
	}
	planSQL(t, s, "ALTER TABLE valid_project_edges RENAME TO task_deps")
	fixed := convStoreRequest[tasks.ConvGraph](t, s, "GET", target, nil, 200)
	if fixed.Total != 3 || len(fixed.Edges) != 2 || len(fixed.Layers) != 2 || len(fixed.Layers[1].NodeIDs) != 1 || fixed.Layers[1].NodeIDs[0] != batch.Tasks[2].ID {
		t.Fatalf("restored graph lost dependency ordering: %+v", fixed)
	}
	for _, edge := range fixed.Edges {
		if edge.JoinMode != "any" || edge.To != batch.Tasks[2].ID {
			t.Fatalf("restored graph exposed a different dependency: %+v", edge)
		}
	}
}
