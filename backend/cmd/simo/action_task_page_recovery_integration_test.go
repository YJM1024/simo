package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"testing"
)

type taskPageRow struct {
	ID, SessionID, Title, Status string
}

type scopedTaskPage struct {
	Tasks      []taskPageRow
	Counts     map[string]int
	Total      int
	HasMore    bool
	NextBefore string
}

func taskReadAction(t *testing.T, site i95LiveSite, name string, args map[string]any, status int, code string) json.RawMessage {
	t.Helper()
	raw := i95HTTP(t, site, http.MethodPost, "/api/actions/"+name, args, status)
	reply := i95Decode[struct {
		OK    bool
		Data  json.RawMessage
		Error struct{ Code string }
	}](t, raw)
	if !reply.OK && code == "" || reply.Error.Code != code || (code != "" && (reply.OK || reply.Data != nil)) {
		t.Fatalf("%s unexpected envelope: %s", name, raw)
	}
	if code != "" && (bytes.Contains(raw, []byte("unavailable_task_history")) || bytes.Contains(raw, []byte("no such table"))) {
		t.Fatalf("%s exposed an internal storage error: %s", name, raw)
	}
	return reply.Data
}

func TestIntegrationTaskReadActionsKeepCursorCountsAndRecoverStoredGraph(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	session := r3Child(t, site, "任务分页复核")
	other := r3Child(t, site, "独立任务")
	// Historical terminal tasks share a timestamp. The stable tie-breaker
	// must produce each matching row once, even across distinct HTTP calls.
	for _, row := range []struct{ id, scope, title, status string }{
		{"task-page-a", session, "准备报告", "done"},
		{"task-page-b", session, "交付报告", "failed"},
		{"task-page-c", session, "已取消的旧草稿", "cancelled"},
		{"task-page-x", other, "其他会话的报告", "done"},
	} {
		i95ExecSQL(t, site.db, "INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at) VALUES(?,?,?,'generic',?,'{}',100,100)",
			row.id, row.scope, row.title, row.status)
	}
	i95ExecSQL(t, site.db, "INSERT INTO task_deps(task_id,dep_id,join_mode,created_at) VALUES('task-page-b','task-page-a','all',100)")
	pageArgs := map[string]any{"sessionId": session, "status": "done,cancelled", "limit": 1}
	first := i95Decode[scopedTaskPage](t, taskReadAction(t, site, "session.tasks", pageArgs, 200, ""))
	if len(first.Tasks) != 1 || first.Tasks[0].ID != "task-page-c" || first.Tasks[0].SessionID != session || first.Total != 2 ||
		first.Counts["all"] != 3 || first.Counts["done"] != 1 || first.Counts["failed"] != 2 || !first.HasMore || first.NextBefore == "" {
		t.Fatalf("incorrect filtered first page and whole-session counts: %+v", first)
	}
	pageArgs["before"] = first.NextBefore
	second := i95Decode[scopedTaskPage](t, taskReadAction(t, site, "session.tasks", pageArgs, 200, ""))
	route := "/api/sessions/" + session + "/tasks?status=done,cancelled&limit=1&before=" + url.QueryEscape(first.NextBefore)
	direct := i95Decode[scopedTaskPage](t, i95HTTP(t, site, "GET", route, nil, 200))
	if !reflect.DeepEqual(direct, second) || len(second.Tasks) != 1 || second.Tasks[0].ID != "task-page-a" || second.Total != 2 ||
		second.HasMore || second.NextBefore != "" || !reflect.DeepEqual(first.Counts, second.Counts) {
		t.Fatalf("incorrect second page or different result from its HTTP route: action=%+v direct=%+v", second, direct)
	}
	type taskGraph struct {
		Nodes []struct {
			ID    string
			Layer int
		}
		Edges []struct{ From, To, Style string }
		Total int
	}
	graphArgs := map[string]any{"sessionId": session}
	graph := i95Decode[taskGraph](t, taskReadAction(t, site, "task.graph", graphArgs, 200, ""))
	if graph.Total != 3 || len(graph.Nodes) != 3 || len(graph.Edges) != 1 || graph.Edges[0].From != "task-page-a" || graph.Edges[0].To != "task-page-b" || graph.Edges[0].Style != "solid" {
		t.Fatalf("graph did not retain the historical dependency: %+v", graph)
	}
	detailArgs := map[string]any{"sessionId": session, "taskId": "task-page-b", "traceLimit": 1}
	type detail struct{ Task taskPageRow }
	before := i95Decode[detail](t, taskReadAction(t, site, "session.task.get", detailArgs, 200, ""))
	if before.Task.SessionID != session || before.Task.ID != "task-page-b" || before.Task.Title != "交付报告" {
		t.Fatalf("incorrect historical task: %+v", before)
	}
	i95ExecSQL(t, site.db, "ALTER TABLE tasks RENAME TO unavailable_task_history")
	taskReadAction(t, site, "session.tasks", pageArgs, 500, "ACTION_INTERNAL")
	// An expired cursor may return an empty page, but a broken counts query
	// cannot be advertised as a healthy empty session.
	taskReadAction(t, site, "session.tasks", map[string]any{"sessionId": session, "before": "expired"}, 500, "ACTION_INTERNAL")
	taskReadAction(t, site, "session.task.get", detailArgs, 500, "ACTION_INTERNAL")
	taskReadAction(t, site, "task.graph", graphArgs, 500, "ACTION_INTERNAL")
	i95ExecSQL(t, site.db, "ALTER TABLE unavailable_task_history RENAME TO tasks")
	if got := i95Decode[scopedTaskPage](t, taskReadAction(t, site, "session.tasks", pageArgs, 200, "")); !reflect.DeepEqual(got, second) {
		t.Fatalf("repaired cursor lost its prior state: %+v / %+v", got, second)
	}
	if got := i95Decode[detail](t, taskReadAction(t, site, "session.task.get", detailArgs, 200, "")); got != before {
		t.Fatalf("repaired detail differs: %+v / %+v", got, before)
	}
	if got := i95Decode[taskGraph](t, taskReadAction(t, site, "task.graph", graphArgs, 200, "")); !reflect.DeepEqual(got, graph) {
		t.Fatalf("repaired graph differs: %+v / %+v", got, graph)
	}
}

func TestIntegrationTaskReadActionsRejectInvalidPageGraphAndTraceParameters(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	session := r3Child(t, site, "任务查询参数")
	for _, tc := range []struct {
		name, action string
		args         map[string]any
		code         string
	}{
		{"negative list limit", "session.tasks", map[string]any{"sessionId": session, "limit": -1}, "invalid_task_limit"},
		{"unsupported list status", "session.tasks", map[string]any{"sessionId": session, "status": "done,unknown"}, "invalid_task_status"},
		{"excessive trace limit", "session.task.get", map[string]any{"sessionId": session, "taskId": "unknown", "traceLimit": 501}, "invalid_task_limit"},
		{"negative trace cursor", "session.task.get", map[string]any{"sessionId": session, "taskId": "unknown", "traceBefore": -1}, "invalid_task_limit"},
		{"malformed graph batch", "task.graph", map[string]any{"sessionId": session, "batchId": "malformed"}, "invalid_argument"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			taskReadAction(t, site, tc.action, tc.args, http.StatusBadRequest, tc.code)
		})
	}
}
