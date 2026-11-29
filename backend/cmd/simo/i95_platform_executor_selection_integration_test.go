package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	corememory "simo/internal/core/memory"
	coresession "simo/internal/core/session"
	corespec "simo/internal/core/spec"
	"simo/internal/core/store"
	coretask "simo/internal/core/task"
	"simo/internal/modules/sessions"
	"simo/internal/modules/tasks"
	"simo/internal/platform/config"
	platformlog "simo/internal/platform/log"
	"simo/internal/platform/sqlite"
)

func TestIntegrationTasksUseTheConfiguredExecutorOnTheNativeModelAfterRestart(t *testing.T) {
	for _, environment := range []string{"simo", ""} {
		t.Run("env="+environment, func(t *testing.T) {
			t.Setenv("SIMO_TASK_EXECUTOR", environment)
			t.Setenv("SIMO_MAX_CONCURRENCY", "12")
			type actualRequest struct{ title, executor string }
			observed := make(chan actualRequest, 10)
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request i95ModelRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					http.Error(w, "invalid test request", 400)
					return
				}
				found := actualRequest{executor: "<no persona>"}
				for _, message := range request.Messages {
					for _, line := range strings.Split(message.Content, "\n") {
						if message.Role == "user" && strings.HasPrefix(line, "当前任务：") {
							found.title = strings.TrimPrefix(line, "当前任务：")
						}
						if message.Role == "system" && strings.HasPrefix(line, "本任务负责人：") {
							found.executor = strings.TrimPrefix(line, "本任务负责人：")
						}
					}
				}
				observed <- found
				i95ModelEvents(w, `{"choices":[{"delta":{"content":"假期凭证已清点"}}]}`, "[DONE]")
			}))
			t.Cleanup(model.Close)
			cfg := i95IsolatedConfig(t, "-debug")
			cfg.ModelMode = config.ModelReal
			cfg.LLM.APIKey, cfg.LLM.BaseURL, cfg.LLM.Model = "executor-probe", model.URL, "executor-local"
			site := i95OpenSite(t, cfg)
			svc := i95WorkflowService(t, site)
			svc.StartDelay = time.Hour
			create := func(title, executor string) coresession.Session {
				t.Helper()
				item := i95Decode[struct{ Session coresession.Session }](t, i95HTTP(t, site, "POST", "/api/sessions",
					map[string]any{"title": title, "draft": false}, 201)).Session
				i95HTTP(t, site, "POST", "/api/actions/agent.set-owner", map[string]string{
					"sessionId": item.ID, "id": item.ID, "agentId": "builder",
				}, 200)
				if executor != "" {
					data := i95HTTP(t, site, "POST", "/api/debug/spec/executor", map[string]string{
						"sessionId": item.ID, "agentId": executor,
					}, 200)
					got := i95Decode[struct{ Spec corespec.Spec }](t, data).Spec
					if got.ExecutorAgentID != executor {
						t.Fatalf("persisted spec setting for %s = %+v", item.ID, got)
					}
				}
				return item
			}
			ordinary := create("普通会话", "")
			npc := create("明确 NPC", "agent:task-npc")
			own := create("明确司墨", "agent:simo")
			type scenario struct {
				title          string
				session        coresession.Session
				override       string
				workflow       bool
				id, workflowID string
			}
			cases := []scenario{
				{title: "环境回退", session: ordinary},
				{title: "显式会话 NPC", session: npc},
				{title: "显式会话司墨", session: own},
				{title: "任务覆盖会话 NPC", session: npc, override: "agent:simo"},
				{title: "工作流 NPC", session: npc, workflow: true},
				{title: "工作流司墨", session: own, workflow: true},
			}
			for i := range cases {
				item := &cases[i]
				if item.workflow {
					continue
				}
				reply := i95Decode[coretask.BatchCreateResult](t, i95HTTP(t, site, "POST", "/api/sessions/"+item.session.ID+"/tasks",
					coretask.BatchCreateInput{Mode: "react", Title: item.title}, 201))
				if len(reply.Tasks) != 1 {
					t.Fatalf("task admission: %+v", reply)
				}
				item.id = reply.Tasks[0].ID
				if item.override != "" {
					i95ExecSQL(t, site.db, "UPDATE tasks SET executor_agent_id=? WHERE id=?", item.override, item.id)
				}
			}
			site.Server.Close()
			if err := site.app.Close(); err != nil {
				t.Fatal(err)
			}
			restarted := i95OpenSite(t, cfg)
			recoveredSvc := i95WorkflowService(t, restarted)
			for i := range cases {
				item := &cases[i]
				if !item.workflow {
					continue
				}
				flow, err := recoveredSvc.CreateWorkflow(t.Context(), coretask.NewWorkflow{
					SessionID: item.session.ID, Title: item.title, Tasks: []coretask.NewWorkflowTask{{Key: "member", Title: item.title}},
				})
				if err != nil || len(flow.Tasks) != 1 {
					t.Fatalf("workflow admission: %+v / %v", flow, err)
				}
				item.id, item.workflowID = flow.Tasks[0].ID, flow.ID
			}
			requests := map[string]string{}
			for range cases {
				select {
				case actual := <-observed:
					requests[actual.title] = actual.executor
				case <-time.After(14 * time.Second):
					t.Fatalf("executor requests observed: %v", requests)
				}
			}
			for _, c := range cases {
				var row coretask.Task
				i95Await(t, "finished model task", func() bool {
					row = i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, restarted, "GET", "/api/sessions/"+c.session.ID+"/tasks/"+c.id, nil, 200)).Task
					return row.Status == coretask.StatusDone
				})
				var raw string
				if err := restarted.db.QueryRow(t.Context(), "SELECT executor_agent_id FROM tasks WHERE id=?", c.id).Scan(&raw); err != nil {
					t.Fatal(err)
				}
				want := c.override
				if want == "" {
					switch c.session.ID {
					case own.ID:
						want = corespec.ExecutorSimo
					case npc.ID:
						want = corespec.ExecutorTaskNPC
					default:
						want = corespec.ExecutorTaskNPC
						if environment == "simo" {
							want = corespec.ExecutorSimo
						}
					}
				}
				if raw != c.override || row.ExecutorAgentID != want || row.EndMessageID == "" || row.Attempt != 1 {
					t.Fatalf("%s overwrote its stored override or projected the wrong executor: raw=%q task=%+v want=%s", c.title, raw, row, want)
				}
				legacy := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, restarted, "GET", "/api/tasks/"+c.id+"?sessionId="+c.session.ID, nil, 200)).Task
				if legacy.ID != row.ID || legacy.ExecutorAgentID != want || legacy.EndMessageID != row.EndMessageID {
					t.Fatalf("%s legacy detail disagreed with the scoped task: %+v", c.title, legacy)
				}
				if c.workflowID != "" {
					workflow := i95WorkflowHTTP(t, restarted, c.workflowID)
					if len(workflow.Tasks) != 1 || workflow.Tasks[0].ExecutorAgentID != want {
						t.Fatalf("%s workflow projected a different executor: %+v", c.title, workflow)
					}
				}
				persona := requests[c.title]
				if want == corespec.ExecutorSimo && !strings.Contains(persona, "司墨（simo）") ||
					want == corespec.ExecutorTaskNPC && persona != "<no persona>" {
					t.Fatalf("%s executed with %q, want %s", c.title, persona, want)
				}
				var audited string
				i95Await(t, "terminal task executor audit", func() bool {
					query := `SELECT COALESCE(json_extract(payload,'$.executorAgentId'),'') FROM events
						WHERE type='task.updated' AND json_extract(payload,'$.id')=?
						AND json_extract(payload,'$.status')='done' ORDER BY id DESC LIMIT 1`
					err := restarted.db.QueryRow(t.Context(), query, c.id).Scan(&audited)
					if err != nil && err != sql.ErrNoRows {
						t.Fatal(err)
					}
					return err == nil
				})
				if audited != want {
					t.Fatalf("%s terminal event selected %q, want %q", c.title, audited, want)
				}
			}
			if len(requests) != len(cases) {
				t.Fatalf("model requests did not match case titles: %v", requests)
			}
		})
	}
}

func TestIntegrationExplicitExecutorMigrationDistinguishesOrdinaryDefaultsAndRealSelections(t *testing.T) {
	t.Setenv("SIMO_TASK_EXECUTOR", "simo")
	cfg := i95IsolatedConfig(t)
	legacy, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = legacy.Close() })
	storage := store.New(legacy)
	if err := legacy.Migrate(t.Context(), "core/eventlog", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	sessionModule := sessions.New(storage, platformlog.Discard())
	if err := legacy.Migrate(t.Context(), "sessions", sessionModule.Migrations()[:6]); err != nil {
		t.Fatal(err)
	}
	taskModule := tasks.New(storage, nil, platformlog.Discard(), nil)
	if err := legacy.Migrate(t.Context(), "tasks", taskModule.Migrations()); err != nil {
		t.Fatal(err)
	}
	type historicalChoice struct {
		session, role, audit, want string
		marked                     bool
	}
	choices := []historicalChoice{
		{"ordinary", corespec.ExecutorTaskNPC, `["goal"]`, corespec.ExecutorSimo, false},
		{"selected-npc", corespec.ExecutorTaskNPC, `["executorAgentId"]`, corespec.ExecutorTaskNPC, true},
		{"old-simo", corespec.ExecutorSimo, "", corespec.ExecutorSimo, true},
	}
	for _, item := range choices {
		i95ExecSQL(t, legacy, "INSERT INTO sessions(id,parent_id,title,created_at) VALUES (?,'main',?,1)", item.session, item.session)
		i95ExecSQL(t, legacy, `INSERT INTO specs(id,session_id,status,version,acceptance_keys,evidence,executor_agent_id,created_at,updated_at)
			VALUES (?,?,'draft',2,'[]','[]',?,1,1)`, "spec-"+item.session, item.session, item.role)
		i95ExecSQL(t, legacy, `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at)
			VALUES (?,?,'历史订单','mock','interrupted','',1,1)`, "task-"+item.session, item.session)
		if item.audit != "" {
			i95ExecSQL(t, legacy, `INSERT INTO events(at,type,payload) VALUES (1,'spec.updated',
				json_object('specId',?,'sessionId',?,'changed',json(?),'executorAgentId',?))`, "spec-"+item.session, item.session, item.audit, item.role)
		}
	}
	i95ExecSQL(t, legacy, "INSERT INTO events(at,type,payload) VALUES (2,'spec.updated','malformed legacy payload')")
	i95ExecSQL(t, legacy, "ALTER TABLE events RENAME COLUMN payload TO historical_payload")
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	badStartup, err := buildApp(t.Context(), cfg, platformlog.Discard())
	if badStartup != nil {
		_ = badStartup.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "preserve explicit per-session task executor selection") {
		t.Fatalf("startup accepted an incomplete executor migration: %v", err)
	}
	repair, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repair.Close() })
	var roleColumn, specs int
	if err := repair.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM pragma_table_info('specs') WHERE name='executor_configured'),
		(SELECT count(*) FROM specs WHERE id IN ('spec-ordinary','spec-selected-npc','spec-old-simo'))`).Scan(&roleColumn, &specs); err != nil || roleColumn != 0 || specs != len(choices) {
		t.Fatalf("failed executor migration left partial schema or lost historical selections: %d / %d / %v", roleColumn, specs, err)
	}
	i95ExecSQL(t, repair, "ALTER TABLE events RENAME COLUMN historical_payload TO payload")
	if err := repair.Close(); err != nil {
		t.Fatal(err)
	}
	site := i95OpenSite(t, cfg)
	for _, item := range choices {
		var actual bool
		if err := site.db.QueryRow(t.Context(), "SELECT executor_configured FROM specs WHERE session_id=?", item.session).Scan(&actual); err != nil || actual != item.marked {
			t.Fatalf("legacy selection provenance for %s = %v / %v", item.session, actual, err)
		}
		path := "/api/sessions/" + item.session + "/tasks/task-" + item.session
		read := i95Decode[struct{ Task coretask.Task }](t, i95HTTP(t, site, "GET", path, nil, 200)).Task
		if read.ExecutorAgentID != item.want || read.Status != coretask.StatusInterrupted {
			t.Fatalf("migrated task projected the wrong executor: %+v, want %s", read, item.want)
		}
	}
}

func TestIntegrationUnreadableExecutorAssignmentCannotDispatchAndRetryUsesRecoveredScope(t *testing.T) {
	t.Setenv("SIMO_TASK_EXECUTOR", "simo")
	var requests atomic.Int32
	persona := make(chan string, 1)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid model request", http.StatusBadRequest)
			return
		}
		if requests.Add(1) == 1 {
			persona <- request.Messages[0].Content
		}
		i95ModelEvents(w, `{"choices":[{"delta":{"content":"规格已经核实"}}]}`, "[DONE]")
	}))
	t.Cleanup(model.Close)
	cfg := i95IsolatedConfig(t, "-debug")
	cfg.ModelMode = config.ModelReal
	cfg.LLM.APIKey, cfg.LLM.BaseURL = "executor-outage-fixture", model.URL
	site := i95OpenSite(t, cfg)
	i95WorkflowService(t, site).StartDelay = 0
	i95HTTP(t, site, "POST", "/api/debug/spec/executor", map[string]string{"sessionId": "main", "agentId": corespec.ExecutorTaskNPC}, 200)
	i95ExecSQL(t, site.db, "ALTER TABLE specs RENAME TO unavailable_executor_settings")
	item := i95StartTask(t, site, "读取执行者受限的待核凭证")
	failed := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusFailed && task.EndMessageID != "" })
	if failed.Attempt != 1 || !strings.Contains(failed.FailReason, "读取会话任务执行者失败") || requests.Load() != 0 {
		t.Fatalf("model received a task with unknown execution scope: %+v / %d", failed, requests.Load())
	}
	var wrongRoleEvents int
	if err := site.db.QueryRow(t.Context(), `SELECT count(*) FROM events WHERE type='task.updated'
		AND json_extract(payload,'$.id')=? AND json_extract(payload,'$.status')='failed'
		AND json_extract(payload,'$.executorAgentId') IS NOT NULL`, item.ID).Scan(&wrongRoleEvents); err != nil || wrongRoleEvents != 0 {
		t.Fatalf("failed attempt claimed a resolved executor: %d / %v", wrongRoleEvents, err)
	}
	i95ExecSQL(t, site.db, "ALTER TABLE unavailable_executor_settings RENAME TO specs")
	i95HTTP(t, site, "POST", "/api/sessions/main/tasks/"+item.ID+"/retry", nil, 200)
	done := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone && task.EndMessageID != "" })
	if done.Attempt != 2 || done.ExecutorAgentID != corespec.ExecutorTaskNPC || requests.Load() != 1 {
		t.Fatalf("recovered native dispatch = %+v / %d", done, requests.Load())
	}
	if prompt := <-persona; strings.Contains(prompt, "本任务负责人：") {
		t.Fatalf("configured NPC inherited an unrelated persona: %q", prompt)
	}
}

func TestIntegrationRunningWorkflowRetainsItsExecutorThroughTheFinalReport(t *testing.T) {
	t.Setenv("SIMO_TASK_EXECUTOR", "simo")
	t.Setenv("SIMO_MEMORY_V3", "1")
	started := make(chan i95ModelRequest, 1)
	finish := make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request i95ModelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) == 0 {
			http.Error(w, "invalid model request", http.StatusBadRequest)
			return
		}
		select {
		case started <- request:
		case <-r.Context().Done():
			return
		}
		select {
		case <-finish:
			i95ModelEvents(w, `{"choices":[{"delta":{"content":"已整理会前文件"}}]}`, "[DONE]")
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(model.Close)
	cfg := i95IsolatedConfig(t, "-debug")
	cfg.ModelMode = config.ModelReal
	cfg.LLM.APIKey, cfg.LLM.BaseURL = "workflow-executor-fixture", model.URL
	site := i95OpenSite(t, cfg)
	const title = "Meetingledger"
	const simoMemory = "Meetingledger 使用琥珀封套"
	const npcMemory = "Meetingledger 使用铜色目录"
	var memory corememory.Service
	for _, registered := range site.registry.Modules() {
		if service, ok := registered.(corememory.Service); ok {
			memory = service
			break
		}
	}
	if memory == nil {
		t.Fatal("application did not start its contextual memory service")
	}
	for _, entry := range []struct{ owner, text string }{{"simo", simoMemory}, {"task-npc", npcMemory}, {"builder", "Meetingledger 使用绿色目录"}} {
		result, err := memory.Submit(t.Context(), corememory.Candidate{
			Scope: "domain:agent-" + entry.owner, Content: entry.text, OwnerAgent: "agent:" + entry.owner, Sensitivity: "sensitive",
		})
		if err != nil || result.Outcome != "accepted" {
			t.Fatalf("memory admission for %s: %+v / %v", entry.owner, result, err)
		}
	}
	i95HTTP(t, site, "POST", "/api/actions/agent.set-owner", map[string]string{"sessionId": "main", "id": "main", "agentId": "builder"}, 200)
	setExecutor := func(executor string) {
		t.Helper()
		i95HTTP(t, site, "POST", "/api/debug/spec/executor", map[string]string{"sessionId": "main", "agentId": executor}, 200)
	}
	setExecutor(corespec.ExecutorSimo)
	workflow, err := i95WorkflowService(t, site).CreateWorkflow(t.Context(), coretask.NewWorkflow{
		SessionID: "main", Title: "会议准备", Tasks: []coretask.NewWorkflowTask{{Key: "prepare", Title: title}},
	})
	if err != nil || len(workflow.Tasks) != 1 {
		t.Fatalf("workflow admission: %+v / %v", workflow, err)
	}
	select {
	case request := <-started:
		if len(request.Messages) < 2 || !strings.Contains(request.Messages[0].Content, "本任务负责人：司墨（simo）") ||
			!strings.Contains(request.Messages[1].Content, simoMemory) || strings.Contains(request.Messages[1].Content, "目录") {
			t.Fatalf("running workflow used the wrong initial executor or memory scope: %+v", request.Messages)
		}
	case <-time.After(12 * time.Second):
		t.Fatal("workflow never reached the native model")
	}
	setExecutor(corespec.ExecutorTaskNPC)
	close(finish)
	item := workflow.Tasks[0]
	done := i95ReadTask(t, site, item.ID, func(task coretask.Task) bool {
		return task.Status == coretask.StatusDone && task.EndMessageID != ""
	})
	if done.Attempt != 1 {
		t.Fatalf("executor change restarted the existing attempt: %+v", done)
	}
	var reportedBy string
	i95Await(t, "the terminal task update published after the workflow report", func() bool {
		const query = `SELECT COALESCE(json_extract(update_event.payload,'$.executorAgentId'),'')
			FROM events AS update_event JOIN events AS report_event ON update_event.id > report_event.id
			WHERE update_event.type='task.updated' AND json_extract(update_event.payload,'$.id')=?
			AND json_extract(update_event.payload,'$.status')='done' AND json_extract(update_event.payload,'$.attempt')=1
			AND report_event.type='task.report' AND json_extract(report_event.payload,'$.reportId')=?
			ORDER BY update_event.id LIMIT 1`
		err := site.db.QueryRow(t.Context(), query, item.ID, done.EndMessageID).Scan(&reportedBy)
		if err != nil && err != sql.ErrNoRows {
			t.Fatal(err)
		}
		return err == nil
	})
	if reportedBy != corespec.ExecutorSimo {
		t.Fatalf("the final report attributed the completed attempt to %q rather than %q", reportedBy, corespec.ExecutorSimo)
	}
	next := i95StartTask(t, site, title)
	select {
	case request := <-started:
		if len(request.Messages) < 2 || strings.Contains(request.Messages[0].Content, "本任务负责人：") ||
			!strings.Contains(request.Messages[1].Content, npcMemory) || strings.Contains(request.Messages[1].Content, "琥珀封套") ||
			strings.Contains(request.Messages[1].Content, "绿色目录") {
			t.Fatalf("next task used the wrong executor or memory scope: %+v", request.Messages)
		}
	case <-time.After(12 * time.Second):
		t.Fatal("next task never reached the native model")
	}
	if finished := i95ReadTask(t, site, next.ID, func(task coretask.Task) bool { return task.Status == coretask.StatusDone }); finished.ExecutorAgentID != corespec.ExecutorTaskNPC {
		t.Fatalf("next task did not expose the new effective executor: %+v", finished)
	}
}
