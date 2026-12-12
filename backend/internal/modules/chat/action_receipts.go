package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"
	"time"

	coreaction "simo/internal/core/action"
	"simo/internal/platform/clock"
)

type explicitActionKey struct{}
type validatedViewAction struct{}

type actionReplay struct{ json.RawMessage }

func migrateActionReceipts(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `CREATE TABLE action_execution_receipts (
  request_key TEXT PRIMARY KEY, request_hash TEXT NOT NULL,
  created_at INTEGER NOT NULL, response_json TEXT NOT NULL DEFAULT ''
 )`)
	return err
}

// Explicit operation IDs survive a retry or restart. Views and team messages
// have their own receipts, which also check the current page or membership.
func (m *Module) executeAction(ctx context.Context, sessionID, name string, args map[string]any) (any, error) {
	if (name == "permission.approve" || name == "permission.deny") && ctx.Value(localDecisionKey{}) != true {
		return nil, &actionError{Code: "HUMAN_DECISION_REQUIRED", Message: "审批决定需要用户通过本机接口提交", Status: http.StatusForbidden}
	}
	inView := ctx.Value(validatedViewAction{}) == true
	operator := ctx.Value(localDecisionKey{}) == true
	// Some original operator commands have a global mode. Only absence
	// of both selectors may enter it. An empty or foreign model scope never
	// falls back to that mode.
	switch name {
	case "task.list", "task.get", "task.cancel", "task.retry", "schedule.list", "session.decisions":
		_, scoped := args["sessionId"]
		_, legacy := args["session"]
		if operator && !inView && !scoped && !legacy {
			sessionID = ""
		} else if strings.TrimSpace(sessionID) == "" {
			return nil, scheduleActionNotFound()
		}
	}
	_, explicit := args["idempotencyKey"]
	def, ok := coreaction.Find(name)
	if !explicit || !ok || def.ReadOnly || def.DirectRestriction() != "" || def.Risk >= "R3" || (inView && !operator) {
		return m.dispatchAction(ctx, sessionID, name, args)
	}
	switch name {
	case "team.message.send", "team.trigger.create", "permission.approve", "permission.deny":
		return m.dispatchAction(ctx, sessionID, name, args)
	}
	actor := "agent:"
	if operator {
		actor = "operator:"
	}
	input := maps.Clone(args)
	if inView {
		delete(input, "source")
	}
	// The view validator fills the canonical ID before dispatch. An
	// equivalent alias may be omitted from the hash, never a conflicting ID.
	for _, alias := range []string{"taskId", "workflowId"} {
		if id := stringArg(input, "id"); id != "" && stringArg(input, alias) == id &&
			(alias == "taskId" && strings.HasPrefix(name, "task.") || alias == "workflowId" && strings.HasPrefix(name, "workflow.")) {
			delete(input, alias)
		}
	}
	key, fingerprint, err := actionRequestIdentity(sessionID, actor+name, input, m.currentPermissions(sessionID))
	if err != nil {
		return nil, err
	}
	delete(input, "idempotencyKey")
	ctx = context.WithValue(ctx, explicitActionKey{}, true)
	return m.performActionOnce(ctx, key, fingerprint, func() (any, error) { return m.dispatchAction(ctx, sessionID, name, input) })
}

func (m *Module) performActionOnce(ctx context.Context, key, fingerprint string, run func() (any, error)) (any, error) {
	// Serialize local duplicates without holding the SQLite writer across an
	// action. In another process a durable, unfinished claim means unknown.
	lock := &m.actionLocks[int(key[0])%len(m.actionLocks)]
	lock.Lock()
	defer lock.Unlock()
	var claimed bool
	var prior, result string
	err := m.store.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO action_execution_receipts(request_key,request_hash,created_at) VALUES(?,?,?) ON CONFLICT(request_key) DO NOTHING`, key, fingerprint, clock.NowUnixMilli())
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		claimed = n == 1
		if claimed {
			return nil
		}
		return tx.QueryRowContext(ctx, "SELECT request_hash,response_json FROM action_execution_receipts WHERE request_key=?", key).Scan(&prior, &result)
	})
	if err != nil {
		return nil, &actionError{Code: "ACTION_RECEIPT_UNAVAILABLE", Message: "暂时无法核对动作，请稍后重试", Status: http.StatusServiceUnavailable}
	}
	unknown := &actionError{Code: "ACTION_OUTCOME_UNKNOWN", Message: "动作结果尚未核实，请查看当前状态，避免重复执行", Status: http.StatusConflict}
	if !claimed {
		if prior != fingerprint {
			return nil, &actionError{Code: "ACTION_KEY_CONFLICT", Message: "该幂等键已用于不同参数", Status: http.StatusConflict}
		}
		if result == "" || !json.Valid([]byte(result)) {
			return nil, unknown
		}
		return actionReplay{json.RawMessage(result)}, nil
	}
	data, runErr := run()
	var rejected *actionError
	// Release only definitive precondition failures. Interrupted or uncertain
	// writes retain their claim even if the request has disconnected.
	invalid := errors.As(runErr, &rejected) && rejected.Status < 500 && !strings.Contains(rejected.Code, "UNKNOWN")
	if runErr != nil && !invalid {
		return nil, runErr
	}
	var raw []byte
	if runErr == nil {
		raw, err = json.Marshal(data)
		if err != nil {
			return nil, unknown
		}
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err = m.store.Write(save, func(tx *sql.Tx) error {
		var res sql.Result
		var err error
		if invalid {
			res, err = tx.ExecContext(save, "DELETE FROM action_execution_receipts WHERE request_key=? AND response_json=''", key)
		} else {
			res, err = tx.ExecContext(save, "UPDATE action_execution_receipts SET response_json=? WHERE request_key=? AND response_json=''", string(raw), key)
		}
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n != 1 {
			return unknown
		}
		return nil
	})
	if err != nil {
		return nil, unknown
	}
	return data, runErr
}
