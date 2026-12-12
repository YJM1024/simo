package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"simo/internal/platform/httpserver"
)

const followupSelect = `SELECT id, source_session_id, source_message_id, source_task_id, child_session_id,
	task_id, plan_id, title, summary, status, issue_key, candidate_id FROM session_followups`

type followupRow struct {
	coretask.Followup
	issue, candidate string
}

func readFollowup(r rowScanner) (f followupRow, err error) {
	err = r.Scan(&f.ID, &f.SourceSessionID, &f.SourceMessageID, &f.SourceTaskID, &f.ChildSessionID,
		&f.TaskID, &f.PlanID, &f.Title, &f.Summary, &f.Status, &f.issue, &f.candidate)
	return
}

func migrateFollowups(ctx context.Context, tx *sql.Tx) error {
	for _, q := range []string{
		`CREATE TABLE session_followups(
			id TEXT PRIMARY KEY, source_session_id TEXT NOT NULL, event_key TEXT NOT NULL,
			source_message_id TEXT NOT NULL, source_task_id TEXT NOT NULL,
			issue_key TEXT NOT NULL, title TEXT NOT NULL, summary TEXT NOT NULL,
			candidate_id TEXT NOT NULL DEFAULT '', child_session_id TEXT NOT NULL DEFAULT '',
			task_id TEXT NOT NULL DEFAULT '', plan_id TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL CHECK(status IN ('active','pending','rejected')),
			created_at INTEGER NOT NULL, UNIQUE(source_session_id, event_key))`,
		`CREATE INDEX idx_followup_topic ON session_followups(source_session_id, issue_key, created_at DESC)`,
		`CREATE INDEX idx_followup_child ON session_followups(child_session_id, created_at)`,
		`CREATE INDEX idx_followup_plan ON session_followups(plan_id) WHERE plan_id != ''`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// A handoff row may spend time awaiting approval. A worker's cursor tracks the
// order inputs become runnable, rather than the order their requests arrived.
func migrateFollowupInputs(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		`CREATE TABLE session_followup_inputs(
			seq INTEGER PRIMARY KEY AUTOINCREMENT, followup_id TEXT NOT NULL UNIQUE
			REFERENCES session_followups(id) ON DELETE CASCADE)`,
		`INSERT INTO session_followup_inputs(followup_id)
			SELECT f.id FROM session_followups f LEFT JOIN task_plans p ON p.id=f.plan_id
			WHERE f.status='active' ORDER BY MAX(f.created_at,COALESCE(p.decided_at,0)),f.rowid`,
		`CREATE TRIGGER followup_input_on_insert AFTER INSERT ON session_followups WHEN NEW.status='active'
			BEGIN INSERT INTO session_followup_inputs(followup_id) VALUES(NEW.id); END`,
		`CREATE TRIGGER followup_input_on_dispatch AFTER UPDATE OF status ON session_followups
			WHEN NEW.status='active' AND OLD.status<>'active'
			BEGIN INSERT OR IGNORE INTO session_followup_inputs(followup_id) VALUES(NEW.id); END`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func normalizeFollowup(r *coretask.FollowupRequest) (string, error) {
	r.IssueKey = strings.Join(strings.Fields(strings.ToLower(r.IssueKey)), " ")
	r.Title, r.Summary = strings.TrimSpace(r.Title), strings.TrimSpace(r.Summary)
	if r.SourceSessionID == "" || (r.SourceMessageID == "") == (r.SourceTaskID == "") ||
		r.IssueKey == "" || r.Title == "" || r.Summary == "" ||
		utf8.RuneCountInString(r.IssueKey) > 256 || utf8.RuneCountInString(r.Title) > 256 || utf8.RuneCountInString(r.Summary) > 2000 {
		return "", ErrInvalid
	}
	if r.SourceMessageID != "" {
		return "message/" + r.SourceMessageID, nil
	}
	if r.Attempt < 1 || r.EventID == "" || len(r.EventID) > 512 {
		return "", ErrInvalid
	}
	return fmt.Sprintf("task/%s/%d/%s", r.SourceTaskID, r.Attempt, r.EventID), nil
}

func localFollowupOnly() error {
	return newConvError(http.StatusConflict, "followup_local_only", "用户已要求在当前会话处理")
}

// A named instruction is local to its issue. A reference such as "this item" is
// unambiguous when there was exactly one known issue at the time. Otherwise retain
// the conservative meaning of a refusal until the user clarifies the scope.
func followupScopeApplies(ctx context.Context, tx *sql.Tx, session, issue, title, text string, at int64) (bool, error) {
	text = strings.ToLower(text)
	for _, whole := range []string{"所有事项", "所有任务", "所有工作", "整个会话", "一律", "任何事项", "全部留在", "以后都", "all tasks", "all issues", "this entire session"} {
		if strings.Contains(text, whole) {
			return true, nil
		}
	}
	if strings.Contains(text, strings.ToLower(title)) || strings.Contains(text, issue) {
		return true, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT f.issue_key,f.title FROM session_followups f
		LEFT JOIN messages m ON m.id=f.source_message_id AND m.session_id=f.source_session_id AND m.role='user' AND m.internal=0
		WHERE f.source_session_id=? AND (f.source_message_id='' OR m.id IS NOT NULL) AND COALESCE(m.at,f.created_at)<=?`, session, at)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	namedOther := false
	for rows.Next() {
		var key, name string
		if err := rows.Scan(&key, &name); err != nil {
			return false, err
		}
		seen[key] = true
		if strings.Contains(text, strings.ToLower(name)) || strings.Contains(text, key) {
			if key == issue {
				return true, nil
			}
			namedOther = true
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	if namedOther {
		return false, nil
	}
	for _, reference := range []string{"这个事项", "这件事", "该事项", "这个问题", "this issue"} {
		if len(seen) == 1 && strings.Contains(text, reference) {
			return seen[issue], nil
		}
	}
	return true, nil
}

// Latest explicit scope applies even after subsequent unrelated chat. When
// deciding an old message, newer grants do not retroactively authorize it.
func latestFollowupPolicy(ctx context.Context, tx *sql.Tx, session, issue, title string, cutoff int64) (string, string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT text,at FROM messages WHERE session_id=? AND role='user' AND internal=0
		AND (?=0 OR at<=?) ORDER BY at DESC,rowid DESC`, session, cutoff, cutoff)
	if err != nil {
		return "", "", err
	}
	defer rows.Close()
	for rows.Next() {
		var text string
		var at int64
		if err := rows.Scan(&text, &at); err != nil {
			return "", "", err
		}
		policy := coretask.FollowupPolicy(text)
		if policy == "" {
			continue
		}
		applies, err := followupScopeApplies(ctx, tx, session, issue, title, text, at)
		if err != nil {
			return "", "", err
		}
		if applies {
			return policy, text, nil
		}
	}
	return "", "", rows.Err()
}

// A model can identify a topic but cannot grant access. Check the cited user grant against
// the local conversation or the confirmed plan that produced this exact running task.
func checkFollowupSource(ctx context.Context, tx *sql.Tx, r coretask.FollowupRequest) (bool, string, error) {
	var cutoff int64
	var source string
	if r.SourceMessageID != "" {
		if err := tx.QueryRowContext(ctx, `SELECT text,at FROM messages WHERE id=? AND session_id=? AND role='user' AND internal=0`,
			r.SourceMessageID, r.SourceSessionID).Scan(&source, &cutoff); err != nil {
			return false, source, err
		}
		if coretask.FollowupPolicy(source) == "local" {
			return false, source, localFollowupOnly()
		}
	} else {
		if err := tx.QueryRowContext(ctx, `SELECT created_at FROM tasks WHERE id=? AND session_id=? AND status='running' AND attempt=?`,
			r.SourceTaskID, r.SourceSessionID, r.Attempt).Scan(&cutoff); err != nil {
			return false, source, err
		}
	}
	policy, _, err := latestFollowupPolicy(ctx, tx, r.SourceSessionID, r.IssueKey, r.Title, 0)
	if err != nil {
		return false, source, err
	}
	if policy == "local" {
		return false, source, localFollowupOnly()
	}
	grant := strings.TrimSpace(r.AuthorizationText)
	hasQuote := r.Authorized && grant != "" && coretask.FollowupPolicy(grant) == "allow"
	if r.SourceTaskID != "" && (hasQuote || r.ContinueWithinScope) {
		approved, err := followupPlanSource(ctx, tx, r.SourceTaskID, r.SourceSessionID)
		if errors.Is(err, sql.ErrNoRows) {
			return false, "", nil
		}
		return hasQuote && err == nil && coretask.FollowupGrantAllows(approved, grant, r.Title), approved, err
	}
	if !hasQuote || !coretask.FollowupScopePermits(source, r.Title) {
		return false, source, nil
	}
	if strings.Contains(source, grant) {
		return coretask.FollowupGrantAllows(source, grant, r.Title), source, nil
	}
	policy, text, err := latestFollowupPolicy(ctx, tx, r.SourceSessionID, r.IssueKey, r.Title, cutoff)
	if policy == "local" {
		return false, source, localFollowupOnly()
	}
	if err != nil || policy != "allow" || !coretask.FollowupGrantAllows(text, grant, r.Title) {
		return false, source, err
	}
	// An old user grant quoted by the next event only carries forward for its
	// previously authorized goal. Merely sharing the same parent is insufficient.
	var bound bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM session_followups f
		JOIN messages m ON m.id=f.source_message_id AND m.session_id=f.source_session_id
		WHERE f.source_session_id=? AND f.issue_key=? AND f.title=? AND f.status='active'
		AND m.role='user' AND m.internal=0 AND instr(m.text,?)>0)`, r.SourceSessionID, r.IssueKey, r.Title, grant).Scan(&bound)
	return bound, text, err
}

func followupPlanSource(ctx context.Context, tx *sql.Tx, taskID, sessionID string) (string, error) {
	var text string
	err := tx.QueryRowContext(ctx, `SELECT p.request_text FROM task_plans p JOIN json_each(p.task_ids_json) task ON task.value=?
		WHERE p.status='confirmed' AND p.session_id=? AND NOT EXISTS(SELECT 1 FROM session_followups f WHERE f.plan_id=p.id)
		ORDER BY p.decided_at DESC LIMIT 1`, taskID, sessionID).Scan(&text)
	return text, err
}

func checkFollowupCanCreate(ctx context.Context, tx *sql.Tx, f followupRow) error {
	var text string
	var err error
	if f.SourceMessageID != "" {
		err = tx.QueryRowContext(ctx, `SELECT text FROM messages WHERE id=? AND session_id=? AND role='user' AND internal=0`, f.SourceMessageID, f.SourceSessionID).Scan(&text)
		if err != nil {
			return err
		}
	} else {
		text, err = followupPlanSource(ctx, tx, f.SourceTaskID, f.SourceSessionID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	_, current, err := latestFollowupPolicy(ctx, tx, f.SourceSessionID, f.issue, f.Title, 0)
	if err != nil {
		return err
	}
	if coretask.FollowupReuseOnly(text) || coretask.FollowupReuseOnly(current) {
		return newConvError(http.StatusConflict, "followup_reuse_only", "该事项只允许复用已有子会话")
	}
	return nil
}

// followupCandidate only considers live direct children. A supplied ID may never
// silently fall back to creating or writing into a different conversation.
func followupCandidate(ctx context.Context, tx *sql.Tx, f followupRow) (string, error) {
	var id string
	if f.candidate != "" {
		err := tx.QueryRowContext(ctx, `SELECT id FROM sessions WHERE id=? AND parent_id=? AND archived=0`, f.candidate, f.SourceSessionID).Scan(&id)
		if err != nil {
			return "", err
		}
	}
	var previous string
	err := tx.QueryRowContext(ctx, `SELECT s.id FROM session_followups f JOIN sessions s ON s.id=f.child_session_id
		WHERE f.source_session_id=? AND f.issue_key=? AND s.parent_id=f.source_session_id AND s.archived=0
		ORDER BY f.created_at DESC,f.rowid DESC LIMIT 1`, f.SourceSessionID, f.issue).Scan(&previous)
	if err == nil {
		if id != "" && id != previous {
			return "", newConvError(http.StatusConflict, "followup_target_conflict", "同一事项已归属另一个直接子会话")
		}
		return previous, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if id != "" {
		return id, nil
	}
	err = tx.QueryRowContext(ctx, `SELECT id FROM sessions WHERE parent_id=? AND title=? AND archived=0 ORDER BY created_at,id LIMIT 1`, f.SourceSessionID, f.Title).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", checkFollowupCanCreate(ctx, tx, f)
	}
	return id, err
}

// ProposeFollowup is an internal agent port. All durable writes for one event,
// including its source relation, approval, child and runnable work, share a transaction.
func (m *Module) ProposeFollowup(ctx context.Context, r coretask.FollowupRequest) (coretask.Followup, error) {
	key, err := normalizeFollowup(&r)
	if err != nil {
		return coretask.Followup{}, err
	}
	now := time.Now().UnixMilli()
	f := followupRow{
		Followup: coretask.Followup{
			ID: "follow-" + randomHex(8), SourceSessionID: r.SourceSessionID,
			SourceMessageID: r.SourceMessageID, SourceTaskID: r.SourceTaskID,
			Title: r.Title, Summary: r.Summary,
		},
		issue: r.IssueKey, candidate: r.ExistingChildID,
	}
	var start []coretask.Task
	var notice string
	var changed bool
	err = m.createTasksWithDirs(ctx, func(tx *sql.Tx) ([]coretask.Task, error) {
		prior, err := readFollowup(tx.QueryRowContext(ctx, followupSelect+" WHERE source_session_id=? AND event_key=?", r.SourceSessionID, key))
		if err == nil {
			f = prior
			return nil, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		var active int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM sessions WHERE id=? AND archived=0`, r.SourceSessionID).Scan(&active); err != nil {
			return nil, err
		}
		allowed, authority, err := checkFollowupSource(ctx, tx, r)
		if err != nil {
			return nil, err
		}
		candidate, err := followupCandidate(ctx, tx, f)
		if err != nil {
			return nil, err
		}
		scopeMatches := coretask.FollowupScopePermits(authority, r.Title)
		// Resolve the actual destination in this transaction. A model-provided
		// title can describe an authorized topic while its ID points elsewhere.
		if candidate != "" && !coretask.FollowupScopePermits(authority, "") {
			var actualTitle string
			err := tx.QueryRowContext(ctx, "SELECT title FROM sessions WHERE id=? AND parent_id=? AND archived=0", candidate, r.SourceSessionID).Scan(&actualTitle)
			if err != nil {
				return nil, err
			}
			if (scopeMatches && !coretask.FollowupScopePermits(authority, actualTitle)) || (!scopeMatches && actualTitle != r.Title) {
				return nil, newConvError(http.StatusConflict, "followup_target_conflict", "目标子会话与原授权指定的事项不一致")
			}
		}
		f.candidate = candidate
		// The model may recognize new evidence for an existing scope, but cannot
		// introduce a new issue/goal/target with a "continue" decision.
		if !allowed && scopeMatches && r.ContinueWithinScope && candidate != "" {
			err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM session_followups
				WHERE source_session_id=? AND issue_key=? AND title=? AND child_session_id=? AND status='active')`,
				f.SourceSessionID, f.issue, f.Title, candidate).Scan(&allowed)
			if err != nil {
				return nil, err
			}
		}
		// A pending or rejected decision cannot be bypassed by a second delivery
		// of the same issue. A later explicit instruction can reopen rejected work.
		old, err := readFollowup(tx.QueryRowContext(ctx, followupSelect+` WHERE source_session_id=? AND issue_key=? AND title=?
			ORDER BY created_at DESC,rowid DESC LIMIT 1`, r.SourceSessionID, f.issue, f.Title))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		keepDecision := old.Status == "pending" || old.Status == "rejected"
		if old.Status == "rejected" && r.SourceMessageID != "" && r.Authorized && allowed {
			var text string
			var newer bool
			err := tx.QueryRowContext(ctx, `SELECT m.text, m.at>p.decided_at FROM messages m JOIN task_plans p ON p.id=?
				WHERE m.id=? AND m.session_id=? AND m.role='user' AND m.internal=0`, old.PlanID, r.SourceMessageID, r.SourceSessionID).Scan(&text, &newer)
			if err != nil {
				return nil, err
			}
			if newer && coretask.FollowupPolicy(text) == "allow" && strings.Contains(text, r.AuthorizationText) {
				keepDecision = false
			}
		}
		if keepDecision {
			f.Status, f.PlanID = old.Status, old.PlanID
			if old.Status == "pending" && old.Summary != f.Summary {
				if err := appendPendingEvidence(ctx, tx, f); err != nil {
					return nil, err
				}
			}
		} else if !allowed {
			f.Status = "pending"
			plan := coretask.TaskPlan{
				ID: "plan-" + randomHex(8), SessionID: r.SourceSessionID, Complexity: coretask.ComplexityC3,
				Status: coretask.PlanStatusPending, PlanMessageID: "msg-" + randomHex(8),
				PlanSteps: []string{r.Summary}, TaskIDs: []string{}, ChildSessionIDs: []string{},
				RequestText: r.Title + "\n" + r.Summary, TaskCount: 1, CreatedAt: now, ExpiresAt: now + 12*time.Hour.Milliseconds(),
			}
			if candidate == "" {
				plan.ChildSessionCount = 1
			}
			if err := insertPendingPlanTx(ctx, tx, plan, planMessageText(plan, 1, "独立跟进事项需要确认")); err != nil {
				return nil, err
			}
			f.PlanID, notice = plan.ID, plan.PlanMessageID
		} else {
			start, err = m.dispatchFollowupTx(ctx, tx, &f, now)
			if err != nil {
				return nil, err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO session_followups(id,source_session_id,event_key,source_message_id,source_task_id,issue_key,title,summary,candidate_id,child_session_id,task_id,plan_id,status,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, f.ID, f.SourceSessionID, key, f.SourceMessageID, f.SourceTaskID, f.issue, f.Title, f.Summary, f.candidate, f.ChildSessionID, f.TaskID, f.PlanID, f.Status, now)
		changed = err == nil
		return start, err
	})
	if err != nil {
		return coretask.Followup{}, err
	}
	if changed {
		m.emitFollowup(ctx, f.Followup)
		if notice != "" {
			m.emit(ctx, eventlog.TypeMessageCreated, map[string]any{"id": notice, "messageId": notice, "sessionId": r.SourceSessionID, "role": "agent", "status": "done", "category": "confirmation", "at": now})
		}
		for _, t := range start {
			m.emit(ctx, eventlog.TypeTaskCreated, taskEvent(t, "", ""))
			m.afterCreate(ctx, t)
		}
	}
	return f.Followup, nil
}

// An approver must see newly associated information before approving the work.
func appendPendingEvidence(ctx context.Context, tx *sql.Tx, f followupRow) error {
	plan, err := getTaskPlanTx(ctx, tx, f.SourceSessionID, f.PlanID)
	if err != nil {
		return err
	}
	for _, evidence := range plan.PlanSteps {
		if evidence == f.Summary {
			return nil
		}
	}
	plan.PlanSteps = append(plan.PlanSteps, f.Summary)
	plan.RequestText += "\n" + f.Summary
	steps, err := json.Marshal(plan.PlanSteps)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE task_plans SET request_text=?,plan_steps_json=? WHERE id=? AND status='pending'`, plan.RequestText, string(steps), plan.ID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE messages SET text=? WHERE id=? AND session_id=?`, planMessageText(plan, len(plan.PlanSteps), "独立跟进事项需要确认"), plan.PlanMessageID, f.SourceSessionID)
	return err
}

func (m *Module) handleFollowups(w http.ResponseWriter, r *http.Request) {
	session, err := m.ensureSession(r)
	if err != nil {
		writeConvError(w, err)
		return
	}
	items, err := m.FollowupsForAction(r.Context(), session)
	if err != nil {
		writeConvError(w, err)
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "followups": items})
}

// FollowupsForAction returns the durable follow-up rows visible to the given
// already-validated session. Callers must authenticate and validate session
// ownership before passing the ID.
func (m *Module) FollowupsForAction(ctx context.Context, sessionID string) ([]coretask.Followup, error) {
	rows, err := m.store.Query(ctx, followupSelect+` WHERE source_session_id=? OR child_session_id=? ORDER BY created_at,rowid`, sessionID, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []coretask.Followup{}
	for rows.Next() {
		f, err := readFollowup(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, f.Followup)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}
