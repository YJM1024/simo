package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	coretask "simo/internal/core/task"
	"simo/internal/platform/config"
	platformlog "simo/internal/platform/log"
)

// The tasks module is optional in the supported composition root. Persist real
// records before disabling it, then prove that the unavailable service fails
// closed and that enabling it again exposes the same durable identities.
func TestIntegrationTaskActionsRespectOptionalModuleAcrossRestart(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	var open func(config.Config) (i95LiveSite, func())
	open = func(cfg config.Config) (i95LiveSite, func()) {
		t.Helper()
		a, err := buildApp(t.Context(), cfg, platformlog.Discard())
		if err != nil {
			t.Fatal(err)
		}
		if err := a.registry.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(a.handler)
		site := i95LiveSite{app: a, Server: server}
		closed := false
		closeSite := func() {
			if closed {
				return
			}
			closed = true
			server.Close()
			if err := a.Close(); err != nil {
				t.Errorf("close site: %v", err)
			}
		}
		t.Cleanup(closeSite)
		return site, closeSite
	}

	first, closeFirst := open(cfg)
	owner := r3Child(t, first, "可选任务服务")
	i95WorkflowService(t, first).StartDelay = time.Hour
	planBody := map[string]any{"requestText": "整理三步", "title": "恢复检查", "steps": []string{"读取清单", "核对字段", "提交摘要"}}
	createdPlan := i95Decode[struct {
		Plan struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"plan"`
	}](t, i95HTTP(t, first, http.MethodPost, "/api/sessions/"+owner+"/task-plans", planBody, http.StatusCreated))
	if createdPlan.Plan.ID == "" || createdPlan.Plan.Status != "pending" {
		t.Fatalf("real task plan was not persisted before confirmation: %+v", createdPlan)
	}
	confirmed := i95Decode[struct {
		Tasks []coretask.Task `json:"tasks"`
	}](t, i95HTTP(t, first, http.MethodPost, "/api/sessions/"+owner+"/task-plans/"+createdPlan.Plan.ID+"/confirm", nil, http.StatusOK))
	if len(confirmed.Tasks) != 1 || confirmed.Tasks[0].ID == "" || confirmed.Tasks[0].Status != coretask.StatusQueued {
		t.Fatalf("plan confirmation did not create a durable queued task: %+v", confirmed)
	}
	taskID := confirmed.Tasks[0].ID
	workflow := r3Start(t, first, map[string]any{
		"sessionId": owner, "idempotencyKey": "optional-module-workflow",
		"plan": map[string]any{"title": "可选工作流", "tasks": []map[string]any{{"key": "one", "title": "保留工作流记录"}}},
	}, http.StatusConflict)
	if workflow.Error.ApprovalID == "" || workflow.Error.Code != "APPROVAL_REQUIRED" {
		t.Fatalf("workflow.start did not follow the normal approval contract: %+v", workflow)
	}
	r3Decision(t, first, owner, workflow.Error.ApprovalID, "allow_once", http.StatusOK)
	workflowResult := i95Decode[struct {
		Data coretask.Workflow `json:"data"`
	}](t, i95HTTP(t, first, http.MethodPost, r3WorkflowPath, map[string]any{
		"sessionId": owner, "idempotencyKey": "optional-module-workflow",
		"plan": map[string]any{"title": "可选工作流", "tasks": []map[string]any{{"key": "one", "title": "保留工作流记录"}}},
	}, http.StatusOK))
	workflowID := workflowResult.Data.ID
	if workflowID == "" || workflowResult.Data.SessionID != owner {
		t.Fatalf("approved workflow was not persisted in its owning session: %+v", workflowResult)
	}
	gotOwnerTasks := i95Decode[struct {
		Tasks []coretask.Task `json:"tasks"`
	}](t,
		i95HTTP(t, first, http.MethodGet, "/api/tasks?sessionId="+owner, nil, http.StatusOK))
	var foundTask, foundWorkflowTask bool
	for _, item := range gotOwnerTasks.Tasks {
		if item.SessionID != owner {
			t.Fatalf("owner task list included a foreign task: %+v", item)
		}
		if item.ID == taskID {
			foundTask = true
		}
		if item.WorkflowID == workflowID {
			foundWorkflowTask = true
		}
	}
	if len(gotOwnerTasks.Tasks) != 2 || !foundTask || !foundWorkflowTask {
		t.Fatalf("owner task projection must include the confirmed task and approved workflow task: %+v", gotOwnerTasks.Tasks)
	}
	closeFirst()

	disabledCfg := cfg
	disabledCfg.Modules = cloneModuleFlags(cfg.Modules)
	disabledCfg.Modules["tasks"] = false
	disabled, closeDisabled := open(disabledCfg)
	i95HTTP(t, disabled, http.MethodGet, "/api/tasks?sessionId="+owner, nil, http.StatusNotFound)
	assertActionCatalog := func(site i95LiveSite, unavailable bool) {
		t.Helper()
		catalog := i95Decode[struct {
			Actions []struct {
				Name      string `json:"name"`
				Available bool   `json:"available"`
				Reason    string `json:"reason"`
			} `json:"actions"`
		}](t, i95HTTP(t, site, http.MethodGet, "/api/actions", nil, http.StatusOK))
		byName := make(map[string]struct {
			Available bool
			Reason    string
		}, len(catalog.Actions))
		for _, action := range catalog.Actions {
			byName[action.Name] = struct {
				Available bool
				Reason    string
			}{Available: action.Available, Reason: action.Reason}
		}
		taskActions := []string{
			"task.list", "task.get", "task.cancel", "task.retry", "task.runtime", "task.graph",
			"task.plan.list", "task.plan.get", "task.plan.propose", "task.create", "task.resume",
			"workflow.list", "workflow.get", "workflow.pause", "workflow.resume", "workflow.cancel",
			"workflow.start", "workflow.runtime", "workflow.members", "session.tasks", "session.task.get",
			"session.task.cancel", "session.task.retry", "session.followups", "session.deliverables",
			"file.deliverables", "team.board",
		}
		for _, name := range taskActions {
			status, ok := byName[name]
			if !ok {
				t.Fatalf("action catalog omitted %q", name)
			}
			if unavailable {
				if status.Available || !strings.Contains(status.Reason, "任务模块未启用") {
					t.Errorf("disabled task action %q must expose its unavailable reason, got %+v", name, status)
				}
			} else if !status.Available || status.Reason != "" {
				t.Errorf("enabled task action %q must be available, got %+v", name, status)
			}
		}
		for _, name := range []string{"schedule.list", "schedule.get", "schedule.create", "schedule.update", "schedule.delete", "schedule.run-now"} {
			schedule, ok := byName[name]
			if !ok || !schedule.Available || schedule.Reason != "" {
				t.Errorf("task module state must not disable %s, got %+v (present=%v)", name, schedule, ok)
			}
		}
	}
	assertActionCatalog(disabled, true)
	assertDisabledSessionTaskActions(t, disabled, owner, taskID, createdPlan.Plan.ID, workflowID)
	assertActionError := func(site i95LiveSite, name string, args map[string]any, wantCode string, wantStatus int) {
		t.Helper()
		status, body, err := i95HTTPCall(t.Context(), site, http.MethodPost, "/api/actions/"+name, args)
		if err != nil || status != wantStatus {
			t.Fatalf("%s without tasks module = %d / %v: %s", name, status, err, body)
		}
		var reply struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(body, &reply); err != nil || reply.Error.Code != wantCode {
			t.Fatalf("%s returned wrong unavailable result: %s (%v)", name, body, err)
		}
	}
	assertActionError(disabled, "task.list", map[string]any{"sessionId": owner}, "ACTION_UNSUPPORTED", http.StatusNotImplemented)
	assertActionError(disabled, "task.plan.list", map[string]any{"sessionId": owner}, "ACTION_UNSUPPORTED", http.StatusNotImplemented)
	assertActionError(disabled, "workflow.get", map[string]any{"sessionId": owner, "id": workflowID}, "ACTION_UNSUPPORTED", http.StatusNotImplemented)
	workflowList := i95Decode[struct {
		Data []json.RawMessage `json:"data"`
	}](t,
		i95HTTP(t, disabled, http.MethodPost, "/api/actions/workflow.list", map[string]any{"sessionId": owner}, http.StatusOK))
	if len(workflowList.Data) != 0 {
		t.Fatalf("disabled workflow service exposed a stale in-memory projection: %s", workflowList.Data)
	}
	closeDisabled()

	reenabledCfg := cfg
	reenabledCfg.Modules = cloneModuleFlags(cfg.Modules)
	reenabledCfg.Modules["tasks"] = true
	reenabled, _ := open(reenabledCfg)
	assertActionCatalog(reenabled, false)
	gotTask := i95Decode[struct {
		Task coretask.Task `json:"task"`
	}](t,
		i95HTTP(t, reenabled, http.MethodGet, "/api/tasks/"+taskID+"?sessionId="+owner, nil, http.StatusOK))
	if gotTask.Task.ID != taskID || gotTask.Task.SessionID != owner || gotTask.Task.Status != coretask.StatusQueued ||
		gotTask.Task.Attempt != confirmed.Tasks[0].Attempt {
		t.Fatalf("reenabling tasks changed the durable task: %+v", gotTask.Task)
	}
	plans := i95Decode[struct {
		Plans []coretask.TaskPlan `json:"plans"`
	}](t, i95HTTP(t, reenabled, http.MethodGet, "/api/sessions/"+owner+"/task-plans", nil, http.StatusOK))
	if len(plans.Plans) != 1 || plans.Plans[0].ID != createdPlan.Plan.ID {
		t.Fatalf("reenabling tasks changed the persisted plan set: %+v", plans.Plans)
	}
	wf := i95WorkflowHTTP(t, reenabled, workflowID)
	if wf.ID != workflowID || wf.SessionID != owner {
		t.Fatalf("reenabling tasks lost the approved workflow: %+v", wf)
	}
}

func cloneModuleFlags(source map[string]bool) map[string]bool {
	copy := make(map[string]bool, len(source))
	for key, value := range source {
		copy[key] = value
	}
	return copy
}
