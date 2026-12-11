package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"simo/internal/platform/clock"
)

var errTaskStartClaimLost = errors.New("task start claim lost")
var errTaskDispatchStepProjection = errors.New("task step projection unavailable")
var errTaskDispatchLegacyProjection = errors.New("legacy task step projection unavailable")
var errTaskDispatchCheckpoint = errors.New("读取任务续跑记录失败")
var errTaskDispatchStartReceipt = errors.New("task start receipt unavailable")

// beginTaskDispatch commits the running row, start receipt, recovery checkpoint,
// initial step and replayable start events together when the event logger supports
// transactional appends. This keeps model work behind one durable boundary.
func (m *Module) beginTaskDispatch(ctx context.Context, task *coretask.Task, progress int) (*ConvStep, bool, bool, error) {
	if _, batched := m.events.(batchTaskEvents); !batched || task.Status == coretask.StatusRunning {
		if !m.beginTaskNotice(ctx, task, progress) {
			return nil, false, false, nil
		}
		m.insertTaskCheckpoint(*task, "dispatch")
		return m.prepareRunningStep(ctx, task), true, false, nil
	}
	if task.Status != coretask.StatusQueued && task.Status != coretask.StatusPending {
		return nil, false, false, nil
	}
	return m.beginQueuedTaskDispatch(ctx, task, progress)
}

func (m *Module) beginQueuedTaskDispatch(ctx context.Context, observed *coretask.Task, progress int) (*ConvStep, bool, bool, error) {
	return m.beginQueuedTaskDispatchMode(ctx, observed, progress, true, true, true)
}

func (m *Module) beginQueuedTaskDispatchMode(ctx context.Context, observed *coretask.Task, progress int,
	persistSteps, persistLegacy, publishStep bool) (*ConvStep, bool, bool, error) {
	steps, traceMetadataAvailable, err := m.loadDispatchSteps(ctx, observed.ID)
	if err != nil {
		return nil, false, false, err
	}
	if !traceMetadataAvailable {
		persistSteps, persistLegacy, publishStep = false, false, false
	}
	candidate := *observed
	candidate.Steps = append([]coretask.Step(nil), observed.Steps...)
	candidate.Phases = append([]coretask.Phase(nil), observed.Phases...)
	originalStatus, originalReceipt := observed.Status, observed.ReportMessageID
	now := clock.NowUnixMilli()
	if candidate.ReportMessageID == "" {
		candidate.ReportMessageID = "msg-" + randomHex(8)
		candidate.Progress = progress
	} else if candidate.Progress < progress {
		candidate.Progress = progress
	}
	if candidate.StartedAt == 0 {
		candidate.StartedAt = now
	}
	candidate.Status, candidate.UpdatedAt = coretask.StatusRunning, now
	var stepEvent *ConvStep
	if persistSteps {
		stepEvent = prepareInitialStep(&candidate, steps, now)
	}
	if stepEvent != nil && publishStep {
		foundInLegacy := false
		for _, step := range candidate.Steps {
			if step.ID == stepEvent.ID {
				foundInLegacy = true
				break
			}
		}
		if !foundInLegacy {
			publishStep = false
		}
	}
	stepsJSON, err := json.Marshal(candidate.Steps)
	if err != nil {
		return nil, false, false, err
	}
	phasesJSON, err := json.Marshal(candidate.Phases)
	if err != nil {
		return nil, false, false, err
	}

	entries := make([]eventlog.Entry, 0, 4)
	if originalReceipt == "" {
		text := "任务开始：" + candidate.Title
		entries = append(entries, eventlog.Entry{Type: eventlog.TypeMessageCreated, Payload: map[string]any{
			"id": candidate.ReportMessageID, "messageId": candidate.ReportMessageID, "sessionId": candidate.SessionID,
			"role": "agent", "text": text, "category": "progress", "taskId": candidate.ID,
			"workflowId": candidate.WorkflowID, "at": now, "status": "done",
		}})
	}
	entries = append(entries, eventlog.Entry{Type: eventlog.TypeTaskUpdated, Payload: m.taskEvent(ctx, candidate, "", "")})
	if progressEntry := m.startProgressEntry(candidate); progressEntry != nil {
		entries = append(entries, *progressEntry)
	}
	if publishStep && stepEvent != nil {
		entries = append(entries, taskStepEventEntry(candidate, *stepEvent))
	}

	batched := m.events.(batchTaskEvents)
	if candidate.WorkflowID == "" && candidate.TriggerCount > 0 {
		ctx = eventlog.WithSynchronousCommit(ctx)
	}
	written, err := batched.AppendWith(ctx, entries, func(tx *sql.Tx) error {
		current, err := scanTask(tx.QueryRowContext(ctx, taskSelect+" WHERE id=?", observed.ID))
		if err != nil {
			return err
		}
		if current.Attempt != observed.Attempt || current.Status != originalStatus ||
			current.WaitingReason != observed.WaitingReason || current.UpdatedAt != observed.UpdatedAt ||
			current.ReportMessageID != originalReceipt {
			return errTaskStartClaimLost
		}
		result, err := tx.ExecContext(ctx, `UPDATE tasks SET status=?,progress=?,report_message_id=?,
			started_at=CASE WHEN started_at=0 THEN ? ELSE started_at END,updated_at=?
			WHERE id=? AND attempt=? AND status IN ('queued','pending') AND waiting_reason=''
			AND (workflow_id='' OR (tasks.status='queued' AND EXISTS(
				SELECT 1 FROM workflows WHERE id=tasks.workflow_id AND status='running')))`,
			candidate.Status, candidate.Progress, candidate.ReportMessageID, now, now, candidate.ID, candidate.Attempt)
		if err != nil {
			return err
		}
		claimed, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if claimed != 1 {
			return errTaskStartClaimLost
		}
		if originalReceipt == "" {
			if err := insertTaskNoticeTx(ctx, tx, candidate.ReportMessageID, candidate,
				"任务开始："+candidate.Title, now); err != nil {
				return errors.Join(errTaskDispatchStartReceipt, err)
			}
		}
		if err := insertTaskCheckpointTx(ctx, tx, candidate, "dispatch", now); err != nil {
			return errors.Join(errTaskDispatchCheckpoint, err)
		}
		if persistSteps {
			if err := replaceSteps(ctx, tx, candidate.ID, steps); err != nil {
				return errors.Join(errTaskDispatchStepProjection, err)
			}
		}
		if persistLegacy {
			var existingStepsJSON string
			if err := tx.QueryRowContext(ctx, `SELECT steps FROM tasks WHERE id=? AND attempt=?`,
				candidate.ID, candidate.Attempt).Scan(&existingStepsJSON); err != nil {
				return errors.Join(errTaskDispatchLegacyProjection, err)
			}
			var existingSteps []coretask.Step
			if err := json.Unmarshal([]byte(existingStepsJSON), &existingSteps); err != nil {
				return errors.Join(errTaskDispatchLegacyProjection, err)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE tasks SET steps=?,phases=? WHERE id=? AND attempt=? AND status='running'`,
				string(stepsJSON), string(phasesJSON), candidate.ID, candidate.Attempt); err != nil {
				return errors.Join(errTaskDispatchLegacyProjection, err)
			}
			var storedSteps, storedPhases string
			if err := tx.QueryRowContext(ctx, `SELECT steps,phases FROM tasks WHERE id=? AND attempt=?`,
				candidate.ID, candidate.Attempt).Scan(&storedSteps, &storedPhases); err != nil {
				return errors.Join(errTaskDispatchLegacyProjection, err)
			}
			if storedSteps != string(stepsJSON) || storedPhases != string(phasesJSON) {
				return errTaskDispatchLegacyProjection
			}
		}
		return nil
	})
	if errors.Is(err, errTaskDispatchStepProjection) {
		// The transaction above rolled back. Keep optional steps pending while the
		// required start receipt/checkpoint is persisted and the model runs once.
		return m.beginQueuedTaskDispatchMode(ctx, observed, progress, false, false, false)
	}
	if errors.Is(err, errTaskDispatchLegacyProjection) {
		// Retry with the normalized step write but without the legacy JSON mirror.
		return m.beginQueuedTaskDispatchMode(ctx, observed, progress, true, false, false)
	}
	if errors.Is(err, errTaskStartClaimLost) {
		return nil, false, false, nil
	}
	if err != nil {
		if len(written) > 0 {
			*observed = candidate
		}
		m.log.Error("提交任务启动状态失败", "err", err, "taskId", observed.ID)
		return nil, false, len(written) > 0, err
	}
	*observed = candidate
	return stepEvent, true, true, nil
}

// Step trace counts are presentation enrichment. Dispatch can safely use the
// durable normalized step identities when trace storage is temporarily unavailable.
func (m *Module) loadDispatchSteps(ctx context.Context, taskID string) ([]ConvStep, bool, error) {
	rows, err := m.store.Query(ctx, `SELECT id, task_id, seq, title, status, summary, fail_reason, started_at, finished_at
		FROM task_steps WHERE task_id=? ORDER BY seq ASC`, taskID)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	steps := make([]ConvStep, 0, 8)
	for rows.Next() {
		var step ConvStep
		if err := rows.Scan(&step.ID, &step.TaskID, &step.Seq, &step.Title, &step.Status,
			&step.Summary, &step.FailReason, &step.StartedAt, &step.FinishedAt); err != nil {
			return nil, false, err
		}
		steps = append(steps, step)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	counts, err := m.store.Query(ctx, `SELECT step_id, COUNT(*) FROM task_traces
		WHERE task_id=? AND step_id<>'' GROUP BY step_id`, taskID)
	if err != nil {
		return steps, false, nil
	}
	defer counts.Close()
	traceCounts := make(map[string]int)
	for counts.Next() {
		var stepID string
		var count int
		if err := counts.Scan(&stepID, &count); err != nil {
			return steps, false, nil
		}
		traceCounts[stepID] = count
	}
	if err := counts.Err(); err != nil {
		return steps, false, nil
	}
	for i := range steps {
		steps[i].TraceCount = traceCounts[steps[i].ID]
	}
	return steps, true, nil
}

func prepareInitialStep(task *coretask.Task, steps []ConvStep, now int64) *ConvStep {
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
		step.StartedAt = now
		copy := *step
		event = &copy
	}
	for i := range task.Steps {
		if task.Steps[i].ID == step.ID {
			task.Steps[i].Status = "running"
			markPhase(task.Phases, task.Steps[i].PhaseID, "running")
			break
		}
	}
	return event
}
