package chat

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreTask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

type executionFollowupPort struct {
	sol30Tasks
	followupRecorder
}

func followupCandidateRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "title", "issue_key"})
}

func followupPrepare(f loopFixture, task coreTask.Task, original string, children *sqlmock.Rows) {
	f.sql.ExpectQuery("FROM sessions s LEFT JOIN").WithArgs(task.SessionID, task.SessionID).
		WillReturnRows(children).RowsWillBeClosed()
	query := f.sql.ExpectQuery("SELECT p.request_text FROM task_plans").WithArgs(task.SessionID, task.ID)
	if original == "" {
		query.WillReturnError(sql.ErrNoRows)
	} else {
		query.WillReturnRows(sqlmock.NewRows([]string{"request_text"}).AddRow(original))
	}
}

func followupInput(f loopFixture, task coreTask.Task, after, next int64, text string) {
	rows := sqlmock.NewRows([]string{"sequence", "summary"})
	if next > 0 {
		rows.AddRow(next, text)
	}
	f.sql.ExpectQuery("SELECT i.seq, f.summary FROM session_followup_inputs").WithArgs(task.SessionID, task.ID, after).
		WillReturnRows(rows).RowsWillBeClosed()
}

func followupClose(f loopFixture, task coreTask.Task, cursor int64, pending bool) {
	f.sql.ExpectBegin()
	f.sql.ExpectQuery("SELECT EXISTS.*FROM session_followup_inputs").WithArgs(task.SessionID, task.ID, cursor).
		WillReturnRows(sqlmock.NewRows([]string{"pending"}).AddRow(pending))
	if !pending {
		f.record("INSERT INTO task_followup_receipts", task.ID, task.Attempt)
	}
	f.sql.ExpectCommit()
}

func TestUnitSol95FollowupTaskConsumesOnlyScopedInputsBeforeClosing(t *testing.T) {
	f := unitLoop(t)
	task := coreTask.Task{ID: "child-task", SessionID: "child", Kind: "followup", Attempt: 2,
		Title: "整理报价文件", Inputs: []string{"报价数据由父会话提供"}}
	f.m.taskSvc = &executionFollowupPort{}
	f.m.memory = &sol30MemoryPort{err: errors.New("global search must stay out of child scope")}
	followupPrepare(f, task, "", followupCandidateRows())
	checkpointQuery(f, task).WillReturnRows(sqlmock.NewRows([]string{"state_json"}).AddRow(`{"nextStep":3,"lastSource":5}`))
	expectApprovalDispatch(f, task, approvalDispatchRows())
	followupInput(f, task, 5, 7, "价格校对结果")
	followupInput(f, task, 7, 8, "折扣已核验")
	followupClose(f, task, 8, true)
	followupInput(f, task, 8, 9, "尾款书面确认")
	followupClose(f, task, 9, false)

	calls := 0
	f.m.provider = loopProvider{func(_ context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
		calls++
		prompt := req.Messages[1].Content
		last := req.Messages[len(req.Messages)-1].Content
		if !strings.Contains(prompt, "报价数据由父会话提供") {
			t.Fatalf("delegated evidence lost: %+v", req.Messages)
		}
		for _, tool := range req.Tools {
			if tool.Function.Name == "pwsh" || tool.Function.Name == "read" || tool.Function.Name == "web_fetch" {
				t.Fatalf("follow-up inherited broad parent access: %s", tool.Function.Name)
			}
		}
		switch calls {
		case 1:
			if last != "本跟进任务的新增线索：价格校对结果" {
				t.Fatalf("first cursor loaded wrong evidence: %q", last)
			}
			return loopStream(taskTool("disallowed", "pwsh", `{"command":"Get-Date"}`)), nil
		case 2:
			reply := req.Messages[len(req.Messages)-2]
			if last != "本跟进任务的新增线索：折扣已核验" || reply.ToolCallID != "disallowed" ||
				!strings.Contains(reply.Content, "code=denied_tool") {
				t.Fatalf("model did not observe refusal and newly received material: %+v", req.Messages)
			}
			return loopStream(loopDelta("已核对前两点")), nil
		case 3:
			previous := req.Messages[len(req.Messages)-2]
			if previous.Role != "assistant" || previous.Content != "已核对前两点" || last != "本跟进任务的新增线索：尾款书面确认" {
				t.Fatalf("late input failed to postpone completion: %+v", req.Messages)
			}
			return loopStream(loopDelta("三项证据已核对")), nil
		default:
			t.Fatalf("unexpected model request %d", calls)
			return nil, nil
		}
	}}
	result, err := f.m.ExecuteTaskWithTrace(t.Context(), coreTask.ExecutionRequest{Task: task}, func(string, string) {
		t.Fatal("disallowed task action was traced as success")
	})
	if err != nil || result.Budget || result.Paused || result.Steps != 3 || result.Report != "三项证据已核对" ||
		!reflect.DeepEqual(result.Permissions, []coreTask.PermissionDenied{{Tool: "pwsh", Reason: "工具不在白名单"}}) ||
		len(f.events.entries) != 0 || f.m.memory.(*sol30MemoryPort).search.Query != "" {
		t.Fatalf("follow-up scope/result changed: %+v (%v), audit %v", result, err, f.events.kinds())
	}
}

func TestUnitSol95FollowupBudgetAndInputFailuresRetainCurrentCursor(t *testing.T) {
	for _, tc := range []struct{ label, fault string }{
		{"new input after last allowed step", ""},
		{"input query unavailable", "unavailable"},
		{"input contains malformed sequence", "converting"},
		{"receipt write failed", "receipt unavailable"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := unitLoop(t)
			task := coreTask.Task{ID: "child-task", SessionID: "child", Kind: "followup", Attempt: 2,
				Title: "复核报价", Inputs: []string{"来源引用"}}
			f.m.taskSvc = &executionFollowupPort{}
			followupPrepare(f, task, "", followupCandidateRows())
			checkpointQuery(f, task).WillReturnError(sql.ErrNoRows)
			expectApprovalDispatch(f, task, approvalDispatchRows())
			var saved *sol30CapturedString
			switch tc.label {
			case "input query unavailable":
				f.sql.ExpectQuery("SELECT i.seq, f.summary").WithArgs("child", "child-task", 0).
					WillReturnError(errors.New("unavailable"))
			case "input contains malformed sequence":
				f.sql.ExpectQuery("SELECT i.seq, f.summary").WithArgs("child", "child-task", 0).
					WillReturnRows(sqlmock.NewRows([]string{"seq", "summary"}).AddRow("x", "bad")).RowsWillBeClosed()
			case "receipt write failed":
				followupInput(f, task, 0, 3, "新线索")
				f.sql.ExpectBegin()
				f.sql.ExpectQuery("SELECT EXISTS.*FROM session_followup_inputs").WithArgs("child", "child-task", 3).
					WillReturnRows(sqlmock.NewRows([]string{"pending"}).AddRow(false))
				f.sql.ExpectExec("INSERT INTO task_followup_receipts").WithArgs("child-task", 2).
					WillReturnError(errors.New("receipt unavailable"))
				f.sql.ExpectRollback()
			default:
				followupInput(f, task, 0, 3, "新线索")
				followupClose(f, task, 3, true)
				saved = expectExecutionCheckpoint(f, task)
			}
			calls := 0
			f.m.provider = loopProvider{func(_ context.Context, request llm.ChatRequest) (<-chan llm.Event, error) {
				calls++
				if !strings.Contains(request.Messages[len(request.Messages)-1].Content, "新线索") {
					t.Fatalf("wrong evidence passed to active step: %+v", request.Messages)
				}
				return loopStream(loopDelta("已核对当前线索")), nil
			}}
			out, err := f.m.ExecuteTask(t.Context(), coreTask.ExecutionRequest{Task: task, MaxSteps: 1})
			if tc.fault != "" {
				if err == nil || !strings.Contains(err.Error(), tc.fault) || out.Report != "" ||
					(strings.HasPrefix(tc.label, "input") && calls != 0) {
					t.Fatalf("failed input boundary was reported as a result: %+v (%v), calls=%d", out, err, calls)
				}
				return
			}
			checkpoint := decodeExecutionCheckpoint(t, saved)
			if err != nil || !out.Budget || !strings.Contains(out.Summary, "仍有新线索") ||
				checkpoint.LastSource != 3 || checkpoint.NextStep != 1 {
				t.Fatalf("unfinished evidence was lost: result=%+v (%v), cursor=%+v", out, err, checkpoint)
			}
		})
	}
}

func TestUnitSol95TaskFollowupReportsFindingsWithStableSourceAndAuthority(t *testing.T) {
	f := unitLoop(t)
	task := coreTask.Task{ID: "parent-task", SessionID: "parent", Attempt: 2, Title: "复核账本"}
	const source = "我授权你在子会话跟进。发现独立事项：支出复核。新凭证 HT-9。"
	f.m.taskSvc = &executionFollowupPort{}
	f.emptyHistory("parent")
	followupPrepare(f, task, source, followupCandidateRows().AddRow("child", "支出复核", "支出差额"))
	checkpointQuery(f, task).WillReturnRows(sqlmock.NewRows([]string{"state_json"}).AddRow(`{"nextStep":4}`))
	expectApprovalDispatch(f, task, approvalDispatchRows())
	raw := sol30JSON(t, followupDecision{IssueKey: "支出差额", Title: "支出复核", Summary: "新凭证 HT-9", ExistingChildID: "child",
		GrantQuote: source, ContinueWithinScope: true})
	calls := 0
	f.m.provider = loopProvider{func(_ context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
		calls++
		if calls == 1 {
			context := req.Messages[len(req.Messages)-1].Content
			if !followupToolAllowed(req.Tools, "follow_up") || !strings.Contains(context, source) ||
				!strings.Contains(context, "直接子会话") || !strings.Contains(context, "child") {
				t.Fatalf("owner did not receive narrowly scoped handoff capability: %+v", req.Messages)
			}
			return loopStream(taskTool("bad", "follow_up", `{"issueKey":`), taskTool("next", "follow_up", raw)), nil
		}
		last := req.Messages[len(req.Messages)-2:]
		if len(last) != 2 || last[0].ToolCallID != "bad" || !strings.Contains(last[0].Content, "不是有效的 JSON") ||
			last[1].ToolCallID != "next" || !strings.Contains(last[1].Content, "已交给子会话跟进") {
			t.Fatalf("owner did not observe scoped handoff results: %+v", req.Messages)
		}
		return loopStream(loopDelta("本会话复核完成")), nil
	}}
	out, err := f.m.ExecuteTask(t.Context(), coreTask.ExecutionRequest{Task: task})
	record := f.m.taskSvc.(*executionFollowupPort).request
	if err != nil || out.Report != "本会话复核完成" || out.Steps != 2 ||
		record.SourceTaskID != task.ID || record.SourceSessionID != "parent" || record.ExistingChildID != "child" ||
		record.EventID != "parent-task/2/4/支出差额" || record.Attempt != 2 ||
		!record.Authorized || !record.ContinueWithinScope || record.AuthorizationText != source || record.Summary != "新凭证 HT-9" {
		t.Fatalf("task follow-up lost authorized provenance: request=%+v result=%+v (%v)", record, out, err)
	}
}

func TestUnitSol95TaskFollowupCapabilityDeniesUnconfiguredPort(t *testing.T) {
	f := unitLoop(t)
	task := coreTask.Task{ID: "unassigned", SessionID: "s", Attempt: 2, Title: "报告"}
	executionContextEmpty(f, task)
	calls := 0
	f.m.provider = loopProvider{func(_ context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
		calls++
		if calls == 1 {
			if followupToolAllowed(req.Tools, "follow_up") {
				t.Fatal("unconfigured follow-up tool advertised")
			}
			return loopStream(taskTool("outside", "follow_up", `{"issueKey":"q"}`)), nil
		}
		last := req.Messages[len(req.Messages)-1]
		if last.ToolCallID != "outside" || !strings.Contains(last.Content, "没有跟进权限") {
			t.Fatalf("unconfigured follow-up did not return a refusal: %+v", last)
		}
		return loopStream(loopDelta("继续本任务")), nil
	}}
	out, err := f.m.ExecuteTask(t.Context(), coreTask.ExecutionRequest{Task: task})
	if err != nil || out.Report != "继续本任务" || calls != 2 {
		t.Fatalf("invalid follow-up interrupted independent task: %+v (%v)", out, err)
	}
}
