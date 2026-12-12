package chat

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coreSession "simo/internal/core/session"
	"simo/internal/platform/llm"
)

func teamMemberRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "session_id", "role_key", "role_type", "agent_id", "status", "created_at", "title"})
}

func teamListMembers(f loopFixture, teamID driver.Value, rows *sqlmock.Rows) {
	f.sql.ExpectQuery("FROM team_members m LEFT JOIN sessions").WithArgs(teamID).WillReturnRows(rows).RowsWillBeClosed()
}

func teamFixtureRows() *sqlmock.Rows {
	return teamMemberRows().
		AddRow("member-1", "child", "reviewer", "generic", "agent:reviewer", "active", 10, "").
		AddRow("member-2", "supplier", "researcher", "template", "agent:researcher-instance", "paused", 11, "Supplier research")
}

func teamExpectDeliverables(f loopFixture, teamID string) {
	f.sql.ExpectQuery("FROM team_deliverables WHERE team_id").WithArgs(teamID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "from_member_id", "to_member_id", "kind", "artifact_id", "ref_path", "summary", "status", "created_at"}).
			AddRow("delivery", "member-1", "member-2", "artifact", "artifact-1", "", "Public summary", "ready", 20)).
		RowsWillBeClosed()
}

func teamExpectTriggers(f loopFixture, teamID string) {
	f.sql.ExpectQuery("FROM team_triggers WHERE team_id").WithArgs(teamID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "from_member_id", "to_member_id", "on_event",
			"status", "retry_count", "max_retries", "idempotency_key", "created_at"}).
			AddRow("trigger", "member-1", "member-2", "deliverable_ready", "active", 0, 2, "once", 17)).
		RowsWillBeClosed()
}

func TestUnitSol95TeamReadProjectsRolesAndReferencedDeliverables(t *testing.T) {
	f := unitLoop(t)
	membership := "SELECT id,name,lead_session_id,status,created_at,updated_at FROM teams"
	teamRow := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "name", "lead_session_id", "status", "created_at", "updated_at"}).
			AddRow("team-1", "Quote review", "lead", "active", 6, 10)
	}
	f.sql.ExpectQuery(membership).WithArgs("child", "child").WillReturnRows(teamRow())
	teamListMembers(f, "team-1", teamFixtureRows())
	inside := sol30Request(t, f.m, "GET", "/api/sessions/child/team", "", "", 200)
	list := inside["members"].([]any)
	if sol30Object(t, inside["team"])["leadSessionId"] != "lead" || len(list) != 2 ||
		sol30Object(t, list[0])["name"] != "审校" || sol30Object(t, list[1])["name"] != "Supplier research" ||
		sol30Object(t, list[1])["status"] != "paused" {
		t.Fatalf("team membership lost owner/role projection: %v", inside)
	}

	f.sql.ExpectQuery(membership).WithArgs("outsider", "outsider").WillReturnError(sql.ErrNoRows)
	absent := sol30Request(t, f.m, "GET", "/api/sessions/outsider/team", "", "", 200)
	if absent["team"] != nil || !reflect.DeepEqual(absent["members"], []any{}) {
		t.Fatalf("non-member sees a team: %v", absent)
	}
	f.sql.ExpectQuery(membership).WithArgs("child", "child").WillReturnError(errors.New("unavailable"))
	failed := sol30Request(t, f.m, "GET", "/api/sessions/child/team", "", "", 500)
	if failed["team"] != nil || failed["code"] != "internal" {
		t.Fatalf("failed team resolution returned data: %v", failed)
	}

	const path = "/api/teams/team-1"
	f.sql.ExpectQuery("FROM teams WHERE id=").WithArgs("team-1").
		WillReturnRows(sqlmock.NewRows([]string{"name", "lead_session_id", "status", "created_at", "updated_at", "template_id", "template_version"}).
			AddRow("Quote review", "lead", "active", 6, 10, "review", 2))
	teamListMembers(f, "team-1", teamFixtureRows())
	teamTemplateQuery(f, "review", "Quote template", "", 2, teamRoleRows(nil))
	teamExpectDeliverables(f, "team-1")
	teamExpectTriggers(f, "team-1")
	overview := sol30Request(t, f.m, "GET", path, "", "", 200)
	if sol30Object(t, overview["team"])["templateId"] != "review" ||
		sol30Object(t, overview["template"])["name"] != "Quote template" ||
		!reflect.DeepEqual(overview["members"], list) ||
		sol30Object(t, overview["deliverables"].([]any)[0])["artifactId"] != "artifact-1" ||
		sol30Object(t, overview["triggers"].([]any)[0])["maxRetries"] != float64(2) {
		t.Fatalf("team detail lost template, members, or references: %v", overview)
	}
	teamListMembers(f, "team-1", teamFixtureRows())
	members := sol30Request(t, f.m, "GET", path+"/members", "", "", 200)
	if members["total"] != float64(2) || !reflect.DeepEqual(members["members"], overview["members"]) {
		t.Fatalf("members route changed ordering or contents: %v", members)
	}
	teamExpectDeliverables(f, "team-1")
	teamExpectTriggers(f, "team-1")
	if deliverables := sol30Request(t, f.m, "GET", path+"/deliverables", "", "", 200); !reflect.DeepEqual(deliverables["deliverables"], overview["deliverables"]) {
		t.Fatalf("deliverables route disagrees with overview: %v", deliverables)
	}
	if triggers := sol30Request(t, f.m, "GET", path+"/triggers", "", "", 200); !reflect.DeepEqual(triggers["triggers"], overview["triggers"]) {
		t.Fatalf("triggers route disagrees with overview: %v", triggers)
	}
	f.sql.ExpectQuery("FROM teams WHERE id=").WithArgs("missing").WillReturnError(sql.ErrNoRows)
	if unknown := sol30Request(t, f.m, "GET", "/api/teams/missing", "", "", 404); unknown["code"] != "team_not_found" {
		t.Fatalf("unknown team route = %v", unknown)
	}
}

type teamSessionPort struct {
	sol30SessionAdmin
	children    map[string]string
	createCalls [][2]string
	owners      [][2]string
	ownerErr    error
}

type atomicTeamSessionPort struct {
	*teamSessionPort
	db              *sql.DB
	requestedOwners [][2]string
}

func (p *atomicTeamSessionPort) CreateChildrenWith(ctx context.Context, parent string, requests []coreSession.ChildCreation,
	write func(*sql.Tx, []coreSession.Session) error) ([]coreSession.Session, error) {
	sessions := make([]coreSession.Session, len(requests))
	for i, request := range requests {
		p.createCalls = append(p.createCalls, [2]string{parent, request.Title})
		id, ok := p.children[request.Title]
		if !ok {
			return nil, errors.New("session provisioning unavailable")
		}
		sessions[i] = coreSession.Session{ID: id, ParentID: parent, Title: request.Title, OwnerAgentID: request.OwnerAgentID}
		p.requestedOwners = append(p.requestedOwners, [2]string{id, request.OwnerAgentID})
	}
	db := loopStore{p.db}
	err := db.Write(ctx, func(tx *sql.Tx) error {
		for _, session := range sessions {
			now := time.Now().UnixMilli()
			if _, err := tx.ExecContext(ctx, `INSERT INTO sessions(id, parent_id, title, created_at, archived, pinned, owner_agent_id)
				VALUES (?, ?, ?, ?, 0, 0, ?)`, session.ID, session.ParentID, session.Title, now, session.OwnerAgentID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO specs(
				id, session_id, status, version, acceptance_keys, evidence, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, "spec-"+session.ID, session.ID, "draft", 1, "[]", "[]", now, now); err != nil {
				return err
			}
		}
		return write(tx, sessions)
	})
	return sessions, err
}

func (p *teamSessionPort) Create(_ context.Context, parent, title string) (coreSession.Session, error) {
	p.createCalls = append(p.createCalls, [2]string{parent, title})
	id, ok := p.children[title]
	if !ok {
		return coreSession.Session{}, errors.New("session provisioning unavailable")
	}
	return coreSession.Session{ID: id, ParentID: parent, Title: title}, nil
}

func (p *teamSessionPort) SetOwner(_ context.Context, sessionID, agentID string) (coreSession.Session, error) {
	p.owners = append(p.owners, [2]string{sessionID, agentID})
	return coreSession.Session{ID: sessionID, OwnerAgentID: agentID}, p.ownerErr
}

func TestUnitSol95TeamCreationAndOwnerChangeUseAtomicSessionStore(t *testing.T) {
	f := unitLoop(t)
	port := &teamSessionPort{children: map[string]string{"Review": "child"}}
	atomicPort := &atomicTeamSessionPort{teamSessionPort: port, db: f.db}
	f.m.sessions = atomicPort
	id := &sol30GeneratedID{prefix: "team-"}
	f.sql.ExpectBegin()
	f.record("INSERT INTO sessions", "child", "lead", "Review", sqlmock.AnyArg(), "reviewer")
	f.record("INSERT OR IGNORE INTO specs", "spec-child", "child", "draft", 1, "[]", "[]", sqlmock.AnyArg(), sqlmock.AnyArg())
	f.record("INSERT INTO teams", id, "Review group", "lead", sqlmock.AnyArg(), sqlmock.AnyArg())
	f.record("INSERT INTO team_members", sqlmock.AnyArg(), id, "child", "review", "agent:reviewer", sqlmock.AnyArg())
	f.sql.ExpectCommit()
	r := sol30Request(t, f.m, "POST", "/api/actions/team.create",
		`{"sessionId":"lead","name":"Review group","members":[{"title":"Review","role":"review","agentId":"agent:reviewer"}]}`, "", 200)
	data := sol30Object(t, r["data"])
	if sol30Object(t, data["team"])["id"] != id.id ||
		sol30Object(t, data["members"].([]any)[0])["sessionId"] != "child" ||
		!reflect.DeepEqual(port.createCalls, [][2]string{{"lead", "Review"}}) ||
		!reflect.DeepEqual(atomicPort.requestedOwners, [][2]string{{"child", "reviewer"}}) ||
		!reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeTeamMemberAdded, eventlog.TypeTeamCreated, eventlog.TypeActionExecuted}) {
		t.Fatalf("team creation did not bind child owner or audit: %v, owners=%v, events=%v", r, port.owners, f.events.kinds())
	}

	f.sql.ExpectBegin()
	f.sql.ExpectQuery("SELECT t.status,m.status,s.archived,s.owner_agent_id,m.agent_id").WithArgs(id.id, "child").
		WillReturnRows(sqlmock.NewRows([]string{"status", "status", "archived", "owner_agent_id", "agent_id"}).AddRow("active", "active", int64(0), "reviewer", "agent:reviewer"))
	f.sql.ExpectExec("UPDATE sessions SET owner_agent_id=").WithArgs("builder", "child").WillReturnResult(sqlmock.NewResult(0, 1))
	f.sql.ExpectExec("UPDATE team_members SET agent_id=").WithArgs("agent:builder", id.id, "child").WillReturnResult(sqlmock.NewResult(0, 1))
	f.sql.ExpectCommit()
	body := sol30JSON(t, map[string]any{"teamId": id.id, "sessionId": "child", "agentId": " agent:builder "})
	changed := sol30Request(t, f.m, "POST", "/api/actions/team.owner.set", body, "127.0.0.1:1234", 200)
	ownerEvent := f.events.entries[len(f.events.entries)-2]
	if sol30Object(t, changed["data"])["ok"] != true || ownerEvent.typ != eventlog.TypeTeamOwnerChanged ||
		ownerEvent.data.(map[string]any)["agentId"] != "agent:builder" {
		t.Fatalf("owner change = %v, event=%+v", changed, ownerEvent)
	}
	f.sql.ExpectBegin()
	f.sql.ExpectQuery("SELECT t.status,m.status,s.archived,s.owner_agent_id,m.agent_id").WithArgs(id.id, "outsider").WillReturnError(sql.ErrNoRows)
	f.sql.ExpectRollback()
	outside := sol30JSON(t, map[string]any{"teamId": id.id, "sessionId": "outsider", "agentId": "builder"})
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/actions/team.owner.set", outside, "127.0.0.1:1234", 500), "ACTION_INTERNAL")
	f.sql.ExpectBegin()
	f.sql.ExpectQuery("SELECT t.status,m.status,s.archived,s.owner_agent_id,m.agent_id").WithArgs(id.id, "child").
		WillReturnRows(sqlmock.NewRows([]string{"status", "status", "archived", "owner_agent_id", "agent_id"}).AddRow("active", "active", int64(0), "builder", "agent:builder"))
	f.sql.ExpectExec("UPDATE sessions SET owner_agent_id=").WithArgs("reviewer", "child").WillReturnResult(sqlmock.NewResult(0, 1))
	f.sql.ExpectExec("UPDATE team_members SET agent_id=").WithArgs("agent:reviewer", id.id, "child").WillReturnError(errors.New("member write unavailable"))
	f.sql.ExpectRollback()
	body = sol30JSON(t, map[string]any{"teamId": id.id, "sessionId": "child", "agentId": "reviewer"})
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/actions/team.owner.set", body, "127.0.0.1:1234", 500), "ACTION_INTERNAL")
	if len(f.events.entries) != 5 {
		t.Fatalf("failed ownership transition emitted success events: %v", f.events.kinds())
	}
}

func teamRoleRows(roles [][4]string) *sqlmock.Rows {
	rows := sqlmock.NewRows([]string{"role_key", "title", "role_type", "agent_id", "persona_override", "tools_json",
		"model", "responsibilities", "inputs_json", "outputs_json", "inherits_from", "order_index"})
	for i, role := range roles {
		rows.AddRow(role[0], role[1], role[2], role[3], "Check evidence", `["read"]`, "local", "", "[]", "[]", "", i)
	}
	return rows
}

func teamTemplateQuery(f loopFixture, id, title, inherited string, version int, roles *sqlmock.Rows) {
	f.sql.ExpectQuery("FROM team_templates WHERE id").WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "version", "inherits_from", "base_persona", "status", "created_at", "updated_at"}).
			AddRow(id, title, version, inherited, "simo", "active", 5, 10))
	f.sql.ExpectQuery("FROM team_template_roles WHERE template_id").WithArgs(id).WillReturnRows(roles).RowsWillBeClosed()
}

func TestUnitSol95TeamTemplateOverrideAndVersionUpdate(t *testing.T) {
	f := unitLoop(t)
	version := f.sql.ExpectQuery("SELECT version FROM team_templates WHERE id").WithArgs("child-template")
	version.WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(2))
	f.sql.ExpectQuery("SELECT COUNT").WithArgs("parent-template").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	teamTemplateQuery(f, "parent-template", "Parent", "", 1, teamRoleRows([][4]string{
		{"reviewer", "Old reviewer", "generic", "reviewer"}, {"researcher", "Researcher", "generic", "researcher"},
	}))
	f.sql.ExpectBegin()
	f.record("INSERT INTO team_templates", "child-template", "Review", 3, "parent-template", sqlmock.AnyArg(), sqlmock.AnyArg())
	f.record("DELETE FROM team_template_roles", "child-template")
	f.record("INSERT INTO team_template_roles", sqlmock.AnyArg(), "child-template", "reviewer", "Evidence reviewer", "generic",
		"reviewer", "Check evidence", `["read"]`, "local", "", "[]", "[]", "", 0)
	f.sql.ExpectCommit()
	teamTemplateQuery(f, "child-template", "Review", "parent-template", 3,
		teamRoleRows([][4]string{{"reviewer", "Evidence reviewer", "generic", "reviewer"}}))
	teamTemplateQuery(f, "parent-template", "Parent", "", 1, teamRoleRows([][4]string{
		{"reviewer", "Old reviewer", "generic", "reviewer"}, {"researcher", "Researcher", "generic", "researcher"},
	}))
	payload := sol30Request(t, f.m, "POST", "/api/actions/team.template.upsert",
		`{"sessionId":"lead","templateId":"child-template","name":"Review","inheritsFrom":"parent-template","roles":[{"roleKey":"reviewer","title":"Evidence reviewer","agentId":"reviewer","personaOverride":"Check evidence","tools":["read"],"model":"local","inputs":[],"outputs":[]}]}`,
		"", 200)
	data := sol30Object(t, payload["data"])
	roles := data["roles"].([]any)
	if data["version"] != float64(3) || len(roles) != 2 ||
		sol30Object(t, roles[0])["title"] != "Evidence reviewer" ||
		sol30Object(t, roles[1])["inheritedFrom"] != "parent-template" ||
		!reflect.DeepEqual(sol30Object(t, roles[1])["tools"], []any{"read"}) ||
		!reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeTeamTemplateApplied, eventlog.TypeActionExecuted}) {
		t.Fatalf("template change did not preserve role overrides/inheritance: %v, events=%v", data, f.events.kinds())
	}

	for _, tc := range []struct {
		parent, reason string
		exists         int
	}{
		{"unknown", "父模板不存在", 0}, {"child-template", "模板继承环", 1},
	} {
		f.sql.ExpectQuery("SELECT version FROM team_templates WHERE id").WithArgs("child-template").
			WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(3))
		f.sql.ExpectQuery("SELECT COUNT").WithArgs(tc.parent).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(tc.exists))
		body := sol30JSON(t, map[string]any{"templateId": "child-template", "inheritsFrom": tc.parent})
		err := sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/actions/team.template.upsert", body, "", 500), "ACTION_INTERNAL")
		if err["message"] != tc.reason {
			t.Fatalf("invalid inheritance %s = %v", tc.parent, err)
		}
	}
	if len(f.events.entries) != 2 {
		t.Fatalf("failed template mutations emitted events: %v", f.events.kinds())
	}
}

func TestUnitSol95TeamTemplateProjectionFailsClosedOnRoleAndParentReadErrors(t *testing.T) {
	t.Run("role query", func(t *testing.T) {
		f := unitLoop(t)
		f.sql.ExpectQuery("FROM team_templates WHERE id").WithArgs("template").
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "version", "inherits_from", "base_persona", "status", "created_at", "updated_at"}).
				AddRow("template", "Review", 1, "", "simo", "active", 5, 10))
		f.sql.ExpectQuery("FROM team_template_roles WHERE template_id").WithArgs("template").
			WillReturnError(errors.New("template roles unavailable"))
		if view, err := f.m.templateView(t.Context(), "template"); err == nil || view != nil {
			t.Fatalf("failed role query returned a partial template: %+v, %v", view, err)
		}
	})
	t.Run("parent query", func(t *testing.T) {
		f := unitLoop(t)
		teamTemplateQuery(f, "child", "Regional review", "parent", 2, teamRoleRows([][4]string{{"reviewer", "Reviewer", "generic", "agent:researcher"}}))
		f.sql.ExpectQuery("FROM team_templates WHERE id").WithArgs("parent").
			WillReturnError(errors.New("parent template unavailable"))
		if view, err := f.m.templateView(t.Context(), "child"); err == nil || view != nil {
			t.Fatalf("failed parent lookup returned a template with missing inherited roles: %+v, %v", view, err)
		}
	})
	t.Run("missing legacy ancestor", func(t *testing.T) {
		f := unitLoop(t)
		teamTemplateQuery(f, "child", "Regional review", "removed-parent", 2, teamRoleRows([][4]string{{"reviewer", "Reviewer", "generic", "agent:researcher"}}))
		f.sql.ExpectQuery("FROM team_templates WHERE id").WithArgs("removed-parent").WillReturnError(sql.ErrNoRows)
		view, err := f.m.templateView(t.Context(), "child")
		if err != nil || view["inheritanceIncomplete"] != true {
			t.Fatalf("missing imported parent was not surfaced as incomplete: %+v, %v", view, err)
		}
		roles := view["roles"].([]map[string]any)
		if len(roles) != 1 || stringArg(roles[0], "roleKey") != "reviewer" {
			t.Fatalf("missing ancestor erased the locally authored role: %+v", roles)
		}
	})
}

func TestUnitSol95TeamTemplateCreatesGenericAndInstanceMembers(t *testing.T) {
	f := unitLoop(t)
	port := &teamSessionPort{children: map[string]string{"Review": "review-session", "Build": "build-session"}}
	atomicPort := &atomicTeamSessionPort{teamSessionPort: port, db: f.db}
	f.m.sessions = atomicPort
	teamTemplateQuery(f, "template", "Review group", "", 5, teamRoleRows([][4]string{
		{"reviewer", "Review", "generic", ""}, {"build", "Build", "template", ""},
	}))
	teamID := &sol30GeneratedID{prefix: "team-"}
	f.sql.ExpectBegin()
	for _, session := range []struct {
		id, title string
		owner     any
	}{
		{"review-session", "Review", "reviewer"}, {"build-session", "Build", sqlmock.AnyArg()},
	} {
		f.record("INSERT INTO sessions", session.id, "lead", session.title, sqlmock.AnyArg(), session.owner)
		f.record("INSERT OR IGNORE INTO specs", "spec-"+session.id, session.id, "draft", 1, "[]", "[]", sqlmock.AnyArg(), sqlmock.AnyArg())
	}
	f.record("INSERT INTO teams", teamID, "Review group", "lead", sqlmock.AnyArg(), sqlmock.AnyArg(), "template", 5)
	f.record("INSERT INTO team_members", sqlmock.AnyArg(), teamID, "review-session", "reviewer", "generic", "agent:reviewer", sqlmock.AnyArg())
	f.record("INSERT OR REPLACE INTO team_member_roles", teamID, sqlmock.AnyArg(), "template", "reviewer")
	f.record("INSERT INTO team_members", sqlmock.AnyArg(), teamID, "build-session", "build", "template",
		teamAgentIdentity{role: "build", team: teamID}, sqlmock.AnyArg())
	f.record("INSERT OR REPLACE INTO team_member_roles", teamID, sqlmock.AnyArg(), "template", "build")
	f.sql.ExpectCommit()
	result := sol30Request(t, f.m, "POST", "/api/actions/team.create", `{"sessionId":"lead","templateId":"template"}`, "", 200)
	generated := "build-" + strings.TrimPrefix(teamID.id, "team-")
	if sol30Object(t, sol30Object(t, result["data"])["team"])["id"] != teamID.id ||
		!reflect.DeepEqual(atomicPort.requestedOwners, [][2]string{{"review-session", "reviewer"}, {"build-session", "agent:build-" + strings.TrimPrefix(teamID.id, "team-")}}) ||
		!reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeTeamCreated, eventlog.TypeTeamMemberAdded, eventlog.TypeTeamMemberAdded, eventlog.TypeActionExecuted}) {
		t.Fatalf("instantiation lost role identity: %v, owners=%v, events=%v", result, port.owners, f.events.kinds())
	}
	if rows := sol30Object(t, result["data"])["members"].([]any); len(rows) != 2 ||
		sol30Object(t, rows[1])["agentId"] != "agent:"+generated {
		t.Fatalf("instantiation lost projected role identity: %v", rows)
	}
}

func TestUnitSol95TemplateMemberBatchFailureRollsBackAllRows(t *testing.T) {
	f := unitLoop(t)
	port := &teamSessionPort{children: map[string]string{"Review": "review-session", "Build": "build-session"}}
	f.m.sessions = &atomicTeamSessionPort{teamSessionPort: port, db: f.db}
	teamTemplateQuery(f, "template", "Review group", "", 5, teamRoleRows([][4]string{
		{"reviewer", "Review", "generic", ""}, {"writer", "Build", "generic", ""},
	}))
	teamID := &sol30GeneratedID{prefix: "team-"}
	f.sql.ExpectBegin()
	for _, session := range []struct{ id, title, owner string }{
		{"review-session", "Review", "reviewer"}, {"build-session", "Build", "writer"},
	} {
		f.record("INSERT INTO sessions", session.id, "lead", session.title, sqlmock.AnyArg(), session.owner)
		f.record("INSERT OR IGNORE INTO specs", "spec-"+session.id, session.id, "draft", 1, "[]", "[]", sqlmock.AnyArg(), sqlmock.AnyArg())
	}
	f.record("INSERT INTO teams", teamID, "Review group", "lead", sqlmock.AnyArg(), sqlmock.AnyArg(), "template", 5)
	f.record("INSERT INTO team_members", sqlmock.AnyArg(), teamID, "review-session", "reviewer", "generic", "agent:reviewer", sqlmock.AnyArg())
	f.record("INSERT OR REPLACE INTO team_member_roles", teamID, sqlmock.AnyArg(), "template", "reviewer")
	f.sql.ExpectExec("INSERT INTO team_members").
		WithArgs(sqlmock.AnyArg(), teamID, "build-session", "writer", "generic", "agent:writer", sqlmock.AnyArg()).
		WillReturnError(errors.New("member persistence unavailable"))
	f.sql.ExpectRollback()

	requestResult := sol30Request(t, f.m, "POST", "/api/actions/team.create",
		`{"sessionId":"lead","templateId":"template"}`, "", 500)
	response := sol30ErrorCode(t, requestResult, "ACTION_INTERNAL")
	if !strings.Contains(response["message"].(string), "原子创建模板团队失败") ||
		len(f.events.entries) != 0 || !reflect.DeepEqual(port.createCalls, [][2]string{{"lead", "Review"}, {"lead", "Build"}}) {
		t.Fatalf("failed template batch reported success or skipped cleanup: error=%v events=%v creates=%v", response, f.events.kinds(), port.createCalls)
	}
}

type teamAgentIdentity struct {
	role string
	team *sol30GeneratedID
}

func (v teamAgentIdentity) Match(value driver.Value) bool {
	return value == "agent:"+v.role+"-"+strings.TrimPrefix(v.team.id, "team-")
}

func TestUnitSol95TeamMessageChecksMembershipAndBroadcastsOnlyOnce(t *testing.T) {
	f := unitLoop(t)
	const team, from, to, content = "team-1", "review", "build", "Check evidence"
	count := func(n int) {
		f.sql.ExpectQuery("SELECT COUNT.*FROM team_members").WithArgs(team, from, to).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(n))
	}
	if result, err := f.m.sendTeamMessage(t.Context(), "", from, to, content, ""); err == nil || result != nil {
		t.Fatalf("missing team id accepted: %v (%v)", result, err)
	}
	count(1)
	if result, err := f.m.sendTeamMessage(t.Context(), team, from, to, content, ""); err == nil || result != nil || len(f.events.entries) != 0 {
		t.Fatalf("non-member received internal data: %v (%v), events=%v", result, err, f.events.kinds())
	}
	var first map[string]any
	for _, replay := range []bool{false, true} {
		count(2)
		id := &sol30GeneratedID{prefix: "tmsg-"}
		key := &sol30CapturedString{}
		affected := int64(1)
		if replay {
			affected = 0
		}
		f.sql.ExpectBegin()
		f.sql.ExpectExec("INSERT INTO team_messages").WithArgs(id, team, from, to,
			`{"content":"Check evidence"}`, id, key, sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, affected))
		if replay {
			f.sql.ExpectRollback()
			f.sql.ExpectQuery("SELECT id, created_at, status FROM team_messages").
				WithArgs(key, team, from, to, `{"content":"Check evidence"}`).
				WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "status"}).AddRow(first["id"], first["createdAt"], "delivered"))
		} else {
			f.sql.ExpectCommit()
		}
		result, err := f.m.sendTeamMessage(t.Context(), " team-1 ", " review ", " build ", " Check evidence ", "")
		if err != nil || result["status"] != "delivered" || result["toSessionId"] != to ||
			result["content"] != content || !strings.HasPrefix(key.data, "teammsg:team-1:review:build:") ||
			!reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeTeamMessageDelivered}) {
			t.Fatalf("internal message did not stay scoped or emitted duplicate delivery: %v (%v), events=%v", result, err, f.events.kinds())
		}
		if replay {
			if !reflect.DeepEqual(first, result) {
				t.Fatalf("replay lost original persisted delivery: first=%v, replay=%v", first, result)
			}
		} else {
			first = result
			if result["id"] != id.id || f.events.entries[0].data.(map[string]any)["messageId"] != id.id {
				t.Fatalf("first message id does not match journal: %v", result)
			}
		}
	}
	count(2)
	f.writeError("INSERT INTO team_messages")
	if result, err := f.m.sendTeamMessage(t.Context(), team, from, to, content, "external-id"); err == nil || result != nil || len(f.events.entries) != 1 {
		t.Fatalf("failed internal message published delivered: %v (%v)", result, err)
	}
}

func TestUnitSol95TeamMessageListKeepsInternalPayloadInTeamProjection(t *testing.T) {
	f := unitLoop(t)
	f.sql.ExpectQuery("SELECT EXISTS\\(SELECT 1 FROM teams").WithArgs("lead", "team-1").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(1))
	f.sql.ExpectQuery("FROM team_messages WHERE team_id").WithArgs("team-1").
		WillReturnRows(sqlmock.NewRows([]string{"id", "team_id", "from", "to", "kind", "payload", "status", "correlation_id", "created_at", "delivered_at"}).
			AddRow("msg-1", "team-1", "session-1", "session-2", "direct",
				`{"content":"summary ready"}`, "delivered", "corr", 11, 12)).RowsWillBeClosed()
	result := sol30Request(t, f.m, "GET", "/api/teams/team-1/messages?sessionId=lead", "", "", 200)
	messages := result["messages"].([]any)
	msg := sol30Object(t, messages[0])
	if result["total"] != float64(1) || msg["fromSessionId"] != "session-1" ||
		msg["toSessionId"] != "session-2" || msg["correlationId"] != "corr" ||
		sol30Object(t, msg["payload"])["content"] != "summary ready" {
		t.Fatalf("internal route did not project message metadata: %v", messages)
	}
	f.sql.ExpectQuery("SELECT EXISTS\\(SELECT 1 FROM teams").WithArgs("lead", "team-1").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(1))
	f.sql.ExpectQuery("FROM team_messages WHERE team_id").WithArgs("team-1").WillReturnError(errors.New("internal messages unavailable"))
	if error := sol30Request(t, f.m, "GET", "/api/teams/team-1/messages?sessionId=lead", "", "", 500); error["messages"] != nil {
		t.Fatalf("failed message listing leaked data: %v", error)
	}
}

func teamTriggerRow(f loopFixture, status string, retries int) {
	f.sql.ExpectQuery("FROM team_triggers WHERE id=").WithArgs("trigger").
		WillReturnRows(sqlmock.NewRows([]string{"team_id", "from_member_id", "to_member_id", "status", "retry_count", "max_retries"}).
			AddRow("team-1", "source", "target", status, retries, 2))
}

func teamTriggerMemberQuery(f loopFixture, team, reference string) *sqlmock.ExpectedQuery {
	return f.sql.ExpectQuery(regexp.QuoteMeta("WHERE m.team_id=? AND m.status='active' AND (m.id=? OR m.session_id=?)")).
		WithArgs(team, reference, reference, reference)
}

func teamTriggerQualified(f loopFixture, target string, archived bool) {
	teamTriggerMemberQuery(f, "team-1", "source").
		WillReturnRows(sqlmock.NewRows([]string{"session_id", "archived"}).AddRow("source-session", false))
	teamTriggerMemberQuery(f, "team-1", "target").
		WillReturnRows(sqlmock.NewRows([]string{"session_id", "archived"}).AddRow(target, archived))
}

func teamTriggerUpdate(f loopFixture, status string) *sqlmock.ExpectedExec {
	return f.sql.ExpectExec("UPDATE team_triggers SET status=").
		WithArgs(status, sqlmock.AnyArg(), "trigger", "team-1", "source", "target", "active", 0)
}

func TestUnitSol95TeamTriggerRetriesAndReplaysWithoutDuplicateWork(t *testing.T) {
	f := unitLoop(t)
	f.sql.ExpectBegin()
	teamTriggerQualified(f, "target-session", false)
	f.record("INSERT OR IGNORE INTO team_triggers", sqlmock.AnyArg(), "team-1", "source", "target", `{"content":"Review"}`,
		"deliver-once", sqlmock.AnyArg(), sqlmock.AnyArg())
	f.sql.ExpectQuery("SELECT id FROM team_triggers WHERE idempotency_key=").WithArgs("deliver-once", "team-1", "source", "target", `{"content":"Review"}`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("trigger"))
	f.sql.ExpectCommit()
	reply := sol30Request(t, f.m, "POST", "/api/actions/team.trigger.create",
		`{"teamId":"team-1","fromMemberId":"source","toSessionId":"target","content":"Review","idempotencyKey":"deliver-once"}`, "", 200)
	result := sol30Object(t, reply["data"])
	if result["id"] != "trigger" || result["maxRetries"] != float64(2) || result["status"] != "active" {
		t.Fatalf("trigger registration returned wrong canonical claim: %v", reply)
	}
	teamTriggerRow(f, "fired", 1)
	replay := sol30Request(t, f.m, "POST", "/api/actions/team.trigger.fire", `{"id":"trigger","artifactId":"proposal"}`, "", 200)
	if result := sol30Object(t, replay["data"]); result["idempotent"] != true || result["status"] != "fired" {
		t.Fatalf("completed trigger was re-executed: %v", replay)
	}
	teamTriggerRow(f, "failed", 2)
	retry := sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/actions/team.trigger.fire",
		`{"id":"trigger"}`, "", 409), "TEAM_TRIGGER_RETRIES_EXHAUSTED")
	if !strings.Contains(retry["message"].(string), "重试已达上限") {
		t.Fatalf("exhausted trigger did not explain outcome: %v", retry)
	}
	if len(f.events.entries) != 2 {
		t.Fatalf("replay or exhausted retry sent an additional team event: %v", f.events.kinds())
	}
}

func TestUnitSol95TeamTriggerRegistersReferenceBeforeTargetTurn(t *testing.T) {
	for _, archived := range []bool{false, true} {
		label := "publishes scoped agent reply"
		if archived {
			label = "archived target records dispatch failure"
		}
		t.Run(label, func(t *testing.T) {
			f := unitLoop(t)
			gate := make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			defer func() { release(); f.m.wg.Wait() }()
			f.m.store = sol30CardTurnGate{chatStore: f.m.store, ready: gate}
			session := coreSession.Session{ID: "target-session", Title: "Engineering", Archived: int64(boolInt(archived))}
			f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{session}}
			teamTriggerRow(f, "active", 0)
			teamTriggerQualified(f, session.ID, archived)
			deliveryID := &sol30GeneratedID{prefix: "deliv-"}
			f.sql.ExpectBegin()
			teamTriggerQualified(f, session.ID, archived)
			if archived {
				teamTriggerUpdate(f, "failed").WillReturnResult(sqlmock.NewResult(0, 1))
			} else {
				teamTriggerUpdate(f, "fired").WillReturnResult(sqlmock.NewResult(0, 1))
				f.record("INSERT INTO team_deliverables", deliveryID, "team-1", "source", "target", "artifact", "Review evidence", sqlmock.AnyArg())
				f.record("INSERT INTO turns", sqlmock.AnyArg(), session.ID, "running", sqlmock.AnyArg(), 0)
				f.record("INSERT INTO messages", sqlmock.AnyArg(), session.ID, RoleAgent, "", sqlmock.AnyArg(), StatusStreaming, "", "", "", "", "", "")
			}
			f.sql.ExpectCommit()
			if !archived {
				f.write("INSERT INTO decisions")
				f.emptyHistory(session.ID)
				f.write("UPDATE messages SET category", CategoryConsultation, sqlmock.AnyArg())
				f.write("UPDATE messages SET text = text", "收到", sqlmock.AnyArg())
				f.write("UPDATE messages SET reasoning_content", "", sqlmock.AnyArg())
				f.terminalWrites(sqlmock.AnyArg(), sqlmock.AnyArg(), StatusDone, "ended", true)
				f.m.provider = loopProvider{func(_ context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
					last := req.Messages[len(req.Messages)-1]
					if last.Content != "团队触发：Review evidence" {
						t.Errorf("target lost the handoff summary: %s", last.Content)
					}
					return loopStream(loopDelta("收到")), nil
				}}
			}
			result, err := f.m.fireTeamTrigger(t.Context(), "trigger", "artifact", "Review evidence")
			release()
			f.m.wg.Wait()
			if archived {
				var actionErr *actionError
				if result != nil || !errors.As(err, &actionErr) || actionErr.Code != "TEAM_TRIGGER_FAILED" ||
					actionErr.Status != 409 || !strings.Contains(actionErr.Message, "会话已归档") {
					t.Fatalf("archive dispatch should fail without a reference: %v (%v)", result, err)
				}
				if !reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeTeamTriggerFailed}) {
					t.Fatalf("archived target emitted unexpected events: %v", f.events.kinds())
				}
				return
			}
			if err != nil || result["started"] != true || result["status"] != "fired" || result["deliverableId"] != deliveryID.id {
				t.Fatalf("trigger dispatch result = %v (%v)", result, err)
			}
			var sends int
			for _, ev := range f.events.entries {
				switch ev.typ {
				case eventlog.TypeTeamDeliverableReady:
					data := sol30Object(t, ev.data)
					if data["deliverableId"] != deliveryID.id || data["artifactId"] != "artifact" || data["sessionId"] != session.ID {
						t.Fatalf("registered reference = %v", data)
					}
					sends++
				case eventlog.TypeTeamTriggerFailed:
					t.Fatalf("accepted delivery published failure: %+v", ev)
				case eventlog.TypeMessageCreated:
					msg := ev.data.(Message)
					if msg.Role == RoleUser || msg.SessionID != session.ID {
						t.Fatalf("team handoff leaked a user message: %+v", msg)
					}
				}
			}
			if sends != 1 {
				t.Fatalf("unexpected team readiness events: %v", f.events.kinds())
			}
		})
	}
}

func TestUnitSol95TeamTriggerRegistrationReplaysCanonicalIDAndRejectsFailedWrite(t *testing.T) {
	f := unitLoop(t)
	const body = `{"teamId":"team-1","fromMemberId":"source","toSessionId":"target","content":"Verify quote"}`
	const path = "/api/actions/team.trigger.create"
	key := "trigger:team-1:source:target:" + contentHashString("Verify quote")
	for _, affected := range []int64{1, 0} {
		f.sql.ExpectBegin()
		teamTriggerQualified(f, "target-session", false)
		f.sql.ExpectExec("INSERT OR IGNORE INTO team_triggers").
			WithArgs(sqlmock.AnyArg(), "team-1", "source", "target", `{"content":"Verify quote"}`, key, sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, affected))
		f.sql.ExpectQuery("SELECT id FROM team_triggers WHERE idempotency_key").WithArgs(key, "team-1", "source", "target", `{"content":"Verify quote"}`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("trigger-canonical"))
		f.sql.ExpectCommit()
		res := sol30Request(t, f.m, "POST", path, body, "", 200)
		out := sol30Object(t, res["data"])
		if out["id"] != "trigger-canonical" || out["teamId"] != "team-1" || out["toMemberId"] != "target" || out["status"] != "active" {
			t.Fatalf("trigger receipt lost committed identity: %v", out)
		}
	}
	f.sql.ExpectBegin()
	teamTriggerQualified(f, "target-session", false)
	f.sql.ExpectExec("INSERT OR IGNORE INTO team_triggers").WillReturnError(errors.New("registration unavailable"))
	f.sql.ExpectRollback()
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", path, body, "", 500), "ACTION_INTERNAL")
	if !reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeActionExecuted, eventlog.TypeActionExecuted}) {
		t.Fatalf("registration failure published trigger event or success: %v", f.events.kinds())
	}
}

func TestUnitSol95TeamTriggerWriteFailuresNeverLaunchTarget(t *testing.T) {
	for _, failure := range []string{"trigger missing", "deliverable write failed", "trigger status write failed", "trigger commit failed"} {
		t.Run(failure, func(t *testing.T) {
			f := unitLoop(t)
			f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "child", ParentID: "lead"}}}
			f.m.provider = loopProvider{func(context.Context, llm.ChatRequest) (<-chan llm.Event, error) {
				t.Error("uncommitted delivery reached target model")
				return nil, errors.New("unexpected provider invocation")
			}}
			status, code := 500, "ACTION_INTERNAL"
			if failure == "trigger missing" {
				f.sql.ExpectQuery("FROM team_triggers WHERE id=").WithArgs("trigger").WillReturnError(sql.ErrNoRows)
				status, code = 404, "TEAM_TRIGGER_NOT_FOUND"
			} else {
				teamTriggerRow(f, "active", 0)
				teamTriggerQualified(f, "child", false)
				f.sql.ExpectBegin()
				teamTriggerQualified(f, "child", false)
				update := teamTriggerUpdate(f, "fired")
				fault := errors.New("trigger persistence unavailable")
				if failure == "trigger status write failed" {
					update.WillReturnError(fault)
				} else {
					update.WillReturnResult(sqlmock.NewResult(1, 1))
					insert := f.sql.ExpectExec("INSERT INTO team_deliverables").WithArgs(sqlmock.AnyArg(), "team-1", "source", "target", "source-file", "Summary", sqlmock.AnyArg())
					if failure == "deliverable write failed" {
						insert.WillReturnError(fault)
					} else {
						insert.WillReturnResult(sqlmock.NewResult(1, 1))
						f.record("INSERT INTO turns", sqlmock.AnyArg(), "child", "running", sqlmock.AnyArg(), 0)
						f.record("INSERT INTO messages", sqlmock.AnyArg(), "child", RoleAgent, "", sqlmock.AnyArg(), StatusStreaming, "", "", "", "", "", "")
					}
				}
				if failure == "trigger commit failed" {
					f.sql.ExpectCommit().WillReturnError(fault)
				} else {
					f.sql.ExpectRollback()
				}
			}
			resp := sol30Request(t, f.m, "POST", "/api/actions/team.trigger.fire",
				`{"id":"trigger","artifactId":"source-file","summary":"Summary"}`, "", status)
			sol30ErrorCode(t, resp, code)
			f.m.wg.Wait()
			if resp["data"] != nil || len(f.m.active) != 0 || len(f.events.entries) != 0 {
				t.Fatalf("failed trigger launched target or published delivery: %v, events=%v", resp, f.events.kinds())
			}
		})
	}
}

func TestUnitSol95TemplateReplacementRollsBackWhenRoleCannotBeStored(t *testing.T) {
	f := unitLoop(t)
	const tpl = "tpl-review"
	const body = `{"sessionId":"lead","templateId":"tpl-review","name":"Review group","roles":[{"roleKey":"reviewer","title":"New Reviewer"}]}`
	f.sql.ExpectQuery("SELECT version FROM team_templates WHERE id").WithArgs(tpl).
		WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(2))
	f.sql.ExpectBegin()
	f.record("INSERT INTO team_templates", tpl, "Review group", 3, "", sqlmock.AnyArg(), sqlmock.AnyArg())
	f.record("DELETE FROM team_template_roles", tpl)
	f.sql.ExpectExec("INSERT INTO team_template_roles").
		WithArgs(sqlmock.AnyArg(), tpl, "reviewer", "New Reviewer", "generic", "", "", "null", "", "", "null", "null", "", 0).
		WillReturnError(errors.New("roles storage unavailable"))
	f.sql.ExpectRollback()
	out := sol30Request(t, f.m, "POST", "/api/actions/team.template.upsert", body, "", 500)
	sol30ErrorCode(t, out, "ACTION_INTERNAL")
	if len(f.events.entries) != 0 || out["data"] != nil {
		t.Fatalf("incomplete template was applied: %v, events=%v", out, f.events.kinds())
	}
	teamTemplateQuery(f, tpl, "Old group", "", 2, teamRoleRows([][4]string{{"reviewer", "Existing Reviewer", "generic", "reviewer"}}))
	data := sol30Object(t, sol30Request(t, f.m, "POST", "/api/actions/team.template.get", `{"id":"tpl-review"}`, "", 200)["data"])
	if data["version"] != float64(2) || sol30Object(t, data["roles"].([]any)[0])["title"] != "Existing Reviewer" {
		t.Fatalf("role replacement failure lost previous template: %v", data)
	}
}
