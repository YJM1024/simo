package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

const (
	workflowDraft     = "draft"
	workflowRunning   = "running"
	workflowPaused    = "paused"
	workflowDone      = "done"
	workflowFailed    = "failed"
	workflowCancelled = "cancelled"
	workflowPartial   = "partial"

	maxWorkflowTasks       = 12
	maxWorkflowConcurrency = 3
)

var errWorkflowStateChanged = errors.New("工作流已切换状态")

func workflowTerminal(status string) bool {
	switch status {
	case workflowDone, workflowFailed, workflowCancelled, workflowPartial:
		return true
	}
	return false
}

var _ coretask.WorkflowService = (*Module)(nil)

func (m *Module) CreateWorkflow(ctx context.Context, input coretask.NewWorkflow) (coretask.Workflow, error) {
	sessionID := strings.TrimSpace(input.SessionID)
	if sessionID == "" {
		return coretask.Workflow{}, fmt.Errorf("工作流缺少 sessionId")
	}
	if len(input.Tasks) == 0 {
		return coretask.Workflow{}, fmt.Errorf("工作流至少需要一个任务")
	}
	if len(input.Tasks) > maxWorkflowTasks {
		return coretask.Workflow{}, fmt.Errorf("单个工作流任务数不能超过 %d", maxWorkflowTasks)
	}
	now := time.Now().UnixMilli()
	title := strings.TrimSpace(input.Title)
	if title == "" {
		title = "工作流"
	}
	workflow := coretask.Workflow{
		ID:        "wf-" + randomHex(8),
		SessionID: sessionID,
		Title:     title,
		Status:    workflowRunning,
		PlanJSON:  input.PlanJSON,
		CreatedAt: now,
		UpdatedAt: now,
	}
	keys := make(map[string]string, len(input.Tasks))
	for _, spec := range input.Tasks {
		key := strings.TrimSpace(spec.Key)
		if key == "" {
			return coretask.Workflow{}, fmt.Errorf("工作流任务 key 不能为空")
		}
		if _, exists := keys[key]; exists {
			return coretask.Workflow{}, fmt.Errorf("工作流任务 key 重复: %s", key)
		}
		keys[key] = ""
	}
	tasks := make([]coretask.Task, 0, len(input.Tasks))
	for i, spec := range input.Tasks {
		key := strings.TrimSpace(spec.Key)
		task := coretask.Task{
			ID:         "task-" + randomHex(8),
			SessionID:  sessionID,
			Title:      strings.TrimSpace(spec.Title),
			Kind:       "mock",
			Status:     coretask.StatusPending,
			Payload:    spec.Payload,
			Phases:     defaultPhases(),
			Steps:      defaultSteps(),
			Attempt:    1,
			WorkflowID: workflow.ID,
			OrderIndex: i,
			CreatedAt:  now,
			UpdatedAt:  now,
		}
		if task.Title == "" {
			task.Title = "任务 " + key
		}
		for _, depKey := range spec.DependsOn {
			depKey = strings.TrimSpace(depKey)
			depID := keys[depKey]
			if depKey == "" || depID == "" {
				return coretask.Workflow{}, fmt.Errorf("任务 %s 依赖不存在: %s", spec.Key, depKey)
			}
			task.DependsOn = append(task.DependsOn, depID)
		}
		keys[key] = task.ID
		tasks = append(tasks, task)
	}
	if err := m.createTasksWithDirs(ctx, func(tx *sql.Tx) ([]coretask.Task, error) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO workflows(
			id, session_id, title, status, plan_json, summary, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, '', ?, ?)`,
			workflow.ID, workflow.SessionID, workflow.Title, workflow.Status, workflow.PlanJSON,
			workflow.CreatedAt, workflow.UpdatedAt); err != nil {
			return nil, err
		}
		for _, task := range tasks {
			if err := insertTaskAndSteps(ctx, tx, task); err != nil {
				return nil, err
			}
		}
		return tasks, nil
	}); err != nil {
		return coretask.Workflow{}, err
	}
	m.assignTaskExecutors(ctx, tasks)
	workflow.Tasks = tasks
	m.emitWorkflow(workflow, eventlog.TypeWorkflowCreated)
	for _, task := range tasks {
		m.emit(ctx, eventlog.TypeTaskCreated, m.taskEvent(ctx, task, "", ""))
		m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, task, "", ""))
	}
	m.startReadyTasks(workflow.ID)
	return workflow, nil
}

func (m *Module) ListWorkflows(ctx context.Context, sessionID string) ([]coretask.Workflow, error) {
	query := `SELECT id, session_id, title, status, plan_json, summary, created_at, updated_at FROM workflows`
	args := []any{}
	if strings.TrimSpace(sessionID) != "" {
		query += ` WHERE session_id = ?`
		args = append(args, sessionID)
	}
	query += ` ORDER BY created_at DESC`
	rows, err := m.store.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]coretask.Workflow, 0, 4)
	for rows.Next() {
		var wf coretask.Workflow
		if err := rows.Scan(&wf.ID, &wf.SessionID, &wf.Title, &wf.Status, &wf.PlanJSON,
			&wf.Summary, &wf.CreatedAt, &wf.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, wf)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()
	for i := range out {
		tasks, err := m.workflowTasks(ctx, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Tasks = tasks
		out[i].Progress = workflowProgress(tasks)
	}
	return out, nil
}

func (m *Module) GetWorkflow(ctx context.Context, id string) (coretask.Workflow, error) {
	var wf coretask.Workflow
	err := m.store.QueryRow(ctx, `SELECT id, session_id, title, status, plan_json, summary, created_at, updated_at
		FROM workflows WHERE id = ?`, strings.TrimSpace(id)).
		Scan(&wf.ID, &wf.SessionID, &wf.Title, &wf.Status, &wf.PlanJSON, &wf.Summary, &wf.CreatedAt, &wf.UpdatedAt)
	if err == sql.ErrNoRows {
		return coretask.Workflow{}, ErrNotFound
	}
	if err != nil {
		return coretask.Workflow{}, err
	}
	wf.Tasks, err = m.workflowTasks(ctx, wf.ID)
	if err != nil {
		return coretask.Workflow{}, err
	}
	wf.Progress = workflowProgress(wf.Tasks)
	return wf, nil
}

func workflowProgress(tasks []coretask.Task) int {
	if len(tasks) == 0 {
		return 0
	}
	done := 0
	for _, task := range tasks {
		if task.Status == coretask.StatusDone {
			done++
		}
	}
	return done * 100 / len(tasks)
}

func (m *Module) workflowTasks(ctx context.Context, workflowID string) ([]coretask.Task, error) {
	rows, err := m.store.Query(ctx, taskSelect+` WHERE workflow_id = ? ORDER BY order_index ASC, created_at ASC`, workflowID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]coretask.Task, 0, 4)
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, task)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()
	for i := range out {
		artifacts, err := m.ListArtifacts(ctx, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Artifacts = artifacts
	}
	m.assignTaskExecutors(ctx, out)
	return out, nil
}

const workflowToolConfirmationSummary = "等待任务工具审批"

func (m *Module) PauseWorkflow(ctx context.Context, id string) (coretask.Workflow, error) {
	wf, err := m.GetWorkflow(ctx, id)
	if err != nil {
		return coretask.Workflow{}, err
	}
	if workflowTerminal(wf.Status) || wf.Status == workflowPaused && wf.Summary != workflowToolConfirmationSummary {
		return wf, nil
	}
	if err := m.updateWorkflow(ctx, wf.ID, workflowPaused, ""); err != nil {
		if errors.Is(err, errWorkflowStateChanged) {
			return m.GetWorkflow(ctx, wf.ID)
		}
		return coretask.Workflow{}, err
	}
	m.reportWorkflowNotice(wf.ID, "工作流已暂停：运行中的任务会跑完，不再启动新任务。")
	m.scheduleWaitingWorkflows(ctx, wf.ID)
	return m.GetWorkflow(ctx, wf.ID)
}

func (m *Module) pauseWorkflowForToolConfirmation(ctx context.Context, task coretask.Task) {
	if err := m.changeWorkflow(ctx, task.WorkflowID, workflowPaused, workflowToolConfirmationSummary, &task); err != nil {
		return
	}
	m.reportWorkflowNotice(task.WorkflowID, "工作流等待工具审批，已启动的其它任务可以完成。")
	m.scheduleWaitingWorkflows(ctx, task.WorkflowID)
}

func (m *Module) ResumeWorkflow(ctx context.Context, id string) (coretask.Workflow, error) {
	wf, err := m.GetWorkflow(ctx, id)
	if err != nil {
		return coretask.Workflow{}, err
	}
	if workflowTerminal(wf.Status) {
		return wf, nil
	}
	if err := m.updateWorkflow(ctx, wf.ID, workflowRunning, ""); err != nil {
		if errors.Is(err, errWorkflowStateChanged) {
			return m.GetWorkflow(ctx, wf.ID)
		}
		return coretask.Workflow{}, err
	}
	m.reportWorkflowNotice(wf.ID, "工作流已恢复，继续推进待开始任务。")
	m.startReadyTasks(wf.ID)
	return m.GetWorkflow(ctx, wf.ID)
}

func (m *Module) CancelWorkflow(ctx context.Context, id string) (coretask.Workflow, error) {
	wf, err := m.GetWorkflow(ctx, id)
	if err != nil {
		return coretask.Workflow{}, err
	}
	wf, closed, err := m.closeWorkflow(ctx, wf, workflowCancelled, "工作流已取消")
	if err != nil || wf.Status != workflowCancelled {
		return wf, err
	}
	if closed {
		m.reportWorkflowNotice(wf.ID, "工作流已取消，未完成任务不再启动。")
	}
	deadline := time.Now().Add(5 * time.Second)
	for _, task := range wf.Tasks {
		if isTerminalStatus(task.Status) {
			continue
		}
		m.stopAttemptWithin(task.ID, task.Attempt, deadline)
		if _, _, err := m.stopTaskState(ctx, task.ID, task.Attempt, coretask.StatusCancelled, "工作流已取消"); err != nil {
			return coretask.Workflow{}, err
		}
	}
	return m.GetWorkflow(ctx, wf.ID)
}

func (m *Module) MarkWorkflowPartial(ctx context.Context, id, summary string) (coretask.Workflow, error) {
	wf, err := m.GetWorkflow(ctx, id)
	if err != nil {
		return coretask.Workflow{}, err
	}
	if summary == "" {
		summary = "部分完成：预算或执行条件不足，未开始的任务已停止。"
	}
	wf, _, err = m.closeWorkflow(ctx, wf, workflowPartial, summary)
	if err != nil || wf.Status != workflowPartial {
		return wf, err
	}
	for _, task := range wf.Tasks {
		if task.Status != coretask.StatusPending && task.Status != coretask.StatusQueued {
			continue
		}
		if _, _, err := m.dropPendingTask(ctx, task, wf.Summary); err != nil {
			return coretask.Workflow{}, err
		}
	}
	return m.GetWorkflow(ctx, wf.ID)
}

// The winner owns the closure reason. Repeated callers may finish member
// cleanup for the same decision, including after a concurrent write failed.
func (m *Module) closeWorkflow(ctx context.Context, observed coretask.Workflow, status, summary string) (coretask.Workflow, bool, error) {
	if workflowTerminal(observed.Status) {
		return observed, false, nil
	}
	err := m.updateWorkflow(ctx, observed.ID, status, summary)
	if errors.Is(err, errWorkflowStateChanged) {
		current, err := m.GetWorkflow(ctx, observed.ID)
		return current, false, err
	}
	if err != nil {
		return coretask.Workflow{}, false, err
	}
	observed.Status = status
	observed.Summary = summary
	return observed, true, nil
}

func (m *Module) updateWorkflow(ctx context.Context, id, status, summary string) error {
	return m.changeWorkflow(ctx, id, status, summary, nil)
}

func (m *Module) changeWorkflow(ctx context.Context, id, status, summary string, waiting *coretask.Task) error {
	if status == workflowPaused {
		// A resumed scheduler may register a new timer for the same attempt.
		// Finish parking and cancelling the old timers before that is possible.
		m.wfMu.Lock()
		defer m.wfMu.Unlock()
	}
	type queuedAttempt struct {
		id         string
		generation int
	}
	var parked []queuedAttempt
	now := time.Now().UnixMilli()
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		query := `UPDATE workflows SET status = ?, summary = ?, updated_at = ?
			WHERE id = ? AND status NOT IN ('done','failed','cancelled','partial')`
		args := []any{status, summary, now, id}
		if waiting != nil {
			query += ` AND status='running' AND EXISTS(
				SELECT 1 FROM tasks WHERE id=? AND attempt=? AND workflow_id=workflows.id AND waiting_reason='confirmation')`
			args = append(args, waiting.ID, waiting.Attempt)
		}
		result, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if changed == 0 {
			return errWorkflowStateChanged
		}
		if status != workflowPaused {
			return nil
		}
		rows, err := tx.QueryContext(ctx, `UPDATE tasks SET status='pending', updated_at=?
			WHERE workflow_id=? AND status='queued' RETURNING id,attempt`, now, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var attempt queuedAttempt
			if err := rows.Scan(&attempt.id, &attempt.generation); err != nil {
				return err
			}
			parked = append(parked, attempt)
		}
		return rows.Err()
	}); err != nil {
		return err
	}
	if len(parked) > 0 {
		m.mu.Lock()
		for _, attempt := range parked {
			if handle := m.active[attempt.id]; handle != nil && handle.attempt == attempt.generation {
				handle.cancel()
			}
		}
		m.mu.Unlock()
	}
	wf, err := m.GetWorkflow(ctx, id)
	if err == nil {
		m.emitWorkflow(wf, eventlog.TypeWorkflowUpdated)
	}
	return nil
}

// Workflows may have been admitted while all global slots were occupied by
// other sessions or standalone tasks. Wake those queues when a slot is freed.
// The finishing workflow schedules its own dependents after recording its result.
func (m *Module) scheduleWaitingWorkflows(ctx context.Context, completedWorkflow string) {
	rows, err := m.store.Query(ctx, `SELECT id FROM workflows w WHERE status='running' AND id<>?
		AND EXISTS (SELECT 1 FROM tasks t WHERE t.workflow_id=w.id AND t.status IN ('pending','queued') AND t.waiting_reason='')
		ORDER BY created_at,rowid`, completedWorkflow)
	if err != nil {
		m.log.Warn("查询等待执行的工作流失败", "err", err)
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		m.log.Warn("读取等待执行的工作流失败", "err", err)
		return
	}
	for _, id := range ids {
		m.startReadyTasks(id)
	}
}

func (m *Module) startRetriedTask(task coretask.Task) {
	if task.WorkflowID != "" {
		m.startReadyTasks(task.WorkflowID)
		return
	}
	m.startAttempt(task.ID, task.Attempt)
}

func (m *Module) startReadyTasks(workflowID string) {
	m.wfMu.Lock()
	defer m.wfMu.Unlock()
	wf, err := m.GetWorkflow(context.Background(), workflowID)
	if err != nil || wf.Status != workflowRunning {
		return
	}
	tasks := wf.Tasks
	// A durable queued retry may have been accepted while its workflow was
	// paused. Only a queued generation with a live worker has reserved a slot.
	m.mu.Lock()
	live := make(map[string]int, len(m.active))
	for id, handle := range m.active {
		live[id] = handle.attempt
	}
	m.mu.Unlock()
	byID := make(map[string]coretask.Task, len(tasks))
	running := 0
	for _, task := range tasks {
		byID[task.ID] = task
		generation, reserved := live[task.ID]
		if task.Status == coretask.StatusRunning || task.Status == coretask.StatusQueued && reserved && generation == task.Attempt {
			running++
		}
	}
	var globalRunning int
	active, _ := json.Marshal(live)
	if err := m.store.QueryRow(context.Background(), `SELECT COUNT(*) FROM tasks WHERE status IN ('running','queued')
		AND (status='running' OR workflow_id='' OR EXISTS (
			SELECT 1 FROM json_each(?) worker WHERE worker.key=tasks.id AND worker.value=tasks.attempt
		))`, string(active)).Scan(&globalRunning); err != nil {
		m.log.Warn("读取任务并发数失败", "workflowId", workflowID, "err", err)
		return
	}
	workflowLimit := envPositiveInt("SIMO_WORKFLOW_CONCURRENCY", maxWorkflowConcurrency)
	globalLimit := envPositiveInt("SIMO_MAX_CONCURRENCY", maxWorkflowConcurrency)
	slots := workflowLimit - running
	if globalLimit-globalRunning < slots {
		slots = globalLimit - globalRunning
	}
	if slots < 0 {
		slots = 0
	}
	started := 0
	for _, task := range tasks {
		if slots <= 0 || started >= slots {
			break
		}
		generation, reserved := live[task.ID]
		if task.WaitingReason != "" || (task.Status != coretask.StatusPending &&
			(task.Status != coretask.StatusQueued || reserved && generation == task.Attempt)) {
			continue
		}
		ready := true
		for _, depID := range task.DependsOn {
			dep, ok := byID[depID]
			if !ok || dep.Status != coretask.StatusDone {
				ready = false
				break
			}
		}
		if !ready {
			continue
		}
		previousStatus := task.Status
		task.Status = coretask.StatusQueued
		task.UpdatedAt = time.Now().UnixMilli()
		var claimed int64
		ctx := context.Background()
		if err := m.store.Write(ctx, func(tx *sql.Tx) error {
			result, err := tx.ExecContext(ctx, `UPDATE tasks SET status='queued', updated_at=?
				WHERE id=? AND attempt=? AND status=? AND workflow_id=? AND waiting_reason=''
				AND EXISTS(SELECT 1 FROM workflows WHERE id=? AND status='running')`,
				task.UpdatedAt, task.ID, task.Attempt, previousStatus, workflowID, workflowID)
			if err != nil {
				return err
			}
			claimed, err = result.RowsAffected()
			return err
		}); err != nil || claimed == 0 {
			continue
		}
		if previousStatus == coretask.StatusPending {
			m.emit(context.Background(), eventlog.TypeTaskUpdated, m.taskEvent(context.Background(), task, "", ""))
		}
		if len(task.DependsOn) > 0 {
			m.startDependencyAttempt(task.ID, task.Attempt)
		} else {
			m.startAttempt(task.ID, task.Attempt)
		}
		started++
	}
	m.maybeFinishWorkflow(workflowID)
}

func (m *Module) maybeFinishWorkflow(workflowID string) {
	wf, err := m.GetWorkflow(context.Background(), workflowID)
	if err != nil || wf.Status != workflowRunning {
		return
	}
	tasks := wf.Tasks
	if len(tasks) == 0 {
		return
	}
	allTerminal := true
	failed := false
	done := 0
	for _, task := range tasks {
		switch task.Status {
		case coretask.StatusDone:
			done++
		case coretask.StatusFailed, coretask.StatusCancelled, coretask.StatusInterrupted, coretask.StatusBlocked:
			failed = failed || task.Status == coretask.StatusFailed || task.Status == coretask.StatusBlocked
		default:
			allTerminal = false
		}
	}
	if allTerminal {
		status := workflowDone
		summary := fmt.Sprintf("工作流完成：%d/%d 个任务成功", done, len(tasks))
		if failed {
			status = workflowFailed
			summary = fmt.Sprintf("工作流结束：%d/%d 个任务成功，存在失败", done, len(tasks))
		}
		if err := m.updateWorkflow(context.Background(), workflowID, status, summary); err != nil {
			return
		}
		if updated, err := m.GetWorkflow(context.Background(), workflowID); err == nil {
			m.emitWorkflow(updated, eventlog.TypeWorkflowDone)
			if status == workflowDone {
				m.reportWorkflowNotice(workflowID, "工作流已完成："+summary)
			} else {
				m.reportWorkflowNotice(workflowID, "工作流结束："+summary)
			}
		}
	}
}

func (m *Module) onWorkflowTaskFinished(task coretask.Task) {
	if task.WorkflowID == "" {
		return
	}
	switch task.Status {
	case coretask.StatusFailed, coretask.StatusCancelled, coretask.StatusInterrupted:
		ctx := context.Background()
		members, err := m.workflowTasks(ctx, task.WorkflowID)
		if err != nil {
			m.log.Error("读取受影响工作流任务失败", "workflowId", task.WorkflowID, "err", err)
			return
		}
		blocked := make([]coretask.Task, 0)
		err = m.store.Write(ctx, func(tx *sql.Tx) error {
			var current bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE id=? AND workflow_id=? AND attempt=? AND status=?)`,
				task.ID, task.WorkflowID, task.Attempt, task.Status).Scan(&current); err != nil || !current {
				return err
			}
			// Creation requires each dependency to precede its consumer. A single pass
			// propagates only through pending tasks successfully claimed in this write.
			unavailable := map[string]bool{task.ID: true}
			for _, member := range members {
				if member.Status != coretask.StatusPending {
					continue
				}
				for _, dep := range member.DependsOn {
					if !unavailable[dep] {
						continue
					}
					member.Status, member.Outcome = coretask.StatusBlocked, "blocked"
					member.Summary = "前置任务失败/取消，任务被阻塞"
					member.UpdatedAt = time.Now().UnixMilli()
					result, err := tx.ExecContext(ctx, `UPDATE tasks SET status=?, outcome=?, summary=?, updated_at=?
						WHERE id=? AND workflow_id=? AND attempt=? AND status='pending'`,
						member.Status, member.Outcome, member.Summary, member.UpdatedAt, member.ID, task.WorkflowID, member.Attempt)
					if err != nil {
						return err
					}
					count, err := result.RowsAffected()
					if err != nil {
						return err
					}
					if count == 1 {
						unavailable[member.ID] = true
						blocked = append(blocked, member)
					}
					break
				}
			}
			return nil
		})
		if err != nil {
			m.log.Error("工作流依赖状态保存失败", "workflowId", task.WorkflowID, "err", err)
			return
		}
		for _, member := range blocked {
			m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, member, "", ""))
		}
	}
	m.startReadyTasks(task.WorkflowID)
}

func (m *Module) reportWorkflowTask(task coretask.Task, status, summary string) {
	m.reportWorkflowTaskText(task, status, summary, "")
}

func (m *Module) reportWorkflowTaskText(task coretask.Task, status, summary, natural string) {
	m.publishWorkflowTaskReport(context.Background(), task, status, summary, natural)
}

func (m *Module) publishWorkflowTaskReport(ctx context.Context, task coretask.Task, status, summary, natural string) {
	if task.WorkflowID == "" {
		return
	}
	ctx = context.WithoutCancel(ctx)
	wf, err := m.GetWorkflow(ctx, task.WorkflowID)
	if err != nil {
		return
	}
	artifacts, _ := m.taskDeliverables(ctx, task.ID)
	var b strings.Builder
	if strings.TrimSpace(natural) != "" {
		b.WriteString(strings.TrimSpace(natural))
	} else {
		b.WriteString("【任务汇报】")
		b.WriteString(task.Title)
		b.WriteString("\n结论：")
		if strings.TrimSpace(summary) == "" {
			b.WriteString("任务已" + status)
		} else {
			b.WriteString(summary)
		}
	}
	if len(artifacts) > 0 {
		hasArtifact := false
		for _, artifact := range artifacts {
			if strings.Contains(b.String(), artifact.Name) {
				hasArtifact = true
				break
			}
		}
		if !hasArtifact {
			b.WriteString("\n系统产物：")
			for i, artifact := range artifacts {
				if i > 0 {
					b.WriteString("、")
				}
				b.WriteString(artifact.Name)
			}
		}
	}
	next := "工作流已完成"
	for _, candidate := range wf.Tasks {
		if candidate.ID == task.ID || candidate.Status == coretask.StatusDone {
			continue
		}
		if candidate.Status == coretask.StatusPending || candidate.Status == coretask.StatusQueued || candidate.Status == coretask.StatusRunning {
			next = candidate.Title
			break
		}
	}
	if !strings.Contains(b.String(), "下一任务") {
		b.WriteString("\n下一任务：")
		b.WriteString(next)
	}
	// A terminal notice already exists. Reuse its ID so the chat consumer can
	// deliver the workflow event without inserting a second message for the task.
	reportID := task.EndMessageID
	if reportID == "" {
		reportID = "msg-" + randomHex(8)
	}
	var current bool
	err = m.store.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tasks
		WHERE id=? AND attempt=? AND status=? AND waiting_reason=?)`,
		task.ID, task.Attempt, task.Status, task.WaitingReason).Scan(&current)
	if err != nil || !current {
		return
	}
	m.emit(ctx, eventlog.TypeTaskReport, map[string]any{
		"reportId": reportID, "taskId": task.ID, "workflowId": task.WorkflowID,
		"sessionId": task.SessionID, "title": task.Title, "status": status,
		"text": b.String(), "artifacts": artifacts,
	})
	m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, task, "", ""))
}

func (m *Module) retryWorkflowTask(task coretask.Task) {
	if task.WorkflowID == "" || task.Attempt >= 3 {
		return
	}
	task.Attempt++
	task.Status = coretask.StatusPending
	task.EndMessageID = ""
	task.Progress = 0
	task.Summary = "失败后自动重试"
	task.Phases = resetPhases(task.Phases)
	task.Steps = resetSteps(task.Steps)
	// 自动重试与手工重试口径一致：重跑整条任务，两维用量归零、上限沿用任务原有配置
	// （conv.go 的 resetBudgetUsage 注释）。不复位会把上一次 attempt 的步数计入本次，
	// 撞上 maxSteps 后按 DEC-40 停在 running + 资源等待，自动重试链永远走不到终态。
	m.resetBudgetUsage(&task, false)
	task.UpdatedAt = time.Now().UnixMilli()
	ctx := context.Background()
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		var eligible bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE id=? AND status='failed' AND attempt=?)`, task.ID, task.Attempt-1).Scan(&eligible); err != nil {
			return err
		}
		if !eligible {
			return errStateConflict("failed")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE task_steps SET status='pending',summary='',fail_reason='',started_at=0,finished_at=0 WHERE task_id=?`, task.ID); err != nil {
			return err
		}
		task.ReportMessageID = ""
		task.StartedAt, task.FinishedAt = 0, 0
		task.Outcome, task.FailReason = "", ""
		return saveTaskConvTx(ctx, tx, task)
	}); err != nil {
		return
	}
	m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, task, "", ""))
	m.startReadyTasks(task.WorkflowID)
}

func (m *Module) reportWorkflowNotice(workflowID, text string) {
	wf, err := m.GetWorkflow(context.Background(), workflowID)
	if err != nil {
		return
	}
	reportID := "msg-wf-" + randomHex(8)
	m.emit(context.Background(), eventlog.TypeTaskReport, map[string]any{
		"reportId": reportID, "taskId": "", "workflowId": wf.ID,
		"sessionId": wf.SessionID, "title": wf.Title, "status": wf.Status, "text": text,
	})
}

func (m *Module) emitWorkflow(wf coretask.Workflow, typ string) {
	payload := map[string]any{
		"id": wf.ID, "workflowId": wf.ID, "sessionId": wf.SessionID, "title": wf.Title,
		"status": wf.Status, "summary": wf.Summary, "tasks": wf.Tasks,
	}
	if raw, err := json.Marshal(payload); err == nil {
		_ = m.store.Write(context.Background(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(context.Background(), `INSERT INTO workflow_events(
				workflow_id, type, payload, created_at) VALUES (?, ?, ?, ?)`,
				wf.ID, typ, string(raw), time.Now().UnixMilli())
			return err
		})
	}
	m.emit(context.Background(), typ, payload)
}
