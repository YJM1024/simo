package chat

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionFollowupInputRecoveryReusesAuthorizedParentEvidence(t *testing.T) {
	for _, fault := range []struct{ name, cause string }{
		{"unavailable input catalogue", "no such table: session_followup_inputs"},
		{"unreadable historical answer", "converting NULL to string"},
	} {
		t.Run(fault.name, func(t *testing.T) {
			const completion = "已核对同一授权分支的两份父会话凭证。"
			model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{completion}})
			site := newFollowupSite(t, model)
			executor := &i95GatedApprovalExecutor{Module: site.chat, pauseAt: 1, entered: make(chan struct{}), released: make(chan struct{})}
			t.Cleanup(executor.release)
			site.tasks.SetExecutor(executor)
			site.tasks.StartDelay = 0
			mux := http.NewServeMux()
			site.chat.Register(mux)
			site.tasks.Register(mux)
			parentPath := "/api/sessions/" + site.work
			first := fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{
				"sessionId": site.work, "text": "发现独立事项：凭证复核。我授权你在子会话跟进。凭证 HB-12。",
			}, http.StatusAccepted)
			if parent := loopLast(t, site, site.work); !strings.Contains(parent.Text, "已交给子会话跟进") {
				t.Fatalf("official parent conversation did not authorize the follow-up: %+v", parent)
			}
			select {
			case <-executor.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("live worker did not take its authorised follow-up")
			}
			second := fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{
				"sessionId": site.work, "text": "凭证复核收到新凭证 HB-13，请复用已有子会话跟进。",
			}, http.StatusAccepted)
			if parent := loopLast(t, site, site.work); !strings.Contains(parent.Text, "已交给子会话跟进") {
				t.Fatalf("additional evidence did not reach the same branch: %+v", parent)
			}
			handoffs := i95ChatItems(t, fiveHTTP(t, mux, "GET", parentPath+"/followups", nil, http.StatusOK)["followups"], 2)
			start, update := sol30Object(t, handoffs[0]), sol30Object(t, handoffs[1])
			child, id := stringArg(start, "childSessionId"), stringArg(start, "taskId")
			if child == "" || id == "" || start["sourceMessageId"] != first["messageId"] || update["sourceMessageId"] != second["messageId"] ||
				update["childSessionId"] != child || update["taskId"] != id || start["status"] != "active" || update["status"] != "active" {
				t.Fatalf("stored evidence did not belong to one real child task: %v", handoffs)
			}
			if fault.name == "unavailable input catalogue" {
				i95ChatExec(t, site.chat, "ALTER TABLE session_followup_inputs RENAME TO retained_authorized_inputs")
			} else {
				i95ChatExec(t, site.chat, "ALTER TABLE session_followups RENAME TO retained_handoff_sources")
				i95ChatExec(t, site.chat, `CREATE VIEW session_followups AS SELECT
					CASE WHEN id='`+stringArg(update, "id")+`' THEN NULL ELSE summary END AS summary,
					retained_handoff_sources.* FROM retained_handoff_sources`)
			}
			executor.release()
			failed := waitI95ToolTask(t, site, id, func(task coretask.Task) bool { return task.EndMessageID != "" })
			if failed.Status != coretask.StatusFailed || !strings.Contains(failed.FailReason, "读取本任务的最新线索") ||
				!strings.Contains(failed.FailReason, fault.cause) || len(model.Requests()) != 0 {
				t.Fatalf("task generated an answer from missing/partial evidence: %+v model requests=%d", failed, len(model.Requests()))
			}
			if fault.name == "unavailable input catalogue" {
				i95ChatExec(t, site.chat, "ALTER TABLE retained_authorized_inputs RENAME TO session_followup_inputs")
			} else {
				i95ChatExec(t, site.chat, "DROP VIEW session_followups")
				i95ChatExec(t, site.chat, "ALTER TABLE retained_handoff_sources RENAME TO session_followups")
			}
			path := "/api/sessions/" + child + "/tasks/" + id
			retry := func() { fiveHTTP(t, mux, "POST", path+"/retry", nil, http.StatusOK) }
			terminal := func(task coretask.Task) bool {
				return task.Attempt > failed.Attempt && task.EndMessageID != ""
			}
			var recovered coretask.Task
			if os.Getenv("SIMO_QA_FOLLOWUP_DIAGNOSTICS") == "1" {
				recovered = observeFollowupRetry(t, site, mux, path, id, retry, terminal)
			} else {
				retry()
				recovered = waitI95ToolTask(t, site, id, terminal)
			}
			requests := model.Requests()
			if recovered.Status != coretask.StatusDone || recovered.Summary != completion || len(requests) != 1 {
				t.Fatalf("redelivery of the repaired inputs did not complete: %+v requests=%d", recovered, len(requests))
			}
			var received []string
			for _, item := range requests[0].Messages {
				if item.Role == "user" && strings.HasPrefix(item.Content, "本跟进任务的新增线索：") {
					received = append(received, item.Content)
				}
			}
			if len(received) != 2 || !strings.Contains(received[0], "HB-12") || !strings.Contains(received[1], "HB-13") {
				t.Fatalf("recovered worker did not receive both authorized facts in order: %q", received)
			}
			assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM tasks WHERE session_id=? AND kind='followup'", 1, child)
			after := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, http.StatusOK)["task"])
			if after["status"] != "done" || after["reportMessageId"] != recovered.ReportMessageID {
				t.Fatalf("recovered worker result is missing from its owning child: %v", after)
			}
		})
	}
}

func observeFollowupRetry(t *testing.T, site *followupSite, mux *http.ServeMux, path, id string, retry func(), terminal func(coretask.Task) bool) coretask.Task {
	t.Helper()
	stream, unsubscribe := site.chat.events.Subscribe(t.Context())
	defer unsubscribe()
	started := time.Now()
	retry()
	accepted := time.Now()
	t.Logf("follow-up retry accepted by HTTP in %s", accepted.Sub(started))
	sample := func(phase string) coretask.Task {
		t.Helper()
		task, err := site.tasks.Get(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		api := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, http.StatusOK)["task"])
		var status, end string
		var attempt int
		err = site.store.QueryRow(t.Context(), "SELECT status,attempt,end_message_id FROM tasks WHERE id=?", id).Scan(&status, &attempt, &end)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("follow-up retry %s elapsed=%s HTTP status=%v waiting=%v progress=%v end=%v SQLite status=%s attempt=%d end=%q",
			phase, time.Since(accepted), api["status"], api["waitingReason"], api["progress"], api["endMessageId"], status, attempt, end)
		return task
	}
	check := func() coretask.Task {
		t.Helper()
		task, err := site.tasks.Get(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	atBudget := time.NewTimer(3 * time.Second)
	defer atBudget.Stop()
	atDeadline := time.NewTimer(20 * time.Second)
	defer atDeadline.Stop()
	for {
		select {
		case event, open := <-stream:
			if !open {
				t.Fatal("fixture event stream closed during retry")
			}
			if event.Type == eventlog.TypeTaskUpdated || event.Type == eventlog.TypeTaskReport {
				if strings.Contains(string(event.Payload), id) {
					t.Logf("follow-up retry event %s id=%d elapsed=%s", event.Type, event.ID, time.Since(accepted))
					if task := check(); terminal(task) {
						return sample("terminal")
					}
				}
			}
		case <-atBudget.C:
			if task := sample("at-original-fixture-deadline"); terminal(task) {
				return task
			}
		case <-atDeadline.C:
			task := sample("at-diagnostic-deadline")
			if !terminal(task) {
				t.Fatal("follow-up task did not reach a terminal result in the diagnostic window")
			}
			return task
		}
	}
}

func TestIntegrationI95ProjectionParentReadReportsNoModelTextWithoutCreatingUnscopedFollowup(t *testing.T) {
	const content = "ownedly approved amount: 52"
	model := llm.NewMockWithScripts(
		llm.MockScript{ToolCalls: []llm.ToolCall{{ID: "owned-read", Type: "function", Function: llm.FunctionCall{Name: "read_file", Arguments: `{"path":"owned-balance.txt"}`}}}},
		llm.MockScript{ReasoningDeltas: []string{"internal accounting trace"}},
		llm.MockScript{Deltas: []string{"现在可继续在已恢复的范围内复核。"}},
	)
	site := newFollowupSite(t, model)
	if err := os.WriteFile(filepath.Join(site.chat.sandbox.Workspace, "owned-balance.txt"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	executor := &i95GatedApprovalExecutor{Module: site.chat, pauseAt: 1, entered: make(chan struct{}), released: make(chan struct{})}
	t.Cleanup(executor.release)
	site.tasks.SetExecutor(executor)
	site.tasks.StartDelay = 0
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	base := "/api/sessions/" + site.work + "/tasks"
	submit := func(title string) string {
		t.Helper()
		row := fiveHTTP(t, mux, "POST", base, map[string]string{"mode": "react", "title": title, "payload": "只读取本次复核的现有文件 owned-balance.txt"}, http.StatusCreated)
		return sol30Object(t, i95ChatItems(t, row["tasks"], 1)[0])["id"].(string)
	}
	id := submit("核对已授权的本地余额")
	select {
	case <-executor.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("actual parent task did not reach its worker")
	}
	i95ChatExec(t, site.chat, "ALTER TABLE task_plans RENAME TO unavailable_parent_scope")
	executor.release()
	first := waitI95ToolTask(t, site, id, func(task coretask.Task) bool { return task.EndMessageID != "" })
	requests := model.Requests()
	if len(requests) != 2 || !strings.Contains(first.Summary, "没有生成文字汇报") || first.ReportMessageID == "" {
		t.Fatalf("task fabricated a model report or lost its outcome: %+v requests=%d", first, len(requests))
	}
	for _, call := range requests[0].Tools {
		if call.Function.Name == "follow_up" {
			t.Fatal("unreadable parent scope still offered delegation to another session")
		}
	}
	var delivered bool
	for _, msg := range requests[1].Messages {
		delivered = delivered || (msg.Role == "tool" && msg.ToolCallID == "owned-read" && msg.Content == content)
	}
	if !delivered {
		t.Fatal("unavailable scope metadata obstructed the ordinary authorized read")
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM task_artifacts WHERE task_id=? AND delivery_kind='user_delivery'", 0, id)
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", 0, site.work)
	i95ChatExec(t, site.chat, "ALTER TABLE unavailable_parent_scope RENAME TO task_plans")
	if read := sol30Object(t, fiveHTTP(t, mux, "GET", base+"/"+id, nil, http.StatusOK)["task"]); read["summary"] != first.Summary {
		t.Fatalf("recovery lost the explicit no-report result: %v", read)
	}
	id = submit("再次核对已恢复范围")
	recovered := waitI95ToolTask(t, site, id, func(task coretask.Task) bool { return task.EndMessageID != "" })
	requests = model.Requests()
	if recovered.Status != coretask.StatusDone || recovered.Summary != "现在可继续在已恢复的范围内复核。" || len(requests) != 3 {
		t.Fatalf("restored parent scope lost independent model output: %+v", recovered)
	}
	for _, tool := range requests[2].Tools {
		if tool.Function.Name == "follow_up" {
			return
		}
	}
	t.Fatal("restored parent scope did not restore the normal follow-up capability")
}

func TestIntegrationI95ProjectionParentTaskReceivesExplicitInvalidFollowupToolReceipts(t *testing.T) {
	const report = "已完成父会话复核，缺少独立线索，尚未建立跟进事项。"
	model := llm.NewMockWithScripts(
		llm.MockScript{ToolCalls: []llm.ToolCall{
			{ID: "malformed-proposal", Type: "function", Function: llm.FunctionCall{Name: "follow_up", Arguments: "{"}},
			{ID: "empty-evidence", Type: "function", Function: llm.FunctionCall{Name: "follow_up", Arguments: `{"issueKey":"现金流","title":"现金流复核","summary":" "}`}},
		}},
		llm.MockScript{Deltas: []string{report}},
	)
	site := newFollowupSite(t, model)
	site.tasks.SetExecutor(site.chat)
	site.tasks.StartDelay = 0
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	base := "/api/sessions/" + site.work
	plan := fiveHTTP(t, mux, "POST", base+"/task-plans", map[string]any{
		"requestText": "会计复核。如有具体线索，则考虑请用户同意独立跟进。", "steps": []string{"核对现有材料", "判断是否存在独立线索", "报告核对结果"},
	}, http.StatusCreated)
	proposal := sol30Object(t, plan["plan"])
	if proposal["status"] != "pending" || stringArg(proposal, "id") == "" {
		t.Fatalf("user could not open the real parent confirmation: %v", plan)
	}
	confirmed := fiveHTTP(t, mux, "POST", base+"/task-plans/"+stringArg(proposal, "id")+"/confirm", nil, http.StatusOK)
	id := stringArg(sol30Object(t, i95ChatItems(t, confirmed["tasks"], 1)[0]), "id")
	done := waitI95ToolTask(t, site, id, func(task coretask.Task) bool { return task.EndMessageID != "" })
	requests := model.Requests()
	if done.Status != coretask.StatusDone || done.Summary != report || len(requests) != 2 {
		t.Fatalf("valid parent work was not reported independently: %+v requests=%d", done, len(requests))
	}
	returned := map[string]string{}
	for _, item := range requests[1].Messages {
		if item.Role == "tool" {
			returned[item.ToolCallID] = item.Content
		}
	}
	if len(returned) != 2 || !strings.Contains(returned["malformed-proposal"], "跟进参数不是有效的 JSON") ||
		!strings.Contains(returned["empty-evidence"], "跟进目标或线索无效") {
		t.Fatalf("model did not receive explicit outcomes for the two invalid attempts: %v", returned)
	}
	items := fiveHTTP(t, mux, "GET", base+"/followups", nil, http.StatusOK)["followups"].([]any)
	if len(items) != 0 || site.scalar(t, "SELECT COUNT(*) FROM sessions WHERE parent_id=?", site.work) != 0 {
		t.Fatalf("invalid arguments opened an unintended follow-up: %v", items)
	}
}
