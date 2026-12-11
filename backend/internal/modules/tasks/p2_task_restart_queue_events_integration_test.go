package tasks_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	coretask "simo/internal/core/task"
)

type p2HeldRecoveryExecutor struct {
	started chan string
	release chan struct{}
}

func (executor *p2HeldRecoveryExecutor) ExecuteTask(ctx context.Context, request coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
	select {
	case executor.started <- request.Task.ID:
	case <-ctx.Done():
		return coretask.ExecutionResult{}, ctx.Err()
	}
	select {
	case <-executor.release:
		return coretask.ExecutionResult{Steps: 1, Summary: "恢复后继续完成"}, nil
	case <-ctx.Done():
		return coretask.ExecutionResult{}, ctx.Err()
	}
}

func TestIntegrationP2RestartedQueuedTaskPublishesOneStartUpdateAndLaterRealProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		site := newTaskSite(t, nil)
		owner := site.child("重启排队通知")
		path := "/api/sessions/" + owner + "/tasks"
		site.tasks.StartDelay = time.Hour
		queued := site.request("POST", path, coretask.BatchCreateInput{Mode: "react", Title: "重启后继续核验"}, 201).Tasks[0]
		if queued.Status != coretask.StatusQueued || queued.Attempt != 1 {
			t.Fatalf("fixture did not start as queued: %+v", queued)
		}
		var eventCursor int64
		if err := site.db.QueryRow(site.ctx, `SELECT COALESCE(MAX(id),0) FROM events`).Scan(&eventCursor); err != nil {
			t.Fatal(err)
		}

		// This fixture models the legacy queued row in AC-TASK-006-07: no persisted
		// execution steps exist yet, so the only startup update should be the claim.
		i95TaskWrite(t, site, `UPDATE tasks SET steps='[]', phases='[]', progress=0 WHERE id=?`, queued.ID)
		i95TaskWrite(t, site, `DELETE FROM task_steps WHERE task_id=?`, queued.ID)
		if err := site.tasks.Stop(site.ctx); err != nil {
			t.Fatal(err)
		}
		executor := &p2HeldRecoveryExecutor{started: make(chan string, 1), release: make(chan struct{})}
		site.tasks.SetExecutor(executor)
		site.tasks.StartDelay = 0
		site.tasks.RunDelay = time.Hour
		if err := site.tasks.Start(site.ctx); err != nil {
			t.Fatal(err)
		}
		select {
		case id := <-executor.started:
			if id != queued.ID {
				t.Fatalf("startup dispatched %q, want %q", id, queued.ID)
			}
		case <-time.After(time.Second):
			t.Fatal("startup scheduler did not consume the pre-existing queued task")
		}

		current := site.request("GET", path+"/"+queued.ID, nil, 200).Task
		if current.Status != coretask.StatusRunning || current.Attempt != queued.Attempt {
			t.Fatalf("queued task did not enter running without changing attempt: %+v", current)
		}
		var updated, progress, total int
		if err := site.db.QueryRow(site.ctx, `SELECT
			SUM(CASE WHEN type='task.updated' THEN 1 ELSE 0 END),
			SUM(CASE WHEN type='task.progress' THEN 1 ELSE 0 END),
			COUNT(*) FROM events WHERE id>? AND type GLOB 'task.*'
			AND (json_extract(payload,'$.taskId')=? OR json_extract(payload,'$.id')=?)`,
			eventCursor, queued.ID, queued.ID).Scan(&updated, &progress, &total); err != nil {
			t.Fatal(err)
		}
		if total != 1 || updated != 1 || progress != 0 {
			t.Fatalf("startup claim emitted duplicate first notifications: task=%+v updated=%d progress=%d", current, updated, progress)
		}

		close(executor.release)
		finished := site.awaitTask(queued.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
		if finished.Progress != 100 || site.number(`SELECT count(*) FROM events WHERE type='task.progress'
			AND json_extract(payload,'$.taskId')=? AND json_extract(payload,'$.progress')=100`, queued.ID) != 1 {
			t.Fatalf("a later real progress change was suppressed: %+v", finished)
		}
	})
}
