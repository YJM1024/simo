package tasks_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	coretask "simo/internal/core/task"
)

func TestIntegrationI95ProjectionLegacyTeamWarnsOnUnreadableChildAndRecovers(t *testing.T) {
	site := newTaskSite(t, nil)
	owner := site.child("可见团队")
	first, err := site.sessions.Create(t.Context(), owner, "已有组员")
	if err != nil {
		t.Fatal(err)
	}
	second, err := site.sessions.Create(t.Context(), owner, "后来组员")
	if err != nil {
		t.Fatal(err)
	}
	third, err := site.sessions.Create(t.Context(), owner, "末尾组员")
	if err != nil {
		t.Fatal(err)
	}
	grandchild, err := site.sessions.Create(t.Context(), first.ID, "孙会话")
	if err != nil {
		t.Fatal(err)
	}
	local := site.launch(owner)
	foreign := site.launch(first.ID)
	planSQL(t, site, "UPDATE sessions SET owner_agent_id='' WHERE id=?", first.ID)
	planSQL(t, site, "UPDATE sessions SET created_at=? WHERE id=?", first.CreatedAt+10, second.ID)
	planSQL(t, site, "UPDATE sessions SET created_at=? WHERE id=?", first.CreatedAt+20, third.ID)
	teamURL := "/api/team?sessionId=" + owner
	listURL := "/api/sessions/" + owner + "/tasks"
	legacyURL := "/api/tasks/" + local.ID + "?sessionId=" + owner
	type member struct{ Role, SessionID, TaskID, AgentID, Name string }
	type team struct {
		Members  []member
		Total    int
		Partial  bool
		Warnings []struct{ Code, Message string }
	}
	verify := func(children []string) {
		t.Helper()
		for _, route := range []string{listURL, "/api/tasks"} {
			page := site.request("GET", route, nil, 200)
			var owned *coretask.Task
			for _, task := range page.Tasks {
				if task.ID == local.ID {
					owned = &task
				}
			}
			if owned == nil || owned.Title != local.Title || !slices.Equal(owned.ChildSessionIDs, children) || owned.ChildSessionCount != len(children) {
				t.Fatalf("%s changed task ownership or published untrusted children: %+v", route, page)
			}
		}
		detail := site.request("GET", legacyURL, nil, 200).Task
		if detail.ID != local.ID || !slices.Equal(detail.ChildSessionIDs, children) || detail.ChildSessionCount != len(children) {
			t.Fatalf("legacy detail disagrees with list: %+v", detail)
		}
		result := convStoreRequest[team](t, site, "GET", teamURL, nil, 200)
		if result.Partial || len(result.Warnings) != 0 || result.Total != len(children)+1 || len(result.Members) != result.Total || result.Members[0].TaskID != local.ID || result.Members[0].Role != "task" {
			t.Fatalf("team response lost its known task: %+v", result)
		}
		byID := map[string]member{}
		for _, item := range result.Members[1:] {
			byID[item.SessionID] = item
			if item.Role != "session" || item.SessionID == grandchild.ID || item.TaskID == foreign.ID {
				t.Fatalf("team projected work outside its direct scope: %+v", result)
			}
		}
		for _, id := range children {
			if byID[id].SessionID != id {
				t.Fatalf("missing verified direct member %s: %+v", id, result)
			}
		}
		if byID[first.ID].Name != first.Title || byID[first.ID].AgentID != "simo" {
			t.Fatalf("legacy child without an owner did not get the default agent: %+v", byID[first.ID])
		}
	}
	// A malformed child row retains the verified task and readable child while
	// marking the response as partial. Task list/detail routes remain separate.
	planSQL(t, site, "ALTER TABLE sessions RENAME TO retained_team_sessions")
	planSQL(t, site, `CREATE VIEW sessions AS SELECT
		CASE WHEN id='`+second.ID+`' THEN NULL ELSE id END AS id, retained_team_sessions.* FROM retained_team_sessions`)
	for _, route := range []string{listURL, "/api/tasks"} {
		page := site.request("GET", route, nil, 200)
		var owned *coretask.Task
		for _, task := range page.Tasks {
			if task.ID == local.ID {
				owned = &task
			}
		}
		if owned == nil || owned.Title != local.Title {
			t.Fatalf("unreadable team row changed the independently readable task list %s: %+v", route, page)
		}
	}
	partial := convStoreRequest[struct {
		OK       bool
		Partial  bool
		Warnings []struct{ Code, Message string }
		Total    int
		Members  []member
	}](t, site, "GET", teamURL, nil, 200)
	if !partial.OK || !partial.Partial || len(partial.Warnings) != 1 || partial.Warnings[0].Code != "child_projection_incomplete" ||
		partial.Warnings[0].Message != "部分子会话成员暂不可读取，请刷新重试" || partial.Total != 3 || len(partial.Members) != 3 ||
		partial.Members[0].TaskID != local.ID || partial.Members[1].SessionID != first.ID || partial.Members[2].SessionID != third.ID {
		t.Fatalf("team endpoint did not preserve known members with an explicit partial warning: %+v", partial)
	}
	planSQL(t, site, "DROP VIEW sessions")
	planSQL(t, site, "ALTER TABLE retained_team_sessions RENAME TO sessions")
	verify([]string{first.ID, second.ID, third.ID})
}

func TestIntegrationI95ProjectionLegacyManagementErrorsKeepRealWorkflowAndMemberState(t *testing.T) {
	site := newTaskSite(t, nil)
	owner, other := site.child("原工作流"), site.child("外部会话")
	wf, err := site.tasks.CreateWorkflow(t.Context(), coretask.NewWorkflow{SessionID: owner, Title: "核对月度仓单", Tasks: []coretask.NewWorkflowTask{
		{Key: "prepare", Title: "整理仓单"}, {Key: "review", Title: "复核仓单", DependsOn: []string{"prepare"}},
	}})
	if err != nil || len(wf.Tasks) != 2 {
		t.Fatalf("real workflow admission failed: %+v (%v)", wf, err)
	}
	id := wf.Tasks[0].ID
	base := "/api/workflows/" + wf.ID
	trap := func(method, path string, status int) {
		t.Helper()
		result := convStoreRequest[map[string]json.RawMessage](t, site, method, path, nil, status)
		if result["error"] == nil || result["task"] != nil || result["tasks"] != nil || result["workflow"] != nil || result["members"] != nil {
			t.Fatalf("%s %s disclosed a partial record on failure: %v", method, path, result)
		}
	}
	legacy := "/api/tasks/" + id
	foreign := "/api/tasks/unknown-legacy-task"
	for _, route := range []string{legacy + "?sessionId=" + other, foreign + "?sessionId=" + owner} {
		trap("GET", route, 404)
	}
	explicit := i95TaskHTTP(t, site, "GET", foreign+"?sessionId="+owner, "", http.StatusNotFound, map[string]string{
		"Accept": "application/json; invalid=, application/vnd.simo.task-detail+json",
	})
	if !strings.HasPrefix(explicit.Header().Get("Content-Type"), "application/vnd.simo.task-detail+json") ||
		!strings.Contains(explicit.Header().Get("Vary"), "Accept") || !strings.Contains(explicit.Body.String(), `"error":{"code":"task_not_found"`) {
		t.Fatalf("malformed alternative hid the valid supported error representation: %v %s", explicit.Header(), explicit.Body.String())
	}
	if page := site.request("GET", "/api/tasks?status=done", nil, 200); page.Tasks == nil || len(page.Tasks) != 0 {
		t.Fatalf("old completed-only filter included not-yet-run work: %+v", page)
	}
	for _, route := range []string{foreign + "/cancel?sessionId=" + owner, foreign + "/cancel", foreign + "/retry?sessionId=" + owner} {
		trap("POST", route, 404)
	}
	for _, suffix := range []string{"/members", "/resume", "/cancel"} {
		method := "POST"
		if suffix == "/members" {
			method = "GET"
		}
		trap(method, "/api/workflows/unknown-flow"+suffix, 404)
	}
	type workflowReply struct{ Workflow coretask.Workflow }
	paused := convStoreRequest[workflowReply](t, site, "POST", base+"/pause", nil, 200).Workflow
	if paused.ID != wf.ID || paused.Status != "paused" {
		t.Fatalf("did not reach observable pause state: %+v", paused)
	}
	planSQL(t, site, "ALTER TABLE tasks RENAME TO retained_management_tasks")
	for _, route := range []string{"/api/tasks", "/api/team?sessionId=" + owner, legacy + "?sessionId=" + owner,
		"/api/sessions/" + owner + "/tasks/" + id, base + "/members"} {
		trap("GET", route, http.StatusInternalServerError)
	}
	for _, route := range []string{legacy + "/cancel?scope=self", legacy + "/cancel", legacy + "/retry?sessionId=" + owner, base + "/resume", base + "/cancel"} {
		trap("POST", route, http.StatusInternalServerError)
	}
	planSQL(t, site, "ALTER TABLE retained_management_tasks RENAME TO tasks")
	check := convStoreRequest[workflowReply](t, site, "GET", base, nil, 200).Workflow
	if check.Status != paused.Status || len(check.Tasks) != len(wf.Tasks) || check.Tasks[0].ID != id || check.Tasks[0].Attempt != wf.Tasks[0].Attempt || check.Tasks[0].Status != paused.Tasks[0].Status {
		t.Fatalf("failed legacy actions changed the original workflow/member: paused=%+v got=%+v", paused, check)
	}
	resumed := convStoreRequest[workflowReply](t, site, "POST", base+"/resume", nil, 200).Workflow
	members := convStoreRequest[struct {
		WorkflowID string
		Members    []struct{ TaskID, SessionID, Name string }
		Total      int
	}](t, site, "GET", base+"/members", nil, 200)
	if resumed.ID != wf.ID || resumed.Status != "running" || members.WorkflowID != wf.ID || members.Total != 2 || len(members.Members) != 2 ||
		members.Members[0].TaskID != id || members.Members[0].SessionID != owner || !strings.Contains(members.Members[1].Name, "复核仓单") {
		t.Fatalf("restoring storage did not restore exactly the existing workflow: %+v / %+v", resumed, members)
	}
}
