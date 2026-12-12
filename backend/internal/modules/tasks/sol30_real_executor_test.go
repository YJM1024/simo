package tasks

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coresession "simo/internal/core/session"
	coretask "simo/internal/core/task"
)

type unitPreparedTaskEvents struct {
	db       *sql.DB
	recorded *unitTaskEvents
	flushErr error
}

type unitExecutorOverrideProbe struct {
	coresession.Service
	events           *unitProbedPreparedEvents
	calls            int
	queriedInPrepare bool
}

func (p *unitExecutorOverrideProbe) TaskExecutorOverride(context.Context, string) (string, error) {
	p.calls++
	p.queriedInPrepare = p.queriedInPrepare || p.events.preparing
	return "agent:session-override", nil
}

type unitProbedPreparedEvents struct {
	*unitPreparedTaskEvents
	preparing bool
}

func (e *unitProbedPreparedEvents) AppendPrepared(ctx context.Context, prepare func(*sql.Tx) ([]eventlog.Entry, error)) ([]eventlog.Event, error) {
	e.preparing = true
	defer func() { e.preparing = false }()
	return e.unitPreparedTaskEvents.AppendPrepared(ctx, prepare)
}

func (e *unitPreparedTaskEvents) Append(ctx context.Context, kind string, payload any) (eventlog.Event, error) {
	return e.recorded.Append(ctx, kind, payload)
}

func (e *unitPreparedTaskEvents) AppendWith(context.Context, []eventlog.Entry, func(*sql.Tx) error) ([]eventlog.Event, error) {
	return nil, errors.New("unexpected non-prepared event batch")
}

func (e *unitPreparedTaskEvents) AppendPrepared(ctx context.Context, prepare func(*sql.Tx) ([]eventlog.Entry, error)) ([]eventlog.Event, error) {
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	entries, err := prepare(tx)
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	events := make([]eventlog.Event, len(entries))
	for index, entry := range entries {
		payload, _ := entry.Payload.(map[string]any)
		e.recorded.items = append(e.recorded.items, unitTaskEvent{kind: entry.Type, payload: payload})
		events[index] = eventlog.Event{ID: int64(index + 1), Type: entry.Type}
	}
	return events, e.flushErr
}

type sol30TracedExecutor struct {
	taskExecutorProbe
	traced []coretask.ExecutionRequest
}

func (p *sol30TracedExecutor) ExecuteTaskWithTrace(_ context.Context, request coretask.ExecutionRequest, onAction func(string, string)) (coretask.ExecutionResult, error) {
	p.traced = append(p.traced, request)
	onAction("read_file", "核对前置记录")
	return p.result, p.failure
}

func sol30ExpectTrace(u *taskUnit, taskID, stepID, category, tool, text string, seq int) {
	u.mock.ExpectBegin()
	u.mock.ExpectQuery("MAX\\(seq\\).*FROM task_traces WHERE task_id").WithArgs(taskID).
		WillReturnRows(unitRows("next", []driver.Value{seq}))
	u.mock.ExpectExec("INSERT INTO task_traces").WithArgs(sqlmock.AnyArg(), taskID, stepID, seq, category, tool, text, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectCommit()
}

func TestUnitRealExecutorSendsOnlyDirectWorkflowInputsAndRecordsStepTrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := taskUnitFixture(t)
		u.StartDelay = 0
		executor := &sol30TracedExecutor{}
		executor.result = coretask.ExecutionResult{
			Paused: true, Summary: "等待审核", Report: "需要确认，请检查来源",
			Steps: 2, Tokens: 25,
			Permissions: []coretask.PermissionDenied{{Tool: "write_file", Path: "summary.txt", Reason: "只读权限"}},
		}
		u.SetExecutor(executor)
		task := unitTaskRow("work", coretask.StatusRunning)
		task.Attempt, task.WorkflowID, task.Payload = 2, "flow", "核对来源"
		task.DependsOn = []string{"second", "missing", "first"}
		task.Phases = []coretask.Phase{{ID: "audit", Status: "pending"}}
		task.Steps = []coretask.Step{{ID: "audit-step", PhaseID: "audit", Title: "核对", Status: "pending"}}
		task.BudgetJSON = `{"maxSteps":9,"maxTokens":200,"usedSteps":3,"usedTokens":50}`
		first, second, independent := unitTaskRow("first", coretask.StatusDone), unitTaskRow("second", coretask.StatusDone), unitTaskRow("unrelated", coretask.StatusDone)
		for _, member := range []*coretask.Task{&first, &second, &independent} {
			member.WorkflowID = task.WorkflowID
		}

		u.readTask(task)
		a := sqlmock.AnyArg()
		u.mock.ExpectBegin()
		u.mock.ExpectExec("INSERT OR IGNORE INTO runtime_checkpoints").WithArgs(a, task.ID, task.Attempt, a, a, "dispatch", a).
			WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectCommit()
		u.expectSteps(task.ID, []driver.Value{"audit-step", task.ID, 1, "核对", "pending", "", "", 0, 0})
		u.mock.ExpectBegin()
		u.mock.ExpectExec("DELETE FROM task_steps").WithArgs(task.ID).WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectExec("INSERT INTO task_steps").WithArgs("audit-step", task.ID, 1, "核对", "running", "", "", a, 0).
			WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectCommit()
		u.mock.ExpectBegin()
		u.mock.ExpectQuery("SELECT steps FROM tasks").WithArgs(task.ID).
			WillReturnRows(unitRows("steps", []driver.Value{`[{"id":"audit-step","phaseId":"audit","title":"核对","status":"pending"}]`}))
		u.mock.ExpectQuery("SELECT id,title,status FROM task_steps").WithArgs(task.ID).
			WillReturnRows(unitRows("id title status", []driver.Value{"audit-step", "核对", "running"}))
		u.mock.ExpectExec("UPDATE tasks SET steps").WithArgs(`[{"id":"audit-step","phaseId":"audit","title":"核对","status":"running"}]`, task.ID).
			WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectCommit()
		u.mock.ExpectQuery("FROM tasks WHERE workflow_id").WithArgs(task.WorkflowID).WillReturnRows(taskRows(first, second, independent, task))
		for _, member := range []coretask.Task{first, second, independent, task} {
			rows := unitRows("id task name mime size created kind scope path")
			if member.ID == second.ID {
				rows.AddRow("source-file", second.ID, "来源.txt", "text/plain", 42, 11, "user_delivery", "legacy_artifacts", "")
			}
			u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(member.ID).WillReturnRows(rows)
		}
		u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(task.ID).
			WillReturnError(errors.New("task artifact storage unavailable"))
		u.expectSteps(task.ID, []driver.Value{"audit-step", task.ID, 1, "核对", "running", "", "", 12, 0})
		sol30ExpectTrace(u, task.ID, "audit-step", "action", "read_file", "核对前置记录", 1)
		sol30ExpectTrace(u, task.ID, "audit-step", "observe", "write_file", "403 permission_denied: 只读权限 tool=write_file path=summary.txt", 2)
		u.mock.ExpectBegin()
		u.expectScope(task, coretask.StatusRunning, task.Attempt, "")
		u.expectTaskSave(map[string]driver.Value{
			"id": task.ID, "attempt": 2, "status": "running", "waiting_reason": WaitingConfirmation, "outcome": "paused",
			"summary": "等待审核", "budget_json": `{"maxSteps":9,"maxTokens":200,"usedSteps":5,"usedTokens":75}`,
			"steps": `[{"id":"audit-step","phaseId":"audit","title":"核对","status":"running"}]`,
		}).WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectCommit()
		u.workflowRead(task.WorkflowID, "paused")
		u.mock.ExpectQuery("FROM task_artifacts a WHERE task_id").WithArgs(task.ID).
			WillReturnRows(unitRows("id task name mime size created"))
		u.mock.ExpectQuery("SELECT EXISTS.*FROM tasks WHERE id=. AND attempt=. AND status=. AND waiting_reason=.").
			WithArgs(task.ID, task.Attempt, coretask.StatusRunning, WaitingConfirmation).
			WillReturnRows(unitRows("current", []driver.Value{true}))
		u.mock.ExpectBegin()
		u.mock.ExpectExec("UPDATE workflows SET status = .*.AND status='running' AND EXISTS").
			WithArgs(workflowPaused, workflowToolConfirmationSummary, a, task.WorkflowID, task.ID, task.Attempt).
			WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectQuery("UPDATE tasks SET status='pending'.*RETURNING id,attempt").
			WithArgs(a, task.WorkflowID).WillReturnRows(unitRows("id attempt"))
		u.mock.ExpectCommit()
		u.workflowRead(task.WorkflowID, "paused")
		u.expectWorkflowEvent(task.WorkflowID, eventlog.TypeWorkflowUpdated)
		u.workflowRead(task.WorkflowID, "paused")
		u.mock.ExpectQuery("SELECT id FROM workflows w WHERE status='running' AND id<>").
			WithArgs(task.WorkflowID).WillReturnRows(unitRows("id"))

		u.runAttempt(u.ctx, task.ID, task.Attempt)

		if len(executor.traced) != 1 || len(executor.observed) != 0 {
			t.Fatalf("executor calls = %+v, plain calls = %+v", executor.traced, executor.observed)
		}
		request := executor.traced[0]
		if request.MaxSteps != 6 || request.MaxTokens != 150 || request.Description != task.Payload ||
			request.Task.Steps[0].Status != "running" || request.Task.Phases[0].Status != "running" ||
			len(request.Dependencies) != 2 || request.Dependencies[0].ID != second.ID || request.Dependencies[1].ID != first.ID ||
			len(request.Dependencies[0].Artifacts) != 1 || request.Dependencies[0].Artifacts[0].ID != "source-file" ||
			len(request.Artifacts) != 0 {
			t.Fatalf("request = %+v", request)
		}
		var traces []unitTaskEvent
		var reports []unitTaskEvent
		for _, event := range u.recorded.items {
			switch event.kind {
			case eventlog.TypeTaskTrace:
				traces = append(traces, event)
			case eventlog.TypeTaskReport:
				reports = append(reports, event)
			case eventlog.TypeMessageCreated:
				t.Errorf("approval wait published a terminal notice: %+v", event.payload)
			}
		}
		if len(traces) != 2 || traces[0].payload["category"] != "action" || traces[0].payload["stepId"] != "audit-step" ||
			traces[0].payload["seq"] != 1 || traces[1].payload["category"] != "observe" || traces[1].payload["stepId"] != "audit-step" ||
			traces[1].payload["seq"] != 2 {
			t.Errorf("traces = %+v", traces)
		}
		if len(reports) != 2 || reports[0].payload["status"] != coretask.StatusBlocked ||
			!strings.Contains(reports[0].payload["text"].(string), executor.result.Report) ||
			reports[1].payload["status"] != workflowPaused || !strings.Contains(reports[1].payload["text"].(string), "等待工具审批") {
			t.Errorf("reports = %+v", reports)
		}
	})
}

func TestUnitReportWriteFailureRecordsOwnedAttemptAsFailedWithoutCompletingAgain(t *testing.T) {
	for _, owner := range []bool{true, false} {
		name := "newer attempt owns task"
		if owner {
			name = "same attempt owns task"
		}
		t.Run(name, func(t *testing.T) {
			u := taskUnitFixture(t)
			committed := unitTaskRow("work", coretask.StatusRunning)
			committed.Attempt = 3
			committed.ReportMessageID = "start"
			committed.Progress = 35
			committed.Steps = []coretask.Step{{ID: "current", PhaseID: "p", Status: "running"}}
			committed.Phases = []coretask.Phase{{ID: "p", Status: "running"}}
			finished := committed
			finished.Status, finished.Outcome, finished.Summary, finished.Progress = "done", "success", "成果", 100
			finished.BudgetJSON = `{"maxSteps":8,"maxTokens":12000,"usedSteps":3,"usedTokens":65}`
			report := "报告正文"
			failure := errors.New("write lost")
			a := sqlmock.AnyArg()

			u.mock.ExpectBegin()
			u.expectScope(finished, "running", finished.Attempt, "")
			u.mock.ExpectExec("UPDATE task_steps SET status='done'").WithArgs(a, finished.ID).WillReturnResult(sqlmock.NewResult(0, 1))
			u.expectTaskSave(map[string]driver.Value{"id": finished.ID, "status": "done", "attempt": 3}).WillReturnError(failure)
			u.mock.ExpectRollback()
			if !owner {
				committed.Attempt++
			}
			u.readTask(committed)
			reason := "保存任务报告失败：write lost"
			if owner {
				u.mock.ExpectBegin()
				u.expectScope(committed, "running", committed.Attempt, "")
				u.mock.ExpectExec("UPDATE task_steps SET status='failed'").WithArgs(reason, a, finished.ID).
					WillReturnResult(sqlmock.NewResult(0, 1))
				u.expectTaskSave(map[string]driver.Value{"id": finished.ID, "attempt": 3, "status": "failed", "outcome": "failed",
					"budget_json": finished.BudgetJSON, "summary": reason, "fail_reason": reason, "progress": 35,
					"steps": `[{"id":"current","phaseId":"p","title":"","status":"failed"}]`,
				}).WillReturnResult(sqlmock.NewResult(0, 1))
				u.expectTerminalNotice(committed, "failed")
				u.mock.ExpectCommit()
				u.mock.ExpectQuery("SELECT id FROM workflows").WithArgs("").WillReturnRows(unitRows("id"))
			}

			if u.saveExecution(u.ctx, &finished, 0, &report, true) {
				t.Fatal("report write succeeded after rollback")
			}
			if !owner {
				u.quiet(t)
				return
			}
			var kinds []string
			for _, event := range u.recorded.items {
				kinds = append(kinds, event.kind)
			}
			if !slices.Equal(kinds, []string{eventlog.TypeMessageCreated, eventlog.TypeTaskUpdated, eventlog.TypeTaskUpdated, eventlog.TypeTaskProgress}) {
				t.Fatalf("event sequence = %+v", u.recorded.items)
			}
			notice := u.recorded.items[0].payload
			if notice["taskId"] != committed.ID || !strings.Contains(notice["text"].(string), reason) ||
				u.recorded.items[2].payload["status"] != "failed" || u.recorded.items[3].payload["progress"] != 35 {
				t.Fatalf("fallback events = %+v", u.recorded.items)
			}
		})
	}
}

func TestUnitPreparedCompletionTreatsPostCommitFlushErrorAsAcceptedOnce(t *testing.T) {
	u := taskUnitFixture(t)
	flushFailure := errors.New("post-commit checkpoint unavailable")
	u.events = &unitPreparedTaskEvents{
		db:       u.store.(taskUnitStore).DB,
		recorded: u.recorded,
		flushErr: flushFailure,
	}
	task := unitTaskRow("work", coretask.StatusDone)
	task.Progress, task.Outcome, task.Summary, task.FinishedAt = 100, "success", "报告已提交", 42
	task.Steps = []coretask.Step{{ID: "step", Title: "核对", Status: "done"}}
	task.Phases = []coretask.Phase{{ID: "phase", Title: "复核", Status: "done"}}
	report := "持久报告"
	u.mock.ExpectBegin()
	u.expectScope(task, coretask.StatusRunning, task.Attempt, "")
	u.mock.ExpectExec("UPDATE task_steps SET status='done',fail_reason").WithArgs(task.FinishedAt, task.ID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.expectTaskSave(map[string]driver.Value{"id": task.ID, "status": coretask.StatusDone, "attempt": task.Attempt,
		"progress": 100, "outcome": "success", "summary": "报告已提交", "finished_at": task.FinishedAt,
	}).WillReturnResult(sqlmock.NewResult(0, 1))
	u.expectTerminalNotice(task, coretask.StatusDone)
	u.mock.ExpectCommit()
	if !u.saveExecution(u.ctx, &task, 0, &report, true) {
		t.Fatal("a committed completion was rejected after its checkpoint error")
	}
	if len(u.recorded.items) != 2 || u.recorded.items[0].kind != eventlog.TypeMessageCreated ||
		u.recorded.items[0].payload["id"] != task.EndMessageID || u.recorded.items[1].kind != eventlog.TypeTaskUpdated ||
		u.recorded.items[1].payload["status"] != coretask.StatusDone {
		t.Fatalf("post-commit completion events were lost or duplicated: %+v", u.recorded.items)
	}
	if task.EndMessageID == "" {
		t.Fatal("accepted completion lost its durable terminal receipt")
	}
}

func TestUnitPreparedCompletionDoesNotPublishForSupersededAttempt(t *testing.T) {
	for _, scenario := range []string{"superseded attempt", "cancelled writer"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			u.events = &unitPreparedTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded}
			task := unitTaskRow("late-completion", coretask.StatusDone)
			task.Attempt = 3
			report := "late report"
			ctx := u.ctx
			if scenario == "cancelled writer" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(u.ctx)
				cancel()
			}
			u.mock.ExpectBegin()
			if scenario == "superseded attempt" {
				u.mock.ExpectQuery("SELECT status, attempt, waiting_reason FROM tasks WHERE id = ?").WithArgs(task.ID).
					WillReturnRows(unitRows("status attempt waiting", []driver.Value{coretask.StatusRunning, task.Attempt + 1, ""}))
			}
			u.mock.ExpectRollback()
			if u.saveExecution(ctx, &task, 0, &report, true) {
				t.Fatal("a superseded or cancelled attempt claimed a terminal commit")
			}
			u.quiet(t)
		})
	}
}

func TestUnitPersistExecutionTxRejectsCancelledWriterBeforeSQL(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("cancelled-writer", coretask.StatusDone)
	report := "late write"
	u.mock.ExpectBegin()
	tx, err := u.store.(taskUnitStore).BeginTx(u.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	u.mock.ExpectRollback()
	ctx, cancel := context.WithCancel(u.ctx)
	cancel()
	_, finishArtifact, owned, err := u.persistExecutionTx(ctx, tx, &task, 0, &report, true)
	if rollbackErr := tx.Rollback(); rollbackErr != nil {
		t.Fatal(rollbackErr)
	}
	if !errors.Is(err, context.Canceled) || finishArtifact != nil || owned {
		t.Fatalf("cancelled transaction result = finish=%v owned=%v err=%v", finishArtifact != nil, owned, err)
	}
	u.quiet(t)
}

func TestUnitPreparedCompletionResolvesLegacyExecutorBeforeWriterTransaction(t *testing.T) {
	u := taskUnitFixture(t)
	prepared := &unitProbedPreparedEvents{unitPreparedTaskEvents: &unitPreparedTaskEvents{
		db: u.store.(taskUnitStore).DB, recorded: u.recorded,
	}}
	u.events = prepared
	selection := &unitExecutorOverrideProbe{events: prepared}
	u.sessions = selection
	task := unitTaskRow("legacy-empty-executor", coretask.StatusDone)
	task.Progress, task.Outcome, task.Summary, task.FinishedAt = 100, "success", "完成", 42
	report := "已完成"
	u.mock.ExpectBegin()
	u.expectScope(task, coretask.StatusRunning, task.Attempt, "")
	u.mock.ExpectExec("UPDATE task_steps SET status='done',fail_reason").WithArgs(task.FinishedAt, task.ID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	u.expectTaskSave(map[string]driver.Value{"id": task.ID, "status": coretask.StatusDone, "attempt": task.Attempt,
		"progress": 100, "outcome": "success", "summary": "完成", "finished_at": task.FinishedAt,
	}).WillReturnResult(sqlmock.NewResult(0, 1))
	u.expectTerminalNotice(task, coretask.StatusDone)
	u.mock.ExpectCommit()
	if !u.saveExecution(u.ctx, &task, 0, &report, true) {
		t.Fatal("completion with inherited session executor did not commit")
	}
	if selection.calls != 1 || selection.queriedInPrepare {
		t.Fatalf("executor override lookup calls=%d inside transaction=%v", selection.calls, selection.queriedInPrepare)
	}
	if len(u.recorded.items) != 2 || u.recorded.items[1].payload["executorAgentId"] != "agent:session-override" {
		t.Fatalf("completion event lost the resolved legacy executor: %+v", u.recorded.items)
	}
}

func TestUnitExecutionSaveReturnsBeforeWritingWhenCancelledOrStepWriteFails(t *testing.T) {
	for _, tc := range []string{"cancelled", "step update", "failed step update", "report step update"} {
		t.Run(tc, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("work", coretask.StatusRunning)
			task.UpdatedAt, task.FinishedAt = 12, 12
			task.Steps = []coretask.Step{{ID: "first", Status: "running"}}
			var report *string
			stepSeq := 0
			ctx, cancel := context.WithCancel(u.ctx)
			defer cancel()
			u.mock.ExpectBegin()
			if tc == "cancelled" {
				cancel()
			} else {
				u.expectScope(task, coretask.StatusRunning, task.Attempt, "")
				failure := errors.New("step write unavailable")
				switch tc {
				case "step update":
					stepSeq = 1
					u.mock.ExpectExec("UPDATE task_steps SET status=.*started_at=CASE").
						WithArgs("running", "running", 12, "running", 12, task.ID, 1, "running").WillReturnError(failure)
				case "failed step update":
					task.Status, task.FailReason = coretask.StatusFailed, "provider interrupted"
					u.mock.ExpectExec("UPDATE task_steps SET status='failed'").WithArgs(task.FailReason, 12, task.ID).WillReturnError(failure)
				case "report step update":
					task.Status = coretask.StatusDone
					text := "结论"
					report = &text
					u.mock.ExpectExec("UPDATE task_steps SET status='done'").WithArgs(12, task.ID).WillReturnError(failure)
				}
			}
			u.mock.ExpectRollback()
			if report != nil {
				u.mock.ExpectQuery("FROM tasks WHERE id").WithArgs(task.ID).WillReturnError(errors.New("could not reload owner"))
			}
			if u.saveExecution(ctx, &task, stepSeq, report, false) {
				t.Fatal("failed execution save claimed success")
			}
			u.quiet(t)
		})
	}
}

func TestUnitRealWorkflowFailureRetriesBeforeLimitAndBlocksDependentAtLimit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		attempt int
		retry   bool
	}{
		{"retry eligible", 2, true},
		{"retry exhausted", 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				u := taskUnitFixture(t)
				u.StartDelay = 0
				task := unitTaskRow("source", coretask.StatusRunning)
				task.Attempt, task.WorkflowID, task.ReportMessageID = tc.attempt, "flow", "first"
				task.BudgetJSON = `{"maxSteps":8,"maxTokens":500,"usedSteps":1,"usedTokens":20}`
				task.Steps = []coretask.Step{{ID: "current", PhaseID: "review", Title: "核对", Status: "running"}}
				task.Phases = []coretask.Phase{{ID: "review", Title: "复核", Status: "running"}}
				child := unitTaskRow("child", coretask.StatusPending)
				child.WorkflowID, child.DependsOn = task.WorkflowID, []string{task.ID}
				provider := &taskExecutorProbe{
					failure: context.DeadlineExceeded,
					result:  coretask.ExecutionResult{Steps: 1, Tokens: 15},
				}
				u.SetExecutor(provider)
				u.readTask(task)
				a := sqlmock.AnyArg()
				u.mock.ExpectBegin()
				u.mock.ExpectExec("INSERT OR IGNORE INTO runtime_checkpoints").WithArgs(a, task.ID, tc.attempt, a, a, "dispatch", a).
					WillReturnResult(sqlmock.NewResult(0, 1))
				u.mock.ExpectCommit()
				u.expectSteps(task.ID, []driver.Value{"current", task.ID, 1, "核对", "running", "", "", 10, 0})
				u.mock.ExpectQuery("FROM tasks WHERE workflow_id").WithArgs(task.WorkflowID).WillReturnRows(taskRows())
				u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(task.ID).
					WillReturnRows(unitRows("id task name mime size created kind scope path"))
				u.mock.ExpectBegin()
				u.expectScope(task, coretask.StatusRunning, tc.attempt, "")
				reason := "步骤超时: context deadline exceeded"
				u.mock.ExpectExec("UPDATE task_steps SET status='failed'").WithArgs(reason, a, task.ID).
					WillReturnResult(sqlmock.NewResult(0, 1))
				u.expectTaskSave(map[string]driver.Value{
					"id": task.ID, "attempt": tc.attempt, "status": "failed", "outcome": "failed", "fail_reason": reason, "progress": 0,
					"budget_json": `{"maxSteps":8,"maxTokens":500,"usedSteps":2,"usedTokens":35}`,
					"steps":       `[{"id":"current","phaseId":"review","title":"核对","status":"failed"}]`,
				}).WillReturnResult(sqlmock.NewResult(0, 1))
				if !tc.retry {
					u.expectTerminalNotice(task, "failed")
				}
				u.mock.ExpectCommit()
				if !tc.retry {
					u.mock.ExpectQuery("SELECT id FROM workflows").WithArgs(task.WorkflowID).WillReturnRows(unitRows("id"))
				}
				u.workflowRead(task.WorkflowID, "paused", child)
				u.mock.ExpectQuery("FROM task_artifacts a WHERE task_id").WithArgs(task.ID).
					WillReturnRows(unitRows("id task name mime size created"))
				u.mock.ExpectQuery("SELECT EXISTS.*FROM tasks WHERE id=. AND attempt=. AND status=. AND waiting_reason=.").
					WithArgs(task.ID, tc.attempt, "failed", "").WillReturnRows(unitRows("current", []driver.Value{true}))
				if tc.retry {
					u.mock.ExpectBegin()
					u.mock.ExpectQuery("SELECT EXISTS.*FROM tasks WHERE id=.*status='failed' AND attempt=").WithArgs(task.ID, tc.attempt).
						WillReturnRows(unitRows("eligible", []driver.Value{true}))
					u.mock.ExpectExec("UPDATE task_steps SET status='pending'").WithArgs(task.ID).
						WillReturnResult(sqlmock.NewResult(0, 1))
					u.expectTaskSave(map[string]driver.Value{
						"id": task.ID, "attempt": tc.attempt + 1, "status": "pending", "outcome": "", "fail_reason": "",
						"budget_json": `{"maxSteps":8,"maxTokens":500,"usedSteps":0,"usedTokens":0}`,
					}).WillReturnResult(sqlmock.NewResult(0, 1))
				} else {
					u.mock.ExpectQuery("FROM tasks WHERE workflow_id").WithArgs(task.WorkflowID).WillReturnRows(taskRows(child))
					u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(child.ID).
						WillReturnRows(unitRows("id task name mime size created kind scope path"))
					u.mock.ExpectBegin()
					u.mock.ExpectQuery("SELECT EXISTS.*FROM tasks WHERE id=. AND workflow_id=. AND attempt=. AND status=.").
						WithArgs(task.ID, task.WorkflowID, tc.attempt, "failed").WillReturnRows(unitRows("current", []driver.Value{true}))
					u.mock.ExpectExec("UPDATE tasks SET status=.* AND status='pending'").
						WithArgs("blocked", "blocked", "前置任务失败/取消，任务被阻塞", a, child.ID, task.WorkflowID, child.Attempt).
						WillReturnResult(sqlmock.NewResult(0, 1))
				}
				u.mock.ExpectCommit()
				u.workflowRead(task.WorkflowID, "paused")

				u.runAttempt(u.ctx, task.ID, tc.attempt)

				if len(provider.observed) != 1 || provider.observed[0].Task.Attempt != tc.attempt ||
					provider.observed[0].MaxSteps != 7 || provider.observed[0].MaxTokens != 480 {
					t.Fatalf("provider calls = %+v", provider.observed)
				}
				var reports, messages []unitTaskEvent
				var nextState map[string]any
				for _, event := range u.recorded.items {
					switch event.kind {
					case eventlog.TypeTaskReport:
						reports = append(reports, event)
					case eventlog.TypeMessageCreated:
						messages = append(messages, event)
					case eventlog.TypeTaskUpdated:
						if event.payload["id"] == child.ID || event.payload["attempt"] == tc.attempt+1 {
							nextState = event.payload
						}
					}
				}
				if len(reports) != 1 || reports[0].payload["status"] != "failed" ||
					!strings.Contains(reports[0].payload["text"].(string), "任务执行失败") {
					t.Fatalf("workflow reports = %+v", reports)
				}
				if tc.retry {
					if len(messages) != 0 || nextState["id"] != task.ID ||
						nextState["status"] != "pending" || nextState["attempt"] != tc.attempt+1 {
						t.Fatalf("retry state = %+v, notices = %+v", nextState, messages)
					}
				} else if len(messages) != 1 || messages[0].payload["id"] != reports[0].payload["reportId"] ||
					nextState["id"] != child.ID || nextState["status"] != "blocked" {
					t.Fatalf("terminal state = %+v, notices = %+v", nextState, messages)
				}
			})
		})
	}
}

type sol30CancellingExecutor struct {
	cancel context.CancelFunc
	calls  int
}

func (e *sol30CancellingExecutor) ExecuteTask(context.Context, coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
	e.calls++
	e.cancel()
	return coretask.ExecutionResult{Summary: "已经完成", Tokens: 20,
		Permissions: []coretask.PermissionDenied{{Tool: "write_file", Reason: "未授权"}}}, nil
}

func TestUnitRealExecutorDoesNotPublishCancelledProviderResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u := taskUnitFixture(t)
		u.StartDelay = 0
		ctx, cancel := context.WithCancel(u.ctx)
		defer cancel()
		provider := &sol30CancellingExecutor{cancel: cancel}
		u.SetExecutor(provider)
		task := unitTaskRow("work", coretask.StatusRunning)
		task.Attempt = 2
		task.BudgetJSON = `{"maxSteps":8,"maxTokens":100}`
		u.readTask(task)
		a := sqlmock.AnyArg()
		u.mock.ExpectBegin()
		u.mock.ExpectExec("INSERT OR IGNORE INTO runtime_checkpoints").WithArgs(a, task.ID, task.Attempt, a, a, "dispatch", a).
			WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectCommit()
		u.expectSteps(task.ID, []driver.Value{"current", task.ID, 1, "核对", "running", "", "", 3, 0})
		u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(task.ID).
			WillReturnRows(unitRows("id task name mime size created kind scope path"))

		u.runAttempt(ctx, task.ID, task.Attempt)
		if provider.calls != 1 || ctx.Err() != context.Canceled {
			t.Fatalf("provider calls = %d, context = %v", provider.calls, ctx.Err())
		}
		events := u.recorded.items
		if len(events) != 2 || events[0].kind != eventlog.TypeTaskUpdated ||
			events[0].payload["status"] != coretask.StatusRunning || events[1].kind != eventlog.TypeTaskProgress {
			t.Fatalf("events after cancelled provider result = %+v", events)
		}
	})
}

func TestUnitRealExecutorDoesNotPublishOutcomesThatLoseTheAttemptClaim(t *testing.T) {
	for _, tc := range []struct {
		name    string
		result  coretask.ExecutionResult
		failure error
	}{
		{"failure", coretask.ExecutionResult{}, errors.New("provider error")},
		{"budget", coretask.ExecutionResult{Budget: true, Steps: 2}, nil},
		{"approval", coretask.ExecutionResult{Paused: true, Steps: 1}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				u := taskUnitFixture(t)
				u.StartDelay = 0
				task := unitTaskRow("work", coretask.StatusRunning)
				task.Attempt = 2
				task.BudgetJSON = `{"maxSteps":8,"maxTokens":100}`
				provider := &taskExecutorProbe{result: tc.result, failure: tc.failure}
				u.SetExecutor(provider)
				u.readTask(task)
				a := sqlmock.AnyArg()
				u.mock.ExpectBegin()
				u.mock.ExpectExec("INSERT OR IGNORE INTO runtime_checkpoints").WithArgs(a, task.ID, task.Attempt, a, a, "dispatch", a).
					WillReturnResult(sqlmock.NewResult(0, 1))
				u.mock.ExpectCommit()
				u.expectSteps(task.ID, []driver.Value{"current", task.ID, 1, "核对", "running", "", "", 3, 0})
				u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(task.ID).
					WillReturnRows(unitRows("id task name mime size created kind scope path"))
				u.mock.ExpectBegin()
				u.expectScope(task, coretask.StatusQueued, task.Attempt+1, "")
				u.mock.ExpectCommit()

				u.runAttempt(u.ctx, task.ID, task.Attempt)
				events := u.recorded.items
				if len(provider.observed) != 1 || provider.observed[0].Task.Attempt != task.Attempt ||
					len(events) != 2 || events[0].kind != eventlog.TypeTaskUpdated ||
					events[0].payload["status"] != coretask.StatusRunning || events[1].kind != eventlog.TypeTaskProgress {
					t.Fatalf("provider = %+v, events = %+v", provider.observed, events)
				}
			})
		})
	}
}
