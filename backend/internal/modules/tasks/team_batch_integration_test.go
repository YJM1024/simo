package tasks_test

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
	taskModule "simo/internal/modules/tasks"
)

func TestIntegrationP6TeamBatchPersistsReplaysAndScopesMemberTasks(t *testing.T) {
	site := newTaskSite(t, nil)
	firstSession, secondSession := site.child("P6 researcher"), site.child("P6 engineer")
	input := coretask.TeamBatchCreateInput{
		TeamID: "team-p6", SessionID: "main", ClientMutationID: "p6-team-batch-1",
		Goal: "Verify two independent deliverables", Assignments: []coretask.TeamTaskAssignment{
			{MemberID: "member-research", SessionID: firstSession, ExecutorAgentID: "agent:researcher", Title: "Research sources", Goal: "Verify cited facts", Steps: []string{"Read sources", " ", "Compare facts"}},
			{MemberID: "member-engineer", SessionID: secondSession, ExecutorAgentID: "agent:engineer", Title: "Check calculations", Goal: "Recompute totals"},
		},
	}
	created, err := site.tasks.CreateTeamBatch(site.ctx, input)
	if err != nil || len(created.Tasks) != 2 || created.BatchID == "" || created.MessageID == "" {
		t.Fatalf("team batch create: result=%+v err=%v", created, err)
	}
	if created.Tasks[0].SessionID == created.Tasks[1].SessionID ||
		created.Tasks[0].ExecutorAgentID == created.Tasks[1].ExecutorAgentID {
		t.Fatalf("team tasks did not preserve distinct member and executor ownership: %+v", created.Tasks)
	}
	if len(created.Tasks[0].Steps) != 2 || created.Tasks[0].Steps[0].Title != "Read sources" || created.Tasks[0].Steps[1].Title != "Compare facts" {
		t.Fatalf("explicit team task steps were not persisted: %+v", created.Tasks[0].Steps)
	}
	if got := site.number(`SELECT COUNT(*) FROM task_batches WHERE session_id=? AND client_mutation_id=?`, "main", input.ClientMutationID); got != 1 {
		t.Fatalf("batch idempotency receipt count=%d", got)
	}
	if got := site.number(`SELECT COUNT(*) FROM tasks WHERE batch_id=?`, created.BatchID); got != 2 {
		t.Fatalf("persisted member tasks=%d", got)
	}
	if got := site.number(`SELECT COUNT(*) FROM messages WHERE batch_id=? AND category='task'`, created.BatchID); got != 1 {
		t.Fatalf("coordinator receipt rows=%d", got)
	}
	for _, memberSession := range []string{firstSession, secondSession} {
		rows, err := site.tasks.List(site.ctx, memberSession)
		if err != nil || len(rows) != 1 || rows[0].BatchID != created.BatchID {
			t.Fatalf("member task projection for %s: %+v %v", memberSession, rows, err)
		}
	}
	if rows, err := site.tasks.List(site.ctx, "main"); err != nil || len(rows) != 0 {
		t.Fatalf("coordinator received child task rows: %+v %v", rows, err)
	}
	replayed, err := site.tasks.CreateTeamBatch(site.ctx, input)
	if err != nil || !replayed.Idempotent || replayed.BatchID != created.BatchID || len(replayed.Tasks) != 2 {
		t.Fatalf("team batch replay: %+v %v", replayed, err)
	}
	conflict := input
	conflict.Assignments = append([]coretask.TeamTaskAssignment(nil), input.Assignments...)
	conflict.Assignments[0].Title = "A different request"
	_, err = site.tasks.CreateTeamBatch(site.ctx, conflict)
	var convErr *taskModule.ConvError
	if !errors.As(err, &convErr) || convErr.Status != 409 {
		t.Fatalf("reusing a mutation ID for another assignment was not rejected: %v", err)
	}
	if got := site.number(`SELECT COUNT(*) FROM tasks WHERE batch_id=?`, created.BatchID); got != 2 {
		t.Fatalf("conflicting replay changed persisted task count to %d", got)
	}
	for _, task := range created.Tasks {
		if _, err := site.tasks.Cancel(site.ctx, task.ID); err != nil {
			t.Fatalf("cancel member task %s: %v", task.ID, err)
		}
	}
}

func TestIntegrationP6TeamBatchTransactionFailuresRollBack(t *testing.T) {
	site := newTaskSite(t, nil)
	firstSession, secondSession := site.child("P6 failure one"), site.child("P6 failure two")
	base := coretask.TeamBatchCreateInput{
		TeamID: "team-p6-failure", SessionID: "main", Goal: "Trigger transactional failure", Assignments: []coretask.TeamTaskAssignment{
			{MemberID: "member-one", SessionID: firstSession, ExecutorAgentID: "agent:one", Title: "First"},
			{MemberID: "member-two", SessionID: secondSession, ExecutorAgentID: "agent:two", Title: "Second"},
		},
	}
	exec := func(query string) error {
		return site.db.Write(site.ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(site.ctx, query)
			return err
		})
	}
	cases := []struct {
		name    string
		prepare string
		cleanup string
	}{
		{"receipt read fails", `ALTER TABLE task_batches RENAME TO p6_team_batches_saved`, `ALTER TABLE p6_team_batches_saved RENAME TO task_batches`},
		{"receipt write fails", `CREATE TRIGGER p6_fail_team_receipt BEFORE INSERT ON task_batches BEGIN SELECT RAISE(FAIL,'receipt denied'); END`, `DROP TRIGGER p6_fail_team_receipt`},
		{"task insert fails", `CREATE TRIGGER p6_fail_team_task BEFORE INSERT ON tasks BEGIN SELECT RAISE(FAIL,'task denied'); END`, `DROP TRIGGER p6_fail_team_task`},
		{"executor assignment fails", `CREATE TRIGGER p6_fail_team_executor BEFORE UPDATE OF executor_agent_id ON tasks BEGIN SELECT RAISE(FAIL,'executor denied'); END`, `DROP TRIGGER p6_fail_team_executor`},
		{"coordinator message fails", `CREATE TRIGGER p6_fail_team_message BEFORE INSERT ON messages WHEN NEW.category='task' BEGIN SELECT RAISE(FAIL,'message denied'); END`, `DROP TRIGGER p6_fail_team_message`},
	}
	for index, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if err := exec(test.prepare); err != nil {
				t.Fatal(err)
			}
			input := base
			input.ClientMutationID = "p6-team-transaction-" + string(rune('a'+index))
			_, err := site.tasks.CreateTeamBatch(site.ctx, input)
			if err == nil {
				t.Fatal("expected the injected transaction error")
			}
			if dropErr := exec(test.cleanup); dropErr != nil {
				t.Fatal(dropErr)
			}
			if got := site.number(`SELECT COUNT(*) FROM task_batches WHERE client_mutation_id=?`, input.ClientMutationID); got != 0 {
				t.Fatalf("failed dispatch committed %d receipts", got)
			}
			if got := site.number(`SELECT COUNT(*) FROM tasks WHERE batch_id LIKE 'batch-%' AND session_id IN (?,?)`, firstSession, secondSession); got != 0 {
				t.Fatalf("failed dispatch committed %d member tasks", got)
			}
		})
	}
}

func TestIntegrationP6TeamBatchRejectsInvalidAssignmentsWithoutSideEffects(t *testing.T) {
	site := newTaskSite(t, nil)
	firstSession, secondSession := site.child("P6 one"), site.child("P6 two")
	valid := coretask.TeamBatchCreateInput{
		TeamID: "team-p6", SessionID: "main", ClientMutationID: "p6-invalid-test", Goal: "Goal",
		Assignments: []coretask.TeamTaskAssignment{
			{MemberID: "member-one", SessionID: firstSession, Title: "First"},
			{MemberID: "member-two", SessionID: secondSession, Title: "Second"},
		},
	}
	cases := []struct {
		name   string
		mutate func(*coretask.TeamBatchCreateInput)
	}{
		{"missing team", func(input *coretask.TeamBatchCreateInput) { input.TeamID = " " }},
		{"missing session", func(input *coretask.TeamBatchCreateInput) { input.SessionID = " " }},
		{"missing mutation", func(input *coretask.TeamBatchCreateInput) { input.ClientMutationID = "" }},
		{"oversized mutation", func(input *coretask.TeamBatchCreateInput) { input.ClientMutationID = strings.Repeat("m", 65) }},
		{"missing goal", func(input *coretask.TeamBatchCreateInput) { input.Goal = " " }},
		{"oversized goal", func(input *coretask.TeamBatchCreateInput) { input.Goal = strings.Repeat("g", 2001) }},
		{"one assignment", func(input *coretask.TeamBatchCreateInput) { input.Assignments = input.Assignments[:1] }},
		{"too many assignments", func(input *coretask.TeamBatchCreateInput) {
			input.Assignments = append(input.Assignments, coretask.TeamTaskAssignment{MemberID: "three", SessionID: "session-three", Title: "Third"}, coretask.TeamTaskAssignment{MemberID: "four", SessionID: "session-four", Title: "Fourth"})
		}},
		{"duplicate member", func(input *coretask.TeamBatchCreateInput) {
			input.Assignments[1].MemberID = input.Assignments[0].MemberID
		}},
		{"duplicate session", func(input *coretask.TeamBatchCreateInput) {
			input.Assignments[1].SessionID = input.Assignments[0].SessionID
		}},
		{"blank title", func(input *coretask.TeamBatchCreateInput) { input.Assignments[0].Title = " " }},
		{"oversized title", func(input *coretask.TeamBatchCreateInput) { input.Assignments[0].Title = strings.Repeat("t", 121) }},
	}
	for index, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			input := valid
			input.ClientMutationID = valid.ClientMutationID + string(rune('a'+index))
			input.Assignments = append([]coretask.TeamTaskAssignment(nil), valid.Assignments...)
			test.mutate(&input)
			_, err := site.tasks.CreateTeamBatch(site.ctx, input)
			var convErr *taskModule.ConvError
			if !errors.As(err, &convErr) || convErr.Status != 400 {
				t.Fatalf("invalid batch should return 400, got %v", err)
			}
		})
	}
	if got := site.number(`SELECT COUNT(*) FROM task_batches WHERE session_id=?`, "main"); got != 0 {
		t.Fatalf("invalid requests persisted %d batch receipts", got)
	}
	if got := site.number(`SELECT COUNT(*) FROM tasks`); got != 0 {
		t.Fatalf("invalid requests persisted %d tasks", got)
	}
}
