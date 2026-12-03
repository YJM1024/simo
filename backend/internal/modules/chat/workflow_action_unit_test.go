package chat

import (
	"slices"
	"testing"
)

func TestUnitWorkflowActionPreservesPlanAndLegacyTitles(t *testing.T) {
	const owner = "selected-session"
	const raw = `{"sessionId":"ignored","title":"Review plan","tasks":[{"title":"Prepare"},{"key":"report","title":"Report","dependsOn":["task-1"]}]}`
	fromString, err := workflowActionInput(owner, map[string]any{"plan": raw})
	if err != nil || fromString.SessionID != owner || fromString.Title != "Review plan" ||
		fromString.PlanJSON != raw || len(fromString.Tasks) != 2 {
		t.Fatalf("the structured plan lost its identity: %+v (%v)", fromString, err)
	}
	first, second := fromString.Tasks[0], fromString.Tasks[1]
	if first.Key != "task-1" || first.Title != "Prepare" || second.Key != "report" ||
		!slices.Equal(second.DependsOn, []string{first.Key}) {
		t.Fatalf("task identity or dependencies changed: %+v", fromString.Tasks)
	}

	fromObject, err := workflowActionInput(owner, map[string]any{
		"title": "Explicit title",
		"plan":  map[string]any{"title": "Nested title", "tasks": []map[string]string{{"title": "Inspect"}}},
	})
	if err != nil || fromObject.Title != "Explicit title" || len(fromObject.Tasks) != 1 || fromObject.Tasks[0].Title != "Inspect" {
		t.Fatalf("the explicit title did not coexist with the typed plan: %+v (%v)", fromObject, err)
	}
	for _, args := range []map[string]any{
		{"title": "Legacy title"},
		{"title": "Legacy title", "plan": "existing descriptive text"},
	} {
		legacy, err := workflowActionInput(owner, args)
		if err != nil || legacy.Title != "Legacy title" || legacy.PlanJSON != "" ||
			len(legacy.Tasks) != 1 || legacy.Tasks[0].Title != legacy.Title {
			t.Fatalf("legacy action did not retain its original single task: %+v (%v)", legacy, err)
		}
	}
	withoutTitle, err := workflowActionInput(owner, nil)
	if err != nil || withoutTitle.Title != "动作启动的工作流" || len(withoutTitle.Tasks) != 1 {
		t.Fatalf("the default workflow action changed: %+v (%v)", withoutTitle, err)
	}
	for _, invalid := range []any{`{"title":`, `[]`, true, map[string]any{"tasks": make(chan int)}} {
		if _, err := workflowActionInput(owner, map[string]any{"plan": invalid}); err == nil {
			t.Fatalf("invalid plan of type %T was accepted", invalid)
		}
	}
}
