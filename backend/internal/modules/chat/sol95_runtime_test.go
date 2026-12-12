package chat

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	coreTask "simo/internal/core/task"
)

func unitRuntimeAt(t *testing.T) loopFixture {
	t.Helper()
	f := unitLoop(t)
	f.m.runtimeCfg.FakeNowMs = 20000
	return f
}

func runtimeCheckpointRow(f loopFixture, scope, id, reason string, at int64) {
	f.sql.ExpectQuery("SELECT id, at, reason FROM runtime_checkpoints").WithArgs(scope, id).
		WillReturnRows(sqlmock.NewRows([]string{"id", "at", "reason"}).AddRow("point-1", at, reason))
}

func TestUnitSol95RuntimeHTTPConfigurationAndStatus(t *testing.T) {
	f := unitRuntimeAt(t)
	f.m.debug = true
	f.m.runtimeCfg = runtimeConfig{}
	if cfg := f.m.runtimeConfigSnapshot(); cfg != defaultRuntimeConfig {
		t.Fatalf("zero config lost built-in defaults: %+v", cfg)
	}
	path := "/api/debug/runtime/config"
	up := `{"stallWarnMs":250,"stallPauseMs":700,"workflowTokenBudget":900,"approvalTtlMs":1000,"fakeNowMs":20000}`
	if remote := sol30Request(t, f.m, "POST", path, up, "", 403); remote["code"] != "forbidden" {
		t.Fatalf("remote config access = %v", remote)
	}
	if err := sol30Request(t, f.m, "POST", path, "{", sol30Loopback, 400); err["code"] != "bad_request" {
		t.Fatalf("malformed local config = %v", err)
	}
	resp := sol30Request(t, f.m, "POST", path, up, sol30Loopback, 200)
	cfg := sol30Object(t, resp["config"])
	if cfg["stallWarnMs"] != float64(250) || cfg["stallPauseMs"] != float64(700) ||
		cfg["approvalTtlMs"] != float64(1000) || cfg["workflowTokenBudget"] != float64(900) ||
		cfg["fakeNowMs"] != float64(20000) || f.m.runtimeApprovalTTL() != time.Second {
		t.Fatalf("runtime did not apply valid config: %v", cfg)
	}
	bad := `{"stallWarnMs":0,"stallPauseMs":-1,"workflowTokenBudget":0,"approvalTtlMs":-1,"fakeNowMs":0}`
	unchanged := sol30Request(t, f.m, "POST", path, bad, sol30Loopback, 200)
	if !reflect.DeepEqual(cfg, unchanged["config"]) {
		t.Fatalf("nonpositive values changed runtime: %v", unchanged)
	}

	home := t.TempDir()
	t.Setenv("SIMO_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "simo.db"), []byte("size only"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.m.taskSvc = &sol30Tasks{}
	f.sql.ExpectQuery("SELECT COUNT.*FROM tasks WHERE status IN").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3)).RowsWillBeClosed()
	status := sol30Request(t, f.m, "GET", "/api/runtime/status", "", "", 200)
	if status["at"] != float64(20000) || status["activeTasks"] != float64(3) ||
		status["dbBytes"] != float64(len("size only")) || sol30Object(t, status["budget"])["workflowTokenBudget"] != float64(900) {
		t.Fatalf("runtime status did not expose count, size and snapshot time: %v", status)
	}

	before := f.m.runtimeConfigSnapshot()
	update := sol30Request(t, f.m, "POST", "/api/actions/config.set", `{"workflowTokenBudget":1200,"approvalTtlMs":5000}`, "", 200)
	if sol30Object(t, update["data"])["ok"] != true || f.m.runtimeApprovalTTL() != 5*time.Second {
		t.Fatalf("config action did not update approval TTL: %v, config=%+v", update, f.m.runtimeConfigSnapshot())
	}
	actionGet := sol30Request(t, f.m, "POST", "/api/actions/config.get", "", "", 200)
	actionConfig := sol30Object(t, actionGet["data"])
	if actionConfig["stallWarnMs"] != float64(before.StallWarnMs) || actionConfig["workflowTokenBudget"] != float64(1200) {
		t.Fatalf("config action ignored projected defaults: %v", actionConfig)
	}
	f.sql.ExpectQuery("SELECT COUNT.*FROM tasks WHERE status IN").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3)).RowsWillBeClosed()
	now := sol30Object(t, sol30Request(t, f.m, "POST", "/api/actions/system.runtime", "", "", 200)["data"])
	if sol30Object(t, now["budget"])["workflowTokenBudget"] != float64(1200) {
		t.Fatalf("runtime action disagreed with configuration: %v", now)
	}
}

func TestUnitSol95TaskRuntimeProjectsProgressAndRecovery(t *testing.T) {
	f := unitRuntimeAt(t)
	if absent := sol30Request(t, f.m, "GET", "/api/tasks/not-found/runtime", "", "", 404); absent["code"] != "not_found" {
		t.Fatalf("disabled task source response = %v", absent)
	}
	p := &sol30Tasks{}
	f.m.taskSvc = p
	if absent := sol30Request(t, f.m, "GET", "/api/tasks/not-found/runtime", "", "", 404); absent["runtime"] != nil {
		t.Fatalf("unknown task yielded metadata: %v", absent)
	}
	steps := []coreTask.Step{
		{ID: "first", PhaseID: "phase-1", Title: "获取输入", Status: "done"},
		{ID: "current", PhaseID: "phase-1", Title: "核对报价", Status: "running"},
		{ID: "last", PhaseID: "phase-2", Title: "提交结果", Status: "pending"},
	}
	task := coreTask.Task{ID: "t", SessionID: "owner", Status: coreTask.StatusRunning, Attempt: 3,
		Progress: 65, Steps: steps, CreatedAt: 1000, UpdatedAt: 17000}
	p.rows = []coreTask.Task{task}
	runtimeCheckpointRow(f, "task", "t", "stall_paused", 18100)
	out := sol30Object(t, sol30Request(t, f.m, "GET", "/api/tasks/t/runtime", "", "", 200)["runtime"])
	current := sol30Object(t, out["step"])
	if out["id"] != "t" || out["sessionId"] != "owner" || out["attempt"] != float64(3) || out["progress"] != float64(65) ||
		out["stepIndex"] != float64(2) || out["totalSteps"] != float64(3) || current["id"] != "current" ||
		out["nextAction"] != "执行步骤：核对报价" || out["resumePoint"] != "current" ||
		out["lastHeartbeatAt"] != float64(18100) || out["lastCheckpointAt"] != float64(18100) ||
		out["stallState"] != "stall_paused" || len(out["stepsSummary"].([]any)) != 3 {
		t.Fatalf("task runtime has stale progress or checkpoint: %v", out)
	}

	for _, tc := range []struct {
		state, action, resume string
		step                  bool
	}{
		{coreTask.StatusRunning, "继续执行当前任务", "next_step", false},
		{coreTask.StatusQueued, "排队等待执行", "queued", true},
		{coreTask.StatusDone, "已完成", "closed", true},
		{coreTask.StatusFailed, "执行失败，可重试", "closed", true},
		{coreTask.StatusCancelled, "已取消", "next_step", false},
		{coreTask.StatusInterrupted, "已中断，可恢复", "next_step", false},
	} {
		t.Run(tc.state, func(t *testing.T) {
			task := coreTask.Task{Status: tc.state, UpdatedAt: 17000}
			if tc.step {
				task.Steps = []coreTask.Step{{ID: "closed", Status: "failed"}}
				if tc.state == coreTask.StatusDone {
					task.Steps[0].Status = "done"
				}
				if tc.state == coreTask.StatusQueued {
					task.Steps = append(task.Steps, coreTask.Step{ID: "queued", Status: "pending"})
				}
			}
			r := buildTaskRuntime(task, map[string]any{"at": int64(15000), "reason": "progress"}, 20000)
			if r["nextAction"] != tc.action || r["resumePoint"] != tc.resume ||
				(r["step"] != nil) != tc.step || r["lastHeartbeatAt"] != int64(17000) || r["stallState"] != "" {
				t.Fatalf("state %s selected unexpected task action: %v", tc.state, r)
			}
		})
	}
}

func TestUnitSol95WorkflowRuntimeHandlesPausedDoneAndEmptyProgress(t *testing.T) {
	f := unitRuntimeAt(t)
	if missing := sol30Request(t, f.m, "GET", "/api/workflows/wf/runtime", "", "", 404); missing["code"] != "not_found" {
		t.Fatalf("workflow disabled = %v", missing)
	}
	p := &sol30WorkflowControls{known: coreTask.Workflow{ID: "wf", SessionID: "owner", CreatedAt: 10000}}
	f.m.taskSvc = p
	if missing := sol30Request(t, f.m, "GET", "/api/workflows/wrong/runtime", "", "", 404); missing["code"] != "not_found" {
		t.Fatalf("unknown workflow = %v", missing)
	}
	for _, tc := range []struct {
		state, next, eta string
		tasks            []coreTask.Task
		done, percent    int
		stalled          bool
	}{
		{"paused", "", "", []coreTask.Task{{Status: "done"}, {Status: "running"}}, 1, 50, true},
		{"done", "已完成", "未知", []coreTask.Task{{Status: "done"}}, 1, 100, false},
		{"partial", "", "", []coreTask.Task{{Status: "done"}, {Status: "failed"}}, 1, 50, false},
		{"running", "等待下一任务", "未知", nil, 0, 0, false},
		{"running", "推进剩余任务", "约 2 分钟", []coreTask.Task{{Status: "done"}, {Status: "running"}}, 1, 50, false},
	} {
		t.Run(tc.state, func(t *testing.T) {
			p.known.Status, p.known.Tasks = tc.state, tc.tasks
			f.sql.ExpectQuery("SELECT id, at, reason FROM runtime_checkpoints").WithArgs("workflow", "wf").WillReturnError(sql.ErrNoRows)
			out := sol30Object(t, sol30Request(t, f.m, "GET", "/api/workflows/wf/runtime", "", "", 200)["runtime"])
			progress := sol30Object(t, out["progress"])
			if out["status"] != tc.state || (tc.next != "" && out["nextAction"] != tc.next) || (tc.eta != "" && out["etaHint"] != tc.eta) ||
				out["elapsedMs"] != float64(10000) || out["stall"] != tc.stalled ||
				out["lastCheckpointAt"] != float64(0) || progress["done"] != float64(tc.done) ||
				progress["total"] != float64(len(tc.tasks)) || progress["percent"] != float64(tc.percent) {
				t.Fatalf("workflow runtime lost current projection: %v", out)
			}
		})
	}
}

func TestUnitSol95RuntimeDebugProjectsOwnedRecoveryHistory(t *testing.T) {
	f := unitRuntimeAt(t)
	f.m.debug = true
	path := "/api/debug/runtime?sessionId=%20owner%20"
	if remote := sol30Request(t, f.m, "GET", path, "", "", 403); remote["toolEffects"] != nil {
		t.Fatalf("remote debug received effects: %v", remote)
	}
	f.sql.ExpectQuery("FROM tool_effects").WithArgs("owner").
		WillReturnRows(sqlmock.NewRows([]string{"key", "session", "task", "attempt", "tool", "result_ref", "status", "created_at"}).
			AddRow("effect-a", "owner", "task-1", 2, "write", "artifact-1", "committed", 19000).
			AddRow("effect-b", "owner", "task-2", 1, "edit", "", "pending", 18000)).RowsWillBeClosed()
	f.sql.ExpectQuery("FROM runtime_checkpoints WHERE").WithArgs("owner", "owner", "owner").
		WillReturnRows(sqlmock.NewRows([]string{"id", "scope", "ref", "attempt", "at", "reason"}).
			AddRow("checkpoint", "task", "task-1", 2, 15000, "dispatch")).RowsWillBeClosed()
	f.sql.ExpectQuery("FROM recovery_actions WHERE").WithArgs("owner", "owner", "owner").
		WillReturnRows(sqlmock.NewRows([]string{"id", "scope", "ref", "action", "at"}).
			AddRow("recovery", "task", "task-1", "completed", 14000)).RowsWillBeClosed()
	f.sql.ExpectQuery("FROM report_log WHERE").WithArgs("owner").
		WillReturnRows(sqlmock.NewRows([]string{"report_key", "workflow_id", "task_id", "kind", "message_id", "at"}).
			AddRow("report", "workflow", "task-1", "task_done", "message-1", 13000)).RowsWillBeClosed()
	result := sol30Request(t, f.m, "GET", path, "", sol30Loopback, 200)
	effects := result["toolEffects"].([]any)
	if result["sessionId"] != "owner" || len(effects) != 2 || sol30Object(t, effects[0])["idempotent"] != true ||
		sol30Object(t, effects[1])["idempotent"] != false ||
		sol30Object(t, result["checkpoints"].([]any)[0])["reason"] != "dispatch" ||
		sol30Object(t, result["recoveries"].([]any)[0])["id"] != "recovery" ||
		sol30Object(t, result["reportLog"].([]any)[0])["messageId"] != "message-1" {
		t.Fatalf("debug overview dropped scoped runtime history: %v", result)
	}
	for _, query := range []string{"FROM tool_effects", "FROM runtime_checkpoints WHERE", "FROM recovery_actions WHERE", "FROM report_log WHERE"} {
		f.sql.ExpectQuery(query).WillReturnError(errors.New("unavailable"))
	}
	empty := sol30Request(t, f.m, "GET", "/api/debug/runtime", "", sol30Loopback, 200)
	for _, key := range []string{"toolEffects", "checkpoints", "recoveries", "reportLog"} {
		if !reflect.DeepEqual(empty[key], []any{}) {
			t.Fatalf("unavailable runtime history fabricated %s: %v", key, empty)
		}
	}
	if empty["recoveryStatus"] != "unavailable" || empty["recoveryError"] != "恢复记录暂不可用" {
		t.Fatalf("failed recovery read was reported as a completed reconciliation: %v", empty)
	}
}

func TestUnitSol95RuntimeExpiryEmitsOnlyAfterSuccessfulStatusWrite(t *testing.T) {
	f := unitRuntimeAt(t)
	now := f.m.runtimeNow().UnixMilli()
	f.sql.ExpectQuery("SELECT id, session_id FROM approvals").WithArgs(now).
		WillReturnRows(sqlmock.NewRows([]string{"id", "session"}).
			AddRow("expire", "owner").AddRow(nil, "bad row").AddRow("user-resolved", "other").
			AddRow("commit-fails", "other").AddRow("write-fails", "other")).
		RowsWillBeClosed()
	f.write("SET status = 'expired'", now, "expire", now)
	f.write("INSERT INTO recovery_actions", sqlmock.AnyArg(), now, "session", "owner", "superseded_approval",
		`{"approvalId":"expire","reason":"approval timeout"}`)
	f.sql.ExpectBegin()
	f.sql.ExpectExec("SET status = 'expired'").WithArgs(now, "user-resolved", now).
		WillReturnResult(sqlmock.NewResult(0, 0))
	f.sql.ExpectCommit()
	f.sql.ExpectBegin()
	f.sql.ExpectExec("SET status = 'expired'").WithArgs(now, "commit-fails", now).
		WillReturnResult(sqlmock.NewResult(0, 1))
	f.sql.ExpectCommit().WillReturnError(errors.New("commit failed"))
	f.writeError("SET status = 'expired'")
	f.m.expireApprovals(t.Context())
	if len(f.events.entries) != 1 || f.events.entries[0].typ != "approval.expired" {
		t.Fatalf("expiry failed to preserve durable notification boundary: %v", f.events.kinds())
	}
	expired := sol30Object(t, f.events.entries[0].data)
	if expired["id"] != "expire" || expired["sessionId"] != "owner" || expired["decidedBy"] != "timeout" {
		t.Fatalf("wrong expired item report: %v", expired)
	}
	f.sql.ExpectQuery("SELECT id, session_id FROM approvals").WithArgs(now).WillReturnError(errors.New("unavailable"))
	f.m.expireApprovals(t.Context())
	if len(f.events.entries) != 1 {
		t.Fatalf("unavailable expiry query emitted events: %v", f.events.kinds())
	}
}

type runtimeWorkflowPort struct {
	sol30WorkflowPort
	paused      []string
	marked      [][2]string
	taskCreates []coreTask.NewTask
	taskErr     error
}

func (p *runtimeWorkflowPort) PauseWorkflow(_ context.Context, id string) (coreTask.Workflow, error) {
	p.paused = append(p.paused, id)
	return coreTask.Workflow{ID: id, Status: "paused"}, nil
}

func (p *runtimeWorkflowPort) MarkWorkflowPartial(_ context.Context, id, reason string) (coreTask.Workflow, error) {
	p.marked = append(p.marked, [2]string{id, reason})
	return coreTask.Workflow{ID: id, Status: "partial"}, nil
}

func (p *runtimeWorkflowPort) Create(_ context.Context, task coreTask.NewTask) (coreTask.Task, error) {
	p.taskCreates = append(p.taskCreates, task)
	return coreTask.Task{ID: "mock-task", SessionID: task.SessionID, Title: task.Title}, p.taskErr
}

func TestUnitSol95WorkflowAdmissionRecordsPartialAndStallRecovery(t *testing.T) {
	for _, tc := range []struct {
		text, checkpoint, state, reason, recovery, detail, report, note string
	}{
		{"mock:stall", "stall", "paused", "stall", "stall_paused", "no durable progress", "stall", "暂停工作流"},
		{"mock:budget-burn", "breaker", "partial", "workflow token budget", "marked_partial", "budget", "final_summary", "部分完成"},
	} {
		t.Run(tc.text, func(t *testing.T) {
			f := unitRuntimeAt(t)
			port := &runtimeWorkflowPort{}
			f.m.taskSvc = port
			now := int64(20000)
			state := sol30JSON(t, map[string]any{"workflowId": "wf-1", "status": tc.state, "reason": tc.reason})
			f.write("INSERT INTO runtime_checkpoints", &sol30GeneratedID{prefix: "ckpt-"}, "workflow", "wf-1", 1, now,
				state, tc.checkpoint, now)
			f.write("INSERT INTO recovery_actions", sqlmock.AnyArg(), now, "workflow", "wf-1", tc.recovery,
				sol30JSON(t, map[string]any{"reason": tc.detail}))
			f.write("INSERT OR IGNORE INTO report_log", "wf-1::"+tc.report+":20", "owner", "wf-1", "", tc.report, "", now)
			note := f.m.tryCreateWorkflow(t.Context(), "owner", tc.text)
			if !strings.Contains(note, tc.note) || port.input.SessionID != "owner" || len(port.input.Tasks) != 3 ||
				!reflect.DeepEqual(port.input.Tasks[2].DependsOn, []string{"collect", "draft"}) {
				t.Fatalf("workflow admission changed plan and user next steps: %q, %+v", note, port.input)
			}
			if tc.state == "paused" {
				if !reflect.DeepEqual(port.paused, []string{"wf-1"}) || len(port.marked) != 0 {
					t.Fatalf("stall did not pause this workflow: %v, %v", port.paused, port.marked)
				}
			} else if len(port.paused) != 0 || len(port.marked) != 1 || port.marked[0][0] != "wf-1" ||
				!strings.Contains(port.marked[0][1], "预算不足") {
				t.Fatalf("partial closure not scoped to admitted workflow: %v, %v", port.paused, port.marked)
			}
		})
	}
	f := unitRuntimeAt(t)
	port := &runtimeWorkflowPort{}
	f.m.taskSvc = port
	message := f.m.tryCreateWorkflow(t.Context(), "owner", "mock:workflow-2")
	if !strings.Contains(message, "2 个任务") || len(port.input.Tasks) != 2 ||
		!reflect.DeepEqual(port.input.Tasks[1].DependsOn, []string{"collect"}) {
		t.Fatalf("two step workflow projection = %q, input=%+v", message, port.input)
	}
	port.err = errors.New("unavailable")
	if note := f.m.tryCreateWorkflow(t.Context(), "owner", "mock:workflow-fail"); note != "" || !strings.Contains(port.input.Tasks[1].Title, "mock:fail") {
		t.Fatalf("workflow resource failure returned a success note: %q", note)
	}
	if note := f.m.tryCreateWorkflow(t.Context(), "owner", "Quoted evidence is reconciled."); note != "" {
		t.Fatalf("ordinary chat advertised a workflow: %q", note)
	}
}

func TestUnitSol95RuntimeTracksMockEffectsWithStableReceipt(t *testing.T) {
	f := unitRuntimeAt(t)
	f.m.recordMockEffectDup(t.Context(), "owner")
	port := &runtimeWorkflowPort{}
	f.m.taskSvc = port
	now := int64(20000)
	f.write("INSERT OR IGNORE INTO tool_effects", "effect-owner-dup", "owner", "mock-task", "mock-task", now)
	f.write("INSERT INTO runtime_checkpoints", &sol30GeneratedID{prefix: "ckpt-"}, "task", "mock-task", 1, now,
		`{"resumePoint":"next_step","taskId":"mock-task"}`, "dispatch", now)
	f.m.recordMockEffectDup(t.Context(), "owner")
	if len(port.taskCreates) != 1 || port.taskCreates[0].SessionID != "owner" || port.taskCreates[0].Kind != "mock" {
		t.Fatalf("effect fixture not tracked by its own task: %+v", port.taskCreates)
	}
	port.taskErr = sql.ErrConnDone
	f.m.recordMockEffectDup(t.Context(), "owner")
}
