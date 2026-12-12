package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	coretask "simo/internal/core/task"
	"simo/internal/modules/chat"
)

func TestIntegrationP1FollowupRestart(t *testing.T) {
	const title = "独立凭证复核"
	const grant = "我授权你在子会话跟进独立凭证复核"
	const issue = "receipt-q42"
	const summary = "复核独立凭证 Q42 并生成图片文件留档"
	const filename = "followup-q42.png"
	call := func(index int, id, name string, args map[string]string) string {
		data, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":%d,"id":%q,"type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":"tool_calls"}]}`, index, id, name, data)
	}
	finding := map[string]string{"issueKey": issue, "title": title, "summary": summary, "grantQuote": grant}
	firstReport := call(0, "first-report", "follow_up", finding)
	repeatedReport := call(1, "repeated-report", "follow_up", finding)
	generate := call(0, "generate-receipt", "make_image", map[string]string{"filename": filename, "prompt": "Q42 receipt proof"})
	var childStarts atomic.Int32
	parentReceipts := make(chan []string, 1)
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid model request", http.StatusBadRequest)
			return
		}
		var receipts []string
		child := false
		for _, message := range request.Messages {
			if message.Role == "user" && strings.HasPrefix(message.Content, "当前任务："+title+"\n") {
				child = true
			}
			if message.Role == "tool" {
				receipts = append(receipts, message.Content)
			}
		}
		if child {
			if len(receipts) == 0 {
				childStarts.Add(1)
				i95ModelEvents(w, generate, "[DONE]")
			} else {
				i95ModelEvents(w, `{"choices":[{"delta":{"content":"独立凭证 Q42 已复核并交付核验图。"}}]}`, "[DONE]")
			}
			return
		}
		if len(receipts) == 0 {
			i95ModelEvents(w, firstReport, repeatedReport, "[DONE]")
		} else {
			parentReceipts <- receipts
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"原任务继续并已复核余项。"}}]}`, "[DONE]")
		}
	}))
	owner := i95Decode[struct{ Session struct{ ID string } }](t,
		i95HTTP(t, site, "POST", "/api/sessions", map[string]any{"title": "季度凭证处理", "parentId": "main", "draft": false}, 201)).Session.ID
	ownerPath := "/api/sessions/" + owner
	followupAction := func(session, id string, expected int) []byte {
		t.Helper()
		return i95HTTP(t, site, "POST", "/api/actions/session.followups", map[string]string{"sessionId": session, "id": id}, expected)
	}
	readAction := func(session string) []coretask.Followup {
		t.Helper()
		return i95Decode[struct {
			Data struct{ Followups []coretask.Followup }
		}](t, followupAction(session, session, http.StatusOK)).Data.Followups
	}
	if empty := readAction(owner); empty == nil || len(empty) != 0 {
		t.Fatalf("a new session must have a complete, empty followup list: %v", empty)
	}
	plan := i95Decode[struct{ Plan coretask.TaskPlan }](t, i95HTTP(t, site, "POST", ownerPath+"/task-plans",
		coretask.TaskPlanInput{RequestText: "处理季度凭证。" + grant + "。", Steps: []string{"读取凭证", "核对记录", "完成原检查"}}, 201)).Plan
	confirmed := i95Decode[struct{ Tasks []coretask.Task }](t,
		i95HTTP(t, site, "POST", ownerPath+"/task-plans/"+plan.ID+"/confirm", nil, 200)).Tasks
	if len(confirmed) != 1 || confirmed[0].SessionID != owner {
		t.Fatalf("confirmed source task = %+v", confirmed)
	}
	source := confirmed[0]
	select {
	case receipts := <-parentReceipts:
		if len(receipts) != 2 || receipts[0] != receipts[1] || strings.HasPrefix(receipts[0], "Error:") {
			t.Fatalf("the live model did not receive the same successful handoff twice: %q", receipts)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("source model never received the handoff")
	}

	readRelations := func() []coretask.Followup {
		return i95Decode[struct{ Followups []coretask.Followup }](t,
			i95HTTP(t, site, "GET", ownerPath+"/followups", nil, 200)).Followups
	}
	records := readRelations()
	if len(records) != 1 || records[0].SourceTaskID != source.ID || records[0].TaskID == "" || records[0].ChildSessionID == "" {
		t.Fatalf("source must have exactly one actual child relation: %+v", records)
	}
	handoff := records[0]
	childPath := "/api/sessions/" + handoff.ChildSessionID
	taskRoute := childPath + "/tasks/" + handoff.TaskID
	readTask := func(route string) coretask.Task {
		return i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "GET", route, nil, 200)).Task
	}
	var approval chat.Approval
	i95Await(t, "the child task's durable confirmation and scoped image approval", func() bool {
		if task := readTask(taskRoute); task.WaitingReason != "confirmation" {
			return false
		}
		result := i95Decode[struct{ Approvals []chat.Approval }](t,
			i95HTTP(t, site, "GET", "/api/approvals?sessionId="+handoff.ChildSessionID, nil, 200))
		for _, item := range result.Approvals {
			if item.Status == "pending" && item.Tool == "make_image" {
				approval = item
				return true
			}
		}
		return false
	})
	result := i95Decode[struct{ Approval chat.Approval }](t,
		i95HTTP(t, site, "POST", "/api/approvals/"+approval.ID+"?sessionId="+handoff.ChildSessionID,
			map[string]string{"decision": "allow_once"}, 200)).Approval
	if result.Status != "approved" || result.ID != approval.ID {
		t.Fatalf("the real child approval was not accepted: %+v", result)
	}
	var first coretask.Task
	i95Await(t, "the child's terminal receipt after the image approval", func() bool {
		first = readTask(taskRoute)
		return first.EndMessageID != ""
	})
	receipt := i95Decode[struct{ Approval chat.Approval }](t,
		i95HTTP(t, site, "GET", "/api/approvals/"+approval.ID+"?sessionId="+handoff.ChildSessionID, nil, 200)).Approval
	if first.Status != coretask.StatusDone || !strings.Contains(receipt.Result, filename) || strings.HasPrefix(receipt.Result, "Error:") {
		t.Fatalf("the child did not complete an approved image: task=%+v receipt=%+v", first, receipt)
	}
	i95Await(t, "the source task to finish independently", func() bool {
		return readTask(ownerPath+"/tasks/"+source.ID).Status == coretask.StatusDone
	})
	readFile := func() (string, []byte) {
		files := i95Decode[struct {
			Files []struct{ ID, Name, DownloadURL string }
		}](t,
			i95HTTP(t, site, "GET", childPath+"/files", nil, 200)).Files
		var id string
		var data []byte
		for _, file := range files {
			if file.Name != filename {
				continue
			}
			if id != "" || file.ID == "" {
				t.Fatalf("unexpected duplicate or invalid real delivery: %+v", files)
			}
			id = file.ID
			data = i95HTTP(t, site, "GET", file.DownloadURL, nil, 200)
		}
		if _, err := png.Decode(bytes.NewReader(data)); err != nil {
			t.Fatalf("the child pane did not lead to real image bytes %q: %v", id, err)
		}
		return id, data
	}
	fileID, before := readFile()
	var eventKey string
	if err := site.db.QueryRow(t.Context(), "SELECT event_key FROM session_followups WHERE id=?", handoff.ID).Scan(&eventKey); err != nil {
		t.Fatal(err)
	}
	sourcePrefix := fmt.Sprintf("task/%s/%d/", source.ID, source.Attempt)
	eventID, matches := strings.CutPrefix(eventKey, sourcePrefix)
	if !matches || !strings.HasPrefix(eventID, fmt.Sprintf("%s/%d/0/", source.ID, source.Attempt)) {
		t.Fatalf("handoff did not retain the actual source step and attempt: %q", eventKey)
	}

	cfg := site.cfg
	site.Server.Close()
	if err := site.app.Close(); err != nil {
		t.Fatal(err)
	}
	site = i95OpenSite(t, cfg)
	// Re-deliver the actual step-zero progress event using the dispatcher port.
	// The public API has no endpoint to forge model progress. All evidence,
	// ownership, tools and results above were created by the live application.
	replay := coretask.FollowupRequest{
		SourceSessionID: owner, SourceTaskID: source.ID, Attempt: source.Attempt,
		EventID:  eventID,
		IssueKey: issue, Title: title, Summary: summary, Authorized: true, AuthorizationText: grant,
	}
	worker := i95WorkflowService(t, site)
	var group sync.WaitGroup
	const deliveries = 4
	results := make([]coretask.Followup, deliveries)
	failures := make([]error, deliveries)
	for index := range results {
		group.Add(1)
		go func() {
			defer group.Done()
			results[index], failures[index] = worker.ProposeFollowup(t.Context(), replay)
		}()
	}
	group.Wait()
	for index, item := range results {
		if failures[index] != nil || item != handoff {
			t.Fatalf("replay %d changed origin or child task: %+v / %v", index, item, failures[index])
		}
	}
	afterID, after := readFile()
	recovered := readTask(taskRoute)
	if records = readRelations(); len(records) != 1 || records[0] != handoff || childStarts.Load() != 1 ||
		recovered.ID != first.ID || recovered.Attempt != first.Attempt || recovered.EndMessageID != first.EndMessageID ||
		fileID != afterID || !bytes.Equal(before, after) {
		t.Fatalf("restart or replay duplicated or replaced a settled child: %v / %+v / %d / %s", records, recovered, childStarts.Load(), afterID)
	}
	childRelations := i95Decode[struct{ Followups []coretask.Followup }](t,
		i95HTTP(t, site, "GET", childPath+"/followups", nil, http.StatusOK)).Followups
	for session, direct := range map[string][]coretask.Followup{owner: records, handoff.ChildSessionID: childRelations} {
		fromAction := readAction(session)
		if len(fromAction) != 1 || len(direct) != 1 || fromAction[0] != handoff || direct[0] != handoff {
			t.Fatalf("read action did not return the same settled relation in %s: %v / %v", session, fromAction, direct)
		}
	}
	if unrelated := readAction("main"); len(unrelated) != 0 {
		t.Fatalf("a non-participating session received followup data: %v", unrelated)
	}
	followupAction("main", owner, http.StatusNotFound)
	var approvals, effects, endReceipts int
	if err := site.db.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM approvals WHERE task_id=? AND tool='make_image' AND dispatch_state='done'),
		(SELECT count(*) FROM task_artifacts WHERE task_id=? AND name=?),
		(SELECT count(*) FROM messages WHERE task_id=? AND text LIKE '任务结束：%')`,
		handoff.TaskID, handoff.TaskID, filename, handoff.TaskID).Scan(&approvals, &effects, &endReceipts); err != nil ||
		approvals != 1 || effects != 1 || endReceipts != 1 {
		t.Fatalf("the settled child must have one approval, generation and terminal receipt: %d %d %d (%v)", approvals, effects, endReceipts, err)
	}
	t.Logf("source=%s attempt=%d relation=%s child=%s task=%s approval=%s delivery=%s bytes=%d replay=%d", source.ID,
		source.Attempt, handoff.ID, handoff.ChildSessionID, handoff.TaskID, approval.ID, fileID, len(after), deliveries)
}
