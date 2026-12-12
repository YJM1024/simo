package chat

import (
	"net/http"
	"reflect"
	"testing"

	coretask "simo/internal/core/task"
)

func TestIntegrationI95TeamBoardActionMatchesCurrentSessionTaskAndChildProjection(t *testing.T) {
	_, chatModule, mux := memoryActionsSite(t)
	owner := i95ChatSession(t, mux, "main", "Board owner")
	child := i95ChatSession(t, mux, owner, "Research member")
	task, err := chatModule.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: owner, Title: "Summarize delivery notes", Kind: "task", Payload: "summarize"})
	if err != nil {
		t.Fatal(err)
	}
	if task.ID == "" {
		t.Fatal("task creation returned no durable task id")
	}

	route := fiveHTTP(t, mux, http.MethodGet, "/api/team?sessionId="+owner, nil, http.StatusOK)
	action := fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.board", map[string]any{"sessionId": owner}, http.StatusOK)
	if !reflect.DeepEqual(action["data"], route) {
		t.Fatalf("team.board action diverged from /api/team: action=%v route=%v", action["data"], route)
	}
	board := sol30Object(t, action["data"])
	members := board["members"].([]any)
	var sawTask, sawChild bool
	for _, raw := range members {
		row := sol30Object(t, raw)
		if row["taskId"] == task.ID && row["sessionId"] == owner {
			sawTask = row["name"] == "Summarize delivery notes" && row["role"] == "task"
		}
		if row["sessionId"] == child {
			sawChild = row["name"] == "Research member" && row["role"] == "session"
		}
	}
	if !sawTask || !sawChild || board["total"] != float64(len(members)) {
		t.Fatalf("taskboard omitted durable task or child session: %+v", board)
	}

	// Selecting another session is an explicit local operator action; the tool
	// helper itself never accepts an arbitrary session selector as authority.
	other := i95ChatSession(t, mux, "main", "Different board")
	otherTask, err := chatModule.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: other, Title: "Different scope", Kind: "task"})
	if err != nil {
		t.Fatal(err)
	}
	toolBoard, err := chatModule.executeTeamBoardAction(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range toolBoard.(map[string]any)["members"].([]map[string]any) {
		if raw["taskId"] == otherTask.ID || raw["sessionId"] == other {
			t.Fatalf("team.board included a sibling session's task/child: %v", toolBoard)
		}
	}
	if _, err := chatModule.executeTeamBoardAction(t.Context(), " "); err == nil {
		t.Fatal("missing server session context was accepted")
	}
}

func TestIntegrationI95TeamBoardRoutesMarkPartialChildReadAndRecover(t *testing.T) {
	_, chatModule, mux := memoryActionsSite(t)
	owner := i95ChatSession(t, mux, "main", "Board failure owner")
	first := i95ChatSession(t, mux, owner, "First durable child")
	broken := i95ChatSession(t, mux, owner, "Unreadable child")
	last := i95ChatSession(t, mux, owner, "Last durable child")
	task, err := chatModule.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: owner, Title: "Durable task", Kind: "task"})
	if err != nil {
		t.Fatal(err)
	}
	i95ChatExec(t, chatModule, "UPDATE tasks SET executor_agent_id='agent:researcher' WHERE id=?", task.ID)
	i95ChatExec(t, chatModule, "UPDATE sessions SET created_at=created_at+10 WHERE id=?", broken)
	i95ChatExec(t, chatModule, "UPDATE sessions SET created_at=created_at+20 WHERE id=?", last)

	before := fiveHTTP(t, mux, http.MethodGet, "/api/team?sessionId="+owner, nil, http.StatusOK)
	beforeMembers := i95ChatItems(t, before["members"], 4)
	if before["total"] != float64(4) || first == "" || broken == "" || last == "" || task.ID == "" {
		t.Fatalf("fixture did not contain both durable members: %#v", before)
	}

	// A temporary SQLite shadow table preserves the selected owner row but
	// makes the child row fail scanning after the task has already been read.
	// Both public projections keep the verified task and mark the child list
	// partial with a safe retry reason.
	i95ChatExec(t, chatModule, `CREATE TEMP TABLE sessions AS SELECT * FROM main.sessions WHERE id=? OR parent_id=?`, owner, owner)
	i95ChatExec(t, chatModule, `UPDATE temp.sessions SET created_at='invalid timestamp' WHERE id=?`, broken)
	legacyPartial := fiveHTTP(t, mux, http.MethodGet, "/api/team?sessionId="+owner, nil, http.StatusOK)
	legacyMembers := i95ChatItems(t, legacyPartial["members"], 3)
	legacyWarnings := i95ChatItems(t, legacyPartial["warnings"], 1)
	taskMember := sol30Object(t, legacyMembers[0])
	warning := sol30Object(t, legacyWarnings[0])
	if legacyPartial["partial"] != true || legacyPartial["total"] != float64(3) || taskMember["taskId"] != task.ID ||
		stringArg(warning, "code") != "child_projection_incomplete" || stringArg(warning, "message") != "部分子会话成员暂不可读取，请刷新重试" {
		t.Fatalf("legacy API did not preserve the verified task with a partial warning: %#v", legacyPartial)
	}
	if sol30Object(t, legacyMembers[1])["sessionId"] != first || sol30Object(t, legacyMembers[2])["sessionId"] != last {
		t.Fatalf("partial projection did not preserve healthy rows surrounding the unreadable child: %#v", legacyMembers)
	}
	actionPartial := fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.board", map[string]any{"sessionId": owner}, http.StatusOK)
	if !reflect.DeepEqual(actionPartial["data"], legacyPartial) {
		t.Fatalf("team.board action did not match the legacy partial projection: action=%#v legacy=%#v", actionPartial["data"], legacyPartial)
	}
	i95ChatExec(t, chatModule, "DROP TABLE temp.sessions")

	legacyRecovered := fiveHTTP(t, mux, http.MethodGet, "/api/team?sessionId="+owner, nil, http.StatusOK)
	actionRecovered := fiveHTTP(t, mux, http.MethodPost, "/api/actions/team.board", map[string]any{"sessionId": owner}, http.StatusOK)
	if legacyRecovered["partial"] != false || len(i95ChatItems(t, legacyRecovered["warnings"], 0)) != 0 ||
		!reflect.DeepEqual(legacyRecovered, before) || !reflect.DeepEqual(actionRecovered["data"], before) ||
		len(i95ChatItems(t, legacyRecovered["members"], 4)) != len(beforeMembers) {
		t.Fatalf("repair did not restore both complete projections: before=%#v legacy=%#v action=%#v", before, legacyRecovered, actionRecovered)
	}
}
