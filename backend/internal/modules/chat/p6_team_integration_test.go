package chat

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/core/module"
	"simo/internal/core/store"
	coretask "simo/internal/core/task"
	"simo/internal/modules/sessions"
	tasksModule "simo/internal/modules/tasks"
	"simo/internal/platform/sqlite"
	"simo/internal/platform/workspace"
)

func p6ShortTeamSite(t *testing.T) (*Module, *http.ServeMux, *tasksModule.Module) {
	t.Helper()
	tempRoot := os.TempDir()
	if runtime.GOOS != "windows" {
		tempRoot = "/tmp"
	}
	home, err := os.MkdirTemp(tempRoot, "p6-team-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	db, err := sqlite.Open(filepath.Join(home, "simo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sandbox, err := workspace.New(home, filepath.Join(home, "workspace"), filepath.Join(home, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(db)
	events := eventlog.New(st)
	tasks := tasksModule.New(st, events, slog.Default(), sandbox)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := tasks.Stop(ctx); err != nil {
			t.Errorf("wait for team task executors before closing the test database: %v", err)
		}
	})
	ss := sessions.New(st, slog.Default(), sessions.Options{Workspace: sandbox, Tasks: tasks})
	tasks.SetSessions(ss)
	chatModule := New(st, events, nil, tasks, nil, sandbox, nil, Options{Sessions: ss})
	mux := http.NewServeMux()
	if err := db.Migrate(t.Context(), "core/eventlog", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	for _, mod := range []module.Module{ss, chatModule, tasks} {
		if err := db.Migrate(t.Context(), mod.ID(), mod.Migrations()); err != nil {
			t.Fatal(err)
		}
		mod.Register(mux)
	}
	return chatModule, mux, tasks
}

func TestIntegrationP6TeamRosterMembersIsolationTriggersAndBoardReload(t *testing.T) {
	m, mux := generationSite(t)
	draft := fiveHTTP(t, mux, "POST", "/api/sessions", map[string]any{"parentId": "main", "title": "P6 team lead"}, http.StatusCreated)
	lead := stringArg(sol30Object(t, draft["session"]), "id")
	if lead == "" || draft["draft"] != true {
		t.Fatalf("test setup should create a lazy session draft: %v", draft)
	}
	roster := fiveHTTP(t, mux, "GET", "/api/agents", nil, http.StatusOK)
	agents, ok := roster["agents"].([]any)
	if !ok || len(agents) == 0 {
		t.Fatal("agent roster was empty")
	}
	template := i95ChatObjectAction(t, mux, "team.template.upsert", map[string]any{
		"sessionId": lead, "name": "P6 Review", "roles": []any{
			map[string]any{"title": "Researcher", "roleKey": "researcher", "agentId": "researcher"},
			map[string]any{"title": "Builder", "roleKey": "builder", "agentId": "builder"},
		},
	})
	templateID := stringArg(template, "id")
	if templateID == "" {
		t.Fatalf("saved template has no ID: %v", template)
	}
	created := i95ChatObjectAction(t, mux, "team.create", map[string]any{"sessionId": lead, "templateId": templateID})
	team := sol30Object(t, created["team"])
	teamID := stringArg(team, "id")
	members := i95ChatTeamMembersByRole(t, created["members"], 2)
	if teamID == "" || stringArg(members["researcher"], "sessionId") == stringArg(members["builder"], "sessionId") {
		t.Fatalf("team did not create distinct member sessions: %v", created)
	}
	projection := fiveHTTP(t, mux, "GET", "/api/sessions/"+lead+"/team", nil, http.StatusOK)
	if stringArg(sol30Object(t, projection["team"]), "id") != teamID || len(i95ChatItems(t, projection["members"], 2)) != 2 {
		t.Fatalf("persisted team projection does not match creation: %v", projection)
	}
	// Every projection distinguishes a real empty list from a storage failure.
	// Exercise the actual HTTP readers with unavailable backing tables so a
	// partial response cannot be mistaken for a team with no members or work.
	i95ChatExec(t, m, "ALTER TABLE team_members RENAME TO p6_members_unavailable")
	fiveHTTP(t, mux, http.MethodGet, "/api/teams/"+teamID+"/members", nil, http.StatusInternalServerError)
	fiveHTTP(t, mux, http.MethodGet, "/api/teams/"+teamID, nil, http.StatusInternalServerError)
	fiveHTTP(t, mux, http.MethodGet, "/api/sessions/"+lead+"/team", nil, http.StatusInternalServerError)
	fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.get", map[string]any{"sessionId": lead}, http.StatusInternalServerError)
	i95ChatExec(t, m, "ALTER TABLE p6_members_unavailable RENAME TO team_members")
	i95ChatExec(t, m, "ALTER TABLE team_deliverables RENAME TO p6_deliverables_unavailable")
	fiveHTTP(t, mux, http.MethodGet, "/api/teams/"+teamID, nil, http.StatusInternalServerError)
	fiveHTTP(t, mux, http.MethodGet, "/api/teams/"+teamID+"/deliverables", nil, http.StatusInternalServerError)
	fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.deliverables", map[string]any{"sessionId": lead, "id": teamID}, http.StatusInternalServerError)
	i95ChatExec(t, m, "ALTER TABLE p6_deliverables_unavailable RENAME TO team_deliverables")
	i95ChatExec(t, m, "ALTER TABLE team_triggers RENAME TO p6_triggers_unavailable")
	fiveHTTP(t, mux, http.MethodGet, "/api/teams/"+teamID, nil, http.StatusInternalServerError)
	fiveHTTP(t, mux, http.MethodGet, "/api/teams/"+teamID+"/triggers", nil, http.StatusInternalServerError)
	fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.triggers", map[string]any{"sessionId": lead, "id": teamID}, http.StatusInternalServerError)
	i95ChatExec(t, m, "ALTER TABLE p6_triggers_unavailable RENAME TO team_triggers")
	from := stringArg(members["researcher"], "sessionId")
	to := stringArg(members["builder"], "sessionId")
	sent := i95ChatObjectAction(t, mux, "team.message.send", map[string]any{
		"sessionId": lead, "teamId": teamID, "fromSessionId": from, "toSessionId": to,
		"content": "P6 private review", "idempotencyKey": "p6-private-review",
	})
	if stringArg(sent, "status") != "delivered" {
		t.Fatalf("internal member message was not delivered: %v", sent)
	}
	fiveHTTP(t, mux, "POST", "/api/actions/team.message.send", map[string]any{
		"sessionId": lead, "teamId": teamID, "fromSessionId": lead, "toSessionId": to,
		"content": "outsider must be denied", "idempotencyKey": "p6-outsider-denied",
	}, http.StatusForbidden)
	// Tool calls get their identity from the server-established session context;
	// setting fromSessionId to another member cannot impersonate that member.
	if _, err := m.executeAction(t.Context(), lead, "team.message.send", map[string]any{
		"teamId": teamID, "fromSessionId": from, "toSessionId": to,
		"content": "tool must not impersonate a member", "idempotencyKey": "p6-tool-impersonation-denied",
	}); err == nil {
		t.Fatal("lead session tool impersonated a member session")
	} else {
		var actionErr *actionError
		if !errors.As(err, &actionErr) || actionErr.Status != http.StatusForbidden {
			t.Fatalf("tool impersonation denial was not an explicit permission refusal: %v", err)
		}
	}
	trigger := i95ChatObjectAction(t, mux, "team.trigger.create", map[string]any{
		"sessionId": lead, "teamId": teamID, "fromMemberId": members["researcher"]["id"],
		"toSessionId": to, "content": "Review a deliverable", "idempotencyKey": "p6-trigger",
	})
	if stringArg(trigger, "status") != "active" {
		t.Fatalf("trigger was not saved active: %v", trigger)
	}
	thread := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/messages?sessionId="+lead, nil, http.StatusOK)
	if len(i95ChatItems(t, thread["messages"], 1)) != 1 {
		t.Fatalf("team lead could not read internal messages: %v", thread)
	}
	i95ChatExec(t, m, "ALTER TABLE teams RENAME TO p6_teams_unavailable")
	fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/messages?sessionId="+lead, nil, http.StatusInternalServerError)
	i95ChatExec(t, m, "ALTER TABLE p6_teams_unavailable RENAME TO teams")
	i95ChatExec(t, m, "ALTER TABLE team_messages RENAME TO p6_team_messages_unavailable")
	fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/messages?sessionId="+lead, nil, http.StatusInternalServerError)
	i95ChatExec(t, m, "ALTER TABLE p6_team_messages_unavailable RENAME TO team_messages")
	denied := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/messages?sessionId=main", nil, http.StatusForbidden)
	if denied["messages"] != nil || denied["total"] != nil {
		t.Fatalf("outsider received a partial internal-message projection: %v", denied)
	}
	fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/messages?sessionId=missing-session", nil, http.StatusForbidden)
	fiveHTTP(t, mux, "GET", "/api/teams/missing-team/messages?sessionId="+lead, nil, http.StatusForbidden)
	fiveHTTP(t, mux, "POST", "/api/actions/team.messages", map[string]any{"id": teamID, "sessionId": "main"}, http.StatusForbidden)
	i95ChatExec(t, m, "UPDATE team_members SET status='inactive' WHERE team_id=? AND session_id=?", teamID, from)
	fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/messages?sessionId="+from, nil, http.StatusForbidden)
	fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.trigger.fire", map[string]any{
		"sessionId": lead, "id": trigger["id"], "artifactId": "p6-revoked-source", "summary": "must not deliver",
	}, http.StatusForbidden)
	fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.message.send", map[string]any{
		"sessionId": from, "teamId": teamID, "fromSessionId": from, "toSessionId": to,
		"content": "revoked member cannot send", "idempotencyKey": "p6-revoked-member",
	}, http.StatusForbidden)
	var messageCount int
	if err := m.store.QueryRow(t.Context(), "SELECT COUNT(*) FROM team_messages WHERE team_id=?", teamID).Scan(&messageCount); err != nil || messageCount != 1 {
		t.Fatalf("revoked member write either leaked an error or changed internal messages: count=%d err=%v", messageCount, err)
	}
	i95ChatExec(t, m, "UPDATE team_members SET status='active' WHERE team_id=? AND session_id=?", teamID, from)
	memberThread := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/messages?sessionId="+from, nil, http.StatusOK)
	memberMessages := i95ChatItems(t, memberThread["messages"], 1)
	message := sol30Object(t, memberMessages[0])
	if memberThread["total"] != float64(1) || stringArg(sol30Object(t, message["payload"]), "content") != "P6 private review" {
		t.Fatalf("restored active member did not regain the committed team message: %v", memberThread)
	}
	i95ChatExec(t, m, "UPDATE sessions SET archived=1 WHERE id=?", to)
	fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.trigger.fire", map[string]any{
		"sessionId": lead, "id": trigger["id"], "artifactId": "p6-archived-target", "summary": "must not deliver",
	}, http.StatusConflict)
	var triggerStatus string
	if err := m.store.QueryRow(t.Context(), "SELECT status FROM team_triggers WHERE id=?", trigger["id"]).Scan(&triggerStatus); err != nil || triggerStatus != "failed" {
		t.Fatalf("archived-target trigger state=%q err=%v, want failed", triggerStatus, err)
	}
	var deliverableCount, targetMessageCount int
	if err := m.store.QueryRow(t.Context(), "SELECT COUNT(*) FROM team_deliverables WHERE team_id=?", teamID).Scan(&deliverableCount); err != nil {
		t.Fatal(err)
	}
	if err := m.store.QueryRow(t.Context(), "SELECT COUNT(*) FROM messages WHERE session_id=?", to).Scan(&targetMessageCount); err != nil || deliverableCount != 0 || targetMessageCount != 0 {
		t.Fatalf("archived member received a trigger side effect: deliverables=%d messages=%d err=%v", deliverableCount, targetMessageCount, err)
	}
	i95ChatExec(t, m, "UPDATE sessions SET archived=0 WHERE id=?", to)
	triggers := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/triggers", nil, http.StatusOK)
	if len(i95ChatItems(t, triggers["triggers"], 1)) != 1 {
		t.Fatalf("trigger read projection diverged from saved action: %v", triggers)
	}
	exhausted := i95ChatObjectAction(t, mux, "team.trigger.create", map[string]any{
		"sessionId": lead, "teamId": teamID, "fromMemberId": members["researcher"]["id"],
		"toSessionId": to, "content": "Retry-boundary review", "idempotencyKey": "p6-trigger-exhausted",
	})
	i95ChatExec(t, m, "UPDATE team_triggers SET retry_count=max_retries WHERE id=?", exhausted["id"])
	fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.trigger.fire", map[string]any{
		"sessionId": lead, "id": exhausted["id"], "artifactId": "p6-exhausted-artifact", "summary": "must stay undelivered",
	}, http.StatusConflict)
	var exhaustedDeliverables int
	if err := m.store.QueryRow(t.Context(), "SELECT COUNT(*) FROM team_deliverables WHERE team_id=? AND artifact_id='p6-exhausted-artifact'", teamID).Scan(&exhaustedDeliverables); err != nil || exhaustedDeliverables != 0 {
		t.Fatalf("exhausted trigger created a delivery: count=%d err=%v", exhaustedDeliverables, err)
	}
	board := fiveHTTP(t, mux, "GET", "/api/team?sessionId="+lead, nil, http.StatusOK)
	if len(i95ChatItems(t, board["members"], 2)) != 2 {
		t.Fatalf("team board did not expose the two persisted child sessions: %v", board)
	}
}

func TestIntegrationP6TeamDefaultsAndOptionalDeliveryServiceBoundaries(t *testing.T) {
	m, mux, _ := p6ShortTeamSite(t)
	defaultTeam, defaultMembers, err := m.createTeam(t.Context(), " ", " ", nil)
	if err != nil || defaultTeam["leadSessionId"] != "main" || defaultTeam["name"] != "团队" || len(defaultMembers) != 0 {
		t.Fatalf("empty team request should use the persisted main session and default name: team=%v members=%v err=%v", defaultTeam, defaultMembers, err)
	}
	if _, _, err := m.createTeam(t.Context(), "missing-p6-lead", "Invalid", nil); err == nil {
		t.Fatal("team creation accepted a nonexistent coordinator session")
	}
	fiveHTTP(t, mux, http.MethodGet, "/api/teams/"+stringArg(defaultTeam, "id")+"/messages", nil, http.StatusForbidden)
	draftService, ok := m.sessions.(interface {
		CreateDraft(context.Context, string, string) (sessions.Session, error)
		IsDraft(context.Context, string) bool
	})
	if !ok {
		t.Fatal("session service does not expose its real lazy-draft lifecycle")
	}
	draft, err := draftService.CreateDraft(t.Context(), "main", "P6 draft team coordinator")
	if err != nil {
		t.Fatal(err)
	}
	draftTeam, _, err := m.createTeam(t.Context(), draft.ID, "Draft-owned team", nil)
	if err != nil || draftService.IsDraft(t.Context(), draft.ID) {
		t.Fatalf("team creation did not materialize its lazy coordinator session: team=%v isDraft=%v err=%v", draftTeam, draftService.IsDraft(t.Context(), draft.ID), err)
	}
	if err := m.store.QueryRow(t.Context(), "SELECT id FROM sessions WHERE id=?", draft.ID).Scan(new(string)); err != nil {
		t.Fatalf("materialized coordinator session was not persisted: %v", err)
	}
	archivedDraft, err := draftService.CreateDraft(t.Context(), "main", "P6 archived-parent draft")
	if err != nil {
		t.Fatal(err)
	}
	i95ChatExec(t, m, "UPDATE sessions SET archived=1 WHERE id='main'")
	_, _, materializeErr := m.createTeam(t.Context(), archivedDraft.ID, "Must not persist", nil)
	i95ChatExec(t, m, "UPDATE sessions SET archived=0 WHERE id='main'")
	if materializeErr == nil || !draftService.IsDraft(t.Context(), archivedDraft.ID) {
		t.Fatalf("a draft under an archived parent was accepted or discarded: isDraft=%v err=%v", draftService.IsDraft(t.Context(), archivedDraft.ID), materializeErr)
	}

	lead := i95ChatSession(t, mux, "main", "P6 optional delivery lead")
	created := i95ChatObjectAction(t, mux, "team.create", map[string]any{
		"sessionId": lead, "name": "Optional delivery", "members": []any{
			map[string]any{"name": "Researcher", "roleKey": "researcher", "agentId": "researcher"},
			map[string]any{"name": "Builder", "roleKey": "builder", "agentId": "builder"},
		},
	})
	teamID := stringArg(sol30Object(t, created["team"]), "id")
	members := i95ChatTeamMembersByRole(t, created["members"], 2)
	_, err = m.executeAction(t.Context(), lead, "team.tasks.dispatch", map[string]any{"teamId": "", "goal": "missing team", "clientMutationId": "missing-team", "assignments": []any{}})
	if err == nil {
		t.Fatal("team task dispatch accepted an omitted required team and member scope")
	}
	previousTaskService := m.taskSvc
	m.taskSvc = nil
	_, err = m.executeAction(t.Context(), lead, "team.tasks.dispatch", map[string]any{
		"teamId": teamID, "goal": "unsupported service", "clientMutationId": "unsupported-service",
		"assignments": []any{
			map[string]any{"memberId": members["researcher"]["id"]},
			map[string]any{"memberId": members["builder"]["id"]},
		},
	})
	m.taskSvc = previousTaskService
	var actionErr *actionError
	if !errors.As(err, &actionErr) || actionErr.Status != http.StatusNotImplemented {
		t.Fatalf("missing team batch capability status=%v err=%v, want not implemented", actionErr, err)
	}
	previousEvents := m.events
	m.events = nil
	sent, err := m.sendTeamMessage(t.Context(), teamID, stringArg(members["researcher"], "sessionId"),
		stringArg(members["builder"], "sessionId"), "delivery without event stream", "p6-no-event-stream")
	m.events = previousEvents
	if err != nil || sent["status"] != "delivered" {
		t.Fatalf("team delivery without the optional event log failed: result=%v err=%v", sent, err)
	}
	readback := fiveHTTP(t, mux, http.MethodGet, "/api/teams/"+teamID+"/messages?sessionId="+lead, nil, http.StatusOK)
	if len(i95ChatItems(t, readback["messages"], 1)) != 1 {
		t.Fatalf("optional event-log delivery was not durable: %v", readback)
	}
}

type p6TeamExecutionGate struct {
	entered chan coretask.ExecutionRequest
	release chan struct{}
	once    sync.Once
}

func newP6TeamExecutionGate() *p6TeamExecutionGate {
	return &p6TeamExecutionGate{entered: make(chan coretask.ExecutionRequest, 8), release: make(chan struct{})}
}

func (g *p6TeamExecutionGate) ExecuteTask(ctx context.Context, request coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
	g.entered <- request
	select {
	case <-g.release:
		return coretask.ExecutionResult{Summary: "可核验结论已完成", Report: "已完成团队成员任务。", Steps: 1}, nil
	case <-ctx.Done():
		return coretask.ExecutionResult{}, ctx.Err()
	}
}

type p6TeamExecutionFailure struct{}

func (p6TeamExecutionFailure) ExecuteTask(context.Context, coretask.ExecutionRequest) (coretask.ExecutionResult, error) {
	return coretask.ExecutionResult{}, errors.New("fixture executor unavailable")
}

func (g *p6TeamExecutionGate) unblock() { g.once.Do(func() { close(g.release) }) }

func TestIntegrationP6TeamTasksExecuteInParallelPersistProgressAndCancelByMemberScope(t *testing.T) {
	m, mux, taskService := p6ShortTeamSite(t)
	lead := i95ChatSession(t, mux, "main", "P6 parallel lead")
	taskService.StartDelay = 0
	firstGate := newP6TeamExecutionGate()
	taskService.SetExecutor(firstGate)
	teamPayload := i95ChatObjectAction(t, mux, "team.create", map[string]any{
		"sessionId": lead, "name": "Parallel review", "members": []any{
			map[string]any{"name": "Researcher", "roleKey": "researcher", "agentId": "researcher"},
			map[string]any{"name": "Builder", "roleKey": "builder", "agentId": "builder"},
		},
	})
	team := sol30Object(t, teamPayload["team"])
	teamID := stringArg(team, "id")
	members := i95ChatTeamMembersByRole(t, teamPayload["members"], 2)
	validAssignments := []any{
		map[string]any{"memberId": members["researcher"]["id"], "title": "Researcher: verify source evidence"},
		map[string]any{"memberId": members["builder"]["id"], "title": "Builder: check calculations"},
	}
	expectDispatchStatus := func(sessionID, targetTeam string, assignments []any, want int) {
		t.Helper()
		_, err := m.executeAction(t.Context(), sessionID, "team.tasks.dispatch", map[string]any{
			"teamId": targetTeam, "clientMutationId": "p6-invalid",
			"goal": "invalid request", "assignments": assignments,
		})
		var actionErr *actionError
		if !errors.As(err, &actionErr) || actionErr.Status != want {
			t.Fatalf("dispatch refusal status=%v, want %d (err=%v)", actionErr, want, err)
		}
	}
	expectDispatchStatus(lead, "missing-team", validAssignments, http.StatusNotFound)
	expectDispatchStatus("main", teamID, validAssignments, http.StatusForbidden)
	expectDispatchStatus(lead, teamID, []any{validAssignments[0]}, http.StatusBadRequest)
	expectDispatchStatus(lead, teamID, []any{validAssignments[0], validAssignments[0]}, http.StatusBadRequest)
	expectDispatchStatus(lead, teamID, []any{
		map[string]any{"memberId": "outsider-member", "title": "Outsider"}, validAssignments[1],
	}, http.StatusForbidden)
	assignments := []any{
		map[string]any{"memberId": members["researcher"]["id"], "title": "Researcher: verify source evidence"},
		map[string]any{"memberId": members["builder"]["id"], "title": "Builder: check calculations"},
	}
	dispatch := func(key string) map[string]any {
		t.Helper()
		return i95ChatObjectAction(t, mux, "team.tasks.dispatch", map[string]any{
			"sessionId": lead, "teamId": teamID, "clientMutationId": key,
			"goal": "独立核验材料并给出有来源的结论", "assignments": assignments,
		})
	}
	i95ChatExec(t, m, `CREATE TRIGGER p6_team_task_insert_fault BEFORE INSERT ON tasks
		WHEN NEW.kind='team' BEGIN SELECT RAISE(FAIL,'injected team task persistence failure'); END`)
	fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.tasks.dispatch", map[string]any{
		"sessionId": lead, "teamId": teamID, "clientMutationId": "p6-parallel-main",
		"goal": "独立核验材料并给出有来源的结论", "assignments": assignments,
	}, http.StatusInternalServerError)
	var batchCount, teamTaskCount, coordinatorReceiptCount int
	for query, dest := range map[string]*int{
		"SELECT COUNT(*) FROM task_batches WHERE session_id=? AND client_mutation_id=?": &batchCount,
		"SELECT COUNT(*) FROM tasks WHERE kind='team' AND session_id IN (?,?)":          &teamTaskCount,
		"SELECT COUNT(*) FROM messages WHERE category='task' AND session_id=?":          &coordinatorReceiptCount,
	} {
		var err error
		switch query {
		case "SELECT COUNT(*) FROM task_batches WHERE session_id=? AND client_mutation_id=?":
			err = m.store.QueryRow(t.Context(), query, lead, "p6-parallel-main").Scan(dest)
		case "SELECT COUNT(*) FROM tasks WHERE kind='team' AND session_id IN (?,?)":
			err = m.store.QueryRow(t.Context(), query, members["researcher"]["sessionId"], members["builder"]["sessionId"]).Scan(dest)
		default:
			err = m.store.QueryRow(t.Context(), query, lead).Scan(dest)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if batchCount != 0 || teamTaskCount != 0 || coordinatorReceiptCount != 0 {
		t.Fatalf("failed dispatch left a partial batch: receipt=%d tasks=%d coordinatorMessages=%d", batchCount, teamTaskCount, coordinatorReceiptCount)
	}
	i95ChatExec(t, m, "ALTER TABLE teams RENAME TO p6_dispatch_teams_unavailable")
	fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.tasks.dispatch", map[string]any{
		"sessionId": lead, "teamId": teamID, "clientMutationId": "p6-team-read-failure",
		"goal": "独立核验材料并给出有来源的结论", "assignments": assignments,
	}, http.StatusInternalServerError)
	i95ChatExec(t, m, "ALTER TABLE p6_dispatch_teams_unavailable RENAME TO teams")
	i95ChatExec(t, m, "ALTER TABLE team_members RENAME TO p6_dispatch_members_unavailable")
	fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.tasks.dispatch", map[string]any{
		"sessionId": lead, "teamId": teamID, "clientMutationId": "p6-member-read-failure",
		"goal": "独立核验材料并给出有来源的结论", "assignments": assignments,
	}, http.StatusInternalServerError)
	i95ChatExec(t, m, "ALTER TABLE p6_dispatch_members_unavailable RENAME TO team_members")
	i95ChatExec(t, m, "DROP TRIGGER p6_team_task_insert_fault")
	first := dispatch("p6-parallel-main")
	if stringArg(first, "batchId") == "" || first["idempotent"] == true || len(i95ChatItems(t, first["tasks"], 2)) != 2 {
		t.Fatalf("team tasks were not created as one durable batch: %v", first)
	}
	replay := dispatch("p6-parallel-main")
	if replay["batchId"] != first["batchId"] || replay["idempotent"] != true || len(i95ChatItems(t, replay["tasks"], 2)) != 2 {
		t.Fatalf("same team dispatch did not return the durable idempotent batch: %v", replay)
	}
	_, conflictErr := m.executeAction(t.Context(), lead, "team.tasks.dispatch", map[string]any{
		"teamId": teamID, "clientMutationId": "p6-parallel-main", "goal": "different request body", "assignments": assignments,
	})
	var conflictAction *actionError
	var conflictConv *tasksModule.ConvError
	if conflictErr == nil || (!errors.As(conflictErr, &conflictAction) && !errors.As(conflictErr, &conflictConv)) ||
		(conflictAction != nil && conflictAction.Status != http.StatusConflict) ||
		(conflictConv != nil && conflictConv.Status != http.StatusConflict) {
		t.Fatalf("idempotency key reused for a different dispatch was not rejected: %v", conflictErr)
	}
	idsBySession := make(map[string]string, 2)
	for _, value := range i95ChatItems(t, first["tasks"], 2) {
		item := sol30Object(t, value)
		idsBySession[stringArg(item, "sessionId")] = stringArg(item, "id")
	}
	if len(idsBySession) != 2 {
		t.Fatalf("tasks were not assigned to distinct member sessions: %v", idsBySession)
	}
	seenExecutors := map[string]bool{}
	for range 2 {
		request := awaitChatTest(t, firstGate.entered, "both member task attempts enter the real executor before either is released")
		if request.Task.SessionID == lead || request.Task.SessionID == "" || request.Task.ExecutorAgentID == "" {
			t.Fatalf("team task lost member session or assigned agent: %+v", request.Task)
		}
		seenExecutors[request.Task.ExecutorAgentID] = true
		board := fiveHTTP(t, mux, "GET", "/api/team?sessionId="+url.QueryEscape(request.Task.SessionID), nil, http.StatusOK)
		entries := i95ChatItems(t, board["members"], 1)
		row := sol30Object(t, entries[0])
		if row["taskId"] != request.Task.ID || row["status"] != coretask.StatusRunning || row["progress"].(float64) <= 0 {
			t.Fatalf("live board did not project actual running progress: %v", row)
		}
	}
	if !seenExecutors["agent:researcher"] || !seenExecutors["agent:builder"] {
		t.Fatalf("member task executors did not retain their role owners: %v", seenExecutors)
	}
	events, unsubscribe := m.events.Subscribe(t.Context())
	defer unsubscribe()
	firstGate.unblock()
	completed := map[string]bool{}
	for len(completed) < 2 {
		event := awaitChatTest(t, events, "both independent team tasks to report completion")
		if event.Type != eventlog.TypeTaskUpdated {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(event.Payload, &payload); err == nil && stringArg(payload, "id") != "" && payload["status"] == coretask.StatusDone {
			if want := idsBySession[stringArg(payload, "sessionId")]; want == stringArg(payload, "id") {
				completed[want] = true
			}
		}
	}

	secondGate := newP6TeamExecutionGate()
	taskService.SetExecutor(secondGate)
	second := dispatch("p6-parallel-cancel")
	newIDs := make(map[string]string, 2)
	for _, value := range i95ChatItems(t, second["tasks"], 2) {
		item := sol30Object(t, value)
		newIDs[stringArg(item, "sessionId")] = stringArg(item, "id")
	}
	for range 2 {
		awaitChatTest(t, secondGate.entered, "both retryable member tasks enter before cancellation")
	}
	for sessionID, taskID := range newIDs {
		fiveHTTP(t, mux, http.MethodPost, "/api/tasks/"+taskID+"/cancel?sessionId="+url.QueryEscape(lead), nil, http.StatusNotFound)
		response := fiveHTTP(t, mux, http.MethodPost, "/api/tasks/"+taskID+"/cancel?sessionId="+url.QueryEscape(sessionID), nil, http.StatusOK)
		cancelled := sol30Object(t, response["task"])
		if stringArg(cancelled, "status") != coretask.StatusCancelled {
			t.Fatalf("member task cancellation did not persist: %v", cancelled)
		}
	}
	secondGate.unblock()
	if got, err := taskService.List(t.Context(), lead); err != nil || len(got) != 0 {
		t.Fatalf("team tasks leaked into the coordinator task list: %v %v", got, err)
	}
	for sessionID, taskID := range newIDs {
		got, err := taskService.Get(t.Context(), taskID)
		if err != nil || got.SessionID != sessionID || got.Status != coretask.StatusCancelled {
			t.Fatalf("cancelled member task state = %+v, err=%v", got, err)
		}
	}

	failureEvents, unsubscribeFailure := m.events.Subscribe(t.Context())
	defer unsubscribeFailure()
	taskService.SetExecutor(p6TeamExecutionFailure{})
	failed := dispatch("p6-parallel-failure")
	failedIDs := make(map[string]string, 2)
	for _, value := range i95ChatItems(t, failed["tasks"], 2) {
		item := sol30Object(t, value)
		failedIDs[stringArg(item, "sessionId")] = stringArg(item, "id")
	}
	failedReports := make(map[string]bool, 2)
	for len(failedReports) < 2 {
		event := awaitChatTest(t, failureEvents, "both member task failures to appear in the durable board")
		if event.Type != eventlog.TypeTaskUpdated {
			continue
		}
		var payload map[string]any
		if json.Unmarshal(event.Payload, &payload) == nil && payload["status"] == coretask.StatusFailed {
			if want := failedIDs[stringArg(payload, "sessionId")]; want != "" && want == stringArg(payload, "id") {
				failedReports[want] = true
			}
		}
	}
	for memberSession, taskID := range failedIDs {
		board := fiveHTTP(t, mux, "GET", "/api/team?sessionId="+url.QueryEscape(memberSession), nil, http.StatusOK)
		found := false
		entries, ok := board["members"].([]any)
		if !ok {
			t.Fatalf("team board members have unexpected shape: %v", board["members"])
		}
		for _, value := range entries {
			row := sol30Object(t, value)
			if stringArg(row, "taskId") == taskID {
				found = stringArg(row, "status") == coretask.StatusFailed && strings.Contains(stringArg(row, "stateReason"), "执行失败")
			}
		}
		if !found {
			t.Fatalf("team board did not expose a safe failed state for %s: %v", taskID, board)
		}
	}
}
