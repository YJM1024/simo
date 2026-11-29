package tasks

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
)

func TestUnitTaskLifecyclePolicy(t *testing.T) {
	states := []string{"pending", "blocked", "queued", "running", "done", "failed", "cancelled", "interrupted"}
	next := map[string][]string{"pending": {"queued", "cancelled"}, "queued": {"running", "cancelled"}, "running": {"running", "done", "failed", "cancelled"}, "failed": {"queued"}, "cancelled": {"queued"}, "interrupted": {"queued"}}
	terminal := []string{"done", "failed", "cancelled", "interrupted"}
	retryable := []string{"failed", "cancelled", "interrupted"}
	grouped := map[string]string{"pending": "pending", "blocked": "pending", "queued": "pending", "running": "running", "done": "done", "failed": "failed", "cancelled": "failed", "interrupted": "failed"}
	for _, from := range states {
		for _, to := range states {
			if canTransition(from, to) != slices.Contains(next[from], to) {
				t.Fatalf("wrong policy for %s -> %s", from, to)
			}
		}
		if isTerminalStatus(from) != slices.Contains(terminal, from) || retryableStatus(from) != slices.Contains(retryable, from) || displayStatus(from) != grouped[from] {
			t.Fatalf("status %s", from)
		}
	}
	if canTransition("unknown", "queued") || isTerminalStatus("") {
		t.Fatal("unknown state accepted")
	}
	wf := coretask.Workflow{Status: "running", Tasks: []coretask.Task{{Status: "done"}, {Status: "queued", ExecutorAgentID: "auditor"}}}
	t.Setenv("SIMO_TASK_EXECUTOR", "custom")
	decorateWorkflow(&wf)
	if workflowProgress(wf.Tasks) != 50 || wf.StateReason == "" || wf.Tasks[1].ExecutorAgentID != "auditor" || wf.Tasks[0].ExecutorAgentID != "agent:custom" {
		t.Fatalf("workflow projection: %+v", wf)
	}
	wf.Status = "paused"
	wf.StateReason = ""
	wf.Summary = "等待操作"
	decorateWorkflow(&wf)
	if wf.StateReason != "等待操作" || workflowProgress(nil) != 0 {
		t.Fatal(wf)
	}
}

func TestUnitBatchInputContracts(t *testing.T) {
	legacy := BatchCreateInput{Title: " 核对 ", Goal: " 分析 ", Inputs: []string{" 报表 ", ""}, Constraints: []string{"只读"}}
	_, normalized, err := validateBatchInput(legacy)
	if err != nil || len(normalized.Tasks) != 1 || normalized.Tasks[0].Key != "t1" || normalized.Tasks[0].Goal != "分析" || !slices.Equal(normalized.Tasks[0].Inputs, []string{"报表"}) {
		t.Fatalf("legacy single task: %+v %v", normalized, err)
	}
	good := func() BatchCreateInput {
		return BatchCreateInput{Mode: "react", Goal: "生成汇总", Tasks: []BatchTaskInput{{Key: "source", Title: strings.Repeat("查", maxTitleLen+1), Mode: "explore", Steps: []string{" ", strings.Repeat("问", maxStepTitleLen+1)}}, {Title: "回答", DependsOn: []string{" source "}}}}
	}
	_, normalized, err = validateBatchInput(good())
	if err != nil || len([]rune(normalized.Tasks[0].Title)) != maxTitleLen || len([]rune(normalized.Tasks[0].Steps[0])) != maxStepTitleLen || normalized.Tasks[1].JoinMode != "all" || normalized.Tasks[1].DependsOn[0] != "source" {
		t.Fatalf("batch: %+v %v", normalized, err)
	}
	cases := []struct {
		name, code string
		edit       func(*BatchCreateInput)
	}{
		{"bad mode", "invalid_task_mode", func(i *BatchCreateInput) { i.Mode = "none" }},
		{"long goal", "task_context_too_large", func(i *BatchCreateInput) { i.Goal = strings.Repeat("项", maxGoalLen+1) }},
		{"too many inputs", "task_context_too_large", func(i *BatchCreateInput) { i.Inputs = make([]string, maxListItems+1) }},
		{"long constraint", "task_context_too_large", func(i *BatchCreateInput) { i.Constraints = []string{strings.Repeat("限", maxListItemLen+1)} }},
		{"mutation id", "task_context_too_large", func(i *BatchCreateInput) { i.ClientMutationID = strings.Repeat("a", 65) }},
		{"empty", "invalid_task_mode", func(i *BatchCreateInput) { i.Tasks = nil }},
		{"too many tasks", "task_batch_too_large", func(i *BatchCreateInput) { i.Tasks = make([]BatchTaskInput, maxBatchTasks+1) }},
		{"blank title", "invalid_task_mode", func(i *BatchCreateInput) { i.Tasks[0].Title = " " }},
		{"task mode", "invalid_task_mode", func(i *BatchCreateInput) { i.Tasks[0].Mode = "none" }},
		{"task goal", "task_context_too_large", func(i *BatchCreateInput) { i.Tasks[0].Goal = strings.Repeat("g", maxGoalLen+1) }},
		{"task inputs", "task_context_too_large", func(i *BatchCreateInput) { i.Tasks[0].Inputs = make([]string, maxListItems+1) }},
		{"task constraints", "task_context_too_large", func(i *BatchCreateInput) { i.Tasks[0].Constraints = make([]string, maxListItems+1) }},
		{"steps", "invalid_task_mode", func(i *BatchCreateInput) { i.Tasks[0].Steps = make([]string, maxPlanSteps+1) }},
		{"join", "invalid_task_dependency", func(i *BatchCreateInput) { i.Tasks[0].JoinMode = "invalid" }},
		{"duplicate", "invalid_task_dependency", func(i *BatchCreateInput) { i.Tasks[1].Key = "source" }},
		{"unknown dependency", "invalid_task_dependency", func(i *BatchCreateInput) { i.Tasks[0].DependsOn = []string{"unrelated"} }},
		{"self reference", "invalid_task_dependency", func(i *BatchCreateInput) { i.Tasks[0].DependsOn = []string{"source"} }},
		{"cycle", "invalid_task_dependency", func(i *BatchCreateInput) { i.Tasks[0].DependsOn = []string{"t2"} }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := good()
			c.edit(&in)
			_, _, err := validateBatchInput(in)
			var target *ConvError
			if !errors.As(err, &target) || target.Code != c.code {
				t.Fatalf("%v", err)
			}
		})
	}
}

func TestUnitAttemptBudgets(t *testing.T) {
	m := Module{MaxSteps: 3, MaxTokens: 500}
	for _, val := range []string{"", "invalid-json", m.newBudgetJSON()} {
		b := m.budgetFor(coretask.Task{BudgetJSON: val})
		if budgetInt(b, "maxSteps", 0) != 3 || budgetInt(b, "maxTokens", 0) != 500 || budgetInt(b, "usedTokens", 0) != 0 {
			t.Fatal(b)
		}
	}
	task := coretask.Task{BudgetJSON: `{"stepsUsed":1,"tokensUsed":"12","usedTokens":14}`}
	m.recordBudgetUsage(&task, 1, 5)
	budget := m.budgetFor(task)
	if budgetInt(budget, "usedSteps", 0) != 2 || budgetInt(budget, "usedTokens", 0) != 19 {
		t.Fatal(budget)
	}
	m.resetBudgetUsage(&task, true)
	budget = m.budgetFor(task)
	if budgetInt(budget, "maxSteps", 0) != 11 || budgetInt(budget, "maxTokens", 0) != 12500 || budgetInt(budget, "usedSteps", 0) != 0 {
		t.Fatalf("resume: %v", budget)
	}
	m.recordBudgetUsage(&task, 2, 4)
	m.resetBudgetUsage(&task, false)
	budget = m.budgetFor(task)
	if budgetInt(budget, "maxSteps", 0) != 11 || budgetInt(budget, "usedSteps", 0) != 0 {
		t.Fatalf("retry: %v", budget)
	}
	if got := parseBudgetWith("", 0, -2); !reflect.DeepEqual(got, parseBudget("")) {
		t.Fatalf("default: %v", got)
	}
	legacy := parseBudgetWith(`{"tokensUsed":"17"}`, 0, 0)
	if budgetInt(legacy, "usedTokens", 0) != 17 {
		t.Fatal(legacy)
	}
}

func TestUnitTaskSummary(t *testing.T) {
	cases := map[string]string{"done": "已完成", "failed": "失败", "cancelled": "已取消", "interrupted": "已中断"}
	for status, label := range cases {
		body := endTaskNoticeText(coretask.Task{Title: "资料核查", Status: status}, []DeliverableFile{{Name: " "}, {Name: "结论.pdf"}, {Name: "表格.xlsx"}})
		for _, part := range []string{"任务结束：资料核查", "状态：" + label, "结论：", "产物：结论.pdf、表格.xlsx"} {
			if !strings.Contains(body, part) {
				t.Fatal(body)
			}
		}
	}
	if !strings.Contains(endTaskNoticeText(coretask.Task{Summary: " 没有待办 "}, nil), "结论：没有待办\n产物：无") {
		t.Fatal("missing plain result")
	}
	for _, c := range []struct {
		err    error
		prefix string
	}{{context.DeadlineExceeded, "步骤超时"}, {nil, "执行器异常"}, {errors.New("服务离线"), "执行器异常"}} {
		if !strings.HasPrefix(failureReason(coretask.ExecutionResult{}, c.err), c.prefix) {
			t.Fatal(c)
		}
	}
	denied := coretask.ExecutionResult{Permissions: []coretask.PermissionDenied{{Tool: "读取", Path: "资料", Reason: "权限不足"}, {Tool: "其他"}}}
	if reason := failureReason(denied, nil); !strings.Contains(reason, "权限不足") || !strings.Contains(reason, "另有 1 个") {
		t.Fatal(reason)
	}
	if len([]rune(failureReason(coretask.ExecutionResult{}, errors.New(strings.Repeat("错", 600))))) != 500 {
		t.Fatal("oversize error")
	}
}

func TestUnitTaskListQueryScopeAndCursor(t *testing.T) {
	batch := "batch-ab0123456789cdef"
	for _, c := range []struct {
		raw    string
		states []string
	}{
		{"pending", []string{"pending", "queued", "blocked"}}, {"failed", []string{"failed", "cancelled", "interrupted"}},
		{"done", []string{"done"}}, {"queued", []string{"queued"}}, {" running ", []string{"running"}}, {" ", nil},
	} {
		query, args, err := convTaskFilter("owner", ListFilter{Status: []string{c.raw}, Mode: " plan ", BatchID: batch})
		if err != nil || args[0] != "owner" || !strings.Contains(query, "session_id = ?") || strings.Count(query, "?") != len(args) || args[len(args)-2] != "plan" || args[len(args)-1] != batch {
			t.Fatalf("scoped filter %q %v %v", query, args, err)
		}
		for i, state := range c.states {
			if args[i+1] != state {
				t.Fatal(args)
			}
		}
	}
	for _, filter := range []ListFilter{{Status: []string{"invisible"}}, {Mode: "other"}, {BatchID: "batch-ab0123456789cdeZ"}, {BatchID: "a"}} {
		_, _, err := convTaskFilter("owner", filter)
		var conv *ConvError
		if !errors.As(err, &conv) || conv.Status != 400 {
			t.Fatalf("%+v: %v", filter, err)
		}
	}
	for _, invalid := range []string{"12", "abc:id", "12: "} {
		if _, _, ok := parseBeforeCursor(invalid); ok {
			t.Fatalf("cursor %s", invalid)
		}
	}
	if timestamp, ref, ok := parseBeforeCursor("123:task-a"); !ok || timestamp != 123 || ref != "task-a" {
		t.Fatalf("cursor %d %s %v", timestamp, ref, ok)
	}
}
