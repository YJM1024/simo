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
	steps, err := m.loadSteps(ctx, observed.ID)
	if err != nil {
		return nil, false, false, err
	}
	candidate := *observed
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
	stepEvent := prepareInitialStep(&candidate, steps, now)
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
	if stepEvent != nil {
		entries = append(entries, taskStepEventEntry(candidate, *stepEvent))
	}

	batched := m.events.(batchTaskEvents)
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
			started_at=CASE WHEN started_at=0 THEN ? ELSE started_at END,updated_at=?,steps=?,phases=?
			WHERE id=? AND attempt=? AND status IN ('queued','pending') AND waiting_reason=''
			AND (workflow_id='' OR (tasks.status='queued' AND EXISTS(
				SELECT 1 FROM workflows WHERE id=tasks.workflow_id AND status='running')))`,
			candidate.Status, candidate.Progress, candidate.ReportMessageID, now, now,
			string(stepsJSON), string(phasesJSON), candidate.ID, candidate.Attempt)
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
				return err
			}
		}
		if err := insertTaskCheckpointTx(ctx, tx, candidate, "dispatch", now); err != nil {
			return err
		}
		if stepEvent != nil {
			result, err := tx.ExecContext(ctx, `UPDATE task_steps SET status='running',started_at=?
				WHERE task_id=? AND id=? AND status='pending'`, stepEvent.StartedAt, candidate.ID, stepEvent.ID)
			if err != nil {
				return err
			}
			updated, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if updated != 1 {
				return errTaskStartClaimLost
			}
		}
		return nil
	})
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
