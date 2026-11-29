package chat

import (
	"context"
	"database/sql"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreSession "simo/internal/core/session"
	"simo/internal/platform/llm"
)

func TestUnitFixTeamTriggerRequiresEligibleTeamMembers(t *testing.T) {
	for _, missing := range []string{"source", "target"} {
		for _, operation := range []string{"create", "fire"} {
			t.Run(operation+"/"+missing, func(t *testing.T) {
				f := unitLoop(t)
				path, body := "/api/actions/team.trigger.fire", `{"id":"trigger","artifactId":"review"}`
				if operation == "create" {
					path, body = "/api/actions/team.trigger.create", `{"teamId":"team-1","fromMemberId":"source","toSessionId":"target"}`
					f.sql.ExpectBegin()
				} else {
					teamTriggerRow(f, "active", 0)
				}
				if missing == "target" {
					teamTriggerMemberQuery(f, "team-1", "source").WillReturnRows(sqlmock.NewRows([]string{"session_id", "archived"}).
						AddRow("source-session", false))
				}
				teamTriggerMemberQuery(f, "team-1", missing).WillReturnError(sql.ErrNoRows)
				if operation == "create" {
					f.sql.ExpectRollback()
				}
				result := sol30Request(t, f.m, "POST", path, body, "", http.StatusForbidden)
				sol30ErrorCode(t, result, "TEAM_TRIGGER_MEMBER_DENIED")
				if result["data"] != nil || len(f.events.entries) != 0 || len(f.m.active) != 0 {
					t.Fatalf("membership denial produced delivery side effects: %v, events=%v, active=%v", result, f.events.kinds(), f.m.active)
				}
			})
		}
	}
}

func TestUnitFixTeamTriggerConcurrentClaimReplaysWinnerWithoutAnotherAdmission(t *testing.T) {
	f := unitLoop(t)
	f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "target-session", ParentID: "main"}}}
	f.m.provider = loopProvider{func(context.Context, llm.ChatRequest) (<-chan llm.Event, error) {
		t.Error("losing admission reached the target provider")
		return loopStream(loopDelta("unexpected")), nil
	}}
	teamTriggerRow(f, "active", 0)
	teamTriggerQualified(f, "target-session", false)
	f.sql.ExpectBegin()
	teamTriggerQualified(f, "target-session", false)
	teamTriggerUpdate(f, "fired").WillReturnResult(sqlmock.NewResult(0, 0))
	f.sql.ExpectRollback()
	teamTriggerRow(f, "fired", 1)

	out, err := f.m.fireTeamTrigger(t.Context(), "trigger", "review", "Review evidence")
	f.m.wg.Wait()
	if err != nil || out["idempotent"] != true || out["status"] != "fired" || out["deliverableId"] != nil ||
		len(f.events.entries) != 0 || len(f.m.active) != 0 {
		t.Fatalf("duplicate claim did not replay the winner cleanly: %v (%v), events=%v, active=%v", out, err, f.events.kinds(), f.m.active)
	}
}

func TestIntegrationFixTeamTriggerConcurrentDeliveryCommitsOneTargetTurn(t *testing.T) {
	m, _ := generationSite(t)
	ctx := t.Context()
	team, members, err := m.createTeam(ctx, "main", "Review group", []map[string]any{{"name": "Source"}, {"name": "Target"}})
	if err != nil || len(members) != 2 {
		t.Fatalf("setup could not create active team: %v %v (%v)", team, members, err)
	}
	byName := make(map[string]map[string]any, len(members))
	for _, member := range members {
		byName[stringArg(member, "name")] = member
	}
	teamID := stringArg(team, "id")
	sourceID := stringArg(byName["Source"], "id")
	targetID := stringArg(byName["Target"], "sessionId")
	trigger, err := m.createTeamTrigger(ctx, teamID, sourceID, targetID, "Review evidence", "")
	if err != nil || stringArg(trigger, "id") == "" {
		t.Fatalf("eligible member and session aliases did not register: %v (%v)", trigger, err)
	}
	var providerCalls atomic.Int64
	m.provider = loopProvider{func(_ context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
		providerCalls.Add(1)
		if got := req.Messages[len(req.Messages)-1].Content; got != "团队触发：Review evidence" {
			t.Errorf("target received %q", got)
		}
		return loopStream(loopDelta("收到")), nil
	}}

	start := make(chan struct{})
	type outcome struct {
		result map[string]any
		err    error
	}
	results := make(chan outcome, 2)
	for range cap(results) {
		go func() {
			<-start
			result, err := m.fireTeamTrigger(ctx, stringArg(trigger, "id"), "review", "Review evidence")
			results <- outcome{result, err}
		}()
	}
	close(start)
	var first, replay int
	for range cap(results) {
		r := <-results
		if r.err != nil || r.result["status"] != "fired" {
			t.Errorf("concurrent delivery failed: %v (%v)", r.result, r.err)
			continue
		}
		switch r.result["idempotent"] {
		case true:
			replay++
		case false:
			first++
		}
	}
	m.wg.Wait()
	if first != 1 || replay != 1 || providerCalls.Load() != 1 {
		t.Fatalf("delivery admissions=%d replays=%d model calls=%d", first, replay, providerCalls.Load())
	}
	var retries int
	if err := m.store.QueryRow(ctx, "SELECT retry_count FROM team_triggers WHERE id = ?", stringArg(trigger, "id")).Scan(&retries); err != nil || retries != 1 {
		t.Fatalf("committed attempt count = %d (%v)", retries, err)
	}
	for _, check := range []struct {
		query, id string
		want      int
	}{
		{"SELECT COUNT(*) FROM team_deliverables WHERE team_id = ? AND status='ready'", teamID, 1},
		{"SELECT COUNT(*) FROM turns WHERE session_id = ?", targetID, 1},
		{"SELECT COUNT(*) FROM messages WHERE session_id = ? AND role='user'", targetID, 0},
	} {
		var got int
		if err := m.store.QueryRow(ctx, check.query, check.id).Scan(&got); err != nil || got != check.want {
			t.Fatalf("%s got %d want %d (%v)", check.query, got, check.want, err)
		}
	}
}
