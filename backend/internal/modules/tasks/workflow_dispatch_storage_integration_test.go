package tasks_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	coretask "simo/internal/core/task"
)

func TestIntegrationWorkflowDispatchCheckpointFailureBlocksDependentWithoutStartingEitherMember(t *testing.T) {
	var executions atomic.Int32
	s := newTaskSite(t, executionFunc(func(_ context.Context, request coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		executions.Add(1)
		return coretask.ExecutionResult{Report: request.Task.Title + "已完成"}, nil
	}))
	s.tasks.StartDelay = 0
	input := coretask.NewWorkflow{SessionID: s.child("工作流启动记录恢复"), Title: "录入并汇总", Tasks: []coretask.NewWorkflowTask{
		{Key: "record", Title: "录入数据"},
		{Key: "summary", Title: "汇总结果", DependsOn: []string{"record"}},
	}}
	workflowFixtureSQL(t, s, `CREATE TRIGGER refuse_workflow_dispatch_checkpoint
		BEFORE INSERT ON runtime_checkpoints WHEN NEW.scope='task' AND NEW.reason='dispatch'
		AND EXISTS (SELECT 1 FROM tasks WHERE id=NEW.ref_id AND workflow_id<>'')
		BEGIN SELECT RAISE(ABORT, 'checkpoint unavailable'); END`)
	failed, err := s.tasks.CreateWorkflow(s.ctx, input)
	if err != nil || len(failed.Tasks) != 2 {
		t.Fatal(failed, err)
	}
	s.awaitTask(failed.Tasks[0].ID, func(coretask.Task) bool {
		return s.number("SELECT count(*) FROM workflows WHERE id=? AND status='failed'", failed.ID) == 1
	})
	read := func(id string) coretask.Workflow {
		t.Helper()
		result := i95TaskHTTP(t, s, "GET", "/api/workflows/"+id, "", 200, nil)
		return i95TaskDecode[struct{ Workflow coretask.Workflow }](t, result).Workflow
	}
	checkFailed := func() string {
		t.Helper()
		flow := read(failed.ID)
		if flow.Status != "failed" || len(flow.Tasks) != 2 {
			t.Fatalf("workflow projection after rejected dispatch: %+v", flow)
		}
		first, next := flow.Tasks[0], flow.Tasks[1]
		if first.ID != failed.Tasks[0].ID || first.Status != coretask.StatusFailed || first.Attempt != 1 ||
			first.ReportMessageID != "" || first.StartedAt != 0 || first.EndMessageID == "" || !strings.Contains(first.FailReason, "续跑记录") {
			t.Fatalf("failed member reported a start or lost its reason: %+v", first)
		}
		if next.ID != failed.Tasks[1].ID || next.Status != coretask.StatusBlocked || next.Attempt != 1 ||
			next.StartedAt != 0 || next.ReportMessageID != "" || len(next.DependsOn) != 1 || next.DependsOn[0] != first.ID {
			t.Fatalf("dependent was not blocked on its original member: %+v", next)
		}
		if s.number("SELECT count(*) FROM messages WHERE id=? AND task_id=? AND workflow_id=? AND session_id=?", first.EndMessageID, first.ID, flow.ID, input.SessionID) != 1 ||
			s.number("SELECT count(*) FROM messages WHERE workflow_id=? AND text LIKE '任务开始：%'", flow.ID) != 0 ||
			s.number("SELECT count(*) FROM runtime_checkpoints WHERE scope='task' AND ref_id IN (?,?) AND reason='dispatch'", first.ID, next.ID) != 0 ||
			s.number("SELECT count(*) FROM events WHERE type='task.report' AND json_extract(payload,'$.taskId')=? AND json_extract(payload,'$.status')='failed'", first.ID) != 1 {
			t.Fatal("expected one failure receipt and report without a start or dispatch checkpoint")
		}
		return first.EndMessageID
	}
	receipt := checkFailed()
	if executions.Load() != 0 {
		t.Fatalf("executor called %d times while dispatch checkpoint was unavailable", executions.Load())
	}

	if err := s.tasks.Stop(s.ctx); err != nil {
		t.Fatal(err)
	}
	workflowFixtureSQL(t, s, "DROP TRIGGER refuse_workflow_dispatch_checkpoint")
	if err := s.tasks.Start(s.ctx); err != nil {
		t.Fatal(err)
	}
	healthy, err := s.tasks.CreateWorkflow(s.ctx, input)
	if err != nil || healthy.ID == failed.ID || len(healthy.Tasks) != 2 {
		t.Fatal(healthy, err)
	}
	s.awaitTask(healthy.Tasks[1].ID, func(coretask.Task) bool {
		return s.number("SELECT count(*) FROM workflows WHERE id=? AND status='done'", healthy.ID) == 1
	})
	completed := read(healthy.ID)
	if len(completed.Tasks) != 2 || executions.Load() != 2 || checkFailed() != receipt {
		t.Fatalf("restart replayed old work or failed to execute both healthy members: %+v calls=%d", completed, executions.Load())
	}
	for _, member := range completed.Tasks {
		if member.Status != coretask.StatusDone || member.Attempt != 1 ||
			s.number("SELECT count(*) FROM runtime_checkpoints WHERE scope='task' AND ref_id=? AND reason='dispatch'", member.ID) != 1 {
			t.Fatalf("repaired storage failed to record exactly one dispatch: %+v", member)
		}
	}
}
