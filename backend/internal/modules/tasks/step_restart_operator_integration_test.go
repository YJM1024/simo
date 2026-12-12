package tasks_test

import (
	"context"
	"database/sql"
	"testing"
	"testing/synctest"

	coretask "simo/internal/core/task"
)

// A resource pause and a pending confirmation both keep the original attempt.
// Observe the resumed step from the public task API before letting it finish.
func TestIntegrationTaskRestartPreservesStepsAndReceiptsAcrossExecutorChanges(t *testing.T) {
	for _, mode := range []string{"completed first step", "pending step after projection interruption"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				budgetPause := mode == "completed first step"
				var original coretask.Executor
				if !budgetPause {
					original = executionFunc(func(context.Context, coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
						return coretask.ExecutionResult{Paused: true, Steps: 1}, nil
					})
				}
				s := newTaskSite(t, original)
				sqlWrite := func(statement string) {
					t.Helper()
					if err := s.db.Write(s.ctx, func(tx *sql.Tx) error {
						_, err := tx.ExecContext(s.ctx, statement)
						return err
					}); err != nil {
						t.Fatal(err)
					}
				}
				s.tasks.StartDelay, s.tasks.RunDelay = 0, 0
				wait, action, body, index := "resource", "resume", map[string]string{"reason": "继续核对原记录"}, 1
				if budgetPause {
					s.tasks.MaxSteps = 1
				} else {
					wait, action, body, index = "confirmation", "confirmation", map[string]string{"decision": "confirm"}, 0
					sqlWrite(`CREATE TRIGGER interrupted_step BEFORE INSERT ON task_steps WHEN NEW.status='running'
                            BEGIN SELECT RAISE(FAIL,'step projection unavailable'); END`)
				}
				owner := s.child("继续原来的记录核对")
				initial := s.launch(owner)
				route := "/api/sessions/" + owner + "/tasks/" + initial.ID
				read := func() coretask.Task { return s.request("GET", route, nil, 200).Task }
				synctest.Wait()
				paused := read()
				if paused.Status != coretask.StatusRunning || paused.WaitingReason != wait || paused.Attempt != 1 || len(paused.Steps) < 2 || paused.ReportMessageID == "" || paused.EndMessageID != "" {
					t.Fatal(paused)
				}
				if s.number("SELECT count(*) FROM task_steps WHERE task_id=? AND seq=? AND status='pending'", initial.ID, index+1) != 1 {
					t.Fatalf("pending step missing: %+v", paused)
				}
				if budgetPause && paused.Steps[0].Status != "done" {
					t.Fatal(paused.Steps)
				}
				if err := s.tasks.Stop(s.ctx); err != nil {
					t.Fatal(err)
				}
				if !budgetPause {
					sqlWrite("DROP TRIGGER interrupted_step")
				}

				delivered := make(chan coretask.ExecutionRequest, 2)
				finish := make(chan struct{})
				s.tasks.SetExecutor(executionFunc(func(ctx context.Context, request coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
					select {
					case delivered <- request:
					case <-ctx.Done():
						return coretask.ExecutionResult{}, ctx.Err()
					}
					select {
					case <-finish:
						return coretask.ExecutionResult{Report: "核对结果已保留", Steps: 1}, nil
					case <-ctx.Done():
						return coretask.ExecutionResult{}, ctx.Err()
					}
				}))
				if err := s.tasks.Start(s.ctx); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if blocked := read(); blocked.WaitingReason != wait || blocked.ReportMessageID != paused.ReportMessageID || len(delivered) != 0 {
					t.Fatal(blocked)
				}
				s.request("POST", route+"/"+action, body, 200)
				synctest.Wait()
				if len(delivered) != 1 {
					t.Fatalf("expected one resumption, got %d, task %+v", len(delivered), read())
				}
				req := <-delivered
				running := read()
				if req.Task.ID != initial.ID || req.Task.Attempt != 1 || running.WaitingReason != "" || running.ReportMessageID != paused.ReportMessageID || len(running.Steps) != len(paused.Steps) {
					t.Fatal(req.Task, running)
				}
				if running.Steps[index].ID != paused.Steps[index].ID || running.Steps[index].Status != "running" || s.number("SELECT count(*) FROM task_steps WHERE id=? AND status='running' AND started_at>0", running.Steps[index].ID) != 1 {
					t.Fatal(running.Steps)
				}
				if budgetPause && (running.Steps[0].Status != "done" || req.MaxSteps <= 1) {
					t.Fatal(running, req.MaxSteps)
				}
				close(finish)
				synctest.Wait()
				done := read()
				if done.Status != coretask.StatusDone || done.EndMessageID == "" || done.Attempt != 1 || done.ReportMessageID != paused.ReportMessageID || len(done.Steps) != len(paused.Steps) {
					t.Fatal(done)
				}
				for i, step := range done.Steps {
					if step.ID != paused.Steps[i].ID || step.Status != "done" {
						t.Fatal(done.Steps)
					}
				}
				s.request("POST", route+"/"+action, body, 409)
				if err := s.tasks.Stop(s.ctx); err != nil {
					t.Fatal(err)
				}
				if err := s.tasks.Start(s.ctx); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if reopened := read(); reopened.EndMessageID != done.EndMessageID || reopened.Attempt != 1 || len(delivered) != 0 {
					t.Fatal(reopened)
				}
				if s.number("SELECT count(*) FROM messages WHERE task_id=? AND category='progress'", initial.ID) != 2 {
					t.Fatal("unexpected start or completion notice count")
				}
				if s.number("SELECT count(*) FROM task_steps WHERE task_id=? AND status='done'", initial.ID) != len(done.Steps) {
					t.Fatal("completed steps were not retained")
				}
			})
		})
	}
}
