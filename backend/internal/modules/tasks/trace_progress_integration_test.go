package tasks_test

import (
	"context"
	"fmt"
	coretask "simo/internal/core/task"
	"sync"
	"testing"
)

type parallelTraceExecutor struct{ executionFunc }

func (parallelTraceExecutor) ExecuteTaskWithTrace(_ context.Context, _ coretask.ExecutionRequest, action func(string, string)) (coretask.ExecutionResult, error) {
	var group sync.WaitGroup
	start := make(chan struct{})
	for n := range 16 {
		group.Add(1)
		go func() { defer group.Done(); <-start; action("read", fmt.Sprintf("读取第%d份资料", n)) }()
	}
	close(start)
	group.Wait()
	return coretask.ExecutionResult{Report: "已完成所有读取", Steps: 1}, nil
}

func TestIntegrationConcurrentActionsKeepEveryTraceWhenPaging(t *testing.T) {
	s := newTaskSite(t, parallelTraceExecutor{})
	owner := s.child("并发进度")
	task := s.launch(owner)
	s.awaitTask(task.ID, func(got coretask.Task) bool { return got.Status == "done" && got.EndMessageID != "" })
	seen := map[string]bool{}
	bySeq := map[int]string{}
	var cursor int
	for page := 0; page < 4; page++ {
		detail, err := s.tasks.ConvTaskDetail(s.ctx, owner, task.ID, 4, cursor)
		if err != nil || len(detail.Traces) != 4 || detail.TracesHasMore != (page < 3) {
			t.Fatal(page, cursor, detail, err)
		}
		for i, tr := range detail.Traces {
			want := 13 - page*4 + i
			if tr.Seq != want || tr.TaskID != task.ID || tr.Tool != "read" || tr.Category != "action" || tr.StepID == "" || seen[tr.Text] || bySeq[tr.Seq] != "" {
				t.Fatal(tr, page, seen, bySeq)
			}
			seen[tr.Text] = true
			bySeq[tr.Seq] = tr.ID
		}
		cursor = detail.Traces[0].Seq
	}
	if len(seen) != 16 || len(bySeq) != 16 {
		t.Fatal(seen, bySeq)
	}
}
