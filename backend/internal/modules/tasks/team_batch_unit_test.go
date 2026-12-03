package tasks

import (
	"testing"

	coretask "simo/internal/core/task"
)

func TestUnitP6TeamBatchAssignmentReplayComparisonRejectsMismatchedRows(t *testing.T) {
	assignments := []coretask.TeamTaskAssignment{
		{SessionID: "member-a", Title: "Research", Goal: "Cite sources"},
		{SessionID: "member-b", Title: "Review", Goal: "Check claims"},
	}
	tasks := []coretask.Task{
		{SessionID: "member-a", Title: "Research", Goal: "Cite sources"},
		{SessionID: "member-b", Title: "Review", Goal: "Check claims"},
	}
	if !sameTeamAssignments(tasks, assignments) {
		t.Fatal("matching durable batch was not accepted for replay")
	}
	if sameTeamAssignments(tasks[:1], assignments) {
		t.Fatal("replay with a different task count was accepted")
	}
	wrongSession := append([]coretask.Task(nil), tasks...)
	wrongSession[0].SessionID = "unrelated"
	if sameTeamAssignments(wrongSession, assignments) {
		t.Fatal("replay with a missing member session was accepted")
	}
	wrongTitle := append([]coretask.Task(nil), tasks...)
	wrongTitle[0].Title = "Changed assignment"
	if sameTeamAssignments(wrongTitle, assignments) {
		t.Fatal("replay with a changed title was accepted")
	}
	wrongGoal := append([]coretask.Task(nil), tasks...)
	wrongGoal[1].Goal = "Changed goal"
	if sameTeamAssignments(wrongGoal, assignments) {
		t.Fatal("replay with a changed goal was accepted")
	}
}
