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
	fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/messages?sessionId=main", nil, http.StatusForbidden)
	fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/messages?sessionId=missing-session", nil, http.StatusForbidden)
	fiveHTTP(t, mux, "GET", "/api/teams/missing-team/messages?sessionId="+lead, nil, http.StatusForbidden)
	fiveHTTP(t, mux, "POST", "/api/actions/team.messages", map[string]any{"id": teamID, "sessionId": "main"}, http.StatusForbidden)
	i95ChatExec(t, m, "UPDATE team_members SET status='inactive' WHERE team_id=? AND session_id=?", teamID, from)
	fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/messages?sessionId="+from, nil, http.StatusForbidden)
	i95ChatExec(t, m, "UPDATE team_members SET status='active' WHERE team_id=? AND session_id=?", teamID, from)
	triggers := fiveHTTP(t, mux, "GET", "/api/teams/"+teamID+"/triggers", nil, http.StatusOK)
	if len(i95ChatItems(t, triggers["triggers"], 1)) != 1 {
		t.Fatalf("trigger read projection diverged from saved action: %v", triggers)
	}
	board := fiveHTTP(t, mux, "GET", "/api/team?sessionId="+lead, nil, http.StatusOK)
	if len(i95ChatItems(t, board["members"], 2)) != 2 {
		t.Fatalf("team board did not expose the two persisted child sessions: %v", board)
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
