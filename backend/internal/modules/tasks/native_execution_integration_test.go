package tasks_test

import (
	"context"
	"database/sql"
	"testing"
	"testing/synctest"
	"time"

	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

func TestIntegrationDefaultExecutorBudgetAndLegacyRoutes(t *testing.T) {
	s := newTaskSite(t, nil)
	s.tasks.StartDelay = 0
	s.tasks.RunDelay = 30 * time.Millisecond
	s.tasks.MaxSteps = 1
	owner := s.child("默认执行器")
	path := "/api/sessions/" + owner + "/tasks"
	batch := s.request("POST", path, map[string]any{"tasks": []map[string]any{{"title": "制作交付清单", "steps": []string{"阅读", "计算", "检查"}}}}, 201)
	if len(batch.Tasks) != 1 {
		t.Fatal(batch)
	}
	task := batch.Tasks[0]
	scoped := path + "/" + task.ID
	paused := s.awaitTask(task.ID, func(task coretask.Task) bool { return task.WaitingReason == "resource" })
	if paused.Status != "running" || paused.Outcome != "budget_exceeded" || paused.Progress <= 0 || paused.Progress >= 100 {
		t.Fatal(paused)
	}
	before, err := s.tasks.ConvTaskDetail(s.ctx, owner, task.ID, 10, 0)
	if err != nil || len(before.Steps) != 3 || before.Steps[0].Title != "阅读" || before.Steps[0].Status != "done" || before.Steps[1].Status != "pending" {
		t.Fatalf("first checkpoint: %+v %v", before.Steps, err)
	}
	if graph := s.request("GET", path+"/graph?batchId="+task.BatchID, nil, 200); graph.Total != 1 {
		t.Fatalf("graph %+v", graph)
	}
	s.request("GET", "/api/tasks/"+task.ID, nil, 400)
	s.request("POST", "/api/tasks/"+task.ID+"/cancel?sessionId=main", nil, 404)
	s.request("POST", "/api/tasks/"+task.ID+"/retry?sessionId="+owner, nil, 409)
	s.request("POST", scoped+"/resume", nil, 200)
	done := s.awaitTask(task.ID, func(task coretask.Task) bool { return task.EndMessageID != "" })
	if done.Attempt != 1 || done.Status != "done" || done.Progress != 100 || done.ReportMessageID != paused.ReportMessageID {
		t.Fatal(done)
	}
	after, err := s.tasks.ConvTaskDetail(s.ctx, owner, task.ID, 10, 0)
	if err != nil || len(after.Steps) != 3 {
		t.Fatal(after, err)
	}
	for _, step := range after.Steps {
		if step.Status != "done" {
			t.Fatalf("stale displayed step: %+v", step)
		}
	}
	if after.Steps[0].StartedAt != before.Steps[0].StartedAt || after.Steps[0].FinishedAt != before.Steps[0].FinishedAt {
		t.Fatal("already finished step was executed again")
	}
	if team := s.request("GET", "/api/team?sessionId="+owner, nil, 200); team.Total != 1 {
		t.Fatal(team)
	}
	if delivery := s.request("GET", "/api/sessions/"+owner+"/deliverables", nil, 200); delivery.Total != 1 {
		t.Fatal(delivery)
	}
	canceled := s.request("POST", "/api/tasks/"+task.ID+"/cancel?sessionId="+owner, nil, 200).Task
	if canceled.Status != "done" || canceled.UpdatedAt != done.UpdatedAt {
		t.Fatal(canceled)
	}
}

func TestIntegrationLegacyTaskRetryRefusesActiveAndPreservesIdentity(t *testing.T) {
	s := newTaskSite(t, nil)
	session := s.child("旧客户端")
	task, err := s.tasks.Create(s.ctx, coretask.NewTask{SessionID: session, Title: "归档资料"})
	if err != nil {
		t.Fatal(err)
	}
	detail, err := s.tasks.ConvTaskDetail(s.ctx, session, task.ID, 5, 0)
	if err != nil || len(detail.Steps) != 3 || detail.CurrentStepID != task.Steps[0].ID || detail.Steps[0].ID != task.Steps[0].ID {
		t.Fatalf("legacy task missing normalized steps: %+v %v", detail.Steps, err)
	}
	path := "/api/tasks/" + task.ID
	s.request("POST", path+"/retry?sessionId="+session, nil, 409)
	s.request("POST", path+"/cancel?sessionId=main", nil, 404)
	cancelled := s.request("POST", path+"/cancel?sessionId="+session, nil, 200).Task
	if cancelled.Status != "cancelled" || cancelled.EndMessageID == "" {
		t.Fatal(cancelled)
	}
	retried := s.request("POST", path+"/retry?sessionId="+session, nil, 200).Task
	if retried.Status != "queued" || retried.Progress != 0 || retried.Attempt != 2 || retried.ID != task.ID || retried.EndMessageID != "" {
		t.Fatal(retried)
	}
	if s.number("SELECT count(*) FROM messages WHERE id=? AND task_id=?", cancelled.EndMessageID, task.ID) != 1 {
		t.Fatal("previous attempt's receipt vanished")
	}
}

func TestIntegrationFailedWorkflowRetriesOnlyItsEligibleTasks(t *testing.T) {
	s := newTaskSite(t, nil)
	s.tasks.StartDelay = 0
	s.tasks.RunDelay = 8 * time.Millisecond
	s.tasks.MaxSteps = 20
	owner := s.child("失败重试")
	flow, err := s.tasks.CreateWorkflow(s.ctx, coretask.NewWorkflow{SessionID: owner, Title: "资料录入", Tasks: []coretask.NewWorkflowTask{
		{Key: "prepare", Title: "mock:fail 资料核对"}, {Key: "publish", Title: "提交结果", DependsOn: []string{"prepare"}},
	}})
	if err != nil || len(flow.Tasks) != 2 {
		t.Fatal(flow, err)
	}
	failed := s.awaitTask(flow.Tasks[0].ID, func(item coretask.Task) bool { return item.Status == "failed" && item.EndMessageID != "" })
	s.awaitTask(flow.Tasks[1].ID, func(item coretask.Task) bool { return item.Status == "blocked" })
	if failed.Attempt != 3 || failed.FailReason == "" || failed.Outcome != "failed" {
		t.Fatal(failed)
	}
	if s.number("SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务开始：%'", failed.ID) != 3 || s.number("SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务结束：%'", failed.ID) != 1 || s.number("SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务开始：%'", flow.Tasks[1].ID) != 0 {
		t.Fatal("workflow retry repeated the wrong notice or started blocked work")
	}
	if team := s.request("GET", "/api/workflows/"+flow.ID+"/members", nil, 200); team.Total != 2 {
		t.Fatal(team)
	}
	flows, err := s.tasks.ListWorkflows(s.ctx, owner)
	if err != nil || len(flows) != 1 || flows[0].ID != flow.ID {
		t.Fatal(flows, err)
	}
	s.awaitTask(failed.ID, func(coretask.Task) bool {
		return s.number("SELECT count(*) FROM workflows WHERE id=? AND status='failed'", flow.ID) == 1
	})
	s.request("GET", "/api/workflows?sessionId="+owner, nil, 200)
	s.request("GET", "/api/workflows/"+flow.ID, nil, 200)
	s.request("POST", "/api/workflows/"+flow.ID+"/pause", nil, 200)
	s.request("POST", "/api/workflows/"+flow.ID+"/resume", nil, 200)
	if s.number("SELECT count(*) FROM workflows WHERE id=? AND status='failed'", flow.ID) != 1 {
		t.Fatal("a failed terminal workflow was reopened")
	}
}

func TestIntegrationGlobalSlotReleasedToWaitingWorkflow(t *testing.T) {
	t.Setenv("SIMO_MAX_CONCURRENCY", "1")
	starts := make(chan string, 3)
	permit := make(chan struct{}, 3)
	exec := executionFunc(func(ctx context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		starts <- req.Task.ID
		select {
		case <-permit:
			return coretask.ExecutionResult{Summary: "执行完成"}, nil
		case <-ctx.Done():
			return coretask.ExecutionResult{}, ctx.Err()
		}
	})
	s := newTaskSite(t, exec)
	first := s.launch(s.child("占用执行槽"))
	waitFor := func(want string) {
		t.Helper()
		select {
		case id := <-starts:
			if id != want {
				t.Fatalf("started %s, wanted %s", id, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("free slot failed to start %s", want)
		}
	}
	waitFor(first.ID)
	var ids []string
	for _, title := range []string{"上午队列", "下午队列"} {
		flow, err := s.tasks.CreateWorkflow(s.ctx, coretask.NewWorkflow{SessionID: s.child(title), Title: title, Tasks: []coretask.NewWorkflowTask{{Key: "only", Title: "核对"}}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, flow.Tasks[0].ID)
	}
	if s.number("SELECT count(*) FROM tasks WHERE status='pending' AND workflow_id<>''") != 2 {
		t.Fatal("workflows ignored global concurrency")
	}
	for _, id := range ids {
		permit <- struct{}{}
		waitFor(id)
	}
	permit <- struct{}{}
	s.awaitTask(ids[1], func(task coretask.Task) bool { return task.Status == "done" })
}

func TestIntegrationBudgetExactCompletionAndRestartAtLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTaskSite(t, nil)
		s.tasks.StartDelay = time.Second
		s.tasks.RunDelay = 3 * time.Second
		s.tasks.MaxSteps = 3
		owner := s.child("预算边界")
		path := "/api/sessions/" + owner + "/tasks"
		makeTask := func(title string) coretask.Task {
			batch := s.request("POST", path, map[string]any{"tasks": []map[string]any{{"title": title, "steps": []string{"核对", "整理", "归类"}}}}, 201)
			if len(batch.Tasks) != 1 {
				t.Fatal(batch)
			}
			return batch.Tasks[0]
		}
		complete := makeTask("三步刚好用尽三步额度")
		paused := makeTask("收到先前已经用尽的额度")
		if err := s.db.Write(s.ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(s.ctx, `UPDATE tasks SET budget_json='{"maxSteps":3,"usedSteps":3}' WHERE id=?`, paused.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		done := s.awaitTask(complete.ID, func(g coretask.Task) bool { return g.EndMessageID != "" || g.WaitingReason != "" })
		if done.Status != "done" || done.Progress != 100 || done.EndMessageID == "" {
			t.Fatal(done)
		}
		stopped := s.awaitTask(paused.ID, func(g coretask.Task) bool { return g.WaitingReason != "" || g.Status == "done" })
		if stopped.WaitingReason != "resource" || stopped.Status != "running" || stopped.EndMessageID != "" {
			t.Fatal(stopped)
		}
		for _, task := range []coretask.Task{done, stopped} {
			detail, err := s.tasks.ConvTaskDetail(s.ctx, owner, task.ID, 4, 0)
			if err != nil || len(detail.Steps) != 3 || detail.Budget["usedSteps"] != float64(3) {
				t.Fatal(detail, err)
			}
			for _, step := range detail.Steps {
				if task.ID == done.ID && step.Status != "done" || task.ID == paused.ID && (step.Status != "pending" || step.StartedAt != 0 || step.FinishedAt != 0) {
					t.Fatal(task, step)
				}
			}
		}
	})
}

type idleProvider struct {
	*llm.Mock
	entered chan struct{}
	stream  chan llm.Event
}

func (p *idleProvider) Stream(context.Context, llm.ChatRequest) (<-chan llm.Event, error) {
	close(p.entered)
	return p.stream, nil
}
func TestIntegrationCancellationOfIdleProviderDoesNotWaitForAnotherFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		provider := &idleProvider{Mock: llm.NewMock(), entered: make(chan struct{}), stream: make(chan llm.Event)}
		s := newTaskSiteWithProvider(t, nil, provider)
		defer close(provider.stream)
		owner := s.child("无新响应的执行器")
		task := s.launch(owner)
		select {
		case <-provider.entered:
		case <-time.After(time.Second):
			t.Fatal("task did not open model stream")
		}
		synctest.Wait()
		requested := time.Now()
		cancelled, err := s.tasks.Cancel(s.ctx, task.ID)
		if err != nil || cancelled.Status != "cancelled" || cancelled.EndMessageID == "" || time.Since(requested) >= time.Second {
			t.Fatal(cancelled, time.Since(requested), err)
		}
		limited, closeCtx := context.WithTimeout(context.Background(), time.Second)
		defer closeCtx()
		if err := s.tasks.Stop(limited); err != nil {
			t.Fatalf("executor still waiting on an idle provider: %v", err)
		}
		if n := s.number("SELECT COUNT(*) FROM task_artifacts WHERE task_id=?", task.ID); n != 0 {
			t.Fatal(n)
		}
		if n := s.number("SELECT COUNT(*) FROM messages WHERE task_id=? AND text LIKE '任务结束：%'", task.ID); n != 1 {
			t.Fatal(n)
		}
	})
}

func TestIntegrationRecoveryKeepsStartReceiptAndSeparatesUncertainEffects(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTaskSite(t, nil)
		s.tasks.StartDelay = 0
		s.tasks.RunDelay = time.Hour
		s.tasks.MaxSteps = 8
		owner := s.child("中断恢复")
		launch := func(title string) coretask.Task {
			task, err := s.tasks.Create(s.ctx, coretask.NewTask{SessionID: owner, Title: title})
			if err != nil {
				t.Fatal(err)
			}
			return s.awaitTask(task.ID, func(g coretask.Task) bool { return g.ReportMessageID != "" && g.Steps[0].Status == "running" })
		}
		safe := launch("可从已知断点恢复")
		uncertain := launch("副作用尚未确认")
		old := launch("仅有上一轮断点")
		if err := s.tasks.Stop(s.ctx); err != nil {
			t.Fatal(err)
		}
		if err := s.db.Write(s.ctx, func(tx *sql.Tx) error {
			// The source was already billed for completed work and had emitted its progress message.
			if _, err := tx.ExecContext(s.ctx, "UPDATE tasks SET progress=39 WHERE id=?", safe.ID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(s.ctx, "UPDATE tasks SET attempt=2 WHERE id=?", old.ID); err != nil {
				return err
			}
			_, err := tx.ExecContext(s.ctx, `INSERT INTO tool_effects(effect_key,session_id,task_id,attempt,tool,status,created_at) VALUES('unresolved',?,?,?,'write_file','unknown',1)`, owner, uncertain.ID, uncertain.Attempt)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		s.tasks.StartDelay = time.Second
		s.tasks.RunDelay = 3 * time.Second
		if err := s.tasks.Start(s.ctx); err != nil {
			t.Fatal(err)
		}
		resumed, err := s.tasks.Get(s.ctx, safe.ID)
		if err != nil || resumed.Status != "queued" || resumed.ReportMessageID != safe.ReportMessageID || resumed.Progress != 39 || resumed.Attempt != 1 {
			t.Fatal(resumed, err)
		}
		running := s.awaitTask(safe.ID, func(g coretask.Task) bool { return g.Status == "running" })
		if running.ReportMessageID != safe.ReportMessageID || running.Progress != 39 {
			t.Fatal(running)
		}
		finished := s.awaitTask(safe.ID, func(g coretask.Task) bool { return g.Status == "done" && g.EndMessageID != "" })
		if finished.Attempt != safe.Attempt || s.number("SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务开始：%'", safe.ID) != 1 || finished.ReportMessageID != safe.ReportMessageID {
			t.Fatal(finished)
		}
		for _, test := range []struct {
			task         coretask.Task
			want, action string
		}{{safe, "done", "recovered"}, {uncertain, "blocked", "marked_blocked"}, {old, "interrupted", "marked_interrupted"}} {
			saved, err := s.tasks.Get(s.ctx, test.task.ID)
			if err != nil || saved.Status != test.want || s.number("SELECT count(*) FROM recovery_actions WHERE scope='task' AND ref_id=? AND action=?", saved.ID, test.action) != 1 {
				t.Fatal(saved, test, err)
			}
			if saved.Status != "done" && (saved.EndMessageID != "" || s.number("SELECT count(*) FROM task_artifacts WHERE task_id=?", saved.ID) != 0) {
				t.Fatal(saved)
			}
		}
	})
}

func TestIntegrationWaitingDeadlineIsAnnouncedOnceAndNeverAfterCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTaskSite(t, nil)
		owner := s.child("期限提醒")
		due := time.Now().Add(10 * time.Second).UnixMilli()
		batch, err := s.tasks.CreateBatch(s.ctx, owner, coretask.BatchCreateInput{Tasks: []coretask.BatchTaskInput{{Title: "尚待执行", DeadlineAt: due}, {Title: "已被取消", DeadlineAt: due}}})
		if err != nil {
			t.Fatal(err)
		}
		ordered, cancelled := batch.Tasks[0], batch.Tasks[1]
		if _, err := s.tasks.Cancel(s.ctx, cancelled.ID); err != nil {
			t.Fatal(err)
		}
		count := func(id string) int {
			return s.number("SELECT count(*) FROM events WHERE type='task.reminder' AND json_extract(payload,'$.taskId')=?", id)
		}
		if count(ordered.ID) != 0 {
			t.Fatal("early reminder")
		}
		time.Sleep(30 * time.Second)
		synctest.Wait()
		after, err := s.tasks.Get(s.ctx, ordered.ID)
		if err != nil || after.DeadlineRemindedAt < due || after.DeadlineAt != due || after.Status != "queued" || count(ordered.ID) != 1 || count(cancelled.ID) != 0 {
			t.Fatal(after, err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		again, err := s.tasks.Get(s.ctx, ordered.ID)
		if err != nil || again.DeadlineRemindedAt != after.DeadlineRemindedAt || count(ordered.ID) != 1 || count(cancelled.ID) != 0 {
			t.Fatal(again, err)
		}
	})
}
