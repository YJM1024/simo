package tasks_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	coretask "simo/internal/core/task"
	"strings"
	"testing"
)

func TestIntegrationBothTaskAPIsPageOnlyThisSessionsBatch(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("页一")
	other := s.child("页二")
	batch, err := s.tasks.CreateBatch(s.ctx, owner, coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{{Title: "账目"}, {Title: "分类"}, {Title: "复核"}}})
	if err != nil {
		t.Fatal(err)
	}
	extra := s.launch(other)
	type page struct {
		Tasks      []coretask.Task
		Total      int
		HasMore    bool
		NextBefore string
		Counts     map[string]int
	}
	read := func(path string) page {
		t.Helper()
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		var p page
		if rec.Code != 200 {
			t.Fatal(path, rec.Code, rec.Body.String())
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	legacy := "/api/tasks?sessionId=" + owner + "&"
	scoped := "/api/sessions/" + owner + "/tasks?"
	ids := map[string]bool{}
	for _, endpoint := range []string{legacy, scoped} {
		query := "batchId=" + batch.BatchID + "&limit=2"
		first := read(endpoint + query)
		second := read(endpoint + query + "&before=" + url.QueryEscape(first.NextBefore))
		if !first.HasMore || first.NextBefore == "" || second.HasMore || second.NextBefore != "" || len(first.Tasks) != 2 || len(second.Tasks) != 1 || first.Total != 3 || second.Counts["all"] != 3 {
			t.Fatal(first, second)
		}
		for _, row := range append(first.Tasks, second.Tasks...) {
			if row.SessionID != owner || row.ID == extra.ID || ids[endpoint+row.ID] {
				t.Fatal(row)
			}
			ids[endpoint+row.ID] = true
		}
		stale := read(endpoint + query + "&before=gone")
		if stale.Tasks == nil || len(stale.Tasks) != 0 || stale.HasMore || stale.Total != 3 {
			t.Fatal(stale)
		}
		for _, pair := range []struct{ query, code string }{{"limit=bad", "invalid_task_limit"}, {"limit=0", "invalid_task_limit"}, {"limit=101", "invalid_task_limit"}, {"status=nope", "invalid_task_status"}, {"mode=bad", "invalid_task_mode"}} {
			bad := s.request("GET", endpoint+pair.query, nil, 400)
			if bad.Code != pair.code {
				t.Fatal(bad)
			}
		}
	}
	for _, route := range []string{"/confirmation", "/resume", "/retry", "/cancel"} {
		wrong := s.request("POST", "/api/sessions/"+other+"/tasks/"+batch.Tasks[0].ID+route, nil, 404)
		if wrong.Code != "task_not_found" || wrong.Task.ID != "" {
			t.Fatal(wrong)
		}
	}
	stopped := s.request("POST", "/api/sessions/"+owner+"/tasks/"+batch.Tasks[0].ID+"/cancel", nil, 200)
	if stopped.Task.Status != "cancelled" || stopped.Task.Attempt != 1 {
		t.Fatal(stopped)
	}
	got := read(scoped + "status=cancelled")
	if len(got.Tasks) != 1 || got.Tasks[0].ID != stopped.Task.ID || got.Total != 1 || got.Counts["all"] != 3 {
		t.Fatal(got)
	}
	if n := s.number("SELECT COUNT(*) FROM messages WHERE task_id=? AND text LIKE '任务结束：%'", stopped.Task.ID); n != 1 {
		t.Fatal(n)
	}
}

func TestIntegrationMalformedResumeLeavesTheApprovedBudgetUntouched(t *testing.T) {
	s := newTaskSite(t, executionFunc(func(_ context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		return coretask.ExecutionResult{Budget: true, Steps: 1, Tokens: 10, Summary: "需要继续额度"}, nil
	}))
	owner := s.child("等待资源")
	task := s.launch(owner)
	before := s.awaitTask(task.ID, func(item coretask.Task) bool { return item.WaitingReason == "resource" })
	path := "/api/sessions/" + owner + "/tasks/" + task.ID + "/resume"
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, httptest.NewRequest("POST", path, strings.NewReader(`{"reason":`)))
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "invalid_argument") {
		t.Fatal(rec.Code, rec.Body.String())
	}
	after, err := s.tasks.Get(s.ctx, task.ID)
	if err != nil || after.WaitingReason != before.WaitingReason || after.TriggerCount != before.TriggerCount || after.BudgetJSON != before.BudgetJSON || after.UpdatedAt != before.UpdatedAt {
		t.Fatal(before, after, err)
	}
}

func TestIntegrationWorkflowActionsPreserveMembersAndEachCancellationReceipt(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("月末审批")
	other := s.child("其他部门")
	wf, err := s.tasks.CreateWorkflow(s.ctx, coretask.NewWorkflow{SessionID: owner, Title: "月末审批", Tasks: []coretask.NewWorkflowTask{{Key: "a", Title: "收集"}, {Key: "b", Title: "完成", DependsOn: []string{"a"}}}})
	if err != nil || len(wf.Tasks) != 2 {
		t.Fatal(wf, err)
	}
	type response struct {
		Workflow  coretask.Workflow
		Workflows []coretask.Workflow
		Members   []struct{ TaskID, SessionID, WorkflowID string }
		OK        bool
	}
	req := func(method, path string) response {
		t.Helper()
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		var out response
		if rec.Code != 200 {
			t.Fatal(path, rec.Code, rec.Body.String())
		}
		if err = json.Unmarshal(rec.Body.Bytes(), &out); err != nil || !out.OK {
			t.Fatal(out, err)
		}
		return out
	}
	if len(req("GET", "/api/workflows?sessionId="+other).Workflows) != 0 {
		t.Fatal("another owner returned this workflow")
	}
	if list := req("GET", "/api/workflows?sessionId="+owner).Workflows; len(list) != 1 || list[0].ID != wf.ID {
		t.Fatal(list)
	}
	path := "/api/workflows/" + wf.ID
	members := req("GET", path+"/members").Members
	if len(members) != 2 || members[0].SessionID != owner || members[0].WorkflowID != wf.ID || members[1].TaskID != wf.Tasks[1].ID {
		t.Fatal(members)
	}
	paused := req("POST", path+"/pause").Workflow
	if paused.Status != "paused" || paused.Tasks[1].Status != "pending" {
		t.Fatal(paused)
	}
	resumed := req("POST", path+"/resume").Workflow
	if resumed.Status != "running" || resumed.Tasks[0].Attempt != 1 || resumed.Tasks[1].ReportMessageID != "" {
		t.Fatal(resumed)
	}
	cancelled := req("POST", path+"/cancel").Workflow
	if cancelled.Status != "cancelled" || len(cancelled.Tasks) != 2 {
		t.Fatal(cancelled)
	}
	for _, task := range cancelled.Tasks {
		if task.Status != "cancelled" || task.ReportMessageID != "" || task.EndMessageID == "" || s.number("SELECT COUNT(*) FROM messages WHERE task_id=? AND id=? AND category='progress'", task.ID, task.EndMessageID) != 1 {
			t.Fatal(task)
		}
	}
	repeated := req("POST", path+"/cancel").Workflow
	if repeated.UpdatedAt != cancelled.UpdatedAt || repeated.Tasks[0].EndMessageID != cancelled.Tasks[0].EndMessageID || repeated.Tasks[1].EndMessageID != cancelled.Tasks[1].EndMessageID {
		t.Fatal(repeated)
	}
	for _, operation := range []string{"/pause", "/resume"} {
		if state := req("POST", path+operation).Workflow; state.Status != "cancelled" || state.UpdatedAt != cancelled.UpdatedAt {
			t.Fatal(operation, state)
		}
	}
	if n := s.number("SELECT COUNT(*) FROM messages WHERE workflow_id=? AND text LIKE '任务结束：%'", wf.ID); n != 2 {
		t.Fatal(n)
	}
}
