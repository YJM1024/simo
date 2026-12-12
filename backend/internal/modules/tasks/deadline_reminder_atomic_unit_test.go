package tasks

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func TestUnitDeadlineReminderBatchCommitsClaimAndEventTogether(t *testing.T) {
	for _, scenario := range []string{"committed", "claim lost", "claim write failed", "commit failed", "event store refused"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("deadline", coretask.StatusRunning)
			task.Attempt = 4
			task.DeadlineAt = 1234
			batch := &unitBatchTaskEvents{db: u.store.(taskUnitStore).DB, recorded: u.recorded}
			u.events = batch
			if scenario == "event store refused" {
				batch.failure = errors.New("event storage unavailable")
			}

			u.mock.ExpectQuery("deadline_at > 0 AND deadline_reminded_at = 0 AND deadline_at <= . AND status NOT IN").
				WithArgs(sqlmock.AnyArg()).WillReturnRows(taskRows(task))
			if scenario != "event store refused" {
				u.mock.ExpectBegin()
				claim := u.mock.ExpectExec("UPDATE tasks SET deadline_reminded_at.*attempt = . AND status = . AND deadline_at = . AND deadline_reminded_at = 0").
					WithArgs(sqlmock.AnyArg(), task.ID, task.Attempt, task.Status, task.DeadlineAt)
				switch scenario {
				case "claim lost":
					claim.WillReturnResult(sqlmock.NewResult(0, 0))
					u.mock.ExpectRollback()
				case "claim write failed":
					claim.WillReturnError(errors.New("task row unavailable"))
					u.mock.ExpectRollback()
				default:
					claim.WillReturnResult(sqlmock.NewResult(0, 1))
					commit := u.mock.ExpectCommit()
					if scenario == "commit failed" {
						commit.WillReturnError(errors.New("commit unavailable"))
					}
				}
			}

			count := u.scanDeadlines(u.ctx)
			if scenario == "committed" {
				if count != 1 || len(u.recorded.items) != 1 {
					t.Fatalf("committed reminder = count %d, events %+v", count, u.recorded.items)
				}
				entry := u.recorded.items[0]
				if entry.kind != eventlog.TypeTaskReminder || entry.payload["taskId"] != task.ID || entry.payload["sessionId"] != task.SessionID || entry.payload["deadlineAt"] != task.DeadlineAt {
					t.Fatalf("durable reminder does not match claimed task: %+v", entry)
				}
			} else if count != 0 || len(u.recorded.items) != 0 {
				t.Fatalf("uncommitted claim published a reminder: count=%d events=%+v", count, u.recorded.items)
			}
		})
	}
}

func TestUnitRuntimeBudgetReturnsPersistedTaskValuesAndLegacyFallback(t *testing.T) {
	u := taskUnitFixture(t)
	u.MaxTokens = 640
	if max, used := u.RuntimeBudget(coreTaskBudgetFixture(`{"maxTokens":900,"usedTokens":275}`)); max != 900 || used != 275 {
		t.Fatalf("persisted budget = %d/%d, want 900/275", max, used)
	}
	if max, used := u.RuntimeBudget(coreTaskBudgetFixture(`{"usedTokens":3}`)); max != 640 || used != 3 {
		t.Fatalf("legacy budget fallback = %d/%d, want 640/3", max, used)
	}
	u.quiet(t)
}

func coreTaskBudgetFixture(raw string) coretask.Task {
	return coretask.Task{BudgetJSON: raw}
}
