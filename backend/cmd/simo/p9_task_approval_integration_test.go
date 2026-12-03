package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func TestIntegrationP9GenericApprovalResumesTheOwningWorkflowAndReusesItsReceiptAfterRestart(t *testing.T) {
	const (
		filename      = "approval-recovery.txt"
		content       = "Approved workflow evidence"
		firstSummary  = "原审批凭证已写入，文字和文件一致。"
		secondSummary = "已使用已核准的上游凭证完成验收。"
	)
	var calls, continuations atomic.Int32
	beforeRestart := make(chan string, 1)
	afterRestart := make(chan string, 1)
	args, err := json.Marshal(map[string]string{"file_path": filename, "content": content})
	if err != nil {
		t.Fatal(err)
	}
	toolCall := fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"approved-workflow-write","type":"function","function":{"name":"write","arguments":%q}}]},"finish_reason":"tool_calls"}]}`, args)
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var model i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&model); err != nil {
			http.Error(w, "invalid workflow fixture request", 400)
			return
		}
		var result string
		for _, message := range model.Messages {
			if message.Role == "tool" {
				result = message.Content
			}
		}
		number := calls.Add(1)
		switch {
		case number == 1:
			i95ModelEvents(w, toolCall, "[DONE]")
		case result != "":
			switch continuations.Add(1) {
			case 1:
				beforeRestart <- result
				<-r.Context().Done()
			case 2:
				afterRestart <- result
				i95ModelEvents(w, fmt.Sprintf(`{"choices":[{"delta":{"content":%q}}]}`, firstSummary), "[DONE]")
			default:
				http.Error(w, "approval receipt was replayed more than once", 500)
			}
		case number == 4:
			i95ModelEvents(w, fmt.Sprintf(`{"choices":[{"delta":{"content":%q}}]}`, secondSummary), "[DONE]")
		default:
			http.Error(w, "workflow continued without an approval receipt", 500)
		}
	}))
	i95WorkflowService(t, site).StartDelay = 0
	owner := i95Decode[struct{ Session struct{ ID string } }](t, i95HTTP(t, site, "POST", "/api/sessions",
		map[string]any{"title": "审批凭证验收", "parentId": "main", "draft": false}, 201)).Session.ID
	workflow, err := i95WorkflowService(t, site).CreateWorkflow(t.Context(), coretask.NewWorkflow{
		SessionID: owner, Title: "先写凭证再完成复核",
		Tasks: []coretask.NewWorkflowTask{
			{Key: "write", Title: "写入审批凭证文件", Payload: "Write " + filename},
			{Key: "verify", Title: "复核结果", Payload: "Summarize the authorized result.", DependsOn: []string{"write"}},
		},
	})
	if err != nil || len(workflow.Tasks) != 2 {
		t.Fatalf("workflow creation failed: %+v (%v)", workflow, err)
	}
	item := workflow.Tasks[0]
	taskRoute := "/api/sessions/" + owner + "/tasks/" + item.ID
	readTask := func() coretask.Task {
		t.Helper()
		return i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "GET", taskRoute, nil, 200)).Task
	}
	readWorkflow := func() coretask.Workflow {
		t.Helper()
		return i95Decode[struct{ Workflow coretask.Workflow }](t, i95HTTP(t, site, "GET", "/api/workflows/"+workflow.ID, nil, 200)).Workflow
	}
	i95AwaitWithin(t, "工作流和任务都在等待明确工具审批", 35*time.Second, func() bool {
		return readTask().WaitingReason == "confirmation" && readWorkflow().Status == "paused"
	})
	var approvalID string
	if err := site.db.QueryRow(t.Context(), `SELECT id FROM approvals WHERE task_id=? AND task_attempt=1 AND status='pending'`, item.ID).Scan(&approvalID); err != nil {
		t.Fatal(err)
	}
	approvalRoute := "/api/approvals/" + approvalID
	argsHTTP := map[string]string{"decision": "allow_once"}
	output := filepath.Join(site.sandbox.Workspace, filename)
	i95HTTP(t, site, "POST", approvalRoute+"?sessionId=main", argsHTTP, 404)
	i95ExecSQL(t, site.db, `CREATE TRIGGER deny_approval_task_transition BEFORE UPDATE OF waiting_reason ON tasks
		WHEN OLD.waiting_reason='confirmation' AND NEW.waiting_reason='' BEGIN SELECT RAISE(ABORT,'workflow continuation storage unavailable'); END`)
	i95HTTP(t, site, "POST", approvalRoute+"?sessionId="+owner, argsHTTP, 500)
	approval := i95Decode[struct {
		Approval struct{ Status, Result string }
	}](t, i95HTTP(t, site, "GET", approvalRoute, nil, 200)).Approval
	if approval.Status != "pending" || approval.Result != "" || readTask().WaitingReason != "confirmation" || readWorkflow().Status != "paused" {
		t.Fatalf("approval decision escaped a failed task transition: %+v", approval)
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("failed confirmation transaction ran a write: %v", err)
	}
	i95ExecSQL(t, site.db, "DROP TRIGGER deny_approval_task_transition")
	type response struct {
		code int
		err  error
	}
	fire := make(chan struct{})
	decisions := make(chan response, 2)
	for range 2 {
		go func() {
			<-fire
			code, _, err := i95HTTPCall(t.Context(), site, "POST", approvalRoute+"?sessionId="+owner, argsHTTP)
			decisions <- response{code, err}
		}()
	}
	close(fire)
	counts := map[int]int{}
	for range 2 {
		value := <-decisions
		if value.err != nil {
			t.Fatal(value.err)
		}
		counts[value.code]++
	}
	if counts[200] != 1 || counts[409] != 1 {
		t.Fatalf("concurrent decision did not claim exactly one workflow continuation: %v", counts)
	}
	awaitReceipt := func(ch <-chan string) string {
		t.Helper()
		select {
		case result := <-ch:
			if !strings.Contains(result, "OK:") || !strings.Contains(result, filename) {
				t.Fatalf("model continuation did not receive the approved file write: %q", result)
			}
			return result
		case <-time.After(35 * time.Second):
			t.Fatal("task did not resume from its current approval receipt")
			return ""
		}
	}
	firstReceipt := awaitReceipt(beforeRestart)
	stat, err := os.Stat(output)
	if err != nil {
		t.Fatal(err)
	}
	var state, result, actor string
	if err := site.db.QueryRow(t.Context(), `SELECT dispatch_state,result,decided_by FROM approvals WHERE id=?`, approvalID).
		Scan(&state, &result, &actor); err != nil || state != "done" || result != firstReceipt || actor != "user" ||
		readTask().WaitingReason != "" || readWorkflow().Status != "running" {
		t.Fatalf("approved outbox was not durably consumed by the owning workflow: %q %q %q (%v)", state, result, actor, err)
	}
	cfg := site.cfg
	site.Server.Close()
	if err := site.app.Close(); err != nil {
		t.Fatal(err)
	}
	site = i95OpenSite(t, cfg)
	if replayed := awaitReceipt(afterRestart); replayed != firstReceipt {
		t.Fatalf("restart changed the stored tool receipt: %q versus %q", replayed, firstReceipt)
	}
	i95AwaitWithin(t, "恢复前的工作流运行完成", 35*time.Second, func() bool { return readWorkflow().Status == "done" })
	done := readTask()
	if done.Status != "done" || done.Attempt != item.Attempt || done.EndMessageID == "" || calls.Load() != 4 || continuations.Load() != 2 {
		t.Fatalf("resume did not complete the single attempt and its dependent task: %+v / %d calls", done, calls.Load())
	}
	if reread, statErr := os.Stat(output); statErr != nil || reread.ModTime() != stat.ModTime() {
		t.Fatalf("replayed continuation executed the approved write a second time: %v / %v", reread, statErr)
	}
	if bytes, err := os.ReadFile(output); err != nil || string(bytes) != content {
		t.Fatalf("workflow did not preserve the published bytes: %q (%v)", bytes, err)
	}
	var startCount, endCount, deliveries, documentApprovals, audited, visibleReceipts int
	if err := site.db.QueryRow(t.Context(), `SELECT
		(SELECT COUNT(*) FROM messages WHERE task_id=? AND text LIKE '任务开始：%'),
		(SELECT COUNT(*) FROM messages WHERE id=? AND session_id=? AND category='progress'),
		(SELECT COUNT(*) FROM task_artifacts WHERE task_id=? AND name=?),
		(SELECT COUNT(*) FROM approvals WHERE task_id=? AND task_attempt=1),
		(SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?),
		(SELECT COUNT(*) FROM messages WHERE approval_id=? AND session_id=? AND category='progress')`,
		item.ID, done.EndMessageID, owner, item.ID, filename, item.ID, eventlog.TypeApprovalResolved, approvalID, approvalID, owner).
		Scan(&startCount, &endCount, &deliveries, &documentApprovals, &audited, &visibleReceipts); err != nil ||
		startCount != 1 || endCount != 1 || deliveries != 1 || documentApprovals != 1 || audited != 1 || visibleReceipts != 1 {
		t.Fatalf("workflow duplicated or misplaced a visible receipt: %d %d %d %d %d %d (%v)",
			startCount, endCount, deliveries, documentApprovals, audited, visibleReceipts, err)
	}
	i95HTTP(t, site, "POST", approvalRoute+"?sessionId="+owner, argsHTTP, 409)
}

func TestIntegrationP9TaskApprovalRespectsExplicitWorkflowPauseAndDenial(t *testing.T) {
	for _, denied := range []bool{false, true} {
		t.Run(map[bool]string{false: "manual pause", true: "deny"}[denied], func(t *testing.T) {
			const filename = "workflow-gate.txt"
			var requests atomic.Int32
			site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				switch requests.Add(1) {
				case 1:
					args := `{"file_path":"workflow-gate.txt","content":"reviewed"}`
					write := fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"gated-write","type":"function","function":{"name":"write","arguments":%q}}]},"finish_reason":"tool_calls"}]}`, args)
					i95ModelEvents(w, write, "[DONE]")
				case 2:
					summary := "审批确认后已保存文件。"
					if denied {
						summary = "用户拒绝了写入，保留原始数据。"
					}
					i95ModelEvents(w, fmt.Sprintf(`{"choices":[{"delta":{"content":%q}}]}`, summary), "[DONE]")
				default:
					http.Error(w, "unexpected extra execution", 500)
				}
			}))
			service := i95WorkflowService(t, site)
			service.StartDelay = 0
			wf, err := service.CreateWorkflow(t.Context(), coretask.NewWorkflow{
				SessionID: "main", Title: "测试审批流程",
				Tasks: []coretask.NewWorkflowTask{{Key: "write", Title: "写入确认文件", Payload: "Write " + filename}},
			})
			if err != nil || len(wf.Tasks) != 1 {
				t.Fatalf("workflow not admitted: %+v (%v)", wf, err)
			}
			task := wf.Tasks[0]
			workflowRoute := "/api/workflows/" + wf.ID
			readWorkflow := func() coretask.Workflow {
				t.Helper()
				return i95Decode[struct{ Workflow coretask.Workflow }](t, i95HTTP(t, site, "GET", workflowRoute, nil, 200)).Workflow
			}
			i95AwaitWithin(t, "待审批工作流暂停", 35*time.Second, func() bool {
				current := readWorkflow()
				return current.Status == "paused" && current.Tasks[0].WaitingReason == "confirmation"
			})
			var approvalID string
			if err := site.db.QueryRow(t.Context(), `SELECT id FROM approvals WHERE task_id=? AND status='pending'`, task.ID).Scan(&approvalID); err != nil {
				t.Fatal(err)
			}
			decision := "deny"
			if !denied {
				i95HTTP(t, site, "POST", workflowRoute+"/pause", nil, 200)
				decision = "allow_once"
			}
			approvalRoute := "/api/approvals/" + approvalID + "?sessionId=main"
			i95HTTP(t, site, "POST", approvalRoute, map[string]string{"decision": decision}, 200)
			file := filepath.Join(site.sandbox.Workspace, filename)
			if denied {
				waiting := readWorkflow()
				if waiting.Status != "paused" || waiting.Tasks[0].WaitingReason != "confirmation" || requests.Load() != 1 {
					t.Fatalf("denying a tool also settled the separate task confirmation: %+v", waiting)
				}
				i95HTTP(t, site, "POST", "/api/sessions/main/tasks/"+task.ID+"/confirmation", map[string]string{"decision": "confirm"}, 200)
				i95AwaitWithin(t, "工作流读取用户拒绝的回执并完成", 35*time.Second, func() bool { return readWorkflow().Status == "done" })
				finished := readWorkflow().Tasks[0]
				if finished.Status != "done" || finished.Outcome != "success" || finished.EndMessageID == "" ||
					finished.WaitingReason != "" || requests.Load() != 2 {
					t.Fatalf("task did not continue from the denial without performing the requested tool: %+v", finished)
				}
				if _, err := os.Stat(file); !os.IsNotExist(err) {
					t.Fatalf("a denied approval created output: %v", err)
				}
			} else {
				parked := readWorkflow()
				var state string
				if err := site.db.QueryRow(t.Context(), `SELECT dispatch_state FROM approvals WHERE id=?`, approvalID).Scan(&state); err != nil ||
					parked.Status != "paused" || parked.Tasks[0].WaitingReason != "" || state != "ready" || requests.Load() != 1 {
					t.Fatalf("approving a task unexpectedly resumed a manually paused workflow: %+v state=%s (%v)", parked, state, err)
				}
				if _, err := os.Stat(file); !os.IsNotExist(err) {
					t.Fatalf("manually paused work wrote its file: %v", err)
				}
				i95HTTP(t, site, "POST", workflowRoute+"/resume", nil, 200)
				i95AwaitWithin(t, "手动恢复后的已审批工作流", 35*time.Second, func() bool { return readWorkflow().Status == "done" })
				if raw, err := os.ReadFile(file); err != nil || string(raw) != "reviewed" || requests.Load() != 2 {
					t.Fatalf("manual resume did not dispatch the original approved output: %q (%v)", raw, err)
				}
			}
			i95HTTP(t, site, "POST", approvalRoute, map[string]string{"decision": decision}, 409)
		})
	}
}
