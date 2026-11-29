package tasks_test

import (
	"testing"
	"testing/synctest"
	"time"

	coretask "simo/internal/core/task"
)

func TestIntegrationOfflineRecoveryReusesItsStartReceiptAcrossFailedClaims(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		site := newTaskSite(t, nil)
		owner := site.child("保留旧尝试回执")
		path := "/api/sessions/" + owner + "/tasks"
		site.tasks.StartDelay, site.tasks.RunDelay = 0, time.Hour
		items := site.request("POST", path, coretask.BatchCreateInput{Mode: "react", Title: "继续原凭证复核"}, 201).Tasks
		if len(items) != 1 {
			t.Fatalf("expected one original admitted task, got %+v", items)
		}
		id := items[0].ID
		path += "/" + id
		synctest.Wait()
		original := site.request("GET", path, nil, 200).Task
		if original.Status != coretask.StatusRunning || original.ReportMessageID == "" || len(original.Steps) == 0 || original.Steps[0].Status != "running" {
			t.Fatalf("original worker did not store its running checkpoint: %+v", original)
		}
		stop := func() {
			t.Helper()
			if err := site.tasks.Stop(site.ctx); err != nil {
				t.Fatal(err)
			}
		}
		start := func() {
			t.Helper()
			if err := site.tasks.Start(site.ctx); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		check := func(status string, recovered int) {
			t.Helper()
			current := site.request("GET", path, nil, 200).Task
			if current.Status != status || current.Attempt != 1 || current.ReportMessageID != original.ReportMessageID || current.EndMessageID != "" ||
				site.number(`SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务开始：%'`, id) != 1 ||
				site.number(`SELECT count(*) FROM recovery_actions WHERE scope='task' AND ref_id=? AND action='recovered'`, id) != recovered {
				t.Fatalf("failed recovery changed the committed start identity or state: %+v", current)
			}
		}
		stop()
		i95TaskWrite(t, site, `CREATE TRIGGER reject_offline_recovery BEFORE UPDATE OF status ON tasks
			WHEN OLD.status='running' AND NEW.status='queued' BEGIN SELECT RAISE(ABORT,'recovery write unavailable'); END`)
		start()
		check(coretask.StatusRunning, 0)
		stop()
		i95TaskWrite(t, site, `DROP TRIGGER reject_offline_recovery`)
		i95TaskWrite(t, site, `CREATE TRIGGER reject_offline_recovery BEFORE UPDATE OF status ON tasks
			WHEN OLD.status='queued' AND NEW.status='running' AND OLD.report_message_id<>''
			BEGIN SELECT RAISE(ABORT,'existing start receipt unavailable'); END`)
		start()
		check(coretask.StatusQueued, 1)
		stop()
		i95TaskWrite(t, site, `DROP TRIGGER reject_offline_recovery`)
		site.tasks.RunDelay = 25 * time.Millisecond
		start()
		finished := site.awaitTask(id, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
		if finished.ReportMessageID != original.ReportMessageID || finished.Attempt != 1 ||
			site.number(`SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务开始：%'`, id) != 1 ||
			site.number(`SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务结束：%'`, id) != 1 {
			t.Fatalf("completed offline recovery duplicated a receipt: %+v", finished)
		}
	})
}

func TestIntegrationTaskRetryCannotClaimAStartWhileItsWorkflowIsPaused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		site := newTaskSite(t, nil)
		owner := site.child("暂停后的合法重试")
		flow, err := site.tasks.CreateWorkflow(t.Context(), coretask.NewWorkflow{SessionID: owner, Title: "验收流程", Tasks: []coretask.NewWorkflowTask{
			{Key: "first", Title: "核验凭证"}, {Key: "second", Title: "记录验收", DependsOn: []string{"first"}},
		}})
		if err != nil || len(flow.Tasks) != 2 {
			t.Fatalf("workflow admission = %+v / %v", flow, err)
		}
		workflowRoute := "/api/workflows/" + flow.ID
		path := "/api/sessions/" + owner + "/tasks/" + flow.Tasks[0].ID
		i95TaskHTTP(t, site, "POST", workflowRoute+"/pause", "", 200, nil)
		original := site.request("POST", path+"/cancel", nil, 200).Task
		if original.Status != coretask.StatusCancelled || original.Attempt != 1 || original.EndMessageID == "" {
			t.Fatalf("workflow task cancellation did not settle the original attempt: %+v", original)
		}
		site.tasks.StartDelay, site.tasks.RunDelay = 0, 30*time.Millisecond
		site.request("POST", path+"/retry", nil, 200)
		synctest.Wait()
		blocked := site.request("GET", path, nil, 200).Task
		if blocked.Attempt != 2 || blocked.ReportMessageID != "" || blocked.EndMessageID != "" || blocked.Status == coretask.StatusRunning ||
			site.number(`SELECT count(*) FROM events WHERE type='task.updated' AND json_extract(payload,'$.id')=?
			AND json_extract(payload,'$.status')='running'`, blocked.ID) != 0 {
			t.Fatalf("a retry took a worker slot while the owning workflow was paused: %+v", blocked)
		}
		attempt := site.request("POST", path+"/cancel", nil, 200).Task
		if attempt.Status != coretask.StatusCancelled || attempt.Attempt != 2 || attempt.EndMessageID == "" || attempt.EndMessageID == original.EndMessageID {
			t.Fatalf("second attempt did not preserve its separate cancellation identity: %+v", attempt)
		}
		i95TaskHTTP(t, site, "POST", workflowRoute+"/resume", "", 200, nil)
		site.request("POST", path+"/retry", nil, 200)
		finished := site.awaitTask(original.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
		child := site.awaitTask(flow.Tasks[1].ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
		if finished.Attempt != 3 || finished.ReportMessageID == "" || child.Attempt != 1 ||
			site.number(`SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务开始：%'`, original.ID) != 1 {
			t.Fatalf("allowed worker did not consume exactly one start and the original downstream: %+v / %+v", finished, child)
		}
	})
}

func TestIntegrationPausedWorkflowDispatchSerializesWithItsOldTimerAndStandaloneQueue(t *testing.T) {
	t.Setenv("SIMO_MAX_CONCURRENCY", "1")
	t.Run("standalone queued reservation", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			site := newTaskSite(t, nil)
			owner := site.child("共享待执行额度")
			site.tasks.RunDelay = 20 * time.Millisecond
			path := "/api/sessions/" + owner + "/tasks"
			queued := site.request("POST", path, coretask.BatchCreateInput{Mode: "react", Title: "仍占槽的独立任务"}, 201).Tasks[0]
			synctest.Wait()
			flow, err := site.tasks.CreateWorkflow(t.Context(), coretask.NewWorkflow{SessionID: owner, Title: "等待释放槽位",
				Tasks: []coretask.NewWorkflowTask{{Key: "ready", Title: "核验可用凭证"}}})
			if err != nil || len(flow.Tasks) != 1 {
				t.Fatalf("workflow admission = %+v / %v", flow, err)
			}
			if original := site.request("GET", path+"/"+queued.ID, nil, 200).Task; original.Status != coretask.StatusQueued || original.ReportMessageID != "" {
				t.Fatalf("independent fixture did not reserve a queued slot: %+v", original)
			}
			if waiting := site.request("GET", path+"/"+flow.Tasks[0].ID, nil, 200).Task; waiting.Status != coretask.StatusPending || waiting.ReportMessageID != "" {
				t.Fatalf("workflow ignored an accepted standalone queued reservation: %+v", waiting)
			}
			site.tasks.StartDelay = 0
			cancelled := site.request("POST", path+"/"+queued.ID+"/cancel", nil, 200).Task
			done := site.awaitTask(flow.Tasks[0].ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
			if cancelled.ReportMessageID != "" || cancelled.EndMessageID == "" || done.Attempt != 1 || done.ReportMessageID == "" || done.EndMessageID == "" {
				t.Fatalf("release did not wake just the pending workflow: %+v / %+v", cancelled, done)
			}
		})
	})
	t.Run("immediate pause-resume with an old queued timer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			site := newTaskSite(t, nil)
			owner := site.child("结束旧计时器后的恢复")
			site.tasks.RunDelay = 20 * time.Millisecond
			flow, err := site.tasks.CreateWorkflow(t.Context(), coretask.NewWorkflow{SessionID: owner, Title: "只领取一次",
				Tasks: []coretask.NewWorkflowTask{{Key: "ready", Title: "领取已排验收"}}})
			if err != nil || len(flow.Tasks) != 1 {
				t.Fatalf("workflow admission = %+v / %v", flow, err)
			}
			synctest.Wait()
			id := flow.Tasks[0].ID
			path := "/api/sessions/" + owner + "/tasks/" + id
			workflow := "/api/workflows/" + flow.ID
			if queued := site.request("GET", path, nil, 200).Task; queued.Status != coretask.StatusQueued || queued.ReportMessageID != "" {
				t.Fatalf("old timer was not holding the original queue: %+v", queued)
			}
			site.tasks.StartDelay = 0
			i95TaskHTTP(t, site, "POST", workflow+"/pause", "", 200, nil)
			// Do not wait for a worker exit between the two real control requests.
			i95TaskHTTP(t, site, "POST", workflow+"/resume", "", 200, nil)
			done := site.awaitTask(id, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
			if done.Attempt != 1 || done.ReportMessageID == "" ||
				site.number(`SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务开始：%'`, id) != 1 {
				t.Fatalf("old timer cleanup lost or duplicated the resumed handle: %+v", done)
			}
		})
	})
}

func TestIntegrationPauseKeepsQueuedWorkersWhenItsParkingTransactionRollsBack(t *testing.T) {
	t.Setenv("SIMO_MAX_CONCURRENCY", "2")
	t.Setenv("SIMO_WORKFLOW_CONCURRENCY", "2")
	synctest.Test(t, func(t *testing.T) {
		site := newTaskSite(t, nil)
		site.tasks.StartDelay, site.tasks.RunDelay = 2*time.Second, 20*time.Millisecond
		owner := site.child("保留待执行凭证")
		flow, err := site.tasks.CreateWorkflow(t.Context(), coretask.NewWorkflow{SessionID: owner, Title: "验证暂停事务", Tasks: []coretask.NewWorkflowTask{
			{Key: "first", Title: "核对原始目录"}, {Key: "second", Title: "核对凭证编号"},
		}})
		if err != nil || len(flow.Tasks) != 2 {
			t.Fatalf("workflow admission = %+v / %v", flow, err)
		}
		synctest.Wait()
		i95TaskWrite(t, site, `CREATE TRIGGER corrupt_parked_generation AFTER UPDATE OF status ON workflows
			WHEN NEW.status='paused' BEGIN UPDATE tasks SET attempt='unreadable generation'
			WHERE workflow_id=NEW.id AND title='核对凭证编号'; END`)
		path := "/api/workflows/" + flow.ID
		i95TaskHTTP(t, site, "POST", path+"/pause", "", 500, nil)
		before := i95TaskDecode[struct{ Workflow coretask.Workflow }](t, i95TaskHTTP(t, site, "GET", path, "", 200, nil)).Workflow
		if before.Status != "running" || len(before.Tasks) != 2 {
			t.Fatalf("failed pause changed the visible workflow: %+v", before)
		}
		for _, member := range before.Tasks {
			if member.Status != coretask.StatusQueued || member.Attempt != 1 || member.ReportMessageID != "" || member.EndMessageID != "" {
				t.Fatalf("failed pause did not restore the original worker's queue: %+v", member)
			}
		}
		if reports := site.number(`SELECT count(*) FROM events WHERE type='task.report' AND json_extract(payload,'$.workflowId')=?
			AND json_extract(payload,'$.text') LIKE '工作流已暂停%'`, flow.ID); reports != 0 {
			t.Fatalf("failed pause announced %d pause receipts", reports)
		}
		i95TaskWrite(t, site, `DROP TRIGGER corrupt_parked_generation`)
		for _, member := range flow.Tasks {
			done := site.awaitTask(member.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
			if done.Attempt != 1 || done.ReportMessageID == "" || site.number(`SELECT count(*) FROM messages
				WHERE task_id=? AND text LIKE '任务开始：%'`, member.ID) != 1 {
				t.Fatalf("failed pause canceled or duplicated an existing worker: %+v", done)
			}
		}
	})
}

func TestIntegrationRetryRestoresExecutableStepsForALegacyTaskWithoutThem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		site := newTaskSite(t, nil)
		site.tasks.StartDelay, site.tasks.RunDelay = time.Second, 20*time.Millisecond
		owner := site.child("复用历史任务")
		base := "/api/sessions/" + owner + "/tasks"
		created := site.request("POST", base, coretask.BatchCreateInput{Mode: "react", Title: "续做纸质凭证核验"}, 201).Tasks
		if len(created) != 1 {
			t.Fatalf("expected one task, got %+v", created)
		}
		id := created[0].ID
		path := base + "/" + id
		canceled := site.request("POST", path+"/cancel", nil, 200).Task
		if canceled.Status != coretask.StatusCancelled || canceled.EndMessageID == "" {
			t.Fatalf("the previous attempt did not settle: %+v", canceled)
		}
		// An early catalog retained task rows before phase and step materialization.
		i95TaskWrite(t, site, `DELETE FROM task_steps WHERE task_id=?`, id)
		i95TaskWrite(t, site, `UPDATE tasks SET phases='null',steps='null' WHERE id=?`, id)
		retry := site.request("POST", path+"/retry", nil, 200).Task
		if retry.ID != id || retry.Attempt != 2 || retry.Status != coretask.StatusQueued || len(retry.Phases) != 3 || len(retry.Steps) != 3 {
			t.Fatalf("retry did not restore the absent legacy phase and step plan: %+v", retry)
		}
		for _, step := range retry.Steps {
			if step.ID == "" || step.Status != "pending" {
				t.Fatalf("restored plan has an invalid step: %+v", step)
			}
		}
		done := site.awaitTask(id, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
		if done.Attempt != 2 || done.EndMessageID == canceled.EndMessageID || len(done.Steps) != len(retry.Steps) ||
			site.number(`SELECT count(*) FROM task_artifacts WHERE task_id=? AND name='report-attempt-2.md'`, id) != 1 ||
			site.number(`SELECT count(*) FROM messages WHERE id=? AND task_id=?`, canceled.EndMessageID, id) != 1 {
			t.Fatalf("retry lost older receipts or failed to publish the restored work: %+v", done)
		}
		for i, step := range done.Steps {
			if step.ID != retry.Steps[i].ID || step.Status != "done" {
				t.Fatalf("execution did not settle the restored step: %+v", step)
			}
		}
	})
}

func TestIntegrationStartupLeavesWorkflowsQueuedWhenTheirCatalogIsUnavailable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		site := newTaskSite(t, nil)
		owner := site.child("恢复工作流目录")
		flow, err := site.tasks.CreateWorkflow(t.Context(), coretask.NewWorkflow{SessionID: owner, Title: "恢复原定核验", Tasks: []coretask.NewWorkflowTask{{Key: "first", Title: "校对原始签署记录"}}})
		if err != nil || len(flow.Tasks) != 1 {
			t.Fatalf("workflow admission = %+v / %v", flow, err)
		}
		path := "/api/sessions/" + owner + "/tasks"
		standalone := site.request("POST", path, coretask.BatchCreateInput{Mode: "react", Title: "核对现有授权"}, 201).Tasks[0]
		if err := site.tasks.Stop(site.ctx); err != nil {
			t.Fatal(err)
		}
		site.tasks.StartDelay, site.tasks.RunDelay = 0, 20*time.Millisecond
		i95TaskWrite(t, site, `ALTER TABLE workflows RENAME COLUMN status TO stored_status`)
		if err := site.tasks.Start(site.ctx); err != nil {
			t.Fatal(err)
		}
		completed := site.awaitTask(standalone.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
		id := flow.Tasks[0].ID
		held := site.request("GET", path+"/"+id, nil, 200).Task
		if held.Status != coretask.StatusQueued || held.Attempt != 1 || held.ReportMessageID != "" || held.EndMessageID != "" ||
			site.number(`SELECT count(*) FROM recovery_actions WHERE scope='workflow' AND ref_id=?`, flow.ID) != 0 {
			t.Fatalf("unreadable catalog launched or marked restored workflow work: %+v", held)
		}
		if err := site.tasks.Stop(site.ctx); err != nil {
			t.Fatal(err)
		}
		i95TaskWrite(t, site, `ALTER TABLE workflows RENAME COLUMN stored_status TO status`)
		if err := site.tasks.Start(site.ctx); err != nil {
			t.Fatal(err)
		}
		finished := site.awaitTask(id, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
		if finished.Attempt != 1 || finished.ReportMessageID == "" ||
			site.number(`SELECT count(*) FROM recovery_actions WHERE scope='workflow' AND ref_id=? AND action='resumed'`, flow.ID) != 1 ||
			site.number(`SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务开始：%'`, standalone.ID) != 1 ||
			site.number(`SELECT count(*) FROM messages WHERE id=? AND task_id=?`, completed.EndMessageID, standalone.ID) != 1 {
			t.Fatalf("restored workflow did not run only its original queued attempt: %+v", finished)
		}
	})
}
