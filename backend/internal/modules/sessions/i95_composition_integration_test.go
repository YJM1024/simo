package sessions

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	coreagent "simo/internal/core/agent"
	"simo/internal/core/eventlog"
	corememory "simo/internal/core/memory"
	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

func TestIntegrationI95TaskCompletionRetainsEvidenceAcrossMemoryWriteFailure(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	session := a.create(t, "main", "仓库复核", false)
	a.tasks.StartDelay, a.tasks.RunDelay = 0, 0
	i95StartModule(t, a.memory)
	i95StartModule(t, a.tasks)
	frames, unsubscribe := a.journal.Subscribe(t.Context())
	defer unsubscribe()
	a.exec(t, `CREATE TRIGGER reject_task_memory BEFORE INSERT ON memory_items WHEN NEW.content LIKE '%装运箱号%'
		BEGIN SELECT RAISE(ABORT, 'memory store unavailable for task evidence'); END`)

	waitTask := func(title string) (coretask.Task, eventlog.Event) {
		t.Helper()
		task, err := a.tasks.Create(t.Context(), coretask.NewTask{Title: title, SessionID: session.ID})
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.NewTimer(6 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case frame := <-frames:
				if frame.Type != eventlog.TypeTaskUpdated {
					continue
				}
				var update struct{ ID, Status string }
				if err := json.Unmarshal(frame.Payload, &update); err != nil {
					t.Fatal(err)
				}
				if update.ID == task.ID && update.Status == "done" {
					return task, frame
				}
			case <-deadline.C:
				t.Fatalf("real task %s did not persist its completion event", task.ID)
			}
		}
	}
	blocked, completion := waitTask("装运箱号复核")
	healthy, _ := waitTask("出库交付确认")
	remembered := func(task coretask.Task) []corememory.Item {
		t.Helper()
		path := "/api/memory/items?scope=" + url.QueryEscape("task:"+task.ID)
		var result struct{ Items []corememory.Item }
		a.request(t, http.MethodGet, path, "", http.StatusOK, &result)
		return result.Items
	}
	awaitMemory := func(task coretask.Task) corememory.Item {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for {
			rows := remembered(task)
			if len(rows) == 1 {
				return rows[0]
			}
			if time.Now().After(deadline) {
				t.Fatalf("healthy memory did not materialize for %s: %+v", task.ID, rows)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	later := awaitMemory(healthy)
	if later.Content != "任务完成："+healthy.Title || len(later.Refs) != 1 || later.Refs[0] != healthy.ID || len(remembered(blocked)) != 0 {
		t.Fatalf("failed candidate prevented unrelated task evidence or published an incomplete item: %+v", later)
	}
	var saved struct{ Task coretask.Task }
	a.request(t, http.MethodGet, "/api/tasks/"+blocked.ID+"?sessionId="+url.QueryEscape(session.ID), "", http.StatusOK, &saved)
	if saved.Task.Status != "done" || saved.Task.ID != blocked.ID || len(saved.Task.Artifacts) == 0 {
		t.Fatalf("memory write failure damaged the authoritative task record or delivery: %+v", saved)
	}
	a.exec(t, `DROP TRIGGER reject_task_memory`)
	recorded, err := a.journal.Replay(t.Context(), completion.ID-1)
	if err != nil || len(recorded) == 0 || recorded[0].ID != completion.ID || recorded[0].Type != eventlog.TypeTaskUpdated {
		t.Fatalf("completion cannot be recovered from the durable input journal: %+v / %v", recorded, err)
	}
	if _, err := a.journal.Append(t.Context(), recorded[0].Type, json.RawMessage(recorded[0].Payload)); err != nil {
		t.Fatal(err)
	}
	repaired := awaitMemory(blocked)
	if repaired.Content != "任务完成："+blocked.Title || len(repaired.Refs) != 1 || repaired.Refs[0] != blocked.ID ||
		i95RowCount(t, a, `SELECT count(*) FROM memory_candidates WHERE item_id=?`, repaired.ID) != 1 {
		t.Fatalf("event replay did not preserve the scope and attribution of task evidence: %+v", repaired)
	}
	// Older completion events could omit the title and still carry usable evidence.
	const historicalID = "legacy-warehouse-review"
	if _, err := a.journal.Append(t.Context(), eventlog.TypeTaskUpdated, map[string]any{
		"id": historicalID, "status": "done", "summary": "  库位目录核对完毕  ",
	}); err != nil {
		t.Fatal(err)
	}
	historical := awaitMemory(coretask.Task{ID: historicalID})
	if historical.Content != "任务完成：后台任务；库位目录核对完毕" ||
		len(historical.Refs) != 1 || historical.Refs[0] != historicalID ||
		len(remembered(blocked)) != 1 || len(remembered(healthy)) != 1 {
		t.Fatalf("legacy completion was inaccessible or changed active task evidence: %+v", historical)
	}
}

func TestIntegrationI95TaskReadsMemoryAfterRecovery(t *testing.T) {
	t.Setenv("SIMO_MEMORY_V3", "on")
	t.Setenv("SIMO_RECALL_VECTOR", "0")
	t.Setenv("SIMO_TASK_EXECUTOR", "simo")
	model := llm.NewMockWithScripts(
		llm.MockScript{Deltas: []string{"当前核查已经完成，回执已记录。"}},
		llm.MockScript{Deltas: []string{"复核已经完成，已保存对应回执。"}},
	)
	a := i95OpenSessionsWithProvider(t, t.TempDir(), model)
	owner := a.create(t, "main", "工作台核对", false)
	neighbor := a.create(t, "main", "独立财务核对", false)
	const subject = "SealAudit"
	const authorized = subject + " 使用盖章验收凭证 SC-911"
	const private = subject + " 邻居的内部备忘编号 PRIV-44"
	for _, candidate := range []corememory.Candidate{
		{Scope: "global", Content: authorized, Refs: []string{"original:signoff"}},
		{Scope: "domain:session-" + neighbor.ID, Content: private, OwnerAgent: "agent:simo", Sensitivity: "sensitive"},
	} {
		if value, err := a.memory.Submit(t.Context(), candidate); err != nil || value.Item.ID == "" {
			t.Fatalf("real memory input was not persisted: %+v / %v", value, err)
		}
	}
	a.tasks.StartDelay, a.tasks.RunDelay = 0, 0
	a.tasks.SetExecutor(a.chat)
	i95StartModule(t, a.tasks)
	events, unsubscribe := a.journal.Subscribe(t.Context())
	defer unsubscribe()
	run := func(want string) coretask.Task {
		t.Helper()
		cursor, err := a.journal.LatestID(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		created, err := a.tasks.Create(t.Context(), coretask.NewTask{Title: subject, SessionID: owner.ID})
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case frame, open := <-events:
				if !open {
					t.Fatal("journal closed before receiving task result")
				}
				var update struct{ ID, Status string }
				if frame.Type != eventlog.TypeTaskUpdated || json.Unmarshal(frame.Payload, &update) != nil ||
					update.ID != created.ID || update.Status != "done" {
					continue
				}
				var visible struct{ Task coretask.Task }
				a.request(t, http.MethodGet, "/api/tasks/"+created.ID+"?sessionId="+url.QueryEscape(owner.ID), "", 200, &visible)
				if visible.Task.Status != "done" || !strings.Contains(visible.Task.Summary, want) {
					t.Fatalf("memory lookup failure prevented the actual task report: %+v", visible.Task)
				}
				return visible.Task
			case <-deadline.C:
				var durable struct{ Task coretask.Task }
				a.request(t, http.MethodGet, "/api/tasks/"+created.ID+"?sessionId="+url.QueryEscape(owner.ID), "", http.StatusOK, &durable)
				persisted, replayErr := a.journal.Replay(t.Context(), cursor)
				var taskEvents []string
				for _, event := range persisted {
					var payload struct{ ID, Status string }
					if event.Type == eventlog.TypeTaskUpdated && json.Unmarshal(event.Payload, &payload) == nil && payload.ID == created.ID {
						taskEvents = append(taskEvents, fmt.Sprintf("%d:%s", event.ID, payload.Status))
					}
				}
				requests := model.Requests()
				t.Fatalf("task %s did not complete within 5s: durable status=%s display=%s attempt=%d progress=%d summary=%q fail=%q; model requests=%d; persisted task.updated=%v (replay err=%v)",
					created.ID, durable.Task.Status, durable.Task.DisplayStatus, durable.Task.Attempt, durable.Task.Progress,
					durable.Task.Summary, durable.Task.FailReason, len(requests), taskEvents, replayErr)
			}
		}
	}
	a.exec(t, `ALTER TABLE memory_items RENAME COLUMN version TO unreadable_legacy_version`)
	first := run("当前核查已经完成")
	a.exec(t, `ALTER TABLE memory_items RENAME COLUMN unreadable_legacy_version TO version`)
	second := run("复核已经完成")
	requests := model.Requests()
	if first.ID == second.ID || len(requests) != 2 {
		t.Fatalf("the two independent tasks issued unexpected model requests: task ids %s / %s, %d requests", first.ID, second.ID, len(requests))
	}
	contextAt := func(i int) string {
		t.Helper()
		var texts []string
		for _, message := range requests[i].Messages {
			if message.Role == "system" {
				texts = append(texts, message.Content)
			}
		}
		return strings.Join(texts, "\n")
	}
	if first, second := contextAt(0), contextAt(1); strings.Contains(first, "相关记忆") ||
		strings.Contains(first, authorized) || strings.Contains(first, private) ||
		!strings.Contains(second, "相关记忆") || !strings.Contains(second, authorized) || strings.Contains(second, private) {
		t.Fatalf("task scope or memory fallback escaped the persisted record: before %q / after %q", first, second)
	}
}

func TestIntegrationI95ChatCorrectionKeepsRawEvidenceAndBothDisputedValues(t *testing.T) {
	t.Setenv("SIMO_MEMORY_CONSOLIDATE_THRESHOLD", "100")
	a := i95OpenSessions(t, t.TempDir())
	i95StartModule(t, a.memory)
	i95StartModule(t, a.chat)
	session := a.create(t, "main", "报告项目代号", false)
	frames, unsubscribe := a.journal.Subscribe(t.Context())
	defer unsubscribe()
	send := func(key, text string) string {
		t.Helper()
		var result struct{ MessageID string }
		a.request(t, http.MethodPost, "/api/chat",
			fmt.Sprintf(`{"sessionId":%q,"clientMutationId":%q,"text":%q}`, session.ID, key, text), http.StatusAccepted, &result)
		if result.MessageID == "" {
			t.Fatal("chat did not return the persisted message identity")
		}
		deadline := time.NewTimer(6 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case frame := <-frames:
				var reply struct{ SessionID string }
				if frame.Type == eventlog.TypeMessageDone && json.Unmarshal(frame.Payload, &reply) == nil && reply.SessionID == session.ID {
					return result.MessageID
				}
			case <-deadline.C:
				t.Fatal("chat did not finish its durable memory action")
			}
		}
	}
	type itemList struct{ Items []map[string]any }
	const firstText = "记住：项目代号是 Orion甲。"
	userMessage := send("new-project-code", firstText)
	var before itemList
	a.request(t, http.MethodGet, "/api/memory/items?type=semantic&q="+url.QueryEscape("项目代号是 Orion甲"), "", 200, &before)
	if len(before.Items) != 1 || before.Items[0]["status"] != "active" {
		t.Fatalf("remember command did not persist its current fact: %#v", before.Items)
	}
	original := before.Items[0]
	const correction = "改成：项目代号是 Vega乙。"
	nextMessage := send("replace-project-code", correction)
	var disputed itemList
	a.request(t, http.MethodGet, "/api/memory/items?type=semantic&status=disputed&q="+url.QueryEscape("项目代号是"), "", 200, &disputed)
	outcomes := map[string]string{}
	for _, item := range disputed.Items {
		outcomes[item["content"].(string)] = item["id"].(string)
	}
	if len(outcomes) != 2 || outcomes["项目代号是 Orion甲"] != original["id"] || outcomes["项目代号是 Vega乙"] == "" ||
		i95RowCount(t, a, `SELECT count(*) FROM conflicts WHERE status='open' AND memory_a=? AND memory_b=?`, original["id"], outcomes["项目代号是 Vega乙"]) != 1 {
		t.Fatalf("correction overwrote the old fact or did not record its second disputed value: %#v", disputed.Items)
	}
	var canonical map[string]any
	a.request(t, http.MethodGet, "/api/memory/canonical/"+original["canonicalRefs"].([]any)[0].(string), "", 200, &canonical)
	if !strings.Contains(fmt.Sprint(canonical), "项目代号是 Orion甲") {
		t.Fatalf("old canonical evidence was rewritten: %#v", canonical)
	}
	for _, source := range []struct{ id, text string }{{userMessage, firstText}, {nextMessage, correction}} {
		deadline := time.Now().Add(4 * time.Second)
		for i95RowCount(t, a, `SELECT count(*) FROM raw_messages WHERE id=? AND text=?`, source.id, source.text) != 1 {
			if time.Now().After(deadline) {
				t.Fatalf("event ingestion lost the immutable raw message %q", source.id)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	var replay struct {
		MessageID  string
		Idempotent bool
	}
	a.request(t, http.MethodPost, "/api/chat",
		fmt.Sprintf(`{"sessionId":%q,"clientMutationId":"replace-project-code","text":%q}`, session.ID, correction), http.StatusAccepted, &replay)
	var after itemList
	a.request(t, http.MethodGet, "/api/memory/items?type=semantic&status=disputed&q="+url.QueryEscape("项目代号是"), "", 200, &after)
	if replay.MessageID != nextMessage || !replay.Idempotent || !reflect.DeepEqual(after, disputed) ||
		i95RowCount(t, a, `SELECT count(*) FROM conflicts`) != 1 {
		t.Fatalf("idempotent chat replay modified accepted evidence: %+v / %#v", replay, after.Items)
	}
	a.server.Close()
	if err := a.chat.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := a.memory.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	unsubscribe()
	a.journal.Close()
	home := filepath.Dir(a.db.Path())
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := i95OpenSessions(t, home)
	i95StartModule(t, reopened.session)
	i95StartModule(t, reopened.memory)
	i95StartModule(t, reopened.chat)
	var restored itemList
	reopened.request(t, http.MethodGet, "/api/memory/items?type=semantic&status=disputed&q="+url.QueryEscape("项目代号是"), "", 200, &restored)
	if !reflect.DeepEqual(restored, disputed) {
		t.Fatalf("reopening the application changed retained disputed evidence: %#v", restored.Items)
	}
	records, err := reopened.journal.Replay(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{}
	for _, event := range records {
		var record struct{ ID, SessionID, Role, Text string }
		if event.Type == eventlog.TypeMessageCreated && json.Unmarshal(event.Payload, &record) == nil &&
			record.SessionID == session.ID && record.Role == "user" {
			sources[record.ID] = record.Text
		}
	}
	if !reflect.DeepEqual(sources, map[string]string{userMessage: firstText, nextMessage: correction}) {
		t.Fatalf("restored event cursor lost either immutable source: %#v", sources)
	}
	var afterRestart struct {
		MessageID  string
		Idempotent bool
	}
	reopened.request(t, http.MethodPost, "/api/chat",
		fmt.Sprintf(`{"sessionId":%q,"clientMutationId":"replace-project-code","text":%q}`, session.ID, correction), http.StatusAccepted, &afterRestart)
	if !afterRestart.Idempotent || afterRestart.MessageID != nextMessage || i95RowCount(t, reopened, `SELECT count(*) FROM conflicts`) != 1 ||
		i95RowCount(t, reopened, `SELECT count(*) FROM raw_messages WHERE session_id=? AND role='user'`, session.ID) != 2 {
		t.Fatalf("retry after reopening re-applied an already committed user correction: %+v", afterRestart)
	}
}

func TestIntegrationI95ConversationAdmissionRetriesAfterTheLastEventCannotCommit(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	i95StartModule(t, a.chat)
	session := a.create(t, "main", "恢复已登记的对话", false)
	const mutation = "journal-late-retry"
	const text = "这份收货清单包含已经核实的留档编号"
	body := fmt.Sprintf(`{"sessionId":%q,"text":%q,"clientMutationId":%q}`, session.ID, text, mutation)
	a.exec(t, `CREATE TRIGGER reject_last_admission_event BEFORE INSERT ON events
		WHEN NEW.type='message.created' AND json_extract(NEW.payload,'$.role')='agent'
			AND json_extract(NEW.payload,'$.sessionId')='`+session.ID+`'
		BEGIN SELECT RAISE(ABORT,'reply journal unavailable'); END`)
	var rejected map[string]any
	a.request(t, http.MethodPost, "/api/chat", body, http.StatusInternalServerError, &rejected)
	if rejected["ok"] != false || rejected["messageId"] != nil ||
		i95RowCount(t, a, `SELECT count(*) FROM turns WHERE session_id=?`, session.ID) != 0 ||
		i95RowCount(t, a, `SELECT count(*) FROM messages WHERE session_id=?`, session.ID) != 0 ||
		i95RowCount(t, a, `SELECT count(*) FROM client_mutations WHERE id=? AND message_id<>''`, mutation) != 0 ||
		i95RowCount(t, a, `SELECT count(*) FROM events WHERE type IN ('message.created','reply.created') AND json_extract(payload,'$.sessionId')=?`, session.ID) != 0 {
		t.Fatalf("late journal failure persisted part of a turn or advertised a reply: %#v", rejected)
	}
	a.exec(t, `DROP TRIGGER reject_last_admission_event`)
	type receipt struct {
		MessageID  string
		Idempotent bool
	}
	var accepted, duplicate receipt
	a.request(t, http.MethodPost, "/api/chat", body, http.StatusAccepted, &accepted)
	a.request(t, http.MethodPost, "/api/chat", body, http.StatusAccepted, &duplicate)
	if accepted.MessageID == "" || !duplicate.Idempotent || duplicate.MessageID != accepted.MessageID ||
		i95RowCount(t, a, `SELECT count(*) FROM turns WHERE session_id=?`, session.ID) != 1 ||
		i95RowCount(t, a, `SELECT count(*) FROM messages WHERE session_id=? AND role='user' AND text=?`, session.ID, text) != 1 {
		t.Fatalf("repaired admission returned a different or duplicated turn: %+v / %+v", accepted, duplicate)
	}
	entries, err := a.journal.Replay(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	var created []eventlog.Event
	for _, entry := range entries {
		if entry.Type != eventlog.TypeMessageCreated && entry.Type != eventlog.TypeReplyCreated {
			continue
		}
		var payload struct{ SessionID string }
		if json.Unmarshal(entry.Payload, &payload) == nil && payload.SessionID == session.ID {
			created = append(created, entry)
		}
	}
	if len(created) != 3 || created[0].Type != eventlog.TypeMessageCreated || created[1].Type != eventlog.TypeReplyCreated ||
		created[2].Type != eventlog.TypeMessageCreated || created[0].ID >= created[1].ID || created[1].ID >= created[2].ID ||
		!strings.Contains(string(created[0].Payload), accepted.MessageID) {
		t.Fatalf("replay lost the atomic admission events or changed their order: %+v", created)
	}
}

func TestIntegrationI95ConsolidationUsesThePersistedOwnerAfterABrokenOwnershipRead(t *testing.T) {
	t.Setenv("SIMO_DEBUG", "1")
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "1")
	t.Setenv("SIMO_MEMORY_CONSOLIDATE_THRESHOLD", "100")
	a := i95OpenSessions(t, t.TempDir())
	i95StartModule(t, a.memory)
	i95StartModule(t, a.chat)
	session := a.create(t, "main", "验收清单偏好", false)
	owner := "/api/sessions/" + session.ID + "/owner"
	a.request(t, http.MethodPut, owner, `{"agentId":"reviewer"}`, http.StatusOK, nil)
	const source = "我习惯用带页码的装运验收清单。"
	sendSource := func(text string) string {
		t.Helper()
		var sent struct{ MessageID string }
		a.request(t, http.MethodPost, "/api/chat", fmt.Sprintf(`{"sessionId":%q,"text":%q}`, session.ID, text), http.StatusAccepted, &sent)
		deadline := time.Now().Add(5 * time.Second)
		for i95RowCount(t, a, `SELECT count(*) FROM raw_messages WHERE id=? AND text=?`, sent.MessageID, text) != 1 {
			if time.Now().After(deadline) {
				t.Fatal("conversation did not persist the raw source on the actual event bus")
			}
			time.Sleep(10 * time.Millisecond)
		}
		return sent.MessageID
	}
	sourceID := sendSource(source)
	const consolidate = "/api/maintenance/memory/consolidate"
	body := fmt.Sprintf(`{"sessionId":%q,"agentId":"agent:simo"}`, session.ID)
	a.exec(t, `ALTER TABLE sessions RENAME COLUMN owner_agent_id TO unavailable_owner`)
	a.request(t, http.MethodPost, consolidate, body, http.StatusInternalServerError, nil)
	if i95RowCount(t, a, `SELECT count(*) FROM memory_consolidated_messages WHERE message_id=?`, sourceID) != 0 ||
		i95RowCount(t, a, `SELECT count(*) FROM memory_consolidation_jobs WHERE session_id=?`, session.ID) != 0 {
		t.Fatal("failed ownership lookup guessed an agent or consumed pending evidence")
	}
	a.exec(t, `ALTER TABLE sessions RENAME COLUMN unavailable_owner TO owner_agent_id`)
	a.request(t, http.MethodPut, owner, `{"agentId":"builder"}`, http.StatusOK, nil)
	type job struct {
		ID, AgentID      string
		SourceMessageIDs []string
	}
	var receipt struct{ Job job }
	a.request(t, http.MethodPost, consolidate, body, http.StatusOK, &receipt)
	if receipt.Job.ID == "" || receipt.Job.AgentID != "agent:builder" ||
		!strings.Contains(strings.Join(receipt.Job.SourceMessageIDs, ","), sourceID) {
		t.Fatalf("manual consolidation used the request or previous owner instead of the persisted owner: %+v", receipt.Job)
	}
	type items struct{ Items []map[string]any }
	var intended, previous items
	a.request(t, http.MethodGet, "/api/memory/agents/builder/memory?limit=-1", "", http.StatusOK, &intended)
	a.request(t, http.MethodGet, "/api/memory/agents/reviewer/memory", "", http.StatusOK, &previous)
	if len(intended.Items) != 1 || intended.Items[0]["content"] != source || intended.Items[0]["subType"] != "preference" ||
		intended.Items[0]["ownerAgent"] != "agent:builder" || len(previous.Items) != 0 ||
		i95RowCount(t, a, `SELECT count(*) FROM agent_memory WHERE agent_id='agent:builder' AND memory_id=?
			AND source_conversation_ids_json=?`, intended.Items[0]["id"], fmt.Sprintf("[%q]", session.ID)) != 1 {
		t.Fatalf("owner-scoped memory projection lost the classified preference or source: %+v / %+v", intended, previous)
	}
	var directory struct{ Agents []map[string]any }
	a.request(t, http.MethodGet, "/api/memory/agents", "", http.StatusOK, &directory)
	found := false
	for _, agent := range directory.Agents {
		if agent["id"] == "builder" && agent["ownerAgent"] == "agent:builder" && agent["memoryCount"] == float64(1) {
			found = true
		}
	}
	if !found {
		t.Fatalf("memory agent directory diverged from the successful source-owner projection: %+v", directory)
	}
	a.request(t, http.MethodPut, owner, `{"agentId":"reviewer"}`, http.StatusOK, nil)
	const newSource = "我习惯用蓝色封套保存签收原件。"
	newID := sendSource(newSource)
	var next struct{ Job job }
	a.request(t, http.MethodPost, consolidate, body, http.StatusOK, &next)
	if next.Job.ID == "" || next.Job.ID == receipt.Job.ID || next.Job.AgentID != "agent:reviewer" ||
		!strings.Contains(strings.Join(next.Job.SourceMessageIDs, ","), newID) ||
		strings.Contains(strings.Join(next.Job.SourceMessageIDs, ","), sourceID) {
		t.Fatalf("subsequent consolidation replayed old ownership or source markers: %+v", next.Job)
	}
	var list struct{ Jobs []job }
	a.request(t, http.MethodGet, "/api/memory/consolidation?sessionId="+session.ID, "", http.StatusOK, &list)
	jobOwners := map[string]string{}
	for _, j := range list.Jobs {
		jobOwners[j.ID] = j.AgentID
	}
	var retained, changed items
	a.request(t, http.MethodGet, "/api/memory/agents/builder/memory", "", http.StatusOK, &retained)
	a.request(t, http.MethodGet, "/api/memory/agents/reviewer/memory", "", http.StatusOK, &changed)
	if len(retained.Items) != 1 || retained.Items[0]["id"] != intended.Items[0]["id"] ||
		len(changed.Items) != 1 || changed.Items[0]["content"] != newSource ||
		jobOwners[receipt.Job.ID] != "agent:builder" || jobOwners[next.Job.ID] != "agent:reviewer" {
		t.Fatalf("second ownership change rewrote the prior canonical/job provenance: jobs %+v / owner views %+v %+v",
			list.Jobs, retained, changed)
	}
}

func TestIntegrationI95ProcedureProjectionStaysConsistentAcrossMemoryAndActionReaders(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	const scope = "task:archive-procedure"
	const entity = "ent-task-archive-procedure"
	candidate := corememory.Candidate{Scope: scope, Type: "procedural", OwnerAgent: "agent:simo",
		Content: "核验签收号，随后附原件与索引。"}
	written, err := a.memory.Submit(t.Context(), candidate)
	if err != nil || written.Outcome != "accepted" {
		t.Fatalf("procedural source did not persist: %+v / %v", written, err)
	}
	if _, err := a.memory.Submit(t.Context(), corememory.Candidate{Scope: scope, Type: "semantic",
		Content: "仓库签收台已经就绪。", OwnerAgent: "agent:simo"}); err != nil {
		t.Fatal(err)
	}
	const directPath = "/api/memory/pyramid?entityId=" + entity + "&level=2&view=how_to"
	const actionPath = "/api/actions/memory.pyramid"
	args := fmt.Sprintf(`{"entityId":%q,"level":2,"view":"how_to"}`, entity)
	type projected struct{ Nodes []map[string]any }
	read := func(expected int) (projected, projected) {
		t.Helper()
		var api projected
		var action struct{ Data projected }
		a.request(t, http.MethodGet, directPath, "", http.StatusOK, &api)
		a.request(t, http.MethodPost, actionPath, args, http.StatusOK, &action)
		if len(api.Nodes) != expected || len(action.Data.Nodes) != expected {
			t.Fatalf("direct reader and declared action diverged: direct %+v action %+v", api, action.Data)
		}
		return api, action.Data
	}
	direct, fromAction := read(1)
	if direct.Nodes[0]["id"] != fromAction.Nodes[0]["id"] || direct.Nodes[0]["text"] != fromAction.Nodes[0]["text"] ||
		!strings.Contains(fmt.Sprint(fromAction.Nodes[0]["text"]), "[mem:"+written.Item.ID+"@1]") ||
		strings.Contains(fmt.Sprint(fromAction.Nodes[0]["text"]), "签收台已经就绪") {
		t.Fatalf("procedure view included unrelated facts or mismatched its persisted citation: %+v / %+v", direct, fromAction)
	}
	a.exec(t, `ALTER TABLE pyramid_nodes RENAME COLUMN coverage TO unavailable_coverage`)
	var badAPI, badAction map[string]any
	a.request(t, http.MethodGet, directPath, "", http.StatusInternalServerError, &badAPI)
	a.request(t, http.MethodPost, actionPath, args, http.StatusInternalServerError, &badAction)
	if badAPI["ok"] != false || badAction["ok"] != false || badAPI["nodes"] != nil || badAction["data"] != nil {
		t.Fatalf("storage outage was published as a valid empty action: %#v / %#v", badAPI, badAction)
	}
	a.exec(t, `ALTER TABLE pyramid_nodes RENAME COLUMN unavailable_coverage TO coverage`)
	recovered, _ := read(1)
	if !reflect.DeepEqual(recovered, direct) {
		t.Fatalf("restored procedure view changed durable evidence: before %+v, after %+v", direct, recovered)
	}
	if result, err := a.memory.Submit(t.Context(), corememory.Candidate{Scope: scope, Mode: "retract", TargetID: written.Item.ID}); err != nil || result.Outcome != "retracted" {
		t.Fatalf("procedure retraction did not commit: %+v / %v", result, err)
	}
	read(0)
}

func TestIntegrationI95HistoricalEntityCatalogKeepsBothReadPageContracts(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	a.exec(t, `WITH RECURSIVE archive(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM archive WHERE n<52)
		INSERT INTO entities(id,kind,name,canonical_name,owner_agent,status,created_at,updated_at)
		SELECT printf('catalog-%02d',n),'domain',printf('交付柜 %02d',n),printf('Depot %02d',n),'agent:reviewer',
			'active',n,n FROM archive`)
	var action struct {
		Data []map[string]any
	}
	a.request(t, http.MethodPost, "/api/actions/memory.entities", `{"kind":"domain","q":"Depot","limit":200}`, http.StatusOK, &action)
	if len(action.Data) != 50 || action.Data[0]["id"] != "catalog-52" || action.Data[49]["id"] != "catalog-03" {
		t.Fatalf("action facade returned an unbounded or unstable catalog page: %+v", action.Data)
	}
	a.exec(t, `UPDATE entities SET status='archived' WHERE id='catalog-52'`)
	const path = "/api/memory/entities?kind=domain&ownerAgent=agent%3Areviewer&limit=200&q=Depot"
	var catalogue struct {
		Entities []map[string]any
		Total    int
	}
	a.request(t, http.MethodGet, path, "", http.StatusOK, &catalogue)
	if catalogue.Total != 51 || len(catalogue.Entities) != 20 || catalogue.Entities[0]["id"] != "catalog-51" ||
		catalogue.Entities[19]["id"] != "catalog-32" {
		t.Fatalf("legacy active catalog page ignored archive status, total, or configured page defaults: %+v", catalogue)
	}
	a.request(t, http.MethodGet, path+"&includeArchived=true", "", http.StatusOK, &catalogue)
	if catalogue.Total != 52 || len(catalogue.Entities) != 20 || catalogue.Entities[0]["status"] != "archived" {
		t.Fatalf("explicit historical catalog did not show the archived project: %+v", catalogue)
	}
}

func TestIntegrationI95ConversationDerivesPendingPlansFromUserTextBeforeExecution(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	i95StartModule(t, a.chat)
	for _, tc := range []struct {
		name, prompt, source, level, rationale string
		steps, markers, children               int
	}{
		{"one-line numbered", "请整理交付报告：1. 核对客户 2. 复核 3.14 的附件 3. 登记名称 4. 汇总差异 5. 确认版式 6. 标记页码 7. 输出清单 8. 校对成稿", "inline_numbers", "C4", "步数 8≥8 视为跨域", 8, 6, 4},
		{"semicolon order", "请整理交付报告：检查材料；复核数据；登记结果。", "sequence_words", "C2", "顺序词或分号", 3, 1, 0},
		{"spoken order", "请整理交付报告：先核对装箱单，然后比对签收，最后录入索引。", "sequence_words", "C2", "命中 先、然后、最后", 3, 3, 0},
		{"cross module iterative", "请跨模块迭代整理交付报告：\n1. 核对材料\n2. 校对结论\n3. 统一记录", "line_numbers", "C4", "请求标注多轮", 3, 3, 3},
		{"single plain request", "请整理交付报告。", "none", "C0", "无编号或顺序词", 1, 0, 0},
		{"short labels without steps", "请整理交付报告：1. 甲 2. 乙", "none", "C0", "无编号或顺序词", 1, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := a.create(t, "main", tc.name, false)
			frames, cancel := a.journal.Subscribe(t.Context())
			defer cancel()
			body := fmt.Sprintf(`{"sessionId":%q,"text":%q,"clientMutationId":%q}`, session.ID, tc.prompt, tc.name)
			a.request(t, http.MethodPost, "/api/chat", body, http.StatusAccepted, nil)
			var got struct {
				SessionID  string   `json:"session_id"`
				Complexity string   `json:"complexity"`
				Reason     string   `json:"reason"`
				Source     string   `json:"step_source"`
				Count      int      `json:"step_count"`
				Markers    []string `json:"step_markers"`
				PlanID     string   `json:"plan_id"`
			}
			deadline := time.NewTimer(5 * time.Second)
			defer deadline.Stop()
			for got.SessionID != session.ID {
				select {
				case frame := <-frames:
					if frame.Type == eventlog.TypeComplexityClassified {
						if err := json.Unmarshal(frame.Payload, &got); err != nil {
							t.Fatal(err)
						}
					}
				case <-deadline.C:
					t.Fatal("actual conversation did not persist a complexity decision")
				}
			}
			if got.Count != tc.steps || got.Source != tc.source || got.Complexity != tc.level || !strings.Contains(got.Reason, tc.rationale) || len(got.Markers) != tc.markers {
				t.Fatalf("incorrect explanation for %q: %+v", tc.prompt, got)
			}
			if i95RowCount(t, a, `SELECT count(*) FROM tasks WHERE session_id=?`, session.ID) != 0 || i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE parent_id=?`, session.ID) != 0 {
				t.Fatal("planning created runnable work before confirmation")
			}
			if tc.level == "C0" {
				if got.PlanID != "" || i95RowCount(t, a, `SELECT count(*) FROM task_plans WHERE session_id=?`, session.ID) != 0 {
					t.Fatalf("simple request got a pending approval: %+v", got)
				}
				return
			}
			var reply struct{ Plan coretask.TaskPlan }
			path := "/api/sessions/" + session.ID + "/task-plans/" + got.PlanID
			a.request(t, http.MethodGet, path, "", http.StatusOK, &reply)
			if reply.Plan.Status != "pending" || reply.Plan.ChildSessionCount != tc.children || len(reply.Plan.PlanSteps) != tc.steps || reply.Plan.PlanMessageID == "" {
				t.Fatalf("visible durable plan differs from the event decision: %+v", reply.Plan)
			}
			if tc.name == "one-line numbered" && !strings.Contains(reply.Plan.PlanSteps[1], "3.14") {
				t.Fatalf("decimal was treated as another step: %+v", reply.Plan.PlanSteps)
			}
			a.request(t, http.MethodPost, path+"/reject", `{"reason":"暂不执行"}`, http.StatusOK, &reply)
			if reply.Plan.Status != "rejected" || reply.Plan.ID != got.PlanID {
				t.Fatalf("reject changed the durable plan identity: %+v", reply.Plan)
			}
			a.request(t, http.MethodPost, path+"/confirm", ``, http.StatusConflict, nil)
		})
	}
}

func TestIntegrationI95PlanGroupsThreeDeclaredTasksBeforeAllocatingChildren(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	session := a.create(t, "main", "交付材料第三方核验", false)
	base := "/api/sessions/" + session.ID
	const body = `{"title":"并列核验三份材料","tasks":[
		{"title":"核验装箱记录"},{"title":"核验签收时间","steps":["比对签收凭证"]},{"title":"核对归档页码"}]}`
	var created struct {
		Classification       coretask.Classification
		Plan                 coretask.TaskPlan
		RequiresConfirmation bool
	}
	a.request(t, http.MethodPost, base+"/task-plans", body, http.StatusCreated, &created)
	if created.Classification.Complexity != "C4" || created.Classification.StepCount != 3 ||
		!strings.Contains(created.Classification.Reason, "任务数 3≥3 视为跨域") ||
		!created.RequiresConfirmation || created.Plan.ID == "" || created.Plan.ChildSessionCount != 3 || created.Plan.TaskCount != 3 ||
		i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE parent_id=?`, session.ID) != 0 ||
		i95RowCount(t, a, `SELECT count(*) FROM tasks WHERE session_id=?`, session.ID) != 0 {
		t.Fatalf("structured plan did not explain its declared work or created children before authorization: %+v", created)
	}
	path := base + "/task-plans/" + created.Plan.ID
	var pending struct{ Plan coretask.TaskPlan }
	a.request(t, http.MethodGet, path, "", http.StatusOK, &pending)
	if pending.Plan.ID != created.Plan.ID || pending.Plan.Status != "pending" ||
		i95RowCount(t, a, `SELECT count(*) FROM messages WHERE id=? AND session_id=?`, created.Plan.PlanMessageID, session.ID) != 1 {
		t.Fatalf("real plan read and visible card did not preserve its explicit confirmation: %+v", pending)
	}
}

func TestIntegrationI95FollowupRetainsNamedBranchAcrossAQuotedInstructionAndActualGrant(t *testing.T) {
	home, err := os.MkdirTemp("", "i95-branch-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	a := i95OpenSessions(t, home)
	parent := a.create(t, "main", "收货单核验", false)
	eligible := a.create(t, parent.ID, "纸单核对", false)
	neighbor := a.create(t, parent.ID, "附件归档", false)
	const discussion = "“请创建备用子会话”只是纸单流程文档里的例句。不要创建子会话。"
	const grant = "请复用「纸单核对」子会话，只处理纸单，不要新建。"
	a.exec(t, `INSERT INTO messages(id,session_id,role,text,at,status)
		VALUES('review-procedure',?,'user',?,1,'done')`, parent.ID, discussion)
	request := coretask.FollowupRequest{SourceSessionID: parent.ID, SourceMessageID: "review-procedure",
		IssueKey: "paper-receipt", Title: "纸单核对", Summary: "确认原件序号并核录签收时间", ExistingChildID: eligible.ID}
	if result, err := a.tasks.ProposeFollowup(t.Context(), request); err == nil || result.TaskID != "" {
		t.Fatalf("an instruction discussed as text allowed a new delegated operation: %+v / %v", result, err)
	}
	if i95RowCount(t, a, `SELECT count(*) FROM tasks WHERE session_id IN (?,?)`, eligible.ID, neighbor.ID) != 0 {
		t.Fatal("local-only source materialized a child task")
	}
	a.exec(t, `INSERT INTO messages(id,session_id,role,text,at,status)
		VALUES('authorized-review',?,'user',?,2,'done')`, parent.ID, grant)
	request.SourceMessageID, request.AuthorizationText, request.Authorized = "authorized-review", grant, true
	actual, err := a.tasks.ProposeFollowup(t.Context(), request)
	if err != nil || actual.Status != "active" || actual.ChildSessionID != eligible.ID || actual.TaskID == "" {
		t.Fatalf("an explicit named reuse did not preserve the existing authorized branch: %+v / %v", actual, err)
	}
	replayed, err := a.tasks.ProposeFollowup(t.Context(), request)
	if err != nil || replayed.ID != actual.ID || replayed.TaskID != actual.TaskID ||
		i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE parent_id=?`, parent.ID) != 2 ||
		i95RowCount(t, a, `SELECT count(*) FROM tasks WHERE session_id=?`, eligible.ID) != 1 ||
		i95RowCount(t, a, `SELECT count(*) FROM tasks WHERE session_id=?`, neighbor.ID) != 0 {
		t.Fatalf("authorized retry created a new child or crossed to the other existing branch: %+v / %v", replayed, err)
	}
	var task struct{ Task coretask.Task }
	a.request(t, http.MethodGet, "/api/tasks/"+actual.TaskID+"?sessionId="+eligible.ID, "", http.StatusOK, &task)
	if task.Task.ID != actual.TaskID || task.Task.SessionID != eligible.ID {
		t.Fatalf("delegated task receipt did not match the real scoped task reader: %+v", task)
	}
	unrelatedParent := a.create(t, "main", "另一次收货单复核", false)
	unrelatedChild := a.create(t, unrelatedParent.ID, "附件归档", false)
	a.exec(t, `INSERT INTO messages(id,session_id,role,text,at,status) VALUES('confirm-scope',?,'user',?,3,'done')`, unrelatedParent.ID, grant)
	outside := request
	outside.SourceSessionID, outside.SourceMessageID = unrelatedParent.ID, "confirm-scope"
	outside.IssueKey, outside.Title, outside.ExistingChildID = "other-archive", unrelatedChild.Title, unrelatedChild.ID
	if pending, err := a.tasks.ProposeFollowup(t.Context(), outside); err != nil || pending.Status != "pending" ||
		pending.TaskID != "" || pending.ChildSessionID != "" || pending.PlanID == "" ||
		i95RowCount(t, a, `SELECT count(*) FROM tasks WHERE session_id=?`, unrelatedChild.ID) != 0 {
		t.Fatalf("a named, restricted receipt review did not require confirmation for the unrelated task: %+v / %v", pending, err)
	}
}

func TestIntegrationI95AgentDirectoryMatchesPersistedSessionOwnership(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	session := a.create(t, "main", "交给审校核查", false)
	var directory struct{ Agents []coreagent.Info }
	a.request(t, http.MethodGet, "/api/agents", "", http.StatusOK, &directory)
	var reviewer coreagent.Info
	for _, candidate := range directory.Agents {
		if candidate.ID == "reviewer" {
			reviewer = candidate
		}
	}
	if reviewer.ID == "" || len(reviewer.Tools) == 0 {
		t.Fatalf("owner directory did not expose its supported tools: %+v", directory)
	}
	var owner struct{ Agent coreagent.Info }
	path := "/api/sessions/" + session.ID + "/owner"
	a.request(t, http.MethodPut, path, `{"agentId":"reviewer"}`, http.StatusOK, &owner)
	if owner.Agent.ID != reviewer.ID || owner.Agent.Tools[0] != reviewer.Tools[0] ||
		i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=? AND owner_agent_id='reviewer'`, session.ID) != 1 {
		t.Fatalf("stored ownership does not agree with published agent catalog: %+v", owner)
	}
	a.request(t, http.MethodGet, path, "", http.StatusOK, &owner)
	if owner.Agent.Name != reviewer.Name || owner.Agent.Role != reviewer.Role {
		t.Fatalf("later ownership read changed agent identity: %+v", owner)
	}
	a.request(t, http.MethodPut, path, `{"agentId":""}`, http.StatusOK, &owner)
	if owner.Agent.ID != "simo" || i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=? AND owner_agent_id='simo'`, session.ID) != 1 {
		t.Fatalf("reset did not persist the default agent: %+v", owner)
	}
	a.exec(t, `UPDATE sessions SET owner_agent_id='' WHERE id=?`, session.ID)
	a.request(t, http.MethodGet, path, "", http.StatusOK, &owner)
	if owner.Agent.ID != "simo" || i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE id=? AND owner_agent_id=''`, session.ID) != 1 {
		t.Fatalf("legacy missing owner did not display the default independently of its persisted value: %+v", owner)
	}
}

func TestIntegrationI95SessionFilesReadNestedHistoricalDeliveries(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	session := a.create(t, "main", "签字交付历史", false)
	other := a.create(t, "main", "不相关的存档会话", false)
	area, err := a.policy.SessionArea([]string{"main", session.ID}, "output")
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(area, "2025", "closing")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	const expected = "item,total\nverified,42\n"
	content := filepath.Join(folder, "signed.csv")
	if err := os.WriteFile(content, []byte(expected), 0600); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(a.policy.Workspace, content)
	if err != nil {
		t.Fatal(err)
	}
	// An older workspace export stored native Windows separators in the index.
	archivedPath := strings.ReplaceAll(filepath.ToSlash(rel), "/", `\`)
	folderOnly, err := filepath.Rel(a.policy.Workspace, area)
	if err != nil {
		t.Fatal(err)
	}
	a.exec(t, `INSERT INTO task_artifacts(id,task_id,name,rel_path,mime,size,created_at,delivery_kind,storage_scope,workspace_rel_path)
		VALUES('archive-file',?,'signed.csv','signed.csv','text/csv',?,10,'user_delivery','workspace',?),
		('archive-directory',?,'closing','closing','application/octet-stream',0,11,'user_delivery','workspace',?)`,
		"session:"+session.ID, len(expected), archivedPath, "session:"+session.ID, filepath.ToSlash(folderOnly))
	type file struct {
		ID, Name, DownloadURL string
		Source                map[string]string
	}
	var result struct {
		Files []file
		Total int
	}
	a.request(t, http.MethodGet, "/api/sessions/"+session.ID+"/files?kind=workspace", "", 200, &result)
	if result.Total != 1 || len(result.Files) != 1 || result.Files[0].ID != "file-artifact-archive-file" ||
		result.Files[0].Source["path"] != "workspace/"+filepath.ToSlash(rel) || result.Files[0].Source["taskId"] != "session:"+session.ID {
		t.Fatalf("archive index lost a dated delivery or exposed a directory as a file: %+v", result)
	}
	otherFiles := result
	a.request(t, http.MethodGet, "/api/sessions/"+other.ID+"/files?kind=workspace", "", 200, &otherFiles)
	if otherFiles.Total != 0 || len(otherFiles.Files) != 0 {
		t.Fatalf("an independent session listed this workspace archive: %+v", otherFiles)
	}
	response, err := a.server.Client().Get(a.server.URL + result.Files[0].DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if raw, err := io.ReadAll(response.Body); err != nil || response.StatusCode != 200 || string(raw) != expected {
		t.Fatalf("historical archive returned different bytes or unavailable link: %d %q / %v", response.StatusCode, raw, err)
	}
	a.request(t, http.MethodGet, "/api/artifacts/archive-directory/content?source=files", "", http.StatusNotFound, nil)
}

func TestIntegrationI95ImportedExecutorNameUsesDeploymentDefaultForTheNextTask(t *testing.T) {
	t.Setenv("SIMO_TASK_EXECUTOR", "simo")
	a := i95OpenSessions(t, t.TempDir())
	session := a.create(t, "main", "旧版本执行者配置", false)
	a.exec(t, `UPDATE specs SET executor_agent_id='retired-executor',executor_configured=1 WHERE session_id=?`, session.ID)
	a.tasks.StartDelay, a.tasks.RunDelay = 0, 0
	i95StartModule(t, a.tasks)
	frames, unsubscribe := a.journal.Subscribe(t.Context())
	defer unsubscribe()
	lastEventID, err := a.journal.LatestID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	created, err := a.tasks.Create(t.Context(), coretask.NewTask{Title: "核查旧存档授权", SessionID: session.ID})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
waiting:
	for {
		select {
		case frame, open := <-frames:
			if !open {
				t.Fatal("event journal closed before the task used its initialized executor")
			}
			if frame.Type != eventlog.TypeTaskUpdated {
				continue
			}
			var task struct{ ID, Status, ExecutorAgentID string }
			if json.Unmarshal(frame.Payload, &task) == nil && task.ID == created.ID && task.Status == "done" {
				if task.ExecutorAgentID != "agent:simo" {
					t.Fatalf("legacy executor overrode the configured runner: %+v", task)
				}
				break waiting
			}
		case <-deadline.C:
			persisted, getErr := a.tasks.Get(t.Context(), created.ID)
			durable, replayErr := a.journal.Replay(t.Context(), lastEventID)
			var taskReceipts []string
			for _, event := range durable {
				if event.Type != eventlog.TypeTaskUpdated {
					continue
				}
				var update struct{ ID, Status, ExecutorAgentID string }
				if json.Unmarshal(event.Payload, &update) == nil && update.ID == created.ID {
					taskReceipts = append(taskReceipts, update.Status+"/"+update.ExecutorAgentID)
				}
			}
			t.Fatalf("the recovered task did not publish completion before deadline: persisted=%+v getErr=%v durableTaskUpdates=%v replayErr=%v", persisted, getErr, taskReceipts, replayErr)
		}
	}
	var persisted struct{ Task coretask.Task }
	a.request(t, http.MethodGet, "/api/tasks/"+created.ID+"?sessionId="+url.QueryEscape(session.ID), "", 200, &persisted)
	if persisted.Task.ExecutorAgentID != "agent:simo" || persisted.Task.Status != "done" ||
		i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=? AND executor_agent_id='retired-executor' AND executor_configured=1`, session.ID) != 1 {
		t.Fatalf("recovering a task rewrote the archived specification or inherited the retired runner: %+v", persisted)
	}
}
