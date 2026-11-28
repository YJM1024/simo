package tasks

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

const (
	followCols    = "id session msg sourceTask child task plan title summary status issue candidate"
	followGrant   = "允许自行创建子会话跟进发票"
	followTitle   = "发票核对"
	followIssue   = "invoice"
	followSummary = "收到第二张发票"
)

var followReadErr = errors.New("follow-up record unavailable")

func followReq() coretask.FollowupRequest {
	return coretask.FollowupRequest{SourceSessionID: "parent", SourceMessageID: "m1", IssueKey: followIssue, Title: followTitle, Summary: followSummary}
}
func followRecord() followupRow {
	return followupRow{Followup: coretask.Followup{ID: "old", SourceSessionID: "parent", SourceMessageID: "m1", Title: followTitle, Summary: followSummary}, issue: followIssue}
}
func followRows(fs ...followupRow) *sqlmock.Rows {
	rows := unitRows(followCols)
	for _, f := range fs {
		rows.AddRow(f.ID, f.SourceSessionID, f.SourceMessageID, f.SourceTaskID, f.ChildSessionID, f.TaskID, f.PlanID, f.Title, f.Summary, f.Status, f.issue, f.candidate)
	}
	return rows
}
func followPolicyRows(u *taskUnit, cutoff int64, rows ...[]driver.Value) {
	u.mock.ExpectQuery("SELECT text,at FROM messages WHERE session_id=.*AND role='user' AND internal=0.*ORDER BY at DESC").WithArgs("parent", cutoff, cutoff).WillReturnRows(unitRows("text at", rows...))
}
func followUserSource(u *taskUnit, text string) {
	u.mock.ExpectQuery("SELECT text,at FROM messages WHERE id=.*AND session_id=.*AND role='user' AND internal=0").WithArgs("m1", "parent").WillReturnRows(unitRows("text at", []driver.Value{text, 20}))
}
func followLiveCandidate(u *taskUnit, child string) {
	u.mock.ExpectQuery("SELECT id FROM sessions WHERE id=.*AND parent_id=.*AND archived=0").WithArgs(child, "parent").WillReturnRows(unitRows("id", []driver.Value{child}))
}
func followPriorChild(u *taskUnit, child string) {
	rows := unitRows("id")
	if child != "" {
		rows.AddRow(child)
	}
	u.mock.ExpectQuery("SELECT s.id FROM session_followups.*f.issue_key=.*AND s.parent_id=f.source_session_id AND s.archived=0").WithArgs("parent", followIssue).WillReturnRows(rows)
}
func followNoChild(u *taskUnit) {
	followPriorChild(u, "")
	u.mock.ExpectQuery("SELECT id FROM sessions WHERE parent_id=.*AND title=.*AND archived=0").WithArgs("parent", followTitle).WillReturnRows(unitRows("id"))
}
func followTx(t *testing.T, u *taskUnit, wantErr bool, prepare func(), run func(*sql.Tx) error) error {
	t.Helper()
	u.mock.ExpectBegin()
	prepare()
	if wantErr {
		u.mock.ExpectRollback()
	} else {
		u.mock.ExpectCommit()
	}
	err := u.store.Write(u.ctx, run)
	if (err != nil) != wantErr {
		t.Fatalf("transaction returned %v, want error %v", err, wantErr)
	}
	return err
}
func followConvCode(t *testing.T, err error, code string) {
	t.Helper()
	var conv *ConvError
	if !errors.As(err, &conv) || conv.Code != code {
		t.Fatalf("expected %s, got %v", code, err)
	}
}
func TestUnitFollowupScopeResolvesTheIssueAtInstructionTime(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		known      [][]driver.Value
		applies    bool
	}{
		{"all", "所有任务留在当前会话", nil, true}, {"title", "请将发票核对留在当前会话", nil, true}, {"issue key", "INVOICE 留在本会话", nil, true},
		{"previous title", "请让收据检查留在本会话", [][]driver.Value{{"receipt", "收据检查"}, {followIssue, followTitle}}, false},
		{"previous title for this issue", "票据归集留在当前会话", [][]driver.Value{{followIssue, "票据归集"}}, true},
		{"only other issue", "这件事留在本会话", [][]driver.Value{{"receipt", "收据检查"}}, false},
		{"single match", "这个事项留在本会话", [][]driver.Value{{followIssue, followTitle}}, true},
		{"ambiguous", "这件事留在本会话", [][]driver.Value{{followIssue, followTitle}, {"receipt", "收据检查"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := taskUnitFixture(t)
			followTx(t, u, false, func() {
				if tc.known != nil {
					u.mock.ExpectQuery("SELECT DISTINCT f.issue_key,f.title FROM session_followups.*COALESCE.*<=").WithArgs("parent", int64(41)).WillReturnRows(unitRows("issue title", tc.known...))
				}
			}, func(tx *sql.Tx) error {
				yes, err := followupScopeApplies(u.ctx, tx, "parent", followIssue, followTitle, tc.text, 41)
				if err == nil && yes != tc.applies {
					t.Errorf("scope for %q: %v", tc.text, yes)
				}
				return err
			})
		})
	}
}
func TestUnitFollowupAuthorityUsesCurrentUserDecisionAndExactSource(t *testing.T) {
	for _, tc := range []string{"message grant", "message local", "revoked", "not authorized", "missing user", "confirmed source", "no confirmed source", "different approved text", "prior same issue", "prior different goal", "after source cutoff", "cutoff local", "policy unavailable", "bound lookup unavailable"} {
		t.Run(tc, func(t *testing.T) {
			u := taskUnitFixture(t)
			r := followReq()
			r.Authorized = true
			r.AuthorizationText = followGrant
			taskSource := tc == "confirmed source" || tc == "no confirmed source" || tc == "different approved text"
			if taskSource {
				r.SourceTaskID = "source-task"
				r.SourceMessageID = ""
				r.Attempt = 3
			}
			wantErr := tc == "message local" || tc == "revoked" || tc == "cutoff local" || tc == "missing user" || tc == "policy unavailable" || tc == "bound lookup unavailable"
			var allowed bool
			err := followTx(t, u, wantErr, func() {
				switch {
				case tc == "missing user":
					u.mock.ExpectQuery("SELECT text,at FROM messages WHERE id").WithArgs("m1", "parent").WillReturnRows(unitRows("text at"))
					return
				case taskSource:
					u.mock.ExpectQuery("SELECT created_at FROM tasks WHERE id=.*AND session_id=.*AND status='running' AND attempt=").WithArgs("source-task", "parent", 3).WillReturnRows(unitRows("created", []driver.Value{20}))
				case tc == "message local":
					followUserSource(u, "发票核对只在本会话处理")
					return
				case tc == "message grant":
					followUserSource(u, followGrant)
				default:
					followUserSource(u, "收到明细")
				}
				switch tc {
				case "policy unavailable":
					u.mock.ExpectQuery("SELECT text,at FROM messages WHERE session_id").WithArgs("parent", 0, 0).WillReturnError(followReadErr)
					return
				case "revoked":
					followPolicyRows(u, 0, []driver.Value{"收到明细", 22}, []driver.Value{"发票核对留在本会话", 21})
					return
				default:
					followPolicyRows(u, 0)
				}
				switch tc {
				case "message grant":
					return
				case "not authorized":
					r.Authorized = false
					return
				case "confirmed source", "no confirmed source", "different approved text":
					rows := unitRows("grant")
					if tc == "confirmed source" {
						rows.AddRow(followGrant)
					} else if tc == "different approved text" {
						rows.AddRow("请在已有报告子会话继续")
					}
					u.mock.ExpectQuery("SELECT p.request_text FROM task_plans.*p.status='confirmed'.*NOT EXISTS").WithArgs("source-task", "parent").WillReturnRows(rows)
				case "cutoff local":
					followPolicyRows(u, 20, []driver.Value{"发票核对留在本会话", 19})
				case "after source cutoff":
					followPolicyRows(u, 20)
				default:
					followPolicyRows(u, 20, []driver.Value{followTitle + followGrant, 15})
					q := u.mock.ExpectQuery("SELECT EXISTS.*JOIN messages.*f.title=.*f.status='active'.*m.internal=0").WithArgs("parent", followIssue, followTitle, followGrant)
					if tc == "bound lookup unavailable" {
						q.WillReturnError(followReadErr)
					} else {
						q.WillReturnRows(unitRows("bound", []driver.Value{tc == "prior same issue"}))
					}
				}
			}, func(tx *sql.Tx) error {
				var err error
				allowed, _, err = checkFollowupSource(u.ctx, tx, r)
				return err
			})
			want := tc == "message grant" || tc == "confirmed source" || tc == "prior same issue"
			if allowed != want {
				t.Fatalf("authority = %v; want %v", allowed, want)
			}
			switch tc {
			case "message local", "revoked", "cutoff local":
				followConvCode(t, err, "followup_local_only")
			case "missing user":
				if !errors.Is(err, sql.ErrNoRows) {
					t.Fatal(err)
				}
			case "policy unavailable", "bound lookup unavailable":
				if !errors.Is(err, followReadErr) {
					t.Fatal(err)
				}
			}
			u.quiet(t)
		})
	}
}
func TestUnitFollowupCandidateNeverFallsBackFromAnInvalidExplicitTarget(t *testing.T) {
	for _, tc := range []string{"archived or wrong parent", "conflicting issue", "matching target", "first explicit target", "historical owner", "named child", "eligible new child", "reuse required", "task allows new child", "lookup failed", "source disappeared", "policy unavailable", "plan inaccessible"} {
		t.Run(tc, func(t *testing.T) {
			u := taskUnitFixture(t)
			f := followRecord()
			var child string
			wantErr := map[string]bool{"archived or wrong parent": true, "conflicting issue": true, "reuse required": true, "lookup failed": true, "source disappeared": true, "policy unavailable": true, "plan inaccessible": true}[tc]
			err := followTx(t, u, wantErr, func() {
				switch tc {
				case "archived or wrong parent":
					f.candidate = "requested"
					u.mock.ExpectQuery("SELECT id FROM sessions WHERE id=.*AND parent_id=.*archived=0").WithArgs("requested", "parent").WillReturnRows(unitRows("id"))
					return
				case "conflicting issue", "matching target":
					f.candidate = "requested"
					followLiveCandidate(u, "requested")
					if tc == "matching target" {
						followPriorChild(u, "requested")
					} else {
						followPriorChild(u, "another")
					}
					return
				case "first explicit target":
					f.candidate = "requested"
					followLiveCandidate(u, "requested")
					followPriorChild(u, "")
					return
				case "historical owner":
					followPriorChild(u, "previous")
					return
				case "named child":
					followPriorChild(u, "")
					u.mock.ExpectQuery("SELECT id FROM sessions WHERE parent_id=.*AND title=.*AND archived=0").WithArgs("parent", followTitle).WillReturnRows(unitRows("id", []driver.Value{"named"}))
					return
				case "lookup failed":
					u.mock.ExpectQuery("SELECT s.id FROM session_followups").WithArgs("parent", followIssue).WillReturnError(followReadErr)
					return
				}
				followNoChild(u)
				if tc == "task allows new child" || tc == "plan inaccessible" {
					f.SourceMessageID = ""
					f.SourceTaskID = "progress"
					q := u.mock.ExpectQuery("SELECT p.request_text FROM task_plans").WithArgs("progress", "parent")
					if tc == "plan inaccessible" {
						q.WillReturnError(followReadErr)
						return
					}
					q.WillReturnRows(unitRows("grant"))
				} else {
					q := u.mock.ExpectQuery("SELECT text FROM messages WHERE id=.*AND session_id=.*role='user' AND internal=0").WithArgs("m1", "parent")
					if tc == "source disappeared" {
						q.WillReturnRows(unitRows("text"))
						return
					}
					text := followGrant
					if tc == "reuse required" {
						text = "只复用发票子会话不要新建"
					}
					q.WillReturnRows(unitRows("text", []driver.Value{text}))
				}
				if tc == "policy unavailable" {
					u.mock.ExpectQuery("SELECT text,at FROM messages").WithArgs("parent", 0, 0).WillReturnError(followReadErr)
				} else {
					followPolicyRows(u, 0)
				}
			}, func(tx *sql.Tx) error { var err error; child, err = followupCandidate(u.ctx, tx, f); return err })
			want := map[string]string{"matching target": "requested", "first explicit target": "requested", "historical owner": "previous", "named child": "named"}[tc]
			if child != want {
				t.Fatalf("selected %q, want %q", child, want)
			}
			switch tc {
			case "conflicting issue":
				followConvCode(t, err, "followup_target_conflict")
			case "reuse required":
				followConvCode(t, err, "followup_reuse_only")
			case "archived or wrong parent", "source disappeared":
				if !errors.Is(err, sql.ErrNoRows) {
					t.Fatal(err)
				}
			case "lookup failed", "policy unavailable", "plan inaccessible":
				if !errors.Is(err, followReadErr) {
					t.Fatal(err)
				}
			}
			u.quiet(t)
		})
	}
}
func TestUnitFollowupListReturnsOnlyBothEndsOfTheSessionRelation(t *testing.T) {
	for _, scenario := range []string{"source and child", "missing session", "read failure", "invalid row", "iteration failure"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			r := httptest.NewRequest("GET", "/api/sessions/parent/followups", nil)
			rec := httptest.NewRecorder()
			f := followRecord()
			f.Status = "active"
			f.ChildSessionID = "child"
			f.TaskID = "task-in-child"
			other := f
			other.SourceSessionID = "grandparent"
			other.ChildSessionID = "parent"
			other.ID = "incoming"
			if scenario != "missing session" {
				r.SetPathValue("id", "parent")
				q := u.mock.ExpectQuery("FROM session_followups WHERE source_session_id=.*OR child_session_id=.*ORDER BY created_at,rowid").WithArgs("parent", "parent")
				switch scenario {
				case "read failure":
					q.WillReturnError(followReadErr)
				case "invalid row":
					q.WillReturnRows(unitRows("id", []driver.Value{"wrong-shape"}))
				case "iteration failure":
					q.WillReturnRows(followRows(f, other).RowError(1, followReadErr))
				default:
					q.WillReturnRows(followRows(f, other))
				}
			}
			u.handleFollowups(rec, r)
			var body struct {
				OK        bool
				Followups []coretask.Followup
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if scenario == "source and child" {
				if rec.Code != 200 || !body.OK || !reflect.DeepEqual(body.Followups, []coretask.Followup{f.Followup, other.Followup}) {
					t.Fatal(rec.Body.String())
				}
			} else if rec.Code < 400 || body.OK || len(body.Followups) != 0 {
				t.Fatal(rec.Code, rec.Body.String())
			}
			u.quiet(t)
		})
	}
}

func requireFollowEvents(t *testing.T, u *taskUnit, types ...string) {
	t.Helper()
	var got []string
	for _, item := range u.recorded.items {
		got = append(got, item.kind)
	}
	if !reflect.DeepEqual(got, types) {
		t.Fatalf("events %v, expected %v", got, types)
	}
}

func expectPriorFollowupDecision(u *taskUnit, old *followupRow, scenario string) {
	prior := u.mock.ExpectQuery("FROM session_followups WHERE source_session_id=.*AND event_key=").WithArgs("parent", "message/m1")
	switch scenario {
	case "record query failed":
		prior.WillReturnError(followReadErr)
		u.mock.ExpectRollback()
		return
	case "replay":
		prior.WillReturnRows(followRows(*old))
		u.mock.ExpectCommit()
		return
	}
	prior.WillReturnRows(followRows())
	live := u.mock.ExpectQuery("SELECT 1 FROM sessions WHERE id=.*AND archived=0").WithArgs("parent")
	if scenario == "archived parent" {
		live.WillReturnRows(unitRows("one"))
		u.mock.ExpectRollback()
		return
	}
	live.WillReturnRows(unitRows("one", []driver.Value{1}))
	followUserSource(u, "补充材料")
	followPolicyRows(u, 0)
	child, childCount := "child", 0
	if scenario == "new pending child" {
		child, childCount = "", 1
		followNoChild(u)
		u.mock.ExpectQuery("SELECT text FROM messages WHERE id=").WithArgs("m1", "parent").WillReturnRows(unitRows("text", []driver.Value{"补充材料"}))
		followPolicyRows(u, 0)
	} else {
		followPriorChild(u, child)
	}
	previous := u.mock.ExpectQuery("FROM session_followups WHERE source_session_id=.*AND issue_key=.*AND title=").WithArgs("parent", followIssue, followTitle)
	a := sqlmock.AnyArg()
	switch scenario {
	case "new pending", "new pending child", "commit fails", "plan creation failed":
		previous.WillReturnRows(followRows())
		planID, messageID := &generatedTaskID{prefix: "plan-"}, &generatedTaskID{prefix: "msg-"}
		create := u.mock.ExpectExec("INSERT INTO task_plans").WithArgs(planID, "parent", "C3", "pending", messageID, `["收到第二张发票"]`, "[]", "[]", followTitle+"\n"+followSummary, 1, childCount, 0, a, a)
		if scenario == "plan creation failed" {
			create.WillReturnError(followReadErr)
			u.mock.ExpectRollback()
			return
		}
		create.WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectExec("INSERT INTO messages.*'confirmation'").WithArgs(messageID, "parent", a, a).WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectExec("INSERT INTO session_followups").WithArgs(a, "parent", "message/m1", "m1", "", followIssue, followTitle, followSummary, child, "", "", planID, "pending", a).WillReturnResult(sqlmock.NewResult(0, 1))
		commit := u.mock.ExpectCommit()
		if scenario == "commit fails" {
			commit.WillReturnError(followReadErr)
		}
		return
	case "prior pending":
		old.Summary = followSummary
	case "prior rejected":
		old.Status = "rejected"
	}
	previous.WillReturnRows(followRows(*old))
	if old.Status == "pending" && old.Summary != followSummary && !expectFollowupCardEvidence(u, scenario) {
		u.mock.ExpectRollback()
		return
	}
	u.mock.ExpectExec("INSERT INTO session_followups").WithArgs(a, "parent", "message/m1", "m1", "", followIssue, followTitle, followSummary, child, "", "", old.PlanID, old.Status, a).WillReturnResult(sqlmock.NewResult(0, 1))
	u.mock.ExpectCommit()
}

func expectFollowupCardEvidence(u *taskUnit, scenario string) bool {
	q := u.mock.ExpectQuery("FROM task_plans WHERE session_id = . AND id = .").WithArgs("parent", "plan-retained")
	if scenario == "plan unavailable" {
		q.WillReturnError(followReadErr)
		return false
	}
	steps := `["已知线索"]`
	if scenario == "same evidence" {
		steps = `["已知线索","收到第二张发票"]`
	}
	q.WillReturnRows(unitRows("id session complexity status message steps child tasks text count children attempt created decided expires reason", []driver.Value{"plan-retained", "parent", "C3", "pending", "approval", steps, "[]", "[]", "已知线索", 1, 0, 0, 10, 0, 500, ""}))
	if scenario == "same evidence" {
		return true
	}
	add := u.mock.ExpectExec("UPDATE task_plans SET request_text=.*plan_steps_json=.*status='pending'").WithArgs("已知线索\n"+followSummary, `["已知线索","收到第二张发票"]`, "plan-retained")
	if scenario == "evidence update failed" {
		add.WillReturnError(followReadErr)
		return false
	}
	add.WillReturnResult(sqlmock.NewResult(0, 1))
	update := u.mock.ExpectExec("UPDATE messages SET text=.*WHERE id=.*AND session_id=").WithArgs(sqlmock.AnyArg(), "approval", "parent")
	if scenario == "card update failed" {
		update.WillReturnError(followReadErr)
		return false
	}
	update.WillReturnResult(sqlmock.NewResult(0, 1))
	return true
}

// Exercise the proposal transaction at the point when an earlier decision wins.
func TestUnitFollowupReplayAndPendingEvidenceRemainBoundToOriginalDecision(t *testing.T) {
	for _, scenario := range []string{"replay", "prior pending", "same evidence", "new evidence", "card update failed", "prior rejected", "record query failed", "archived parent", "invalid request", "new pending", "new pending child", "plan creation failed", "plan unavailable", "evidence update failed", "commit fails"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			r := followReq()
			old := followRecord()
			old.PlanID = "plan-retained"
			old.Status = "pending"
			old.Summary = "已知线索"
			old.SourceMessageID = "earlier"
			old.candidate = "child"
			old.SourceSessionID = "parent"
			if scenario == "invalid request" {
				r.IssueKey = ""
				_, err := u.ProposeFollowup(u.ctx, r)
				if !errors.Is(err, ErrInvalid) {
					t.Fatal(err)
				}
				u.quiet(t)
				return
			}
			u.mock.ExpectBegin()
			expectPriorFollowupDecision(u, &old, scenario)
			got, err := u.ProposeFollowup(u.ctx, r)
			switch scenario {
			case "record query failed", "archived parent", "card update failed", "commit fails", "plan creation failed", "plan unavailable", "evidence update failed":
				want := followReadErr
				if scenario == "archived parent" {
					want = sql.ErrNoRows
				}
				if !errors.Is(err, want) || got != (coretask.Followup{}) {
					t.Fatal(got, err)
				}
				u.quiet(t)
			case "replay":
				if err != nil || got != old.Followup {
					t.Fatal(got, err)
				}
				u.quiet(t)
			case "new pending", "new pending child":
				if err != nil || got.Status != "pending" || got.PlanID == "" || got.TaskID != "" || got.ChildSessionID != "" {
					t.Fatal(got, err)
				}
				requireFollowEvents(t, u, eventlog.TypeFollowupUpdated, eventlog.TypeMessageCreated)
			default:
				if err != nil || got.Status != old.Status || got.PlanID != old.PlanID || got.ID == old.ID || got.TaskID != "" || got.ChildSessionID != "" || got.Summary != followSummary {
					t.Fatal(got, err)
				}
				requireFollowEvents(t, u, eventlog.TypeFollowupUpdated)
			}
		})
	}
}

// An incomplete policy history must never silently become permission to run.
func TestUnitFollowupScopeFailsClosedOnIncompleteHistory(t *testing.T) {
	for _, failure := range []string{"unknown existing topics", "invalid topic row", "interrupted topic history", "invalid message history", "stale source attempt"} {
		t.Run(failure, func(t *testing.T) {
			u := taskUnitFixture(t)
			r := followReq()
			r.Authorized = true
			r.AuthorizationText = followGrant
			if failure == "stale source attempt" {
				r.SourceMessageID = ""
				r.SourceTaskID = "active-work"
				r.Attempt = 1
			}
			var authorized bool
			err := followTx(t, u, true, func() {
				if failure == "stale source attempt" {
					u.mock.ExpectQuery("SELECT created_at FROM tasks WHERE id=.*AND session_id=.*AND status='running' AND attempt=").WithArgs("active-work", "parent", 1).WillReturnRows(unitRows("created"))
					return
				}
				followUserSource(u, followGrant)
				if failure == "invalid message history" {
					followPolicyRows(u, 0, []driver.Value{"请复用发票子会话", "broken timestamp"})
					return
				}
				followPolicyRows(u, 0, []driver.Value{"这件事只在本会话处理", 30})
				topics := u.mock.ExpectQuery("SELECT DISTINCT f.issue_key,f.title FROM session_followups").WithArgs("parent", 30)
				switch failure {
				case "unknown existing topics":
					topics.WillReturnError(followReadErr)
				case "invalid topic row":
					topics.WillReturnRows(unitRows("issue title", []driver.Value{nil, "无效"}))
				case "interrupted topic history":
					topics.WillReturnRows(unitRows("issue title", []driver.Value{"unrelated", "另一项"}).RowError(0, followReadErr))
				}
			}, func(tx *sql.Tx) error {
				var err error
				authorized, _, err = checkFollowupSource(u.ctx, tx, r)
				return err
			})
			if authorized || err == nil {
				t.Fatal(authorized, err)
			}
			u.quiet(t)
		})
	}
}

func TestUnitFollowupSchemaPreservesReplayAndDispatchOrderOnUpgrade(t *testing.T) {
	for _, phase := range []string{"initial schema", "initial index unavailable", "backfill", "backfill cannot activate"} {
		t.Run(phase, func(t *testing.T) {
			u := taskUnitFixture(t)
			upgrade := phase == "backfill" || phase == "backfill cannot activate"
			var statements []string
			if upgrade {
				statements = []string{
					"CREATE TABLE session_followup_inputs.*seq INTEGER PRIMARY KEY AUTOINCREMENT, followup_id TEXT NOT NULL UNIQUE",
					"INSERT INTO session_followup_inputs.*WHERE f.status='active' ORDER BY MAX.*f.created_at,COALESCE.*p.decided_at.*f.rowid",
					"CREATE TRIGGER followup_input_on_insert AFTER INSERT.*WHEN NEW.status='active'",
					"CREATE TRIGGER followup_input_on_dispatch AFTER UPDATE OF status.*WHEN NEW.status='active' AND OLD.status<>'active'.*INSERT OR IGNORE",
				}
			} else {
				statements = []string{
					"CREATE TABLE session_followups.*UNIQUE.*source_session_id, event_key",
					"CREATE INDEX idx_followup_topic ON session_followups.*source_session_id, issue_key, created_at DESC",
					"CREATE INDEX idx_followup_child ON session_followups.*child_session_id, created_at",
					"CREATE INDEX idx_followup_plan ON session_followups.*WHERE plan_id != ''",
				}
			}
			wantErr := phase == "initial index unavailable" || phase == "backfill cannot activate"
			err := followTx(t, u, wantErr, func() {
				for i, q := range statements {
					w := u.mock.ExpectExec(q)
					if wantErr && i == len(statements)-1 {
						w.WillReturnError(followReadErr)
					} else {
						w.WillReturnResult(sqlmock.NewResult(0, 1))
					}
				}
			}, func(tx *sql.Tx) error {
				if upgrade {
					return migrateFollowupInputs(u.ctx, tx)
				}
				return migrateFollowups(u.ctx, tx)
			})
			if wantErr && !errors.Is(err, followReadErr) {
				t.Fatal(err)
			}
			u.quiet(t)
		})
	}
}

func TestUnitFollowupExplicitNamedGrantDoesNotAuthorizeOtherTarget(t *testing.T) {
	const grant = "只授权发票核对事项，可以自行创建子会话。"
	for _, source := range []string{"user message", "approved source task"} {
		for _, target := range []struct {
			title, issue string
			allowed      bool
		}{{"发票核对", "invoice", true}, {"差旅审批", "travel", false}} {
			t.Run(source+"/"+target.issue, func(t *testing.T) {
				u := taskUnitFixture(t)
				r := followReq()
				r.Title = target.title
				r.IssueKey = target.issue
				r.Authorized = true
				r.AuthorizationText = grant
				if source == "approved source task" {
					r.SourceMessageID = ""
					r.SourceTaskID = "work"
					r.Attempt = 2
				}
				var allowed bool
				followTx(t, u, false, func() {
					if r.SourceMessageID != "" {
						followUserSource(u, grant)
					} else {
						u.mock.ExpectQuery("SELECT created_at FROM tasks WHERE id=.*AND session_id=.*AND status='running' AND attempt=").WithArgs("work", "parent", 2).WillReturnRows(unitRows("at", []driver.Value{20}))
					}
					followPolicyRows(u, 0)
					if source == "approved source task" {
						u.mock.ExpectQuery("SELECT p.request_text FROM task_plans.*p.status='confirmed'").WithArgs("work", "parent").WillReturnRows(unitRows("source", []driver.Value{grant}))
					}
				}, func(tx *sql.Tx) error {
					var err error
					allowed, _, err = checkFollowupSource(u.ctx, tx, r)
					return err
				})
				if allowed != target.allowed {
					t.Fatalf("%s with grant %q for %q: allowed=%v, want %v", source, grant, target.title, allowed, target.allowed)
				}
				u.quiet(t)
			})
		}
	}
}
