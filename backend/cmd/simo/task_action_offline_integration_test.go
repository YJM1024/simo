package main

import (
	"net/http"
	"testing"
)

// Even with a known real ID, the disabled service cannot read a stale projection
// or queue a mutation. The caller reopens the same home and checks all three IDs.
func assertDisabledSessionTaskActions(t *testing.T, disabled i95LiveSite, owner, taskID, planID, workflowID string) {
	t.Helper()
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"session.tasks", map[string]any{"limit": 10}},
		{"session.task.get", map[string]any{"taskId": taskID}},
		{"session.task.cancel", map[string]any{"taskId": taskID, "scope": "self"}},
		{"session.task.retry", map[string]any{"taskId": taskID}},
		{"task.graph", map[string]any{}},
		{"task.plan.get", map[string]any{"planId": planID}},
		{"task.plan.propose", map[string]any{"requestText": "1. Read the notes 2. Check dates 3. Draft the minutes"}},
		{"task.runtime", map[string]any{"id": taskID}},
		{"workflow.runtime", map[string]any{"id": workflowID}},
		{"workflow.members", map[string]any{"id": workflowID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.args["sessionId"] = owner
			raw := i95HTTP(t, disabled, http.MethodPost, "/api/actions/"+tc.name, tc.args, http.StatusNotImplemented)
			out := i95Decode[struct {
				Data  any
				Error struct{ Code string }
			}](t, raw)
			if out.Data != nil || out.Error.Code != "ACTION_UNSUPPORTED" {
				t.Fatalf("wrong response while service disabled: %s", raw)
			}
		})
	}
}
