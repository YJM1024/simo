package tasks

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

// A generated child's spec and queued work must point to that same child.
type followSpecID struct{ child *generatedTaskID }

func (s followSpecID) Match(v driver.Value) bool {
	return s.child.value != "" && v == "spec-"+s.child.value
}
func followCandidateTitle(u *taskUnit) *sqlmock.ExpectedQuery {
	return u.mock.ExpectQuery("SELECT title FROM sessions WHERE id=.*AND parent_id=.*AND archived=0").WithArgs("child", "parent")
}
func followParentOwner(u *taskUnit) {
	u.mock.ExpectQuery("SELECT owner_agent_id FROM sessions WHERE id=.*AND archived=0").WithArgs("parent").WillReturnRows(unitRows("owner", []driver.Value{"parent-agent"}))
}
func followOwnerOfExisting(u *taskUnit) {
	followParentOwner(u)
	followLiveCandidate(u, "child")
	followPriorChild(u, "child")
	u.mock.ExpectQuery("SELECT owner_agent_id FROM sessions WHERE id=").WithArgs("child").WillReturnRows(unitRows("owner", []driver.Value{"child-agent"}))
}

// The last completed receipt cannot accept new evidence. Exact duplicates can
// still reuse their original task without dispatching it a second time.
func followReusable(u *taskUnit, child driver.Value) *sqlmock.ExpectedQuery {
	return u.mock.ExpectQuery("SELECT t.id,f.summary FROM session_followups.*t.session_id=f.child_session_id.*task_followup_receipts r ON r.task_id=t.id AND r.attempt=t.attempt.*f.title=.*f.status='active'.*COALESCE.*r.closed,0.*=0.*OR f.summary=").WithArgs("parent", followIssue, child, followTitle, followSummary)
}
func expectFollowupWork(u *taskUnit, f followupRow, child driver.Value, owner string, now driver.Value, id *generatedTaskID, scenario string) {
	a := sqlmock.AnyArg()
	ref := f.SourceMessageID
	if ref == "" {
		ref = f.SourceTaskID
	}
	inputs, _ := json.Marshal([]string{followSummary, "来源：parent/" + ref})
	write := u.expectTaskSave(map[string]driver.Value{"id": id, "session_id": child, "title": followTitle, "goal": followTitle, "kind": "followup", "status": "queued", "payload": followTitle + "\n" + followSummary, "attempt": 1, "complexity": "C3", "inputs_json": string(inputs)})
	if scenario == "task insert failed" {
		write.WillReturnError(followReadErr)
		return
	}
	write.WillReturnResult(sqlmock.NewResult(0, 1))
	setOwner := u.mock.ExpectExec("UPDATE tasks SET executor_agent_id=").WithArgs(owner, id)
	if scenario == "owner write failed" {
		setOwner.WillReturnError(followReadErr)
		return
	}
	setOwner.WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectExec("DELETE FROM task_steps").WithArgs(id).WillReturnResult(sqlmock.NewResult(0, 0))
	step := u.mock.ExpectExec("INSERT INTO task_steps").WithArgs(a, id, 1, followTitle, "pending", "", "", 0, 0)
	if scenario == "steps insertion failed" {
		step.WillReturnError(followReadErr)
		return
	}
	step.WillReturnResult(sqlmock.NewResult(0, 1))
	msg := u.mock.ExpectExec("INSERT INTO messages.*'task'").WithArgs(a, child, followTitle+"\n"+followSummary, now, id)
	if scenario == "message insertion failed" {
		msg.WillReturnError(followReadErr)
	} else {
		msg.WillReturnResult(sqlmock.NewResult(0, 1))
	}
}

func TestUnitFollowupDispatchReusesOpenWorkAndConservesChildOwnership(t *testing.T) {
	const now int64 = 900
	for _, scenario := range []string{"new child", "existing child after receipt closed", "additional evidence", "same evidence", "source task", "cannot load parent", "cannot load child owner", "spec failure", "insert child failed", "receipt lookup failed", "note write failed", "task insert failed", "owner write failed", "steps insertion failed", "message insertion failed"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			f := followRecord()
			newChild := scenario == "new child" || scenario == "spec failure" || scenario == "insert child failed"
			if !newChild {
				f.candidate = "child"
			}
			if scenario == "source task" {
				f.SourceMessageID = ""
				f.SourceTaskID = "source-task"
			}
			id := &generatedTaskID{prefix: "task-"}
			cid := &generatedTaskID{prefix: "sess-"}
			a := sqlmock.AnyArg()
			var child driver.Value = "child"
			owner := "child-agent"
			if newChild {
				child = cid
				owner = "parent-agent"
			}
			wantErr := strings.Contains(scenario, "failed") || strings.Contains(scenario, "failure") || strings.HasPrefix(scenario, "cannot")
			var started []coretask.Task
			err := followTx(t, u, wantErr, func() {
				if scenario == "cannot load parent" {
					u.mock.ExpectQuery("SELECT owner_agent_id FROM sessions WHERE id=.*AND archived=0").WithArgs("parent").WillReturnError(followReadErr)
					return
				}
				if newChild {
					followParentOwner(u)
					followNoChild(u)
					u.mock.ExpectQuery("SELECT text FROM messages WHERE id=").WithArgs("m1", "parent").WillReturnRows(unitRows("text", []driver.Value{followGrant}))
					followPolicyRows(u, 0)
					insert := u.mock.ExpectExec("INSERT INTO sessions").WithArgs(cid, "parent", followTitle, now, "parent-agent")
					if scenario == "insert child failed" {
						insert.WillReturnError(followReadErr)
						return
					}
					insert.WillReturnResult(sqlmock.NewResult(0, 1))
					spec := u.mock.ExpectExec("INSERT INTO specs.*'draft'").WithArgs(followSpecID{cid}, cid, now, now, "parent-agent")
					if scenario == "spec failure" {
						spec.WillReturnError(followReadErr)
						return
					}
					spec.WillReturnResult(sqlmock.NewResult(0, 1))
				} else if scenario == "cannot load child owner" {
					followParentOwner(u)
					followLiveCandidate(u, "child")
					followPriorChild(u, "child")
					u.mock.ExpectQuery("SELECT owner_agent_id FROM sessions WHERE id=").WithArgs("child").WillReturnError(followReadErr)
					return
				} else {
					followOwnerOfExisting(u)
				}
				query := followReusable(u, child)
				switch scenario {
				case "receipt lookup failed":
					query.WillReturnError(followReadErr)
					return
				case "same evidence":
					query.WillReturnRows(unitRows("id summary", []driver.Value{"existing-task", followSummary}))
					return
				case "additional evidence", "note write failed":
					query.WillReturnRows(unitRows("id summary", []driver.Value{"existing-task", "旧线索"}))
					write := u.mock.ExpectExec("INSERT INTO messages.*'progress'").WithArgs(a, child, "跟进线索："+followSummary, now, "existing-task")
					if scenario == "note write failed" {
						write.WillReturnError(followReadErr)
					} else {
						write.WillReturnResult(sqlmock.NewResult(0, 1))
					}
					return
				default:
					query.WillReturnRows(unitRows("id summary"))
				}
				expectFollowupWork(u, f, child, owner, now, id, scenario)
			}, func(tx *sql.Tx) error {
				var err error
				started, err = u.dispatchFollowupTx(u.ctx, tx, &f, now)
				return err
			})
			u.quiet(t)
			if wantErr {
				if !errors.Is(err, followReadErr) || len(started) != 0 {
					t.Fatal(err, started)
				}
				return
			}
			wantChild := "child"
			if newChild {
				wantChild = cid.value
			}
			if f.ChildSessionID != wantChild || f.Status != "active" || f.ChildSessionID == "parent" {
				t.Fatal(f)
			}
			if scenario == "same evidence" || scenario == "additional evidence" {
				if f.TaskID != "existing-task" || len(started) != 0 {
					t.Fatal(f, started)
				}
				return
			}
			if len(started) != 1 {
				t.Fatal(started)
			}
			got := started[0]
			if got.ID != f.TaskID || id.value != got.ID || got.ExecutorAgentID != owner || got.SessionID != wantChild || got.Status != "queued" || len(got.Steps) != 1 || got.Steps[0].Title != followTitle || got.Steps[0].Status != "pending" {
				t.Fatal(f, got)
			}
			var sc struct {
				HistoryCount int
				Inputs       []string
			}
			if err := json.Unmarshal([]byte(got.ContextJSON), &sc); err != nil {
				t.Fatal(err)
			}
			if sc.HistoryCount != 0 || !reflect.DeepEqual(sc.Inputs, got.Inputs) {
				t.Fatal(sc, got.ContextJSON)
			}
		})
	}
}
func TestUnitFollowupApprovalDecisionUsesOriginalChildAndCurrentPolicy(t *testing.T) {
	for _, scenario := range []string{"confirm", "revoked", "missing parent", "plan relation unavailable", "policy unavailable", "activation fails", "reject", "reject absent", "reject query failed", "reject write failed", "ordinary plan cannot create child"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			f := followRecord()
			f.candidate = "child"
			f.Status = "pending"
			f.PlanID = "plan"
			plan := coretask.TaskPlan{ID: "plan", SessionID: "parent", Complexity: "C3", ChildSessionCount: 1, TaskCount: 1}
			wantErr := scenario != "confirm" && scenario != "reject" && scenario != "reject absent"
			var children []string
			var work []coretask.Task
			var linked *coretask.Followup
			err := followTx(t, u, wantErr, func() {
				read := u.mock.ExpectQuery("FROM session_followups WHERE plan_id=.*ORDER BY rowid LIMIT 1").WithArgs("plan")
				switch scenario {
				case "plan relation unavailable", "reject query failed":
					read.WillReturnError(followReadErr)
					return
				case "reject absent":
					read.WillReturnRows(followRows())
					return
				case "ordinary plan cannot create child":
					read.WillReturnRows(followRows())
					u.mock.ExpectExec("INSERT INTO sessions").WillReturnError(followReadErr)
					return
				default:
					read.WillReturnRows(followRows(f))
				}
				switch scenario {
				case "reject", "reject write failed":
					w := u.mock.ExpectExec("UPDATE session_followups SET status='rejected' WHERE plan_id=").WithArgs("plan")
					if scenario == "reject write failed" {
						w.WillReturnError(followReadErr)
					} else {
						w.WillReturnResult(sqlmock.NewResult(0, 2))
					}
					return
				case "revoked":
					followPolicyRows(u, 0, []driver.Value{"发票核对留在本会话", 90})
					return
				case "policy unavailable":
					u.mock.ExpectQuery("SELECT text,at FROM messages").WithArgs("parent", 0, 0).WillReturnError(followReadErr)
					return
				default:
					followPolicyRows(u, 0)
				}
				if scenario == "missing parent" {
					u.mock.ExpectQuery("SELECT owner_agent_id FROM sessions WHERE id=").WithArgs("parent").WillReturnError(followReadErr)
					return
				}
				followOwnerOfExisting(u)
				followReusable(u, "child").WillReturnRows(unitRows("id summary", []driver.Value{"worker", followSummary}))
				w := u.mock.ExpectExec("UPDATE session_followups SET status='active',task_id=.*child_session_id=.*WHERE plan_id=").WithArgs("worker", "child", "plan")
				if scenario == "activation fails" {
					w.WillReturnError(followReadErr)
				} else {
					w.WillReturnResult(sqlmock.NewResult(0, 2))
				}
			}, func(tx *sql.Tx) error {
				var err error
				if strings.HasPrefix(scenario, "reject") {
					linked, err = rejectFollowupTx(u.ctx, tx, plan.ID)
				} else {
					children, work, linked, err = u.materializeConfirmedPlanTx(u.ctx, tx, plan, 100)
				}
				return err
			})
			u.quiet(t)
			switch scenario {
			case "confirm":
				if len(work) != 0 || !reflect.DeepEqual(children, []string{"child"}) || linked == nil || linked.Status != "active" || linked.TaskID != "worker" {
					t.Fatal(children, work, linked)
				}
			case "reject":
				if linked == nil || linked.Status != "rejected" || linked.PlanID != "plan" || linked.TaskID != "" {
					t.Fatal(linked)
				}
			case "reject absent":
				if linked != nil {
					t.Fatal(linked)
				}
			case "revoked":
				followConvCode(t, err, "followup_local_only")
			default:
				if !errors.Is(err, followReadErr) {
					t.Fatal(err)
				}
			}
		})
	}
}

// The proposal must stop at the first failed check or write; the mock allows
// no subsequent dispatch, event record or confirmation message in that case.
func expectFollowupProposal(u *taskUnit, r coretask.FollowupRequest, scenario string) (fails bool) {
	u.mock.ExpectQuery("FROM session_followups WHERE source_session_id=.*AND event_key=").WithArgs("parent", "message/m1").WillReturnRows(followRows())
	u.mock.ExpectQuery("SELECT 1 FROM sessions WHERE id=.*AND archived=0").WithArgs("parent").WillReturnRows(unitRows("one", []driver.Value{1}))
	if scenario == "invalid source" {
		u.mock.ExpectQuery("SELECT text,at FROM messages WHERE id=").WithArgs("m1", "parent").WillReturnError(followReadErr)
		return true
	}
	followUserSource(u, followGrant)
	followPolicyRows(u, 0)
	if scenario == "bad candidate" {
		u.mock.ExpectQuery("SELECT id FROM sessions WHERE id=.*AND parent_id=").WithArgs("child", "parent").WillReturnError(followReadErr)
		return true
	}
	followLiveCandidate(u, "child")
	followPriorChild(u, "child")
	actualTitle := followCandidateTitle(u)
	switch scenario {
	case "destination unavailable":
		actualTitle.WillReturnError(followReadErr)
		return true
	case "named destination mismatch":
		actualTitle.WillReturnRows(unitRows("title", []driver.Value{"差旅审批"}))
		return true
	default:
		actualTitle.WillReturnRows(unitRows("title", []driver.Value{followTitle}))
	}
	if r.ContinueWithinScope {
		scope := u.mock.ExpectQuery("SELECT EXISTS.*session_followups WHERE source_session_id=.*AND issue_key=.*AND title=.*AND child_session_id=.*AND status='active'").WithArgs("parent", followIssue, followTitle, "child")
		if scenario == "scope unavailable" {
			scope.WillReturnError(followReadErr)
			return true
		}
		scope.WillReturnRows(unitRows("inScope", []driver.Value{scenario == "same scope"}))
	}
	decision := u.mock.ExpectQuery("FROM session_followups WHERE source_session_id=.*AND issue_key=.*AND title=").WithArgs("parent", followIssue, followTitle)
	switch scenario {
	case "decision read failed":
		decision.WillReturnError(followReadErr)
		return true
	case "reopen rejected", "older than refusal", "reopen source read failed":
		old := followRecord()
		old.Status, old.PlanID = "rejected", "refused-plan"
		decision.WillReturnRows(followRows(old))
		fresh := u.mock.ExpectQuery("SELECT m.text, m.at>p.decided_at FROM messages m JOIN task_plans").WithArgs("refused-plan", "m1", "parent")
		if scenario == "reopen source read failed" {
			fresh.WillReturnError(followReadErr)
			return true
		}
		fresh.WillReturnRows(unitRows("text newer", []driver.Value{followGrant, scenario == "reopen rejected"}))
	default:
		decision.WillReturnRows(followRows())
	}
	a := sqlmock.AnyArg()
	switch scenario {
	case "older than refusal":
		u.mock.ExpectExec("INSERT INTO session_followups").WithArgs(a, "parent", "message/m1", "m1", "", followIssue, followTitle, followSummary, "child", "", "", "refused-plan", "rejected", a).WillReturnResult(sqlmock.NewResult(0, 1))
	case "different scope":
		pid := &generatedTaskID{prefix: "plan-"}
		u.mock.ExpectExec("INSERT INTO task_plans").WithArgs(pid, "parent", "C3", "pending", a, `["收到第二张发票"]`, "[]", "[]", followTitle+"\n"+followSummary, 1, 0, 0, a, a).WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectExec("INSERT INTO messages.*'confirmation'").WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectExec("INSERT INTO session_followups").WithArgs(a, "parent", "message/m1", "m1", "", followIssue, followTitle, followSummary, "child", "", "", pid, "pending", a).WillReturnResult(sqlmock.NewResult(0, 1))
	default:
		followOwnerOfExisting(u)
		receipt := followReusable(u, "child")
		if scenario == "dispatch error" {
			receipt.WillReturnError(followReadErr)
			return true
		}
		receipt.WillReturnRows(unitRows("id summary", []driver.Value{"worker", followSummary}))
		add := u.mock.ExpectExec("INSERT INTO session_followups").WithArgs(a, "parent", "message/m1", "m1", "", followIssue, followTitle, followSummary, "child", "child", "worker", "", "active", a)
		if scenario == "ledger write failed" {
			add.WillReturnError(followReadErr)
			return true
		}
		add.WillReturnResult(sqlmock.NewResult(0, 1))
	}
	return false
}

func TestUnitFollowupActiveEvidenceRequiresMatchingGrantOrExplicitContinuation(t *testing.T) {
	for _, scenario := range []string{"authorized", "same scope", "different scope", "scope unavailable", "reopen rejected", "older than refusal", "reopen source read failed", "ledger write failed", "dispatch error", "invalid source", "decision read failed", "bad candidate", "destination unavailable", "named destination mismatch"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			r := followReq()
			r.ExistingChildID = "child"
			r.AuthorizationText = followGrant
			r.ContinueWithinScope = scenario == "same scope" || scenario == "different scope" || scenario == "scope unavailable"
			r.Authorized = !r.ContinueWithinScope
			u.mock.ExpectBegin()
			wantErr := expectFollowupProposal(u, r, scenario)
			if wantErr {
				u.mock.ExpectRollback()
			} else {
				u.mock.ExpectCommit()
			}
			got, err := u.ProposeFollowup(u.ctx, r)
			if wantErr {
				if scenario == "named destination mismatch" {
					followConvCode(t, err, "followup_target_conflict")
				} else if !errors.Is(err, followReadErr) {
					t.Fatal(err)
				}
				if got != (coretask.Followup{}) {
					t.Fatal(got, err)
				}
				u.quiet(t)
				return
			}
			switch scenario {
			case "older than refusal":
				if got.Status != "rejected" || got.PlanID != "refused-plan" || got.TaskID != "" {
					t.Fatal(got)
				}
				requireFollowEvents(t, u, eventlog.TypeFollowupUpdated)
			case "different scope":
				if got.Status != "pending" || got.PlanID == "" || got.TaskID != "" {
					t.Fatal(got)
				}
				requireFollowEvents(t, u, eventlog.TypeFollowupUpdated, eventlog.TypeMessageCreated)
			default:
				if err != nil || got.Status != "active" || got.TaskID != "worker" || got.ChildSessionID != "child" || got.PlanID != "" {
					t.Fatal(got, err)
				}
				requireFollowEvents(t, u, eventlog.TypeFollowupUpdated)
			}
		})
	}
}

func TestUnitFollowupDecisionCannotStartWorkAfterChildWasArchived(t *testing.T) {
	u := taskUnitFixture(t)
	f := followRecord()
	f.candidate = "archived"
	f.PlanID = "plan-pending"
	f.Status = "pending"
	var work []coretask.Task
	err := followTx(t, u, true, func() {
		u.mock.ExpectQuery("FROM session_followups WHERE plan_id=").WithArgs(f.PlanID).WillReturnRows(followRows(f))
		followPolicyRows(u, 0)
		followParentOwner(u)
		u.mock.ExpectQuery("SELECT id FROM sessions WHERE id=.*AND parent_id=.*AND archived=0").WithArgs("archived", "parent").WillReturnRows(unitRows("id"))
	}, func(tx *sql.Tx) error {
		var err error
		_, work, _, err = u.materializeConfirmedPlanTx(u.ctx, tx, coretask.TaskPlan{ID: f.PlanID, SessionID: "parent"}, 10)
		return err
	})
	if !errors.Is(err, sql.ErrNoRows) || len(work) != 0 {
		t.Fatal(err, work)
	}
	u.quiet(t)
}

func TestUnitFollowupStartsOnlyChildTaskAfterProgressRecordCommits(t *testing.T) {
	for _, commit := range []bool{true, false} {
		name := "commit"
		if !commit {
			name = "rollback"
		}
		t.Run(name, func(t *testing.T) {
			u := taskUnitFixture(t)
			r := followReq()
			r.SourceMessageID = ""
			r.SourceTaskID = "source"
			r.Attempt = 2
			r.EventID = "last-step"
			r.Authorized = true
			r.AuthorizationText = followGrant
			f := followRecord()
			f.SourceMessageID = ""
			f.SourceTaskID = "source"
			id := &generatedTaskID{prefix: "task-"}
			now := sqlmock.AnyArg()
			u.mock.ExpectBegin()
			u.mock.ExpectQuery("FROM session_followups WHERE source_session_id=.*AND event_key=").WithArgs("parent", "task/source/2/last-step").WillReturnRows(followRows())
			u.mock.ExpectQuery("SELECT 1 FROM sessions WHERE id=.*AND archived=0").WithArgs("parent").WillReturnRows(unitRows("one", []driver.Value{1}))
			u.mock.ExpectQuery("SELECT created_at FROM tasks WHERE id=.*AND session_id=.*AND status='running' AND attempt=").WithArgs("source", "parent", 2).WillReturnRows(unitRows("at", []driver.Value{22}))
			followPolicyRows(u, 0)
			u.mock.ExpectQuery("SELECT p.request_text FROM task_plans.*p.status='confirmed'").WithArgs("source", "parent").WillReturnRows(unitRows("source", []driver.Value{followGrant}))
			followPriorChild(u, "child")
			followCandidateTitle(u).WillReturnRows(unitRows("title", []driver.Value{followTitle}))
			u.mock.ExpectQuery("FROM session_followups WHERE source_session_id=.*AND issue_key=.*AND title=").WithArgs("parent", followIssue, followTitle).WillReturnRows(followRows())
			followOwnerOfExisting(u)
			followReusable(u, "child").WillReturnRows(unitRows("task summary"))
			expectFollowupWork(u, f, "child", "child-agent", now, id, "")
			u.mock.ExpectExec("INSERT INTO session_followups").WithArgs(sqlmock.AnyArg(), "parent", "task/source/2/last-step", "", "source", followIssue, followTitle, followSummary, "child", "child", id, "", "active", now).WillReturnResult(sqlmock.NewResult(0, 1))
			if commit {
				u.mock.ExpectCommit()
			} else {
				u.mock.ExpectCommit().WillReturnError(followReadErr)
			}
			result, err := u.ProposeFollowup(u.ctx, r)
			u.mu.Lock()
			active := u.active[id.value]
			activeCount := len(u.active)
			u.mu.Unlock()
			if !commit {
				if !errors.Is(err, followReadErr) || result != (coretask.Followup{}) || activeCount != 0 {
					t.Fatal(result, err, activeCount)
				}
				u.quiet(t)
				return
			}
			if err != nil || result.ChildSessionID != "child" || result.TaskID != id.value || result.SourceTaskID != "source" || result.SourceMessageID != "" || activeCount != 1 || active == nil || active.attempt != 1 {
				t.Fatal(result, active, activeCount, err)
			}
			requireFollowEvents(t, u, eventlog.TypeFollowupUpdated, eventlog.TypeTaskCreated)
			created := u.recorded.items[1].payload
			if created["id"] != id.value || created["sessionId"] != "child" || created["executorAgentId"] != "child-agent" {
				t.Fatal(created)
			}
		})
	}
}
