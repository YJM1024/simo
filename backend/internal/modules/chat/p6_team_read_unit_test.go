package chat

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coretask "simo/internal/core/task"
)

func TestUnitP6TeamReaderRequiresAnActiveMemberOrLead(t *testing.T) {
	t.Run("blank identifiers reject before lookup", func(t *testing.T) {
		f := unitLoop(t)
		for _, pair := range [][2]string{{"", "main"}, {"team-1", " "}} {
			p6AssertActionStatus(t, f.m.requireTeamReader(t.Context(), pair[0], pair[1]), http.StatusForbidden)
		}
	})
	t.Run("not a member is denied", func(t *testing.T) {
		f := unitLoop(t)
		f.sql.ExpectQuery("SELECT EXISTS").WithArgs("outsider", "team-1").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(0))
		p6AssertActionStatus(t, f.m.requireTeamReader(t.Context(), "team-1", "outsider"), http.StatusForbidden)
	})
	t.Run("active member is allowed", func(t *testing.T) {
		f := unitLoop(t)
		f.sql.ExpectQuery("SELECT EXISTS").WithArgs("child", "team-1").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(1))
		if err := f.m.requireTeamReader(t.Context(), " team-1 ", " child "); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("storage error is preserved", func(t *testing.T) {
		f := unitLoop(t)
		cause := errors.New("membership query failed")
		f.sql.ExpectQuery("SELECT EXISTS").WithArgs("child", "team-1").WillReturnError(cause)
		if err := f.m.requireTeamReader(t.Context(), "team-1", "child"); !errors.Is(err, cause) {
			t.Fatalf("reader query error = %v", err)
		}
	})
}

func TestUnitP6TeamMembersUseSessionTitleThenCanonicalAgentName(t *testing.T) {
	f := unitLoop(t)
	teamListMembers(f, "team-1", teamMemberRows().
		AddRow("m1", "child-1", "reviewer", "generic", "agent:reviewer", "active", 1, "  ").
		AddRow("m2", "child-2", "engineer", "generic", "agent:unknown", "active", 2, "Engineer").
		AddRow("m3", "child-3", "other", "generic", "agent:unknown", "active", 3, ""))
	members, err := f.m.teamMembers(t.Context(), "team-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 3 || members[0]["name"] != "审校" || members[1]["name"] != "Engineer" || members[2]["name"] != "" {
		t.Fatalf("member title fallback = %+v", members)
	}
	f.sql.ExpectQuery("FROM team_members m LEFT JOIN sessions").WithArgs("broken").WillReturnError(errors.New("query unavailable"))
	if got, err := f.m.teamMembers(t.Context(), "broken"); err == nil || got != nil {
		t.Fatalf("failed member listing should preserve the storage error, got=%+v err=%v", got, err)
	}
}

func TestUnitP6TeamReadHelpersPreserveStorageFailures(t *testing.T) {
	t.Run("deliverables", func(t *testing.T) {
		f := unitLoop(t)
		cause := errors.New("deliverables unavailable")
		f.sql.ExpectQuery("FROM team_deliverables WHERE team_id").WithArgs("team-1").WillReturnError(cause)
		if rows, err := f.m.teamDeliverables(t.Context(), "team-1"); !errors.Is(err, cause) || rows != nil {
			t.Fatalf("deliverable query error was hidden: rows=%v err=%v", rows, err)
		}
	})
	t.Run("triggers", func(t *testing.T) {
		f := unitLoop(t)
		cause := errors.New("triggers unavailable")
		f.sql.ExpectQuery("FROM team_triggers WHERE team_id").WithArgs("team-1").WillReturnError(cause)
		if rows, err := f.m.teamTriggers(t.Context(), "team-1"); !errors.Is(err, cause) || rows != nil {
			t.Fatalf("trigger query error was hidden: rows=%v err=%v", rows, err)
		}
	})
}

type p6CaptureTeamBatch struct {
	coretask.Service
	input  coretask.TeamBatchCreateInput
	result coretask.TeamBatchCreateResult
	err    error
}

func (creator *p6CaptureTeamBatch) CreateTeamBatch(_ context.Context, input coretask.TeamBatchCreateInput) (coretask.TeamBatchCreateResult, error) {
	creator.input = input
	return creator.result, creator.err
}

func TestUnitP6TeamDispatchCreatesTasksForResolvedMemberSessions(t *testing.T) {
	f := unitLoop(t)
	creator := &p6CaptureTeamBatch{result: coretask.TeamBatchCreateResult{BatchID: "batch-1", MessageID: "message-1", Idempotent: true}}
	f.m.taskSvc = creator
	p6ExpectTeam(f, "team-1", "lead", "active")
	f.sql.ExpectQuery("FROM team_members m JOIN sessions s").WithArgs("member-1", "team-1").
		WillReturnRows(sqlmock.NewRows([]string{"session_id", "role_key", "title", "archived", "agent_id"}).AddRow("child-1", "reviewer", "Reviewer", 0, "agent:reviewer"))
	f.sql.ExpectQuery("FROM team_members m JOIN sessions s").WithArgs("member-2", "team-1").
		WillReturnRows(sqlmock.NewRows([]string{"session_id", "role_key", "title", "archived", "agent_id"}).AddRow("child-2", "", "Engineer", 0, "agent:builder"))
	result, err := f.m.dispatchTeamTasks(t.Context(), " lead ", " team-1 ", " once ", " inspect ", []map[string]any{
		{"memberId": " member-1 ", "title": "Evidence review"}, {"memberId": "member-2"},
	})
	if err != nil || creator.input.TeamID != "team-1" || creator.input.SessionID != "lead" || creator.input.ClientMutationID != "once" || creator.input.Goal != "inspect" || len(creator.input.Assignments) != 2 {
		t.Fatalf("team dispatch request = %+v, %v", creator.input, err)
	}
	if first, second := creator.input.Assignments[0], creator.input.Assignments[1]; first.SessionID != "child-1" || first.ExecutorAgentID != "agent:reviewer" || first.Title != "Evidence review" || first.Goal != "reviewer：inspect" || second.SessionID != "child-2" || second.ExecutorAgentID != "agent:builder" || second.Title != "Engineer任务" || second.Goal != "Engineer：inspect" {
		t.Fatalf("member assignments = %+v", creator.input.Assignments)
	}
	data := result.(map[string]any)
	if data["batchId"] != "batch-1" || data["messageId"] != "message-1" || data["idempotent"] != true {
		t.Fatalf("dispatch result projection = %+v", data)
	}
}

func TestUnitP6CreateMockTeamCreatesDemoMembersAndKeepsReadOnlyResponse(t *testing.T) {
	f := unitLoop(t)
	port := &teamSessionPort{children: map[string]string{"研究员": "research-child", "工程师": "builder-child"}}
	f.m.sessions = &atomicTeamSessionPort{teamSessionPort: port, db: f.db}
	teamID := &sol30GeneratedID{prefix: "team-"}
	f.sql.ExpectBegin()
	for _, session := range []struct{ id, title, owner string }{
		{"research-child", "研究员", "researcher"}, {"builder-child", "工程师", "builder"},
	} {
		f.record("INSERT INTO sessions", session.id, "lead", session.title, sqlmock.AnyArg(), session.owner)
		f.record("INSERT OR IGNORE INTO specs", "spec-"+session.id, session.id, "draft", 1, "[]", "[]", sqlmock.AnyArg(), sqlmock.AnyArg())
	}
	f.record("INSERT INTO teams", teamID, "演示团队", "lead", sqlmock.AnyArg(), sqlmock.AnyArg())
	f.record("INSERT INTO team_members", sqlmock.AnyArg(), teamID, "research-child", "researcher", "agent:researcher", sqlmock.AnyArg())
	f.record("INSERT INTO team_members", sqlmock.AnyArg(), teamID, "builder-child", "builder", "agent:builder", sqlmock.AnyArg())
	f.sql.ExpectCommit()
	// The mock's optional message path exercises a real permission rejection here;
	// it intentionally cannot change createMockTeam's durable creation response.
	f.sql.ExpectQuery("SELECT COUNT\\(DISTINCT session_id\\)").WithArgs(teamID, "research-child", "builder-child").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	result := f.m.createMockTeam(t.Context(), "lead")
	if result != "已创建演示团队并路由内部消息；成员可各自查看会话，主窗口只保留团队摘要。" || len(port.createCalls) != 2 || port.createCalls[0] != [2]string{"lead", "研究员"} || port.createCalls[1] != [2]string{"lead", "工程师"} {
		t.Fatalf("mock team creation response = %q / calls=%+v", result, port.createCalls)
	}
}
