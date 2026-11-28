package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func (m *Module) emitFollowup(ctx context.Context, item coretask.Followup) {
	m.emit(ctx, eventlog.TypeFollowupUpdated, map[string]string{"sourceSessionId": item.SourceSessionID, "childSessionId": item.ChildSessionID})
}

func materializeFollowupChild(ctx context.Context, tx *sql.Tx, f followupRow, now int64) (id, owner string, err error) {
	var parentOwner string
	if err = tx.QueryRowContext(ctx, `SELECT owner_agent_id FROM sessions WHERE id=? AND archived=0`, f.SourceSessionID).Scan(&parentOwner); err != nil {
		return
	}
	id, err = followupCandidate(ctx, tx, f)
	if err != nil {
		return
	}
	if id != "" {
		// A proposal made without an existing target may find a child by issue
		// when the user confirms later. Verify its title before substituting a
		// newly available destination for the goal shown on the approval card.
		if f.PlanID != "" && f.candidate == "" {
			err = tx.QueryRowContext(ctx, "SELECT owner_agent_id FROM sessions WHERE id=? AND title=?", id, f.Title).Scan(&owner)
			return
		}
		err = tx.QueryRowContext(ctx, "SELECT owner_agent_id FROM sessions WHERE id=?", id).Scan(&owner)
		return
	}
	id, owner = "sess-"+randomHex(8), parentOwner
	if _, err = tx.ExecContext(ctx, `INSERT INTO sessions(id,parent_id,title,created_at,archived,pinned,owner_agent_id) VALUES(?,?,?,?,0,0,?)`, id, f.SourceSessionID, f.Title, now, owner); err != nil {
		return
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO specs(id,session_id,status,version,acceptance_keys,evidence,created_at,updated_at,executor_agent_id) VALUES(?,?,'draft',1,'[]','[]',?,?,?)`, "spec-"+id, id, now, now, owner)
	return
}

// Distinct source events share a running task for the same issue. Once the work
// is finished, genuinely new evidence can start a continuation in the same child.
func (m *Module) dispatchFollowupTx(ctx context.Context, tx *sql.Tx, f *followupRow, now int64) ([]coretask.Task, error) {
	child, owner, err := materializeFollowupChild(ctx, tx, *f, now)
	if err != nil {
		return nil, err
	}
	f.ChildSessionID, f.Status = child, "active"
	var taskID, priorSummary string
	err = tx.QueryRowContext(ctx, `SELECT t.id,f.summary FROM session_followups f JOIN tasks t ON t.id=f.task_id AND t.session_id=f.child_session_id
		LEFT JOIN task_followup_receipts r ON r.task_id=t.id AND r.attempt=t.attempt
		WHERE f.source_session_id=? AND f.issue_key=? AND f.child_session_id=? AND f.title=? AND f.status='active'
		AND ((t.status IN ('queued','running','pending','blocked') AND COALESCE(r.closed,0)=0) OR f.summary=?)
		ORDER BY f.created_at DESC,f.rowid DESC LIMIT 1`, f.SourceSessionID, f.issue, child, f.Title, f.Summary).Scan(&taskID, &priorSummary)
	if err == nil {
		f.TaskID = taskID
		if priorSummary != f.Summary {
			_, err = tx.ExecContext(ctx, `INSERT INTO messages(id,session_id,role,text,at,status,category,task_id,finished_at) VALUES(?,?,'agent',?,?,'done','progress',?,0)`,
				"msg-"+randomHex(8), child, "跟进线索："+f.Summary, now, taskID)
		}
		return nil, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	// A confirmation applies only to the displayed goal and summary. Source records
	// remain in the originating session. Child work receives explicit references.
	ref := f.SourceMessageID
	if ref == "" {
		ref = f.SourceTaskID
	}
	inputs := []string{f.Summary, "来源：" + f.SourceSessionID + "/" + ref}
	contextJSON, err := json.Marshal(map[string]any{"goal": f.Title, "inputs": inputs, "constraints": []string{}, "historyCount": 0})
	if err != nil {
		return nil, err
	}
	task := coretask.Task{ID: "task-" + randomHex(8), SessionID: child, ExecutorAgentID: owner, Title: f.Title, Goal: f.Title, Payload: f.Title + "\n" + f.Summary,
		Inputs: inputs, ContextJSON: string(contextJSON), Kind: "followup", Mode: "plan", Status: coretask.StatusQueued, Phases: defaultPhases(),
		BudgetJSON: m.newBudgetJSON(), Attempt: 1, CreatedAt: now, UpdatedAt: now, Complexity: coretask.ComplexityC3}
	step := ConvStep{ID: "step-" + randomHex(8), TaskID: task.ID, Seq: 1, Title: f.Title, Status: "pending"}
	task.Steps = []coretask.Step{{ID: step.ID, Title: step.Title, Status: "pending"}}
	if err := saveTaskConvTx(ctx, tx, task); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET executor_agent_id=? WHERE id=?`, owner, task.ID); err != nil {
		return nil, err
	}
	if err := replaceSteps(ctx, tx, task.ID, []ConvStep{step}); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO messages(id,session_id,role,text,at,status,category,task_id,finished_at) VALUES(?,?,'agent',?,?,'done','task',?,0)`,
		"msg-"+randomHex(8), child, task.Payload, now, task.ID); err != nil {
		return nil, err
	}
	f.TaskID = task.ID
	return []coretask.Task{task}, nil
}

func (m *Module) materializeConfirmedPlanTx(ctx context.Context, tx *sql.Tx, plan coretask.TaskPlan, now int64) ([]string, []coretask.Task, *coretask.Followup, error) {
	f, err := readFollowup(tx.QueryRowContext(ctx, followupSelect+` WHERE plan_id=? ORDER BY rowid LIMIT 1`, plan.ID))
	if errors.Is(err, sql.ErrNoRows) {
		children, err := createChildSessionsTx(ctx, tx, plan, now)
		if err != nil {
			return nil, nil, nil, err
		}
		built, err := m.materializePlanTx(ctx, tx, plan, children, now)
		return children, built, nil, err
	}
	if err != nil {
		return nil, nil, nil, err
	}
	policy, _, err := latestFollowupPolicy(ctx, tx, plan.SessionID, f.issue, f.Title, 0)
	if err != nil {
		return nil, nil, nil, err
	}
	if policy == "local" {
		return nil, nil, nil, localFollowupOnly()
	}
	tasks, err := m.dispatchFollowupTx(ctx, tx, &f, now)
	if err != nil {
		return nil, nil, nil, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE session_followups SET status='active',task_id=?,child_session_id=? WHERE plan_id=?`, f.TaskID, f.ChildSessionID, plan.ID)
	return []string{f.ChildSessionID}, tasks, &f.Followup, err
}

func rejectFollowupTx(ctx context.Context, tx *sql.Tx, planID string) (*coretask.Followup, error) {
	f, err := readFollowup(tx.QueryRowContext(ctx, followupSelect+" WHERE plan_id=? ORDER BY rowid LIMIT 1", planID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, "UPDATE session_followups SET status='rejected' WHERE plan_id=?", planID)
	f.Status = "rejected"
	return &f.Followup, err
}
