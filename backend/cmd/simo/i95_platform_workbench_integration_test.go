package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	coresession "simo/internal/core/session"
	coretask "simo/internal/core/task"
	"simo/internal/modules/chat"
)

func TestIntegrationWorkflowUsesConfiguredExecutorAndPublishesFromSessionOwner(t *testing.T) {
	t.Setenv("SIMO_TASK_EXECUTOR", "simo")
	site := i95OpenSite(t, i95IsolatedConfig(t))
	taskModule := i95WorkflowService(t, site)
	taskModule.StartDelay, taskModule.RunDelay = 0, 40*time.Millisecond
	t.Setenv("SIMO_BASE_URL", site.URL)
	create := i95Command(t, "session", "create", "--title", "季度复盘工作台", "--json")
	create.require(t, 0, "季度复盘工作台")
	owner := i95Decode[struct{ Data coresession.Session }](t, []byte(create.stdout)).Data
	if owner.ID == "" {
		t.Fatal("session creation did not return an owner scope")
	}
	i95Command(t, "agent", "set-owner", "--session", owner.ID, "--agent", "builder").require(t, 0, "builder")
	// Observe completion even when the first workflow finishes before the
	// POST returns. Only a real HTTP readback can satisfy the assertion.
	stream, unsubscribe := site.events.Subscribe(t.Context())
	defer unsubscribe()
	i95HTTP(t, site, "POST", "/api/chat", map[string]string{
		"sessionId": owner.ID, "text": "mock:workflow 帮我做一次季度复盘。",
	}, 202)

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	fallback := time.NewTicker(250 * time.Millisecond)
	defer fallback.Stop()
	read := func(path string) []byte {
		t.Helper()
		code, body, err := i95HTTPCall(ctx, site, http.MethodGet, path, nil)
		if err != nil || code != http.StatusOK {
			t.Fatalf("read workflow %s: HTTP %d, %v, %s", path, code, err, body)
		}
		return body
	}
	var result coretask.Workflow
	for result.Status != "done" {
		select {
		case <-ctx.Done():
			t.Fatalf("owned workflow did not reach a durable terminal state within 8s: %+v", result)
		case event, open := <-stream:
			if !open {
				t.Fatal("workflow event stream closed before completion")
			}
			if event.Type != eventlog.TypeWorkflowDone {
				continue
			}
		case <-fallback.C:
		}
		workflows := i95Decode[struct{ Workflows []coretask.Workflow }](t, read("/api/workflows?sessionId="+owner.ID)).Workflows
		if len(workflows) == 1 {
			result = i95Decode[struct{ Workflow coretask.Workflow }](t, read("/api/workflows/"+workflows[0].ID)).Workflow
			if result.ID != workflows[0].ID {
				t.Fatalf("workflow detail belongs to %s, list returned %s", result.ID, workflows[0].ID)
			}
		}
	}
	if result.SessionID != owner.ID || result.Progress != 100 || len(result.Tasks) != 3 {
		t.Fatalf("owned workflow = %+v", result)
	}
	i95Await(t, "three durable workflow report events", func() bool {
		var reports int
		if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM events WHERE type='task.report'
			AND json_extract(payload,'$.workflowId')=? AND json_extract(payload,'$.sessionId')=?
			AND json_extract(payload,'$.text') LIKE '【任务汇报】%'`, result.ID, owner.ID).Scan(&reports); err != nil {
			t.Fatal(err)
		}
		return reports == len(result.Tasks)
	})
	history := i95Decode[struct{ Messages []chat.Message }](t, i95HTTP(t, site, "GET", "/api/messages?sessionId="+owner.ID, nil, 200)).Messages
	members := make(map[string]coretask.Task, len(result.Tasks))
	for _, task := range result.Tasks {
		if task.Status != coretask.StatusDone || task.ExecutorAgentID != "agent:simo" || task.ReportMessageID == "" || task.EndMessageID == "" {
			t.Fatalf("executor identity or receipts missing: %+v", task)
		}
		members[task.ID] = task
		var reportID string
		if err := site.db.QueryRow(t.Context(), `SELECT json_extract(payload,'$.reportId') FROM events
			WHERE type='task.report' AND json_extract(payload,'$.taskId')=?`, task.ID).Scan(&reportID); err != nil || reportID != task.EndMessageID {
			t.Fatalf("task report did not carry its durable terminal message reference: %q / %v", reportID, err)
		}
	}
	reported := map[string]bool{}
	for _, msg := range history {
		if msg.WorkflowID != result.ID || !strings.HasPrefix(msg.Text, "任务结束：") {
			continue
		}
		if task, own := members[msg.TaskID]; !own || msg.ID != task.EndMessageID || msg.Role != "agent" ||
			msg.AgentID != "builder" || msg.Category != "progress" || msg.SessionID != owner.ID || reported[msg.TaskID] {
			t.Fatalf("report had wrong scope or was repeated: %+v", msg)
		}
		reported[msg.TaskID] = true
	}
	if len(reported) != len(members) {
		t.Fatalf("durable task reporting count = %d, want %d", len(reported), len(members))
	}
	other := i95Decode[struct{ Workflows []coretask.Workflow }](t, i95HTTP(t, site, "GET", "/api/workflows?sessionId=main", nil, 200))
	if len(other.Workflows) != 0 {
		t.Fatalf("owner workflow appeared in the root session: %+v", other)
	}
}

func TestIntegrationCLIRetryingRenameKeepsOneTargetWhileCreateAllocatesSeparateSessions(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	t.Setenv("SIMO_BASE_URL", site.URL)
	var pair [2]coresession.Session
	const original = "交割备忘录"
	for i := range pair {
		out := i95Command(t, "session", "create", "--title", original, "--json")
		out.require(t, 0, original)
		pair[i] = i95Decode[struct{ Data coresession.Session }](t, []byte(out.stdout)).Data
	}
	if pair[0].ID == "" || pair[1].ID == "" || pair[0].ID == pair[1].ID {
		t.Fatalf("independent CLI creates shared identity: %+v", pair)
	}
	const newTitle = "当月交割备忘录"
	for range 2 {
		out := i95Command(t, "session", "rename", "--id", pair[0].ID, "--title", newTitle, "--json")
		out.require(t, 0, newTitle)
		renamed := i95Decode[struct{ Data coresession.Session }](t, []byte(out.stdout)).Data
		if renamed.ID != pair[0].ID || renamed.Title != newTitle {
			t.Fatalf("same-value rename returned a different resource: %+v", renamed)
		}
	}
	list := i95Decode[struct{ Sessions []coresession.Session }](t, i95HTTP(t, site, "GET", "/api/sessions", nil, 200)).Sessions
	expected := map[string]string{pair[0].ID: newTitle, pair[1].ID: original}
	for _, session := range list {
		if title, selected := expected[session.ID]; selected {
			if session.Title != title {
				t.Fatalf("CLI replay changed the wrong native session: %+v", session)
			}
			delete(expected, session.ID)
		}
	}
	if len(expected) != 0 {
		t.Fatalf("HTTP listing lost CLI-created identities: %v", expected)
	}
	var count int
	if err := site.db.QueryRow(t.Context(), "SELECT count(*) FROM sessions WHERE title IN (?,?)", original, newTitle).Scan(&count); err != nil || count != 2 {
		t.Fatalf("renaming duplicated native state: %d / %v", count, err)
	}
}

func TestIntegrationOfflineWorkflowRuntimeReportsAndRecoversStallOrBudgetClosure(t *testing.T) {
	for _, scenario := range []struct {
		name, input, status, checkpoint, recovery, reportKind string
		replyContains                                         []string
		config                                                map[string]int
	}{
		{"stall", "mock:stall", "paused", "stall", "stall_paused", "stall", []string{"停滞", "卡住", "继续等", "人工接手"}, map[string]int{"stallWarnMs": 1000, "stallPauseMs": 2500}},
		{"budget", "mock:budget-burn 拆解任务并推进。", "partial", "breaker", "marked_partial", "final_summary", []string{"预算", "部分完成", "未做"}, map[string]int{"workflowTokenBudget": 1}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var capture i95LogCapture
			logger := slog.New(slog.NewTextHandler(&capture, nil))
			site := i95OpenSiteWithLogger(t, i95IsolatedConfig(t, "-debug"), logger)
			i95WorkflowService(t, site).RunDelay = 25 * time.Millisecond
			session := i95Decode[struct{ Session coresession.Session }](t, i95HTTP(t, site, "POST", "/api/sessions", map[string]any{
				"title": "运行恢复 " + scenario.name, "draft": false,
			}, 201)).Session
			i95HTTP(t, site, "POST", "/api/debug/runtime/config", scenario.config, 200)
			submit := func(text string) {
				t.Helper()
				i95HTTP(t, site, "POST", "/api/chat", map[string]string{"sessionId": session.ID, "text": text}, 202)
			}
			list := func() []coretask.Workflow {
				t.Helper()
				return i95Decode[struct{ Workflows []coretask.Workflow }](t, i95HTTP(t, site, "GET", "/api/workflows?sessionId="+session.ID, nil, 200)).Workflows
			}
			submit(scenario.input)
			var flow coretask.Workflow
			i95Await(t, "the native offline conversation writes its workflow disposition", func() bool {
				items := list()
				if len(items) != 1 || items[0].Status != scenario.status {
					return false
				}
				flow = items[0]
				return true
			})
			i95Await(t, "the owning conversation receives the workflow explanation", func() bool {
				messages := i95Decode[struct{ Messages []chat.Message }](t, i95HTTP(t, site, "GET", "/api/messages?sessionId="+session.ID, nil, 200)).Messages
				for _, message := range messages {
					if message.Role != "agent" || message.Status != chat.StatusDone {
						continue
					}
					matches := true
					for _, word := range scenario.replyContains {
						if !strings.Contains(message.Text, word) {
							matches = false
						}
					}
					if matches && message.SessionID == session.ID {
						return true
					}
				}
				return false
			})
			flow = i95WorkflowHTTP(t, site, flow.ID)
			var opened int
			if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM tasks WHERE workflow_id=? AND report_message_id<>''`, flow.ID).Scan(&opened); err != nil || opened != 0 {
				t.Fatalf("paused or sealed workflow dispatched an unfinished member: %d / %v", opened, err)
			}
			path := "/api/workflows/" + flow.ID
			type checkpoint struct{ ID, Reason string }
			runtime := i95Decode[struct {
				Runtime struct {
					ID, SessionID, Status, StallState, ETAHint, NextAction string
					Checkpoint                                             checkpoint
					Budget                                                 struct{ WorkflowTokenBudget int }
				}
			}](t, i95HTTP(t, site, "GET", path+"/runtime", nil, 200)).Runtime
			if runtime.ID != flow.ID || runtime.SessionID != session.ID || runtime.Status != scenario.status ||
				runtime.Checkpoint.ID == "" || runtime.Checkpoint.Reason != scenario.checkpoint || len(flow.Tasks) != 3 {
				t.Fatalf("runtime view did not preserve the stored workflow checkpoint: %+v / %+v", runtime, flow)
			}
			var logged int
			if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM report_log WHERE session_id=? AND workflow_id=? AND kind=?`,
				session.ID, flow.ID, scenario.reportKind).Scan(&logged); err != nil || logged != 1 {
				t.Fatalf("workflow disposition report count: %d / %v", logged, err)
			}
			if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM recovery_actions WHERE scope='workflow' AND ref_id=? AND action=?`,
				flow.ID, scenario.recovery).Scan(&logged); err != nil || logged != 1 {
				t.Fatalf("workflow recovery ledger count: %d / %v", logged, err)
			}
			if scenario.status == "paused" {
				if runtime.StallState != "paused" || flow.Tasks[0].Status != coretask.StatusPending {
					t.Fatalf("stalled workflows should expose their parked tasks: %+v / %+v", runtime, flow)
				}
				resumeAt := time.Now()
				i95HTTP(t, site, "POST", path+"/resume", nil, 200)
				t.Logf("workflow resume accepted after %s; workflow=%s", time.Since(resumeAt).Round(time.Millisecond), flow.ID)
				var resumed coretask.Workflow
				var previous string
				var polls int
				var slowestPoll time.Duration
				t.Cleanup(func() {
					t.Logf("workflow resume total=%s polls=%d slowest read=%s last=%s",
						time.Since(resumeAt).Round(time.Millisecond), polls, slowestPoll.Round(time.Millisecond), previous)
					if t.Failed() {
						for _, line := range strings.Split(capture.snapshot(), "\n") {
							if strings.Contains(line, "level=WARN") || strings.Contains(line, "level=ERROR") {
								t.Log(line)
							}
						}
					}
				})
				i95AwaitWithin(t, "the exact parked workflow resumes through to completion", 16*time.Second, func() bool {
					requestAt := time.Now()
					resumed = i95WorkflowHTTP(t, site, flow.ID)
					polls++
					slowestPoll = max(slowestPoll, time.Since(requestAt))
					states := make([]string, 0, len(resumed.Tasks))
					for _, task := range resumed.Tasks {
						states = append(states, fmt.Sprintf("%s:%s attempt=%d start=%d finish=%d end=%t waiting=%q error=%q",
							task.ID, task.Status, task.Attempt, task.StartedAt, task.FinishedAt, task.EndMessageID != "", task.WaitingReason, task.FailReason))
					}
					current := resumed.Status + " " + strings.Join(states, " / ")
					if current != previous {
						t.Logf("workflow resume after %s: %s", time.Since(resumeAt).Round(time.Millisecond), current)
						previous = current
					}
					return resumed.Status == "done"
				})
				if len(resumed.Tasks) != len(flow.Tasks) {
					t.Fatalf("resuming stall changed the parked workflow membership: %v", resumed.Tasks)
				}
				for i, done := range resumed.Tasks {
					if done.ID != flow.Tasks[i].ID || done.Attempt != 1 || done.EndMessageID == "" {
						t.Fatalf("resuming stall replaced a parked task: %+v", done)
					}
				}
			} else {
				if runtime.ETAHint != "" || !strings.Contains(runtime.NextAction, "预算不足") || runtime.Budget.WorkflowTokenBudget != 1 {
					t.Fatalf("budget closure reported an active ETA or wrong limit: %+v", runtime)
				}
				for _, item := range flow.Tasks {
					if item.Status != coretask.StatusCancelled || item.Outcome != "dropped" || item.EndMessageID == "" {
						t.Fatalf("budget closure missed an unstarted member: %+v", item)
					}
				}
				i95HTTP(t, site, "POST", "/api/debug/runtime/config", map[string]int{"workflowTokenBudget": 5000}, 200)
				i95HTTP(t, site, "POST", path+"/resume", nil, 200)
				if sealed := i95WorkflowHTTP(t, site, flow.ID); sealed.Status != "partial" || sealed.Tasks[0].EndMessageID != flow.Tasks[0].EndMessageID {
					t.Fatalf("budget change reopened a sealed workflow: %+v", sealed)
				}
				submit("mock:workflow-2 完成预算允许后的验收")
				i95AwaitWithin(t, "a new workflow can complete after the limit changes", 16*time.Second, func() bool {
					for _, candidate := range list() {
						if candidate.ID != flow.ID && candidate.Status == "done" && len(candidate.Tasks) == 2 {
							return true
						}
					}
					return false
				})
			}
		})
	}
}

func TestIntegrationOfflineConversationKeepsItsReplyWhenWorkflowAdmissionFails(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	svc := i95WorkflowService(t, site)
	svc.StartDelay, svc.RunDelay = 0, 20*time.Millisecond
	i95ExecSQL(t, site.db, `CREATE TRIGGER refuse_second_workflow_member BEFORE INSERT ON tasks
		WHEN NEW.workflow_id<>'' AND NEW.order_index=1 BEGIN SELECT RAISE(ABORT,'workflow member unavailable'); END`)
	const input = "mock:workflow 核验本月入账凭证"
	reply := i95SendOfflineTurn(t, site, input)
	if !strings.Contains(reply.Text, "收到你的消息") || strings.Contains(reply.Text, "已拆解") {
		t.Fatalf("conversation claimed a workflow it could not commit: %+v", reply)
	}
	if got := i95Decode[struct{ Workflows []coretask.Workflow }](t, i95HTTP(t, site, "GET", "/api/workflows?sessionId=main", nil, 200)).Workflows; len(got) != 0 {
		t.Fatalf("failed admission published an incomplete workflow: %+v", got)
	}
	for _, query := range []string{
		`SELECT count(*) FROM tasks WHERE workflow_id<>''`,
		`SELECT count(*) FROM events WHERE type IN ('workflow.created','workflow.done','task.created')`,
	} {
		var count int
		if err := site.db.QueryRow(t.Context(), query).Scan(&count); err != nil || count != 0 {
			t.Fatalf("failed admission left durable work or an event: %d / %v", count, err)
		}
	}
	i95ExecSQL(t, site.db, `DROP TRIGGER refuse_second_workflow_member`)
	i95HTTP(t, site, "POST", "/api/chat", map[string]string{"sessionId": "main", "text": input}, 202)
	var completed coretask.Workflow
	i95Await(t, "same conversation can create a complete workflow after repair", func() bool {
		list := i95Decode[struct{ Workflows []coretask.Workflow }](t, i95HTTP(t, site, "GET", "/api/workflows?sessionId=main", nil, 200)).Workflows
		if len(list) != 1 || list[0].Status != "done" {
			return false
		}
		completed = list[0]
		return true
	})
	if len(completed.Tasks) != 3 || completed.SessionID != "main" || completed.Progress != 100 {
		t.Fatalf("repair did not admit the intended work exactly once: %+v", completed)
	}
	for _, member := range completed.Tasks {
		if member.Attempt != 1 || member.EndMessageID == "" {
			t.Fatalf("a rejected admission invented a prior attempt or discarded its final receipt: %+v", member)
		}
	}
}
