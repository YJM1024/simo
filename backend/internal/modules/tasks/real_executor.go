package tasks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"simo/internal/platform/clock"
)

type preparedTaskEvents interface {
	AppendPrepared(context.Context, func(*sql.Tx) ([]eventlog.Entry, error)) ([]eventlog.Event, error)
}

var errTaskExecutionOwnershipLost = errors.New("任务执行 attempt 已不再拥有状态")

// taskApprovalReleaser 是 chat 执行器的可选能力：任务确认后放行会话内等待中的审批。
type taskApprovalReleaser interface {
	DecideTaskApproval(ctx context.Context, tx *sql.Tx, task coretask.Task, confirm, allowToolDecision bool) (bool, error)
}

// tracedTaskExecutor 是 chat 执行器的可选能力：把成功的工具调用回传为 action 轨迹。
type tracedTaskExecutor interface {
	ExecuteTaskWithTrace(ctx context.Context, request coretask.ExecutionRequest, onAction func(tool, text string)) (coretask.ExecutionResult, error)
}

// runRealAttemptWithDelay 是 M10.1 真实执行分支；Mock 模式不设置 executor，仍走 runAttempt 的 Mock 逻辑。
func (m *Module) runRealAttemptWithDelay(ctx context.Context, id string, attempt int, delay time.Duration) {
	if delay <= 0 {
		select {
		case <-ctx.Done():
			return
		default:
		}
	}
	select {
	case <-time.After(delay):
	case <-ctx.Done():
		return
	}
	task, err := m.getTask(ctx, id)
	if err != nil || task.Attempt != attempt || task.WaitingReason != "" || isTerminalStatus(task.Status) {
		return
	}
	executor, executorErr := m.resolveTaskExecutor(ctx, task)
	ctx = context.WithValue(ctx, taskExecutorSelectionKey{}, taskExecutorSelection{task.ID, executor, executorErr})
	stepEvent, dispatchReady, startEventsWritten, dispatchErr := m.beginTaskDispatch(ctx, &task, 5)
	if dispatchErr != nil {
		if errors.Is(dispatchErr, errTaskDispatchStartReceipt) {
			// Keep the original queued attempt recoverable. The transaction rolled
			// back, so restart can retry the missing receipt before any model call.
			m.log.Warn("写任务开始消息失败", "err", dispatchErr, "taskId", task.ID)
			return
		}
		m.failTaskStartDispatch(ctx, &task, dispatchErr)
		return
	}
	if !dispatchReady {
		return
	}

	budget := m.budgetFor(task)
	request := coretask.ExecutionRequest{
		Task:        task,
		Description: task.Payload,
		// 预算上限读任务自身的 budget_json（创建时由模块配置写入），不再写死。
		MaxSteps:  budgetInt(budget, "maxSteps", defaultBudgetSteps) - budgetInt(budget, "usedSteps", 0),
		MaxTokens: budgetInt(budget, "maxTokens", defaultBudgetTokens) - budgetInt(budget, "usedTokens", 0),
	}
	request.Task.ExecutorAgentID = executor
	if task.WorkflowID != "" {
		tasks, _ := m.workflowTasks(ctx, task.WorkflowID)
		taskByID := make(map[string]coretask.Task, len(tasks))
		for _, candidate := range tasks {
			taskByID[candidate.ID] = candidate
		}
		for _, depID := range task.DependsOn {
			if dep, ok := taskByID[depID]; ok {
				request.Dependencies = append(request.Dependencies, dep)
			}
		}
	}
	if artifacts, err := m.ListArtifacts(ctx, task.ID); err == nil {
		request.Artifacts = artifacts
	}
	if !startEventsWritten && !m.emitTaskStartEvents(ctx, task, stepEvent) {
		m.failTaskStartDispatch(ctx, &task, nil)
		return
	}

	onAction := func(tool, text string) {
		m.recordToolAction(ctx, task, tool, text)
	}
	var result coretask.ExecutionResult
	execErr := executorErr
	if execErr == nil {
		if request.MaxSteps <= 0 || request.MaxTokens <= 0 {
			result.Budget = true
			result.Summary = "任务预算已用完，等待追加预算"
		} else if traced, ok := m.executor.(tracedTaskExecutor); ok {
			result, execErr = traced.ExecuteTaskWithTrace(ctx, request, onAction)
		} else {
			result, execErr = m.executor.ExecuteTask(ctx, request)
		}
	}
	if ctx.Err() != nil {
		return
	}
	m.recordBudgetUsage(&task, result.Steps, result.Tokens)
	if execErr != nil {
		task.Status = coretask.StatusFailed
		task.Outcome = "failed"
		reason := failureReason(result, execErr)
		task.FailReason = reason
		task.FinishedAt = clock.NowUnixMilli()
		task.Summary = "任务执行失败：" + execErr.Error()
		task.Progress = 0
		task.UpdatedAt = clock.NowUnixMilli()
		if !m.saveExecution(ctx, &task, 0, nil, task.WorkflowID == "" || task.Attempt > 2) {
			return
		}
		m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, task, "", ""))
		m.emitProgress(ctx, task)
		if task.WorkflowID != "" {
			m.publishWorkflowTaskReport(ctx, task, coretask.StatusFailed, task.Summary, "")
			if task.Attempt <= 2 {
				m.retryWorkflowTask(task)
			} else {
				m.onWorkflowTaskFinished(task)
			}
		}
		return
	}
	// 权限拒绝不终止任务，只记 403 observe 轨迹（CT-CONV-511/512/513）。
	permissionStepID := ""
	if stepEvent != nil {
		permissionStepID = stepEvent.ID
	}
	for _, step := range task.Steps {
		if permissionStepID == "" && step.Status == "running" {
			permissionStepID = step.ID
			break
		}
	}
	for _, denied := range result.Permissions {
		_, _ = m.recordPermissionDenied(ctx, task, permissionStepID, denied.Tool, denied.Path, denied.Reason)
	}
	if result.Budget {
		// P1-CONV-009：预算耗尽转 resource 等待，不落 blocked，也不结束执行。
		task.Status = coretask.StatusRunning
		task.WaitingReason = WaitingResource
		task.WaitingSince = clock.NowUnixMilli()
		task.Outcome = "budget_exceeded"
		task.Summary = result.Summary
		if strings.TrimSpace(task.Summary) == "" {
			task.Summary = "任务超出 token/步数预算，已暂停"
		}
		task.UpdatedAt = clock.NowUnixMilli()
		if !m.saveExecution(ctx, &task, 0, nil, false) {
			return
		}
		m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, task, "", ""))
		m.emitProgress(ctx, task)
		if task.WorkflowID != "" {
			m.publishWorkflowTaskReport(ctx, task, coretask.StatusBlocked, task.Summary, result.Report)
			_, _ = m.PauseWorkflow(ctx, task.WorkflowID)
		}
		return
	}
	if result.Paused {
		// P1-CONV-009：需审批工具挂起转 confirmation 等待。
		task.Status = coretask.StatusRunning
		task.WaitingReason = WaitingConfirmation
		task.WaitingSince = clock.NowUnixMilli()
		task.Outcome = "paused"
		task.Summary = result.Summary
		if strings.TrimSpace(task.Summary) == "" {
			task.Summary = "任务等待审批/用户输入，已暂停"
		}
		task.UpdatedAt = clock.NowUnixMilli()
		if !m.saveExecution(ctx, &task, 0, nil, false) {
			return
		}
		m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, task, "", ""))
		m.emitProgress(ctx, task)
		if task.WorkflowID != "" {
			m.publishWorkflowTaskReport(ctx, task, coretask.StatusBlocked, task.Summary, result.Report)
			m.pauseWorkflowForToolConfirmation(ctx, task)
		}
		return
	}

	task.Status = coretask.StatusDone
	task.Progress = 100
	task.FinishedAt = clock.NowUnixMilli()
	task.Outcome = "success"
	task.FailReason = ""
	task.Summary = strings.TrimSpace(result.Summary)
	if task.Summary == "" {
		task.Summary = strings.TrimSpace(result.Report)
	}
	if task.Summary == "" {
		task.Summary = fmt.Sprintf("任务完成：%s", task.Title)
	}
	for i := range task.Phases {
		task.Phases[i].Status = "done"
	}
	for i := range task.Steps {
		task.Steps[i].Status = "done"
	}
	task.UpdatedAt = clock.NowUnixMilli()
	if !m.saveExecutionWithQueueWake(ctx, &task, 0, &result.Report, true, false) {
		return
	}
	// Release dependencies after the durable completion receipt is published.
	// Do this before scanning unrelated workflow queues or writing presentation
	// fanout so those writes cannot hold the shared SQLite writer ahead of a
	// dependency that is already eligible to execute.
	m.notifyDependents(ctx, task.ID)
	m.scheduleWaitingWorkflows(ctx, task.WorkflowID)
	if steps, err := m.loadSteps(ctx, task.ID); err == nil {
		m.emitTaskCompletionTail(ctx, task, steps)
	} else {
		m.emitTaskCompletionTail(ctx, task, nil)
	}
	m.retriggerEach(ctx, task)
	if task.WorkflowID != "" {
		m.publishWorkflowTaskReport(ctx, task, coretask.StatusDone, task.Summary, result.Report)
		m.onWorkflowTaskFinished(task)
	}
}

func (m *Module) failTaskStartDispatch(ctx context.Context, task *coretask.Task, cause error) {
	if ctx.Err() != nil {
		return
	}
	wasRunning := task.Status == coretask.StatusRunning
	expectedUpdatedAt := task.UpdatedAt
	task.Status, task.Outcome = coretask.StatusFailed, "failed"
	task.FailReason = "任务启动状态未能持久化，执行未开始"
	if errors.Is(cause, errTaskDispatchCheckpoint) {
		task.FailReason = errTaskDispatchCheckpoint.Error() + "，任务未执行"
	}
	task.Summary = task.FailReason
	task.FinishedAt = clock.NowUnixMilli()
	task.UpdatedAt = task.FinishedAt
	if !wasRunning {
		// Dispatch failures before the running transition have no ownership receipt
		// to pass through saveExecution's running-only CAS. Fail the same queued
		// attempt explicitly, with a durable end receipt and replayable completion.
		if err := m.failQueuedTaskStartDispatch(ctx, task, expectedUpdatedAt); err == nil {
			return
		}
		return
	}
	if !m.saveExecution(ctx, task, 0, nil, true) {
		return
	}
	m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, *task, "", ""))
	m.emitProgress(ctx, *task)
	if task.WorkflowID != "" {
		m.publishWorkflowTaskReport(ctx, *task, coretask.StatusFailed, task.Summary, "")
		m.onWorkflowTaskFinished(*task)
	}
}

func (m *Module) failQueuedTaskStartDispatch(ctx context.Context, task *coretask.Task, expectedUpdatedAt int64) error {
	if task == nil || (task.Status != coretask.StatusFailed) {
		return nil
	}
	// A start-write error leaves the database row queued. Capture that ownership
	// and transition only the same attempt; a concurrent cancel/retry wins safely.
	status, attempt, waiting, updatedAt, receipt := "", 0, "", int64(0), ""
	notice := ""
	err := m.store.Write(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT status,attempt,waiting_reason,updated_at,report_message_id
			FROM tasks WHERE id=?`, task.ID).Scan(&status, &attempt, &waiting, &updatedAt, &receipt); err != nil {
			return err
		}
		if attempt != task.Attempt || (status != string(coretask.StatusQueued) && status != string(coretask.StatusPending)) ||
			waiting != "" || updatedAt != expectedUpdatedAt || receipt != task.ReportMessageID {
			return errTaskStartClaimLost
		}
		if err := saveTaskConvTx(ctx, tx, *task); err != nil {
			return err
		}
		text, err := finishTaskNoticeTx(ctx, tx, task)
		notice = text
		return err
	})
	if err != nil {
		if !errors.Is(err, errTaskStartClaimLost) {
			m.log.Error("保存任务启动失败回执失败", "taskId", task.ID, "err", err)
		}
		return err
	}
	m.publishTaskCompletion(ctx, *task, notice)
	m.emitProgress(ctx, *task)
	if task.WorkflowID != "" {
		m.publishWorkflowTaskReport(ctx, *task, coretask.StatusFailed, task.Summary, "")
		m.onWorkflowTaskFinished(*task)
	}
	return nil
}

// saveExecution claims this transition in the writer transaction before any
// report, artifact or dependent task is published. A late result from a cancelled
// or superseded attempt cannot change the new owner's state.
func (m *Module) saveExecution(ctx context.Context, task *coretask.Task, stepSeq int, report *string, final bool) bool {
	return m.saveExecutionWithQueueWake(ctx, task, stepSeq, report, final, true)
}

func (m *Module) saveExecutionWithQueueWake(ctx context.Context, task *coretask.Task, stepSeq int, report *string, final, wakeQueues bool) bool {
	saved := false
	var notice string
	var finishArtifact func(bool)
	atomicCompletionEvents := false
	var err error
	var preparedEvents preparedTaskEvents
	if final && report != nil {
		preparedEvents, _ = m.events.(preparedTaskEvents)
		if preparedEvents != nil {
			atomicCompletionEvents = true
			// Completion payload construction runs inside AppendPrepared's writer
			// transaction. Resolve the display executor before entering that
			// transaction so legacy tasks with an empty executor ID do not query
			// the sessions store while SQLite's single connection is held.
			if selection, ok := ctx.Value(taskExecutorSelectionKey{}).(taskExecutorSelection); !ok || selection.taskID != task.ID {
				executor, executorErr := m.resolveTaskExecutor(ctx, *task)
				ctx = context.WithValue(ctx, taskExecutorSelectionKey{}, taskExecutorSelection{task.ID, executor, executorErr})
			}
		}
	}
	commitCtx := context.WithoutCancel(ctx)
	if preparedEvents != nil {
		var committedEvents []eventlog.Event
		committedEvents, err = preparedEvents.AppendPrepared(commitCtx, func(tx *sql.Tx) ([]eventlog.Entry, error) {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var owned bool
			notice, finishArtifact, owned, err = m.persistExecutionTx(commitCtx, tx, task, stepSeq, report, final)
			if err != nil {
				return nil, err
			}
			if !owned {
				return nil, errTaskExecutionOwnershipLost
			}
			return taskCompletionEntries(m, commitCtx, *task, notice), nil
		})
		saved = len(committedEvents) == 2
		if finishArtifact != nil {
			finishArtifact(saved)
		}
		if err != nil && saved {
			// AppendPrepared returns event rows when the transaction committed
			// but its post-commit Flush failed. State and receipt are durable;
			// Replay owns event delivery, so do not retry or execute the model.
			m.log.Error("完成状态已持久化，但事件 Flush 失败", "taskId", task.ID, "err", err)
			err = nil
		}
	}
	if !atomicCompletionEvents {
		// After ownership is established, finish the short commit even if a cancellation
		// arrives while the report is being written. Cancellation then sees the terminal row.
		err = m.store.Write(commitCtx, func(tx *sql.Tx) error {
			var owned bool
			notice, finishArtifact, owned, err = m.persistExecutionTx(commitCtx, tx, task, stepSeq, report, final)
			if err != nil {
				return err
			}
			if !owned {
				return nil
			}
			saved = owned
			return nil
		})
		if finishArtifact != nil {
			finishArtifact(err == nil && saved)
		}
	}
	if err != nil {
		if ctx.Err() == nil && !errors.Is(err, errTaskExecutionOwnershipLost) {
			m.log.Error("保存任务执行状态失败", "taskId", task.ID, "err", err)
			if report != nil {
				// The model may already have performed external work. Leave the
				// task retryable, without rerunning it automatically.
				failed, loadErr := m.getTask(ctx, task.ID)
				if loadErr == nil && failed.Attempt == task.Attempt {
					failed.Status, failed.Outcome = coretask.StatusFailed, "failed"
					failed.BudgetJSON = task.BudgetJSON
					failed.FailReason = truncateFailReason("保存任务报告失败：" + err.Error())
					failed.Summary = failed.FailReason
					failed.FinishedAt = clock.NowUnixMilli()
					failed.UpdatedAt = failed.FinishedAt
					if m.saveExecution(ctx, &failed, 0, nil, true) {
						m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, failed, "", ""))
						m.emitProgress(ctx, failed)
						m.publishWorkflowTaskReport(ctx, failed, coretask.StatusFailed, failed.Summary, "")
						if failed.WorkflowID != "" {
							m.onWorkflowTaskFinished(failed)
						}
					}
				}
			}
		}
	}
	if err == nil && saved {
		if !atomicCompletionEvents {
			m.publishTaskCompletionMode(commitCtx, *task, notice, wakeQueues)
		} else if wakeQueues {
			m.scheduleWaitingWorkflows(commitCtx, task.WorkflowID)
		}
		return true
	}
	return false
}

func (m *Module) persistExecutionTx(ctx context.Context, tx *sql.Tx, task *coretask.Task, stepSeq int,
	report *string, final bool) (string, func(bool), bool, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, false, err
	}
	var status, waiting string
	var attempt int
	if err := tx.QueryRowContext(ctx, "SELECT status, attempt, waiting_reason FROM tasks WHERE id = ?", task.ID).Scan(&status, &attempt, &waiting); err != nil {
		return "", nil, false, err
	}
	if attempt != task.Attempt || status != coretask.StatusRunning || waiting != "" {
		return "", nil, false, nil
	}
	if stepSeq > 0 {
		step := task.Steps[stepSeq-1]
		// Older task rows and normalized steps can have different IDs. Their
		// stable sequence identifies the same step in both representations.
		if _, err := tx.ExecContext(ctx, `UPDATE task_steps SET status=?,
			started_at=CASE WHEN ?='running' AND started_at=0 THEN ? ELSE started_at END,
			finished_at=CASE WHEN ?='done' AND finished_at=0 THEN ? ELSE finished_at END
			WHERE task_id=? AND seq=? AND status<>?`, step.Status, step.Status, task.UpdatedAt,
			step.Status, task.UpdatedAt, task.ID, stepSeq, step.Status); err != nil {
			return "", nil, false, err
		}
	}
	if task.Status == coretask.StatusFailed {
		if _, err := tx.ExecContext(ctx, `UPDATE task_steps SET status='failed',fail_reason=?,finished_at=?
			WHERE task_id=? AND status='running'`, task.FailReason, task.FinishedAt, task.ID); err != nil {
			return "", nil, false, err
		}
		for i := range task.Steps {
			if task.Steps[i].Status == "running" {
				task.Steps[i].Status = "failed"
				markPhase(task.Phases, task.Steps[i].PhaseID, "failed")
			}
		}
	}
	var finishArtifact func(bool)
	if report != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE task_steps SET status='done',fail_reason='',finished_at=? WHERE task_id=? AND status!='done'`, task.FinishedAt, task.ID); err != nil {
			return "", nil, false, err
		}
		var err error
		finishArtifact, err = m.writeArtifactReportTx(ctx, tx, *task, *report)
		if err != nil {
			return "", finishArtifact, false, err
		}
		// The step timestamp above marks the executor's return. A successful
		// task still needs its report (M19). Timestamp the terminal row only
		// after the file is synced, before the notice, commit and publication.
		if finishArtifact != nil && final && task.Status == coretask.StatusDone {
			task.FinishedAt = clock.NowUnixMilli()
			task.UpdatedAt = task.FinishedAt
		}
	}
	if err := saveTaskConvTx(ctx, tx, *task); err != nil {
		return "", finishArtifact, false, err
	}
	var notice string
	if final {
		var err error
		notice, err = finishTaskNoticeTx(ctx, tx, task)
		if err != nil {
			return "", finishArtifact, false, err
		}
	}
	return notice, finishArtifact, true, nil
}

// startRunningStep 保证执行期间有且只有当前步是 running：已有 running 步（确认后续跑）
// 保持不动，否则把第一个 pending 步置为 running。
func (m *Module) startRunningStep(ctx context.Context, task *coretask.Task) {
	if step := m.prepareRunningStep(ctx, task); step != nil {
		m.emitStepEvent(ctx, *task, *step)
	}
}

func (m *Module) prepareRunningStep(ctx context.Context, task *coretask.Task) *ConvStep {
	steps, err := m.loadSteps(ctx, task.ID)
	if err != nil {
		return nil
	}
	current := -1
	for i, step := range steps {
		if step.Status == "running" {
			current = i
			break
		}
		if current < 0 && step.Status == "pending" {
			current = i
		}
	}
	if current < 0 {
		return nil
	}
	step := &steps[current]
	var event *ConvStep
	if step.Status != "running" {
		step.Status = "running"
		step.StartedAt = clock.NowUnixMilli()
		if err := m.saveSteps(ctx, task.ID, steps); err != nil {
			return nil
		}
		if err := m.mirrorSteps(ctx, task.ID); err != nil {
			return nil
		}
		copy := *step
		event = &copy
	}
	// Subsequent budget, confirmation and failure saves use this same snapshot.
	for i := range task.Steps {
		if task.Steps[i].ID == step.ID {
			task.Steps[i].Status = "running"
			markPhase(task.Phases, task.Steps[i].PhaseID, "running")
			break
		}
	}
	return event
}

// recordToolAction 把成功的工具调用写进当前 running 步的 action 轨迹。
func (m *Module) recordToolAction(ctx context.Context, task coretask.Task, tool, text string) {
	steps, err := m.loadSteps(ctx, task.ID)
	if err != nil {
		return
	}
	stepID := ""
	for _, step := range steps {
		if step.Status == "running" {
			stepID = step.ID
			break
		}
	}
	_, _ = m.appendTrace(ctx, task, stepID, "action", tool, text)
}

func failureReason(result coretask.ExecutionResult, err error) string {
	if len(result.Permissions) > 0 {
		denied := result.Permissions[0]
		var b strings.Builder
		b.WriteString("工具拒绝: permission_denied tool=")
		b.WriteString(strings.TrimSpace(denied.Tool))
		if path := strings.TrimSpace(denied.Path); path != "" {
			b.WriteString(" path=")
			b.WriteString(path)
		}
		if reason := strings.TrimSpace(denied.Reason); reason != "" {
			b.WriteString("；")
			b.WriteString(reason)
		}
		if len(result.Permissions) > 1 {
			b.WriteString(fmt.Sprintf("（另有 %d 个工具调用被拒绝）", len(result.Permissions)-1))
		}
		return truncateFailReason(b.String())
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return truncateFailReason("步骤超时: " + err.Error())
	}
	if err == nil {
		return truncateFailReason("执行器异常: 未知错误")
	}
	return truncateFailReason("执行器异常: " + err.Error())
}

// truncateFailReason 按字符数截断失败原因，避免超出 fail_reason 的 500 字上限。
func truncateFailReason(reason string) string {
	reason = strings.TrimSpace(reason)
	runes := []rune(reason)
	if len(runes) > 500 {
		reason = string(runes[:500])
	}
	return reason
}
