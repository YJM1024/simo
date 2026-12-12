package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreaction "simo/internal/core/action"
	"simo/internal/core/eventlog"
	corememory "simo/internal/core/memory"
	coreSession "simo/internal/core/session"
	coreTask "simo/internal/core/task"
	"simo/internal/platform/llm"
	"simo/internal/platform/tokenmeter"
)

func checkpointQuery(f loopFixture, task coreTask.Task) *sqlmock.ExpectedQuery {
	return f.sql.ExpectQuery("SELECT state_json FROM runtime_checkpoints WHERE scope='task_execution'").
		WithArgs(task.ID, task.Attempt)
}

func approvalDispatchRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "tool", "args", "sandbox", "status", "result", "dispatch_state", "decided_by"})
}

func expectApprovalDispatch(f loopFixture, task coreTask.Task, rows *sqlmock.Rows) {
	f.sql.ExpectQuery("SELECT id,tool,args,sandbox,status,result,dispatch_state,decided_by FROM approvals").
		WithArgs(task.SessionID, task.ID, task.Attempt).WillReturnRows(rows).RowsWillBeClosed()
}

func executionContextEmpty(f loopFixture, task coreTask.Task) {
	f.emptyHistory(task.SessionID)
	if task.ID != "" {
		checkpointQuery(f, task).WillReturnError(sql.ErrNoRows)
		expectApprovalDispatch(f, task, approvalDispatchRows())
	}
}

func taskTool(id, name, raw string) llm.Event {
	return llm.Event{Kind: llm.KindToolCall, ToolCall: &llm.ToolCall{
		ID: id, Type: "function", Function: llm.FunctionCall{Name: name, Arguments: raw},
	}}
}

func expectExecutionCheckpoint(f loopFixture, task coreTask.Task) *sol30CapturedString {
	record := &sol30CapturedString{}
	f.write("INSERT INTO runtime_checkpoints", "run-"+task.ID+"-2", task.ID, task.Attempt, sqlmock.AnyArg(),
		record, sqlmock.AnyArg(), task.ID, task.SessionID, task.Attempt)
	return record
}

func decodeExecutionCheckpoint(t *testing.T, saved *sol30CapturedString) taskExecutionCheckpoint {
	t.Helper()
	var out taskExecutionCheckpoint
	if err := json.Unmarshal([]byte(saved.data), &out); err != nil {
		t.Fatalf("checkpoint = %q (%v)", saved.data, err)
	}
	return out
}

func TestUnitSol95TaskExecutionBuildsScopedPromptAndUsage(t *testing.T) {
	f := unitLoop(t)
	f.m.maxOutputTokens = 0
	f.m.reasoningDefault = "high"
	f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "owner", OwnerAgentID: "reviewer"}}}
	task := coreTask.Task{ID: "quote-1", SessionID: "owner", Title: "报价最终意见", Attempt: 2}
	request := coreTask.ExecutionRequest{
		Task: task, Description: "给出简短总结，不要执行系统命令，不要写文件",
		Dependencies: []coreTask.Task{{Title: "先行分析", Summary: strings.Repeat("证", 301)}},
		Artifacts:    []coreTask.Artifact{{Name: "quotation.md"}},
	}
	memory := &sol30MemoryPort{items: []corememory.Item{{Content: "只比较经批准报价"}}}
	f.m.memory = memory
	columns := []string{"id", "session_id", "role", "text", "at", "status", "task_id", "workflow_id", "tool",
		"approval_id", "category", "reply_to_id", "batch_id", "reasoning_content", "sequence"}
	rows := sqlmock.NewRows(columns)
	for i, row := range []struct{ id, text string }{
		{"old", "discarded old history"}, {"blank", " "}, {"recent", "recent evidence"},
		{"r4", "step 4"}, {"r5", "step 5"}, {"r6", "step 6"}, {"r7", "step 7"},
	} {
		rows.AddRow(row.id, task.SessionID, RoleUser, row.text, 100+i, StatusDone, "", "", "", "", "", "", "", "privately reasoned", i)
	}
	f.sql.ExpectQuery("SELECT id, session_id, role, text").WithArgs(task.SessionID).WillReturnRows(rows).RowsWillBeClosed()
	f.sql.ExpectQuery("FROM message_attachments WHERE").WithArgs("old", "blank", "recent", "r4", "r5", "r6", "r7").
		WillReturnRows(sqlmock.NewRows([]string{"message_id", "upload_id", "name", "rel_path", "mime", "size", "created_at"})).RowsWillBeClosed()
	checkpointQuery(f, task).WillReturnError(sql.ErrNoRows)
	expectApprovalDispatch(f, task, approvalDispatchRows())

	calls := 0
	f.m.provider = loopProvider{func(ctx context.Context, model llm.ChatRequest) (<-chan llm.Event, error) {
		calls++
		if model.Model != "scripted-owner" || model.MaxTokens != 12000 || model.ReasoningEffort != "high" ||
			len(model.Tools) != 0 || len(model.Messages) != 3 {
			t.Fatalf("task model options = %+v", model)
		}
		system, history, prompt := model.Messages[0].Content, model.Messages[1].Content, model.Messages[2].Content
		if !strings.Contains(system, "审校（reviewer）") || !strings.Contains(system, "本任务无需文件") ||
			!strings.Contains(history, "recent evidence") || !strings.Contains(history, "只比较经批准报价") ||
			strings.Contains(history, "discarded old history") || strings.Contains(history, "privately reasoned") ||
			!strings.Contains(prompt, "quotation.md") || !strings.Contains(prompt, "先行分析") ||
			strings.Contains(prompt, strings.Repeat("证", 301)) {
			t.Fatalf("task brief lost owner, scope or dependency shape: %q/%q/%q", system, history, prompt)
		}
		return loopStream(loopDelta("核查通过\n可提交"), llm.Event{Kind: llm.KindUsage, Usage: &llm.Usage{
			TotalTokens: 9, PromptTokens: 6, CompletionTokens: 3, Model: "model",
		}}), nil
	}}
	result, err := f.m.ExecuteTask(t.Context(), request)
	if err != nil || calls != 1 || result.Report != "核查通过\n可提交" || result.Summary != "核查通过" ||
		result.Steps != 1 || result.Tokens != 9 || result.Paused || result.Budget ||
		!reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeUsageRecorded}) {
		t.Fatalf("task result=%+v (%v), calls=%d, events=%v", result, err, calls, f.events.kinds())
	}
	wantScope := corememory.SearchRequest{Query: task.Title, Scopes: []string{"global"}, Limit: 4, MaxChars: 800,
		SessionID: "owner", AgentID: "reviewer", TaskID: task.ID}
	if !reflect.DeepEqual(memory.search, wantScope) {
		t.Fatalf("memory context received wrong request: %+v", memory.search)
	}
	data := sol30Object(t, f.events.entries[0].data)
	if data["taskId"] != task.ID || data["sessionId"] != "owner" || data["usage"].(tokenmeter.Usage).TotalTokens != 9 {
		t.Fatalf("usage event lost task ownership: %v", data)
	}
}

func TestUnitSol95TaskToolLoopReportsAllowedAndDeniedActions(t *testing.T) {
	f := unitLoop(t)
	f.m.maxOutputTokens = 12
	request := coreTask.ExecutionRequest{Task: coreTask.Task{ID: "task-2", SessionID: "s", Title: "读取任务说明", ExecutorAgentID: "reviewer", Attempt: 2},
		MaxSteps: 4, MaxTokens: 14}
	executionContextEmpty(f, request.Task)
	var observed [][2]string
	calls := 0
	f.m.provider = loopProvider{func(_ context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
		calls++
		switch calls {
		case 1:
			if req.MaxTokens != 12 || len(req.Tools) == 0 {
				t.Fatalf("first task request lost tools or capped output: %+v", req)
			}
			return loopStream(llm.Event{Kind: llm.KindReasoning, ReasoningDelta: "planning"},
				llm.Event{Kind: llm.KindToolCall}, taskTool("catalog", "actions_describe", `{"name":"task.get"}`),
				taskTool("blocked", "delete_file", `{"path":"report.md"}`),
				llm.Event{Kind: llm.KindUsage, Usage: &llm.Usage{TotalTokens: 6}}), nil
		case 2:
			assistant := req.Messages[len(req.Messages)-3]
			allowed := req.Messages[len(req.Messages)-2]
			denied := req.Messages[len(req.Messages)-1]
			if req.MaxTokens != 8 || assistant.ReasoningContent != "planning" || len(assistant.ToolCalls) != 2 ||
				allowed.ToolCallID != "catalog" || denied.ToolCallID != "blocked" ||
				!strings.Contains(allowed.Content, `"name":"task.get"`) || !strings.Contains(denied.Content, "code=denied_tool") {
				t.Fatalf("second model request lost ordered tool history or budget: %+v", req)
			}
			return loopStream(loopDelta("已读目录\n保留源文件"),
				llm.Event{Kind: llm.KindUsage, Usage: &llm.Usage{TotalTokens: 7}}), nil
		default:
			t.Fatalf("unexpected model request %d", calls)
			return nil, nil
		}
	}}
	got, err := f.m.ExecuteTaskWithTrace(t.Context(), request, func(tool, msg string) {
		observed = append(observed, [2]string{tool, msg})
	})
	if err != nil || got.Report != "已读目录\n保留源文件" || got.Steps != 2 || got.Tokens != 13 ||
		!reflect.DeepEqual(got.Permissions, []coreTask.PermissionDenied{{Tool: "delete", Reason: "工具不在白名单"}}) ||
		!reflect.DeepEqual(observed, [][2]string{{"actions_describe", "工具 actions_describe 调用成功"}}) {
		t.Fatalf("task trace=%v result=%+v (%v)", observed, got, err)
	}
}

func TestUnitSol95TaskTokenAndStepBudgetsStoreOnlyCompletedWork(t *testing.T) {
	for _, tc := range []struct {
		label, message string
		usage, budget  int
		wantHistory    bool
	}{
		{"exact token budget with requested tool", "达到 token 预算", 4, 4, false},
		{"over token budget", "达到 token 预算", 5, 4, false},
		{"step cap with completed tool", "超出步数预算", 2, 4, true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := unitLoop(t)
			task := coreTask.Task{ID: "limited", SessionID: "s", Attempt: 2, Title: "读取任务说明"}
			f.emptyHistory(task.SessionID)
			checkpointQuery(f, task).WillReturnRows(sqlmock.NewRows([]string{"state_json"}).
				AddRow(`{"nextStep":3,"lastSource":8,"messages":[]}`))
			expectApprovalDispatch(f, task, approvalDispatchRows())
			receipt := expectExecutionCheckpoint(f, task)
			f.m.provider = loopProvider{func(_ context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
				return loopStream(taskTool("observed", "actions_describe", `{"name":"task.get"}`),
					llm.Event{Kind: llm.KindUsage, Usage: &llm.Usage{TotalTokens: int64(tc.usage)}}), nil
			}}
			out, err := f.m.ExecuteTask(t.Context(), coreTask.ExecutionRequest{Task: task, MaxSteps: 1, MaxTokens: tc.budget})
			if err != nil || !out.Budget || out.Paused || out.Steps != 1 || out.Tokens != tc.usage ||
				!strings.Contains(out.Summary, tc.message) || out.Report != out.Summary {
				t.Fatalf("budget result = %+v (%v)", out, err)
			}
			saved := decodeExecutionCheckpoint(t, receipt)
			if saved.NextStep != 4 || saved.LastSource != 8 {
				t.Fatalf("budget checkpoint lost prior attempt cursor: %+v", saved)
			}
			if tc.wantHistory {
				if len(saved.Messages) != 2 || saved.Messages[0].ToolCalls[0].ID != "observed" ||
					saved.Messages[1].Role != "tool" || saved.Messages[1].ToolCallID != "observed" ||
					!strings.Contains(saved.Messages[1].Content, `"name":"task.get"`) {
					t.Fatalf("budget failed to persist completed function pair: %+v", saved.Messages)
				}
			} else if len(saved.Messages) != 0 || !reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeUsageRecorded}) {
				t.Fatalf("unexecuted tool entered history or audit: %+v, events=%v", saved, f.events.kinds())
			}
		})
	}
}

func TestUnitSol95TaskApprovalCheckpointKeepsCompletedSiblingAndBindsAttempt(t *testing.T) {
	f := unitLoop(t)
	task := coreTask.Task{ID: "approval-job", SessionID: "owner", Attempt: 2, Title: "读取资料并运行工作流"}
	executionContextEmpty(f, task)
	approvedTool := coreaction.ToolName("workflow.start")
	const raw = `{"title":"Review"}`
	f.sql.ExpectQuery("SELECT 1 FROM approval_grants").
		WithArgs(task.SessionID, approvedTool, "args:"+raw, "args:"+raw, sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnError(sql.ErrNoRows)

	approvalID := &sol30GeneratedID{prefix: "appr-"}
	f.sql.ExpectBegin()
	f.record("UPDATE approvals SET status='superseded'", task.SessionID, task.ID, task.Attempt)
	f.record("INSERT INTO approvals", approvalID, approvedTool, raw, "pending", "R3", sandboxWorkspaceWrite,
		task.SessionID, sqlmock.AnyArg(), sqlmock.AnyArg(), "deny_and_pause", []byte(`{"taskId":"approval-job"}`), task.ID, task.Attempt)
	f.sql.ExpectCommit()
	checkpoint := expectExecutionCheckpoint(f, task)
	f.m.taskSvc = &sol30WorkflowPort{}
	f.m.provider = loopProvider{func(_ context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
		return loopStream(llm.Event{Kind: llm.KindReasoning, ReasoningDelta: "thought"},
			taskTool("done", "actions_describe", `{"name":"task.get"}`), taskTool("approval", approvedTool, raw),
			taskTool("future", "actions_describe", `{"name":"session.get"}`)), nil
	}}
	var actions []string
	out, err := f.m.ExecuteTaskWithTrace(t.Context(), coreTask.ExecutionRequest{Task: task}, func(name, text string) { actions = append(actions, name) })
	saved := decodeExecutionCheckpoint(t, checkpoint)
	if err != nil || !out.Paused || out.Budget || !strings.Contains(out.Report, approvalID.id) ||
		out.Steps != 1 || !reflect.DeepEqual(actions, []string{"actions_describe"}) ||
		saved.NextStep != 1 || len(saved.Messages) != 2 || len(saved.Messages[0].ToolCalls) != 1 ||
		saved.Messages[0].ToolCalls[0].ID != "done" || saved.Messages[0].ReasoningContent != "thought" ||
		saved.Messages[1].ToolCallID != "done" || len(f.events.entries) != 2 {
		t.Fatalf("paused task misplaced approved action or sibling history: out=%+v err=%v checkpoints=%+v actions=%v events=%v",
			out, err, saved, actions, f.events.kinds())
	}
	if f.m.taskSvc.(*sol30WorkflowPort).input.SessionID != "" {
		t.Fatal("waiting for approval still started the requested workflow")
	}
}

func TestUnitSol95TaskExecutorErrorAndEmptyReportBoundaries(t *testing.T) {
	providerOff := &Module{}
	if _, err := providerOff.ExecuteTask(t.Context(), coreTask.ExecutionRequest{}); err == nil || !strings.Contains(err.Error(), "LLM provider") {
		t.Fatalf("missing provider error = %v", err)
	}
	checkpointFault := errors.New("checkpoint unavailable")
	f := unitLoop(t)
	task := coreTask.Task{ID: "failed", SessionID: "s", Attempt: 2}
	f.emptyHistory(task.SessionID)
	checkpointQuery(f, task).WillReturnError(checkpointFault)
	f.m.provider = loopProvider{func(context.Context, llm.ChatRequest) (<-chan llm.Event, error) {
		t.Fatal("unreadable checkpoint started another model request")
		return nil, nil
	}}
	if _, err := f.m.ExecuteTask(t.Context(), coreTask.ExecutionRequest{Task: task}); !errors.Is(err, checkpointFault) {
		t.Fatalf("checkpoint error = %v", err)
	}

	fault := errors.New("model offline")
	for _, label := range []string{"stream initialization", "stream event", "context canceled", "empty model response", "generation validation"} {
		t.Run(label, func(t *testing.T) {
			f := unitLoop(t)
			task := coreTask.Task{SessionID: "s", Title: "生成PDF"}
			executionContextEmpty(f, task)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f.m.perms.set("s", permissionSettings{Sandbox: sandboxReadOnly, Approval: approvalAsk})
			f.m.provider = loopProvider{func(_ context.Context, _ llm.ChatRequest) (<-chan llm.Event, error) {
				switch label {
				case "stream initialization":
					return nil, fault
				case "stream event":
					return loopStream(llm.Event{Kind: llm.KindError, Err: fault}), nil
				case "context canceled":
					cancel()
					return loopStream(loopDelta("not delivered")), nil
				case "generation validation":
					return loopStream(taskTool("pdf", "make_pdf", `{"markdown":"# Summary"}`)), nil
				default:
					return loopStream(llm.Event{Kind: llm.KindUsage}), nil
				}
			}}
			result, err := f.m.ExecuteTask(ctx, coreTask.ExecutionRequest{Task: task})
			switch label {
			case "context canceled":
				if !errors.Is(err, context.Canceled) || result.Report != "" || result.Steps != 0 {
					t.Fatalf("canceled result = %+v (%v)", result, err)
				}
			case "empty model response":
				if err != nil || result.Steps != 1 || !strings.Contains(result.Report, "没有生成文字汇报") || result.Summary != result.Report {
					t.Fatalf("empty result = %+v (%v)", result, err)
				}
			case "generation validation":
				if err == nil || !strings.Contains(err.Error(), "文件生成失败") || result.Report != "" ||
					!reflect.DeepEqual(result.Permissions, []coreTask.PermissionDenied{{Tool: "make_pdf", Reason: "沙盒拒绝访问"}}) {
					t.Fatalf("file-generation refusal = %+v (%v)", result, err)
				}
			default:
				if !errors.Is(err, fault) || result.Steps != 0 || result.Report != "" {
					t.Fatalf("upstream model error was returned as success: %+v (%v)", result, err)
				}
			}
		})
	}
}

func TestUnitSol95TaskResumeClaimsReadyApprovalAndReplaysReceipts(t *testing.T) {
	f := unitLoop(t)
	task := coreTask.Task{ID: "continuation", SessionID: "s", Attempt: 2, Title: "读取项目说明"}
	f.emptyHistory("s")
	const completedTool = "actions_describe"
	history := taskExecutionCheckpoint{NextStep: 5, LastSource: 3, Messages: []llm.Message{
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "old", Type: "function", Function: llm.FunctionCall{Name: completedTool, Arguments: "{}"}}}},
		{Role: "tool", ToolCallID: "old", Content: "already answered"},
	}}
	checkpointQuery(f, task).WillReturnRows(sqlmock.NewRows([]string{"state_json"}).AddRow(sol30JSON(t, history)))
	tool := coreaction.ToolName("session.get")
	const raw = `{"id":"s"}`
	expectApprovalDispatch(f, task, approvalDispatchRows().
		AddRow("old", completedTool, "{}", sandboxWorkspaceWrite, "approved", "already answered", "done", "task_confirmation").
		AddRow("denied", tool, raw, sandboxWorkspaceWrite, "denied", "unsafe value", "done", "user").
		AddRow("ready", tool, raw, sandboxWorkspaceWrite, "approved", "", "ready", "user"))
	f.write("UPDATE approvals SET dispatch_state='executing'", "ready")
	sess := coreSession.Session{ID: "s", Title: "Review"}
	f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{sess}}
	approvedResult := sol30JSON(t, sess)
	f.write("UPDATE approvals SET result=", approvedResult, "ready")
	f.write("INSERT OR IGNORE INTO messages", "msg-report-ready", "s", RoleAgent,
		approvalReportText(Approval{Tool: tool}, "approved", approvedResult), sqlmock.AnyArg(), StatusDone, tool, "ready", CategoryProgress)
	f.m.provider = loopProvider{func(_ context.Context, req llm.ChatRequest) (<-chan llm.Event, error) {
		if len(req.Messages) != 9 {
			t.Fatalf("approval history was duplicated or omitted: %+v", req.Messages)
		}
		if req.Messages[4].Content != "already answered" || req.Messages[6].Content != "denied by user" ||
			req.Messages[6].ToolCallID != "denied" || req.Messages[8].ToolCallID != "ready" ||
			req.Messages[8].Content != approvedResult {
			t.Fatalf("resumed model got wrong receipt payload: %+v", req.Messages)
		}
		return loopStream(loopDelta("结果已汇总。")), nil
	}}
	var actions []string
	result, err := f.m.ExecuteTaskWithTrace(t.Context(), coreTask.ExecutionRequest{Task: task}, func(name, text string) { actions = append(actions, name) })
	if err != nil || result.Report != "结果已汇总。" || result.Paused || !reflect.DeepEqual(actions, []string{tool}) {
		t.Fatalf("resume result=%+v (%v); calls %v", result, err, actions)
	}
}

func TestUnitSol95TaskApprovalConcurrentOrUnknownDispatchNeverRunsTool(t *testing.T) {
	for _, tc := range []struct{ state, reason string }{
		{"executing", "尚未确认"},
		{"ready", "另一个执行器领取"},
		{"query error", "unavailable"},
		{"row error", "short scan"},
	} {
		t.Run(tc.state, func(t *testing.T) {
			f := unitLoop(t)
			task := coreTask.Task{ID: "work", SessionID: "s", Attempt: 2}
			if tc.state == "query error" {
				f.sql.ExpectQuery("SELECT id,tool,args,sandbox,status,result,dispatch_state,decided_by FROM approvals").
					WithArgs("s", "work", 2).WillReturnError(errors.New("approval unavailable"))
			} else if tc.state == "row error" {
				rows := approvalDispatchRows().AddRow("a", "read", "{}", sandboxReadOnly, "approved", "", "ready", "task_confirmation").
					RowError(0, errors.New("short scan"))
				expectApprovalDispatch(f, task, rows)
			} else {
				rows := approvalDispatchRows().AddRow("a", "read", "{}", sandboxReadOnly, "approved", "", tc.state, "task_confirmation")
				expectApprovalDispatch(f, task, rows)
			}
			if tc.state == "ready" {
				f.sql.ExpectBegin()
				f.sql.ExpectExec(regexp.QuoteMeta("UPDATE approvals SET dispatch_state='executing'")).WithArgs("a").
					WillReturnResult(sqlmock.NewResult(0, 0))
				f.sql.ExpectRollback()
			}
			history, err := f.m.resumeTaskTools(t.Context(), task, func(string, string) {
				t.Fatal("approval without exclusive claim dispatched")
			})
			if err == nil || !strings.Contains(err.Error(), tc.reason) || history != nil || len(f.events.entries) != 0 {
				t.Fatalf("unclaimed approval appeared successful: history=%v err=%v events=%v", history, err, f.events.kinds())
			}
		})
	}
}
