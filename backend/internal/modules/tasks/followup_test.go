package tasks

import (
	"strings"
	"testing"

	coretask "simo/internal/core/task"
)

func TestUnitFollowupEventIdentityAndValidation(t *testing.T) {
	base := coretask.FollowupRequest{SourceSessionID: "session", SourceMessageID: "note", Title: " 对账 ", IssueKey: "  Budget  2026 ", Summary: " 两万元差额 "}
	tests := []struct {
		name string
		edit func(*coretask.FollowupRequest)
		key  string
	}{
		{"message", func(*coretask.FollowupRequest) {}, "message/note"},
		{"progress", func(r *coretask.FollowupRequest) {
			r.SourceMessageID = ""
			r.SourceTaskID = "task"
			r.Attempt = 2
			r.EventID = "step"
		}, "task/task/2/step"},
		{"missing session", func(r *coretask.FollowupRequest) { r.SourceSessionID = "" }, ""},
		{"both sources", func(r *coretask.FollowupRequest) { r.SourceTaskID = "task" }, ""},
		{"neither source", func(r *coretask.FollowupRequest) { r.SourceMessageID = "" }, ""},
		{"missing issue", func(r *coretask.FollowupRequest) { r.IssueKey = "  " }, ""},
		{"missing summary", func(r *coretask.FollowupRequest) { r.Summary = "  " }, ""},
		{"missing title", func(r *coretask.FollowupRequest) { r.Title = "  " }, ""},
		{"long issue", func(r *coretask.FollowupRequest) { r.IssueKey = strings.Repeat("项", 257) }, ""},
		{"long title", func(r *coretask.FollowupRequest) { r.Title = strings.Repeat("项", 257) }, ""},
		{"long summary", func(r *coretask.FollowupRequest) { r.Summary = strings.Repeat("项", 2001) }, ""},
		{"missing attempt", func(r *coretask.FollowupRequest) { r.SourceMessageID = ""; r.SourceTaskID = "task"; r.EventID = "step" }, ""},
		{"missing event", func(r *coretask.FollowupRequest) { r.SourceMessageID = ""; r.SourceTaskID = "task"; r.Attempt = 1 }, ""},
		{"long event", func(r *coretask.FollowupRequest) {
			r.SourceMessageID = ""
			r.SourceTaskID = "task"
			r.Attempt = 1
			r.EventID = strings.Repeat("e", 513)
		}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := base
			tc.edit(&r)
			key, err := normalizeFollowup(&r)
			if (tc.key == "") != (err != nil) || key != tc.key {
				t.Fatalf("got %q,%v", key, err)
			}
			if err == nil && (r.Title != "对账" || r.IssueKey != "budget 2026" || r.Summary != "两万元差额") {
				t.Fatal(r)
			}
		})
	}
}
