package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	coretask "simo/internal/core/task"
	"simo/internal/modules/chat"
)

const r3WorkflowPath = "/api/actions/workflow.start"

type r3ApprovalReply struct {
	OK    bool
	Data  json.RawMessage
	Error struct{ Code, ApprovalID string }
}

func r3Child(t *testing.T, site i95LiveSite, title string) string {
	t.Helper()
	return i95Decode[struct{ Session struct{ ID string } }](t, i95HTTP(t, site, "POST", "/api/sessions",
		map[string]any{"title": title, "draft": false}, http.StatusCreated)).Session.ID
}

func r3Start(t *testing.T, site i95LiveSite, body map[string]any, status int) r3ApprovalReply {
	t.Helper()
	return i95Decode[r3ApprovalReply](t, i95HTTP(t, site, "POST", r3WorkflowPath, body, status))
}

func r3Decision(t *testing.T, site i95LiveSite, session, id, decision string, status int) []byte {
	t.Helper()
	return i95HTTP(t, site, "POST", "/api/approvals/"+id+"?sessionId="+session, map[string]any{"decision": decision}, status)
}

func r3Count(t *testing.T, site i95LiveSite, query string, want int, values ...any) {
	t.Helper()
	var count int
	if err := site.db.QueryRow(t.Context(), query, values...).Scan(&count); err != nil || count != want {
		t.Fatalf("%s => %d, want %d (%v)", query, count, want, err)
	}
}

func r3Parallel(t *testing.T, site i95LiveSite, actionPath string, body map[string]any, status int) []r3ApprovalReply {
	t.Helper()
	const workers = 8
	var calls [workers]struct {
		status int
		body   []byte
		err    error
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var group sync.WaitGroup
	start := make(chan struct{})
	for index := range calls {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			calls[index].status, calls[index].body, calls[index].err = i95HTTPCall(ctx, site, "POST", actionPath, body)
		}()
	}
	close(start)
	group.Wait()
	results := make([]r3ApprovalReply, 0, len(calls))
	for index, call := range calls {
		if call.err != nil || call.status != status {
			t.Fatalf("parallel action %d = %d / %v: %s", index, call.status, call.err, call.body)
		}
		results = append(results, i95Decode[r3ApprovalReply](t, call.body))
	}
	return results
}

func TestIntegrationM20R3SharesPendingAndReplaysTheApprovedResultAcrossRestart(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	site := i95OpenSite(t, cfg)
	owner := r3Child(t, site, "会话凭证检查")
	other := r3Child(t, site, "另一组查核")
	plan := map[string]any{"title": "复核月份凭证", "tasks": []map[string]any{{"key": "review", "title": "核对资料"}}}
	body := map[string]any{"sessionId": owner, "idempotencyKey": "review-month", "plan": plan}
	plans, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	cli := func(key string) i95CLIResult {
		return i95Command(t, "workflow", "start", "--session", owner, "--plan", string(plans), "--idempotency-key", key, "--base-url", site.URL, "--json")
	}
	pending := r3Parallel(t, site, r3WorkflowPath, body, http.StatusConflict)
	id := pending[0].Error.ApprovalID
	for _, reply := range pending {
		if id == "" || reply.Error.Code != "APPROVAL_REQUIRED" || reply.Error.ApprovalID != id {
			t.Fatalf("concurrent requests did not get the same pending approval: %+v", pending)
		}
	}
	cli("review-month").require(t, 3, id)
	r3Count(t, site, "SELECT COUNT(*) FROM approvals WHERE session_id=? AND status='pending'", 1, owner)
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, owner)
	conflict := r3Start(t, site, map[string]any{"sessionId": owner, "idempotencyKey": "review-month", "title": "另一个计划"}, http.StatusConflict)
	if conflict.Error.Code != "ACTION_REQUEST_CONFLICT" || conflict.Error.ApprovalID != "" {
		t.Fatalf("different parameters used the same authorization identity: %+v", conflict)
	}
	separate := r3Start(t, site, map[string]any{"sessionId": other, "idempotencyKey": "review-month", "plan": plan}, http.StatusConflict)
	if separate.Error.ApprovalID == "" || separate.Error.ApprovalID == id {
		t.Fatalf("approval leaked across sessions: %+v", separate)
	}
	r3Decision(t, site, other, id, "allow_once", http.StatusNotFound)
	r3Decision(t, site, owner, id, "allow_once", http.StatusOK)
	r3Decision(t, site, owner, id, "allow_once", http.StatusConflict)
	approval := i95Decode[struct{ Approval chat.Approval }](t,
		i95HTTP(t, site, "GET", "/api/approvals/"+id+"?sessionId="+owner, nil, http.StatusOK)).Approval
	if approval.Status != "approved" || approval.Decision != "allow_once" || approval.DecidedBy != "user" || !json.Valid([]byte(approval.Result)) {
		t.Fatalf("original approval did not capture the real workflow result: %+v", approval)
	}
	expected := i95Decode[map[string]any](t, []byte(approval.Result))
	workflowID, _ := expected["id"].(string)
	if workflowID == "" || expected["sessionId"] != owner || expected["title"] != plan["title"] {
		t.Fatalf("unexpected durable result: %v", expected)
	}
	readResults := func() {
		t.Helper()
		for _, replay := range r3Parallel(t, site, r3WorkflowPath, body, http.StatusOK) {
			if !replay.OK || !reflect.DeepEqual(i95Decode[map[string]any](t, replay.Data), expected) {
				t.Fatalf("approved result changed on replay: %s, original %s", replay.Data, approval.Result)
			}
		}
		command := cli("review-month")
		command.require(t, 0, workflowID)
		if response := i95Decode[r3ApprovalReply](t, []byte(command.stdout)); !reflect.DeepEqual(i95Decode[map[string]any](t, response.Data), expected) {
			t.Fatalf("CLI returned a different approved result: %s", response.Data)
		}
		r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 1, owner)
		r3Count(t, site, "SELECT COUNT(*) FROM tasks WHERE workflow_id=?", 1, workflowID)
		r3Count(t, site, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 1, owner)
		r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, other)
		r3Count(t, site, `SELECT COUNT(*) FROM events WHERE type='workflow.created' AND json_extract(payload,'$.id')=?`, 1, workflowID)
	}
	readResults()
	site.Server.Close()
	if err := site.app.Close(); err != nil {
		t.Fatal(err)
	}
	site = i95OpenSite(t, cfg)
	readResults()
	r3Count(t, site, `SELECT COUNT(*) FROM events WHERE type='action.executed' AND json_extract(payload,'$.approvalId')=?
		AND json_extract(payload,'$.replay')=1 AND json_extract(payload,'$.decision')='allow'`, 18, id)
	t.Logf("approval=%s scope=%s workflow=%s pendingCallers=%d; completed replay verified before and after restart", id, owner, workflowID, len(pending))
}

func TestIntegrationM20R3DenialAndExpiryKeepTheOriginalKeyClosed(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	owner := r3Child(t, site, "待选的审批")
	const title = "问询付款回执"
	plan := `{"title":"问询付款回执"}`
	for _, outcome := range []struct{ key, code string }{{"review-denied", "DENIED"}, {"review-expired", "APPROVAL_EXPIRED"}} {
		body := map[string]any{"sessionId": owner, "idempotencyKey": outcome.key, "plan": plan}
		first := r3Start(t, site, body, http.StatusConflict)
		if first.Error.ApprovalID == "" {
			t.Fatal(first)
		}
		if outcome.code == "DENIED" {
			r3Decision(t, site, owner, first.Error.ApprovalID, "deny", http.StatusOK)
		} else {
			i95ExecSQL(t, site.db, "UPDATE approvals SET expires_at=? WHERE id=?", time.Now().Add(-time.Second).UnixMilli(), first.Error.ApprovalID)
			r3Decision(t, site, owner, first.Error.ApprovalID, "allow_once", http.StatusConflict)
		}
		result := r3Start(t, site, body, http.StatusForbidden)
		if result.Error.Code != outcome.code || result.Error.ApprovalID != first.Error.ApprovalID {
			t.Fatalf("old rejected action reopened or changed its identity: %+v", result)
		}
		i95Command(t, "workflow", "start", "--session", owner, "--plan", plan, "--idempotency-key", outcome.key,
			"--base-url", site.URL, "--json").require(t, 4, outcome.code)
		r3Count(t, site, `SELECT COUNT(*) FROM events WHERE type='action.executed' AND json_extract(payload,'$.approvalId')=?
			AND json_extract(payload,'$.decision')='deny' AND json_extract(payload,'$.reason')=?`, 2, first.Error.ApprovalID, outcome.code)
	}
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=? AND title=?", 0, owner, title)
	r3Count(t, site, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 2, owner)
	newRequest := r3Start(t, site, map[string]any{"sessionId": owner, "idempotencyKey": "review-new-confirmed", "plan": plan}, http.StatusConflict)
	r3Decision(t, site, owner, newRequest.Error.ApprovalID, "allow_once", http.StatusOK)
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=? AND title=?", 1, owner, title)
}

func TestIntegrationM20R3ActionStorageFaultsDoNotLeaveDoubleApprovalsOrRepeatAnEffect(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	site := i95OpenSite(t, cfg)
	owner := r3Child(t, site, "暂时不可用的审批库")
	body := map[string]any{"sessionId": owner, "title": "核查唯一工作流", "idempotencyKey": "checked-workflow"}
	i95ExecSQL(t, site.db, `CREATE TRIGGER deny_approval_binding BEFORE INSERT ON action_approval_receipts BEGIN
		SELECT RAISE(ABORT,'receipt binding temporarily unavailable'); END`)
	if failed := r3Start(t, site, body, http.StatusServiceUnavailable); failed.Error.Code != "APPROVAL_UNAVAILABLE" {
		t.Fatal(failed)
	}
	r3Count(t, site, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 0, owner)
	i95ExecSQL(t, site.db, "DROP TRIGGER deny_approval_binding")
	approvalID := r3Start(t, site, body, http.StatusConflict).Error.ApprovalID
	i95ExecSQL(t, site.db, `CREATE TRIGGER deny_recorded_approval BEFORE UPDATE ON approvals WHEN NEW.dispatch_state='executing' BEGIN
		SELECT RAISE(ABORT,'approval decision temporarily unavailable'); END`)
	r3Decision(t, site, owner, approvalID, "allow_once", http.StatusInternalServerError)
	if stillPending := r3Start(t, site, body, http.StatusConflict); stillPending.Error.ApprovalID != approvalID {
		t.Fatal(stillPending)
	}
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, owner)
	i95ExecSQL(t, site.db, "DROP TRIGGER deny_recorded_approval")
	i95ExecSQL(t, site.db, `CREATE TRIGGER deny_finished_receipt BEFORE UPDATE ON approvals WHEN NEW.dispatch_state='done' BEGIN
		SELECT RAISE(ABORT,'approval outcome temporarily unavailable'); END`)
	r3Decision(t, site, owner, approvalID, "allow_once", http.StatusInternalServerError)
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 1, owner)
	r3Count(t, site, "SELECT COUNT(*) FROM approvals WHERE id=? AND status='approved' AND dispatch_state='executing'", 1, approvalID)
	i95ExecSQL(t, site.db, "DROP TRIGGER deny_finished_receipt")
	before := r3Start(t, site, body, http.StatusServiceUnavailable)
	if before.Error.Code != "APPROVAL_OUTCOME_UNVERIFIED" || before.Error.ApprovalID != approvalID || before.Data != nil {
		t.Fatalf("failed receipt returned an ambiguous success: %+v", before)
	}
	site.Server.Close()
	if err := site.app.Close(); err != nil {
		t.Fatal(err)
	}
	site = i95OpenSite(t, cfg)
	after := r3Start(t, site, body, http.StatusServiceUnavailable)
	if after.Error != before.Error || !bytes.Equal(after.Data, before.Data) {
		t.Fatalf("restart changed the ambiguous outcome: %+v / %+v", before, after)
	}
	r3Decision(t, site, owner, approvalID, "allow_once", http.StatusConflict)
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 1, owner)
	r3Count(t, site, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 1, owner)
}

func TestIntegrationM20R3NonIdempotentTaskCreatesAnotherPendingRequestOnlyAfterCompletion(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	owner := r3Child(t, site, "重复执行计划")
	const route = "/api/actions/task.create"
	request := map[string]any{"sessionId": owner, "mode": "react", "title": "检查这份普通凭证"}
	first := r3Parallel(t, site, route, request, http.StatusConflict)
	id := first[0].Error.ApprovalID
	for _, pending := range first {
		if id == "" || pending.Error.ApprovalID != id || pending.Error.Code != "APPROVAL_REQUIRED" {
			t.Fatalf("unkeyed requests for a pending task created repeated approvals: %+v", first)
		}
	}
	r3Count(t, site, "SELECT COUNT(*) FROM tasks WHERE session_id=?", 0, owner)
	r3Decision(t, site, owner, id, "allow_once", http.StatusOK)
	r3Count(t, site, "SELECT COUNT(*) FROM tasks WHERE session_id=?", 1, owner)
	second := r3Parallel(t, site, route, request, http.StatusConflict)
	nextID := second[0].Error.ApprovalID
	for _, pending := range second {
		if nextID == "" || nextID == id || pending.Error.ApprovalID != nextID {
			t.Fatalf("legitimate next task was blocked or created multiple approvals: %+v", second)
		}
	}
	r3Decision(t, site, owner, nextID, "allow_once", http.StatusOK)
	r3Count(t, site, "SELECT COUNT(*) FROM tasks WHERE session_id=?", 2, owner)
	r3Count(t, site, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 2, owner)
}

func TestIntegrationM20R3GrantReceiptsStayReadableAfterAuthorizationExpires(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	owner := r3Child(t, site, "授权到期后的凭证")
	const title = "复核简报"
	request := func(key string) map[string]any {
		return map[string]any{"sessionId": owner, "title": title, "idempotencyKey": key}
	}
	pending := r3Start(t, site, request("grant-source"), http.StatusConflict)
	r3Decision(t, site, owner, pending.Error.ApprovalID, "allow_session", http.StatusOK)
	first := r3Start(t, site, request("grant-source"), http.StatusOK)
	next := r3Start(t, site, request("a-second-explicit-operation"), http.StatusOK)
	if !first.OK || !next.OK || bytes.Equal(first.Data, next.Data) {
		t.Fatalf("the grant did not allow a separate logical operation: %s / %s", first.Data, next.Data)
	}
	r3Count(t, site, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 1, owner)
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=? AND title=?", 2, owner, title)
	i95ExecSQL(t, site.db, "UPDATE approval_grants SET expires_at=? WHERE session_id=?", time.Now().Add(-time.Second).UnixMilli(), owner)
	for _, replay := range r3Parallel(t, site, r3WorkflowPath, request("a-second-explicit-operation"), http.StatusOK) {
		if !replay.OK || !bytes.Equal(replay.Data, next.Data) {
			t.Fatalf("already-completed grant did not preserve its prior result: %s / %s", replay.Data, next.Data)
		}
	}
	review := r3Start(t, site, request("different-authorization"), http.StatusConflict)
	if review.Error.Code != "APPROVAL_REQUIRED" || review.Error.ApprovalID == "" || review.Error.ApprovalID == pending.Error.ApprovalID {
		t.Fatalf("expired grant leaked into a new execution: %+v", review)
	}
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=? AND title=?", 2, owner, title)
}

func TestIntegrationM20R3AuthorizedViewAndCLIShareAnExplicitApprovalWithoutCrossingScope(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	owner := r3Child(t, site, "持久的工作台审批")
	other := r3Child(t, site, "不可使用该按钮的会话")
	const page = "view-shared-approval"
	schema := func(block map[string]any) map[string]any {
		return map[string]any{"schemaVersion": 1, "title": "发布审阅", "meta": map[string]any{"createdBy": "user"},
			"layout": map[string]any{"kind": "rows"}, "blocks": []any{block},
			"equivalence": map[string]any{"chatPrompt": "请建立已授权的审阅工作流"}}
	}
	button := map[string]any{"id": "review", "type": "action", "actions": []any{
		map[string]any{"id": "start", "action": "workflow.start", "confirm": "risk"},
	}}
	i95HTTP(t, site, "POST", "/api/actions/ui.set_view", map[string]any{"sessionId": owner, "pageId": page, "reason": "发布已声明的按钮", "schema": schema(button)}, http.StatusOK)
	const plan = `{"title":"对账审批"}`
	viewRequest := func(session, key string) map[string]any {
		return map[string]any{"sessionId": session, "idempotencyKey": key, "plan": map[string]any{"title": "对账审批"},
			"source": map[string]any{"kind": "view", "pageId": page, "blockId": "review", "actionId": "start"}}
	}
	cli := func(address, key string) i95CLIResult {
		return i95Command(t, "workflow", "start", "--session", owner, "--plan", plan, "--idempotency-key", key,
			"--base-url", address, "--json")
	}
	var arrivals atomic.Int32
	readyTogether := make(chan struct{})
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == r3WorkflowPath {
			if count := arrivals.Add(1); count <= 2 {
				if count == 2 {
					close(readyTogether)
				}
				select {
				case <-readyTogether:
				case <-r.Context().Done():
					return
				}
			}
		}
		site.app.handler.ServeHTTP(w, r)
	}))
	t.Cleanup(relay.Close)
	mixed := i95LiveSite{app: site.app, Server: relay}
	type response struct {
		status int
		body   []byte
		err    error
	}
	fromView := make(chan response, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	go func() {
		status, body, err := i95HTTPCall(ctx, mixed, http.MethodPost, r3WorkflowPath, viewRequest(owner, "shared-dispatch"))
		fromView <- response{status, body, err}
	}()
	command := cli(relay.URL, "shared-dispatch")
	command.require(t, 3, "APPROVAL_REQUIRED")
	view := <-fromView
	if view.status != 409 || view.err != nil || arrivals.Load() != 2 {
		t.Fatalf("view and CLI did not reach the same live service together: %+v", view)
	}
	pending := i95Decode[r3ApprovalReply](t, view.body)
	if pending.Error.ApprovalID == "" || pending.Error.ApprovalID != i95Decode[r3ApprovalReply](t, []byte(command.stdout)).Error.ApprovalID {
		t.Fatalf("authorized view and CLI generated separate approvals: %s / %s", view.body, command.stdout)
	}
	r3Count(t, site, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 1, owner)
	if wrong := r3Start(t, site, viewRequest(other, "shared-dispatch"), http.StatusForbidden); wrong.Error.ApprovalID != "" || wrong.Data != nil {
		t.Fatalf("unauthorized view obtained the current approval: %+v", wrong)
	}
	r3Decision(t, site, owner, pending.Error.ApprovalID, "allow_once", http.StatusOK)
	fromPage := r3Start(t, site, viewRequest(owner, "shared-dispatch"), http.StatusOK)
	command = cli(site.URL, "shared-dispatch")
	command.require(t, 0, "对账审批")
	if !reflect.DeepEqual(i95Decode[map[string]any](t, fromPage.Data), i95Decode[map[string]any](t, i95Decode[r3ApprovalReply](t, []byte(command.stdout)).Data)) {
		t.Fatalf("view replay and CLI returned different approved results: %s / %s", fromPage.Data, command.stdout)
	}

	for _, key := range []string{"shared-denied", "shared-expired"} {
		asked := r3Start(t, site, viewRequest(owner, key), http.StatusConflict)
		if key == "shared-denied" {
			r3Decision(t, site, owner, asked.Error.ApprovalID, "deny", http.StatusOK)
			cli(site.URL, key).require(t, 4, "DENIED")
		} else {
			i95ExecSQL(t, site.db, "UPDATE approvals SET expires_at=? WHERE id=?", time.Now().Add(-time.Second).UnixMilli(), asked.Error.ApprovalID)
			cli(site.URL, key).require(t, 4, "APPROVAL_EXPIRED")
		}
		closed := r3Start(t, site, viewRequest(owner, key), http.StatusForbidden)
		if closed.Error.Code != "VIEW_APPROVAL_CLOSED" || closed.Data != nil {
			t.Fatalf("view reused a rejected or overdue approval: %+v", closed)
		}
	}
	i95HTTP(t, site, "POST", "/api/permissions", map[string]any{"sessionId": owner, "approval": "ask"}, http.StatusOK)
	changed := r3Start(t, site, viewRequest(owner, "shared-dispatch"), http.StatusConflict)
	if changed.Error.Code != "VIEW_REQUEST_CONFLICT" || changed.Error.ApprovalID != "" || changed.Data != nil {
		t.Fatalf("view obtained an old receipt under different permissions: %+v", changed)
	}
	underNewPolicy := cli(site.URL, "shared-dispatch")
	underNewPolicy.require(t, 3, "APPROVAL_REQUIRED")
	if i95Decode[r3ApprovalReply](t, []byte(underNewPolicy.stdout)).Error.ApprovalID == pending.Error.ApprovalID {
		t.Fatalf("policy change reused an older authorization: %s", underNewPolicy.stdout)
	}
	i95HTTP(t, site, "POST", "/api/actions/ui.set_view", map[string]any{"sessionId": owner, "pageId": page,
		"mode": "replace", "baseVersion": 1, "reason": "撤下工作台权限入口", "schema": schema(map[string]any{"id": "note", "type": "text", "props": map[string]any{"text": "操作入口已撤下"}})}, http.StatusOK)
	if revoked := r3Start(t, site, viewRequest(owner, "shared-dispatch"), http.StatusForbidden); revoked.Error.ApprovalID != "" || revoked.Data != nil {
		t.Fatalf("removed view action read approval data: %+v", revoked)
	}
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 1, owner)
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, other)
	r3Count(t, site, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 4, owner)
}

func r3PublishWorkflowButton(t *testing.T, site i95LiveSite, owner string) map[string]any {
	t.Helper()
	const page = "view-r3-review"
	i95HTTP(t, site, "POST", "/api/actions/ui.set_view", map[string]any{
		"sessionId": owner, "pageId": page, "reason": "开放审批入口",
		"schema": map[string]any{
			"schemaVersion": 1, "title": "审批工作台", "meta": map[string]any{"createdBy": "user"},
			"layout": map[string]any{"kind": "rows"}, "equivalence": map[string]any{"chatPrompt": "发起复核流程"},
			"blocks": []any{map[string]any{"id": "review", "type": "action", "actions": []any{
				map[string]any{"id": "start", "action": "workflow.start", "confirm": "risk"},
			}}},
		},
	}, http.StatusOK)
	return map[string]any{"kind": "view", "pageId": page, "blockId": "review", "actionId": "start"}
}

func TestIntegrationM20R3ViewRetriesAfterTheApprovalIndexReturns(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	site := i95OpenSite(t, cfg)
	owner := r3Child(t, site, "审批目录恢复")
	source := r3PublishWorkflowButton(t, site, owner)
	command := map[string]any{"sessionId": owner, "title": "复核原始凭证", "idempotencyKey": "view-retry"}
	approvalID := r3Start(t, site, command, http.StatusConflict).Error.ApprovalID
	if approvalID == "" {
		t.Fatal("original request did not create a real approval")
	}
	view := map[string]any{"sessionId": owner, "title": command["title"], "idempotencyKey": command["idempotencyKey"], "source": source}

	i95ExecSQL(t, site.db, "ALTER TABLE action_approval_receipts RENAME TO unavailable_approval_receipts")
	unavailable := r3Start(t, site, view, http.StatusServiceUnavailable)
	if unavailable.Error.Code != "APPROVAL_UNAVAILABLE" || unavailable.Error.ApprovalID != "" || unavailable.Data != nil {
		t.Fatalf("unavailable action index returned unverified data: %+v", unavailable)
	}
	r3Count(t, site, "SELECT COUNT(*) FROM approvals WHERE session_id=? AND id=? AND status='pending'", 1, owner, approvalID)
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, owner)
	i95ExecSQL(t, site.db, "ALTER TABLE unavailable_approval_receipts RENAME TO action_approval_receipts")

	seen := r3Start(t, site, view, http.StatusConflict)
	if seen.Error.Code != "APPROVAL_REQUIRED" || seen.Error.ApprovalID != approvalID {
		t.Fatalf("workbench retry lost the existing pending operation: %+v", seen)
	}
	r3Decision(t, site, owner, approvalID, "allow_once", http.StatusOK)
	business := r3Start(t, site, command, http.StatusOK)
	site.Server.Close()
	if err := site.app.Close(); err != nil {
		t.Fatal(err)
	}
	site = i95OpenSite(t, cfg)
	replayed := r3Start(t, site, view, http.StatusOK)
	if !replayed.OK || !reflect.DeepEqual(i95Decode[map[string]any](t, business.Data), i95Decode[map[string]any](t, replayed.Data)) {
		t.Fatalf("workbench retry did not return the original result after restart: %s / %s", business.Data, replayed.Data)
	}
	r3Count(t, site, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 1, owner)
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 1, owner)
}

func TestIntegrationM20R3AuthorizedViewShowsTheExistingOperatorsOutcome(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	owner := r3Child(t, site, "旧审批结果工作台")
	origin := r3PublishWorkflowButton(t, site, owner)
	for _, source := range []any{nil, origin} {
		malformed := r3Start(t, site, map[string]any{
			"sessionId": owner, "title": "不应创建的流程", "idempotencyKey": "  ", "source": source,
		}, http.StatusBadRequest)
		if malformed.Error.Code != "INVALID_ACTION_ARGS" || malformed.Error.ApprovalID != "" || malformed.Data != nil {
			t.Fatalf("invalid client key reached the approval service: %+v", malformed)
		}
	}
	r3Count(t, site, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 0, owner)
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, owner)
	for _, tc := range []struct {
		name, code string
		status     int
	}{
		{"conflict", "VIEW_REQUEST_CONFLICT", http.StatusConflict},
		{"denied", "VIEW_APPROVAL_CLOSED", http.StatusForbidden},
		{"execution_failed", "VIEW_ACTION_FAILED", http.StatusConflict},
		{"unverified", "VIEW_ACTION_PENDING", http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			title := "复核 " + tc.name
			operator := map[string]any{"sessionId": owner, "title": title, "idempotencyKey": tc.name}
			pending := r3Start(t, site, operator, http.StatusConflict)
			if pending.Error.ApprovalID == "" {
				t.Fatal(pending)
			}
			switch tc.name {
			case "conflict":
				title = "改变同一请求的标题"
			case "denied":
				r3Decision(t, site, owner, pending.Error.ApprovalID, "deny", http.StatusOK)
			case "execution_failed":
				i95ExecSQL(t, site.db, "CREATE TRIGGER block_workflow BEFORE INSERT ON workflows BEGIN SELECT RAISE(ABORT,'workflow write unavailable'); END")
				r3Decision(t, site, owner, pending.Error.ApprovalID, "allow_once", http.StatusOK)
				i95ExecSQL(t, site.db, "DROP TRIGGER block_workflow")
				failed := r3Start(t, site, operator, http.StatusInternalServerError)
				if failed.Error.Code != "ACTION_EXECUTION_FAILED" || failed.Data != nil {
					t.Fatal(failed)
				}
			case "unverified":
				i95ExecSQL(t, site.db, "CREATE TRIGGER block_outcome BEFORE UPDATE ON approvals WHEN NEW.dispatch_state='done' BEGIN SELECT RAISE(ABORT,'outcome write unavailable'); END")
				r3Decision(t, site, owner, pending.Error.ApprovalID, "allow_once", http.StatusInternalServerError)
				i95ExecSQL(t, site.db, "DROP TRIGGER block_outcome")
			}
			view := map[string]any{"sessionId": owner, "title": title, "idempotencyKey": tc.name, "source": origin}
			for repeat := 0; repeat < 2; repeat++ {
				result := r3Start(t, site, view, tc.status)
				if result.Error.Code != tc.code || result.Data != nil || result.Error.ApprovalID != "" {
					t.Fatalf("workbench did not report the scoped approval outcome safely: %+v", result)
				}
			}
		})
	}
	r3Count(t, site, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 4, owner)
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 1, owner)
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=? AND title=?", 1, owner, "复核 unverified")
}

func TestIntegrationM20R3GrantedExecutionKeepsItsDurableClaimWhenRecordingFails(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	site := i95OpenSite(t, cfg)
	owner := r3Child(t, site, "会话授权故障复核")
	const title = "已授权的复核流程"
	body := func(key string) map[string]any {
		return map[string]any{"sessionId": owner, "title": title, "idempotencyKey": key}
	}
	approved := r3Start(t, site, body("authorize-session"), http.StatusConflict)
	r3Decision(t, site, owner, approved.Error.ApprovalID, "allow_session", http.StatusOK)
	i95ExecSQL(t, site.db, "CREATE TRIGGER block_grant_claim BEFORE INSERT ON action_approval_receipts WHEN NEW.approval_id IS NULL BEGIN SELECT RAISE(ABORT,'grant claim unavailable'); END")
	failed := r3Start(t, site, body("granted-operation"), http.StatusServiceUnavailable)
	if failed.Error.Code != "APPROVAL_UNAVAILABLE" || failed.Data != nil {
		t.Fatal(failed)
	}
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 1, owner)
	r3Count(t, site, "SELECT COUNT(*) FROM action_approval_receipts WHERE approval_id IS NULL", 0)
	i95ExecSQL(t, site.db, "DROP TRIGGER block_grant_claim")

	i95ExecSQL(t, site.db, "CREATE TRIGGER block_grant_receipt BEFORE UPDATE OF response_status ON action_approval_receipts WHEN OLD.approval_id IS NULL BEGIN SELECT RAISE(ABORT,'grant result unavailable'); END")
	unverified := r3Start(t, site, body("granted-operation"), http.StatusServiceUnavailable)
	if unverified.Error.Code != "APPROVAL_OUTCOME_UNVERIFIED" || unverified.Data != nil {
		t.Fatal(unverified)
	}
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 2, owner)
	r3Count(t, site, "SELECT COUNT(*) FROM action_approval_receipts WHERE approval_id IS NULL AND response_status=0", 1)
	i95ExecSQL(t, site.db, "DROP TRIGGER block_grant_receipt")
	site.Server.Close()
	if err := site.app.Close(); err != nil {
		t.Fatal(err)
	}
	site = i95OpenSite(t, cfg)
	replayed := r3Start(t, site, body("granted-operation"), http.StatusServiceUnavailable)
	if replayed.Error != unverified.Error || replayed.Data != nil {
		t.Fatalf("restart lost the durable execution claim: %+v", replayed)
	}
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 2, owner)
	r3Count(t, site, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 1, owner)
	if result := r3Start(t, site, body("independent-new-granted-operation"), http.StatusOK); !result.OK || result.Data == nil {
		t.Fatal(result)
	}
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 3, owner)
}

func TestIntegrationM20R3TaskResumeAliasesRetainTheOriginalBudgetCheckpoint(t *testing.T) {
	t.Setenv("SIMO_TASK_MAX_TOKENS", "50")
	var modelCalls atomic.Int32
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokens := 8
		if modelCalls.Add(1) == 1 {
			tokens = 80
		}
		i95ModelEvents(w, fmt.Sprintf(`{"choices":[{"delta":{"content":"凭证核验完成"}}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":%d}}`, tokens), "[DONE]")
	}))
	original := i95StartTask(t, site, "待补充预算的工作台凭证")
	parked := i95ReadTask(t, site, original.ID, func(task coretask.Task) bool { return task.WaitingReason == "resource" })
	if parked.Attempt != 1 || parked.ReportMessageID == "" || parked.EndMessageID != "" || modelCalls.Load() != 1 {
		t.Fatalf("expected a real persisted budget hold: %+v / %d", parked, modelCalls.Load())
	}
	path := "/api/actions/task.resume"
	request := func(field string, status int) r3ApprovalReply {
		t.Helper()
		return i95Decode[r3ApprovalReply](t, i95HTTP(t, site, "POST", path, map[string]any{
			"sessionId": "main", field: original.ID, "reason": "追加凭证核验预算", "idempotencyKey": "resume-original-checkpoint",
		}, status))
	}
	first := request("taskId", http.StatusConflict)
	second := request("id", http.StatusConflict)
	if first.Error.Code != "APPROVAL_REQUIRED" || first.Error.ApprovalID == "" || second.Error != first.Error || modelCalls.Load() != 1 {
		t.Fatalf("two equivalent task references changed the pending operation: %+v / %+v / %d", first, second, modelCalls.Load())
	}
	r3Decision(t, site, "main", first.Error.ApprovalID, "allow_once", http.StatusOK)
	resumed := request("id", http.StatusOK)
	aliased := request("taskId", http.StatusOK)
	if !resumed.OK || resumed.Data == nil || !bytes.Equal(resumed.Data, aliased.Data) {
		t.Fatalf("approved resume replay returned a different checkpoint: %s / %s", resumed.Data, aliased.Data)
	}
	finished := i95ReadTask(t, site, original.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
	if finished.ID != original.ID || finished.Attempt != parked.Attempt || finished.ReportMessageID != parked.ReportMessageID ||
		finished.EndMessageID == "" || modelCalls.Load() != 2 {
		t.Fatalf("resume did not complete exactly one continuation from the original budget checkpoint: %+v / %d", finished, modelCalls.Load())
	}
	r3Count(t, site, "SELECT COUNT(*) FROM approvals WHERE session_id='main'", 1)
}

func TestIntegrationM20R3LegacyViewGrantCannotIdentifyAnOldUnscopedResult(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	owner := r3Child(t, site, "旧版工作台授权")
	source := r3PublishWorkflowButton(t, site, owner)
	const title = "历史复核流程"
	operator := r3Start(t, site, map[string]any{
		"sessionId": owner, "title": title, "idempotencyKey": "historical-session-grant",
	}, http.StatusConflict)
	r3Decision(t, site, owner, operator.Error.ApprovalID, "allow_session", http.StatusOK)
	view := map[string]any{"sessionId": owner, "title": title, "idempotencyKey": "historical-view-request", "source": source}
	first := r3Start(t, site, view, http.StatusOK)
	if !first.OK || first.Data == nil {
		t.Fatal(first)
	}

	// Old releases stored the real response with only the argument digest, so
	// a successful direct grant has no verifiable original permission signature.
	i95ExecSQL(t, site.db, `UPDATE view_action_receipts SET request_hash=substr(request_hash,1,instr(request_hash,'.')-1)
		WHERE response_status=200 AND instr(request_hash,'.')>0`)
	r3Count(t, site, "SELECT COUNT(*) FROM view_action_receipts WHERE response_status=200 AND instr(request_hash,'.')=0", 1)
	old := r3Start(t, site, view, http.StatusConflict)
	if old.Error.Code != "VIEW_APPROVAL_UNAVAILABLE" || old.Data != nil || old.Error.ApprovalID != "" {
		t.Fatalf("older view data was returned without an attributable grant: %+v", old)
	}
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 2, owner)
	view["idempotencyKey"] = "new-confirmed-operation"
	if next := r3Start(t, site, view, http.StatusOK); !next.OK || bytes.Equal(first.Data, next.Data) {
		t.Fatalf("independently authorized view did not create its own operation: %s / %s", first.Data, next.Data)
	}
	r3Count(t, site, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 3, owner)
	r3Count(t, site, "SELECT COUNT(*) FROM approvals WHERE session_id=?", 1, owner)
}
