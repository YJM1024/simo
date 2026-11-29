package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	coretask "simo/internal/core/task"
)

func TestIntegrationApprovedTaskHandoffRetriesAfterInputLedgerFailureWithoutLeakingParentContext(t *testing.T) {
	const grant = "我授权你在子会话跟进发票核对"
	const parentOnly = "账册内部备注 ZF-MAIN-ONLY"
	const childEvidence = "发票 C-42 的付款日需单独核对"
	arguments, err := json.Marshal(map[string]string{
		"issueKey": "invoice-c42", "title": "发票核对", "summary": childEvidence, "grantQuote": grant,
	})
	if err != nil {
		t.Fatal(err)
	}
	followup := func(id string) string {
		return fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":%q,"type":"function","function":{"name":"follow_up","arguments":%q}}]},"finish_reason":"tool_calls"}]}`, id, arguments)
	}
	var parentCalls, childCalls atomic.Int32
	refused, accepted, childRequest := make(chan string, 1), make(chan string, 1), make(chan string, 1)
	repaired := make(chan struct{})
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid task model request", http.StatusBadRequest)
			return
		}
		var all, lastTool string
		isChild := false
		for _, message := range request.Messages {
			all += message.Content + "\n"
			if message.Role == "user" && strings.HasPrefix(message.Content, "当前任务：发票核对\n") {
				isChild = true
			}
			if message.Role == "tool" {
				lastTool = message.Content
			}
		}
		if isChild {
			if childCalls.Add(1) != 1 {
				http.Error(w, "unexpected duplicate child", http.StatusServiceUnavailable)
				return
			}
			childRequest <- all
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"付款日期已经核对"}}]}`, "[DONE]")
			return
		}
		switch parentCalls.Add(1) {
		case 1:
			i95ModelEvents(w, followup("invoice-first"), "[DONE]")
		case 2:
			refused <- lastTool
			select {
			case <-repaired:
			case <-r.Context().Done():
				return
			}
			i95ModelEvents(w, followup("invoice-retry"), "[DONE]")
		case 3:
			accepted <- lastTool
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"主账核对与独立分工已提交"}}]}`, "[DONE]")
		default:
			http.Error(w, "unexpected duplicate source", http.StatusServiceUnavailable)
		}
	}))
	i95WorkflowService(t, site).StartDelay = 0
	i95ExecSQL(t, site.db, `CREATE TRIGGER reject_active_followup_input BEFORE INSERT ON session_followup_inputs
		BEGIN SELECT RAISE(ABORT,'follow-up input ledger unavailable'); END`)
	const plans = "/api/sessions/main/task-plans"
	plan := i95Decode[struct{ Plan *coretask.TaskPlan }](t, i95HTTP(t, site, "POST", plans, coretask.TaskPlanInput{
		RequestText: "核对季度主账。" + grant + "。" + parentOnly,
		Steps:       []string{"收集主账", "校验记录", "确认剩余单据"},
	}, 201)).Plan
	if plan == nil || plan.Complexity != coretask.ComplexityC2 || plan.Status != coretask.PlanStatusPending {
		t.Fatalf("expected one owner-confirmed source task: %+v", plan)
	}
	admitted := i95Decode[struct{ Tasks []coretask.Task }](t, i95HTTP(t, site, "POST", plans+"/"+plan.ID+"/confirm", nil, 200))
	if len(admitted.Tasks) != 1 || admitted.Tasks[0].SessionID != "main" {
		t.Fatalf("confirmed source tasks = %+v", admitted.Tasks)
	}
	source := admitted.Tasks[0]
	receive := func(channel <-chan string, description string) string {
		t.Helper()
		select {
		case value := <-channel:
			return value
		case <-time.After(8 * time.Second):
			t.Fatalf("did not observe %s", description)
			return ""
		}
	}
	if reason := receive(refused, "tool receipt after refused SQL insert"); !strings.Contains(reason, "follow-up input ledger unavailable") {
		t.Fatalf("native source did not see the durable rejection: %q", reason)
	}
	readRecords := func(session string) []coretask.Followup {
		t.Helper()
		return i95Decode[struct{ Followups []coretask.Followup }](t, i95HTTP(t, site, "GET", "/api/sessions/"+session+"/followups", nil, 200)).Followups
	}
	if records := readRecords("main"); len(records) != 0 || childCalls.Load() != 0 {
		t.Fatalf("rolled-back handoff exposed a destination: %+v / %d", records, childCalls.Load())
	}
	var n int
	if err := site.db.QueryRow(t.Context(), "SELECT count(*) FROM sessions WHERE parent_id='main'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("failed input write left an unapproved child: %d / %v", n, err)
	}
	i95ExecSQL(t, site.db, "DROP TRIGGER reject_active_followup_input")
	close(repaired)
	projection := receive(accepted, "success receipt after the repaired handoff")
	if strings.HasPrefix(projection, "Error:") || !strings.Contains(projection, "发票核对") {
		t.Fatalf("repaired handoff result = %q", projection)
	}
	childPrompt := receive(childRequest, "child model request with scoped evidence")
	if !strings.Contains(childPrompt, childEvidence) || strings.Contains(childPrompt, parentOnly) {
		t.Fatalf("child model request did not honor the approved evidence: %q", childPrompt)
	}
	records := readRecords("main")
	if len(records) != 1 || records[0].Status != "active" || records[0].SourceTaskID != source.ID ||
		records[0].ChildSessionID == "" || records[0].TaskID == "" {
		t.Fatalf("repaired handoff has different authority or repeated side effects: %+v", records)
	}
	record := records[0]
	childPath := "/api/sessions/" + record.ChildSessionID
	i95Await(t, "child task to close the exact receipt", func() bool {
		child := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "GET", childPath+"/tasks/"+record.TaskID, nil, 200)).Task
		return child.Status == coretask.StatusDone && child.Attempt == 1 && child.EndMessageID != ""
	})
	finished := i95ReadTask(t, site, source.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone })
	if finished.Attempt != 1 || parentCalls.Load() != 3 || childCalls.Load() != 1 {
		t.Fatalf("handoff replay changed already approved attempt ownership: %+v / %d / %d", finished, parentCalls.Load(), childCalls.Load())
	}
	if err := site.db.QueryRow(t.Context(), "SELECT count(*) FROM session_followup_inputs WHERE followup_id=?", record.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("complete handoff had wrong durable input count: %d / %v", n, err)
	}
}
