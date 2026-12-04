package tasks

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/core/module"
	coresession "simo/internal/core/session"
	"simo/internal/core/store"
	coretask "simo/internal/core/task"
	"simo/internal/platform/workspace"
)

const (
	// Mock 执行器时序：先 queued 3s，再分阶段推进 5s；保持 M2 no-interrupt 语义。
	mockExecutorStartDelay = 3 * time.Second
	mockExecutorDelay      = 5 * time.Second
)

var (
	ErrNotFound         = errors.New("任务不存在")
	ErrArtifactNotFound = errors.New("产物不存在")
	ErrInvalid          = errors.New("参数非法")
)

var _ coretask.Service = (*Module)(nil)
var _ module.Module = (*Module)(nil)

type attemptHandle struct {
	attempt int
	cancel  context.CancelFunc
	done    chan struct{}
}

type taskStorage interface {
	Write(context.Context, func(*sql.Tx) error) error
	Query(context.Context, string, ...any) (*sql.Rows, error)
	QueryRow(context.Context, string, ...any) *sql.Row
}

type taskEvents interface {
	Append(context.Context, string, any) (eventlog.Event, error)
}

type batchTaskEvents interface {
	AppendWith(context.Context, []eventlog.Entry, func(*sql.Tx) error) ([]eventlog.Event, error)
}

// Module 同时实现 core/module.Module 与 core/task.Service。
type Module struct {
	store   taskStorage
	events  taskEvents
	log     *slog.Logger
	sandbox *workspace.Policy

	StartDelay time.Duration
	RunDelay   time.Duration

	// 预算两维上限：New 时从 SIMO_TASK_MAX_STEPS / SIMO_TASK_MAX_TOKENS 读取，
	// 不再是写死的 8 步 / 12000 token；<=0 时按 parseBudget 的缺省窗口兜底。
	MaxSteps  int
	MaxTokens int

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	sessions coresession.Service

	mu     sync.Mutex
	active map[string]*attemptHandle

	// progressMu/lastProgress 记录每个任务最近一次发出的进度，用于只在进度变化时补发 task.progress。
	progressMu   sync.Mutex
	lastProgress map[string]int
	// startupQueued marks pre-existing queued attempts dispatched during Start. Their
	// state transition already has the single task.updated notification; the initial
	// progress value is not a later progress change and should not be double-published.
	startupQueued map[string]struct{}

	wfMu sync.Mutex
	// Keep concurrent creation or repair out of the filesystem rollback after a failed SQL commit.
	workspaceMu sync.Mutex

	executor coretask.Executor
}

// SetExecutor 注入真实任务执行器（chat 模块）；nil 时使用 Mock 执行器。
func (m *Module) SetExecutor(executor coretask.Executor) { m.executor = executor }

// New 创建 tasks 模块。
func New(st *store.Store, events *eventlog.Logger, logger *slog.Logger, sandbox *workspace.Policy) *Module {
	return &Module{
		store:         st,
		events:        events,
		log:           logger,
		sandbox:       sandbox,
		StartDelay:    mockExecutorStartDelay,
		RunDelay:      mockExecutorDelay,
		MaxSteps:      envBudgetInt("SIMO_TASK_MAX_STEPS", defaultBudgetSteps),
		MaxTokens:     envBudgetInt("SIMO_TASK_MAX_TOKENS", defaultBudgetTokens),
		active:        make(map[string]*attemptHandle),
		lastProgress:  make(map[string]int),
		startupQueued: make(map[string]struct{}),
	}
}

// envBudgetInt 读预算上限：缺省或非法时用 fallback，不对上限做封顶。
func envBudgetInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

// SetSessions 注入会话树端口（M6 跨会话 artifact 聚合）。
func (m *Module) SetSessions(sessions coresession.Service) { m.sessions = sessions }

// ID 实现 module.Module。
func (m *Module) ID() string { return "tasks" }

// DependsOn 实现 module.Module。
func (m *Module) DependsOn() []string { return nil }

// Migrations 实现 module.Module。
func (m *Module) Migrations() []module.Migration { return migrations() }

// Register 实现 module.Module。
func (m *Module) Register(mux *http.ServeMux) { m.registerHTTP(mux) }

// Start 实现 module.Module。
func (m *Module) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.ctx, m.cancel = context.WithCancel(ctx)
	m.recoverInterrupted()
	m.recoverWorkflows()
	m.scheduleQueued()
	m.startReminderLoop(m.ctx)
	m.log.Debug("module started", "module", m.ID())
	return nil
}

// scheduleQueued 把启动时遗留的独立 queued 任务交给执行器消费：恢复只认领状态，
// 不重写任务行，也不新建 attempt（attempt 沿用），因此重启本身不产生额外事件。
// 挂在 running workflow 下的 queued 任务由 recoverWorkflows 统一续跑，这里跳过，避免重复启动。
func (m *Module) scheduleQueued() {
	rows, err := m.store.Query(context.Background(), taskSelect+` WHERE (waiting_reason='' AND (status='queued' OR
        (status='pending' AND batch_id<>'' AND NOT EXISTS (SELECT 1 FROM task_deps WHERE task_id=tasks.id))))
        OR (waiting_reason='dependency' AND status IN ('pending','queued'))`)
	if err != nil {
		m.log.Warn("调度遗留 queued 任务失败", "err", err)
		return
	}
	tasks := make([]coretask.Task, 0, 4)
	for rows.Next() {
		task, scanErr := scanTask(rows)
		if scanErr != nil {
			_ = rows.Close()
			m.log.Warn("扫描遗留 queued 任务失败", "err", scanErr)
			return
		}
		tasks = append(tasks, task)
	}
	_ = rows.Close()
	for _, task := range tasks {
		if task.WorkflowID != "" {
			continue
		}
		if task.Status == coretask.StatusQueued {
			m.progressMu.Lock()
			m.startupQueued[task.ID] = struct{}{}
			m.progressMu.Unlock()
		}
		m.afterCreate(context.Background(), task)
	}
	if len(tasks) > 0 {
		m.log.Info("已调度遗留 queued 任务", "count", len(tasks))
	}
}

// emitStartProgress avoids pairing the first post-restart queued→running update
// with an unchanged startup progress notification. Subsequent real progress
// changes continue through emitProgress normally.
func (m *Module) emitStartProgress(ctx context.Context, task coretask.Task) {
	entry := m.startProgressEntry(task)
	if entry != nil {
		m.emit(ctx, entry.Type, entry.Payload)
	}
}

func (m *Module) startProgressEntry(task coretask.Task) *eventlog.Entry {
	m.progressMu.Lock()
	if _, recovered := m.startupQueued[task.ID]; recovered {
		delete(m.startupQueued, task.ID)
		m.lastProgress[task.ID] = task.Progress
		m.progressMu.Unlock()
		return nil
	}
	prev, seen := m.lastProgress[task.ID]
	if seen && prev == task.Progress {
		m.progressMu.Unlock()
		return nil
	}
	m.lastProgress[task.ID] = task.Progress
	m.progressMu.Unlock()
	return &eventlog.Entry{Type: eventlog.TypeTaskProgress, Payload: map[string]any{
		"id": task.ID, "taskId": task.ID, "sessionId": task.SessionID,
		"progress": task.Progress, "updatedAtMs": task.UpdatedAt,
	}}
}

func (m *Module) emitTaskStartEvents(ctx context.Context, task coretask.Task, step *ConvStep) bool {
	entries := []eventlog.Entry{{Type: eventlog.TypeTaskUpdated, Payload: m.taskEvent(ctx, task, "", "")}}
	if progress := m.startProgressEntry(task); progress != nil {
		entries = append(entries, *progress)
	}
	if step != nil {
		entries = append(entries, taskStepEventEntry(task, *step))
	}
	if batched, ok := m.events.(batchTaskEvents); ok {
		if _, err := batched.AppendWith(ctx, entries, nil); err != nil {
			m.log.Error("写任务启动事件失败", "err", err)
			return false
		}
		return true
	}
	for _, entry := range entries {
		if _, err := m.events.Append(ctx, entry.Type, entry.Payload); err != nil {
			m.log.Error("写任务启动事件失败", "err", err, "type", entry.Type)
			return false
		}
	}
	return true
}

// recoverInterrupted 处理上次进程遗留的 running/queued：不能永久卡 running。
// 统一标记 interrupted，保留已完成阶段；用户可用 retry 新建 attempt。
func (m *Module) recoverInterrupted() {
	rows, err := m.store.Query(context.Background(), taskSelect+` WHERE status IN ('running','queued')`)
	if err != nil {
		m.log.Warn("恢复中断任务查询失败", "err", err)
		return
	}
	tasks := make([]coretask.Task, 0, 4)
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			_ = rows.Close()
			m.log.Warn("扫描中断任务失败", "err", err)
			return
		}
		tasks = append(tasks, task)
	}
	_ = rows.Close()
	for _, task := range tasks {
		if task.WaitingReason != "" {
			continue
		}
		if task.Status == coretask.StatusQueued {
			continue
		}
		unknownEffects := m.hasUnknownTaskEffect(task)
		ctx := context.Background()
		recoverable := false
		if !unknownEffects {
			if m.executor == nil {
				recoverable = m.hasTaskCheckpoint(task)
			} else if approvals, ok := m.executor.(interface {
				CanResumeToolConfirmation(context.Context, coretask.Task) (bool, error)
			}); ok {
				var err error
				recoverable, err = approvals.CanResumeToolConfirmation(ctx, task)
				if err != nil {
					m.log.Warn("无法确认审批续跑状态", "taskId", task.ID, "err", err)
				}
			}
		}
		if recoverable {
			task.Status = coretask.StatusQueued
			task.Outcome = ""
			task.Summary = "服务重启，已从中断点继续"
			task.UpdatedAt = time.Now().UnixMilli()
			if !m.saveAndEmit(context.Background(), task, "", "") {
				continue
			}
			m.insertTaskCheckpoint(task, "recovery")
			m.insertRecoveryAction("task", task.ID, "recovered", `{"reason":"checkpoint resume"}`)
			continue
		}
		if unknownEffects {
			task.Status = coretask.StatusBlocked
			task.Outcome = "waiting_person"
			task.Summary = "上次工具副作用结果未知，需要人工确认后再重试"
			task.UpdatedAt = time.Now().UnixMilli()
			if !m.saveAndEmit(context.Background(), task, "", "") {
				continue
			}
			m.insertRecoveryAction("task", task.ID, "marked_blocked", `{"reason":"unknown tool effect"}`)
			if task.WorkflowID != "" {
				m.reportWorkflowTask(task, coretask.StatusBlocked, "上次执行结果未知，已暂停等待人工确认")
			}
			continue
		}
		task.Status = coretask.StatusInterrupted
		task.Outcome = "interrupted"
		task.Summary = "服务重启，任务中断；可用 retry 新 attempt"
		for i := range task.Phases {
			if task.Phases[i].Status == "running" {
				task.Phases[i].Status = "pending"
			}
		}
		for i := range task.Steps {
			if task.Steps[i].Status == "running" {
				task.Steps[i].Status = "pending"
			}
		}
		task.UpdatedAt = time.Now().UnixMilli()
		// The detail page reads the normalized steps, whereas older clients read
		// the task row. Publish both together when the attempt loses its executor.
		if err := m.store.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `UPDATE task_steps SET status='pending',started_at=0,finished_at=0 WHERE task_id=? AND status='running'`, task.ID); err != nil {
				return err
			}
			return saveTaskConvTx(ctx, tx, task)
		}); err != nil {
			m.log.Error("恢复任务状态失败", "taskId", task.ID, "err", err)
			continue
		}
		m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, task, "", ""))
		m.emitProgress(ctx, task)
		m.insertRecoveryAction("task", task.ID, "marked_interrupted", `{"reason":"execution cannot be resumed"}`)
		if task.WorkflowID != "" {
			m.reportWorkflowTask(task, coretask.StatusInterrupted, "服务重启，任务已中断")
		}
	}
	if len(tasks) > 0 {
		m.log.Info("已恢复中断任务", "count", len(tasks))
	}
}

func (m *Module) recoverWorkflows() {
	rows, err := m.store.Query(context.Background(), `SELECT id FROM workflows WHERE status = 'running'`)
	if err != nil {
		return
	}
	ids := make([]string, 0, 4)
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	_ = rows.Close()
	resume := make([]string, 0, 4)
	for _, id := range ids {
		tasks, err := m.workflowTasks(context.Background(), id)
		if err != nil {
			continue
		}
		hasQueued, hasBlocked := false, false
		for _, task := range tasks {
			switch task.Status {
			case coretask.StatusQueued:
				hasQueued = true
			case coretask.StatusBlocked:
				hasBlocked = true
			}
		}
		if hasQueued && !hasBlocked {
			m.insertRecoveryAction("workflow", id, "resumed", `{"reason":"checkpoint resume"}`)
			m.reportWorkflowNotice(id, "服务重启，已从中断点继续；已完成任务不会重跑。")
			resume = append(resume, id)
			continue
		}
		summary := "服务重启，工作流已暂停"
		notice := "服务重启，工作流已暂停；已完成任务保留，可恢复继续。"
		action, detail := "marked_interrupted", `{"reason":"no resumable task"}`
		if hasBlocked {
			summary = "存在结果未知的副作用，已暂停等待人工确认"
			notice = "服务重启后发现结果未知的工具副作用，工作流已暂停，请确认后重试。"
			action, detail = "marked_blocked", `{"reason":"unknown tool effect"}`
		}
		if err := m.updateWorkflow(context.Background(), id, workflowPaused, summary); err != nil {
			continue
		}
		m.reportWorkflowNotice(id, notice)
		m.insertRecoveryAction("workflow", id, action, detail)
	}
	if len(resume) > 0 {
		m.wg.Add(1)
		go func(ctx context.Context, ids []string) {
			defer m.wg.Done()
			select {
			case <-ctx.Done():
				return
			case <-time.After(600 * time.Millisecond):
			}
			for _, id := range ids {
				m.startReadyTasks(id)
			}
		}(m.ctx, resume)
	}
}

// Stop 取消执行器并等待退出。
func (m *Module) Stop(ctx context.Context) error {
	if m.cancel != nil {
		m.cancel()
	}
	m.mu.Lock()
	for _, handle := range m.active {
		handle.cancel()
	}
	m.mu.Unlock()
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		m.log.Debug("module stopped", "module", m.ID())
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Create 实现 core/task.Service：落库 + 发 task.created + 异步分阶段执行。
func (m *Module) Create(ctx context.Context, input coretask.NewTask) (coretask.Task, error) {
	if strings.TrimSpace(input.SessionID) == "" {
		return coretask.Task{}, fmt.Errorf("任务缺少 sessionId")
	}
	title := strings.TrimSpace(input.Title)
	if title == "" {
		title = "未命名任务"
	}
	kind := strings.TrimSpace(input.Kind)
	if kind == "" {
		kind = "mock"
	}
	now := time.Now().UnixMilli()
	task := coretask.Task{
		ID:        "task-" + randomHex(8),
		SessionID: input.SessionID,
		Title:     title,
		Kind:      kind,
		Status:    coretask.StatusQueued,
		Payload:   input.Payload,
		Phases:    defaultPhases(),
		Steps:     defaultSteps(),
		Progress:  0,
		Attempt:   1,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := m.createTasksWithDirs(ctx, func(tx *sql.Tx) ([]coretask.Task, error) {
		return []coretask.Task{task}, insertTaskAndSteps(ctx, tx, task)
	}); err != nil {
		return coretask.Task{}, fmt.Errorf("创建任务失败: %w", err)
	}
	task.ExecutorAgentID = m.taskExecutor(ctx, task)
	m.emit(ctx, eventlog.TypeTaskCreated, m.taskEvent(ctx, task, "", ""))
	// 立即补一条 queued 的 task.updated，保证前端/WSE 在 task.created 后能拿到 phases/progress。
	m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, task, "", ""))
	m.emitProgress(ctx, task)
	m.startAttempt(task.ID, task.Attempt)
	return task, nil
}

// List 实现 core/task.Service。
func (m *Module) List(ctx context.Context, sessionID string) ([]coretask.Task, error) {
	query := taskSelect
	args := []any{}
	if strings.TrimSpace(sessionID) != "" {
		query += ` WHERE session_id = ?`
		args = append(args, sessionID)
	}
	query += ` ORDER BY created_at ASC, id ASC`
	rows, err := m.store.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询任务失败: %w", err)
	}
	defer rows.Close()
	out := make([]coretask.Task, 0, 8)
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, task)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	_ = rows.Close()
	m.assignTaskExecutors(ctx, out)
	return out, nil
}

// Get 返回任务详情（含 artifacts）。
func (m *Module) Get(ctx context.Context, id string) (coretask.Task, error) {
	task, err := m.getTask(ctx, id)
	if err != nil {
		return coretask.Task{}, err
	}
	artifacts, err := m.ListArtifacts(ctx, id)
	if err != nil {
		return coretask.Task{}, err
	}
	task.Artifacts = artifacts
	task.ExecutorAgentID = m.taskExecutor(ctx, task)
	return task, nil
}

func (m *Module) getTask(ctx context.Context, id string) (coretask.Task, error) {
	row := m.store.QueryRow(ctx, taskSelect+` WHERE id = ?`, id)
	task, err := scanTask(row)
	if err == sql.ErrNoRows {
		return coretask.Task{}, ErrNotFound
	}
	if err != nil {
		return coretask.Task{}, fmt.Errorf("查询任务失败: %w", err)
	}
	return task, nil
}

// Cancel 停止推进并保留已完成阶段/步骤。
func (m *Module) Cancel(ctx context.Context, id string) (coretask.Task, error) {
	task, err := m.getTask(ctx, id)
	if err != nil {
		return coretask.Task{}, err
	}
	if task.Status == coretask.StatusDone || task.Status == coretask.StatusFailed ||
		task.Status == coretask.StatusCancelled || task.Status == coretask.StatusInterrupted {
		task.ExecutorAgentID = m.taskExecutor(ctx, task)
		return task, nil
	}
	m.stopAttemptWithin(id, task.Attempt, time.Now().Add(5*time.Second))
	task, changed, err := m.stopTaskState(ctx, id, task.Attempt, coretask.StatusCancelled, "已取消，保留已完成阶段")
	if err == nil && changed && task.WorkflowID != "" {
		m.reportWorkflowTask(task, coretask.StatusCancelled, task.Summary)
		m.onWorkflowTaskFinished(task)
	}
	if err == nil {
		task.ExecutorAgentID = m.taskExecutor(ctx, task)
	}
	return task, err
}

// Retry 新建 attempt：重置 phases/steps/progress，task id 不变，artifacts 保留。
// 状态白名单与 RetryConv 共用 retryableStatus：进行中或已成功返回 409 task_state_conflict。
func (m *Module) Retry(ctx context.Context, id string) (coretask.Task, error) {
	task, err := m.getTask(ctx, id)
	if err != nil {
		return coretask.Task{}, err
	}
	if !retryableStatus(task.Status) {
		return coretask.Task{}, errStateConflict(task.Status)
	}
	m.stopAttemptWithin(id, task.Attempt, time.Now().Add(5*time.Second))
	task, _, err = m.requeueAttempt(ctx, id, task.Attempt)
	if err != nil {
		return coretask.Task{}, err
	}
	m.startRetriedTask(task)
	task, err = m.getTask(ctx, id)
	if err == nil {
		task.ExecutorAgentID = m.taskExecutor(ctx, task)
	}
	return task, err
}

func (m *Module) startAttempt(id string, attempt int) {
	m.startAttemptWithDelay(id, attempt, m.StartDelay)
}

// startDependencyAttempt dispatches work as soon as its dependency is satisfied.
// The normal executor start delay remains in place for newly admitted work.
func (m *Module) startDependencyAttempt(id string, attempt int) {
	m.startAttemptWithDelay(id, attempt, 0)
}

func (m *Module) startAttemptWithDelay(id string, attempt int, delay time.Duration) {
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	attemptCtx, cancel := context.WithCancel(ctx)
	handle := &attemptHandle{attempt: attempt, cancel: cancel, done: make(chan struct{})}
	m.mu.Lock()
	if previous := m.active[id]; previous != nil {
		if previous.attempt > attempt {
			m.mu.Unlock()
			cancel()
			return
		}
		previous.cancel()
	}
	m.active[id] = handle
	m.mu.Unlock()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer close(handle.done)
		defer func() {
			m.mu.Lock()
			if m.active[id] == handle {
				delete(m.active, id)
			}
			m.mu.Unlock()
		}()
		m.runAttemptWithDelay(attemptCtx, id, attempt, delay)
	}()
}

func (m *Module) runAttempt(ctx context.Context, id string, attempt int) {
	m.runAttemptWithDelay(ctx, id, attempt, m.StartDelay)
}

func (m *Module) runAttemptWithDelay(ctx context.Context, id string, attempt int, delay time.Duration) {
	if m.executor != nil {
		m.runRealAttemptWithDelay(ctx, id, attempt, delay)
		return
	}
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
	if err != nil || task.Attempt != attempt || isTerminalStatus(task.Status) || task.WaitingReason != "" {
		return
	}
	if !m.beginTaskNotice(ctx, &task, 2) {
		return
	}
	m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, task, "", ""))
	m.emitStartProgress(ctx, task)
	m.insertTaskCheckpoint(task, "dispatch")

	steps := len(task.Steps)
	stepDelay := time.Duration(0)
	if steps > 0 {
		stepDelay = m.RunDelay / time.Duration(steps)
	}
	budget := m.budgetFor(task)
	maxSteps := budgetInt(budget, "maxSteps", m.MaxSteps)
	// Mock 执行器没有 token 计费，只按步数记账（token 维度由真实执行器 runRealAttempt 记账）；
	// 触顶按 DEC-40 停在当前步：status 保持 running、waitingReason=resource、outcome=budget_exceeded。
	for i := range task.Steps {
		if ctx.Err() != nil {
			return
		}
		step := &task.Steps[i]
		// 恢复续跑：已完成的步骤不重跑。
		if step.Status == "done" {
			continue
		}
		if budgetInt(m.budgetFor(task), "usedSteps", 0) >= maxSteps {
			// 预算触顶：不落 blocked、不结束任务，等用户「恢复」后从下一步继续。
			task.Status = coretask.StatusRunning
			task.WaitingReason = WaitingResource
			task.WaitingSince = time.Now().UnixMilli()
			task.Outcome = "budget_exceeded"
			task.Summary = fmt.Sprintf("任务超出步数预算（%d 步）", maxSteps)
			task.UpdatedAt = time.Now().UnixMilli()
			if m.saveExecution(ctx, &task, 0, nil, false) {
				m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, task, "", ""))
			}
			return
		}
		step.Status = "running"
		markPhase(task.Phases, step.PhaseID, "running")
		task.UpdatedAt = time.Now().UnixMilli()
		if !m.saveExecution(ctx, &task, i+1, nil, false) {
			return
		}
		m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, task, step.PhaseID, step.ID))
		m.emitProgress(ctx, task)
		select {
		case <-time.After(stepDelay):
		case <-ctx.Done():
			return
		}
		step.Status = "done"
		if phaseStepsDone(task.Steps, step.PhaseID) {
			markPhase(task.Phases, step.PhaseID, "done")
		}
		task.Progress = 2 + int(float64(i+1)/float64(maxInt(steps, 1))*95)
		if task.Progress > 99 {
			task.Progress = 99
		}
		m.recordBudgetUsage(&task, 1, 0)
		task.UpdatedAt = time.Now().UnixMilli()
		if !m.saveExecution(ctx, &task, i+1, nil, false) {
			return
		}
		m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, task, step.PhaseID, step.ID))
		m.emitProgress(ctx, task)

	}

	if strings.Contains(strings.ToLower(task.Title), "mock:fail") {
		task.Status = coretask.StatusFailed
		task.Outcome = "failed"
		task.UpdatedAt = time.Now().UnixMilli()
		retrying := task.WorkflowID != "" && task.Attempt <= 2
		if retrying {
			task.Summary = "Mock 执行器模拟失败（将自动重试）"
		} else {
			task.Summary = "Mock 执行器模拟失败"
		}
		task.FailReason = truncateFailReason(fmt.Sprintf("执行器异常: %s（第 %d 次尝试）", task.Summary, task.Attempt))
		task.FinishedAt = task.UpdatedAt
		if !m.saveExecution(ctx, &task, 0, nil, !retrying) {
			return
		}
		m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, task, "", ""))
		if task.WorkflowID != "" {
			m.reportWorkflowTask(task, coretask.StatusFailed, task.Summary)
			if retrying {
				m.retryWorkflowTask(task)
			} else {
				m.onWorkflowTaskFinished(task)
			}
		}
		return
	}
	task.Status = coretask.StatusDone
	task.Progress = 100
	task.Outcome = "success"
	task.FailReason = ""
	task.Summary = "Mock 执行器完成：" + task.Title
	for i := range task.Phases {
		task.Phases[i].Status = "done"
	}
	task.UpdatedAt = time.Now().UnixMilli()
	task.FinishedAt = task.UpdatedAt
	if !m.saveExecution(ctx, &task, 0, &task.Summary, true) {
		return
	}
	m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, task, "", ""))
	m.emitProgress(ctx, task)
	m.notifyDependents(ctx, task.ID)
	m.retriggerEach(ctx, task)
	if task.WorkflowID != "" {
		m.reportWorkflowTask(task, coretask.StatusDone, task.Summary)
		m.onWorkflowTaskFinished(task)
	}
}

func (m *Module) saveAndEmit(ctx context.Context, task coretask.Task, phaseID, stepID string) bool {
	if err := m.saveTask(ctx, task); err != nil {
		m.log.Error("保存任务失败", "err", err, "taskId", task.ID)
		return false
	}
	m.emit(ctx, eventlog.TypeTaskUpdated, m.taskEvent(ctx, task, phaseID, stepID))
	m.emitProgress(ctx, task)
	if task.Status == coretask.StatusDone {
		m.finalizeTask(ctx, &task)
		m.notifyDependents(ctx, task.ID)
		m.retriggerEach(ctx, task)
	}
	return true
}

func (m *Module) saveTask(ctx context.Context, task coretask.Task) error {
	return m.store.Write(ctx, func(tx *sql.Tx) error {
		return saveTaskConvTx(ctx, tx, task)
	})
}

// saveTaskTx 允许调用方把任务写入并入自己的事务（批量创建）。
func saveTaskConvTx(ctx context.Context, tx *sql.Tx, task coretask.Task) error {
	phases, _ := json.Marshal(task.Phases)
	steps, _ := json.Marshal(task.Steps)
	depends, _ := json.Marshal(task.DependsOn)
	inputs, _ := json.Marshal(task.Inputs)
	constraints, _ := json.Marshal(task.Constraints)
	_, err := tx.ExecContext(ctx, `INSERT INTO tasks(
			id, session_id, title, kind, status, payload, phases, steps, progress,
			summary, outcome, attempt, workflow_id, depends_on_json, order_index, report_message_id,
			end_message_id,
			budget_json, created_at, updated_at,
			mode, batch_id, goal, inputs_json, constraints_json, context_json,
			waiting_reason, waiting_since, started_at, finished_at, fail_reason,
			deadline_at, deadline_reminded_at, trigger_count, complexity)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
				?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				title=excluded.title, status=excluded.status, phases=excluded.phases,
				steps=excluded.steps, progress=excluded.progress, summary=excluded.summary,
				outcome=excluded.outcome, attempt=excluded.attempt,
				workflow_id=excluded.workflow_id, depends_on_json=excluded.depends_on_json,
				order_index=excluded.order_index, report_message_id=excluded.report_message_id,
				end_message_id=excluded.end_message_id,
				budget_json=excluded.budget_json, updated_at=excluded.updated_at,
				mode=excluded.mode, batch_id=excluded.batch_id, goal=excluded.goal,
				inputs_json=excluded.inputs_json, constraints_json=excluded.constraints_json,
				context_json=excluded.context_json, waiting_reason=excluded.waiting_reason,
				waiting_since=excluded.waiting_since, started_at=excluded.started_at,
				finished_at=excluded.finished_at, fail_reason=excluded.fail_reason,
				deadline_at=excluded.deadline_at, deadline_reminded_at=excluded.deadline_reminded_at,
				trigger_count=excluded.trigger_count, complexity=excluded.complexity`,
		task.ID, task.SessionID, task.Title, task.Kind, task.Status, task.Payload,
		string(phases), string(steps), task.Progress, task.Summary, task.Outcome,
		task.Attempt, task.WorkflowID, string(depends), task.OrderIndex, task.ReportMessageID,
		task.EndMessageID,
		task.BudgetJSON, task.CreatedAt, task.UpdatedAt,
		firstNonEmptyValue(task.Mode, "plan"), task.BatchID, task.Goal,
		string(inputs), string(constraints), firstNonEmptyValue(task.ContextJSON, "{}"),
		task.WaitingReason, task.WaitingSince, task.StartedAt, task.FinishedAt, task.FailReason,
		task.DeadlineAt, task.DeadlineRemindedAt, task.TriggerCount, task.Complexity)
	return err
}

func firstNonEmptyValue(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func (m *Module) emit(ctx context.Context, typ string, payload any) {
	if _, err := m.events.Append(ctx, typ, payload); err != nil {
		m.log.Error("写任务事件失败", "err", err, "type", typ)
	}
}

// emitProgress 在任务进度变化时补发一条独立的 task.progress，字段与六类任务事件同构：
// id 为任务 id，eventId 由事件信封给出，另带 taskId/progress/updatedAtMs。
// 进度没变时不重复发，避免与 task.updated 同频刷屏。
func (m *Module) emitProgress(ctx context.Context, task coretask.Task) {
	entry := m.progressEventEntry(task)
	if entry != nil {
		m.emit(ctx, entry.Type, entry.Payload)
	}
}

func (m *Module) progressEventEntry(task coretask.Task) *eventlog.Entry {
	m.progressMu.Lock()
	prev, seen := m.lastProgress[task.ID]
	if seen && prev == task.Progress {
		m.progressMu.Unlock()
		return nil
	}
	m.lastProgress[task.ID] = task.Progress
	m.progressMu.Unlock()
	return &eventlog.Entry{Type: eventlog.TypeTaskProgress, Payload: map[string]any{
		"id":          task.ID,
		"taskId":      task.ID,
		"sessionId":   task.SessionID,
		"progress":    task.Progress,
		"updatedAtMs": task.UpdatedAt,
	}}
}

// emitTaskCompletionTail persists the full terminal projection in one batch.
// Dependency release is committed first by the caller; these step/task/progress
// events then retain their original order without serializing three separate
// SQLite flushes ahead of another eligible task.
func (m *Module) emitTaskCompletionTail(ctx context.Context, task coretask.Task, steps []ConvStep) {
	entries := make([]eventlog.Entry, 0, len(steps)+2)
	for _, step := range steps {
		entries = append(entries, taskStepEventEntry(task, step))
	}
	entries = append(entries, eventlog.Entry{Type: eventlog.TypeTaskUpdated, Payload: m.taskEvent(ctx, task, "", "")})
	if progress := m.progressEventEntry(task); progress != nil {
		entries = append(entries, *progress)
	}
	if len(entries) == 0 {
		return
	}
	if batched, ok := m.events.(batchTaskEvents); ok {
		persisted, err := batched.AppendWith(ctx, entries, nil)
		if err == nil || persisted != nil {
			if err != nil {
				m.log.Error("写任务完成投影事件失败", "err", err, "taskId", task.ID)
			}
			return
		}
		m.log.Error("批量写任务完成投影事件失败，将逐条补写", "err", err, "taskId", task.ID)
	}
	for _, entry := range entries {
		m.emit(ctx, entry.Type, entry.Payload)
	}
}

func (m *Module) taskEvent(ctx context.Context, task coretask.Task, phaseID, stepID string) map[string]any {
	executor, err := m.resolveTaskExecutor(ctx, task)
	task.ExecutorAgentID = executor
	payload := taskEvent(task, phaseID, stepID)
	if err != nil {
		delete(payload, "executorAgentId")
	}
	return payload
}

func taskEvent(task coretask.Task, phaseID, stepID string) map[string]any {
	payload := map[string]any{
		"id": task.ID, "sessionId": task.SessionID, "title": task.Title, "status": task.Status,
		"attempt": task.Attempt, "progress": task.Progress,
		"updatedAtMs": task.UpdatedAt,
		"phases":      task.Phases, "steps": task.Steps,
		"summary": task.Summary, "outcome": task.Outcome,
		"workflowId": task.WorkflowID, "dependsOn": task.DependsOn,
		"orderIndex": task.OrderIndex, "reportMessageId": task.ReportMessageID,
		"endMessageId":    task.EndMessageID,
		"executorAgentId": firstNonEmptyWorkflow(task.ExecutorAgentID, configuredExecutorAgentID()),
		"stateReason":     task.StateReason,
		"displayStatus":   displayStatus(task.Status),
		"mode":            firstNonEmptyValue(task.Mode, "plan"),
		"batchId":         task.BatchID,
		"goal":            task.Goal,
		"waitingReason":   task.WaitingReason,
		"waitingSince":    task.WaitingSince,
		"failReason":      task.FailReason,
		"deadlineAt":      task.DeadlineAt,
		"startedAt":       task.StartedAt,
		"finishedAt":      task.FinishedAt,
		"triggerCount":    task.TriggerCount,
		"complexity":      task.Complexity,
	}
	if phaseID != "" {
		payload["phase"] = phaseID
	}
	if stepID != "" {
		payload["step"] = stepID
	}
	return payload
}

// ---- 默认阶段 ----

func defaultPhases() []coretask.Phase {
	return []coretask.Phase{
		{ID: "plan", Title: "规划", Status: "pending"},
		{ID: "execute", Title: "执行", Status: "pending"},
		{ID: "verify", Title: "验收", Status: "pending"},
	}
}

// defaultSteps 返回默认三步。id 与 plan 分支同用 step-<hex> 生成：
// task_steps.id 是主键，写死 id 会让同一隔离库的第二个 execute 任务插入冲突。
// 一次调用内生成一次，落库后同一任务复用同一批 id；跨任务不重复。
func defaultSteps() []coretask.Step {
	return []coretask.Step{
		{ID: "step-" + randomHex(8), PhaseID: "plan", Title: "收集信息", Status: "pending"},
		{ID: "step-" + randomHex(8), PhaseID: "execute", Title: "产出草稿", Status: "pending"},
		{ID: "step-" + randomHex(8), PhaseID: "verify", Title: "整理结果", Status: "pending"},
	}
}

func resetPhases(phases []coretask.Phase) []coretask.Phase {
	if len(phases) == 0 {
		return defaultPhases()
	}
	out := append([]coretask.Phase(nil), phases...)
	for i := range out {
		out[i].Status = "pending"
	}
	return out
}

func resetSteps(steps []coretask.Step) []coretask.Step {
	if len(steps) == 0 {
		return defaultSteps()
	}
	out := append([]coretask.Step(nil), steps...)
	for i := range out {
		out[i].Status = "pending"
	}
	return out
}

func markPhase(phases []coretask.Phase, id, status string) {
	for i := range phases {
		if phases[i].ID == id {
			phases[i].Status = status
			return
		}
	}
}

func phaseStepsDone(steps []coretask.Step, phaseID string) bool {
	found := false
	for _, step := range steps {
		if step.PhaseID != phaseID {
			continue
		}
		found = true
		if step.Status != "done" {
			return false
		}
	}
	return found
}

// ---- 查询辅助 ----

const taskSelect = `SELECT id, session_id, title, kind, status, payload, phases, steps,
	progress, summary, outcome, attempt, workflow_id, depends_on_json, order_index, report_message_id,
	end_message_id,
	budget_json, created_at, updated_at,
	mode, batch_id, goal, inputs_json, constraints_json, context_json,
	waiting_reason, waiting_since, started_at, finished_at, fail_reason,
	deadline_at, deadline_reminded_at, trigger_count, complexity, executor_agent_id FROM tasks`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanTask(row rowScanner) (coretask.Task, error) {
	var task coretask.Task
	var phasesJSON, stepsJSON, dependsJSON string
	var inputsJSON, constraintsJSON, contextJSON string
	if err := row.Scan(&task.ID, &task.SessionID, &task.Title, &task.Kind, &task.Status,
		&task.Payload, &phasesJSON, &stepsJSON, &task.Progress, &task.Summary,
		&task.Outcome, &task.Attempt, &task.WorkflowID, &dependsJSON, &task.OrderIndex,
		&task.ReportMessageID, &task.EndMessageID, &task.BudgetJSON, &task.CreatedAt, &task.UpdatedAt,
		&task.Mode, &task.BatchID, &task.Goal, &inputsJSON, &constraintsJSON, &contextJSON,
		&task.WaitingReason, &task.WaitingSince, &task.StartedAt, &task.FinishedAt, &task.FailReason,
		&task.DeadlineAt, &task.DeadlineRemindedAt, &task.TriggerCount, &task.Complexity, &task.ExecutorAgentID); err != nil {
		return coretask.Task{}, err
	}
	_ = json.Unmarshal([]byte(phasesJSON), &task.Phases)
	_ = json.Unmarshal([]byte(stepsJSON), &task.Steps)
	_ = json.Unmarshal([]byte(dependsJSON), &task.DependsOn)
	_ = json.Unmarshal([]byte(inputsJSON), &task.Inputs)
	_ = json.Unmarshal([]byte(constraintsJSON), &task.Constraints)
	task.ContextJSON = contextJSON
	if task.Phases == nil {
		task.Phases = []coretask.Phase{}
	}
	if task.Steps == nil {
		task.Steps = []coretask.Step{}
	}
	if task.DependsOn == nil {
		task.DependsOn = []string{}
	}
	if task.Inputs == nil {
		task.Inputs = []string{}
	}
	if task.Constraints == nil {
		task.Constraints = []string{}
	}
	return task, nil
}

// ---- 产物 ----

func (m *Module) writeArtifactReportTx(ctx context.Context, tx *sql.Tx, task coretask.Task, report string) (func(bool), error) {
	if m.sandbox == nil || strings.TrimSpace(m.sandbox.Artifacts) == "" {
		return nil, nil
	}
	segments, err := m.sessionSegmentsTx(ctx, tx, task.SessionID)
	if err != nil {
		return nil, err
	}
	dir, err := m.sandbox.TaskArtifactDir(segments, task.ID, "_internal")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(report) == "" {
		report = task.Summary
	}
	content := fmt.Sprintf("# %s\n\n- 状态：%s\n- 进度：%d%%\n- 尝试：%d\n\n%s\n",
		task.Title, task.Status, task.Progress, task.Attempt, report)
	artifact := coretask.Artifact{
		ID:           "art-" + randomHex(8),
		TaskID:       task.ID,
		Name:         "report-attempt-" + strconv.Itoa(task.Attempt) + ".md",
		Mime:         "text/markdown",
		Size:         int64(len(content)),
		CreatedAt:    time.Now().UnixMilli(),
		DeliveryKind: coretask.ArtifactDeliveryKindInternal,
		StorageScope: coretask.ArtifactStorageArtifacts,
	}
	storedName := artifact.ID + ".md"
	_, err = tx.ExecContext(ctx, `INSERT INTO task_artifacts(
			id, task_id, name, rel_path, mime, size, created_at, delivery_kind, storage_scope)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		artifact.ID, artifact.TaskID, artifact.Name, filepath.ToSlash(filepath.Join(dir, storedName)),
		artifact.Mime, artifact.Size, artifact.CreatedAt, artifact.DeliveryKind, artifact.StorageScope)
	if err != nil {
		return nil, err
	}
	root, err := workspace.OpenStorageDir(m.sandbox.Artifacts, dir, true)
	if err != nil {
		return nil, err
	}
	file, err := root.OpenFile(storedName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		root.Close()
		return nil, err
	}
	// A report is visible only through its committed row. The id-based name
	// lets a retry write safely even if an interrupted attempt left old bytes.
	finish := func(committed bool) {
		defer root.Close()
		if !committed {
			if err := root.Remove(storedName); err != nil && !errors.Is(err, os.ErrNotExist) {
				m.log.Error("清理未提交的任务报告失败", "artifactId", artifact.ID, "err", err)
			}
		}
	}
	_, writeErr := file.WriteString(content)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		finish(false)
		return nil, err
	}
	return finish, nil
}

func (m *Module) ListArtifacts(ctx context.Context, taskID string) ([]coretask.Artifact, error) {
	query := `SELECT id, task_id, name, mime, size, created_at, delivery_kind, storage_scope, workspace_rel_path FROM task_artifacts`
	args := []any{}
	if strings.TrimSpace(taskID) != "" {
		query += ` WHERE task_id = ?`
		args = append(args, taskID)
	}
	query += ` ORDER BY created_at ASC, id ASC`
	rows, err := m.store.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询产物失败: %w", err)
	}
	defer rows.Close()
	out := make([]coretask.Artifact, 0, 4)
	for rows.Next() {
		artifact, err := scanArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, artifact)
	}
	return out, rows.Err()
}

func (m *Module) ListArtifactsBySession(ctx context.Context, sessionID string) ([]coretask.Artifact, error) {
	rows, err := m.store.Query(ctx, `SELECT a.id, a.task_id, a.name, a.mime, a.size, a.created_at, a.delivery_kind, a.storage_scope, a.workspace_rel_path
		FROM task_artifacts a LEFT JOIN tasks t ON t.id = a.task_id
		WHERE (t.session_id = ? OR a.task_id = ?) AND a.delivery_kind = ?
		  AND `+deliverableStoragePredicate+`
		ORDER BY a.created_at ASC, a.id ASC`,
		sessionID, "session:"+sessionID, coretask.ArtifactDeliveryKindUser)
	if err != nil {
		return nil, fmt.Errorf("查询会话产物失败: %w", err)
	}
	defer rows.Close()
	out := make([]coretask.Artifact, 0, 4)
	for rows.Next() {
		artifact, err := scanArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, artifact)
	}
	return out, rows.Err()
}

func (m *Module) ListArtifactsForSession(ctx context.Context, sessionID string, includeChildren bool) ([]coretask.Artifact, error) {
	ids := []string{sessionID}
	if includeChildren && m.sessions != nil {
		descendants, err := m.sessions.DescendantIDs(ctx, sessionID, 16)
		if err != nil {
			return nil, err
		}
		if len(descendants) > 0 {
			ids = descendants
		}
	}
	placeholders := make([]string, len(ids))
	args := make([]any, 0, len(ids)*2+1)
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, id)
	}
	synth := make([]string, len(ids))
	for i, id := range ids {
		synth[i] = "?"
		args = append(args, "session:"+id)
	}
	args = append(args, coretask.ArtifactDeliveryKindUser)
	rows, err := m.store.Query(ctx, `SELECT a.id, a.task_id, a.name, a.mime, a.size, a.created_at, a.delivery_kind, a.storage_scope, a.workspace_rel_path
		FROM task_artifacts a LEFT JOIN tasks t ON t.id = a.task_id
		WHERE (t.session_id IN (`+strings.Join(placeholders, ",")+`)
		   OR a.task_id IN (`+strings.Join(synth, ",")+`))
		   AND a.delivery_kind = ?
		   AND `+deliverableStoragePredicate+`
		ORDER BY a.created_at ASC, a.id ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("查询会话产物失败: %w", err)
	}
	defer rows.Close()
	out := make([]coretask.Artifact, 0, 4)
	for rows.Next() {
		artifact, err := scanArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, artifact)
	}
	return out, rows.Err()
}

func (m *Module) getArtifact(ctx context.Context, id string) (coretask.Artifact, string, error) {
	var artifact coretask.Artifact
	var relPath string
	err := m.store.QueryRow(ctx, `SELECT id, task_id, name, mime, size, created_at, delivery_kind,
		storage_scope, workspace_rel_path, rel_path FROM task_artifacts WHERE id = ?`, id).
		Scan(&artifact.ID, &artifact.TaskID, &artifact.Name, &artifact.Mime, &artifact.Size,
			&artifact.CreatedAt, &artifact.DeliveryKind, &artifact.StorageScope,
			&artifact.WorkspacePath, &relPath)
	if err == sql.ErrNoRows {
		return coretask.Artifact{}, "", ErrArtifactNotFound
	}
	if err != nil {
		return coretask.Artifact{}, "", err
	}
	artifact.UserDelivery = artifact.DeliveryKind == coretask.ArtifactDeliveryKindUser
	artifact.PreviewURL = "/api/artifacts/" + artifact.ID + "/content"
	artifact.DownloadURL = "/api/artifacts/" + artifact.ID + "/content?download=1"
	return artifact, relPath, nil
}

func scanArtifact(scanner interface{ Scan(...any) error }) (coretask.Artifact, error) {
	var artifact coretask.Artifact
	if err := scanner.Scan(&artifact.ID, &artifact.TaskID, &artifact.Name, &artifact.Mime,
		&artifact.Size, &artifact.CreatedAt, &artifact.DeliveryKind,
		&artifact.StorageScope, &artifact.WorkspacePath); err != nil {
		return coretask.Artifact{}, err
	}
	artifact.UserDelivery = artifact.DeliveryKind == coretask.ArtifactDeliveryKindUser
	artifact.PreviewURL = "/api/artifacts/" + artifact.ID + "/content"
	artifact.DownloadURL = "/api/artifacts/" + artifact.ID + "/content?download=1"
	return artifact, nil
}

// deliverableStoragePredicate 只允许 output 下的 user_delivery；legacy artifacts 兼容旧行。
const deliverableStoragePredicate = `(
	a.storage_scope IN ('', 'legacy_artifacts')
	OR (
		a.storage_scope = 'artifacts'
		AND instr('/' || lower(a.rel_path) || '/', '/output/') > 0
		AND instr(lower(a.rel_path), '/_internal/') = 0
	)
	OR (
		a.storage_scope = 'workspace'
		AND a.workspace_rel_path <> ''
		AND instr('/' || lower(a.workspace_rel_path) || '/', '/output/') > 0
		AND instr(lower(a.workspace_rel_path), '/_internal/') = 0
		AND lower(a.workspace_rel_path) NOT LIKE 'work/%'
	)
)`

// artifactPath interprets the directory layout recorded by the writer. Reject
// non-canonical paths before classifying output versus private task records.
func (m *Module) artifactPath(artifact coretask.Artifact, relPath string, allowInternal bool) (string, error) {
	if m.sandbox == nil {
		return "", workspace.ErrEscape
	}
	if artifact.StorageScope == coretask.ArtifactStorageWorkspace {
		relPath = artifact.WorkspacePath
	}
	relPath = strings.ReplaceAll(relPath, `\`, "/")
	if !workspace.ValidArtifactPath(relPath) {
		return "", workspace.ErrEscape
	}
	if !artifact.UserDelivery && !allowInternal {
		return "", ErrArtifactNotFound
	}
	switch artifact.StorageScope {
	case coretask.ArtifactStorageWorkspace, coretask.ArtifactStorageArtifacts:
		area, isTask, err := workspace.ArtifactArea(relPath, "", artifact.TaskID)
		if err != nil {
			return "", err
		}
		if artifact.StorageScope == coretask.ArtifactStorageArtifacts && !isTask {
			return "", workspace.ErrEscape
		}
		if artifact.UserDelivery {
			if area != "output" {
				return "", workspace.ErrEscape
			}
		} else if !isTask || area != "_internal" {
			return "", ErrArtifactNotFound
		}
		if artifact.StorageScope == coretask.ArtifactStorageWorkspace {
			return m.sandbox.ResolveWorkspace(relPath)
		}
		return m.sandbox.ResolveArtifact(relPath)
	case "", coretask.ArtifactStorageLegacy:
		return m.sandbox.ResolveArtifact(relPath)
	default:
		return "", workspace.ErrEscape
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}
