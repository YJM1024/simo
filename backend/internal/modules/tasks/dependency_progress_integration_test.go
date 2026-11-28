package tasks_test

import (
	"context"
	coretask "simo/internal/core/task"
	"testing"
	"time"
)

func TestIntegrationEachDependencyRetriggersOnceWithBothCompletionReceipts(t *testing.T) {
	rootA, rootB, firstFollow := make(chan struct{}), make(chan struct{}), make(chan struct{})
	calls := make(chan int, 3)
	s := newTaskSite(t, executionFunc(func(ctx context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		var gate chan struct{}
		switch req.Task.Title {
		case "甲":
			gate = rootA
		case "乙":
			gate = rootB
		case "跟进":
			calls <- req.Task.Attempt
			if req.Task.TriggerCount == 1 {
				gate = firstFollow
			}
		}
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return coretask.ExecutionResult{}, ctx.Err()
			}
		}
		return coretask.ExecutionResult{Report: "资料已复核", Steps: 1}, nil
	}))
	owner := s.child("逐项跟进")
	batch, err := s.tasks.CreateBatch(s.ctx, owner, coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{
		{Key: "a", Title: "甲"}, {Key: "b", Title: "乙"}, {Key: "follow", Title: "跟进", DependsOn: []string{"a", "b"}, JoinMode: "each"},
	}})
	if err != nil || len(batch.Tasks) != 3 {
		t.Fatal(batch, err)
	}
	follow := batch.Tasks[2]
	close(rootA)
	select {
	case n := <-calls:
		if n != follow.Attempt+1 {
			t.Fatal(n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first source did not start follow-up")
	}
	close(rootB)
	s.awaitTask(batch.Tasks[1].ID, func(t coretask.Task) bool { return t.Status == "done" && t.EndMessageID != "" })
	active, err := s.tasks.Get(s.ctx, follow.ID)
	if err != nil || active.Status != "running" || active.Attempt != follow.Attempt+1 || active.TriggerCount != 1 || active.EndMessageID != "" {
		t.Fatal(active, err)
	}
	close(firstFollow)
	select {
	case n := <-calls:
		if n != follow.Attempt+2 {
			t.Fatal(n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second source completed during work but did not cause follow-up")
	}
	done := s.awaitTask(follow.ID, func(t coretask.Task) bool { return t.Status == "done" && t.Attempt == follow.Attempt+2 && t.EndMessageID != "" })
	if done.TriggerCount != 2 || done.ReportMessageID == active.ReportMessageID || done.Progress != 100 {
		t.Fatal(done)
	}
	for _, prefix := range []string{"任务开始：%", "任务结束：%"} {
		if n := s.number("SELECT count(*) FROM messages WHERE task_id=? AND text LIKE ?", follow.ID, prefix); n != 2 {
			t.Fatal(prefix, n)
		}
	}
	detail, err := s.tasks.ConvTaskDetail(s.ctx, owner, done.ID, 10, 0)
	if err != nil || len(detail.Steps) != 3 {
		t.Fatal(detail, err)
	}
	for _, step := range detail.Steps {
		if step.Status != "done" {
			t.Fatal(step)
		}
	}
	select {
	case n := <-calls:
		t.Fatal("unexpected repeated dispatch", n)
	default:
	}
}
func TestIntegrationCancelChainInterruptsOnlyStartedDescendants(t *testing.T) {
	rootA, rootB, follow := make(chan struct{}), make(chan struct{}), make(chan struct{})
	active := make(chan struct{})
	s := newTaskSite(t, executionFunc(func(ctx context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		var gate chan struct{}
		switch req.Task.Title {
		case "先完成":
			gate = rootA
		case "将停止":
			gate = rootB
		case "已启动":
			gate = follow
			close(active)
		case "等两份":
			return coretask.ExecutionResult{}, nil
		}
		select {
		case <-gate:
			return coretask.ExecutionResult{Report: "完成"}, nil
		case <-ctx.Done():
			return coretask.ExecutionResult{}, ctx.Err()
		}
	}))
	owner := s.child("分支停止")
	batch, err := s.tasks.CreateBatch(s.ctx, owner, coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{
		{Key: "a", Title: "先完成"}, {Key: "b", Title: "将停止"}, {Key: "running", Title: "已启动", DependsOn: []string{"a", "b"}, JoinMode: "any"}, {Key: "waiting", Title: "等两份", DependsOn: []string{"a", "b"}, JoinMode: "all"},
	}})
	if err != nil || len(batch.Tasks) != 4 {
		t.Fatal(batch, err)
	}
	close(rootA)
	select {
	case <-active:
	case <-time.After(5 * time.Second):
		t.Fatal("downstream did not start")
	}
	target, ids, changed, err := s.tasks.CancelScope(s.ctx, batch.Tasks[1].ID, "chain")
	if err != nil || !changed || len(ids) != 1 || ids[0] != target.ID || target.Status != "cancelled" {
		t.Fatal(target, ids, changed, err)
	}
	for i, state := range []string{"done", "cancelled", "interrupted", "pending"} {
		tsk, err := s.tasks.Get(s.ctx, batch.Tasks[i].ID)
		if err != nil || tsk.Status != state {
			t.Fatal(tsk, err)
		}
		switch i {
		case 2:
			if s.number("SELECT count(*) FROM task_traces WHERE task_id=? AND category='interrupt'", tsk.ID) != 1 {
				t.Fatal("interrupt trace", tsk)
			}
		case 3:
			if tsk.WaitingReason != "dependency" || tsk.TriggerCount != 0 || tsk.StartedAt != 0 || tsk.ReportMessageID != "" {
				t.Fatal(tsk)
			}
		}
	}
	repeated, ids, changed, err := s.tasks.CancelScope(s.ctx, target.ID, "chain")
	if err != nil || changed || len(ids) != 0 || repeated.EndMessageID != target.EndMessageID || repeated.UpdatedAt != target.UpdatedAt {
		t.Fatal(repeated, ids, changed, err)
	}
}
