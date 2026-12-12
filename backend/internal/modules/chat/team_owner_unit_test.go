package chat

import (
	"errors"
	"net/http"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coresession "simo/internal/core/session"
)

func TestUnitTeamOwnerToolRequiresLeadAndKeepsNoOpsSilent(t *testing.T) {
	f := unitLoop(t)
	expectLead := func(caller, lead string) {
		t.Helper()
		f.sql.ExpectQuery("SELECT t.lead_session_id FROM teams t JOIN sessions caller").WithArgs(caller, "team-1").
			WillReturnRows(sqlmock.NewRows([]string{"lead_session_id"}).AddRow(lead))
	}
	expectMember := func(owner, memberOwner string, archived int64) {
		t.Helper()
		f.sql.ExpectQuery("SELECT t.status,m.status,s.archived,s.owner_agent_id,m.agent_id").WithArgs("team-1", "child").
			WillReturnRows(sqlmock.NewRows([]string{"status", "status", "archived", "owner_agent_id", "agent_id"}).
				AddRow("active", "active", archived, owner, memberOwner))
	}
	write := func(owner string) {
		t.Helper()
		f.sql.ExpectExec("UPDATE sessions SET owner_agent_id=").WithArgs(owner, "child").WillReturnResult(sqlmock.NewResult(0, 1))
		f.sql.ExpectExec("UPDATE team_members SET agent_id=").WithArgs("agent:"+owner, "team-1", "child").WillReturnResult(sqlmock.NewResult(0, 1))
	}

	f.sql.ExpectBegin()
	expectLead("lead", "lead")
	expectMember("reviewer", "agent:reviewer", 0)
	write("builder")
	f.sql.ExpectCommit()
	if err := f.m.setTeamOwnerForCaller(t.Context(), "lead", "team-1", "child", "builder"); err != nil {
		t.Fatalf("team lead owner update: %v", err)
	}
	if len(f.events.entries) != 1 || f.events.entries[0].typ != "team.owner.changed" {
		t.Fatalf("successful update event = %#v", f.events.entries)
	}

	// Sending the same owner again rolls back an empty write transaction and
	// does not append a duplicate event.
	f.sql.ExpectBegin()
	expectLead("lead", "lead")
	expectMember("builder", "agent:builder", 0)
	f.sql.ExpectRollback()
	if err := f.m.setTeamOwnerForCaller(t.Context(), "lead", "team-1", "child", "builder"); err != nil {
		t.Fatalf("repeated owner update should be a no-op: %v", err)
	}
	if len(f.events.entries) != 1 {
		t.Fatalf("same-value update emitted another event: %#v", f.events.entries)
	}

	f.sql.ExpectBegin()
	expectLead("outsider", "lead")
	f.sql.ExpectRollback()
	err := f.m.setTeamOwnerForCaller(t.Context(), "outsider", "team-1", "child", "researcher")
	var actionErr *actionError
	if !errors.As(err, &actionErr) || actionErr.Code != "TEAM_ACCESS_DENIED" || actionErr.Status != http.StatusForbidden {
		t.Fatalf("foreign team caller result = %v", err)
	}
	if len(f.events.entries) != 1 {
		t.Fatalf("denied update emitted an event: %#v", f.events.entries)
	}

	f.sql.ExpectBegin()
	expectLead("lead", "lead")
	expectMember("builder", "agent:builder", 1)
	f.sql.ExpectRollback()
	if err := f.m.setTeamOwnerForCaller(t.Context(), "lead", "team-1", "child", "researcher"); !errors.Is(err, coresession.ErrArchived) {
		t.Fatalf("archived member update result = %v", err)
	}
	if len(f.events.entries) != 1 {
		t.Fatalf("archived update emitted an event: %#v", f.events.entries)
	}

	// An archived caller cannot act even if its ID is still the team's lead.
	f.sql.ExpectBegin()
	f.sql.ExpectQuery("SELECT t.lead_session_id FROM teams t JOIN sessions caller").WithArgs("archived-lead", "team-1").
		WillReturnRows(sqlmock.NewRows([]string{"lead_session_id"}))
	f.sql.ExpectRollback()
	err = f.m.setTeamOwnerForCaller(t.Context(), "archived-lead", "team-1", "child", "researcher")
	if !errors.As(err, &actionErr) || actionErr.Code != "TEAM_ACCESS_DENIED" {
		t.Fatalf("archived caller was not denied: %v", err)
	}
	if len(f.events.entries) != 1 {
		t.Fatalf("archived caller update emitted an event: %#v", f.events.entries)
	}
}

func TestUnitTeamOwnerToolRejectsInvalidInputAndMissingEventPort(t *testing.T) {
	f := unitLoop(t)
	if err := f.m.setTeamOwnerForCaller(t.Context(), "lead", "team-1", "child", "retired-agent"); err == nil {
		t.Fatal("unknown owner ID was accepted")
	}
	f.m.events = nil
	if err := f.m.setTeamOwnerForCaller(t.Context(), "lead", "team-1", "child", "builder"); err == nil {
		t.Fatal("owner update succeeded without its transactional event port")
	}
}
