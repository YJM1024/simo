package chat

import (
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestUnitTeamReadActionRejectsSelectorsAndFailsClosedOnReadErrors(t *testing.T) {
	var actionErr *actionError
	if _, err := (&Module{}).executeTeamReadAction(t.Context(), " ", nil); !errors.As(err, &actionErr) || actionErr.Status != http.StatusBadRequest {
		t.Fatalf("blank team session was accepted: %v", err)
	}
	if _, err := (&Module{}).executeTeamReadAction(t.Context(), "current", map[string]any{"id": "other"}); !errors.As(err, &actionErr) || actionErr.Status != http.StatusForbidden {
		t.Fatalf("arbitrary session id was treated as authority: %v", err)
	}

	f := unitLoop(t)
	f.sql.ExpectQuery("SELECT id,name,lead_session_id,status,created_at,updated_at FROM teams").
		WithArgs("current", "current").WillReturnError(errors.New("private team store diagnostic"))
	if _, err := f.m.executeTeamReadAction(t.Context(), "current", nil); !errors.As(err, &actionErr) ||
		actionErr.Status != http.StatusInternalServerError || actionErr.Message == "private team store diagnostic" {
		t.Fatalf("team store read error was not sanitized: %v", err)
	}

	noTeam := unitLoop(t)
	noTeam.sql.ExpectQuery("SELECT id,name,lead_session_id,status,created_at,updated_at FROM teams").
		WithArgs("current", "current").WillReturnRows(sqlmock.NewRows([]string{"id", "name", "lead_session_id", "status", "created_at", "updated_at"}))
	got, err := noTeam.m.executeTeamReadAction(t.Context(), "current", nil)
	if err != nil || !reflect.DeepEqual(got, map[string]any{"ok": true, "team": map[string]any(nil), "members": []map[string]any{}}) {
		t.Fatalf("empty team read changed its public projection: value=%#v err=%v", got, err)
	}
	noTeam.sql.ExpectQuery("SELECT id,name,lead_session_id,status,created_at,updated_at FROM teams").
		WithArgs("current", "current").WillReturnRows(sqlmock.NewRows([]string{"id", "name", "lead_session_id", "status", "created_at", "updated_at"}))
	if _, err := noTeam.m.executeTeamReadAction(t.Context(), "current", map[string]any{"teamId": "foreign"}); !errors.As(err, &actionErr) || actionErr.Status != http.StatusForbidden {
		t.Fatalf("arbitrary team id was not refused for a session without a team: %v", err)
	}
}

func TestUnitTeamReadActionProjectsTemplateRolesDeliverablesAndTriggers(t *testing.T) {
	f := unitLoop(t)
	f.sql.ExpectQuery("SELECT id,name,lead_session_id,status,created_at,updated_at FROM teams").
		WithArgs("lead", "lead").WillReturnRows(sqlmock.NewRows([]string{"id", "name", "lead_session_id", "status", "created_at", "updated_at"}).
		AddRow("team-1", "Review", "lead", "active", int64(1), int64(2)))
	f.sql.ExpectQuery("SELECT m.id,m.session_id,m.role_key,m.role_type,m.agent_id,m.status,m.created_at").
		WithArgs("team-1").WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "role_key", "role_type", "agent_id", "status", "created_at", "title"}).
		AddRow("member-1", "member-session", "reviewer", "template", "agent:reviewer", "active", int64(3), "Reviewer"))
	f.sql.ExpectQuery("SELECT template_id,template_version FROM teams WHERE id=").
		WithArgs("team-1").WillReturnRows(sqlmock.NewRows([]string{"template_id", "template_version"}).AddRow("tpl-1", int64(2)))
	f.sql.ExpectQuery("SELECT id,name,version,inherits_from,base_persona,status,created_at,updated_at").
		WithArgs("tpl-1").WillReturnRows(sqlmock.NewRows([]string{"id", "name", "version", "inherits_from", "base_persona", "status", "created_at", "updated_at"}).
		AddRow("tpl-1", "Quality", 2, "", "Be precise", "active", int64(4), int64(5)))
	f.sql.ExpectQuery("SELECT role_key,title,role_type,agent_id,persona_override,tools_json,model,").
		WithArgs("tpl-1").WillReturnRows(sqlmock.NewRows([]string{"role_key", "title", "role_type", "agent_id", "persona_override", "tools_json", "model", "responsibilities", "inputs_json", "outputs_json", "inherits_from", "order_index"}).
		AddRow("reviewer", "Reviewer", "template", "agent:reviewer", "Check facts", "[]", "", "Review sources", "[]", "[]", "", 0))
	f.sql.ExpectQuery("SELECT id,from_member_id,to_member_id,kind,artifact_id,ref_path,summary,status,created_at").
		WithArgs("team-1").WillReturnRows(sqlmock.NewRows([]string{"id", "from_member_id", "to_member_id", "kind", "artifact_id", "ref_path", "summary", "status", "created_at"}).
		AddRow("del-1", "member-1", "member-1", "report", "artifact-1", "reports/out.md", "Ready", "available", int64(6)))
	f.sql.ExpectQuery("SELECT id,from_member_id,to_member_id,on_event,status,retry_count,max_retries,idempotency_key,created_at").
		WithArgs("team-1").WillReturnRows(sqlmock.NewRows([]string{"id", "from_member_id", "to_member_id", "on_event", "status", "retry_count", "max_retries", "idempotency_key", "created_at"}).
		AddRow("trigger-1", "member-1", "member-1", "artifact.created", "active", 1, 3, "once", int64(7)))

	value, err := f.m.executeTeamReadAction(t.Context(), "lead", map[string]any{"teamId": "team-1"})
	if err != nil {
		t.Fatal(err)
	}
	data := value.(map[string]any)
	team := data["team"].(map[string]any)
	if team["templateId"] != "tpl-1" || team["templateVersion"] != int64(2) ||
		data["template"].(map[string]any)["name"] != "Quality" ||
		data["members"].([]map[string]any)[0]["agentId"] != "agent:reviewer" ||
		data["deliverables"].([]map[string]any)[0]["artifactId"] != "artifact-1" ||
		data["triggers"].([]map[string]any)[0]["idempotencyKey"] != "once" {
		t.Fatalf("team action omitted its real projection fields: %#v", data)
	}
}

func TestUnitTeamReadActionRejectsBrokenExtendedProjectionReads(t *testing.T) {
	for _, failAt := range []string{"template_metadata", "deliverables", "triggers"} {
		t.Run(failAt, func(t *testing.T) {
			f := unitLoop(t)
			f.sql.ExpectQuery("SELECT id,name,lead_session_id,status,created_at,updated_at FROM teams").
				WithArgs("lead", "lead").WillReturnRows(sqlmock.NewRows([]string{"id", "name", "lead_session_id", "status", "created_at", "updated_at"}).
				AddRow("team-1", "Review", "lead", "active", int64(1), int64(2)))
			f.sql.ExpectQuery("SELECT m.id,m.session_id,m.role_key,m.role_type,m.agent_id,m.status,m.created_at").
				WithArgs("team-1").WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "role_key", "role_type", "agent_id", "status", "created_at", "title"}))
			if failAt == "template_metadata" {
				f.sql.ExpectQuery("SELECT template_id,template_version FROM teams WHERE id=").
					WithArgs("team-1").WillReturnError(errors.New("team metadata offline"))
			} else {
				f.sql.ExpectQuery("SELECT template_id,template_version FROM teams WHERE id=").
					WithArgs("team-1").WillReturnRows(sqlmock.NewRows([]string{"template_id", "template_version"}).AddRow("", int64(1)))
				if failAt == "deliverables" {
					f.sql.ExpectQuery("SELECT id,from_member_id,to_member_id,kind,artifact_id,ref_path,summary,status,created_at").
						WithArgs("team-1").WillReturnError(errors.New("deliverables offline"))
				} else {
					f.sql.ExpectQuery("SELECT id,from_member_id,to_member_id,kind,artifact_id,ref_path,summary,status,created_at").
						WithArgs("team-1").WillReturnRows(sqlmock.NewRows([]string{"id", "from_member_id", "to_member_id", "kind", "artifact_id", "ref_path", "summary", "status", "created_at"}))
					f.sql.ExpectQuery("SELECT id,from_member_id,to_member_id,on_event,status,retry_count,max_retries,idempotency_key,created_at").
						WithArgs("team-1").WillReturnError(errors.New("triggers offline"))
				}
			}
			_, err := f.m.executeTeamReadAction(t.Context(), "lead", map[string]any{"teamId": "team-1"})
			var actionErr *actionError
			if !errors.As(err, &actionErr) || actionErr.Status != http.StatusInternalServerError {
				t.Fatalf("broken %s projection was not rejected: %v", failAt, err)
			}
		})
	}
}
