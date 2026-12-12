package tasks

import (
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coretask "simo/internal/core/task"
)

func TestUnitTeamBoardProjectionMarksPartialChildrenOnReadFailures(t *testing.T) {
	failure := errors.New("injected child cursor failure")
	for _, tc := range []struct {
		name      string
		childRows *sqlmock.Rows
		queryErr  error
		warning   string
		children  int
	}{
		{name: "query error", queryErr: failure, warning: "child_projection_unavailable"},
		{name: "scan error between valid children", childRows: unitRows("id title owner_agent_id created_at",
			[]driver.Value{"child-a", "A", "reviewer", int64(1)},
			[]driver.Value{"broken", "Broken", "reviewer", "invalid timestamp"},
			[]driver.Value{"child-c", "C", "builder", int64(3)}), warning: "child_projection_incomplete", children: 2},
		{name: "iteration error after one valid child", childRows: unitRows("id title owner_agent_id created_at",
			[]driver.Value{"child-a", "A", "reviewer", int64(1)}, []driver.Value{"child-b", "B", "builder", int64(2)}).RowError(1, failure), warning: "child_projection_incomplete", children: 1},
		{name: "close error", childRows: unitRows("id title owner_agent_id created_at", []driver.Value{"child", "Child", "reviewer", int64(1)}).CloseError(failure), warning: "child_projection_incomplete", children: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := taskUnitFixture(t)
			u.mock.ExpectQuery("FROM tasks").WithArgs("owner").WillReturnRows(taskRows(coretask.Task{
				ID: "task", SessionID: "owner", Title: "Task", Kind: "task", Status: coretask.StatusRunning,
				Attempt: 1, ExecutorAgentID: "agent:researcher",
			}))
			children := u.mock.ExpectQuery("SELECT id,title,owner_agent_id,created_at FROM sessions").WithArgs("owner")
			if tc.queryErr != nil {
				children.WillReturnError(tc.queryErr)
			} else {
				children.WillReturnRows(tc.childRows)
			}
			board, err := u.TeamBoardForAction(u.ctx, "owner")
			if err != nil || board == nil || board["partial"] != true || board["total"] != 1+tc.children {
				t.Fatalf("partial team board did not preserve known task/child rows: board=%#v err=%v", board, err)
			}
			warnings := board["warnings"].([]map[string]string)
			members := board["members"].([]map[string]any)
			if len(warnings) != 1 || warnings[0]["code"] != tc.warning || warnings[0]["message"] != "部分子会话成员暂不可读取，请刷新重试" || len(members) != 1+tc.children {
				t.Fatalf("partial warning or returned rows are inaccurate: board=%#v", board)
			}
			if tc.children == 2 && (members[1]["sessionId"] != "child-a" || members[2]["sessionId"] != "child-c") {
				t.Fatalf("valid children on both sides of a damaged row were not preserved: %#v", members)
			}
			u.quiet(t)
		})
	}
}

func TestUnitTeamBoardProjectionReturnsHealthyEmptyChildList(t *testing.T) {
	u := taskUnitFixture(t)
	u.mock.ExpectQuery("FROM tasks").WithArgs("owner").WillReturnRows(taskRows())
	u.mock.ExpectQuery("SELECT id,title,owner_agent_id,created_at FROM sessions").WithArgs("owner").
		WillReturnRows(unitRows("id title owner_agent_id created_at"))
	board, err := u.TeamBoardForAction(u.ctx, "owner")
	if err != nil || board == nil || len(board["members"].([]map[string]any)) != 0 || board["total"] != 0 || board["partial"] != false || len(board["warnings"].([]map[string]string)) != 0 {
		t.Fatalf("healthy empty board = %#v, %v", board, err)
	}
	u.quiet(t)
}

func TestUnitTeamBoardProjectionFailsWhenTaskSourceIsUnavailable(t *testing.T) {
	u := taskUnitFixture(t)
	u.mock.ExpectQuery("FROM tasks").WithArgs("owner").WillReturnError(errors.New("tasks unavailable"))
	board, err := u.TeamBoardForAction(u.ctx, "owner")
	if err == nil || board != nil {
		t.Fatalf("task-source failure returned an incomplete board: board=%#v err=%v", board, err)
	}
	u.quiet(t)
}

func TestUnitTeamBoardProjectionExplainsFailedTasksWithoutStoredReason(t *testing.T) {
	u := taskUnitFixture(t)
	u.mock.ExpectQuery("FROM tasks").WithArgs("owner").WillReturnRows(taskRows(coretask.Task{
		ID: "failed-task", SessionID: "owner", Title: "Failed report", Kind: "task", Status: coretask.StatusFailed,
		Attempt: 1, ExecutorAgentID: "agent:researcher",
	}))
	u.mock.ExpectQuery("SELECT id,title,owner_agent_id,created_at FROM sessions").WithArgs("owner").
		WillReturnRows(unitRows("id title owner_agent_id created_at"))
	board, err := u.TeamBoardForAction(u.ctx, "owner")
	if err != nil || board == nil {
		t.Fatalf("failed task board = %#v, %v", board, err)
	}
	members := board["members"].([]map[string]any)
	if len(members) != 1 || members[0]["taskId"] != "failed-task" || members[0]["stateReason"] != "执行失败，请在成员会话查看详情" {
		t.Fatalf("failed task lost its safe diagnostic: %#v", board)
	}
	u.quiet(t)
}
