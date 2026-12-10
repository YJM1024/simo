package chat

import (
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"simo/internal/modules/tasks"
	"simo/internal/platform/llm"
	"simo/internal/platform/tokenmeter"
)

func TestIntegrationI95UsageFromCompletedChatAgreesWithDashboardAndDurableHistory(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Reported model usage")
	plain := fiveHTTP(t, mux, "GET", "/api/usage", nil, 200)
	if plain["calls"] != float64(0) || sol30Object(t, plain["total"])["totalTokens"] != float64(0) {
		t.Fatal(plain)
	}
	if before := i95ChatObjectAction(t, mux, "system.usage", nil); sol30Object(t, before["total"])["totalTokens"] != float64(0) {
		t.Fatal(before)
	}
	m.meter = tokenmeter.New()
	const model = "local-fixture-model"
	m.provider = llm.NewMockWithScripts(llm.MockScript{
		Deltas: []string{"@@CATEGORY: consultation\nThis is your finished summary."},
		Usage:  &llm.Usage{PromptTokens: 40, CompletionTokens: 13, ReasoningTokens: 4, TotalTokens: 53, Model: model},
	})
	accepted := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": session, "text": "Summarize the release notes"}, 202)
	if stringArg(accepted, "messageId") == "" {
		t.Fatal(accepted)
	}
	m.wg.Wait()
	assertUsage := func(values map[string]any) {
		t.Helper()
		for key, want := range map[string]float64{"promptTokens": 40, "completionTokens": 13, "reasoningTokens": 4, "totalTokens": 53} {
			if values[key] != want {
				t.Fatalf("%s=%v, want %v in %v", key, values[key], want, values)
			}
		}
	}
	usage := fiveHTTP(t, mux, "GET", "/api/usage", nil, 200)
	if usage["calls"] != float64(1) {
		t.Fatal(usage)
	}
	assertUsage(sol30Object(t, usage["total"]))
	role := sol30Object(t, sol30Object(t, usage["byRole"])["secretary"])
	if role["model"] != model || role["estimated"] != false {
		t.Fatal(role)
	}
	assertUsage(role)
	fromAction := i95ChatObjectAction(t, mux, "system.usage", map[string]any{"sessionId": session})
	if fromAction["calls"] != usage["calls"] || sol30Object(t, fromAction["total"])["estimated"] != false {
		t.Fatal(fromAction)
	}
	assertUsage(sol30Object(t, fromAction["total"]))
	dashboard := fiveHTTP(t, mux, "GET", "/api/metrics?range=7d&tz=UTC", nil, 200)
	assertUsage(sol30Object(t, dashboard["totals"]))
	tables := sol30Object(t, dashboard["tables"])
	modelRow := sol30Object(t, i95ChatItems(t, tables["tokensByModel"], 1)[0])
	if modelRow["model"] != model || modelRow["total"] != float64(53) || modelRow["reasoning"] != float64(4) {
		t.Fatal(modelRow)
	}
	sessionRow := sol30Object(t, i95ChatItems(t, tables["tokensBySession"], 1)[0])
	if sessionRow["sessionId"] != session || sessionRow["total"] != float64(53) {
		t.Fatal(sessionRow)
	}
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events AS e JOIN messages AS m ON m.id=json_extract(e.payload,'$.replyId')
		WHERE e.type=? AND m.session_id=? AND m.status='done' AND m.text LIKE '%finished summary%'
		AND json_extract(e.payload,'$.usage.totalTokens')=53`, 1, eventlog.TypeUsageRecorded, session)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM turn_metrics WHERE session_id=? AND model=? AND total_tokens=53`, 1, session, model)
}

func TestIntegrationI95MetricsKeepsJournalUsageAndSummariesWhenDetailStorageFails(t *testing.T) {
	m, mux := generationSite(t)
	session := i95ChatSession(t, mux, "main", "Metrics recovery owner")
	const dashboard = "/api/metrics/dashboard?range=7d&tz=UTC"
	prior := sol30Object(t, fiveHTTP(t, mux, "GET", dashboard, nil, 200)["sessions"])
	at := time.Now().Add(-time.Hour).UnixMilli()
	i95ChatExec(t, m, `WITH RECURSIVE history(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM history WHERE n<102)
		INSERT INTO sessions(id,parent_id,title,created_at,archived)
		SELECT printf('metric-import-%03d',n),'main',printf('Imported conversation %d',n),?+n,CASE WHEN n%2=0 THEN 1 ELSE 0 END FROM history`, at)
	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\nThe requested review is complete."},
		Usage: &llm.Usage{PromptTokens: 5, CompletionTokens: 3, TotalTokens: 8, Model: "metrics-receipt"}})
	t.Cleanup(m.wg.Wait)
	i95ChatExec(t, m, `CREATE TRIGGER fixture_refuses_turn_metrics BEFORE INSERT ON turn_metrics
		BEGIN SELECT RAISE(ABORT, 'latency detail temporarily unavailable'); END`)
	send := func(text string) {
		t.Helper()
		accepted := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": session, "text": text}, 202)
		id := stringArg(accepted, "messageId")
		if id == "" {
			t.Fatal(accepted)
		}
		m.wg.Wait()
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND session_id=? AND text=?", 1, id, session, text)
	}
	send("Check the first draft")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id=? AND role='agent' AND text='The requested review is complete.' AND status='done'", 1, session)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turn_metrics WHERE session_id=?", 0, session)
	const usageEvents = `SELECT COUNT(*) FROM events e JOIN messages m ON m.id=json_extract(e.payload,'$.replyId')
		WHERE e.type=? AND m.session_id=? AND json_extract(e.payload,'$.usage.totalTokens')=8`
	assertDeliveryCount(t, m, usageEvents, 1, eventlog.TypeUsageRecorded, session)
	missing := fiveHTTP(t, mux, "GET", dashboard, nil, 200)
	if totals := sol30Object(t, missing["totals"]); totals["totalTokens"] != float64(8) || totals["messages"] != float64(2) {
		t.Fatal(totals)
	}
	if info := sol30Object(t, missing["sessions"]); info["total"] != prior["total"].(float64)+102 || info["archived"] != prior["archived"].(float64)+51 {
		t.Fatal(info)
	}
	rows := i95ChatItems(t, sol30Object(t, missing["tables"])["sessions"], 100)
	var newest, oldest map[string]any
	for _, raw := range rows {
		row := sol30Object(t, raw)
		switch row["sessionId"] {
		case "metric-import-102":
			newest = row
		case "metric-import-001":
			oldest = row
		}
	}
	if newest["archived"] != true || newest["title"] != "Imported conversation 102" || oldest != nil {
		t.Fatalf("session detail limit did not keep recent records: newest=%v oldest=%v", newest, oldest)
	}
	i95ChatExec(t, m, "DROP TRIGGER fixture_refuses_turn_metrics")
	send("Check the second draft")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turn_metrics WHERE session_id=? AND total_tokens=8 AND status='done'", 1, session)
	assertDeliveryCount(t, m, usageEvents, 2, eventlog.TypeUsageRecorded, session)
	recovered := sol30Object(t, fiveHTTP(t, mux, "GET", dashboard, nil, 200)["totals"])
	if recovered["totalTokens"] != float64(16) || recovered["messages"] != float64(4) {
		t.Fatal(recovered)
	}
}

func TestIntegrationI95MetricsAndStatsRejectIncompleteDataSourcesThenRecoverExactTotals(t *testing.T) {
	m, mux := generationSite(t)
	worker := m.taskSvc.(*tasks.Module)
	if err := worker.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	// The reports below describe admitted tasks. Keep task execution stopped
	// while feeding the real task service and checking each storage fault, so a
	// task's progress messages cannot race the snapshot or schema changes.
	if err := worker.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	first := i95ChatSession(t, mux, "main", "Forecast review")
	second := i95ChatSession(t, mux, "main", "Risk review")
	model := llm.NewMockWithScripts(llm.MockScript{
		Deltas: []string{"@@CATEGORY: consultation\nReviewed and retained evidence."},
		Usage:  &llm.Usage{PromptTokens: 8, CompletionTokens: 4, ReasoningTokens: 1, TotalTokens: 12, Model: "report-metrics"},
	})
	m.provider = model
	t.Cleanup(m.wg.Wait)
	messages := make(map[string]string)
	taskIDs := make([]string, 0, 2)
	for _, session := range []string{first, second} {
		sent := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": session, "text": "Please review the evidence"}, 202)
		messages[session] = stringArg(sent, "messageId")
		m.wg.Wait()
		task, err := worker.Create(t.Context(), coretask.NewTask{SessionID: session, Title: "Confirm source evidence"})
		if err != nil {
			t.Fatal(err)
		}
		taskIDs = append(taskIDs, task.ID)
	}
	if err := worker.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	archived := i95ChatSession(t, mux, "main", "Previous reporting period")
	i95ChatObjectAction(t, mux, "session.archive", map[string]any{"id": archived})
	now := time.Now()
	stats := "/api/stats?metric=tasks&granularity=day&from=" + url.QueryEscape(now.Add(-time.Hour).Format(time.RFC3339)) +
		"&to=" + strconv.FormatInt(now.Add(time.Minute).UnixMilli(), 10)
	const dashboard = "/api/metrics/dashboard?range=7d&timezone=America%2FNew_York"
	assertSnapshot := func() {
		t.Helper()
		for _, id := range taskIDs {
			task, err := worker.Get(t.Context(), id)
			if err != nil || task.Status != coretask.StatusQueued || task.Attempt != 1 ||
				task.StartedAt != 0 || task.ReportMessageID != "" || task.EndMessageID != "" {
				t.Fatalf("metrics fixture task is no longer an admitted task awaiting dispatch: %+v, err=%v", task, err)
			}
		}
		metrics := fiveHTTP(t, mux, "GET", dashboard, nil, 200)
		totals := sol30Object(t, metrics["totals"])
		if metrics["timezone"] != "America/New_York" || totals["messages"] != float64(4) || totals["totalTokens"] != float64(24) || totals["reasoningTokens"] != float64(2) {
			t.Fatal(metrics)
		}
		if sessions := sol30Object(t, metrics["sessions"]); sessions["archived"] != float64(1) {
			t.Fatal(sessions)
		}
		taskStats := fiveHTTP(t, mux, "GET", stats, nil, 200)
		if totals := sol30Object(t, taskStats["totals"]); totals["tasks"] != float64(2) || totals["messages"] != float64(4) {
			t.Fatal(totals)
		}
		series, ok := taskStats["buckets"].([]any)
		if !ok || len(series) == 0 {
			t.Fatal(taskStats)
		}
		var summed float64
		for _, bucket := range series {
			value := sol30Object(t, bucket)
			if value["value"] != value["tasks"] {
				t.Fatal(value)
			}
			summed += value["value"].(float64)
		}
		if summed != 2 {
			t.Fatal(series)
		}
	}
	assertSnapshot()
	for _, table := range []string{"turn_metrics", "events", "messages", "tasks", "sessions"} {
		i95ChatExec(t, m, "ALTER TABLE "+table+" RENAME TO temporary_metrics_source")
		if failed := fiveHTTP(t, mux, "GET", dashboard, nil, 500); failed["totals"] != nil {
			t.Fatal(failed)
		}
		i95ChatExec(t, m, "ALTER TABLE temporary_metrics_source RENAME TO "+table)
	}
	var duration int64
	if err := m.store.QueryRow(t.Context(), "SELECT duration_ms FROM turn_metrics WHERE session_id=?", second).Scan(&duration); err != nil {
		t.Fatal(err)
	}
	i95ChatExec(t, m, "UPDATE turn_metrics SET duration_ms='invalid stored duration' WHERE session_id=?", second)
	fiveHTTP(t, mux, "GET", dashboard, nil, 500)
	fiveHTTP(t, mux, "GET", stats, nil, 500)
	i95ChatExec(t, m, "UPDATE turn_metrics SET duration_ms=? WHERE session_id=?", duration, second)
	i95ChatExec(t, m, "UPDATE messages SET at=at+0.5 WHERE id=?", messages[second])
	fiveHTTP(t, mux, "GET", dashboard, nil, 500)
	fiveHTTP(t, mux, "GET", stats, nil, 500)
	i95ChatExec(t, m, "UPDATE messages SET at=CAST(at AS INTEGER) WHERE id=?", messages[second])
	i95ChatExec(t, m, "UPDATE tasks SET attempt='unreadable historic attempt' WHERE session_id=?", second)
	fiveHTTP(t, mux, "GET", dashboard, nil, 500)
	i95ChatExec(t, m, "UPDATE tasks SET attempt=1 WHERE session_id=?", second)
	i95ChatExec(t, m, "UPDATE sessions SET archived='unreadable historic state' WHERE id=?", archived)
	fiveHTTP(t, mux, "GET", dashboard, nil, 500)
	i95ChatExec(t, m, "UPDATE sessions SET archived=1 WHERE id=?", archived)
	var finalUsage int64
	if err := m.store.QueryRow(t.Context(), "SELECT MAX(id) FROM events WHERE type=?", eventlog.TypeUsageRecorded).Scan(&finalUsage); err != nil {
		t.Fatal(err)
	}
	i95ChatExec(t, m, "ALTER TABLE events RENAME TO original_metric_events")
	for _, fault := range []string{"NULL", "json_extract('unreadable historical record','$.usage')"} {
		i95ChatExec(t, m, "CREATE VIEW events AS SELECT id,at,type,CASE WHEN id="+strconv.FormatInt(finalUsage, 10)+" THEN "+fault+" ELSE payload END AS payload FROM original_metric_events")
		if invalid := fiveHTTP(t, mux, "GET", dashboard, nil, 500); invalid["totals"] != nil {
			t.Fatal(invalid)
		}
		i95ChatExec(t, m, "DROP VIEW events")
	}
	i95ChatExec(t, m, "ALTER TABLE original_metric_events RENAME TO events")
	assertSnapshot()
}

func TestIntegrationI95ChatUpgradeHidesLegacyControlsAndBackfillsUsageTransactionally(t *testing.T) {
	db, m, journal := preparedPlatformMetricsDB(t, 18)
	ctx := t.Context()
	at := time.Now().Add(-time.Hour).UnixMilli()
	for _, message := range []struct{ id, role, text string }{
		{"legacy-card", "user", "[卡片操作]确认"},
		{"legacy-tool", "system", "[tool]previous result"},
		{"legacy-user", "user", "Please keep my historical note"},
		{"legacy-reply", "agent", "Here is your historical note"},
		{"live-reply", "agent", "Already counted by live metrics"},
	} {
		platformFixtureExec(t, db, "INSERT INTO messages(id,session_id,role,text,at,status) VALUES(?,'main',?,?,?,'done')",
			message.id, message.role, message.text, at)
	}
	if err := db.Migrate(ctx, m.ID(), m.Migrations()[:20]); err != nil {
		t.Fatal(err)
	}
	platformFixtureExec(t, db, `INSERT INTO turn_metrics(turn_id,session_id,reply_id,status,started_at,finished_at,prompt_tokens,completion_tokens,total_tokens)
		VALUES('live-metric','main','live-reply','done',?,?,8,3,11)`, at, at+10)
	for _, event := range []struct {
		reply                                string
		prompt, completion, reasoning, total int
	}{
		{"live-reply", 8, 3, 0, 11},
		{"legacy-reply", 10, 5, 2, 15},
		{"old-no-message", 6, 3, 1, 0},
		{"", 22, 18, 0, 40},
	} {
		if _, err := journal.Append(ctx, eventlog.TypeUsageRecorded, map[string]any{"replyId": event.reply, "usage": map[string]any{
			"promptTokens": event.prompt, "completionTokens": event.completion, "reasoningTokens": event.reasoning,
			"totalTokens": event.total, "model": "legacy-review-model",
		}}); err != nil {
			t.Fatal(err)
		}
	}
	platformFixtureExec(t, db, "UPDATE events SET at=? WHERE type='usage.recorded'", at+60)
	platformFixtureExec(t, db, `CREATE TRIGGER deny_backfill BEFORE INSERT ON turn_metrics
		BEGIN SELECT RAISE(ABORT, 'legacy backfill fixture'); END`)
	if err := db.Migrate(ctx, m.ID(), m.Migrations()); err == nil {
		t.Fatal("failed backfill was reported as a successful schema upgrade")
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turn_metrics", 1)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM pragma_table_info('turn_metrics') WHERE name IN ('source','model')", 0)
	platformFixtureExec(t, db, "DROP TRIGGER deny_backfill")
	for range 2 {
		if err := db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
			t.Fatal(err)
		}
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id IN ('legacy-card','legacy-tool') AND internal=1", 2)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turn_metrics WHERE turn_id='live-metric' AND source='live' AND total_tokens=11", 1)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM turn_metrics WHERE session_id='main' AND reply_id='legacy-reply'
		AND started_at=? AND model='legacy-review-model' AND source='backfill' AND total_tokens=15 AND reasoning_tokens=2`, 1, at)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM turn_metrics WHERE session_id='main' AND reply_id='old-no-message'
		AND started_at=? AND source='backfill' AND total_tokens=9 AND reasoning_tokens=1`, 1, at+60)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turn_metrics", 3)

	mux := http.NewServeMux()
	m.Register(mux)
	thread := fiveHTTP(t, mux, "GET", "/api/messages?sessionId=main", nil, 200)
	ids := map[string]bool{}
	for _, row := range i95ChatItems(t, thread["messages"], 3) {
		ids[stringArg(sol30Object(t, row), "id")] = true
	}
	if !ids["legacy-user"] || !ids["legacy-reply"] || !ids["live-reply"] || ids["legacy-card"] || ids["legacy-tool"] {
		t.Fatal(ids)
	}
}

func TestIntegrationI95ApprovalOwnershipUpgradeRollsBackWhenStaleGrantCannotBeRemoved(t *testing.T) {
	db, m, _ := preparedPlatformMetricsDB(t, 25)
	ctx := t.Context()
	platformFixtureExec(t, db, `INSERT INTO approvals(id,tool,args,status,result,session_id,decision,created_at,decided_at,decided_by)
		VALUES ('automatic','write','{"file_path":"draft.txt"}','approved','','main','allow_session',1,2,'task_confirmation'),
		('explicit','write','{"file_path":"reviewed.txt"}','approved','','main','allow_session',1,2,'user'),
		('pending','write','{"file_path":"new.txt"}','pending','','main','',1,0,'')`)
	platformFixtureExec(t, db, `INSERT INTO approval_grants(id,session_id,tool,grant_key,created_at) VALUES
		('automatic-grant','main','write','path:draft.txt',3),('explicit-grant','main','write','path:reviewed.txt',3)`)
	platformFixtureExec(t, db, `CREATE TRIGGER fixture_refuses_stale_grant_removal BEFORE DELETE ON approval_grants
		BEGIN SELECT RAISE(ABORT, 'cannot persist grant cleanup'); END`)
	if err := db.Migrate(ctx, m.ID(), m.Migrations()); err == nil {
		t.Fatal("upgrade succeeded despite database refusal to remove the stale grant")
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants WHERE session_id='main'", 2)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM pragma_table_info('approvals') WHERE name IN ('task_id','task_attempt','dispatch_state')", 0)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_approvals_pending_task'", 0)
	platformFixtureExec(t, db, "DROP TRIGGER fixture_refuses_stale_grant_removal")
	for range 2 {
		if err := db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
			t.Fatal(err)
		}
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants WHERE id='automatic-grant'", 0)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants WHERE id='explicit-grant' AND grant_key='path:reviewed.txt'", 1)
	mux := http.NewServeMux()
	m.Register(mux)
	items := i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/approvals?sessionId=main", nil, 200)["approvals"], 3)
	pending := false
	for _, raw := range items {
		row := sol30Object(t, raw)
		if row["id"] == "pending" {
			if row["status"] != "pending" {
				t.Fatal(row)
			}
			pending = true
		}
	}
	if !pending {
		t.Fatal(items)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id='pending' AND task_id='' AND dispatch_state=''", 1)
}

func TestIntegrationI95ChatLegacyOrderingUpgradeRetainsHistoryAfterIndexFailure(t *testing.T) {
	db, m, _ := preparedPlatformMetricsDB(t, 27)
	ctx := t.Context()
	const first, second, third = "legacy-z", "legacy-a", "legacy-b"
	for index, id := range []string{first, second, third} {
		platformFixtureExec(t, db, `INSERT INTO messages(id,session_id,role,text,at,status) VALUES(?,'main','agent',?,5100,'done')`, id, "Historical note "+string(rune('A'+index)))
	}
	// The old database already contains an object with the name needed by the
	// new index. Refusing that DDL must roll back the earlier sequence backfill.
	platformFixtureExec(t, db, "CREATE TABLE idx_messages_session_time_sequence(retained TEXT)")
	if err := db.Migrate(ctx, m.ID(), m.Migrations()); err == nil {
		t.Fatal("historical database accepted a conflicting message-order index")
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM pragma_table_info('messages') WHERE name='sequence'", 0)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sqlite_master WHERE name='idx_messages_sequence' OR name='assign_message_sequence'", 0)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id='main' AND at=5100", 3)
	platformFixtureExec(t, db, "DROP TABLE idx_messages_session_time_sequence")
	if err := db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	m.Register(mux)
	path := "/api/messages?sessionId=main&limit=2"
	page := fiveHTTP(t, mux, "GET", path, nil, 200)
	items := i95ChatItems(t, page["messages"], 2)
	if sol30Object(t, items[0])["id"] != second || sol30Object(t, items[1])["id"] != third || page["nextBefore"] != second || page["hasMore"] != true {
		t.Fatal(page)
	}
	previous := fiveHTTP(t, mux, "GET", path+"&before="+second, nil, 200)
	if item := sol30Object(t, i95ChatItems(t, previous["messages"], 1)[0]); item["id"] != first || previous["hasMore"] != false {
		t.Fatal(previous)
	}
	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\nRecorded a current note."}})
	t.Cleanup(m.wg.Wait)
	accepted := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": "main", "text": "Please read the historical note", "replyToMessageId": first}, 202)
	m.wg.Wait()
	id := stringArg(accepted, "messageId")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND reply_to_id=? AND sequence > (SELECT sequence FROM messages WHERE id=?)", 1, id, first, third)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id='main'", 5)
}

func TestIntegrationI95ChatUpgradeRetainsTeamsAndConversationAcrossSchemaConflicts(t *testing.T) {
	db, m, _ := preparedPlatformMetricsDB(t, 13)
	ctx := t.Context()
	platformFixtureExec(t, db, `INSERT INTO teams(id,name,lead_session_id,status,created_at,updated_at) VALUES('legacy-team','Original review team','main','active',10,10)`)
	platformFixtureExec(t, db, `INSERT INTO messages(id,session_id,role,text,at,status) VALUES('legacy-team-note','main','agent','Original review note',10,'done')`)
	assertOriginal := func() {
		t.Helper()
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM teams WHERE id='legacy-team' AND lead_session_id='main' AND name='Original review team'", 1)
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id='legacy-team-note' AND text='Original review note'", 1)
	}
	block := func(sql, repair string, version int, verify func()) {
		t.Helper()
		platformFixtureExec(t, db, sql)
		if err := db.Migrate(ctx, m.ID(), m.Migrations()[:version]); err == nil {
			t.Fatalf("upgrade to %d unexpectedly committed despite the conflicting old schema", version)
		}
		assertOriginal()
		verify()
		platformFixtureExec(t, db, repair)
	}
	objects := func(first, second string) {
		t.Helper()
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sqlite_master WHERE name IN (?,?)", 0, first, second)
	}
	block("CREATE INDEX team_template_roles ON teams(id)", "DROP INDEX team_template_roles", 14, func() {
		objects("team_templates", "team_member_roles")
	})
	block("ALTER TABLE teams ADD COLUMN template_version INTEGER NOT NULL DEFAULT 0", "ALTER TABLE teams DROP COLUMN template_version", 14, func() {
		objects("team_templates", "team_member_roles")
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM pragma_table_info('teams') WHERE name='template_id'", 0)
	})
	if err := db.Migrate(ctx, m.ID(), m.Migrations()[:14]); err != nil {
		t.Fatal(err)
	}
	block("CREATE TABLE idx_view_versions_page(n INTEGER)", "DROP TABLE idx_view_versions_page", 15, func() {
		objects("view_pages", "view_versions")
	})
	if err := db.Migrate(ctx, m.ID(), m.Migrations()[:15]); err != nil {
		t.Fatal(err)
	}
	block("CREATE TABLE idx_message_cards_message(n INTEGER)", "DROP TABLE idx_message_cards_message", 16, func() {
		objects("message_cards", "card_versions")
	})
	if err := db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	assertOriginal()
	mux := http.NewServeMux()
	m.Register(mux)
	team := sol30Object(t, fiveHTTP(t, mux, "GET", "/api/teams/legacy-team", nil, 200)["team"])
	if team["name"] != "Original review team" || team["templateVersion"] != float64(0) {
		t.Fatal(team)
	}
	newTemplate := i95ChatObjectAction(t, mux, "team.template.upsert", map[string]any{"name": "Current review template", "roles": []any{map[string]any{"roleKey": "reviewer", "title": "Reviewer"}}})
	if stringArg(newTemplate, "id") == "" || newTemplate["version"] != float64(1) {
		t.Fatal(newTemplate)
	}
	view := i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": "main", "reason": "Show current review",
		"schema": i95ViewSchema(i95ViewBlock("review", "text", map[string]any{"text": "Latest status"}))})
	if stringArg(view, "pageId") == "" || view["version"] != float64(1) {
		t.Fatal(view)
	}
	card, message := i95ChatActionCard(t, mux, "main", fiveCardSchema(""))
	if current := sol30Object(t, fiveHTTP(t, mux, "GET", "/api/cards/"+card, nil, 200)["card"]); current["messageId"] != message || current["version"] != float64(1) {
		t.Fatal(current)
	}
	thread := i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/messages?limit=5", nil, 200)["messages"], 2)
	if sol30Object(t, thread[0])["id"] != "legacy-team-note" || sol30Object(t, thread[1])["id"] != message {
		t.Fatal(thread)
	}
}

func TestIntegrationI95ChatRuntimeUpgradeDoesNotApplyAnExpiryToLegacyPendingApprovals(t *testing.T) {
	db, m, _ := preparedPlatformMetricsDB(t, 11)
	ctx := t.Context()
	platformFixtureExec(t, db, `INSERT INTO approvals(id,tool,args,status,result,session_id,created_at) VALUES
		('legacy-pending','workflow.start','{"sessionId":"main","title":"Review retained plan"}','pending','','main',10)`)
	// A previous database with a customized notification column must survive
	// an upgrade refusal without half the runtime schema or an invented expiry.
	platformFixtureExec(t, db, "ALTER TABLE approvals ADD COLUMN notified_at INTEGER NOT NULL DEFAULT 0")
	if err := db.Migrate(ctx, m.ID(), m.Migrations()); err == nil {
		t.Fatal("runtime migration ignored a conflicting legacy column")
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM pragma_table_info('approvals') WHERE name IN ('expires_at','timeout_action','context_json')", 0)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sqlite_master WHERE name IN ('runtime_checkpoints','report_log')", 0)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id='legacy-pending' AND status='pending'", 1)
	platformFixtureExec(t, db, "ALTER TABLE approvals DROP COLUMN notified_at")
	if err := db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	m.Register(mux)
	const approvals = "/api/approvals"
	newRequest := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/workflow.start", map[string]any{"sessionId": "main", "title": "Check new plan"}, 409), "APPROVAL_REQUIRED")
	newID := stringArg(newRequest, "approvalId")
	var newDeadline int64
	if err := db.QueryRow(ctx, "SELECT expires_at FROM approvals WHERE id=?", newID).Scan(&newDeadline); err != nil || newDeadline <= 0 {
		t.Fatalf("new approval did not receive an expiry: %d (%v)", newDeadline, err)
	}
	m.runtimeCfg.FakeNowMs = newDeadline
	m.expireApprovals(t.Context())
	for id, status := range map[string]string{"legacy-pending": "pending", newID: "expired"} {
		state := sol30Object(t, fiveHTTP(t, mux, "GET", approvals+"/"+id, nil, 200)["approval"])
		if state["status"] != status {
			t.Fatal(state)
		}
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id='legacy-pending' AND expires_at=0", 1)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 1, eventlog.TypeApprovalExpired, newID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')='legacy-pending'", 0, eventlog.TypeApprovalExpired)
}

func TestIntegrationI95ChatUpgradesEarlyMetadataWithoutRewritingHistoricalMessages(t *testing.T) {
	db, m, _ := preparedPlatformMetricsDB(t, 4)
	ctx := t.Context()
	platformFixtureExec(t, db, `INSERT INTO messages(id,session_id,role,text,at,status) VALUES
		('incoming','main','user','Keep these original instructions',1,'done'),
		('outgoing','main','agent','Original response',2,'done')`)
	platformFixtureExec(t, db, `INSERT INTO approvals(id,tool,args,status,created_at) VALUES
		('old-approval','workflow.start','{"title":"Preserve request"}','pending',10)`)
	for _, upgrade := range []struct {
		version                     int
		table, existing, rolledBack string
	}{
		{5, "approvals", "sandbox", "risk"},
		{7, "messages", "workflow_id", "task_id"},
		{8, "messages", "approval_id", "tool"},
	} {
		if err := db.Migrate(ctx, m.ID(), m.Migrations()[:upgrade.version-1]); err != nil {
			t.Fatal(err)
		}
		platformFixtureExec(t, db, "ALTER TABLE "+upgrade.table+" ADD COLUMN "+upgrade.existing+" TEXT NOT NULL DEFAULT ''")
		if err := db.Migrate(ctx, m.ID(), m.Migrations()[:upgrade.version]); err == nil {
			t.Fatalf("migration %d changed a database with conflicting historical metadata", upgrade.version)
		}
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM pragma_table_info(?) WHERE name=?", 0, upgrade.table, upgrade.rolledBack)
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE session_id='main'", 2)
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approvals WHERE id='old-approval' AND status='pending'", 1)
		platformFixtureExec(t, db, "ALTER TABLE "+upgrade.table+" DROP COLUMN "+upgrade.existing)
		if err := db.Migrate(ctx, m.ID(), m.Migrations()[:upgrade.version]); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	m.Register(mux)
	messages := i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/messages?sessionId=main&limit=5", nil, 200)["messages"], 2)
	for idx, fixture := range []struct{ id, text string }{{"incoming", "Keep these original instructions"}, {"outgoing", "Original response"}} {
		message := sol30Object(t, messages[idx])
		if message["id"] != fixture.id || message["text"] != fixture.text || stringArg(message, "taskId") != "" || stringArg(message, "approvalId") != "" {
			t.Fatal(message)
		}
	}
	approval := sol30Object(t, fiveHTTP(t, mux, "GET", "/api/approvals/old-approval", nil, 200)["approval"])
	if approval["status"] != "pending" || approval["args"] != `{"title":"Preserve request"}` {
		t.Fatal(approval)
	}
}

func TestIntegrationI95ChatUpgradeRejectsStructuralConflictsBeforeExposingNewCapabilities(t *testing.T) {
	db, m, _ := preparedPlatformMetricsDB(t, 1)
	ctx := t.Context()
	platformFixtureExec(t, db, `INSERT INTO messages(id,session_id,role,text,at,status) VALUES
		('archived-legacy-note','main','agent','Readable original note',1,'done'),
		('archived-control-note','main','system','[内部]older control',2,'done')`)
	for _, upgrade := range []struct {
		version                int
		conflict, remove, part string
	}{
		{2, "CREATE TABLE idx_turns_session(n INTEGER)", "DROP TABLE idx_turns_session", "turns"},
		{2, "CREATE INDEX decisions ON messages(id)", "DROP INDEX decisions", "turns"},
		{4, "CREATE TABLE idx_uploads_session(n INTEGER)", "DROP TABLE idx_uploads_session", "uploads"},
		{4, "CREATE INDEX message_attachments ON messages(id)", "DROP INDEX message_attachments", "uploads"},
		{9, "CREATE TABLE idx_schedules_due(n INTEGER)", "DROP TABLE idx_schedules_due", "schedules"},
		{13, "CREATE TABLE idx_team_members_team(n INTEGER)", "DROP TABLE idx_team_members_team", "teams"},
		{17, "CREATE TABLE idx_message_routes_to(n INTEGER)", "DROP TABLE idx_message_routes_to", "message_routes"},
		{20, "CREATE TABLE idx_turn_metrics_started(n INTEGER)", "DROP TABLE idx_turn_metrics_started", "turn_metrics"},
		{22, "CREATE INDEX client_mutations ON messages(id)", "DROP INDEX client_mutations", "client_mutations"},
		{23, "CREATE INDEX session_read_cursors ON messages(id)", "DROP INDEX session_read_cursors", "session_read_cursors"},
	} {
		if err := db.Migrate(ctx, m.ID(), m.Migrations()[:upgrade.version-1]); err != nil {
			t.Fatal(err)
		}
		platformFixtureExec(t, db, upgrade.conflict)
		if err := db.Migrate(ctx, m.ID(), m.Migrations()[:upgrade.version]); err == nil {
			t.Fatalf("upgrade %d accepted a conflicting object: %s", upgrade.version, upgrade.conflict)
		}
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schema_migrations WHERE module=? AND version=?", 0, m.ID(), upgrade.version)
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", 0, upgrade.part)
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id='archived-legacy-note' AND text='Readable original note'", 1)
		platformFixtureExec(t, db, upgrade.remove)
	}
	for range 2 {
		if err := db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	m.Register(mux)
	history := "/api/messages?sessionId=main&limit=5"
	if legacy := sol30Object(t, i95ChatItems(t, fiveHTTP(t, mux, "GET", history, nil, 200)["messages"], 1)[0]); legacy["id"] != "archived-legacy-note" || legacy["category"] != "consultation" {
		t.Fatal(legacy)
	}
	schedule := sol30Object(t, fiveHTTP(t, mux, "POST", "/api/schedules", map[string]any{"triggerType": "interval", "triggerExpr": "300", "prompt": "Review upgraded records"}, 201)["schedule"])
	if schedule["sessionId"] != "main" || stringArg(schedule, "id") == "" {
		t.Fatal(schedule)
	}
	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\nUpgraded records reviewed."}})
	t.Cleanup(m.wg.Wait)
	args := map[string]any{"sessionId": "main", "text": "Review the preserved original note", "clientMutationId": "after-upgrade"}
	accepted := fiveHTTP(t, mux, "POST", "/api/chat", args, 202)
	m.wg.Wait()
	if retry := fiveHTTP(t, mux, "POST", "/api/chat", args, 202); retry["messageId"] != accepted["messageId"] || retry["idempotent"] != true {
		t.Fatal(retry)
	}
	fiveHTTP(t, mux, "POST", "/api/sessions/main/read", nil, 200)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM session_read_cursors WHERE session_id='main'", 1)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turn_metrics WHERE session_id='main'", 1)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schema_migrations WHERE module=?", len(m.Migrations()), m.ID())
}

func TestIntegrationI95MetricsReadHistoricalOwnershipAndReportInvalidSamples(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Release metrics")
	second := i95ChatSession(t, mux, "main", "Separate metrics")
	at := time.Now().Add(-2 * time.Hour).UnixMilli()
	failed, err := m.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: owner, Title: "Review with retry"})
	if err != nil {
		t.Fatal(err)
	}
	interrupted, err := m.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: second, Title: "Interrupted review"})
	if err != nil {
		t.Fatal(err)
	}
	i95ChatExec(t, m, "UPDATE tasks SET status='failed',attempt=2,created_at=?,updated_at=? WHERE id=?", at, at+100, failed.ID)
	i95ChatExec(t, m, "UPDATE tasks SET status='interrupted',attempt=2,created_at=?,updated_at=? WHERE id=?", at, at+100, interrupted.ID)
	i95ChatExec(t, m, `INSERT INTO messages(id,session_id,role,text,at,status) VALUES('old-reply',?,'agent','Historical',?,'done'),
		('old-user',?,'user','Reviewed',?,'done')`, owner, at, owner, at)
	for _, data := range []map[string]any{
		{"replyId": "old-reply", "usage": map[string]any{"model": "review", "promptTokens": 5, "completionTokens": 3, "reasoningTokens": 1}},
		{"replyId": "old-reply", "usage": map[string]any{"model": "review", "promptTokens": 2, "completionTokens": 2, "reasoningTokens": 1}},
		{"taskId": failed.ID, "usage": map[string]any{"model": "review", "promptTokens": 3, "completionTokens": 2, "reasoningTokens": 1}},
		{"taskId": interrupted.ID, "usage": map[string]any{"promptTokens": 1, "completionTokens": 1}},
		{"replyId": "reply-deleted-before-upgrade", "usage": map[string]any{"totalTokens": 900}},
		{"usage": map[string]any{"totalTokens": 900}},
	} {
		i95ChatExec(t, m, "INSERT INTO events(at,type,payload) VALUES(?,?,?)", at, eventlog.TypeUsageRecorded, sol30JSON(t, data))
	}
	check := func(path, offset string) map[string]any {
		t.Helper()
		data := fiveHTTP(t, mux, "GET", path, nil, 200)
		if data["timezone"] != offset || data["range"] != "30d" || len(i95ChatItems(t, data["series"], 30)) != 30 {
			t.Fatalf("calendar window does not match selected time zone: %v", data["window"])
		}
		total := sol30Object(t, data["totals"])
		if total["totalTokens"] != float64(19) || total["reasoningTokens"] != float64(3) || total["messages"] != float64(2) {
			t.Fatal(total)
		}
		return data
	}
	data := check("/api/metrics?window=30d&timezone=-05:30", "-05:30")
	check("/api/metrics/dashboard?range=30d&tz=%2B08:00", "+08:00")
	tables := sol30Object(t, data["tables"])
	model := sol30Object(t, i95ChatItems(t, tables["tokensByModel"], 2)[0])
	if model["model"] != "review" || model["total"] != float64(17) || model["reasoning"] != float64(3) {
		t.Fatal(model)
	}
	bySession := i95ChatItems(t, tables["tokensBySession"], 2)
	if row := sol30Object(t, bySession[0]); row["sessionId"] != owner || row["title"] != "Release metrics" || row["total"] != float64(17) {
		t.Fatal(row)
	}
	for _, row := range i95ChatItems(t, tables["tasksBySession"], 2) {
		item := sol30Object(t, row)
		switch item["sessionId"] {
		case owner:
			if item["failed"] != float64(1) || item["reworkRate"] != float64(1) {
				t.Fatal(item)
			}
		case second:
			if item["cancelled"] != float64(1) {
				t.Fatal(item)
			}
		default:
			t.Fatal(item)
		}
	}
	stats := i95ChatObjectAction(t, mux, "system.stats", map[string]any{"sessionId": owner, "metric": "messages", "granularity": "week"})
	if totals := sol30Object(t, stats["totals"]); totals["messages"] != float64(2) {
		t.Fatal(totals)
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/system.stats", map[string]any{"metric": "invalid"}, 400), "STATS_UNAVAILABLE")
	sol30ErrorCode(t, fiveHTTP(t, mux, "GET", "/api/metrics?tz=%2B25:00", nil, 400), "invalid_timezone")

	i95ChatExec(t, m, "INSERT INTO events(at,type,payload) VALUES(?,?,?)", at, eventlog.TypeUsageRecorded, "{")
	fiveHTTP(t, mux, "GET", "/api/metrics?tz=UTC", nil, 500)
	i95ChatExec(t, m, "DELETE FROM events WHERE type=? AND payload='{'", eventlog.TypeUsageRecorded)
	check("/api/metrics?range=30d&tz=UTC", "UTC")
}

func TestIntegrationI95StatsSelectsUserCalendarAndIntactDataAfterQueryFailure(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "Quarterly stats")
	at := time.Date(2026, 1, 5, 12, 0, 0, 0, time.Local)
	i95ChatExec(t, m, "INSERT INTO messages(id,session_id,role,text,at,status) VALUES('stats-row',?,'agent','Quarterly update',?,'done')", owner, at.UnixMilli())
	path := "/api/stats?sessionId=" + owner + "&granularity=month&from=2025-12-01&to=2026-02-01"
	data := fiveHTTP(t, mux, "GET", path, nil, 200)
	buckets := data["buckets"].([]any)
	if len(buckets) < 2 || sol30Object(t, data["totals"])["messages"] != float64(1) {
		t.Fatal(data)
	}
	var active int
	for _, row := range buckets {
		if sol30Object(t, row)["messages"] == float64(1) {
			active++
		}
	}
	if active != 1 {
		t.Fatal(buckets)
	}
	for _, selection := range []string{"granularity=year", "to=unfinished", "from=unfinished",
		"from=2026-03-01&to=2026-01-01", "from=2020-01-01&to=2025-01-01&granularity=day"} {
		out := fiveHTTP(t, mux, "GET", "/api/stats?"+selection, nil, 400)
		if out["totals"] != nil {
			t.Fatalf("rejected view returned apparent measurements: %v", out)
		}
	}
	i95ChatExec(t, m, "ALTER TABLE messages RENAME TO unavailable_stats_fixture")
	fiveHTTP(t, mux, "GET", path, nil, 500)
	i95ChatExec(t, m, "ALTER TABLE unavailable_stats_fixture RENAME TO messages")
	if final := fiveHTTP(t, mux, "GET", path, nil, 200); sol30Object(t, final["totals"])["messages"] != float64(1) {
		t.Fatal(final)
	}
}
