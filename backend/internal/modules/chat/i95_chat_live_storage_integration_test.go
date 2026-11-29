package chat

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

func TestIntegrationI95CompletedProviderStreamDoesNotClaimUnstoredFirstLine(t *testing.T) {
	const input = "请说明这张报表是否已经核对？"
	const answer = "这张报表已经核对。"
	var modelRequests atomic.Int32
	model := i95DecisionModel(t, func(w http.ResponseWriter, request llm.ChatRequest) {
		if strings.HasPrefix(request.Messages[0].Content, "判断用户消息是否已引出") {
			i95DecisionText(w, "{}")
			return
		}
		modelRequests.Add(1)
		// This complete short answer has no classification header or line break.
		// Its first visible delta is saved when the real provider stream finishes.
		i95DecisionText(w, answer)
	})
	site := newFollowupSite(t, model)
	mux := http.NewServeMux()
	site.chat.Register(mux)
	i95ChatExec(t, site.chat, `CREATE TRIGGER fixture_blocks_closed_model_prefix BEFORE UPDATE OF text ON messages
		WHEN OLD.role='agent' AND OLD.status='streaming' AND NEW.text<>OLD.text
		BEGIN SELECT RAISE(ABORT, 'reply text storage temporarily offline'); END`)
	send := func(key string) map[string]any {
		t.Helper()
		return fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": site.work, "text": input, "clientMutationId": key}, 202)
	}
	first := send("inventory-initial")
	userMessage := stringArg(first, "messageId")
	failed := loopLast(t, site, site.work)
	if userMessage == "" || failed.ID == "" || failed.Text != "" || failed.Status != StatusError || modelRequests.Load() != 1 {
		t.Fatal(first, failed, modelRequests.Load())
	}
	eventForReply := `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?`
	assertDeliveryCount(t, site.chat, eventForReply, 0, eventlog.TypeReplyDelta, failed.ID)
	assertDeliveryCount(t, site.chat, eventForReply+` AND json_extract(payload,'$.status')='error'`, 1, eventlog.TypeReplyDone, failed.ID)
	i95ChatExec(t, site.chat, "DROP TRIGGER fixture_blocks_closed_model_prefix")
	if same := send("inventory-initial"); same["messageId"] != userMessage || same["idempotent"] != true || modelRequests.Load() != 1 {
		t.Fatal(same, modelRequests.Load())
	}
	next := send("inventory-user-retry")
	completed := loopLast(t, site, site.work)
	if next["messageId"] == userMessage || completed.ID == failed.ID || completed.Text != answer || completed.Status != StatusDone || completed.Category != CategoryConsultation || modelRequests.Load() != 2 {
		t.Fatal(next, completed, modelRequests.Load())
	}
	assertDeliveryCount(t, site.chat, eventForReply, 1, eventlog.TypeReplyDelta, completed.ID)
	assertDeliveryCount(t, site.chat, eventForReply+` AND json_extract(payload,'$.status')='done'`, 1, eventlog.TypeReplyDone, completed.ID)
	i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/messages?sessionId="+site.work, nil, 200)["messages"], 4)
}

func TestIntegrationI95TaskDoesNotBeginWhenItCannotCheckForPriorExecution(t *testing.T) {
	const summary = "核对完成，本次任务未沿用无法核验的结果。"
	model := llm.NewMockWithScripts(llm.MockScript{Deltas: []string{summary}})
	site := newFollowupSite(t, model)
	site.tasks.SetExecutor(site.chat)
	site.tasks.StartDelay = 0
	mux := http.NewServeMux()
	site.chat.Register(mux)
	site.tasks.Register(mux)
	// The job queue and selected task state remain available. Losing access to
	// the execution history alone must prevent repeating work blindly.
	i95ChatExec(t, site.chat, "ALTER TABLE runtime_checkpoints RENAME TO held_execution_checkpoints")
	base := "/api/sessions/" + site.work
	created := fiveHTTP(t, mux, "POST", base+"/tasks", map[string]any{"mode": "react", "title": "核对收货记录", "payload": "汇总已知的收货记录"}, 201)
	job := stringArg(sol30Object(t, i95ChatItems(t, created["tasks"], 1)[0]), "id")
	if job == "" {
		t.Fatal(created)
	}
	failed := waitI95ToolTask(t, site, job, func(task coretask.Task) bool { return task.Status == coretask.StatusFailed && task.EndMessageID != "" })
	if failed.Attempt != 1 || !strings.Contains(failed.FailReason, "读取任务续跑记录") || len(model.Requests()) != 0 {
		t.Fatal(failed, len(model.Requests()))
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM approvals WHERE task_id=?", 0, job)
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM task_artifacts WHERE task_id=?", 0, job)
	path := base + "/tasks/" + job
	if visible := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, 200)["task"]); visible["status"] != "failed" || visible["endMessageId"] != failed.EndMessageID {
		t.Fatal(visible)
	}
	i95ChatExec(t, site.chat, "ALTER TABLE held_execution_checkpoints RENAME TO runtime_checkpoints")
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM runtime_checkpoints WHERE scope='task_execution' AND ref_id=?", 0, job)
	fiveHTTP(t, mux, "POST", path+"/retry", nil, 200)
	complete := waitI95ToolTask(t, site, job, func(task coretask.Task) bool {
		return task.Status == coretask.StatusDone && task.EndMessageID != ""
	})
	if complete.Attempt != failed.Attempt+1 || complete.EndMessageID == failed.EndMessageID || complete.Summary != summary || len(model.Requests()) != 1 {
		t.Fatal(complete, len(model.Requests()))
	}
	if visible := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, 200)["task"]); visible["status"] != "done" || visible["endMessageId"] != complete.EndMessageID {
		t.Fatal(visible)
	}
	assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM tasks WHERE id=? AND session_id=? AND status='done'", 1, job, site.work)
}
