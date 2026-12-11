package chat

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coretask "simo/internal/core/task"
)

type p6TeamBatchCreator struct{ coretask.Service }

func (p6TeamBatchCreator) CreateTeamBatch(context.Context, coretask.TeamBatchCreateInput) (coretask.TeamBatchCreateResult, error) {
	return coretask.TeamBatchCreateResult{}, nil
}

func p6DispatchAssignments() []map[string]any {
	return []map[string]any{
		{"memberId": "member-1", "title": "Research"},
		{"memberId": "member-2", "title": "Review"},
	}
}

func p6AssertActionStatus(t *testing.T, err error, status int) {
	t.Helper()
	var actionErr *actionError
	if !errors.As(err, &actionErr) || actionErr.Status != status {
		t.Fatalf("action error = %v, want status %d", err, status)
	}
}

func p6ExpectTeam(f loopFixture, id, owner, status string) {
	f.sql.ExpectQuery("SELECT lead_session_id,status FROM teams").WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"lead_session_id", "status"}).AddRow(owner, status))
}

func TestUnitP6TeamDispatchRejectsMissingScopeAndReturnsStorageErrors(t *testing.T) {
	t.Run("missing coordinator or team", func(t *testing.T) {
		f := unitLoop(t)
		_, err := f.m.dispatchTeamTasks(t.Context(), "lead", " ", "mutation", "goal", p6DispatchAssignments())
		p6AssertActionStatus(t, err, http.StatusBadRequest)
	})

	t.Run("team lookup failure", func(t *testing.T) {
		f := unitLoop(t)
		f.sql.ExpectQuery("SELECT lead_session_id,status FROM teams").WithArgs("team-1").WillReturnError(errors.New("team database unavailable"))
		_, err := f.m.dispatchTeamTasks(t.Context(), "lead", "team-1", "mutation", "goal", p6DispatchAssignments())
		if err == nil || err.Error() != "team database unavailable" {
			t.Fatalf("team lookup error = %v", err)
		}
	})

	t.Run("task service lacks team batch support", func(t *testing.T) {
		f := unitLoop(t)
		p6ExpectTeam(f, "team-1", "lead", "active")
		_, err := f.m.dispatchTeamTasks(t.Context(), "lead", "team-1", "mutation", "goal", p6DispatchAssignments())
		p6AssertActionStatus(t, err, http.StatusNotImplemented)
	})

	t.Run("team member lookup failure", func(t *testing.T) {
		f := unitLoop(t)
		f.m.taskSvc = p6TeamBatchCreator{}
		p6ExpectTeam(f, "team-1", "lead", "active")
		f.sql.ExpectQuery("FROM team_members m JOIN sessions s").WithArgs("member-1", "team-1").
			WillReturnError(errors.New("member database unavailable"))
		_, err := f.m.dispatchTeamTasks(t.Context(), "lead", "team-1", "mutation", "goal", p6DispatchAssignments())
		if err == nil || err.Error() != "member database unavailable" {
			t.Fatalf("member lookup error = %v", err)
		}
	})

	t.Run("archived child cannot receive a task", func(t *testing.T) {
		f := unitLoop(t)
		f.m.taskSvc = p6TeamBatchCreator{}
		p6ExpectTeam(f, "team-1", "lead", "active")
		f.sql.ExpectQuery("FROM team_members m JOIN sessions s").WithArgs("member-1", "team-1").
			WillReturnRows(sqlmock.NewRows([]string{"session_id", "role_key", "title", "archived", "agent_id"}).
				AddRow("child-1", "researcher", "Researcher", 1, "agent:researcher"))
		_, err := f.m.dispatchTeamTasks(t.Context(), "lead", "team-1", "mutation", "goal", p6DispatchAssignments())
		p6AssertActionStatus(t, err, http.StatusForbidden)
	})
}
