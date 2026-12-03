package tasks_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	coretask "simo/internal/core/task"
)

func workflowFixtureSQL(t *testing.T, s *taskSite, query string, args ...any) {
	t.Helper()
	if err := s.db.Write(s.ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(s.ctx, query, args...); return err }); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationWorkflowCreationRollsBackRejectedMembersAndCanRunAgain(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("工作流原子创建")
	input := coretask.NewWorkflow{SessionID: owner, Tasks: []coretask.NewWorkflowTask{{Key: " a ", Title: "阶段一"}, {Key: " b ", DependsOn: []string{"a"}}}}
	invalid := []coretask.NewWorkflow{
		{Tasks: input.Tasks}, {SessionID: owner}, {SessionID: owner, Tasks: make([]coretask.NewWorkflowTask, 13)},
		{SessionID: owner, Tasks: []coretask.NewWorkflowTask{{Key: " "}}},
		{SessionID: owner, Tasks: []coretask.NewWorkflowTask{{Key: "a"}, {Key: " a "}}},
		{SessionID: owner, Tasks: []coretask.NewWorkflowTask{{Key: "a", DependsOn: []string{"missing"}}}},
	}
	for _, no := range invalid {
		wf, err := s.tasks.CreateWorkflow(s.ctx, no)
		if err == nil || wf.ID != "" {
			t.Fatal(wf, err)
		}
	}
	for _, insertion := range []string{"workflows", "tasks", "task_steps"} {
		table, when := insertion, ""
		if insertion == "tasks" {
			when = " WHEN NEW.order_index=1"
		}
		if insertion == "task_steps" {
			when = " WHEN NEW.seq=3 AND EXISTS(SELECT 1 FROM tasks t WHERE t.id=NEW.task_id AND t.order_index=1)"
		}
		workflowFixtureSQL(t, s, fmt.Sprintf("CREATE TRIGGER refuse_workflow BEFORE INSERT ON %s%s BEGIN SELECT RAISE(ABORT, 'workflow disk unavailable'); END", table, when))
		got, err := s.tasks.CreateWorkflow(s.ctx, input)
		if err == nil || !strings.Contains(err.Error(), "workflow disk unavailable") || got.ID != "" {
			t.Fatal(insertion, got, err)
		}
		for _, rel := range []string{"workflows", "tasks", "task_steps", "workflow_events"} {
			if n := s.number("SELECT COUNT(*) FROM " + rel); n != 0 {
				t.Fatalf("rejected %s left %d rows in %s", table, n, rel)
			}
		}
		if err := filepath.WalkDir(s.workspace, func(p string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() && strings.HasPrefix(entry.Name(), "task-") {
				return fmt.Errorf("task directory from failed transaction: %s", p)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		workflowFixtureSQL(t, s, "DROP TRIGGER refuse_workflow")
	}
	wf, err := s.tasks.CreateWorkflow(s.ctx, input)
	if err != nil || len(wf.Tasks) != 2 || wf.Title != "工作流" || wf.Tasks[1].Title != "任务 b" || len(wf.Tasks[1].DependsOn) != 1 || wf.Tasks[1].DependsOn[0] != wf.Tasks[0].ID {
		t.Fatal(wf, err)
	}
	if n := s.number("SELECT COUNT(*) FROM task_steps ts JOIN tasks t ON ts.task_id=t.id WHERE t.workflow_id=?", wf.ID); n != 6 {
		t.Fatal(n)
	}
}

func TestIntegrationWorkflowPartialPreservesInflightWorkAndSealsDroppedReceipts(t *testing.T) {
	t.Setenv("SIMO_MAX_CONCURRENCY", "1")
	start := make(chan string, 2)
	release := make(chan struct{})
	s := newTaskSite(t, executionFunc(func(ctx context.Context, r coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		start <- r.Task.ID
		select {
		case <-ctx.Done():
			return coretask.ExecutionResult{}, ctx.Err()
		case <-release:
			return coretask.ExecutionResult{Report: "已汇总"}, nil
		}
	}))
	wf, err := s.tasks.CreateWorkflow(s.ctx, coretask.NewWorkflow{SessionID: s.child("部分完成"), Tasks: []coretask.NewWorkflowTask{{Key: "work", Title: "正在写总结"}, {Key: "drop", Title: "下一份总结", DependsOn: []string{"work"}}}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-start:
		if id != wf.Tasks[0].ID {
			t.Fatal(id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("第一项未启动")
	}
	// A failed child write must be retryable even though the workflow has committed its closure.
	workflowFixtureSQL(t, s, "CREATE TRIGGER refuse_drop BEFORE UPDATE OF outcome ON tasks WHEN NEW.outcome='dropped' BEGIN SELECT RAISE(ABORT,'成员更新失败'); END")
	_, err = s.tasks.MarkWorkflowPartial(s.ctx, wf.ID, "")
	if err == nil || !strings.Contains(err.Error(), "成员更新失败") {
		t.Fatalf("unfinished cleanup returned %v", err)
	}
	workflowFixtureSQL(t, s, "DROP TRIGGER refuse_drop")
	partial, err := s.tasks.MarkWorkflowPartial(s.ctx, wf.ID, "不应覆盖原裁定")
	if err != nil || partial.Status != "partial" || !strings.Contains(partial.Summary, "未开始的任务已停止") || partial.Tasks[0].Status != "running" {
		t.Fatal(partial, err)
	}
	dropped := partial.Tasks[1]
	if dropped.Status != "cancelled" || dropped.Outcome != "dropped" || dropped.Summary != partial.Summary || dropped.ReportMessageID != "" || dropped.EndMessageID == "" || dropped.FinishedAt <= 0 {
		t.Fatal(dropped)
	}
	if n := s.number("SELECT COUNT(*) FROM messages WHERE id=? AND session_id=? AND task_id=? AND workflow_id=? AND category='progress'", dropped.EndMessageID, wf.SessionID, dropped.ID, wf.ID); n != 1 {
		t.Fatal(n)
	}
	for _, action := range []func(context.Context, string) (coretask.Workflow, error){s.tasks.PauseWorkflow, s.tasks.ResumeWorkflow, s.tasks.CancelWorkflow} {
		again, err := action(s.ctx, wf.ID)
		if err != nil || again.Status != "partial" || again.UpdatedAt != partial.UpdatedAt || again.Tasks[1].EndMessageID != dropped.EndMessageID {
			t.Fatal(again, err)
		}
	}
	close(release)
	active := s.awaitTask(wf.Tasks[0].ID, func(x coretask.Task) bool { return x.Status == "done" && x.EndMessageID != "" })
	if active.Attempt != 1 || active.Progress != 100 {
		t.Fatal(active)
	}
	closed, err := s.tasks.MarkWorkflowPartial(s.ctx, wf.ID, "再次关闭")
	if err != nil || closed.Summary != partial.Summary || s.number("SELECT count(*) FROM messages WHERE task_id=? AND category='progress'", dropped.ID) != 1 {
		t.Fatal(closed, err)
	}
	select {
	case id := <-start:
		t.Fatal("dropped member was started", id)
	default:
	}
}

func TestIntegrationWorkflowRecoveryReadsTheLastCommittedCheckpoint(t *testing.T) {
	for _, tc := range []struct{ initial, action, expectedFlow string }{
		{"queued", "resumed", "done"}, {"blocked", "marked_blocked", "paused"}, {"pending", "marked_interrupted", "paused"},
	} {
		t.Run(tc.initial, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newTaskSite(t, nil)
				wf, err := s.tasks.CreateWorkflow(s.ctx, coretask.NewWorkflow{SessionID: s.child("上次运行"), Tasks: []coretask.NewWorkflowTask{{Key: "first", Title: "先前已交付"}, {Key: "second", Title: "尚待执行", DependsOn: []string{"first"}}}})
				if err != nil {
					t.Fatal(err)
				}
				if err := s.tasks.Stop(s.ctx); err != nil {
					t.Fatal(err)
				}
				// A prior process committed an already-completed predecessor and a known child checkpoint.
				workflowFixtureSQL(t, s, "UPDATE tasks SET status='done',outcome='success',progress=100,attempt=2 WHERE id=?", wf.Tasks[0].ID)
				workflowFixtureSQL(t, s, "UPDATE tasks SET status=?,attempt=2 WHERE id=?", tc.initial, wf.Tasks[1].ID)
				calls := make(chan coretask.Task, 2)
				s.tasks.SetExecutor(executionFunc(func(_ context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
					calls <- req.Task
					return coretask.ExecutionResult{Report: "从检查点完成"}, nil
				}))
				s.tasks.StartDelay = 0
				if err := s.tasks.Start(s.ctx); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				time.Sleep(time.Second)
				synctest.Wait()
				got, err := s.tasks.GetWorkflow(s.ctx, wf.ID)
				if err != nil || got.Status != tc.expectedFlow || got.Tasks[0].Attempt != 2 || got.Tasks[0].Progress != 100 {
					t.Fatal(got, err)
				}
				if n := s.number("SELECT count(*) FROM recovery_actions WHERE scope='workflow' AND ref_id=? AND action=?", wf.ID, tc.action); n != 1 {
					t.Fatal(tc.action, n)
				}
				if tc.initial == "queued" {
					select {
					case tsk := <-calls:
						if tsk.ID != wf.Tasks[1].ID || tsk.Attempt != 2 || got.Tasks[1].EndMessageID == "" || got.Progress != 100 {
							t.Fatal(got, tsk)
						}
					default:
						t.Fatal("recovered task did not run")
					}
				} else if got.Tasks[1].Status != tc.initial || got.Tasks[1].EndMessageID != "" {
					t.Fatal(got)
				}
				select {
				case extra := <-calls:
					t.Fatal("unexpected second execution", extra)
				default:
				}
			})
		})
	}
}

func TestIntegrationWorkflowFailedPropagationRollsBackEveryDescendant(t *testing.T) {
	s := newTaskSite(t, nil)
	wf, err := s.tasks.CreateWorkflow(s.ctx, coretask.NewWorkflow{SessionID: s.child("阻断回滚"), Tasks: []coretask.NewWorkflowTask{{Key: "a", Title: "上游"}, {Key: "b", Title: "中间", DependsOn: []string{"a"}}, {Key: "c", Title: "下游", DependsOn: []string{"b"}}}})
	if err != nil {
		t.Fatal(err)
	}
	workflowFixtureSQL(t, s, "CREATE TRIGGER refuse_last BEFORE UPDATE OF status ON tasks WHEN NEW.title='下游' AND NEW.status='blocked' BEGIN SELECT RAISE(ABORT,'busy'); END")
	source, err := s.tasks.Cancel(s.ctx, wf.Tasks[0].ID)
	if err != nil || source.Status != "cancelled" {
		t.Fatal(source, err)
	}
	for _, member := range wf.Tasks[1:] {
		got, err := s.tasks.Get(s.ctx, member.ID)
		if err != nil || got.Status != "pending" || got.Outcome != "" {
			t.Fatalf("failed propagation committed member %+v: %v", got, err)
		}
	}
}

func TestIntegrationWorkflowControlsRejectMissingAndUnwritableRows(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("工作流写入失败")
	input := coretask.NewWorkflow{SessionID: owner, Tasks: []coretask.NewWorkflowTask{{Key: "one", Title: "台账"}}}
	wf, err := s.tasks.CreateWorkflow(s.ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	workflowFixtureSQL(t, s, "CREATE TRIGGER refuse_state BEFORE UPDATE OF status ON workflows BEGIN SELECT RAISE(ABORT,'状态未能写入'); END")
	controls := []struct {
		name string
		run  func(context.Context, string) (coretask.Workflow, error)
	}{
		{"pause", s.tasks.PauseWorkflow}, {"resume", s.tasks.ResumeWorkflow}, {"cancel", s.tasks.CancelWorkflow},
		{"partial", func(ctx context.Context, id string) (coretask.Workflow, error) {
			return s.tasks.MarkWorkflowPartial(ctx, id, "已交付前半部分")
		}},
	}
	for _, op := range controls {
		missing, err := op.run(s.ctx, "missing")
		if err == nil || missing.ID != "" {
			t.Fatal(op.name, missing, err)
		}
		got, err := op.run(s.ctx, wf.ID)
		if err == nil || !strings.Contains(err.Error(), "状态未能写入") || got.ID != "" {
			t.Fatal(op.name, got, err)
		}
	}
	after, err := s.tasks.GetWorkflow(s.ctx, wf.ID)
	if err != nil || after.Status != "running" || after.Summary != "" || after.Tasks[0].Status != "queued" {
		t.Fatal(after, err)
	}
	if n := s.number("SELECT count(*) FROM workflow_events WHERE workflow_id=? AND type='workflow.updated'", wf.ID); n != 0 {
		t.Fatal(n)
	}
	workflowFixtureSQL(t, s, "DROP TRIGGER refuse_state")
	workflowFixtureSQL(t, s, "CREATE TRIGGER refuse_child_cancel BEFORE UPDATE OF status ON tasks WHEN NEW.status='cancelled' BEGIN SELECT RAISE(ABORT,'状态未提交'); END")
	if got, err := s.tasks.CancelWorkflow(s.ctx, wf.ID); err == nil || got.ID != "" {
		t.Fatal(got, err)
	}
	workflowFixtureSQL(t, s, "DROP TRIGGER refuse_child_cancel")
	cancelled, err := s.tasks.CancelWorkflow(s.ctx, wf.ID)
	if err != nil || cancelled.Status != "cancelled" || len(cancelled.Tasks) != 1 || cancelled.Tasks[0].EndMessageID == "" {
		t.Fatal(cancelled, err)
	}
	closed, err := s.tasks.MarkWorkflowPartial(s.ctx, wf.ID, "另一种结论")
	if err != nil || closed.Status != "cancelled" || closed.Summary != cancelled.Summary {
		t.Fatal(closed, err)
	}
}

func TestIntegrationWorkflowReadFailuresKeepStoredOwnershipAndNeverInventEmptyWork(t *testing.T) {
	s := newTaskSite(t, nil)
	owner := s.child("历史数据修复")
	wf, err := s.tasks.CreateWorkflow(s.ctx, coretask.NewWorkflow{SessionID: owner, Tasks: []coretask.NewWorkflowTask{{Key: "a", Title: "安全存档"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, mutation := range []struct{ change, undo string }{
		{"ALTER TABLE task_artifacts RENAME TO old_artifacts", "ALTER TABLE old_artifacts RENAME TO task_artifacts"},
		{"ALTER TABLE tasks RENAME TO old_tasks", "ALTER TABLE old_tasks RENAME TO tasks"},
		{"ALTER TABLE workflows RENAME TO old_workflows", "ALTER TABLE old_workflows RENAME TO workflows"},
		{"UPDATE tasks SET attempt='old-invalid'", "UPDATE tasks SET attempt=1"},
		{"UPDATE workflows SET updated_at='old-invalid'", "UPDATE workflows SET updated_at=1"},
	} {
		workflowFixtureSQL(t, s, mutation.change)
		got, err := s.tasks.GetWorkflow(s.ctx, wf.ID)
		if err == nil || got.ID != "" {
			t.Fatal(mutation.change, got, err)
		}
		items, err := s.tasks.ListWorkflows(s.ctx, owner)
		if err == nil || items != nil {
			t.Fatal(mutation.change, items, err)
		}
		workflowFixtureSQL(t, s, mutation.undo)
	}
	read, err := s.tasks.GetWorkflow(s.ctx, wf.ID)
	if err != nil || read.SessionID != owner || len(read.Tasks) != 1 || read.Tasks[0].ID != wf.Tasks[0].ID {
		t.Fatal(read, err)
	}
	workflowFixtureSQL(t, s, `INSERT INTO workflows(id,session_id,title,status,plan_json,summary,created_at,updated_at)
		VALUES('legacy-plan',?,'尚未派发','draft','{}','',1,1)`, owner)
	empty, err := s.tasks.GetWorkflow(s.ctx, "legacy-plan")
	if err != nil || len(empty.Tasks) != 0 || empty.Progress != 0 || empty.SessionID != owner {
		t.Fatal(empty, err)
	}
}

func TestIntegrationWorkflowConcurrentClosureKeepsOneTerminalDecision(t *testing.T) {
	s := newTaskSite(t, nil)
	wf, err := s.tasks.CreateWorkflow(s.ctx, coretask.NewWorkflow{SessionID: s.child("多端同时收口"), Tasks: []coretask.NewWorkflowTask{{Key: "a", Title: "核分录"}, {Key: "b", Title: "对账", DependsOn: []string{"a"}}}})
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		operation string
		wf        coretask.Workflow
		err       error
	}
	ready := make(chan struct{}, 24)
	start := make(chan struct{})
	finished := make(chan result, 24)
	for i := 0; i < 24; i++ {
		go func(i int) {
			ready <- struct{}{}
			<-start
			var wr coretask.Workflow
			var issue error
			var op string
			switch i % 4 {
			case 0:
				op = "pause"
				wr, issue = s.tasks.PauseWorkflow(s.ctx, wf.ID)
			case 1:
				op = "resume"
				wr, issue = s.tasks.ResumeWorkflow(s.ctx, wf.ID)
			case 2:
				op = "cancel"
				wr, issue = s.tasks.CancelWorkflow(s.ctx, wf.ID)
			default:
				op = "partial"
				wr, issue = s.tasks.MarkWorkflowPartial(s.ctx, wf.ID, "接受已有成果")
			}
			finished <- result{op, wr, issue}
		}(i)
	}
	for i := 0; i < 24; i++ {
		<-ready
	}
	close(start)
	var terminal string
	for i := 0; i < 24; i++ {
		ret := <-finished
		if ret.err != nil || ret.wf.ID != wf.ID {
			t.Fatal(ret)
		}
		if ret.operation == "cancel" || ret.operation == "partial" {
			if ret.wf.Status != "cancelled" && ret.wf.Status != "partial" {
				t.Fatal(ret)
			}
			if terminal == "" {
				terminal = ret.wf.Status
			} else if terminal != ret.wf.Status {
				t.Fatalf("inconsistent terminal decisions %s and %s", terminal, ret.wf.Status)
			}
		}
	}
	done, err := s.tasks.GetWorkflow(s.ctx, wf.ID)
	if err != nil || done.Status != terminal || len(done.Tasks) != 2 {
		t.Fatal(done, err)
	}
	for _, m := range done.Tasks {
		if m.Status != "cancelled" || m.EndMessageID == "" || s.number("SELECT count(*) FROM messages WHERE task_id=? AND category='progress'", m.ID) != 1 {
			t.Fatal(m)
		}
	}
}

func TestIntegrationWorkflowReportReadsActualPublicArtifactsAndOmitsProcessFiles(t *testing.T) {
	for _, tc := range []struct {
		title, report   string
		mustAppendNames bool
	}{
		{"自然语言报告已包含交付物", "请核查明细.csv。", false}, {"独立文件交付", "结论已复核。", true},
	} {
		t.Run(tc.title, func(t *testing.T) {
			begin := make(chan struct{})
			allow := make(chan struct{})
			s := newTaskSite(t, executionFunc(func(ctx context.Context, req coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
				close(begin)
				select {
				case <-ctx.Done():
					return coretask.ExecutionResult{}, ctx.Err()
				case <-allow:
					return coretask.ExecutionResult{Report: tc.report}, nil
				}
			}))
			wf, err := s.tasks.CreateWorkflow(s.ctx, coretask.NewWorkflow{SessionID: s.child("财务摘要"), Tasks: []coretask.NewWorkflowTask{{Key: "a", Title: "对账结论"}}})
			if err != nil {
				t.Fatal(err)
			}
			task := wf.Tasks[0]
			select {
			case <-begin:
			case <-time.After(5 * time.Second):
				t.Fatal("reporting task did not start")
			}
			for i, file := range []struct{ name, kind string }{{"明细.csv", "user_delivery"}, {"附件.txt", "user_delivery"}, {"内部过程.md", "internal"}} {
				workflowFixtureSQL(t, s, `INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope,workspace_rel_path)
					VALUES (?,?,?,?,?,?,?,?,'legacy_artifacts','')`, fmt.Sprintf("file-%d", i), task.ID, file.name, file.name, "text/plain", 10, i+1, file.kind)
			}
			close(allow)
			s.awaitTask(task.ID, func(item coretask.Task) bool {
				return item.Status == "done" && s.number("SELECT count(*) FROM events WHERE type='task.report' AND json_extract(payload,'$.taskId')=? AND json_extract(payload,'$.text') IS NOT NULL", item.ID) > 0
			})
			var text, reportID string
			var count int
			err = s.db.QueryRow(s.ctx, `SELECT json_extract(payload,'$.text'),json_extract(payload,'$.reportId'),json_array_length(payload,'$.artifacts') FROM events
				WHERE type='task.report' AND json_extract(payload,'$.taskId')=? AND json_extract(payload,'$.reportId')<>'' ORDER BY id DESC LIMIT 1`, task.ID).Scan(&text, &reportID, &count)
			if err != nil || count != 2 || strings.Contains(text, "内部过程") || strings.Contains(text, "report-attempt") || !strings.Contains(text, tc.report) || !strings.Contains(text, "下一任务") || strings.Count(text, "明细.csv") != 1 {
				t.Fatal(text, reportID, count, err)
			}
			if tc.mustAppendNames && !strings.Contains(text, "明细.csv、附件.txt") {
				t.Fatal(text)
			}
			item, err := s.tasks.Get(s.ctx, task.ID)
			if err != nil || reportID != item.EndMessageID {
				t.Fatal(item, reportID, err)
			}
		})
	}
}

func TestIntegrationWorkflowAutomaticRetryFailureKeepsOriginalAttempt(t *testing.T) {
	started := make(chan int, 3)
	release := make(chan struct{})
	s := newTaskSite(t, executionFunc(func(ctx context.Context, r coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		started <- r.Task.Attempt
		select {
		case <-ctx.Done():
			return coretask.ExecutionResult{}, ctx.Err()
		case <-release:
			return coretask.ExecutionResult{}, errors.New("上游服务拒绝")
		}
	}))
	wf, err := s.tasks.CreateWorkflow(s.ctx, coretask.NewWorkflow{SessionID: s.child("事务失败"), Tasks: []coretask.NewWorkflowTask{{Key: "a", Title: "首次读取"}}})
	if err != nil {
		t.Fatal(err)
	}
	task := wf.Tasks[0]
	select {
	case attempt := <-started:
		if attempt != 1 {
			t.Fatal(attempt)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no dispatch")
	}
	workflowFixtureSQL(t, s, "CREATE TRIGGER retry_unavailable BEFORE UPDATE ON task_steps WHEN NEW.status='pending' AND OLD.status='failed' BEGIN SELECT RAISE(ABORT,'retry writer unavailable'); END")
	close(release)
	fail := s.awaitTask(task.ID, func(item coretask.Task) bool { return item.Status == "failed" })
	if err := s.tasks.Stop(s.ctx); err != nil {
		t.Fatal(err)
	}
	if fail.Attempt != 1 || fail.FailReason == "" || s.number("SELECT count(*) FROM tasks WHERE id=? AND attempt=1 AND status='failed'", task.ID) != 1 || s.number("SELECT count(*) FROM task_steps WHERE task_id=? AND status='failed'", task.ID) == 0 {
		t.Fatal(fail)
	}
	select {
	case attempt := <-started:
		t.Fatal("failed retry transaction dispatched attempt", attempt)
	default:
	}
}

func TestIntegrationWorkflowFailureReleasesExecutionSlotForIndependentWork(t *testing.T) {
	t.Setenv("SIMO_MAX_CONCURRENCY", "1")
	t.Setenv("SIMO_WORKFLOW_CONCURRENCY", "1")
	started := make(chan coretask.ExecutionRequest, 8)
	s := newTaskSite(t, executionFunc(func(_ context.Context, request coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		started <- request
		if request.Task.Title == "Failing member" {
			return coretask.ExecutionResult{}, errors.New("member executor failed")
		}
		return coretask.ExecutionResult{Summary: "独立成员已完成", Report: "独立任务完成。", Steps: 1}, nil
	}))
	wf, err := s.tasks.CreateWorkflow(s.ctx, coretask.NewWorkflow{
		SessionID: s.child("失败后释放执行槽"),
		Tasks: []coretask.NewWorkflowTask{
			{Key: "failure", Title: "Failing member"},
			{Key: "independent", Title: "Independent member"},
		},
	})
	if err != nil || len(wf.Tasks) != 2 {
		t.Fatalf("create independent workflow members: %+v err=%v", wf, err)
	}
	waitAttempt := func(wantTask string, wantAttempt int) coretask.ExecutionRequest {
		t.Helper()
		select {
		case request := <-started:
			if request.Task.ID != wantTask || request.Task.Attempt != wantAttempt {
				t.Fatalf("execution slot order: got task=%s attempt=%d, want task=%s attempt=%d", request.Task.ID, request.Task.Attempt, wantTask, wantAttempt)
			}
			return request
		case <-time.After(15 * time.Second):
			t.Fatalf("timed out waiting for task %s attempt %d; failed work did not release the execution slot", wantTask, wantAttempt)
			return coretask.ExecutionRequest{}
		}
	}
	waitAttempt(wf.Tasks[0].ID, 1)
	waitAttempt(wf.Tasks[0].ID, 2)
	waitAttempt(wf.Tasks[0].ID, 3)
	waitAttempt(wf.Tasks[1].ID, 1)
	failed := s.awaitTask(wf.Tasks[0].ID, func(task coretask.Task) bool { return task.Status == coretask.StatusFailed })
	done := s.awaitTask(wf.Tasks[1].ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
	if failed.Attempt != 3 || failed.FailReason == "" || done.Progress != 100 {
		t.Fatalf("terminal workflow task states: failed=%+v done=%+v", failed, done)
	}
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	var workflow coretask.Workflow
	for {
		workflow, err = s.tasks.GetWorkflow(s.ctx, wf.ID)
		if err != nil {
			t.Fatal(err)
		}
		if workflow.Status == "failed" {
			break
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("workflow did not close after the failed and independent tasks became terminal: %+v", workflow)
		}
	}
	if len(workflow.Tasks) != 2 {
		t.Fatalf("workflow lost tasks after releasing the execution slot: %+v", workflow)
	}
	if err := s.tasks.Stop(s.ctx); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationWorkflowCreationRejectsMissingScopeAndOversizedBatches(t *testing.T) {
	s := newTaskSite(t, executionFunc(func(context.Context, coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
		return coretask.ExecutionResult{Summary: "unused"}, nil
	}))
	tooMany := make([]coretask.NewWorkflowTask, 13) // The public workflow limit is twelve tasks.
	for index := range tooMany {
		tooMany[index] = coretask.NewWorkflowTask{Key: fmt.Sprintf("member-%02d", index), Title: "Member work"}
	}
	cases := []struct {
		name  string
		input coretask.NewWorkflow
	}{
		{name: "missing coordinator", input: coretask.NewWorkflow{Tasks: []coretask.NewWorkflowTask{{Key: "one", Title: "One"}}}},
		{name: "empty batch", input: coretask.NewWorkflow{SessionID: s.child("empty-workflow"), Tasks: []coretask.NewWorkflowTask{}}},
		{name: "oversized batch", input: coretask.NewWorkflow{SessionID: s.child("oversized-workflow"), Tasks: tooMany}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := s.tasks.CreateWorkflow(s.ctx, testCase.input); err == nil {
				t.Fatal("invalid workflow was accepted")
			}
		})
	}
	var persisted int
	if err := s.db.QueryRow(s.ctx, "SELECT COUNT(*) FROM workflows").Scan(&persisted); err != nil || persisted != 0 {
		t.Fatalf("rejected workflow request persisted a partial record: count=%d err=%v", persisted, err)
	}
	if err := s.tasks.Stop(s.ctx); err != nil {
		t.Fatal(err)
	}
}
