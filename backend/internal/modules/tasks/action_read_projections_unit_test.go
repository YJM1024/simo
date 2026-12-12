package tasks

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coretask "simo/internal/core/task"
)

func TestUnitPublishedTaskPageReportsFilteredRowsAndUnfilteredSessionCounts(t *testing.T) {
	u := taskUnitFixture(t)
	const batch = "batch-1234567890abcdef"
	first, next := unitTaskRow("first", "cancelled"), unitTaskRow("next", "failed")
	first.UpdatedAt = 87
	first.ExecutorAgentID = "auditor"
	u.mock.ExpectQuery("FROM tasks WHERE session_id = . AND status IN .* AND mode = . AND batch_id = . AND .*updated_at <").
		WithArgs("owner", "failed", "cancelled", "interrupted", "plan", batch, 100, 100, "original", 2).WillReturnRows(taskRows(first, next))
	u.mock.ExpectQuery("SELECT parent_id, id FROM sessions").WithArgs("owner").WillReturnRows(unitRows("parent child"))
	u.mock.ExpectQuery("SELECT status, COUNT").WithArgs("owner").WillReturnRows(unitRows("status count", []driver.Value{"cancelled", 1}, []driver.Value{"failed", 1}, []driver.Value{"running", 5}))
	u.mock.ExpectQuery("SELECT COUNT.*FROM tasks WHERE session_id = . AND status IN .* AND mode = . AND batch_id = .").
		WithArgs("owner", "failed", "cancelled", "interrupted", "plan", batch).WillReturnRows(unitRows("total", []driver.Value{2}))
	page, err := u.ConvTaskPageForAction(u.ctx, "owner", " plan ", " "+batch+" ", " 100:original ", []string{"failed"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	rows := page["tasks"].([]coretask.Task)
	counts := page["counts"].(map[string]int)
	if page["ok"] != true || page["hasMore"] != true || page["nextBefore"] != "87:first" || page["total"] != 2 || len(rows) != 1 || rows[0].ID != "first" || rows[0].DisplayStatus != "failed" || counts["all"] != 7 || counts["running"] != 5 || counts["failed"] != 2 {
		t.Fatalf("reported page and totals: %+v", page)
	}
	u.quiet(t)
}

func TestUnitPublishedTaskPageDoesNotReturnPartialTotalsWhenAReadFails(t *testing.T) {
	fail := errors.New("storage unavailable")
	for _, part := range []string{"tasks", "counts", "total"} {
		t.Run(part, func(t *testing.T) {
			u := taskUnitFixture(t)
			pageQuery := u.mock.ExpectQuery("FROM tasks WHERE session_id").WithArgs("owner", 6)
			if part == "tasks" {
				pageQuery.WillReturnError(fail)
			} else {
				pageQuery.WillReturnRows(taskRows())
				counts := u.mock.ExpectQuery("SELECT status, COUNT").WithArgs("owner")
				if part == "counts" {
					counts.WillReturnError(fail)
				} else {
					counts.WillReturnRows(unitRows("status count"))
					u.mock.ExpectQuery("SELECT COUNT.*FROM tasks").WithArgs("owner").WillReturnError(fail)
				}
			}
			page, err := u.ConvTaskPageForAction(u.ctx, "owner", "", "", "", nil, 5)
			if !errors.Is(err, fail) || page != nil {
				t.Fatalf("failed %s read: page=%v err=%v", part, page, err)
			}
			u.quiet(t)
		})
	}
}

func TestUnitPublishedTaskGraphKeepsStableEdgesAndLayersWhenScopedToABatch(t *testing.T) {
	u := taskUnitFixture(t)
	const batch = "batch-1234567890abcdef"
	a, b := unitTaskRow("collect", "failed"), unitTaskRow("review", "blocked")
	u.mock.ExpectQuery("FROM tasks WHERE session_id = . AND batch_id").WithArgs("owner", batch).WillReturnRows(taskRows(a, b))
	u.mock.ExpectQuery("SELECT dep_id, join_mode").WithArgs(a.ID).WillReturnRows(unitRows("dep mode"))
	u.mock.ExpectQuery("SELECT dep_id, join_mode").WithArgs(b.ID).WillReturnRows(unitRows("dep mode", []driver.Value{a.ID, "all"}))
	graph, err := u.TaskGraphForAction(u.ctx, " owner ", " "+batch+" ")
	if err != nil {
		t.Fatal(err)
	}
	wantEdges := []GraphEdge{{From: "collect", To: "review", JoinMode: "all", Style: "dashed"}}
	wantLayers := []GraphLayer{{Index: 0, NodeIDs: []string{"collect"}}, {Index: 1, NodeIDs: []string{"review"}}}
	nodes := graph["nodes"].([]GraphNode)
	if graph["ok"] != true || graph["total"] != 2 || len(nodes) != 2 || nodes[1].ID != "review" || nodes[1].Layer != 1 || !reflect.DeepEqual(graph["edges"], wantEdges) || !reflect.DeepEqual(graph["layers"], wantLayers) {
		t.Fatalf("scoped graph: %+v", graph)
	}
	invalid, err := u.TaskGraphForAction(u.ctx, "owner", "not-a-batch")
	var public *ConvError
	if invalid != nil || !errors.As(err, &public) || public.Status != 400 {
		t.Fatalf("invalid batch: graph=%v err=%v", invalid, err)
	}
	u.quiet(t)
}

func TestUnitPublishedWorkflowMembersStayInTheirOwningSession(t *testing.T) {
	u := taskUnitFixture(t)
	member := unitTaskRow("review", "running")
	member.WorkflowID = "flow"
	member.ExecutorAgentID = "auditor"
	member.Progress = 37
	u.workflowRead("flow", "running", member)
	u.workflowRead("flow", "running", member)
	got, err := u.WorkflowMembersForSession(u.ctx, " owner ", " flow ")
	if err != nil {
		t.Fatal(err)
	}
	members := got["members"].([]map[string]any)
	if got["ok"] != true || got["workflowId"] != "flow" || got["total"] != 1 || len(members) != 1 || members[0]["sessionId"] != "owner" || members[0]["agentId"] != "auditor" || members[0]["progress"] != 37 {
		t.Fatalf("workflow member report: %+v", got)
	}
	u.workflowRead("flow", "running")
	foreign, err := u.WorkflowMembersForSession(u.ctx, "another", "flow")
	var public *ConvError
	if foreign != nil || !errors.As(err, &public) || public.Status != 404 {
		t.Fatalf("foreign workflow: result=%v err=%v", foreign, err)
	}
	u.mock.ExpectQuery("FROM workflows WHERE id").WithArgs("gone").WillReturnRows(unitRows("id session title status plan summary created updated"))
	missing, err := u.WorkflowMembersForSession(u.ctx, "owner", "gone")
	if missing != nil || !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing workflow: %v %v", missing, err)
	}
	u.quiet(t)
}

func TestUnitPublishedTaskProposalKeepsSimpleConversationAndApprovalCardDistinct(t *testing.T) {
	u := taskUnitFixture(t)
	simple, err := u.CreateTaskPlanForAction(u.ctx, "owner", coretask.TaskPlanInput{RequestText: "确认收到"})
	if err != nil || simple["complexity"] != "C0" || simple["requiresConfirmation"] != false || simple["planId"] != nil {
		t.Fatalf("simple request: %+v, %v", simple, err)
	}
	id, card := &generatedTaskID{prefix: "plan-"}, &generatedTaskID{prefix: "msg-"}
	u.mock.ExpectBegin()
	u.mock.ExpectExec("INSERT INTO task_plans").WithArgs(id, "owner", "C2", "pending", card, `["收集","核对","归档"]`, "[]", "[]", "核对凭证", 1, 0, 0, sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	u.mock.ExpectExec("INSERT INTO messages").WithArgs(card, "owner", sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	u.mock.ExpectCommit()
	input := coretask.TaskPlanInput{RequestText: "核对凭证", Steps: []string{"收集", "核对", "归档"}, StepReason: coretask.StepReason{Source: coretask.StepSourceSequence, Markers: []string{"再"}}}
	got, err := u.CreateTaskPlanForAction(u.ctx, "owner", input)
	if err != nil {
		t.Fatal(err)
	}
	plan := got["plan"].(*coretask.TaskPlan)
	if got["requiresConfirmation"] != true || got["taskCount"] != 1 || got["childSessionCount"] != 0 || got["planId"] != id.value || got["planMessageId"] != card.value || plan.Status != "pending" || len(plan.TaskIDs) != 0 {
		t.Fatalf("pending confirmation: %+v", got)
	}
	payload, err := u.CreateTaskPlanForAction(u.ctx, "", input)
	var public *ConvError
	if payload != nil || !errors.As(err, &public) || public.Status != 404 {
		t.Fatalf("missing owner: payload=%v err=%v", payload, err)
	}
}

func TestUnitPublishedTaskDetailAndControlsKeepForeignRowsPrivate(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("out-of-scope", "running")
	loaders := map[string]func() (map[string]any, error){
		"detail": func() (map[string]any, error) { return u.ConvTaskDetailForAction(u.ctx, "other", task.ID, 5, 0) },
		"cancel": func() (map[string]any, error) { return u.ConvTaskCancelForAction(u.ctx, "other", task.ID, "self") },
		"retry":  func() (map[string]any, error) { return u.ConvTaskRetryForAction(u.ctx, "other", task.ID) },
		"resume": func() (map[string]any, error) { return u.ConvTaskResumeForAction(u.ctx, "other", task.ID, "") },
	}
	for name, load := range loaders {
		u.readTask(task)
		payload, err := load()
		var public *ConvError
		if payload != nil || !errors.As(err, &public) || public.Status != 404 {
			t.Fatalf("foreign %s: payload=%v err=%v", name, payload, err)
		}
	}
	u.quiet(t)
}

func TestUnitPublishedTaskDetailKeepsCurrentStepTraceWindowAndDeliverableTogether(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("review", "running")
	task.Goal = "Prepare the voucher"
	task.ExecutorAgentID = "auditor"
	task.BudgetJSON = `{"maxSteps":9,"usedSteps":2}`
	u.readTask(task)
	u.mock.ExpectQuery("SELECT parent_id, id FROM sessions").WithArgs("owner").WillReturnRows(unitRows("parent child"))
	u.expectSteps(task.ID, []driver.Value{"review-step", task.ID, 1, "Check records", "running", "", "", 3, 0})
	u.mock.ExpectQuery("FROM task_traces WHERE task_id = . AND seq <").WithArgs(task.ID, 8, 2).WillReturnRows(unitRows("id task step seq category tool text at",
		[]driver.Value{"trace7", task.ID, "review-step", 7, "observe", "", "Latest prior observation", 7},
		[]driver.Value{"trace6", task.ID, "review-step", 6, "observe", "", "Earlier observation", 6}))
	u.mock.ExpectQuery("FROM task_artifacts").WithArgs(task.ID).WillReturnRows(unitRows("id task name mime size created", []driver.Value{"voucher", task.ID, "voucher.csv", "text/csv", 4, 5}))
	detail, err := u.ConvTaskDetailForAction(u.ctx, "owner", task.ID, 1, 8)
	if err != nil {
		t.Fatal(err)
	}
	steps := detail["steps"].([]ConvStep)
	traces := detail["traces"].([]ConvTrace)
	files := detail["deliverables"].([]DeliverableFile)
	budget := detail["budget"].(map[string]any)
	if detail["ok"] != true || detail["currentStepId"] != "review-step" || len(steps) != 1 || steps[0].Status != "running" || detail["tracesHasMore"] != true || len(traces) != 1 || traces[0].Seq != 7 || len(files) != 1 || files[0].DownloadURL != "/api/artifacts/voucher/content?download=1" || detail["context"].(map[string]any)["goal"] != task.Goal || fmt.Sprint(budget["usedSteps"]) != "2" || fmt.Sprint(budget["maxSteps"]) != "9" {
		t.Fatalf("incomplete task detail: %+v", detail)
	}
	u.quiet(t)
}

func TestUnitPublishedTaskControlsDoNotChangeACompletedAttempt(t *testing.T) {
	u := taskUnitFixture(t)
	task := unitTaskRow("review", "done")
	task.ExecutorAgentID = "auditor"
	task.Attempt = 2
	u.readTask(task)
	canceled, err := u.ConvTaskCancelForAction(u.ctx, "owner", task.ID, "chain")
	if err != nil || canceled["changed"] != false || !reflect.DeepEqual(canceled["cancelled"], []string{}) || canceled["task"].(coretask.Task).Status != "done" {
		t.Fatalf("cancelling a completed task: %v %v", canceled, err)
	}
	expectDetail := func() {
		u.readTask(task)
		u.mock.ExpectQuery("SELECT parent_id, id FROM sessions").WithArgs("owner").WillReturnRows(unitRows("parent child"))
		u.expectSteps(task.ID)
		u.mock.ExpectQuery("FROM task_traces WHERE task_id").WithArgs(task.ID, 2).WillReturnRows(unitRows("id task step seq category tool text at"))
		u.mock.ExpectQuery("FROM task_artifacts").WithArgs(task.ID).WillReturnRows(unitRows("id task name mime size created"))
	}
	expectDetail()
	u.readTask(task)
	retry, err := u.ConvTaskRetryForAction(u.ctx, "owner", task.ID)
	var conflict *ConvError
	if retry != nil || !errors.As(err, &conflict) || conflict.Status != 409 {
		t.Fatalf("retry on completed attempt: %v %v", retry, err)
	}
	expectDetail()
	u.mock.ExpectBegin()
	u.mock.ExpectQuery("FROM tasks WHERE id=").WithArgs(task.ID).WillReturnRows(taskRows(task))
	u.mock.ExpectRollback()
	resume, err := u.ConvTaskResumeForAction(u.ctx, "owner", task.ID, "continue")
	if resume != nil || !errors.As(err, &conflict) || conflict.Status != 409 {
		t.Fatalf("resume on completed attempt: %v %v", resume, err)
	}
	u.quiet(t)
}
