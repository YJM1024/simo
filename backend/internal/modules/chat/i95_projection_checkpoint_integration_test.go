package chat

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	coretask "simo/internal/core/task"
	"simo/internal/modules/memory"
	"simo/internal/platform/llm"
	platformlog "simo/internal/platform/log"
)

func TestIntegrationI95ProjectionCorruptExecutionCheckpointFailsClosedAndNewAttemptRecovers(t *testing.T) {
	model := llm.NewMockWithScripts(
		llm.MockScript{ToolCalls: []llm.ToolCall{{ID: "first-observation", Type: "function", Function: llm.FunctionCall{Name: "glob", Arguments: `{"pattern":"*.memo"}`}}}},
		llm.MockScript{Deltas: []string{"重新核对成功。"}},
	)
	site := newFollowupSite(t, model)
	site.tasks.StartDelay = 0
	site.tasks.MaxSteps = 1
	site.tasks.SetExecutor(site.chat)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	job, err := site.tasks.Create(t.Context(), coretask.NewTask{SessionID: site.work, Title: "查找归档文件", Payload: "汇总已有结果"})
	if err != nil {
		t.Fatal(err)
	}
	paused := waitI95ToolTask(t, site, job.ID, func(task coretask.Task) bool { return task.WaitingReason == "resource" })
	if paused.Attempt != 1 || paused.Status != coretask.StatusRunning || paused.Outcome != "budget_exceeded" {
		t.Fatalf("initial attempt did not produce a resource checkpoint: %+v", paused)
	}
	var saved string
	if err := site.store.QueryRow(t.Context(), `SELECT state_json FROM runtime_checkpoints WHERE scope='task_execution' AND ref_id=? AND attempt=1`, job.ID).Scan(&saved); err != nil ||
		!strings.Contains(saved, "first-observation") || !strings.Contains(saved, "无匹配") {
		t.Fatalf("durable execution checkpoint did not contain actual completed work: %q (%v)", saved, err)
	}
	i95ChatExec(t, site.chat, `UPDATE runtime_checkpoints SET state_json='unreadable checkpoint' WHERE scope='task_execution' AND ref_id=? AND attempt=1`, job.ID)
	route := "/api/sessions/" + site.work + "/tasks/" + job.ID
	reply := fiveHTTP(t, mux, "POST", route+"/resume", map[string]string{"reason": "继续原来工作"}, 200)
	if reply["resumedStepId"] == "" {
		t.Fatalf("resume lost the existing step: %v", reply)
	}
	failed := waitI95ToolTask(t, site, job.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusFailed && task.EndMessageID != "" })
	if failed.Attempt != 1 || !strings.Contains(failed.FailReason, "读取任务续跑记录") ||
		len(model.Requests()) != 1 || site.scalar(t, "SELECT COUNT(*) FROM approvals WHERE task_id=?", job.ID) != 0 {
		t.Fatalf("corrupt checkpoint ran a provider or invented task work: %+v", failed)
	}
	fiveHTTP(t, mux, "POST", route+"/retry", nil, 200)
	done := waitI95ToolTask(t, site, job.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
	if done.Attempt != 2 || done.Summary != "重新核对成功。" || done.EndMessageID == failed.EndMessageID {
		t.Fatalf("second attempt did not create an independent durable result: %+v", done)
	}
	requests := model.Requests()
	if len(requests) != 2 {
		t.Fatalf("model calls=%d want successful original and retry only", len(requests))
	}
	for _, message := range requests[1].Messages {
		if message.Role == "tool" || len(message.ToolCalls) > 0 || strings.Contains(message.Content, "unreadable checkpoint") {
			t.Fatalf("new attempt inherited previous work protocol: %+v", message)
		}
	}
}

func TestIntegrationI95ProjectionInterruptedApprovalReceiptDoesNotReplayWrite(t *testing.T) {
	const name = "checked-invoice.txt"
	const report = "approved invoice total 321"
	model := llm.NewMockWithScripts(
		llm.MockScript{ToolCalls: []llm.ToolCall{{
			ID: "approved-publication", Type: "function", Function: llm.FunctionCall{
				Name: "write_file", Arguments: `{"path":"checked-invoice.txt","content":"approved invoice total 321"}`,
			},
		}}},
		llm.MockScript{Deltas: []string{"已按用户要求保留原交付件。"}},
	)
	site := newFollowupSite(t, model)
	site.tasks.StartDelay = 0
	site.tasks.SetExecutor(site.chat)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	task, err := site.tasks.Create(t.Context(), coretask.NewTask{
		SessionID: site.work, Title: "写入审批过的发票", Payload: "写出发票复核文件 checked-invoice.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	waitI95ToolTask(t, site, task.ID, func(task coretask.Task) bool { return task.WaitingReason == "confirmation" })
	approvals := fiveHTTP(t, mux, "GET", "/api/approvals?sessionId="+site.work, nil, 200)["approvals"].([]any)
	if len(approvals) != 1 {
		t.Fatalf("expected one durable approval before execution: %v", approvals)
	}
	approvalID := approvals[0].(map[string]any)["id"].(string)
	receiptPath := "/api/approvals/" + approvalID
	taskPath := "/api/sessions/" + site.work + "/tasks/" + task.ID
	physicalPath := filepath.Join(site.chat.sandbox.Workspace, name)
	i95ChatExec(t, site.chat, `CREATE TRIGGER cannot_finish_original_approval BEFORE UPDATE ON approvals
		WHEN NEW.dispatch_state='done' AND OLD.dispatch_state='executing'
		BEGIN SELECT RAISE(ABORT, 'approval receipt temporarily unavailable'); END`)
	fiveHTTP(t, mux, "POST", taskPath+"/confirmation", map[string]string{"decision": "confirm"}, 200)
	first := waitI95ToolTask(t, site, task.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusFailed })
	if !strings.Contains(first.FailReason, "approval receipt temporarily unavailable") {
		t.Fatalf("lost approval acknowledgement reported the wrong task outcome: %+v", first)
	}
	if result, err := os.ReadFile(physicalPath); err != nil || string(result) != report {
		t.Fatalf("entered execution did not leave its approved file: %q (%v)", result, err)
	}
	var dispatch string
	if err := site.store.QueryRow(t.Context(), "SELECT dispatch_state FROM approvals WHERE id=?", approvalID).Scan(&dispatch); err != nil || dispatch != "executing" {
		t.Fatalf("ambiguous receipt exposed a completed approval: %q (%v)", dispatch, err)
	}
	if calls := len(model.Requests()); calls != 1 {
		t.Fatalf("model continued despite an ambiguous prior tool execution: %d", calls)
	}

	i95ChatExec(t, site.chat, "DROP TRIGGER cannot_finish_original_approval")
	fiveHTTP(t, mux, "POST", receiptPath+"?sessionId="+site.work, map[string]string{"decision": "allow_once"}, 409)
	fiveHTTP(t, mux, "POST", taskPath+"/retry", nil, 200)
	last := waitI95ToolTask(t, site, task.ID, func(task coretask.Task) bool {
		return task.Attempt == first.Attempt+1 && task.Status == coretask.StatusDone
	})
	if last.Summary != "已按用户要求保留原交付件。" || len(model.Requests()) != 2 {
		t.Fatalf("a deliberate new attempt did not settle independently: %+v", last)
	}
	for _, message := range model.Requests()[1].Messages {
		if message.Role == "tool" || len(message.ToolCalls) != 0 {
			t.Fatalf("new attempt replayed an ambiguous previous write: %+v", message)
		}
	}
	if got := site.scalar(t, "SELECT COUNT(*) FROM task_artifacts WHERE task_id=? AND name=?", task.ID, name); got != 1 {
		t.Fatalf("uncertain old approval produced %d user attachments", got)
	}
	if result, err := os.ReadFile(physicalPath); err != nil || string(result) != report {
		t.Fatalf("retry changed the original authorized output: %q (%v)", result, err)
	}
}

func TestIntegrationI95ProjectionTaskReadsRecentConversationAndConfirmedMemory(t *testing.T) {
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已记下这一条。"}})
	site := newFollowupSite(t, model)
	mem := memory.New(site.store, site.events, platformlog.Discard())
	if err := site.db.Migrate(t.Context(), mem.ID(), mem.Migrations()); err != nil {
		t.Fatal(err)
	}
	site.chat.memory = mem
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	mem.Register(mux)
	const memo = "meterinvoice 对账截止日为七月五日"
	send := func(session, text string) {
		t.Helper()
		fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": session, "text": text}, 202)
		site.chat.wg.Wait()
	}
	send(site.work, "记住："+memo)
	for _, conversation := range []string{"过期批次 U-032 已关闭？", "近期批次 U-100 已收到？", "近期批次 U-101 已收到？", "近期批次 U-102 已收到？"} {
		send(site.work, conversation)
	}
	other, err := site.sessions.Create(t.Context(), "main", "另一事务")
	if err != nil {
		t.Fatal(err)
	}
	send(other.ID, "不相关会话专有记录 PRIV-199？")
	model.SetScripts(llm.MockScript{Deltas: []string{"已根据 U-102 确认七月五日的对账安排。"}})
	site.tasks.StartDelay = 0
	site.tasks.SetExecutor(site.chat)
	task, err := site.tasks.Create(t.Context(), coretask.NewTask{
		SessionID: site.work, Title: "meterinvoice 对账", Payload: "提供已确认的截止日和当前批次安排",
	})
	if err != nil {
		t.Fatal(err)
	}
	result := waitI95ToolTask(t, site, task.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
	if result.Summary != "已根据 U-102 确认七月五日的对账安排。" || result.ReportMessageID == "" {
		t.Fatalf("task did not persist the contextual report: %+v", result)
	}
	requests := model.Requests()
	if len(requests) == 0 {
		t.Fatal("task did not query the model")
	}
	last := requests[len(requests)-1]
	var taskContext string
	for _, message := range last.Messages {
		if message.Role == "system" && strings.HasPrefix(message.Content, "会话上下文：") {
			taskContext = message.Content
		}
	}
	for _, expected := range []string{"U-101", "U-102", "任务开始：meterinvoice 对账", "相关记忆：", memo} {
		if !strings.Contains(taskContext, expected) {
			t.Fatalf("task model received no %q in its actual context: %q", expected, taskContext)
		}
	}
	for _, excluded := range []string{"U-032", "U-100", "PRIV-199"} {
		if strings.Contains(taskContext, excluded) {
			t.Fatalf("task model received unrelated conversation history %q: %q", excluded, taskContext)
		}
	}
	info := fiveHTTP(t, mux, "GET", "/api/sessions/"+site.work+"/tasks/"+task.ID, nil, 200)["task"].(map[string]any)
	if info["sessionId"] != site.work || info["status"] != "done" || info["summary"] != result.Summary {
		t.Fatalf("task endpoint does not expose the contextual result: %v", info)
	}
}

func TestIntegrationI95ProjectionFollowupCompletionWaitsForItsDurableEvidenceReceipt(t *testing.T) {
	const provisional = "已核对但尚未保存的线索"
	const completed = "已保存发票复核凭证 HT-90。"
	model := llm.NewMockWithScripts(
		llm.MockScript{Deltas: []string{provisional}},
		llm.MockScript{Deltas: []string{completed}},
	)
	site := newFollowupSite(t, model)
	site.tasks.StartDelay = 0
	site.tasks.SetExecutor(site.chat)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	i95ChatExec(t, site.chat, `CREATE TRIGGER held_evidence_receipt BEFORE INSERT ON task_followup_receipts
		BEGIN SELECT RAISE(ABORT, 'evidence receipt unavailable'); END`)
	response := fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{
		"sessionId": site.work, "text": "发现独立事项：发票复核。我授权你在子会话跟进。凭证为 HT-90。",
	}, 202)
	if reply := loopLast(t, site, site.work); !strings.Contains(reply.Text, "已交给子会话跟进：发票复核") {
		t.Fatalf("authorized evidence was not handed to a worker: %+v", reply)
	}
	followups := fiveHTTP(t, mux, "GET", "/api/sessions/"+site.work+"/followups", nil, 200)["followups"].([]any)
	if len(followups) != 1 {
		t.Fatalf("expected one real authorized handoff: %v", followups)
	}
	record := followups[0].(map[string]any)
	if record["sourceMessageId"] != response["messageId"] || record["status"] != "active" {
		t.Fatalf("handoff lost its source before execution: %v", record)
	}
	child, taskID := record["childSessionId"].(string), record["taskId"].(string)
	first := waitI95ToolTask(t, site, taskID, func(task coretask.Task) bool {
		return task.Status == coretask.StatusFailed
	})
	if !strings.Contains(first.FailReason, "evidence receipt unavailable") || !strings.Contains(first.Summary, "任务执行失败") ||
		first.EndMessageID == "" || len(model.Requests()) != 1 {
		t.Fatalf("the first task exposed a model draft without durable receipt: %+v", first)
	}
	if count := site.scalar(t, "SELECT COUNT(*) FROM messages WHERE session_id=? AND instr(text, ?) > 0", child, provisional); count != 0 {
		t.Fatalf("model draft leaked into %d user-visible messages", count)
	}
	i95ChatExec(t, site.chat, "DROP TRIGGER held_evidence_receipt")

	path := "/api/sessions/" + child + "/tasks/" + taskID
	fiveHTTP(t, mux, "POST", path+"/retry", nil, 200)
	last := waitI95ToolTask(t, site, taskID, func(task coretask.Task) bool {
		return task.Attempt == first.Attempt+1 && task.Status == coretask.StatusDone
	})
	if last.Summary != completed || last.ReportMessageID == "" || len(model.Requests()) != 2 {
		t.Fatalf("new attempt did not persist the expected report: %+v", last)
	}
	for _, request := range model.Requests() {
		var text strings.Builder
		for _, msg := range request.Messages {
			text.WriteString(msg.Content)
		}
		if !strings.Contains(text.String(), "HT-90") || strings.Contains(text.String(), provisional) {
			t.Fatalf("retry dropped the authorized input or replayed the uncommitted draft: %s", text.String())
		}
	}
	if count := site.scalar(t, "SELECT COUNT(*) FROM task_followup_receipts WHERE task_id=? AND attempt=? AND closed=1", taskID, last.Attempt); count != 1 {
		t.Fatalf("task completed with %d durable evidence receipts", count)
	}
	end := fiveHTTP(t, mux, "GET", path, nil, 200)["task"].(map[string]any)
	if end["status"] != "done" || end["reportMessageId"] != last.ReportMessageID {
		t.Fatalf("user could not resume reading the durable task result: %v", end)
	}
}

func TestIntegrationI95ProjectionFollowupEvidenceAtStepLimitIsReadAfterResume(t *testing.T) {
	site := newFollowupSite(t, llm.NewMock())
	model := &slowFollowupModel{entered: make(chan struct{}), resume: make(chan struct{})}
	executor := New(site.store, site.events, model, site.tasks, nil, site.chat.sandbox, platformlog.Discard(), Options{Sessions: site.sessions})
	site.tasks.StartDelay = 0
	site.tasks.MaxSteps = 1
	site.tasks.SetExecutor(executor)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	send := func(text string) map[string]any {
		t.Helper()
		response := fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": site.work, "text": text}, 202)
		site.chat.wg.Wait()
		return response
	}

	source := send("发现独立事项：凭证复核。我授权你在子会话跟进。凭证 HT-42。")
	select {
	case <-model.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the first evidence did not reach the active worker")
	}
	followupPath := "/api/sessions/" + site.work + "/followups"
	initial := fiveHTTP(t, mux, "GET", followupPath, nil, 200)["followups"].([]any)
	if len(initial) != 1 || initial[0].(map[string]any)["sourceMessageId"] != source["messageId"] {
		t.Fatalf("initial evidence was not bound to a task: %v", initial)
	}
	task, child := initial[0].(map[string]any)["taskId"].(string), initial[0].(map[string]any)["childSessionId"].(string)
	arrived := send("凭证复核收到新凭证 HT-43，请复用已有子会话跟进。")
	close(model.resume)
	paused := waitI95ToolTask(t, site, task, func(task coretask.Task) bool { return task.WaitingReason == "resource" })
	if paused.Status != coretask.StatusRunning || paused.Outcome != "budget_exceeded" ||
		!strings.Contains(paused.Summary, "仍有新线索待处理") || paused.EndMessageID != "" {
		t.Fatalf("budget was reported as a final result despite unexamined evidence: %+v", paused)
	}
	if receipts := site.scalar(t, "SELECT COUNT(*) FROM task_followup_receipts WHERE task_id=? AND closed=1", task); receipts != 0 {
		t.Fatalf("worker closed %d evidence receipts before examining the late source", receipts)
	}
	path := "/api/sessions/" + child + "/tasks/" + task
	fiveHTTP(t, mux, "POST", path+"/resume", map[string]string{"reason": "处理本轮迟到的凭证"}, 200)
	final := waitI95ToolTask(t, site, task, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
	if final.Attempt != paused.Attempt || !strings.Contains(final.Summary, "已接收第二条凭证 HT-43") || final.ReportMessageID == "" {
		t.Fatalf("resumed task lost late evidence or started a new attempt: %+v", final)
	}
	rows := fiveHTTP(t, mux, "GET", "/api/sessions/"+child+"/followups", nil, 200)["followups"].([]any)
	if len(rows) != 2 {
		t.Fatalf("resumed child lost its evidence history: %v", rows)
	}
	for _, raw := range rows {
		entry := raw.(map[string]any)
		if entry["taskId"] != task || entry["status"] != "active" ||
			(entry["sourceMessageId"] != source["messageId"] && entry["sourceMessageId"] != arrived["messageId"]) {
			t.Fatalf("resumed task has unowned evidence: %v", entry)
		}
	}
	if receipts := site.scalar(t, "SELECT COUNT(*) FROM task_followup_receipts WHERE task_id=? AND attempt=? AND closed=1", task, final.Attempt); receipts != 1 {
		t.Fatalf("completed task did not close exactly its own evidence receipt: %d", receipts)
	}
}
