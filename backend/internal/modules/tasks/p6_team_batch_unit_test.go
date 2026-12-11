package tasks

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func validP6TeamBatch() coretask.TeamBatchCreateInput {
	return coretask.TeamBatchCreateInput{
		TeamID: " team-1 ", SessionID: " main ", ClientMutationID: " p6-once ", Goal: " Verify the package ",
		Assignments: []coretask.TeamTaskAssignment{
			{MemberID: " member-1 ", SessionID: " child-1 ", ExecutorAgentID: "agent:reviewer", Title: " Review ", Goal: " Check claims ", Steps: []string{" Read ", " "}},
			{MemberID: "member-2", SessionID: "child-2", ExecutorAgentID: "agent:builder", Title: "Build", Goal: "Run checks"},
		},
	}
}

func TestUnitP6TeamBatchValidationRejectsInvalidInputsBeforeWriting(t *testing.T) {
	base := validP6TeamBatch()
	cases := []struct {
		name   string
		mutate func(*coretask.TeamBatchCreateInput)
	}{
		{"missing team/session/key", func(in *coretask.TeamBatchCreateInput) { in.TeamID = "" }},
		{"mutation key too long", func(in *coretask.TeamBatchCreateInput) { in.ClientMutationID = string(make([]byte, 65)) }},
		{"too few members", func(in *coretask.TeamBatchCreateInput) { in.Assignments = in.Assignments[:1] }},
		{"too many members", func(in *coretask.TeamBatchCreateInput) {
			in.Assignments = append(in.Assignments, coretask.TeamTaskAssignment{MemberID: "m3", SessionID: "s3", Title: "third"}, coretask.TeamTaskAssignment{MemberID: "m4", SessionID: "s4", Title: "fourth"})
		}},
		{"blank goal", func(in *coretask.TeamBatchCreateInput) { in.Goal = " " }},
		{"duplicate member", func(in *coretask.TeamBatchCreateInput) { in.Assignments[1].MemberID = in.Assignments[0].MemberID }},
		{"duplicate session", func(in *coretask.TeamBatchCreateInput) { in.Assignments[1].SessionID = in.Assignments[0].SessionID }},
		{"blank title", func(in *coretask.TeamBatchCreateInput) { in.Assignments[0].Title = " " }},
		{"long title", func(in *coretask.TeamBatchCreateInput) { in.Assignments[0].Title = string(make([]byte, maxTitleLen+1)) }},
		{"long goal", func(in *coretask.TeamBatchCreateInput) { in.Goal = string(make([]byte, maxGoalLen+1)) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := taskUnitFixture(t)
			input := base
			input.Assignments = append([]coretask.TeamTaskAssignment(nil), base.Assignments...)
			tc.mutate(&input)
			_, err := u.CreateTeamBatch(u.ctx, input)
			var convErr *ConvError
			if err == nil || !errors.As(err, &convErr) || convErr.Code != "invalid_team_batch" {
				t.Fatalf("invalid team batch error = %v", err)
			}
			u.quiet(t)
		})
	}
}

func TestUnitP6TeamBatchPersistsMembersAndReplaysOnlyMatchingAssignments(t *testing.T) {
	t.Run("create two owned rows atomically", func(t *testing.T) {
		u := taskUnitFixture(t)
		input := validP6TeamBatch()
		batchID := &generatedTaskID{prefix: "batch-"}
		messageID := &generatedTaskID{prefix: "msg-"}
		u.mock.ExpectBegin()
		u.mock.ExpectQuery("SELECT id,message_id FROM task_batches").WithArgs("main", "p6-once").WillReturnError(sql.ErrNoRows)
		u.mock.ExpectExec("INSERT INTO task_batches").WithArgs(batchID, "main", "p6-once", 2, messageID, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
		for _, assignment := range input.Assignments {
			u.mock.ExpectExec("INSERT INTO tasks").WillReturnResult(sqlmock.NewResult(0, 1))
			u.mock.ExpectExec("DELETE FROM task_steps").WillReturnResult(sqlmock.NewResult(0, 0))
			stepCount := 3
			if assignment.MemberID == " member-1 " {
				stepCount = 1
			}
			for range stepCount {
				u.mock.ExpectExec("INSERT INTO task_steps").WillReturnResult(sqlmock.NewResult(0, 1))
			}
			u.mock.ExpectExec("UPDATE tasks SET executor_agent_id").WillReturnResult(sqlmock.NewResult(0, 1))
		}
		u.mock.ExpectExec("INSERT INTO messages").WithArgs(messageID, "main", sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), batchID).WillReturnResult(sqlmock.NewResult(0, 1))
		u.mock.ExpectCommit()
		rows := taskRows(
			coretask.Task{ID: "task-1", SessionID: "child-1", Title: "Review", Status: "queued", Attempt: 1, BatchID: "batch-1", ExecutorAgentID: "agent:reviewer"},
			coretask.Task{ID: "task-2", SessionID: "child-2", Title: "Build", Status: "queued", Attempt: 1, BatchID: "batch-1", ExecutorAgentID: "agent:builder"},
		)
		u.mock.ExpectQuery("FROM tasks WHERE batch_id").WithArgs(batchID).WillReturnRows(rows)

		result, err := u.CreateTeamBatch(u.ctx, input)
		if err != nil || len(result.Tasks) != 2 || result.BatchID != batchID.value || result.Tasks[1].SessionID != "child-2" || result.Tasks[1].ExecutorAgentID != "agent:builder" || result.MessageID != messageID.value || result.Idempotent {
			t.Fatalf("created member tasks = %+v, %v", result, err)
		}
		if len(u.recorded.items) != 3 || u.recorded.items[0].kind != eventlog.TypeTaskCreated || u.recorded.items[1].kind != eventlog.TypeTaskCreated || u.recorded.items[2].kind != eventlog.TypeMessageCreated {
			t.Fatalf("team batch publication order = %+v", u.recorded.items)
		}
	})

	t.Run("replay matching receipt without re-admission", func(t *testing.T) {
		u := taskUnitFixture(t)
		input := validP6TeamBatch()
		u.mock.ExpectBegin()
		u.mock.ExpectQuery("SELECT id,message_id FROM task_batches").WithArgs("main", "p6-once").WillReturnRows(unitRows("id message_id", []driver.Value{"batch-1", "msg-1"}))
		u.mock.ExpectCommit()
		u.mock.ExpectQuery("FROM tasks WHERE batch_id").WithArgs("batch-1").WillReturnRows(taskRows(
			coretask.Task{ID: "task-1", SessionID: "child-1", Title: "Review", Goal: "Check claims", BatchID: "batch-1", ExecutorAgentID: "agent:reviewer"},
			coretask.Task{ID: "task-2", SessionID: "child-2", Title: "Build", Goal: "Run checks", BatchID: "batch-1", ExecutorAgentID: "agent:builder"},
		))
		result, err := u.CreateTeamBatch(u.ctx, input)
		if err != nil || !result.Idempotent || result.BatchID != "batch-1" || result.MessageID != "msg-1" || len(result.Tasks) != 2 || len(u.recorded.items) != 0 {
			t.Fatalf("matching replay = %+v, %v events=%+v", result, err, u.recorded.items)
		}
	})

	t.Run("replay rejects a different assignment", func(t *testing.T) {
		u := taskUnitFixture(t)
		input := validP6TeamBatch()
		input.Assignments[0].Title = "Changed"
		u.mock.ExpectBegin()
		u.mock.ExpectQuery("SELECT id,message_id FROM task_batches").WithArgs("main", "p6-once").WillReturnRows(unitRows("id message_id", []driver.Value{"batch-1", "msg-1"}))
		u.mock.ExpectCommit()
		u.mock.ExpectQuery("FROM tasks WHERE batch_id").WithArgs("batch-1").WillReturnRows(taskRows(
			coretask.Task{ID: "task-1", SessionID: "child-1", Title: "Original", Goal: "Check claims", BatchID: "batch-1"},
			coretask.Task{ID: "task-2", SessionID: "child-2", Title: "Build", Goal: "Run checks", BatchID: "batch-1"},
		))
		_, err := u.CreateTeamBatch(u.ctx, input)
		var convErr *ConvError
		if err == nil || !errors.As(err, &convErr) || convErr.Code != "team_batch_conflict" || convErr.Status != 409 {
			t.Fatalf("changed replay was not rejected: %v", err)
		}
	})
}
