package chat

import (
	"encoding/json"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coresession "simo/internal/core/session"
)

func TestUnitOptionalActionCatalogRetainsSchemasWithoutClaimingService(t *testing.T) {
	f := unitLoop(t)
	f.m.taskSvc, f.m.memory = nil, nil
	type descriptor struct {
		Name      string
		Available bool
		Reason    string
		Params    json.RawMessage
	}
	check := func(namespace string, want map[string]string) {
		t.Helper()
		result := f.m.runTool(t.Context(), "main", "actions_describe", map[string]any{"namespace": namespace}, sandboxReadOnly)
		var catalog struct{ Actions []descriptor }
		if err := json.Unmarshal([]byte(result), &catalog); err != nil {
			t.Fatal(result, err)
		}
		for _, listed := range catalog.Actions {
			reason, check := want[listed.Name]
			if !check {
				continue
			}
			raw := f.m.runTool(t.Context(), "main", "actions_describe", map[string]any{"name": listed.Name}, sandboxReadOnly)
			var detail descriptor
			if err := json.Unmarshal([]byte(raw), &detail); err != nil || detail.Name != listed.Name || detail.Available != (reason == "") || listed.Available != detail.Available || listed.Reason != reason || detail.Reason != reason || len(detail.Params) == 0 || len(listed.Params) == 0 {
				t.Fatal(listed, reason, raw, err)
			}
			delete(want, listed.Name)
		}
		if len(want) != 0 {
			t.Fatal("missing action", want)
		}
	}
	const task = "任务模块未启用"
	check("session", map[string]string{"session.followups": task, "session.tasks": task, "session.task.get": task, "session.task.retry": task, "session.deliverables": task, "session.files": ""})
	check("workflow", map[string]string{"workflow.list": task, "workflow.start": task})
	check("task", map[string]string{"task.get": task, "task.plan.list": task})
	check("team", map[string]string{"team.board": task, "team.get": ""})
	check("memory", map[string]string{"memory.search": "记忆模块未启用", "memory.get": "记忆模块未启用"})
	f.m.memory = &sol30MemoryPort{}
	check("memory", map[string]string{"memory.search": "", "memory.get": ""})
}

func TestUnitPyramidCurrentReaderRetainsAuthorizedViewAndLevel(t *testing.T) {
	f := unitLoop(t)
	f.m.memory = &sol30MemoryPort{}
	f.m.sessions = sol30SessionAdmin{&sol30SessionPort{rows: []coresession.Session{{ID: "child", OwnerAgentID: "reviewer"}}}}
	expectM20ReadableEntity(t, f)
	f.sql.ExpectQuery("SELECT p.id,p.level,p.view,p.text,p.coverage,p.status FROM pyramid_nodes").
		WithArgs("entity", 2, "what_is", "domain:session-child", "domain:agent-reviewer", "reviewer", "agent:reviewer", "domain:session-child").
		WillReturnRows(sqlmock.NewRows([]string{"id", "level", "view", "text", "coverage", "status"}).AddRow("n", 2, "what_is", "current", 1, "active"))
	data, err := f.m.executeLegacyMemoryReadAction(t.Context(), "child", "memory.pyramid", map[string]any{"entityId": "entity", "view": "what_is", "level": 2})
	if err != nil {
		t.Fatal(err)
	}
	output := sol30Object(t, data)
	if output["view"] != "what_is" || output["level"] != 2 {
		t.Fatal(output)
	}
	rows := output["nodes"].([]map[string]any)
	if len(rows) != 1 || rows[0]["text"] != "current" {
		t.Fatal(rows)
	}
}
