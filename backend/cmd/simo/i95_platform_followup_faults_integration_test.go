package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	coresession "simo/internal/core/session"
	coretask "simo/internal/core/task"
)

func TestIntegrationTaskHandoffWaitsForItsHistoricalSourceAndPolicyToBeReadable(t *testing.T) {
	t.Setenv("SIMO_TASK_MAX_STEPS", "16")
	const grant = "我授权你在子会话跟进发票核对"
	const childTitle = "发票核对"
	const childEvidence = "发票 D-51 的付款日需要查对"
	const parentOnly = "主账仅用备注 D-51-PRIVATE"
	arguments, err := json.Marshal(map[string]string{
		"issueKey": "invoice-d51", "title": childTitle, "summary": childEvidence, "grantQuote": grant,
	})
	if err != nil {
		t.Fatal(err)
	}
	type modelRound struct {
		previousResult string
		frame          chan string
	}
	steps := make(chan modelRound)
	childContext := make(chan string, 2)
	site := i95TaskModelSite(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid test request", http.StatusBadRequest)
			return
		}
		current := modelRound{frame: make(chan string, 1)}
		var context strings.Builder
		child := false
		for _, message := range request.Messages {
			context.WriteString(message.Content + "\n")
			child = child || (message.Role == "user" && strings.HasPrefix(message.Content, "当前任务："+childTitle+"\n"))
			if message.Role == "tool" {
				current.previousResult = message.Content
			}
		}
		if child {
			childContext <- context.String()
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"发票付款日期已核实"}}]}`, "[DONE]")
			return
		}
		select {
		case steps <- current:
		case <-r.Context().Done():
			return
		}
		select {
		case frame := <-current.frame:
			i95ModelEvents(w, frame, "[DONE]")
		case <-r.Context().Done():
		}
	}))
	i95WorkflowService(t, site).StartDelay = 0
	i95ExecSQL(t, site.db, `INSERT INTO messages(id,session_id,role,text,at,status) VALUES
		('old-handoff-row','main','user','上月交付待复查',10,'done'),
		('newer-handoff-row','main','user','季度工作记录',20,'done'),
		('named-local-handoff-row','main','user','停车票整理只在当前会话处理',30,'done')`)
	for _, history := range []struct{ id, title, issue string }{
		{"old-parking", "停车票整理", "parking"}, {"old-expenses", "装修费用归档", "expenses"},
	} {
		child := i95Decode[struct{ Session coresession.Session }](t, i95HTTP(t, site, "POST", "/api/sessions", map[string]any{
			"title": history.title, "parentId": "main", "draft": false,
		}, 201)).Session
		i95ExecSQL(t, site.db, `INSERT INTO session_followups(id,source_session_id,event_key,source_message_id,source_task_id,issue_key,title,summary,child_session_id,status,created_at)
			VALUES (?,'main',?,'','historical-task',?,?, '已归档的独立事项',?,'active',5)`, history.id, history.id, history.issue, history.title, child.ID)
	}
	const plans = "/api/sessions/main/task-plans"
	plan := i95Decode[struct{ Plan *coretask.TaskPlan }](t, i95HTTP(t, site, "POST", plans, coretask.TaskPlanInput{
		RequestText: "核对主账。" + grant + "。" + parentOnly,
		Steps:       []string{"收集原账", "核对编号", "归档剩项"},
	}, 201)).Plan
	if plan == nil || plan.Status != coretask.PlanStatusPending {
		t.Fatalf("reviewable plan was not prepared: %+v", plan)
	}
	admitted := i95Decode[struct{ Tasks []coretask.Task }](t, i95HTTP(t, site, "POST", plans+"/"+plan.ID+"/confirm", nil, 200)).Tasks
	if len(admitted) != 1 {
		t.Fatalf("execution did not receive the confirmed root task: %+v", admitted)
	}
	source := admitted[0]
	receive := func() modelRound {
		t.Helper()
		select {
		case round := <-steps:
			return round
		case <-time.After(10 * time.Second):
			t.Fatal("the real model did not observe the handoff tool result")
			return modelRound{}
		}
	}
	call := func(index int) string {
		return fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"handoff-%d","type":"function","function":{"name":"follow_up","arguments":%q}}]},"finish_reason":"tool_calls"}]}`, index, arguments)
	}
	write := func(sql string, args ...any) { i95ExecSQL(t, site.db, sql, args...) }
	var originalAt int64
	if err := site.db.QueryRow(t.Context(), `SELECT created_at FROM tasks WHERE id=?`, source.ID).Scan(&originalAt); err != nil {
		t.Fatal(err)
	}
	var originalBindings string
	if err := site.db.QueryRow(t.Context(), `SELECT task_ids_json FROM task_plans WHERE id=?`, plan.ID).Scan(&originalBindings); err != nil {
		t.Fatal(err)
	}
	policyView := func(expression string) {
		write(`ALTER TABLE messages RENAME TO saved_handoff_history`)
		write(`ALTER TABLE saved_handoff_history RENAME COLUMN text TO saved_text`)
		write(`CREATE VIEW messages AS SELECT history.*, CASE WHEN history.id='old-handoff-row' THEN ` + expression +
			` ELSE history.saved_text END AS text FROM saved_handoff_history history`)
	}
	restorePolicy := func() {
		write(`DROP VIEW messages`)
		write(`ALTER TABLE saved_handoff_history RENAME COLUMN saved_text TO text`)
		write(`ALTER TABLE saved_handoff_history RENAME TO messages`)
	}
	scopeView := func(expression string) {
		write(`ALTER TABLE session_followups RENAME TO saved_handoff_scopes`)
		write(`ALTER TABLE saved_handoff_scopes RENAME COLUMN issue_key TO saved_issue_key`)
		write(`CREATE VIEW session_followups AS SELECT history.*, CASE WHEN history.id='old-expenses' THEN ` + expression +
			` ELSE history.saved_issue_key END AS issue_key FROM saved_handoff_scopes history`)
	}
	restoreScope := func() {
		write(`DROP VIEW session_followups`)
		write(`ALTER TABLE saved_handoff_scopes RENAME COLUMN saved_issue_key TO issue_key`)
		write(`ALTER TABLE saved_handoff_scopes RENAME TO session_followups`)
	}
	current := receive()
	for i, fault := range []struct {
		name          string
		apply, repair func()
	}{
		{"source task time", func() { write(`UPDATE tasks SET created_at='legacy source time' WHERE id=?`, source.ID) }, func() { write(`UPDATE tasks SET created_at=? WHERE id=?`, originalAt, source.ID) }},
		{"policy row conversion", func() { policyView(`NULL`) }, restorePolicy},
		{"policy cursor evaluation", func() { policyView(`json_extract(history.saved_text,'$.original')`) }, restorePolicy},
		{"named-scope read", func() { write(`ALTER TABLE session_followups RENAME COLUMN created_at TO saved_handoff_created`) }, func() { write(`ALTER TABLE session_followups RENAME COLUMN saved_handoff_created TO created_at`) }},
		{"named-scope row conversion", func() { scopeView(`NULL`) }, restoreScope},
		{"named-scope cursor evaluation", func() { scopeView(`json_extract(history.saved_issue_key,'$.original')`) }, restoreScope},
		{"confirmed plan keys", func() { write(`UPDATE task_plans SET task_ids_json='damaged source keys' WHERE id=?`, plan.ID) }, func() { write(`UPDATE task_plans SET task_ids_json=? WHERE id=?`, originalBindings, plan.ID) }},
		{"existing child lookup", func() { write(`ALTER TABLE sessions RENAME COLUMN title TO saved_handoff_title`) }, func() { write(`ALTER TABLE sessions RENAME COLUMN saved_handoff_title TO title`) }},
		{"child task notice", func() {
			write(`CREATE TRIGGER reject_handoff_task_notice BEFORE INSERT ON messages
				WHEN NEW.category='task' AND NEW.session_id<>'main' AND NEW.text LIKE '发票核对%'
				BEGIN SELECT RAISE(ABORT,'child task notice unavailable'); END`)
		}, func() { write(`DROP TRIGGER reject_handoff_task_notice`) }},
		{"source delivery ledger", func() {
			write(`CREATE TRIGGER reject_handoff_ledger BEFORE INSERT ON session_followups
				WHEN NEW.title='发票核对' BEGIN SELECT RAISE(ABORT,'handoff ledger unavailable'); END`)
		}, func() { write(`DROP TRIGGER reject_handoff_ledger`) }},
	} {
		fault.apply()
		current.frame <- call(i)
		current = receive()
		if !strings.HasPrefix(current.previousResult, "Error:") {
			t.Fatalf("%s produced a handoff without its authoritative data: %q", fault.name, current.previousResult)
		}
		var entries, children int
		if err := site.db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM session_followups),
			(SELECT count(*) FROM sessions WHERE parent_id='main')`).Scan(&entries, &children); err != nil || entries != 2 || children != 2 || len(childContext) != 0 {
			t.Fatalf("%s leaked a phantom handoff: %d entries / %d children / %v", fault.name, entries, children, err)
		}
		fault.repair()
	}
	current.frame <- call(30)
	fulfilled := receive()
	if strings.HasPrefix(fulfilled.previousResult, "Error:") || !strings.Contains(fulfilled.previousResult, childTitle) {
		t.Fatalf("repaired official task handoff did not run: %q", fulfilled.previousResult)
	}
	fulfilled.frame <- `{"choices":[{"delta":{"content":"主账核验与授权事项已经交付"}}]}`
	select {
	case context := <-childContext:
		if !strings.Contains(context, childEvidence) || strings.Contains(context, parentOnly) {
			t.Fatalf("child did not inherit only its approved inputs: %q", context)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the restored handoff never dispatched its child")
	}
	records := i95Decode[struct{ Followups []coretask.Followup }](t, i95HTTP(t, site, "GET", "/api/sessions/main/followups", nil, 200)).Followups
	var child coretask.Followup
	for _, record := range records {
		if record.SourceTaskID == source.ID {
			child = record
		}
	}
	if len(records) != 3 || child.Status != "active" || child.ChildSessionID == "" {
		t.Fatalf("restoration did not commit one durable approved child: %+v", records)
	}
	i95Await(t, "the accepted child commits its own receipt", func() bool {
		path := "/api/sessions/" + child.ChildSessionID + "/tasks/" + child.TaskID
		read := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "GET", path, nil, 200)).Task
		return read.Status == coretask.StatusDone && read.EndMessageID != "" && read.Attempt == 1
	})
}
