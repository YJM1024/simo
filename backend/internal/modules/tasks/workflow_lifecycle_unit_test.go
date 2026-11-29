package tasks

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func TestUnitWorkflowInvalidPlanHasNoObservableEffects(t *testing.T) {
	for _, tc := range []struct {
		name    string
		session string
		specs   []coretask.NewWorkflowTask
		reason  string
	}{
		{"blank session", " ", []coretask.NewWorkflowTask{{Key: "a"}}, "sessionId"},
		{"no work", "owner", nil, "至少"},
		{"too much work", "owner", make([]coretask.NewWorkflowTask, 13), "12"},
		{"missing identity", "owner", []coretask.NewWorkflowTask{{Key: " "}}, "不能为空"},
		{"matching trimmed identities", "owner", []coretask.NewWorkflowTask{{Key: "a"}, {Key: " a "}}, "重复"},
		{"unowned dependency", "owner", []coretask.NewWorkflowTask{{Key: "a", DependsOn: []string{"outside"}}}, "依赖"},
		{"blank dependency", "owner", []coretask.NewWorkflowTask{{Key: "a", DependsOn: []string{" "}}}, "依赖"},
		{"self dependency", "owner", []coretask.NewWorkflowTask{{Key: "a", DependsOn: []string{"a"}}}, "依赖"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := taskUnitFixture(t)
			wf, err := u.CreateWorkflow(u.ctx, coretask.NewWorkflow{SessionID: tc.session, Tasks: tc.specs})
			if err == nil || !strings.Contains(err.Error(), tc.reason) || wf.ID != "" {
				t.Fatalf("unusable plan result = %+v, err = %v", wf, err)
			}
			u.quiet(t)
		})
	}
}

func (u *taskUnit) expectWorkflowEvent(workflowID driver.Value, kind string) {
	u.mock.ExpectBegin()
	u.mock.ExpectExec("INSERT INTO workflow_events").WithArgs(workflowID, kind, sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	u.mock.ExpectCommit()
}

func TestUnitWorkflowCreationPublishesOnlyAfterAllMembersAndTheirStepsCommit(t *testing.T) {
	for _, fault := range []string{"", "workflow insert", "member insert", "last step", "commit"} {
		t.Run("fault="+fault, func(t *testing.T) {
			u := taskUnitFixture(t)
			flow := &generatedTaskID{prefix: "wf-"}
			ids := []*generatedTaskID{{prefix: "task-"}, {prefix: "task-"}}
			failure := errors.New("lost writer")
			input := coretask.NewWorkflow{SessionID: " owner ", PlanJSON: `{"name":"核算"}`, Tasks: []coretask.NewWorkflowTask{{Key: " a ", Title: " 盘点 ", Payload: "库存"}, {Key: "b", DependsOn: []string{" a "}}}}
			u.mock.ExpectBegin()
			q := u.mock.ExpectExec("INSERT INTO workflows").WithArgs(flow, "owner", "工作流", "running", input.PlanJSON, sqlmock.AnyArg(), sqlmock.AnyArg())
			if fault == "workflow insert" {
				q.WillReturnError(failure)
			} else {
				q.WillReturnResult(sqlmock.NewResult(1, 1))
				for i, id := range ids {
					fields := map[string]driver.Value{"id": id, "workflow_id": flow, "session_id": "owner", "status": "pending", "attempt": 1, "order_index": i}
					if i == 0 {
						fields["title"] = "盘点"
						fields["payload"] = "库存"
					} else {
						fields["title"] = "任务 b"
					}
					q = u.expectTaskSave(fields)
					if i == 1 && fault == "member insert" {
						q.WillReturnError(failure)
						break
					}
					q.WillReturnResult(sqlmock.NewResult(1, 1))
					u.mock.ExpectExec("DELETE FROM task_steps").WithArgs(id).WillReturnResult(sqlmock.NewResult(0, 0))
					for j, title := range []string{"收集信息", "产出草稿", "整理结果"} {
						q = u.mock.ExpectExec("INSERT INTO task_steps").WithArgs(sqlmock.AnyArg(), id, j+1, title, "pending", "", "", 0, 0)
						if i == 1 && j == 2 && fault == "last step" {
							q.WillReturnError(failure)
							break
						}
						q.WillReturnResult(sqlmock.NewResult(1, 1))
					}
				}
			}
			switch fault {
			case "":
				u.mock.ExpectCommit()
				u.expectWorkflowEvent(flow, eventlog.TypeWorkflowCreated)
				// The scheduling run observes a paused workflow, so the committed creation can be checked independently of execution.
				u.mock.ExpectQuery("FROM workflows WHERE id").WithArgs(flow).WillReturnRows(wfRow("committed", "paused"))
				u.mock.ExpectQuery("FROM tasks WHERE workflow_id").WithArgs("committed").WillReturnRows(taskRows())
			case "commit":
				u.mock.ExpectCommit().WillReturnError(failure)
			default:
				u.mock.ExpectRollback()
			}
			wf, err := u.CreateWorkflow(u.ctx, input)
			if fault != "" {
				if !errors.Is(err, failure) || wf.ID != "" {
					t.Fatal(wf, err)
				}
				u.quiet(t)
				return
			}
			if err != nil || wf.ID != flow.value || len(wf.Tasks) != 2 || wf.Tasks[0].ID != ids[0].value || wf.Tasks[1].ID != ids[1].value || len(wf.Tasks[1].DependsOn) != 1 || wf.Tasks[1].DependsOn[0] != wf.Tasks[0].ID {
				t.Fatal(wf, err)
			}
			kinds := []string{eventlog.TypeWorkflowCreated, eventlog.TypeTaskCreated, eventlog.TypeTaskUpdated, eventlog.TypeTaskCreated, eventlog.TypeTaskUpdated}
			if len(u.recorded.items) != len(kinds) {
				t.Fatal(u.recorded.items)
			}
			for i, kind := range kinds {
				if u.recorded.items[i].kind != kind {
					t.Fatal(u.recorded.items)
				}
			}
		})
	}
}

func TestUnitWorkflowReportKeepsUserDeliveriesAndReceiptIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, summary, natural, receipt, next string
		files                                 []string
		current                               bool
		readFault                             bool
	}{
		{"generated report", "已核对", "", "已发回执", "检查", []string{"盘点表.csv", "审核说明.txt"}, true, false},
		{"natural report includes delivery", "", "  已交付盘点表.csv\n下一任务：自审  ", "", "", []string{"盘点表.csv"}, true, false},
		{"empty conclusion", "", "", "", "", nil, true, false},
		{"stale attempt", "旧的", "", "旧回执", "", nil, false, false},
		{"unreadable ownership", "无", "", "", "", nil, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("member", "done")
			task.WorkflowID = "flow"
			task.Title = "盘点"
			task.EndMessageID = tc.receipt
			task.Attempt = 2
			members := []coretask.Task{task, unitTaskRow("past", "done")}
			if tc.next != "" {
				later := unitTaskRow("next", "queued")
				later.Title = tc.next
				members = append(members, later)
			}
			u.workflowRead("flow", "running", members...)
			files := unitRows("id task name mime size created")
			for i, name := range tc.files {
				files.AddRow(fmt.Sprint(i), task.ID, name, "text/plain", 72, 1)
			}
			u.mock.ExpectQuery("FROM task_artifacts a WHERE task_id = . AND delivery_kind = 'user_delivery'").WithArgs(task.ID).WillReturnRows(files)
			q := u.mock.ExpectQuery("SELECT EXISTS.*FROM tasks WHERE id=. AND attempt=. AND status=. AND waiting_reason=.").WithArgs(task.ID, 2, "done", "")
			if tc.readFault {
				q.WillReturnError(errors.New("interrupted"))
			} else {
				q.WillReturnRows(unitRows("ok", []driver.Value{tc.current}))
			}
			u.reportWorkflowTaskText(task, "done", tc.summary, tc.natural)
			if !tc.current {
				u.quiet(t)
				return
			}
			events := u.recorded.items
			if len(events) != 2 || events[0].kind != eventlog.TypeTaskReport || events[1].kind != eventlog.TypeTaskUpdated {
				t.Fatal(events)
			}
			p := events[0].payload
			if p["taskId"] != task.ID || p["workflowId"] != "flow" || p["sessionId"] != task.SessionID || p["status"] != "done" || p["reportId"] == "" {
				t.Fatal(p)
			}
			if tc.receipt != "" && p["reportId"] != tc.receipt {
				t.Fatal(p)
			}
			var want string
			switch tc.name {
			case "generated report":
				want = "【任务汇报】盘点\n结论：已核对\n系统产物：盘点表.csv、审核说明.txt\n下一任务：检查"
			case "natural report includes delivery":
				want = "已交付盘点表.csv\n下一任务：自审"
			default:
				want = "【任务汇报】盘点\n结论：任务已done\n下一任务：工作流已完成"
			}
			if p["text"] != want {
				t.Fatalf("report %q, want %q", p["text"], want)
			}
			items := p["artifacts"].([]DeliverableFile)
			if len(items) != len(tc.files) {
				t.Fatal(items)
			}
			for i, file := range items {
				if file.Name != tc.files[i] || file.DownloadURL == "" {
					t.Fatal(items)
				}
			}
		})
	}
}

func TestUnitWorkflowRetryKeepsOneNewGenerationWhenFailedAttemptStillOwnsRow(t *testing.T) {
	for _, fault := range []string{"", "limit", "outside workflow", "stale", "eligibility", "steps", "task"} {
		t.Run("fault="+fault, func(t *testing.T) {
			u := taskUnitFixture(t)
			task := unitTaskRow("member", "failed")
			task.Attempt = 2
			task.WorkflowID = "flow"
			task.BudgetJSON = `{"maxSteps":8,"maxTokens":90,"usedSteps":4,"usedTokens":80}`
			task.EndMessageID = "finished"
			task.ReportMessageID = "first"
			task.Outcome = "failed"
			task.FailReason = "model"
			task.FinishedAt = 20
			if fault == "limit" {
				task.Attempt = 3
			}
			if fault == "outside workflow" {
				task.WorkflowID = ""
			}
			failure := errors.New("transaction interrupted")
			switch fault {
			case "limit", "outside workflow":
			default:
				u.mock.ExpectBegin()
				q := u.mock.ExpectQuery("SELECT EXISTS.*FROM tasks WHERE id=.*status='failed' AND attempt=").WithArgs(task.ID, 2)
				if fault == "eligibility" {
					q.WillReturnError(failure)
				} else {
					q.WillReturnRows(unitRows("ok", []driver.Value{fault != "stale"}))
				}
				if fault != "eligibility" && fault != "stale" {
					reset := u.mock.ExpectExec("UPDATE task_steps SET status='pending'").WithArgs(task.ID)
					if fault == "steps" {
						reset.WillReturnError(failure)
					} else {
						reset.WillReturnResult(sqlmock.NewResult(0, 3))
						q := u.expectTaskSave(map[string]driver.Value{"status": "pending", "attempt": 3, "id": "member", "workflow_id": "flow", "end_message_id": "", "report_message_id": "", "outcome": "", "fail_reason": "", "finished_at": 0, "progress": 0})
						if fault == "task" {
							q.WillReturnError(failure)
						} else {
							q.WillReturnResult(sqlmock.NewResult(1, 1))
						}
					}
				}
				if fault != "" {
					u.mock.ExpectRollback()
				} else {
					u.mock.ExpectCommit()
					u.workflowRead("flow", "paused")
				}
			}
			u.retryWorkflowTask(task)
			if fault != "" {
				u.quiet(t)
				return
			}
			if len(u.recorded.items) != 1 || u.recorded.items[0].kind != eventlog.TypeTaskUpdated || u.recorded.items[0].payload["id"] != "member" || u.recorded.items[0].payload["attempt"] != 3 || u.recorded.items[0].payload["progress"] != 0 {
				t.Fatal(u.recorded.items)
			}
		})
	}
}

func TestUnitWorkflowFinishPublishesOnlyCommittedTotals(t *testing.T) {
	for _, sc := range []string{"empty", "unfinished", "done", "blocked", "fail to persist"} {
		t.Run(sc, func(t *testing.T) {
			u := taskUnitFixture(t)
			a, b := unitTaskRow("a", "done"), unitTaskRow("b", "done")
			tasks := []coretask.Task{a, b}
			status, summary := "done", "工作流完成：2/2 个任务成功"
			switch sc {
			case "empty":
				tasks = nil
			case "unfinished":
				tasks[1].Status = "queued"
			case "blocked":
				tasks[1].Status = "blocked"
				status, summary = "failed", "工作流结束：1/2 个任务成功，存在失败"
			}
			u.workflowRead("flow", "running", tasks...)
			if sc != "empty" && sc != "unfinished" {
				u.mock.ExpectBegin()
				update := u.mock.ExpectExec("UPDATE workflows SET status").WithArgs(status, summary, sqlmock.AnyArg(), "flow")
				if sc == "fail to persist" {
					update.WillReturnError(errors.New("unavailable"))
					u.mock.ExpectRollback()
				} else {
					update.WillReturnResult(sqlmock.NewResult(0, 1))
					u.mock.ExpectCommit()
					u.workflowRead("flow", status, tasks...)
					u.expectWorkflowEvent("flow", eventlog.TypeWorkflowUpdated)
					u.workflowRead("flow", status, tasks...)
					u.expectWorkflowEvent("flow", eventlog.TypeWorkflowDone)
					u.workflowRead("flow", status, tasks...)
				}
			}
			u.maybeFinishWorkflow("flow")
			if sc != "done" && sc != "blocked" {
				u.quiet(t)
				return
			}
			e := u.recorded.items
			if len(e) != 3 || e[0].kind != eventlog.TypeWorkflowUpdated || e[1].kind != eventlog.TypeWorkflowDone || e[2].kind != eventlog.TypeTaskReport || e[2].payload["taskId"] != "" || !strings.Contains(e[2].payload["text"].(string), summary) {
				t.Fatal(e)
			}
		})
	}
}

func TestUnitWorkflowControlErrorsDoNotAnnounceNewState(t *testing.T) {
	u := taskUnitFixture(t)
	action := map[string]func() (coretask.Workflow, error){
		"pause":   func() (coretask.Workflow, error) { return u.PauseWorkflow(u.ctx, "flow") },
		"resume":  func() (coretask.Workflow, error) { return u.ResumeWorkflow(u.ctx, "flow") },
		"cancel":  func() (coretask.Workflow, error) { return u.CancelWorkflow(u.ctx, "flow") },
		"partial": func() (coretask.Workflow, error) { return u.MarkWorkflowPartial(u.ctx, "flow", "预算已用完") },
	}
	for name, run := range action {
		t.Run(name, func(t *testing.T) {
			u.mock.ExpectQuery("FROM workflows WHERE id").WithArgs("flow").WillReturnError(sql.ErrNoRows)
			wf, err := run()
			if !errors.Is(err, ErrNotFound) || wf.ID != "" {
				t.Fatal(wf, err)
			}
			u.workflowRead("flow", "running")
			fault := errors.New("cannot persist " + name)
			u.mock.ExpectBegin()
			u.mock.ExpectExec("UPDATE workflows SET status").WillReturnError(fault)
			u.mock.ExpectRollback()
			wf, err = run()
			if !errors.Is(err, fault) || wf.ID != "" {
				t.Fatal(wf, err)
			}
			u.quiet(t)
		})
	}
}

func TestUnitWorkflowPropagatesOnlyCommittedDescendantBlocks(t *testing.T) {
	for _, scenario := range []string{"current", "stale source", "first descendant started", "last descendant write failed", "source inaccessible", "unreadable members"} {
		t.Run(scenario, func(t *testing.T) {
			u := taskUnitFixture(t)
			source := unitTaskRow("source", "failed")
			source.WorkflowID = "flow"
			mid := unitTaskRow("next", "pending")
			mid.DependsOn = []string{"source"}
			leaf := unitTaskRow("leaf", "pending")
			leaf.DependsOn = []string{"next"}
			done := unitTaskRow("done", "done")
			done.DependsOn = []string{"source"}
			independent := unitTaskRow("independent", "pending")
			independent.DependsOn = []string{"other"}
			all := []coretask.Task{source, mid, leaf, done, independent}
			q := u.mock.ExpectQuery("FROM tasks WHERE workflow_id").WithArgs("flow")
			if scenario == "unreadable members" {
				q.WillReturnError(errors.New("read interrupted"))
				u.onWorkflowTaskFinished(source)
				u.quiet(t)
				return
			}
			q.WillReturnRows(taskRows(all...))
			for _, task := range all {
				u.mock.ExpectQuery("FROM task_artifacts WHERE task_id").WithArgs(task.ID).WillReturnRows(unitRows("id task name mime size created kind scope path"))
			}
			u.mock.ExpectBegin()
			q = u.mock.ExpectQuery("SELECT EXISTS.*FROM tasks WHERE id=. AND workflow_id=. AND attempt=. AND status=.").WithArgs(source.ID, source.WorkflowID, source.Attempt, source.Status)
			if scenario == "source inaccessible" {
				q.WillReturnError(errors.New("read interrupted"))
			} else {
				q.WillReturnRows(unitRows("ok", []driver.Value{scenario != "stale source"}))
			}
			if scenario != "stale source" && scenario != "source inaccessible" {
				for _, id := range []string{mid.ID, leaf.ID} {
					update := u.mock.ExpectExec("UPDATE tasks SET status=.*WHERE id=. AND workflow_id=. AND attempt=. AND status='pending'").WithArgs("blocked", "blocked", "前置任务失败/取消，任务被阻塞", sqlmock.AnyArg(), id, "flow", 1)
					if scenario == "first descendant started" {
						update.WillReturnResult(sqlmock.NewResult(0, 0))
						break
					}
					if scenario == "last descendant write failed" && id == leaf.ID {
						update.WillReturnError(errors.New("write interrupted"))
						break
					}
					update.WillReturnResult(sqlmock.NewResult(0, 1))
				}
			}
			if scenario == "last descendant write failed" || scenario == "source inaccessible" {
				u.mock.ExpectRollback()
			} else {
				u.mock.ExpectCommit()
				u.workflowRead("flow", "paused")
			}
			u.onWorkflowTaskFinished(source)
			if scenario != "current" {
				u.quiet(t)
				return
			}
			if len(u.recorded.items) != 2 {
				t.Fatal(u.recorded.items)
			}
			for i, id := range []string{mid.ID, leaf.ID} {
				e := u.recorded.items[i]
				if e.kind != eventlog.TypeTaskUpdated || e.payload["id"] != id || e.payload["status"] != "blocked" {
					t.Fatal(e)
				}
			}
		})
	}
}

func TestUnitWorkflowReadFaultsDoNotLeakPartialResults(t *testing.T) {
	for _, tc := range []string{"list query", "list scan", "list row error", "get workflow", "task scan", "task row error"} {
		t.Run(tc, func(t *testing.T) {
			u := taskUnitFixture(t)
			fail := errors.New("interrupted")
			if strings.HasPrefix(tc, "list") {
				q := u.mock.ExpectQuery("FROM workflows ORDER BY created_at DESC")
				switch tc {
				case "list query":
					q.WillReturnError(fail)
				case "list scan":
					q.WillReturnRows(unitRows("one", []driver.Value{"incomplete"}))
				default:
					q.WillReturnRows(wfRow("flow", "running").RowError(0, fail))
				}
				list, err := u.ListWorkflows(u.ctx, "")
				if err == nil || list != nil {
					t.Fatal(list, err)
				}
			} else {
				q := u.mock.ExpectQuery("FROM workflows WHERE id").WithArgs("flow")
				if tc == "get workflow" {
					q.WillReturnError(fail)
				} else {
					q.WillReturnRows(wfRow("flow", "running"))
					tr := u.mock.ExpectQuery("FROM tasks WHERE workflow_id").WithArgs("flow")
					if tc == "task scan" {
						tr.WillReturnRows(unitRows("one", []driver.Value{"bad"}))
					} else {
						tr.WillReturnRows(taskRows(unitTaskRow("one", "done")).RowError(0, fail))
					}
				}
				wf, err := u.GetWorkflow(u.ctx, "flow")
				if err == nil || wf.ID != "" {
					t.Fatal(wf, err)
				}
			}
			u.quiet(t)
		})
	}
}

func TestUnitWorkflowControlsRespectAConcurrentTerminalDecision(t *testing.T) {
	for _, sc := range []struct{ operation, initial, winner string }{
		{"pause", "running", "partial"}, {"resume", "paused", "cancelled"}, {"cancel", "running", "done"}, {"partial", "running", "failed"},
	} {
		t.Run(sc.operation, func(t *testing.T) {
			u := taskUnitFixture(t)
			u.workflowRead("flow", sc.initial)
			u.mock.ExpectBegin()
			u.mock.ExpectExec("UPDATE workflows SET status = .*WHERE id = . AND status NOT IN").WillReturnResult(sqlmock.NewResult(0, 0))
			u.mock.ExpectRollback()
			u.workflowRead("flow", sc.winner)
			var wf coretask.Workflow
			var err error
			switch sc.operation {
			case "pause":
				wf, err = u.PauseWorkflow(u.ctx, "flow")
			case "resume":
				wf, err = u.ResumeWorkflow(u.ctx, "flow")
			case "cancel":
				wf, err = u.CancelWorkflow(u.ctx, "flow")
			case "partial":
				wf, err = u.MarkWorkflowPartial(u.ctx, "flow", "预算")
			}
			if err != nil || wf.Status != sc.winner || wf.ID != "flow" {
				t.Fatal(wf, err)
			}
			u.quiet(t)
		})
	}
}

func TestUnitWorkflowTerminalControlsNeverReopenPartialOrFinishedWork(t *testing.T) {
	for _, status := range []string{"partial", "done", "failed", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			u := taskUnitFixture(t)
			closed := unitTaskRow("finished", "done")
			for _, op := range []string{"pause", "resume", "cancel", "partial"} {
				u.workflowRead("flow", status, closed)
				var wf coretask.Workflow
				var err error
				switch op {
				case "pause":
					wf, err = u.PauseWorkflow(u.ctx, "flow")
				case "resume":
					wf, err = u.ResumeWorkflow(u.ctx, "flow")
				case "cancel":
					if status == "cancelled" {
						u.workflowRead("flow", status, closed)
					}
					wf, err = u.CancelWorkflow(u.ctx, "flow")
				case "partial":
					if status == "partial" {
						u.workflowRead("flow", status, closed)
					}
					wf, err = u.MarkWorkflowPartial(u.ctx, "flow", "新理由")
				}
				if err != nil || wf.Status != status || wf.UpdatedAt != 3 || len(wf.Tasks) != 1 || wf.Tasks[0].Status != "done" {
					t.Fatal(op, wf, err)
				}
			}
			u.quiet(t)
		})
	}
}
func TestUnitWorkflowControlReportsAndChildCleanupAreDurable(t *testing.T) {
	for _, op := range []string{"pause", "resume", "cancel", "partial", "retry partial cleanup", "retry cancelled cleanup"} {
		t.Run(op, func(t *testing.T) {
			u := taskUnitFixture(t)
			initial, terminal, reason := "running", "paused", ""
			task := unitTaskRow("member", "done")
			switch op {
			case "resume":
				initial, terminal = "paused", "running"
			case "cancel":
				terminal, reason = "cancelled", "工作流已取消"
			case "partial":
				terminal, reason = "partial", "部分完成：预算或执行条件不足，未开始的任务已停止。"
			case "retry partial cleanup":
				initial, terminal = "partial", "partial"
				task.Status = "queued"
			case "retry cancelled cleanup":
				initial, terminal = "cancelled", "cancelled"
				task.Status = "pending"
			}
			u.workflowRead("flow", initial, task)
			retry := strings.HasPrefix(op, "retry ")
			if !retry {
				u.mock.ExpectBegin()
				u.mock.ExpectExec("UPDATE workflows SET status").WithArgs(terminal, reason, sqlmock.AnyArg(), "flow").WillReturnResult(sqlmock.NewResult(0, 1))
				if op == "pause" {
					u.mock.ExpectQuery("UPDATE tasks SET status='pending'.*RETURNING id,attempt").WillReturnRows(unitRows("id attempt"))
				}
				u.mock.ExpectCommit()
				u.workflowRead("flow", terminal, task)
				u.expectWorkflowEvent("flow", eventlog.TypeWorkflowUpdated)
				if op != "partial" {
					u.workflowRead("flow", terminal, task)
				}
				if op == "pause" {
					u.mock.ExpectQuery("SELECT id FROM workflows w WHERE status=").WithArgs("flow").WillReturnRows(unitRows("id"))
				}
				if op == "resume" {
					u.workflowRead("flow", "running")
					u.mock.ExpectQuery("SELECT COUNT.*FROM tasks WHERE status").WillReturnRows(unitRows("count", []driver.Value{0}))
					u.workflowRead("flow", "running")
				}
				u.workflowRead("flow", terminal, task)
			} else {
				u.mock.ExpectBegin().WillReturnError(errors.New("child write was interrupted"))
			}
			var result coretask.Workflow
			var err error
			switch op {
			case "pause":
				result, err = u.PauseWorkflow(u.ctx, "flow")
			case "resume":
				result, err = u.ResumeWorkflow(u.ctx, "flow")
			case "partial", "retry partial cleanup":
				result, err = u.MarkWorkflowPartial(u.ctx, "flow", "")
			case "cancel", "retry cancelled cleanup":
				result, err = u.CancelWorkflow(u.ctx, "flow")
			}
			if retry {
				if err == nil || !strings.Contains(err.Error(), "child write was interrupted") || result.ID != "" {
					t.Fatal(result, err)
				}
				u.quiet(t)
				return
			}
			if err != nil || result.Status != terminal || len(result.Tasks) != 1 || result.Tasks[0].Status != "done" {
				t.Fatal(result, err)
			}
			want := 1
			if op != "partial" {
				want++
			}
			if len(u.recorded.items) != want || u.recorded.items[0].kind != eventlog.TypeWorkflowUpdated {
				t.Fatal(u.recorded.items)
			}
			if op != "partial" && u.recorded.items[1].payload["taskId"] != "" {
				t.Fatal(u.recorded.items)
			}
		})
	}
}

func TestUnitWorkflowWaitingScanSchedulesValidatedIDsOnly(t *testing.T) {
	for _, sc := range []string{"query failure", "corrupt ID", "interrupted iteration", "queued workflow"} {
		t.Run(sc, func(t *testing.T) {
			u := taskUnitFixture(t)
			fault := errors.New("unavailable")
			q := u.mock.ExpectQuery("SELECT id FROM workflows w WHERE status='running' AND id<>.").WithArgs("finished")
			switch sc {
			case "query failure":
				q.WillReturnError(fault)
			case "corrupt ID":
				q.WillReturnRows(unitRows("id", []driver.Value{nil}))
			case "interrupted iteration":
				q.WillReturnRows(unitRows("id", []driver.Value{"first"}, []driver.Value{"second"}).RowError(1, fault))
			default:
				q.WillReturnRows(unitRows("id", []driver.Value{"queued"}))
				u.workflowRead("queued", "paused")
			}
			u.scheduleWaitingWorkflows(u.ctx, "finished")
			u.quiet(t)
		})
	}
}
