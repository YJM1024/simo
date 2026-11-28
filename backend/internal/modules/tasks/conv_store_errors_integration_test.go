package tasks_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
	"simo/internal/modules/tasks"
	"simo/internal/platform/llm"
)

func convStoreRequest[T any](t *testing.T, s *taskSite, method, path string, input any, want int) T {
	t.Helper()
	var body []byte
	if input != nil {
		var err error
		body, err = json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	r.RemoteAddr = "127.0.0.1:12345"
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s status %d, want %d: %s", method, path, w.Code, want, w.Body.String())
	}
	var result T
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestIntegrationConvStoreBatchRejectsInvalidWorkBeforeWritingAnything(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("提交验证")
	base := "/api/sessions/" + owner + "/tasks"
	task := coretask.BatchTaskInput{Title: "填报任务"}
	batch := func(items ...coretask.BatchTaskInput) coretask.BatchCreateInput {
		return coretask.BatchCreateInput{Tasks: items}
	}
	cases := []struct {
		name   string
		input  coretask.BatchCreateInput
		status int
		code   string
	}{
		{"absent task", batch(), 400, "invalid_task_mode"},
		{"too many tasks", batch(make([]coretask.BatchTaskInput, 13)...), 400, "task_batch_too_large"},
		{"blank title", batch(coretask.BatchTaskInput{Title: " "}), 400, "invalid_task_mode"},
		{"batch mode", coretask.BatchCreateInput{Title: task.Title, Mode: "other"}, 400, "invalid_task_mode"},
		{"row mode", batch(coretask.BatchTaskInput{Title: task.Title, Mode: "other"}), 400, "invalid_task_mode"},
		{"batch goal", coretask.BatchCreateInput{Title: task.Title, Goal: strings.Repeat("界", 2001)}, 413, "task_context_too_large"},
		{"row goal", batch(coretask.BatchTaskInput{Title: task.Title, Goal: strings.Repeat("界", 2001)}), 413, "task_context_too_large"},
		{"batch input count", coretask.BatchCreateInput{Title: task.Title, Inputs: make([]string, 21)}, 413, "task_context_too_large"},
		{"row input length", batch(coretask.BatchTaskInput{Title: task.Title, Inputs: []string{strings.Repeat("界", 501)}}), 413, "task_context_too_large"},
		{"batch constraint", coretask.BatchCreateInput{Title: task.Title, Constraints: []string{strings.Repeat("界", 501)}}, 413, "task_context_too_large"},
		{"row constraint", batch(coretask.BatchTaskInput{Title: task.Title, Constraints: make([]string, 21)}), 413, "task_context_too_large"},
		{"oversize receipt key", coretask.BatchCreateInput{Title: task.Title, ClientMutationID: strings.Repeat("x", 65)}, 413, "task_context_too_large"},
		{"too many steps", batch(coretask.BatchTaskInput{Title: task.Title, Steps: make([]string, 51)}), 400, "invalid_task_mode"},
		{"unknown join", batch(coretask.BatchTaskInput{Title: task.Title, JoinMode: "none"}), 400, "invalid_task_dependency"},
		{"duplicate key", batch(task, coretask.BatchTaskInput{Title: "第二项", Key: "t1"}), 400, "invalid_task_dependency"},
		{"absent dependency", batch(coretask.BatchTaskInput{Title: task.Title, DependsOn: []string{"missing"}}), 400, "invalid_task_dependency"},
		{"self dependency", batch(coretask.BatchTaskInput{Title: task.Title, DependsOn: []string{"t1"}}), 400, "invalid_task_dependency"},
		{"cycle", batch(coretask.BatchTaskInput{Title: "甲", DependsOn: []string{"t2"}}, coretask.BatchTaskInput{Title: "乙", DependsOn: []string{"t1"}}), 400, "invalid_task_dependency"},
	}
	eventsBefore := s.number("SELECT count(*) FROM events")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := convStoreRequest[taskResponse](t, s, "POST", base, tc.input, tc.status)
			if got.Code != tc.code || len(got.Tasks) != 0 {
				t.Fatalf("response %+v", got)
			}
		})
	}
	for _, table := range []string{"tasks", "task_steps", "task_deps", "task_batches", "messages"} {
		if n := s.number("SELECT count(*) FROM " + table); n != 0 {
			t.Fatalf("%d %s leaked from rejected inputs", n, table)
		}
	}
	if got := s.number("SELECT count(*) FROM events"); got != eventsBefore {
		t.Fatalf("rejections changed event count %d to %d", eventsBefore, got)
	}
	input := coretask.BatchCreateInput{Goal: "  归档资料 ", Inputs: []string{" ", " 报表 "}, Constraints: []string{" 复核 "}, Tasks: []coretask.BatchTaskInput{
		{Key: "collect", Title: strings.Repeat("字", 121), Steps: []string{" 核对 ", " ", strings.Repeat("验", 201)}},
		{Title: "审阅", Mode: "explore", DependsOn: []string{" collect "}, Constraints: []string{" 署名 "}},
	}}
	got := convStoreRequest[coretask.BatchCreateResult](t, s, "POST", base, input, 201)
	if len(got.Tasks) != 2 || got.Total != 2 {
		t.Fatal(got)
	}
	a, b := got.Tasks[0], got.Tasks[1]
	if a.Title != strings.Repeat("字", 120) || a.Goal != "归档资料" || !slices.Equal(a.Inputs, []string{"报表"}) || !slices.Equal(a.Constraints, []string{"复核"}) || b.Mode != "explore" || b.WaitingReason != "dependency" || !slices.Equal(b.Constraints, []string{"署名"}) {
		t.Fatalf("stored context first=%+v next=%+v", a, b)
	}
	detail := convStoreRequest[tasks.ConvDetail](t, s, "GET", base+"/"+a.ID, nil, 200)
	if len(detail.Steps) != 2 || detail.Steps[0].Title != "核对" || detail.Steps[1].Title != strings.Repeat("验", 200) {
		t.Fatalf("stored steps %+v", detail.Steps)
	}
}

func TestIntegrationConvStoreFailedBatchLeavesReceiptAvailableForRetry(t *testing.T) {
	for _, tc := range []struct{ name, clause string }{
		{"receipt", "INSERT ON task_batches"},
		{"second task", "INSERT ON tasks WHEN NEW.order_index=1"},
		{"second step", "INSERT ON task_steps WHEN NEW.seq=2"},
		{"edge", "INSERT ON task_deps"},
		{"chat card", "INSERT ON messages WHEN NEW.category='task'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTaskSite(t, nil)
			owner := s.child("原任务会话")
			base := "/api/sessions/" + owner + "/tasks"
			input := coretask.BatchCreateInput{ClientMutationID: "request-42", Tasks: []coretask.BatchTaskInput{{Title: "原文", Key: "source"}, {Title: "审批", DependsOn: []string{"source"}}}}
			planSQL(t, s, "CREATE TRIGGER pause_write BEFORE "+tc.clause+" BEGIN SELECT RAISE(ABORT,'simulated write error'); END")
			eventsBefore := s.number("SELECT count(*) FROM events")
			failed := convStoreRequest[taskResponse](t, s, "POST", base, input, 500)
			if failed.Error == "" || len(failed.Tasks) != 0 {
				t.Fatal(failed)
			}
			for _, tbl := range []string{"tasks", "task_steps", "task_deps", "task_batches", "messages"} {
				if n := s.number("SELECT count(*) FROM " + tbl); n != 0 {
					t.Fatalf("rollback leaked %d %s", n, tbl)
				}
			}
			if n := s.number("SELECT count(*) FROM events"); n != eventsBefore {
				t.Fatalf("rollback published %d events", n-eventsBefore)
			}
			planSQL(t, s, "DROP TRIGGER pause_write")
			retry := convStoreRequest[coretask.BatchCreateResult](t, s, "POST", base, input, 201)
			again := convStoreRequest[coretask.BatchCreateResult](t, s, "POST", base, input, 201)
			if retry.Idempotent || !again.Idempotent || len(retry.Tasks) != 2 || len(again.Tasks) != 2 || again.BatchID != retry.BatchID || again.MessageID != retry.MessageID || again.Tasks[0].ID != retry.Tasks[0].ID || again.Tasks[1].ID != retry.Tasks[1].ID || s.number("SELECT count(*) FROM messages WHERE batch_id=?", again.BatchID) != 1 || s.number("SELECT count(*) FROM task_deps") != 1 {
				t.Fatalf("retry=%+v replay=%+v", retry, again)
			}
			// A stored receipt with an unreadable task must still point to one batch after recovery.
			planSQL(t, s, "UPDATE tasks SET attempt='incomplete' WHERE id=?", retry.Tasks[1].ID)
			broken := convStoreRequest[taskResponse](t, s, "POST", base, input, 500)
			if len(broken.Tasks) != 0 || s.number("SELECT count(*) FROM task_batches WHERE session_id=?", owner) != 1 {
				t.Fatal(broken)
			}
			planSQL(t, s, "UPDATE tasks SET attempt=1 WHERE id=?", retry.Tasks[1].ID)
			restored := convStoreRequest[coretask.BatchCreateResult](t, s, "POST", base, input, 201)
			if !restored.Idempotent || restored.BatchID != retry.BatchID || len(restored.Tasks) != 2 || restored.Tasks[1].ID != retry.Tasks[1].ID {
				t.Fatal(restored)
			}
		})
	}
}

func TestIntegrationConvStoreSparsePagesKeepFilterCountsAndHideOutsideGraphEdges(t *testing.T) {
	s := newTaskSite(t, nil)
	owner, other := s.child("归档组"), s.child("外部组")
	base := "/api/sessions/" + owner + "/tasks"
	input := coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{
		{Title: "取消", Key: "a"}, {Title: "完成", Mode: "explore"}, {Title: "中断", DependsOn: []string{"a"}}, {Title: "另种模式", Mode: "react"},
	}}
	batch := convStoreRequest[coretask.BatchCreateResult](t, s, "POST", base, input, 201)
	outside := s.launch(other)
	for idx, status := range []string{"cancelled", "done", "interrupted", "failed"} {
		planSQL(t, s, "UPDATE tasks SET status=?,updated_at=? WHERE id=?", status, (idx+1)*100, batch.Tasks[idx].ID)
	}
	planSQL(t, s, "UPDATE tasks SET status='failed',updated_at=200 WHERE id=?", outside.ID)
	type page struct {
		Tasks      []coretask.Task
		NextBefore string
		Counts     map[string]int
		Total      int
		HasMore    bool
	}
	path := base + "?status=failed,,&mode=plan&limit=1&batchId=" + batch.BatchID
	first := convStoreRequest[page](t, s, "GET", path, nil, 200)
	if first.Total != 2 || len(first.Tasks) != 1 || first.Tasks[0].ID != batch.Tasks[2].ID || first.NextBefore == "" || !first.HasMore || first.Counts["all"] != 4 || first.Counts["failed"] != 3 {
		t.Fatalf("filtered first page %+v", first)
	}
	last := convStoreRequest[page](t, s, "GET", path+"&before="+url.QueryEscape(first.NextBefore), nil, 200)
	if last.Total != 2 || len(last.Tasks) != 1 || last.Tasks[0].ID != batch.Tasks[0].ID || last.HasMore || last.NextBefore != "" {
		t.Fatalf("filtered second page %+v", last)
	}
	empty := convStoreRequest[page](t, s, "GET", path+"&before=1:"+batch.Tasks[0].ID, nil, 200)
	if empty.Total != 2 || len(empty.Tasks) != 0 || empty.HasMore || empty.Counts["all"] != 4 {
		t.Fatal(empty)
	}
	for _, tc := range []struct{ query, code string }{{"status=future", "invalid_task_status"}, {"mode=future", "invalid_task_mode"}, {"batchId=no", "invalid_argument"}} {
		got := convStoreRequest[taskResponse](t, s, "GET", base+"?"+tc.query, nil, 400)
		if got.Code != tc.code || len(got.Tasks) != 0 {
			t.Fatal(got)
		}
	}
	// Old imports can contain a cross-session prerequisite. Neither its ID nor its edge belongs to the local graph.
	planSQL(t, s, "INSERT INTO task_deps(task_id,dep_id,join_mode,created_at) VALUES(?,?,'any',0)", batch.Tasks[1].ID, outside.ID)
	graph := convStoreRequest[tasks.ConvGraph](t, s, "GET", base+"/graph?batchId="+batch.BatchID, nil, 200)
	if len(graph.Nodes) != 4 || graph.Total != 4 || len(graph.Edges) != 1 || graph.Edges[0].From != batch.Tasks[0].ID || graph.Edges[0].To != batch.Tasks[2].ID || graph.Edges[0].Style != "dashed" || len(graph.Layers) != 2 || !slices.Equal(graph.Layers[1].NodeIDs, []string{batch.Tasks[2].ID}) {
		t.Fatalf("scoped graph %+v", graph)
	}
	for _, node := range graph.Nodes {
		if node.ID == outside.ID || slices.Contains(node.DependsOn, outside.ID) {
			t.Fatalf("foreign dependency exposed: %+v", node)
		}
	}
	planSQL(t, s, "INSERT INTO task_deps(task_id,dep_id,join_mode,created_at) VALUES(?,?,'all',0)", batch.Tasks[0].ID, batch.Tasks[2].ID)
	cycle := convStoreRequest[taskResponse](t, s, "GET", base+"/graph", nil, 400)
	if cycle.Code != "invalid_task_dependency" {
		t.Fatal(cycle)
	}
}

func TestIntegrationConvStoreDeliveryGroupLimitKeepsAllMatchingTotals(t *testing.T) {
	s := newTaskSite(t, nil)
	owner, other := s.child("本次交付"), s.child("其他人的交付")
	base := "/api/sessions/" + owner
	seed := convStoreRequest[coretask.BatchCreateResult](t, s, "POST", base+"/tasks", coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{{Title: "首批"}, {Title: "最近补交"}, {Title: "未产出"}}}, 201)
	first, latest, empty := seed.Tasks[0].ID, seed.Tasks[1].ID, seed.Tasks[2].ID
	outside := s.launch(other)
	for _, file := range []struct {
		task, id, mime, kind string
		at                   int
	}{
		{first, "old.ods", "application/vnd.oasis.opendocument.spreadsheet", "user_delivery", 10},
		{latest, "preview.raw", "image/png", "user_delivery", 20},
		{first, "notes.md", "text/plain", "user_delivery", 100},
		{latest, "settled.xlsx", "application/octet-stream", "user_delivery", 200},
		{empty, "attempt.log", "text/plain", "internal", 300},
		{outside.ID, "outside.png", "image/png", "user_delivery", 400},
	} {
		planSQL(t, s, `INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope,workspace_rel_path)
			VALUES(?,?,?,'',?,123,?,?,'legacy_artifacts','')`, file.id, file.task, file.id, file.mime, file.at, file.kind)
	}
	firstPage := convStoreRequest[tasks.DeliverablesResult](t, s, "GET", base+"/deliverables?limit=1", nil, 200)
	if len(firstPage.Groups) != 1 || firstPage.Groups[0].TaskID != latest || firstPage.Groups[0].Count != 2 || firstPage.Total != 3 || firstPage.FileCount != 4 || !firstPage.HasMore {
		t.Fatalf("limited groups %+v", firstPage)
	}
	all := convStoreRequest[tasks.DeliverablesResult](t, s, "GET", base+"/deliverables", nil, 200)
	if len(all.Groups) != 3 || all.Groups[0].TaskID != latest || all.Groups[1].TaskID != first || all.Groups[2].TaskID != empty || all.Groups[2].Count != 0 || all.Groups[2].Files == nil || all.Total != 3 || all.FileCount != 4 || all.HasMore {
		t.Fatalf("all groups %+v", all)
	}
	badges := map[string]string{}
	for _, g := range all.Groups {
		for _, f := range g.Files {
			if f.Size != 123 || f.TaskID != g.TaskID || f.PreviewURL != "/api/artifacts/"+f.ID+"/content" || f.DownloadURL != f.PreviewURL+"?download=1" {
				t.Fatalf("file %+v", f)
			}
			badges[f.ID] = f.TypeBadge
		}
	}
	if badges["old.ods"] != "sheet" || badges["preview.raw"] != "image" || badges["notes.md"] != "doc" || badges["settled.xlsx"] != "sheet" || len(badges) != 4 {
		t.Fatal(badges)
	}
	for _, id := range []string{empty, outside.ID} {
		result := convStoreRequest[tasks.DeliverablesResult](t, s, "GET", base+"/deliverables?taskId="+id, nil, 200)
		if result.FileCount != 0 || result.HasMore || id == empty && (result.Total != 1 || len(result.Groups) != 1 || result.Groups[0].TaskID != id) || id == outside.ID && (result.Total != 0 || len(result.Groups) != 0) {
			t.Fatalf("filtered %s %#v", id, result)
		}
	}
}

func TestIntegrationConvStoreLegacyStepsBudgetAndTraceWindow(t *testing.T) {
	s := newTaskSite(t, nil)
	id := s.child("旧任务恢复")
	task := s.launch(id)
	base := "/api/sessions/" + id + "/tasks/" + task.ID
	planSQL(t, s, "DELETE FROM task_steps WHERE task_id=?", task.ID)
	legacy := []coretask.Step{{ID: "old-done", Title: "接收材料", Status: "done"}, {ID: "old-open", Title: "复核", Status: "running"}, {ID: "old-pending", Title: "递交", Status: "pending"}}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	planSQL(t, s, `UPDATE tasks SET steps=?,budget_json='{"stepsUsed":2,"usedSteps":1,"tokensUsed":120}' WHERE id=?`, string(raw), task.ID)
	for _, seq := range []int{2, 7, 13, 42} {
		planSQL(t, s, "INSERT INTO task_traces(id,task_id,step_id,seq,category,text,at) VALUES(?,?,?,?,'note',?,1)", fmt.Sprintf("trace-%d", seq), task.ID, "old-open", seq, fmt.Sprintf("进度%d", seq))
	}
	detail := convStoreRequest[tasks.ConvDetail](t, s, "GET", base+"?traceLimit=2", nil, 200)
	if detail.CurrentStepID != "old-open" || len(detail.Steps) != 3 || detail.Steps[0].ID != "old-done" || detail.Steps[1].Status != "running" || detail.Steps[2].Seq != 3 || detail.Steps[2].TaskID != task.ID {
		t.Fatalf("restored steps %+v", detail)
	}
	if detail.Budget["maxTokens"] != float64(500) || detail.Budget["usedTokens"] != float64(120) || detail.Budget["usedSteps"] != float64(1) || detail.Budget["stepsUsed"] != nil || detail.Budget["tokensUsed"] != nil {
		t.Fatal(detail.Budget)
	}
	if len(detail.Traces) != 2 || detail.Traces[0].Seq != 13 || detail.Traces[1].Seq != 42 || !detail.TracesHasMore {
		t.Fatal(detail.Traces, detail.TracesHasMore)
	}
	earlier := convStoreRequest[tasks.ConvDetail](t, s, "GET", base+"?traceLimit=2&traceBefore=13", nil, 200)
	if len(earlier.Traces) != 2 || earlier.Traces[0].Seq != 2 || earlier.Traces[1].Seq != 7 || earlier.TracesHasMore {
		t.Fatal(earlier.Traces, earlier.TracesHasMore)
	}
	// Restoring normalized rows makes their per-step trace counts authoritative again.
	planSQL(t, s, "INSERT INTO task_steps(id,task_id,seq,title,status) VALUES('old-open',?,1,'复核','pending')", task.ID)
	repaired := convStoreRequest[tasks.ConvDetail](t, s, "GET", base, nil, 200)
	if len(repaired.Steps) != 1 || repaired.Steps[0].TraceCount != 4 || repaired.CurrentStepID != "old-open" {
		t.Fatalf("normalized steps %+v", repaired)
	}
}

func TestIntegrationConvStoreUnreadableProjectionReturnsFailureWithoutPartialData(t *testing.T) {
	for _, tc := range []struct {
		name, damage string
		routes       []string
	}{
		{"unreadable task", "UPDATE tasks SET attempt='unknown' WHERE order_index=1", []string{"/tasks", "/tasks/graph", "/tasks/{id}"}},
		{"missing task table", "ALTER TABLE tasks RENAME TO incomplete_tasks", []string{"/tasks", "/tasks/graph", "/tasks/{id}", "/deliverables"}},
		{"missing steps", "ALTER TABLE task_steps RENAME TO incomplete_steps", []string{"/tasks/{id}"}},
		{"unreadable step", "UPDATE task_steps SET seq='unknown' WHERE task_id=? AND seq=2", []string{"/tasks/{id}"}},
		{"missing trace counts", "ALTER TABLE task_traces RENAME TO incomplete_traces", []string{"/tasks/{id}"}},
		{"missing trace text", "ALTER TABLE task_traces RENAME COLUMN text TO incomplete_text", []string{"/tasks/{id}"}},
		{"unreadable trace", "INSERT INTO task_traces(id,task_id,step_id,seq,category,text,at) VALUES('badtrace',?,'',3,'note','partial','incomplete')", []string{"/tasks/{id}"}},
		{"missing edges", "ALTER TABLE task_deps RENAME TO incomplete_edges", []string{"/tasks/graph"}},
		{"missing artifact inventory", "ALTER TABLE task_artifacts RENAME TO incomplete_files", []string{"/tasks/{id}", "/deliverables"}},
		{"unreadable file", "INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope,workspace_rel_path) VALUES('badfile',?,'receipt.pdf','','application/pdf','unknown',2,'user_delivery','legacy_artifacts','')", []string{"/tasks/{id}", "/deliverables"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTaskSite(t, nil)
			id := s.child("投影验收")
			base := "/api/sessions/" + id
			batch := convStoreRequest[coretask.BatchCreateResult](t, s, "POST", base+"/tasks", coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{{Title: "有效资料"}, {Title: "历史资料"}}}, 201)
			target := batch.Tasks[1].ID
			var args []any
			if strings.Contains(tc.damage, "?") {
				args = []any{target}
			}
			planSQL(t, s, tc.damage, args...)
			for _, route := range tc.routes {
				path := base + strings.ReplaceAll(route, "{id}", target)
				got := convStoreRequest[map[string]json.RawMessage](t, s, "GET", path, nil, 500)
				if len(got["error"]) == 0 {
					t.Fatalf("%s missing error: %v", path, got)
				}
				for _, key := range []string{"tasks", "task", "nodes", "edges", "groups", "total", "traces", "deliverables"} {
					if _, exists := got[key]; exists {
						t.Fatalf("%s returned partial %s: %s", path, key, got[key])
					}
				}
			}
		})
	}
}

func TestIntegrationConvStoreConfirmationRejectRollsBackStepsTaskAndChatReceipt(t *testing.T) {
	for _, tc := range []struct{ name, clause string }{
		{"old step removal", "DELETE ON task_steps"},
		{"restoring second step", "INSERT ON task_steps WHEN NEW.seq=2"},
		{"task decision", "UPDATE ON tasks WHEN NEW.status='failed'"},
		{"terminal message", "INSERT ON messages WHEN NEW.category='progress'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTaskSite(t, nil)
			owner := s.child("审批中")
			task := s.launch(owner)
			base := "/api/sessions/" + owner + "/tasks/" + task.ID
			planSQL(t, s, "UPDATE tasks SET status='running',waiting_reason='confirmation',waiting_since=11 WHERE id=?", task.ID)
			planSQL(t, s, "UPDATE task_steps SET status=CASE seq WHEN 1 THEN 'done' WHEN 2 THEN 'running' ELSE 'pending' END WHERE task_id=?", task.ID)
			before := convStoreRequest[tasks.ConvDetail](t, s, "GET", base, nil, 200)
			if len(before.Steps) != 3 || before.CurrentStepID != before.Steps[1].ID {
				t.Fatal(before.Steps)
			}
			progress := s.number("SELECT COUNT(*) FROM messages WHERE task_id=? AND category='progress'", task.ID)
			planSQL(t, s, "CREATE TRIGGER reject_write BEFORE "+tc.clause+" BEGIN SELECT RAISE(ABORT,'unavailable'); END")
			request := tasks.ConfirmationInput{Decision: "cancel", Note: "撤回授权"}
			convStoreRequest[taskResponse](t, s, "POST", base+"/confirmation", request, 500)
			rolledBack := convStoreRequest[tasks.ConvDetail](t, s, "GET", base, nil, 200)
			if !slices.Equal(before.Steps, rolledBack.Steps) || rolledBack.Task.WaitingReason != "confirmation" || rolledBack.Task.WaitingSince != 11 || rolledBack.Task.Status != "running" || rolledBack.Task.EndMessageID != "" || s.number("SELECT COUNT(*) FROM messages WHERE task_id=? AND category='progress'", task.ID) != progress {
				t.Fatalf("partial confirmation %+v", rolledBack)
			}
			planSQL(t, s, "DROP TRIGGER reject_write")
			accepted := convStoreRequest[struct {
				Task   coretask.Task
				StepID string
			}](t, s, "POST", base+"/confirmation", request, 200)
			if accepted.StepID != before.Steps[1].ID || accepted.Task.Status != "failed" || accepted.Task.Outcome != "cancelled_by_user" || accepted.Task.EndMessageID == "" {
				t.Fatal(accepted)
			}
			final := convStoreRequest[tasks.ConvDetail](t, s, "GET", base, nil, 200)
			if len(final.Steps) != 3 || final.Steps[0].Status != "done" || final.Steps[1].Status != "failed" || final.Steps[1].FailReason != "用户取消" || final.Steps[2].Status != "pending" || final.Task.WaitingReason != "" || final.Task.Attempt != 1 {
				t.Fatal(final)
			}
			repeat := convStoreRequest[taskResponse](t, s, "POST", base+"/confirmation", request, 409)
			if repeat.Code != "task_state_conflict" || s.number("SELECT COUNT(*) FROM messages WHERE task_id=? AND category='progress'", task.ID) != progress+1 {
				t.Fatal(repeat)
			}
		})
	}
}

func TestIntegrationConvStoreTransitionPersistsTerminalStateAndSummaryTogether(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("状态恢复")
	task := s.launch(owner)
	path := "/api/sessions/" + owner + "/tasks/" + task.ID
	changed := false
	_, err := s.tasks.Transition(s.ctx, task.ID, "done", func(*coretask.Task) { changed = true })
	var conflict *tasks.ConvError
	if !errors.As(err, &conflict) || conflict.Code != "task_state_conflict" || changed {
		t.Fatalf("illegal transition ran callback=%v: %v", changed, err)
	}
	_, err = s.tasks.Transition(s.ctx, "absent-task", "running", nil)
	if !errors.As(err, &conflict) || conflict.Code != "task_not_found" {
		t.Fatalf("missing task: %v", err)
	}
	running, err := s.tasks.Transition(s.ctx, task.ID, "running", func(work *coretask.Task) { work.Progress = 50 })
	if err != nil || running.Progress != 50 || running.Status != "running" {
		t.Fatal(running, err)
	}
	finish := func(work *coretask.Task) {
		work.Progress = 100
		work.Summary = "资料已复核"
		work.Outcome = "complete"
	}
	planSQL(t, s, "CREATE TRIGGER interrupted_finish BEFORE INSERT ON messages WHEN NEW.category='progress' BEGIN SELECT RAISE(ABORT,'receipt unavailable'); END")
	if _, err = s.tasks.Transition(s.ctx, task.ID, "done", finish); err == nil {
		t.Fatal("committed finish while its receipt was unavailable")
	}
	prior := convStoreRequest[tasks.ConvDetail](t, s, "GET", path, nil, 200)
	if prior.Task.Status != "running" || prior.Task.Progress != 50 || prior.Task.EndMessageID != "" || prior.Task.Summary == "资料已复核" {
		t.Fatal(prior.Task)
	}
	planSQL(t, s, "DROP TRIGGER interrupted_finish")
	done, err := s.tasks.Transition(s.ctx, task.ID, "done", finish)
	if err != nil || done.EndMessageID == "" {
		t.Fatal(done, err)
	}
	closed := convStoreRequest[tasks.ConvDetail](t, s, "GET", path, nil, 200)
	if closed.Task.EndMessageID != done.EndMessageID || closed.Task.Progress != 100 || closed.Task.Outcome != "complete" || closed.Task.Status != "done" || s.number("SELECT count(*) FROM messages WHERE id=? AND session_id=? AND task_id=? AND text LIKE '%资料已复核%'", done.EndMessageID, owner, task.ID) != 1 {
		t.Fatal(closed.Task)
	}
}

func TestIntegrationConvStoreToolApprovalStaysPendingWhenTaskDecisionCannotCommit(t *testing.T) {
	s := newTaskSiteWithProvider(t, nil, approvalProvider{llm.NewMock()})
	id := s.child("工具审批")
	task := s.launch(id)
	s.awaitTask(task.ID, func(current coretask.Task) bool { return current.WaitingReason == "confirmation" })
	path := "/api/sessions/" + id + "/tasks/" + task.ID
	pending := func() bool {
		return s.number("SELECT COUNT(*) FROM approvals WHERE session_id=? AND task_id=? AND task_attempt=1 AND status='pending' AND decision=''", id, task.ID) == 1
	}
	if !pending() {
		t.Fatal("task did not persist the pending tool approval")
	}
	remote := httptest.NewRequest("POST", path+"/confirmation", strings.NewReader(`{"decision":"confirm"}`))
	remote.RemoteAddr = "192.0.2.1:5555"
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, remote)
	var denied taskResponse
	if err := json.Unmarshal(w.Body.Bytes(), &denied); err != nil {
		t.Fatal(err)
	}
	if w.Code != 403 || denied.Code != "local_approval_required" || !pending() {
		t.Fatalf("remote decision response %d %+v", w.Code, denied)
	}

	// The chat module settles the tool row before the task module writes the final state.
	// A late task failure must roll both back, allowing the owner to decide again.
	for _, tc := range []struct{ name, clause string }{
		{"approval storage", "UPDATE ON approvals WHEN NEW.status='denied'"},
		{"task storage after approval", "UPDATE ON tasks WHEN NEW.status='failed'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			planSQL(t, s, "CREATE TRIGGER hold_decision BEFORE "+tc.clause+" BEGIN SELECT RAISE(ABORT,'database unavailable'); END")
			convStoreRequest[taskResponse](t, s, "POST", path+"/confirmation", tasks.ConfirmationInput{Decision: "cancel"}, 500)
			planSQL(t, s, "DROP TRIGGER hold_decision")
			unchanged := convStoreRequest[tasks.ConvDetail](t, s, "GET", path, nil, 200)
			if !pending() || unchanged.Task.WaitingReason != "confirmation" || unchanged.Task.EndMessageID != "" || unchanged.Task.Status != "running" {
				t.Fatalf("partial decision task %+v", unchanged.Task)
			}
		})
	}
	final := convStoreRequest[taskResponse](t, s, "POST", path+"/confirmation", tasks.ConfirmationInput{Decision: "cancel"}, 200).Task
	if final.Outcome != "cancelled_by_user" || final.EndMessageID == "" || pending() || s.number("SELECT COUNT(*) FROM approvals WHERE session_id=? AND task_id=? AND task_attempt=1 AND status='denied' AND decision='deny' AND dispatch_state='done'", id, task.ID) != 1 || s.number("SELECT COUNT(*) FROM task_artifacts WHERE task_id=? AND delivery_kind='user_delivery'", task.ID) != 0 {
		t.Fatal(final)
	}
}

func TestIntegrationConvStorePermissionTracePreservesFullExplanationAndShortEvent(t *testing.T) {
	short := "只读资料"
	long := strings.Repeat("受访问范围限制", 40)
	s := newTaskSite(t, executionFunc(func(context.Context, coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		return coretask.ExecutionResult{Summary: "已复核允许访问的材料", Permissions: []coretask.PermissionDenied{{Reason: short}, {Tool: "read", Path: "归档材料.pdf", Reason: long}}}, nil
	}))
	id := s.child("复核会话")
	task := s.launch(id)
	done := s.awaitTask(task.ID, func(current coretask.Task) bool { return current.Status == "done" && current.EndMessageID != "" })
	if done.Outcome != "success" {
		t.Fatal(done)
	}
	detail := convStoreRequest[tasks.ConvDetail](t, s, "GET", "/api/sessions/"+id+"/tasks/"+task.ID, nil, 200)
	if len(detail.Traces) != 2 {
		t.Fatalf("traces %+v", detail.Traces)
	}
	for i, want := range []string{"403 permission_denied: " + short, "403 permission_denied: " + long + " tool=read path=归档材料.pdf"} {
		trace := detail.Traces[i]
		if trace.TaskID != task.ID || trace.Category != "observe" || trace.Seq != i+1 || trace.Text != want {
			t.Fatal(trace)
		}
		var eventText string
		if err := s.db.QueryRow(s.ctx, `SELECT json_extract(payload,'$.text') FROM events WHERE type='task.trace' AND json_extract(payload,'$.traceId')=? AND json_extract(payload,'$.sessionId')=?`, trace.ID, id).Scan(&eventText); err != nil {
			t.Fatal(err)
		}
		wantEvent := []rune(want)
		if len(wantEvent) > 200 {
			wantEvent = wantEvent[:200]
		}
		if eventText != string(wantEvent) {
			t.Fatalf("trace %s event text %q, want %q", trace.ID, eventText, string(wantEvent))
		}
	}
}
