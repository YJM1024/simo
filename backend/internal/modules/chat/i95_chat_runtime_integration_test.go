package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"simo/internal/core/action"
	"simo/internal/core/eventlog"
	"simo/internal/core/store"
	coretask "simo/internal/core/task"
	"simo/internal/modules/sessions"
	"simo/internal/modules/tasks"
	"simo/internal/platform/llm"
	"simo/internal/platform/sqlite"
)

func TestIntegrationI95RuntimeWorkflowTasksAndSessionDiagnosticsAgreeWithStorage(t *testing.T) {
	m, mux := generationSite(t)
	t.Setenv("SIMO_HOME", filepath.Dir(m.store.(*store.Store).Path()))
	owner := i95ChatSession(t, mux, "main", "Runtime owner")
	other := i95ChatSession(t, mux, "main", "Separate runtime")
	m.debug = true
	diag := http.NewServeMux()
	m.Register(diag)
	ctx := t.Context()
	service := m.workflowService()
	workflow, err := service.CreateWorkflow(ctx, coretask.NewWorkflow{SessionID: owner, Title: "Review with results",
		Tasks: []coretask.NewWorkflowTask{{Key: "check", Title: "Check pages"}, {Key: "share", Title: "Share conclusions", DependsOn: []string{"check"}}}})
	if err != nil || len(workflow.Tasks) != 2 {
		t.Fatalf("workflow fixture: %v (%v)", workflow, err)
	}
	doneTask, remaining := workflow.Tasks[0], workflow.Tasks[1]
	separate, err := m.taskSvc.Create(ctx, coretask.NewTask{SessionID: other, Title: "Confidential other review"})
	if err != nil {
		t.Fatal(err)
	}
	tracked, err := m.taskSvc.Create(ctx, coretask.NewTask{SessionID: owner, Title: "Watch the active step"})
	if err != nil {
		t.Fatal(err)
	}
	// Fixtures represent states previously committed by the task executor.
	// Readbacks use the actual tasks service and chat runtime routes.
	state := func(id, status, steps string, progress int) {
		t.Helper()
		if err := m.store.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "UPDATE tasks SET status=?,steps=?,progress=? WHERE id=?", status, steps, progress, id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	const done = `[{"id":"check","phaseId":"review","title":"Check input","status":"done"}]`
	const pending = `[{"id":"draft","phaseId":"review","title":"Draft note","status":"done"},{"id":"share","phaseId":"review","title":"Share note","status":"pending"}]`
	const running = `[{"id":"draft","phaseId":"review","title":"Draft note","status":"done"},{"id":"share","phaseId":"review","title":"Share note","status":"running"}]`
	state(doneTask.ID, "done", done, 100)
	state(remaining.ID, "running", running, 50)
	state(separate.ID, "queued", pending, 0)
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET budget_json=? WHERE id=?`,
			`{"maxTokens":30000,"usedTokens":225}`, doneTask.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET budget_json=? WHERE id=?`,
			`{"maxTokens":30000,"usedTokens":150}`, remaining.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE tasks SET budget_json=? WHERE id=?`,
			`{"maxTokens":900,"usedTokens":275,"maxSteps":8,"usedSteps":3}`, tracked.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	now := workflow.CreatedAt + 30000
	patched := sol30Object(t, fiveHTTP(t, diag, "POST", "/api/debug/runtime/config", map[string]any{
		"fakeNowMs": now, "workflowTokenBudget": 30000, "approvalTtlMs": 90000, "stallWarnMs": 2000, "stallPauseMs": 4500,
	}, 200)["config"])
	if patched["fakeNowMs"] != float64(now) || patched["stallWarnMs"] != float64(2000) || patched["stallPauseMs"] != float64(4500) {
		t.Fatal(patched)
	}
	for _, req := range []struct {
		path, body string
		method     string
	}{
		{"/api/debug/runtime/config", "{}", "POST"}, {"/api/debug/runtime?sessionId=" + owner, "", "GET"},
		{"/api/debug/last-llm-request", "", "GET"}, {"/api/debug/goroutines", "", "GET"},
	} {
		i95ChatRaw(t, diag, req.method, req.path, strings.NewReader(req.body), false, 403)
	}
	i95ChatRaw(t, diag, "POST", "/api/debug/runtime/config", strings.NewReader("{"), true, 400)
	unchanged := sol30Object(t, fiveHTTP(t, diag, "POST", "/api/debug/runtime/config", map[string]any{"stallWarnMs": 0, "workflowTokenBudget": 0}, 200)["config"])
	if unchanged["workflowTokenBudget"] != float64(30000) || unchanged["stallWarnMs"] != float64(2000) {
		t.Fatal(unchanged)
	}
	i95ChatObjectAction(t, mux, "config.set", map[string]any{"workflowTokenBudget": 35000, "approvalTtlMs": 95000})
	conf := i95ChatObjectAction(t, mux, "config.get", nil)
	snapshot := fiveHTTP(t, mux, "GET", "/api/runtime/status", nil, 200)
	if conf["workflowTokenBudget"] != float64(35000) || conf["approvalTtlMs"] != float64(95000) ||
		snapshot["at"] != float64(now) || snapshot["dbBytes"].(float64) <= 0 || snapshot["activeTasks"].(float64) < 2 {
		t.Fatalf("runtime metadata and actual storage disagree: %v %v", conf, snapshot)
	}
	actionRuntime := i95ChatObjectAction(t, mux, "system.runtime", nil)
	if sol30Object(t, actionRuntime["budget"])["workflowTokenBudget"] != float64(35000) {
		t.Fatal(actionRuntime)
	}
	if ready := i95ChatObjectAction(t, mux, "system.health", nil); ready["ready"] != true || ready["db"] != "ok" {
		t.Fatal(ready)
	}
	if version := i95ChatObjectAction(t, mux, "system.version", nil); version["version"] == "" || version["name"] != "simo" {
		t.Fatal(version)
	}
	debugRequest := fiveHTTP(t, diag, "GET", "/api/debug/last-llm-request", nil, 200)
	if _, exists := debugRequest["request"]; !exists || debugRequest["request"] != nil {
		t.Fatal(debugRequest)
	}
	raw := httptest.NewRequestWithContext(ctx, "GET", "/api/debug/goroutines", nil)
	raw.RemoteAddr = "127.0.0.1:50000"
	stack := httptest.NewRecorder()
	diag.ServeHTTP(stack, raw)
	if stack.Code != 200 || !strings.Contains(stack.Body.String(), "goroutine ") || !strings.HasPrefix(stack.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("goroutine diagnostic did not return its local text representation: %d", stack.Code)
	}

	workflowPath := "/api/workflows/" + workflow.ID + "/runtime"
	taskPath := "/api/tasks/" + tracked.ID + "/runtime"
	read := func(path string) map[string]any {
		t.Helper()
		return sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, 200)["runtime"])
	}
	fiveHTTP(t, mux, "GET", "/api/workflows/missing-review/runtime", nil, 404)
	fiveHTTP(t, mux, "GET", "/api/tasks/missing-review/runtime", nil, 404)
	before := read(workflowPath)
	progress := sol30Object(t, before["progress"])
	if before["status"] != "running" || before["etaHint"] != "约 2 分钟" || before["elapsedMs"] != float64(30000) ||
		progress["done"] != float64(1) || progress["total"] != float64(2) || progress["percent"] != float64(50) {
		t.Fatal(before)
	}
	if _, err := service.PauseWorkflow(ctx, workflow.ID); err != nil {
		t.Fatal(err)
	}
	if paused := read(workflowPath); paused["stall"] != true || paused["stallState"] != "paused" {
		t.Fatal(paused)
	}
	if _, err := service.ResumeWorkflow(ctx, workflow.ID); err != nil {
		t.Fatal(err)
	}
	const reason = "审阅时限已用完"
	if _, err := service.MarkWorkflowPartial(ctx, workflow.ID, reason); err != nil {
		t.Fatal(err)
	}
	partial := read(workflowPath)
	if partial["status"] != "partial" || partial["nextAction"] != "部分完成："+reason || partial["etaHint"] != "" {
		t.Fatal(partial)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE id=? AND status='partial'", 1, workflow.ID)
	state(tracked.ID, "running", running, 50)
	m.insertRuntimeCheckpoint(ctx, "task", tracked.ID, 1, "stall_warning", map[string]any{"resumePoint": "share"})
	m.insertRuntimeCheckpoint(ctx, "workflow", workflow.ID, 1, "published-progress", map[string]any{"done": 1})
	m.insertRuntimeCheckpoint(ctx, "session", other, 1, "separate-check", nil)
	m.insertRecoveryAction(ctx, "task", tracked.ID, "continue_after_pause", map[string]any{"reason": "fixture"})
	m.insertReportLog(ctx, owner, workflow.ID, remaining.ID, "progress", "fixture-message")
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO tool_effects(effect_key,session_id,task_id,attempt,tool,result_ref,status,created_at)
			VALUES ('owned-effect',?,?,1,'write','owned-ref','committed',?),('separate-effect',?,?,1,'write','separate-ref','queued',?)`,
			owner, tracked.ID, now, other, separate.ID, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	active := read(taskPath)
	step := sol30Object(t, active["step"])
	if active["status"] != "running" || active["nextAction"] != "执行步骤：Share note" || active["resumePoint"] != "share" ||
		step["id"] != "share" || active["stepIndex"] != float64(2) || active["stallState"] != "stall_warning" ||
		active["lastHeartbeatAt"] != float64(now) || active["progress"] != float64(50) {
		t.Fatal(active)
	}
	if budget := sol30Object(t, active["budget"]); budget["taskTokenBudget"] != float64(900) ||
		budget["used"] != float64(275) || budget["remaining"] != float64(625) {
		t.Fatalf("task runtime did not reflect persisted token budget: %v", budget)
	}

	for _, entry := range []struct{ status, steps, phrase, resume string }{
		{"queued", pending, "排队等待执行", "share"},
		{"done", done, "已完成", "check"},
		{"failed", done, "执行失败，可重试", "check"},
		{"cancelled", done, "已取消", "check"},
		{"interrupted", done, "已中断，可恢复", "check"},
		{"running", "[]", "继续执行当前任务", "next_step"},
	} {
		state(tracked.ID, entry.status, entry.steps, 50)
		item := read(taskPath)
		if item["status"] != entry.status || item["nextAction"] != entry.phrase || item["resumePoint"] != entry.resume {
			t.Fatalf("persisted %s task projection: %v", entry.status, item)
		}
	}
	diagnosticPath := "/api/debug/runtime?sessionId=" + owner
	i95ChatExec(t, m, "ALTER TABLE runtime_checkpoints RENAME TO held_runtime_checkpoints")
	withoutCheckpoints := fiveHTTP(t, diag, "GET", diagnosticPath, nil, 200)
	i95ChatItems(t, withoutCheckpoints["checkpoints"], 0)
	if effect := sol30Object(t, i95ChatItems(t, withoutCheckpoints["toolEffects"], 1)[0]); effect["effectKey"] != "owned-effect" {
		t.Fatal(effect)
	}
	i95ChatExec(t, m, "ALTER TABLE held_runtime_checkpoints RENAME TO runtime_checkpoints")
	diagnostic := fiveHTTP(t, diag, "GET", diagnosticPath, nil, 200)
	if effect := sol30Object(t, i95ChatItems(t, diagnostic["toolEffects"], 1)[0]); effect["effectKey"] != "owned-effect" || effect["idempotent"] != true {
		t.Fatal(effect)
	}
	i95ChatItems(t, diagnostic["checkpoints"], 2)
	if recovery := sol30Object(t, i95ChatItems(t, diagnostic["recoveries"], 1)[0]); recovery["refId"] != tracked.ID || recovery["action"] != "continue_after_pause" {
		t.Fatal(recovery)
	}
	if report := sol30Object(t, i95ChatItems(t, diagnostic["reportLog"], 1)[0]); report["workflowId"] != workflow.ID || report["messageId"] != "fixture-message" {
		t.Fatal(report)
	}
	second := fiveHTTP(t, diag, "GET", "/api/debug/runtime?sessionId="+other, nil, 200)
	if effect := sol30Object(t, i95ChatItems(t, second["toolEffects"], 1)[0]); effect["effectKey"] != "separate-effect" || effect["idempotent"] != false {
		t.Fatal(effect)
	}
	if len(i95ChatItems(t, second["recoveries"], 0)) != 0 || second["recoveryStatus"] != "available" {
		t.Fatalf("empty stored recovery history was turned into a fabricated boot recovery: %v", second)
	}
	workflowRuntime := sol30Object(t, fiveHTTP(t, diag, "GET", "/api/workflows/"+workflow.ID+"/runtime", nil, 200)["runtime"])
	if budget := sol30Object(t, workflowRuntime["budget"]); budget["workflowTokenBudget"] != float64(35000) ||
		budget["used"] != float64(375) || budget["remaining"] != float64(34625) {
		t.Fatalf("workflow runtime did not aggregate persisted task usage: %v", budget)
	}
}

func TestIntegrationI95PermissionAndApprovalEndpointsValidateScopedDecisions(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Owned approvals")
	other := i95ChatSession(t, mux, "main", "Other approvals")
	const perms = "/api/permissions"
	if init := fiveHTTP(t, mux, "GET", perms+"?sessionId="+owner, nil, 200); init["mode"] != "workspace-write" || init["sessionId"] != owner {
		t.Fatal(init)
	}
	for _, invalid := range []struct{ body, code string }{
		{"{", "bad_request"}, {"{}", "bad_request"}, {`{"mode":"broken"}`, "invalid_sandbox"},
		{`{"policy":"later"}`, "invalid_approval"}, {`{"mode":"danger-full-access","ack":false}`, "confirmation_required"},
		{`{"mode":"danger-full-access","confirm":12}`, "confirmation_required"},
	} {
		response := i95ChatRaw(t, mux, "POST", perms, strings.NewReader(invalid.body), true, 400)
		if response["code"] != invalid.code || response["ok"] != false {
			t.Fatal(response)
		}
	}
	selected := fiveHTTP(t, mux, "POST", perms, map[string]any{"sessionId": owner, "mode": "Read-Only", "policy": "ASK"}, 200)
	if selected["sandbox"] != "read-only" || selected["approval"] != "ask" {
		t.Fatal(selected)
	}
	if independent := fiveHTTP(t, mux, "GET", perms+"?sessionId="+other, nil, 200); independent["sandbox"] != "workspace-write" {
		t.Fatal(independent)
	}
	// No operation uses the wider setting. The test verifies the explicit acknowledgement gate only.
	for _, choice := range []map[string]any{{"confirm": "yes"}, {"ack": true}} {
		choice["sessionId"], choice["sandbox"] = owner, "danger-full-access"
		got := fiveHTTP(t, mux, "POST", perms, choice, 200)
		if got["sandbox"] != "danger-full-access" {
			t.Fatal(got)
		}
		fiveHTTP(t, mux, "POST", perms, map[string]any{"sessionId": owner, "sandbox": "workspace-write"}, 200)
	}
	const approvals = "/api/approvals"
	if blank := fiveHTTP(t, mux, "GET", approvals+"?sessionId="+owner, nil, 200); len(i95ChatItems(t, blank["approvals"], 0)) != 0 {
		t.Fatal(blank)
	}
	i95ChatRaw(t, mux, "GET", approvals, nil, false, 403)
	for _, session := range []string{owner, other} {
		got := fiveHTTP(t, mux, "POST", "/api/actions/workflow.start", map[string]any{"sessionId": session, "title": "Review scope " + session}, 409)
		sol30ErrorCode(t, got, "APPROVAL_REQUIRED")
	}
	first := fiveHTTP(t, mux, "GET", approvals+"?sessionId="+owner, nil, 200)
	row := sol30Object(t, i95ChatItems(t, first["approvals"], 1)[0])
	id := stringArg(row, "id")
	path := approvals + "/" + id
	fiveHTTP(t, mux, "GET", path, nil, 200)
	fiveHTTP(t, mux, "GET", approvals+"/unknown-approval", nil, 404)
	i95ChatRaw(t, mux, "GET", path, nil, false, 403)
	i95ChatRaw(t, mux, "POST", path, strings.NewReader(`{"decision":"deny"}`), false, 403)
	i95ChatRaw(t, mux, "POST", path, strings.NewReader("{"), true, 400)
	i95ChatRaw(t, mux, "POST", path, strings.NewReader(fmt.Sprintf(`{"decision":"%s"}`, strings.Repeat("x", 17<<10))), true, 413)
	fiveHTTP(t, mux, "POST", path, map[string]any{"decision": "not-now"}, 400)
	fiveHTTP(t, mux, "POST", path+"?sessionId="+other, map[string]any{"decision": "deny"}, 404)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND session_id=? AND status='pending'", 1, id, owner)
	fiveHTTP(t, mux, "POST", path+"?sessionId="+owner, map[string]any{"decision": "denied"}, 200)
	fiveHTTP(t, mux, "POST", path, map[string]any{"decision": "allow_once"}, 409)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND session_id=? AND status='denied'", 1, id, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=? AND status='pending'", 1, other)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id IN (?,?)", 0, owner, other)
}

func TestIntegrationI95ApprovalRemainsPendingDuringPolicyChangeAndWriteFailure(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Review current approval policy")
	workflow := map[string]any{"sessionId": owner, "title": "Review the release", "steps": []string{"Check documents"}}
	const request = "/api/actions/workflow.start"
	const approvals = "/api/approvals"
	permissions := func(policy string) {
		t.Helper()
		response := fiveHTTP(t, mux, "POST", "/api/permissions", map[string]any{"sessionId": owner, "policy": policy}, 200)
		if response["approval"] != policy {
			t.Fatal(response)
		}
	}
	permissions("ask")
	i95ChatExec(t, m, `CREATE TRIGGER fixture_blocks_approval_request BEFORE INSERT ON approvals
		BEGIN SELECT RAISE(ABORT, 'approval store temporarily unavailable'); END`)
	blocked := fiveHTTP(t, mux, "POST", request, workflow, 503)
	if detail := sol30ErrorCode(t, blocked, "APPROVAL_UNAVAILABLE"); !strings.Contains(stringArg(detail, "message"), "重试") || detail["approvalId"] != nil {
		t.Fatal(detail)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 0, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=?", 0, owner)
	i95ChatExec(t, m, "DROP TRIGGER fixture_blocks_approval_request")
	queued := fiveHTTP(t, mux, "POST", request, workflow, 409)
	receipt := sol30ErrorCode(t, queued, "APPROVAL_REQUIRED")
	list := fiveHTTP(t, mux, "GET", approvals+"?sessionId="+owner, nil, 200)
	row := sol30Object(t, i95ChatItems(t, list["approvals"], 1)[0])
	id := stringArg(row, "id")
	if id == "" || receipt["approvalId"] != id || row["status"] != "pending" {
		t.Fatal(row)
	}
	decision := approvals + "/" + id + "?sessionId=" + owner
	allow := map[string]any{"decision": "allow_once"}
	stillPending := func() {
		t.Helper()
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND status='pending'", 1, id)
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, owner)
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE approval_id=?", 0, id)
	}
	permissions("never")
	if response := fiveHTTP(t, mux, "POST", decision, allow, 403); !strings.Contains(stringArg(response, "error"), "权限已变更") {
		t.Fatal(response)
	}
	stillPending()
	permissions("ask")
	i95ChatExec(t, m, `CREATE TRIGGER fixture_blocks_approval_decision BEFORE UPDATE OF status ON approvals
		WHEN NEW.status='approved' BEGIN SELECT RAISE(ABORT, 'decision not committed'); END`)
	fiveHTTP(t, mux, "POST", decision, allow, 500)
	stillPending()
	i95ChatExec(t, m, "DROP TRIGGER fixture_blocks_approval_decision")
	if response := fiveHTTP(t, mux, "POST", decision, allow, 200); response["status"] != "approved" || response["ok"] != true {
		t.Fatal(response)
	}
	fiveHTTP(t, mux, "POST", decision, allow, 409)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND status='approved' AND dispatch_state='done'", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=? AND title=?", 1, owner, workflow["title"])
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND approval_id=?", 1, owner, id)
}

func TestIntegrationI95ApprovalExpiryWaitsForPersistentStateAndSurvivesRestart(t *testing.T) {
	db, m, journal := preparedPlatformMetricsDB(t, len((&Module{}).Migrations()))
	mux := http.NewServeMux()
	m.Register(mux)
	const approvals = "/api/approvals"
	const start = "/api/actions/workflow.start"
	makeRequest := func(title string) string {
		t.Helper()
		row := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", start, map[string]any{"sessionId": "main", "title": title}, 409), "APPROVAL_REQUIRED")
		id := stringArg(row, "approvalId")
		if id == "" {
			t.Fatal(row)
		}
		return id
	}
	due, fresh := makeRequest("Review yesterday's task"), makeRequest("Review the new task")
	get := func(id string) map[string]any {
		t.Helper()
		return sol30Object(t, fiveHTTP(t, mux, "GET", approvals+"/"+id, nil, 200)["approval"])
	}
	deadline := int64(get(due)["expiresAt"].(float64))
	platformFixtureExec(t, db, "UPDATE approvals SET expires_at=? WHERE id=?", deadline+1000, fresh)
	platformFixtureExec(t, db, "UPDATE approvals SET created_at=1,context_json='{' WHERE id=?", due)
	if failed := fiveHTTP(t, mux, "GET", approvals+"?sessionId=main", nil, 500); failed["approvals"] != nil {
		t.Fatal(failed)
	}
	fiveHTTP(t, mux, "POST", approvals+"/"+due, map[string]any{"decision": "allow_once"}, 500)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND status='pending'", 1, due)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id='main'", 0)
	platformFixtureExec(t, db, "UPDATE approvals SET context_json='{}' WHERE id=?", due)
	platformFixtureExec(t, db, "UPDATE approvals SET created_at=1,task_attempt='unreadable attempt' WHERE id=?", due)
	if failed := fiveHTTP(t, mux, "GET", approvals+"?sessionId=main", nil, 500); failed["approvals"] != nil {
		t.Fatalf("an unreadable approval hid its error behind a partial list: %v", failed)
	}
	platformFixtureExec(t, db, "UPDATE approvals SET task_attempt=0 WHERE id=?", due)
	i95ChatItems(t, fiveHTTP(t, mux, "GET", approvals+"?sessionId=main", nil, 200)["approvals"], 2)
	m.runtimeCfg.FakeNowMs = deadline
	platformFixtureExec(t, db, "ALTER TABLE approvals RENAME TO temporarily_unavailable_expiry_approvals")
	m.expireApprovals(t.Context())
	fiveHTTP(t, mux, "GET", approvals+"?sessionId=main", nil, 500)
	platformFixtureExec(t, db, "ALTER TABLE temporarily_unavailable_expiry_approvals RENAME TO approvals")
	platformFixtureExec(t, db, `CREATE TRIGGER fixture_refuses_expired_approval BEFORE UPDATE OF status ON approvals
		WHEN NEW.status='expired' BEGIN SELECT RAISE(ABORT, 'expiry did not commit'); END`)
	m.expireApprovals(t.Context())
	if pending := get(due); pending["status"] != "pending" {
		t.Fatal(pending)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeApprovalExpired)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM recovery_actions WHERE action='superseded_approval'", 0)
	platformFixtureExec(t, db, "DROP TRIGGER fixture_refuses_expired_approval")
	m.expireApprovals(t.Context())
	if expired := get(due); expired["status"] != "expired" || expired["decidedBy"] != "timeout" || expired["decidedAt"] != float64(deadline) {
		t.Fatal(expired)
	}
	path := db.Path()
	journal.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	s := store.New(reopened)
	restarted := New(s, eventlog.New(s), nil, nil, nil, nil, nil, Options{})
	restarted.runtimeCfg.FakeNowMs = deadline
	mux = http.NewServeMux()
	restarted.Register(mux)
	restarted.expireApprovals(t.Context())
	if expired, pending := get(due), get(fresh); expired["status"] != "expired" || pending["status"] != "pending" {
		t.Fatal(expired, pending)
	}
	fiveHTTP(t, mux, "POST", approvals+"/"+due, map[string]any{"decision": "allow_once"}, 409)
	assertDeliveryCount(t, restarted, "SELECT COUNT(*) FROM workflows WHERE session_id='main'", 0)
	assertDeliveryCount(t, restarted, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 1, eventlog.TypeApprovalExpired, due)
	assertDeliveryCount(t, restarted, "SELECT COUNT(*) FROM recovery_actions WHERE action='superseded_approval' AND json_extract(detail_json,'$.approvalId')=?", 1, due)
}

func TestIntegrationI95ApprovalDecisionsAreBoundToTheCurrentTaskAttempt(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	session := i95ChatSession(t, mux, "main", "Task decision history")
	task, err := m.taskSvc.Create(ctx, coretask.NewTask{SessionID: session, Title: "Resolve a plan review"})
	if err != nil {
		t.Fatal(err)
	}
	makeRequest := func(attempt int) (Approval, error) {
		return m.createApproval(context.WithValue(ctx, taskApprovalKey{}, taskApprovalOwner{ID: task.ID, Attempt: attempt}), session,
			action.ToolName("workflow.start"), map[string]any{"sessionId": session, "title": "Review before starting"}, "R3", sandboxWorkspaceWrite)
	}
	old, err := makeRequest(1)
	if err != nil {
		t.Fatal(err)
	}
	i95ChatExec(t, m, "UPDATE tasks SET attempt=2,status='running',waiting_reason='confirmation' WHERE id=?", task.ID)
	correct, err := makeRequest(2)
	if err != nil {
		t.Fatal(err)
	}
	const approvals = "/api/approvals/"
	allow := map[string]any{"decision": "allow_once"}
	if failed := fiveHTTP(t, mux, "POST", approvals+old.ID+"?sessionId="+session, allow, 409); !strings.Contains(stringArg(failed, "error"), "另一次尝试") {
		t.Fatal(failed)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, session)
	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_approval_replacement BEFORE UPDATE OF status ON approvals
		WHEN NEW.status='superseded' BEGIN SELECT RAISE(ABORT, 'replacement did not commit'); END`)
	if created, err := makeRequest(2); err == nil || created.ID != "" {
		t.Fatalf("uncommitted replacement returned %+v, error=%v", created, err)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND status='pending'", 1, correct.ID)
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_approval_replacement")
	latest, err := makeRequest(2)
	if err != nil || latest.ID == "" {
		t.Fatalf("replacement was not recovered: %+v (%v)", latest, err)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND status='superseded'", 1, correct.ID)
	fiveHTTP(t, mux, "POST", approvals+correct.ID+"?sessionId="+session, allow, 409)
	i95ChatExec(t, m, "ALTER TABLE tasks RENAME TO temporarily_unavailable_confirmation_tasks")
	fiveHTTP(t, mux, "POST", approvals+latest.ID+"?sessionId="+session, allow, 500)
	i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_confirmation_tasks RENAME TO tasks")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND status='pending'", 1, latest.ID)
	i95ChatExec(t, m, "UPDATE approvals SET args='{' WHERE id=?", latest.ID)
	fiveHTTP(t, mux, "POST", approvals+latest.ID+"?sessionId="+session, allow, 500)
	i95ChatExec(t, m, "UPDATE approvals SET args=? WHERE id=?", latest.Args, latest.ID)
	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_session_grant BEFORE INSERT ON approval_grants
		BEGIN SELECT RAISE(ABORT, 'grant did not commit'); END`)
	allowSession := map[string]any{"decision": "allow_session"}
	fiveHTTP(t, mux, "POST", approvals+latest.ID+"?sessionId="+session, allowSession, 500)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND status='pending'", 1, latest.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants WHERE session_id=?", 0, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, session)
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_session_grant")
	worker := m.taskSvc.(*tasks.Module)
	worker.SetExecutor(m)
	worker.StartDelay = 0
	if accepted := fiveHTTP(t, mux, "POST", approvals+latest.ID+"?sessionId="+session, allowSession, 200); accepted["status"] != "approved" {
		t.Fatal(accepted)
	}
	if receipt := waitI95ApprovalResult(t, mux, approvals+latest.ID+"?sessionId="+session); receipt["status"] != "approved" ||
		strings.HasPrefix(stringArg(receipt, "result"), "Error:") {
		t.Fatalf("task worker did not consume the current approval: %v", receipt)
	}
	fiveHTTP(t, mux, "POST", approvals+latest.ID+"?sessionId="+session, allow, 409)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=? AND title='Review before starting'", 1, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants WHERE session_id=?", 1, session)
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for {
		var reports int
		err := m.store.QueryRow(ctx, "SELECT COUNT(*) FROM messages WHERE approval_id=? AND session_id=?", latest.ID, session).Scan(&reports)
		if err != nil || reports > 1 {
			t.Fatalf("approval receipt count is invalid: %d (%v)", reports, err)
		}
		if reports == 1 {
			break
		}
		select {
		case <-deadline.C:
			t.Fatal("owning session did not receive the committed approval receipt")
		case <-poll.C:
		}
	}
}

func TestIntegrationI95ApprovalWithUncommittedResultDoesNotDispatchTheSameWorkTwice(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Receipt reconciliation")
	card, _ := i95ChatActionCard(t, mux, owner, fiveCardSchema("workflow.start"))
	path := "/api/cards/" + card + "/actions/inspect"
	const title = "Reconcile the receipt with committed work"
	args := map[string]any{"payload": map[string]any{"title": title}}
	queued := fiveHTTP(t, mux, "POST", path, args, 409)
	id := stringArg(sol30ErrorCode(t, queued, "APPROVAL_REQUIRED"), "approvalId")
	if id == "" {
		t.Fatal(queued)
	}
	decision := "/api/approvals/" + id + "?sessionId=" + owner
	allow := map[string]any{"decision": "allow_once"}
	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_completed_approval_receipt BEFORE UPDATE OF dispatch_state ON approvals
		WHEN OLD.dispatch_state='executing' AND NEW.dispatch_state='done'
		BEGIN SELECT RAISE(ABORT, 'approval result unavailable'); END`)
	if failed := fiveHTTP(t, mux, "POST", decision, allow, 500); failed["result"] != nil {
		t.Fatal(failed)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=? AND title=?", 1, owner, title)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id=? AND dispatch_state='executing' AND result=''", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE approval_id=?", 0, id)
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_completed_approval_receipt")
	fiveHTTP(t, mux, "POST", decision, allow, 409)
	still := fiveHTTP(t, mux, "POST", path, args, 409)
	sol30ErrorCode(t, still, "CARD_ACTION_IN_PROGRESS")
	if still["result"] != nil || still["approvalId"] != id {
		t.Fatal(still)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=? AND title=?", 1, owner, title)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE approval_id=?", 0, id)
}

func TestIntegrationI95WorkflowNoticesDoNotBecomeChatMessagesBeforeCommit(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Workflow notice timeline")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	workflow, err := m.workflowService().CreateWorkflow(ctx, coretask.NewWorkflow{SessionID: owner,
		Title: "Document review", Tasks: []coretask.NewWorkflowTask{{Key: "review", Title: "Review originals"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	feed, unsubscribe := m.events.Subscribe(ctx)
	defer unsubscribe()
	i95ChatExec(t, m, `CREATE TRIGGER fixture_blocks_paused_workflow_message BEFORE INSERT ON messages
		WHEN NEW.text LIKE '工作流已暂停%' BEGIN SELECT RAISE(ABORT, 'workflow message did not commit'); END`)
	args := map[string]any{"sessionId": owner, "id": workflow.ID}
	if paused := i95ChatObjectAction(t, mux, "workflow.pause", args); paused["status"] != "paused" {
		t.Fatal(paused)
	}
	if _, err := m.events.Append(ctx, eventlog.TypeTaskReport, []string{"obsolete report shape from workspace import"}); err != nil {
		t.Fatal(err)
	}
	if resumed := i95ChatObjectAction(t, mux, "workflow.resume", args); resumed["status"] != "running" {
		t.Fatal(resumed)
	}
	var pausedReport map[string]json.RawMessage
	read := func(prefix string) (Message, map[string]json.RawMessage) {
		t.Helper()
		var report map[string]json.RawMessage
		for {
			select {
			case <-ctx.Done():
				t.Fatalf("workflow notice %q did not commit to conversation", prefix)
			case event := <-feed:
				if event.Type == eventlog.TypeTaskReport {
					var payload map[string]json.RawMessage
					if json.Unmarshal(event.Payload, &payload) == nil {
						var text, id string
						if json.Unmarshal(payload["text"], &text) == nil && json.Unmarshal(payload["workflowId"], &id) == nil && id == workflow.ID {
							if strings.HasPrefix(text, prefix) {
								report = payload
							}
							if strings.HasPrefix(text, "工作流已暂停") {
								pausedReport = payload
							}
						}
					}
				}
				if event.Type != eventlog.TypeMessageCreated {
					continue
				}
				var message Message
				if json.Unmarshal(event.Payload, &message) == nil && message.WorkflowID == workflow.ID && strings.HasPrefix(message.Text, prefix) {
					return message, report
				}
			}
		}
	}
	resumeMessage, replay := read("工作流已恢复")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE workflow_id=? AND text LIKE '工作流已暂停%'", 0, workflow.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.workflowId')=? AND json_extract(payload,'$.text') LIKE '工作流已暂停%'", 0, eventlog.TypeMessageCreated, workflow.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE text LIKE '%obsolete report shape%'", 0)
	if resumeMessage.SessionID != owner || resumeMessage.Category != CategoryProgress || replay == nil || pausedReport == nil {
		t.Fatal(resumeMessage, replay)
	}
	i95ChatExec(t, m, "DROP TRIGGER fixture_blocks_paused_workflow_message")
	if _, err := m.events.Append(ctx, eventlog.TypeTaskReport, pausedReport); err != nil {
		t.Fatal(err)
	}
	restored, _ := read("工作流已暂停")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND session_id=? AND workflow_id=? AND category='progress'", 1, restored.ID, owner, workflow.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 1, eventlog.TypeMessageCreated, restored.ID)
	if _, err := m.events.Append(ctx, eventlog.TypeTaskReport, replay); err != nil {
		t.Fatal(err)
	}
	if canceled := i95ChatObjectAction(t, mux, "workflow.cancel", args); canceled["status"] != "cancelled" {
		t.Fatal(canceled)
	}
	final, _ := read("工作流已取消")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id IN (?,?) AND workflow_id=? AND session_id=?", 2, resumeMessage.ID, final.ID, workflow.ID, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 1, eventlog.TypeMessageCreated, resumeMessage.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE id=? AND status='cancelled'", 1, workflow.ID)
}

func TestIntegrationI95ViewAndRuntimeRecoverWhenOptionalTaskServiceIsAttached(t *testing.T) {
	db, m := fix2ScheduleDatabase(t)
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()
	if err := db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	m.sessions.(*sessions.Module).Register(mux)
	m.Register(mux)
	owner := i95ChatSession(t, mux, "main", "Web client reconnecting to work service")
	st := m.store.(*store.Store)
	taskPort := tasks.New(st, eventlog.New(st), slog.Default(), nil)
	if err := db.Migrate(ctx, taskPort.ID(), taskPort.Migrations()); err != nil {
		t.Fatal(err)
	}
	task, err := taskPort.Create(ctx, coretask.NewTask{SessionID: owner, Title: "Inspect review material"})
	if err != nil {
		t.Fatal(err)
	}
	flow, err := taskPort.CreateWorkflow(ctx, coretask.NewWorkflow{SessionID: owner, Title: "Settled workflow",
		Tasks: []coretask.NewWorkflowTask{{Key: "inspect", Title: "Inspect requests"}}})
	if err != nil {
		t.Fatal(err)
	}
	const page = "view-reconnected-work"
	makeBinding := func(id, source, target string) map[string]any {
		return map[string]any{"id": id, "type": "action", "data": map[string]any{"action": source, "args": map[string]any{"id": target}},
			"actions": []any{map[string]any{"id": "refresh", "action": source}}}
	}
	schema := i95ViewSchema(makeBinding("task", "task.get", task.ID), makeBinding("workflow", "workflow.get", flow.ID))
	schema["equivalence"] = map[string]any{"chatPrompt": "Read the current task and its workflow"}
	i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": owner, "pageId": page, "reason": "Review current work", "schema": schema})
	path := "/api/views/" + page + "/render-state?sessionId=" + owner
	workflowRuntime := "/api/workflows/" + flow.ID + "/runtime"
	taskRuntime := "/api/tasks/" + task.ID + "/runtime"
	for _, value := range i95ChatItems(t, fiveHTTP(t, mux, "GET", path, nil, 200)["bindings"], 2) {
		block := sol30Object(t, value)
		if block["status"] != "failed" || block["data"] != nil || stringArg(block, "message") == "" {
			t.Fatal(block)
		}
	}
	fiveHTTP(t, mux, "GET", workflowRuntime, nil, 404)
	fiveHTTP(t, mux, "GET", taskRuntime, nil, 404)
	i95ChatItems(t, i95ChatAction(t, mux, "workflow.list", map[string]any{"sessionId": owner}), 0)
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/workflow.get", map[string]any{"sessionId": owner, "id": flow.ID}, 501), "ACTION_UNSUPPORTED")
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/task.cancel", map[string]any{"sessionId": owner, "id": task.ID}, 501), "ACTION_UNSUPPORTED")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM tasks WHERE id=? AND status=?", 1, task.ID, task.Status)
	viewRequest := func(blockID, target string) map[string]any {
		return map[string]any{"sessionId": owner, "id": target, "source": map[string]any{"kind": "view", "pageId": page, "blockId": blockID, "actionId": "refresh"}}
	}
	for _, query := range []struct{ blockID, id string }{{"task", task.ID}, {"workflow", flow.ID}} {
		sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/"+query.blockID+".get", viewRequest(query.blockID, query.id), 403), "VIEW_CROSS_SESSION_DENIED")
	}
	const request = "/api/actions/workflow.start"
	input := map[string]any{"sessionId": owner}
	approve := func() map[string]any {
		t.Helper()
		queued := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", request, input, 409), "APPROVAL_REQUIRED")
		id := stringArg(queued, "approvalId")
		return fiveHTTP(t, mux, "POST", "/api/approvals/"+id+"?sessionId="+owner, map[string]any{"decision": "allow_once"}, 200)
	}
	if decision := approve(); decision["status"] != "approved" || !strings.Contains(stringArg(decision, "result"), "工作流不可用") {
		t.Fatal(decision)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 1, owner)
	m.taskSvc = taskPort
	objects := map[string]string{"task": task.ID, "workflow": flow.ID}
	for _, value := range i95ChatItems(t, fiveHTTP(t, mux, "GET", path, nil, 200)["bindings"], len(objects)) {
		block := sol30Object(t, value)
		if id := objects[stringArg(block, "blockId")]; id == "" || block["status"] != "ready" || sol30Object(t, block["data"])["id"] != id {
			t.Fatal(block)
		}
	}
	if runtime := sol30Object(t, fiveHTTP(t, mux, "GET", workflowRuntime, nil, 200)["runtime"]); runtime["id"] != flow.ID || runtime["sessionId"] != owner {
		t.Fatal(runtime)
	}
	fiveHTTP(t, mux, "GET", taskRuntime, nil, 200)
	for _, query := range []struct{ blockID, id string }{{"task", task.ID}, {"workflow", flow.ID}} {
		if row := i95ChatObjectAction(t, mux, query.blockID+".get", viewRequest(query.blockID, query.id)); row["id"] != query.id || row["sessionId"] != owner {
			t.Fatal(row)
		}
	}
	if decision := approve(); decision["status"] != "approved" || !strings.Contains(stringArg(decision, "result"), `"title":"动作启动的工作流"`) {
		t.Fatal(decision)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id=? AND title='动作启动的工作流'", 1, owner)
}

func TestIntegrationI95RuntimeReflectsActualWorkflowCompletionAndTerminalReport(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Actual workflow outcome")
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"Reviewed the evidence and recorded a short conclusion."}})
	worker := m.taskSvc.(*tasks.Module)
	worker.StartDelay = 0
	worker.SetExecutor(m)
	if err := m.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if err := worker.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := worker.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	stream, unsubscribe := m.events.Subscribe(ctx)
	defer unsubscribe()
	flow, err := worker.CreateWorkflow(ctx, coretask.NewWorkflow{SessionID: owner, Title: "Compare customer materials", Tasks: []coretask.NewWorkflowTask{
		{Key: "summarize", Title: "Summarize the evidence"}, {Key: "verify", Title: "Check conclusions", DependsOn: []string{"summarize"}},
	}})
	if err != nil || len(flow.Tasks) != 2 {
		t.Fatalf("workflow creation failed: %+v (%v)", flow, err)
	}
	var report Message
	for report.ID == "" {
		select {
		case <-ctx.Done():
			t.Fatal("end of workflow did not reach the real chat subscriber")
		case event := <-stream:
			if event.Type != eventlog.TypeMessageCreated {
				continue
			}
			var message Message
			if json.Unmarshal(event.Payload, &message) == nil && message.WorkflowID == flow.ID && message.SessionID == owner && strings.HasPrefix(message.Text, "工作流已完成") {
				report = message
			}
		}
	}
	readback := fiveHTTP(t, mux, "GET", "/api/workflows/"+flow.ID+"/runtime", nil, 200)
	runtime := sol30Object(t, readback["runtime"])
	progress := sol30Object(t, runtime["progress"])
	if runtime["status"] != "done" || runtime["nextAction"] != "已完成" || progress["total"] != float64(2) || progress["done"] != float64(2) || progress["percent"] != float64(100) {
		t.Fatal(runtime)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM tasks WHERE workflow_id=? AND session_id=? AND status='done' AND attempt=1", 2, flow.ID, owner)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND workflow_id=? AND status='done' AND category='progress'", 1, report.ID, flow.ID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflow_events WHERE workflow_id=? AND type=?", 1, flow.ID, eventlog.TypeWorkflowDone)
}
