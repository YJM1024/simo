package tasks_test

import (
	"testing"

	coretask "simo/internal/core/task"
	taskmodule "simo/internal/modules/tasks"
)

func TestIntegrationActionTaskProjectionsUseTheOwningSessionAndExistingRows(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("动作投影拥有者")
	foreign := s.child("无权读取工作流")
	wf, err := s.tasks.CreateWorkflow(s.ctx, coretask.NewWorkflow{
		SessionID: owner, Title: "可读依赖图",
		Tasks: []coretask.NewWorkflowTask{
			{Key: "source", Title: "核对来源"},
			{Key: "summary", Title: "整理摘要", DependsOn: []string{"source"}},
		},
	})
	if err != nil || len(wf.Tasks) != 2 {
		t.Fatalf("create projection workflow: %+v err=%v", wf, err)
	}
	created, err := s.tasks.CreateBatch(s.ctx, owner, coretask.BatchCreateInput{
		Mode: "plan", Goal: "验证动作任务依赖投影", ClientMutationID: "action-graph-projection-1",
		Tasks: []coretask.BatchTaskInput{
			{Key: "source", Title: "动作图来源任务", Mode: "plan", Goal: "核对来源", Steps: []string{"读取来源"}},
			{Key: "summary", Title: "动作图汇总任务", Mode: "plan", Goal: "依赖来源", Steps: []string{"整理摘要"}, DependsOn: []string{"source"}},
		},
	})
	if err != nil || len(created.Tasks) != 2 {
		t.Fatalf("create action graph batch: %+v err=%v", created, err)
	}
	graph, err := s.tasks.TaskGraphForAction(s.ctx, owner, created.BatchID)
	if err != nil || graph["total"] != 2 {
		t.Fatalf("action graph did not return the stored batch: %v (%v)", graph, err)
	}
	if edges, ok := graph["edges"].([]taskmodule.GraphEdge); !ok || len(edges) != 1 || edges[0].From != created.Tasks[0].ID || edges[0].To != created.Tasks[1].ID {
		t.Fatalf("dependency edge was not preserved in action graph: %+v", graph["edges"])
	}
	members, err := s.tasks.WorkflowMembersForSession(s.ctx, owner, wf.ID)
	if err != nil || members["total"] != 2 {
		t.Fatalf("workflow members projection: %v (%v)", members, err)
	}
	if _, err := s.tasks.WorkflowMembersForSession(s.ctx, foreign, wf.ID); err == nil || err.Error() != taskmodule.ErrNotFound.Error() {
		t.Fatalf("foreign session read did not fail as not-found: %v", err)
	}
	page, err := s.tasks.ConvTaskPageForAction(s.ctx, owner, "plan", created.BatchID, "", nil, 10)
	if err != nil || page["total"] != 2 || page["hasMore"] != false {
		t.Fatalf("task page projection: %v (%v)", page, err)
	}
	detail, err := s.tasks.ConvTaskDetailForAction(s.ctx, owner, created.Tasks[0].ID, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := detail["task"].(coretask.Task); got.ID != created.Tasks[0].ID || got.SessionID != owner {
		t.Fatalf("task detail projection escaped its owner: %+v", got)
	}

	proposal, err := s.tasks.CreateTaskPlanForAction(s.ctx, owner, coretask.TaskPlanInput{
		RequestText: "请检查凭证并输出摘要", Title: "真实待确认方案", Goal: "记录来源并汇总差异",
		Steps: []string{"读取凭证", "核对差异", "输出摘要"},
	})
	if err != nil || proposal["requiresConfirmation"] != true {
		t.Fatalf("action proposal did not return its pending confirmation: %v (%v)", proposal, err)
	}
	plan := proposal["plan"].(*coretask.TaskPlan)
	if plan.ID == "" || plan.SessionID != owner || plan.Status != coretask.PlanStatusPending {
		t.Fatalf("action proposal did not persist the real owning plan: %+v", plan)
	}
}

func TestIntegrationActionResumeProjectionContinuesTheSamePausedStep(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("动作恢复投影")
	s.tasks.StartDelay = 0
	s.tasks.RunDelay = 0
	s.tasks.MaxSteps = 1
	created, err := s.tasks.CreateBatch(s.ctx, owner, coretask.BatchCreateInput{
		Mode: "plan", Goal: "在三步内完成预算验证", ClientMutationID: "action-resume-projection-1",
		Tasks: []coretask.BatchTaskInput{{
			Key: "verify", Title: "三步真实预算核对", Mode: "plan", Goal: "完成三步核对",
			Steps: []string{"核对第一项", "核对第二项", "核对第三项"},
		}},
	})
	if err != nil || len(created.Tasks) != 1 {
		t.Fatalf("create budget-limited task: tasks=%+v err=%v", created.Tasks, err)
	}
	taskID := created.Tasks[0].ID
	paused := s.awaitTask(taskID, func(task coretask.Task) bool {
		return task.Status == coretask.StatusRunning && task.WaitingReason == "resource" && task.Outcome == "budget_exceeded"
	})
	before, err := s.tasks.ConvTaskDetailForAction(s.ctx, owner, taskID, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	steps, ok := before["steps"].([]taskmodule.ConvStep)
	if !ok || len(steps) != 3 || steps[0].Status != "done" || steps[1].Status != "pending" || steps[2].Status != "pending" {
		t.Fatalf("paused task projection lost its completed first step: %+v", before["steps"])
	}
	if paused.Attempt != 1 || paused.WaitingReason != "resource" || paused.Outcome != "budget_exceeded" {
		t.Fatalf("unexpected durable pause state: %+v", paused)
	}
	firstID, resumeID := steps[0].ID, steps[1].ID

	result, err := s.tasks.ConvTaskResumeForAction(s.ctx, owner, taskID, "继续剩余两步")
	if err != nil {
		t.Fatal(err)
	}
	if result["resumedStepId"] != resumeID {
		t.Fatalf("resume action selected %v; want the first unfinished step %s", result["resumedStepId"], resumeID)
	}
	if got := result["task"].(coretask.Task); got.ID != taskID || got.SessionID != owner || got.Attempt != 1 || got.WaitingReason != "" || got.Outcome != "" {
		t.Fatalf("resume action returned a stale or cross-scope task: %+v", got)
	}

	finished := s.awaitTask(taskID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
	after, err := s.tasks.ConvTaskDetailForAction(s.ctx, owner, taskID, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	finalSteps, ok := after["steps"].([]taskmodule.ConvStep)
	if !ok || len(finalSteps) != len(steps) || finalSteps[0].ID != firstID || finalSteps[0].Status != "done" || finalSteps[1].ID != resumeID {
		t.Fatalf("resume changed completed step identity or skipped the original step: %+v", after["steps"])
	}
	for _, step := range finalSteps {
		if step.Status != "done" {
			t.Fatalf("resumed task did not finish every remaining step: %+v", finalSteps)
		}
	}
	if finished.Attempt != 1 || finished.WaitingReason != "" || finished.Outcome != "success" {
		t.Fatalf("resumed task did not settle with the original attempt: %+v", finished)
	}
}
