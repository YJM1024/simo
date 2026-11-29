package chat

import (
	"net/http"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
)

func TestIntegrationI95ProjectionWorkflowViewDoesNotOverstateLegacyPartialProgress(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "旧批次运行视图")
	workflow, err := m.workflowService().CreateWorkflow(t.Context(), coretask.NewWorkflow{SessionID: owner, Title: "历史报表归档",
		Tasks: []coretask.NewWorkflowTask{{Key: "review", Title: "复核现有数据"}, {Key: "publish", Title: "发布剩余报表", DependsOn: []string{"review"}}},
	})
	if err != nil || len(workflow.Tasks) != 2 {
		t.Fatalf("workflow was not admitted: %+v (%v)", workflow, err)
	}
	// An imported run already completed its first task. Keeping the real
	// task identity and membership allows both user projections to verify it.
	i95ChatExec(t, m, "UPDATE tasks SET status='done' WHERE id=?", workflow.Tasks[0].ID)
	const stopReason = "需补充复核材料"
	outcome, err := m.workflowService().MarkWorkflowPartial(t.Context(), workflow.ID, stopReason)
	if err != nil || outcome.Status != "partial" || len(outcome.Tasks) != 2 || outcome.Tasks[0].Status != coretask.StatusDone || outcome.Tasks[1].Status == coretask.StatusDone {
		t.Fatalf("runtime stop did not preserve the completed member: %+v (%v)", outcome, err)
	}
	block := i95ViewBlock("flow", "table", nil)
	block["data"] = map[string]any{"action": "workflow.get", "args": map[string]any{"workflowId": workflow.ID}, "fields": []string{"id", "status", "summary", "progress"}}
	const page = "view-partially-completed-workflow"
	i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": owner, "pageId": page, "schema": i95ViewSchema(block), "reason": "显示实际进度"})
	verify := func(reason, summary string) {
		t.Helper()
		render := fiveHTTP(t, mux, "GET", "/api/views/"+page+"/render-state?sessionId="+owner, nil, http.StatusOK)
		bound := sol30Object(t, i95ChatItems(t, render["bindings"], 1)[0])
		row := sol30Object(t, bound["data"])
		if bound["status"] != "ready" || row["id"] != workflow.ID || row["status"] != "partial" || row["progress"] != float64(50) {
			t.Fatalf("view hid the partial workflow or marked it complete: %v", bound)
		}
		if summary != "" && row["summary"] != summary {
			t.Fatalf("view read a different persisted summary: %v", row)
		}
		status := sol30Object(t, fiveHTTP(t, mux, "GET", "/api/workflows/"+workflow.ID+"/runtime", nil, http.StatusOK)["runtime"])
		progress := sol30Object(t, status["progress"])
		if status["id"] != workflow.ID || status["status"] != "partial" || status["etaHint"] != "" ||
			!strings.Contains(stringArg(status, "nextAction"), reason) || progress["done"] != float64(1) || progress["total"] != float64(2) || progress["percent"] != float64(50) {
			t.Fatalf("runtime misrepresented partial completion or stop reason: %v", status)
		}
	}
	verify(stopReason, stopReason)
	// The oldest snapshots have no stop text. The UI still needs to tell
	// the user that the unfinished member was not executed to completion.
	i95ChatExec(t, m, "UPDATE workflows SET summary='' WHERE id=?", workflow.ID)
	verify("未记录停止原因", "")
	i95ChatExec(t, m, "UPDATE workflows SET summary=? WHERE id=?", stopReason, workflow.ID)
	verify(stopReason, stopReason)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_versions WHERE page_id=?", 1, page)
}
