package tasks_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	coretask "simo/internal/core/task"
)

// The plan is durable before storage becomes unavailable. The delay separates
// admission from dispatch, so no condition here depends on SQLite or CPU speed.
func TestIntegrationDispatchFailurePreservesOneAttemptAndAllowsRepair(t *testing.T) {
	for _, fault := range []struct{ name, install, repair string }{
		{"missing step storage", "ALTER TABLE task_steps RENAME TO offline_task_steps", "ALTER TABLE offline_task_steps RENAME TO task_steps"},
		{"invalid persisted timestamp", "UPDATE task_steps SET started_at='unreadable' WHERE seq=2", "UPDATE task_steps SET started_at=0 WHERE seq=2"},
		{"interrupted step stream", `ALTER TABLE task_steps RENAME TO offline_task_steps;
 CREATE VIEW task_steps AS SELECT id,task_id,seq,title,status,summary,fail_reason,started_at,
 CASE WHEN seq=2 THEN json_extract('interrupted step','$.timestamp') ELSE finished_at END AS finished_at FROM offline_task_steps`, "DROP VIEW task_steps;ALTER TABLE offline_task_steps RENAME TO task_steps"},
		{"running transition refused", `CREATE TRIGGER reject_running BEFORE UPDATE OF status ON tasks
 WHEN NEW.status='running' BEGIN SELECT RAISE(ABORT,'dispatch not committed'); END`, "DROP TRIGGER reject_running"},
	} {
		t.Run(fault.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				s := newTaskSite(t, executionFunc(func(context.Context, coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
					calls.Add(1)
					return coretask.ExecutionResult{Steps: 1}, nil
				}))
				s.tasks.StartDelay = time.Second
				owner := s.child("审批后检查未完成的交付")
				queued := s.launch(owner)
				route := "/api/sessions/" + owner + "/tasks/" + queued.ID
				synctest.Wait()
				if queued.Status != coretask.StatusQueued || queued.Attempt != 1 || calls.Load() != 0 {
					t.Fatal(queued)
				}
				i95TaskWrite(t, s, fault.install)
				time.Sleep(2 * time.Second)
				synctest.Wait()
				i95TaskWrite(t, s, fault.repair)
				failed := s.request("GET", route, nil, 200).Task
				if failed.Status != coretask.StatusFailed || failed.Attempt != 1 || failed.ReportMessageID != "" || failed.EndMessageID == "" || !strings.Contains(failed.FailReason, "执行未开始") || calls.Load() != 0 {
					t.Fatalf("failed startup did not leave an honest receipt: %+v calls=%d", failed, calls.Load())
				}
				if s.number("SELECT COUNT(*) FROM runtime_checkpoints WHERE ref_id=? AND reason='dispatch'", queued.ID) != 0 ||
					s.number("SELECT COUNT(*) FROM messages WHERE task_id=? AND id=?", queued.ID, failed.EndMessageID) != 1 {
					t.Fatal("a failed startup claimed a dispatch or lost its failure receipt")
				}
				s.request("POST", route+"/retry", nil, 200)
				time.Sleep(2 * time.Second)
				synctest.Wait()
				complete := s.request("GET", route, nil, 200).Task
				if complete.Attempt != 2 || complete.Status != coretask.StatusDone || complete.EndMessageID == "" || complete.EndMessageID == failed.EndMessageID || complete.ReportMessageID == "" || complete.Summary != "任务完成："+queued.Title || calls.Load() != 1 {
					t.Fatal(complete, calls.Load())
				}
				if s.number("SELECT COUNT(*) FROM runtime_checkpoints WHERE ref_id=? AND reason='dispatch' AND attempt=2", queued.ID) != 1 ||
					s.number("SELECT COUNT(*) FROM messages WHERE task_id=? AND id IN(?,?,?)", queued.ID, failed.EndMessageID, complete.ReportMessageID, complete.EndMessageID) != 3 {
					t.Fatal("new attempt reused or lost the first attempt's durable receipt")
				}
			})
		})
	}
}

func TestIntegrationResumeHonorsStartEventWriteFailureBeforeExecuting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		s := newTaskSite(t, executionFunc(func(context.Context, coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
			if calls.Add(1) == 1 {
				return coretask.ExecutionResult{Paused: true, Steps: 1}, nil
			}
			return coretask.ExecutionResult{Report: "已交付", Steps: 1}, nil
		}))
		owner := s.child("续跑前重新检查交付范围")
		task := s.launch(owner)
		route := "/api/sessions/" + owner + "/tasks/" + task.ID
		synctest.Wait()
		held := s.request("GET", route, nil, 200).Task
		if held.WaitingReason != "confirmation" || held.ReportMessageID == "" || held.EndMessageID != "" || calls.Load() != 1 {
			t.Fatal(held)
		}
		// Persist a distinct dispatch checkpoint before the restart event fails.
		time.Sleep(time.Second)
		i95TaskWrite(t, s, `CREATE TRIGGER reject_resume_start BEFORE INSERT ON events WHEN
 NEW.type='task.updated' AND json_extract(NEW.payload,'$.status')='running' AND EXISTS
 (SELECT 1 FROM runtime_checkpoints WHERE ref_id=json_extract(NEW.payload,'$.id') AND reason='dispatch' GROUP BY ref_id HAVING COUNT(*)>=2)
 BEGIN SELECT RAISE(ABORT,'resume event unavailable'); END`)
		s.request("POST", route+"/confirmation", map[string]string{"decision": "confirm"}, 200)
		synctest.Wait()
		failed := s.request("GET", route, nil, 200).Task
		if failed.Status != coretask.StatusFailed || failed.Attempt != 1 || failed.ReportMessageID != held.ReportMessageID || failed.EndMessageID == "" || calls.Load() != 1 {
			t.Fatal(failed, calls.Load())
		}
		i95TaskWrite(t, s, "DROP TRIGGER reject_resume_start")
		s.request("POST", route+"/retry", nil, 200)
		synctest.Wait()
		completed := s.request("GET", route, nil, 200).Task
		if completed.Attempt != 2 || completed.Status != coretask.StatusDone || completed.ReportMessageID == held.ReportMessageID || completed.EndMessageID == failed.EndMessageID || calls.Load() != 2 {
			t.Fatal(completed, calls.Load())
		}
	})
}
