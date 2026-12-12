package chat

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	coreaction "simo/internal/core/action"
	"simo/internal/core/eventlog"
	"simo/internal/core/store"
	coretask "simo/internal/core/task"
	"simo/internal/modules/sessions"
	"simo/internal/modules/tasks"
	"simo/internal/platform/llm"
	"simo/internal/platform/sqlite"
	"simo/internal/platform/workspace"
)

func i95ReopenUpgradedChat(t *testing.T, earlier *sqlite.DB, previous *eventlog.Logger) (*Module, *http.ServeMux) {
	t.Helper()
	path := earlier.Path()
	previous.Close()
	if err := earlier.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	root := filepath.Dir(path)
	policy, err := workspace.New(root, filepath.Join(root, "workspace"), filepath.Join(root, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	st, log := store.New(db), slog.New(slog.DiscardHandler)
	journal := eventlog.New(st)
	t.Cleanup(journal.Close)
	worker := tasks.New(st, journal, log, policy)
	worker.StartDelay = time.Hour
	sessionSvc := sessions.New(st, log, sessions.Options{Tasks: worker, Events: journal, Workspace: policy})
	worker.SetSessions(sessionSvc)
	chat := New(st, journal, nil, worker, nil, policy, log, Options{Sessions: sessionSvc, Spec: sessionSvc})
	if err := db.Migrate(t.Context(), chat.ID(), chat.Migrations()); err != nil {
		t.Fatal(err)
	}
	if err := worker.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := worker.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	mux := http.NewServeMux()
	sessionSvc.Register(mux)
	chat.Register(mux)
	worker.Register(mux)
	return chat, mux
}

func TestIntegrationI95OwnershipUpgradeKeepsExplicitWorkflowPermissionOnReopenedDatabase(t *testing.T) {
	for _, fixture := range []string{"missing decision actor", "untyped decision actor", "unreadable legacy actor", "partially copied attempt column"} {
		t.Run(fixture, func(t *testing.T) {
			db, earlier, journal := preparedPlatformMetricsDB(t, 25)
			const pending = "old-waiting-review"
			const toolName = "workflow.start"
			const actionPath = "/api/actions/" + toolName
			tool := coreaction.ToolName(toolName)
			prior := []struct {
				id, title, who string
			}{
				{"old-task-grant", "Automatically reviewed plan", "task_confirmation"},
				{"old-operator-grant", "Explicitly reviewed plan", "local_user"},
			}
			input := func(title string) map[string]any { return map[string]any{"sessionId": "main", "title": title} }
			for i, entry := range prior {
				args := input(entry.title)
				platformFixtureExec(t, db, `INSERT INTO approvals(id,tool,args,status,result,session_id,decision,created_at,decided_at,decided_by)
					VALUES (?,?,?,'approved','','main','allow_session',?,3,?)`, entry.id, tool, sol30JSON(t, args), i+1, entry.who)
				platformFixtureExec(t, db, `INSERT INTO approval_grants(id,session_id,tool,grant_key,created_at) VALUES (?,'main',?,?,?)`,
					"grant-"+entry.id, tool, approvalGrantKey(tool, args), time.Now().Add(-time.Minute).UnixMilli())
			}
			platformFixtureExec(t, db, `INSERT INTO approvals(id,tool,args,status,session_id,created_at)
				VALUES (?,?,?,'pending','main',4)`, pending, tool, sol30JSON(t, input("Retained application")))
			platformFixtureExec(t, db, `INSERT INTO approvals(id,tool,args,status,session_id,decision,created_at,decided_by)
				VALUES ('historical-unreadable-args',?,'{','approved','main','allow_session',5,'local_user')`, tool)
			restore := func() {}
			switch fixture {
			case "partially copied attempt column":
				platformFixtureExec(t, db, "ALTER TABLE approvals ADD COLUMN task_attempt INTEGER NOT NULL DEFAULT 0")
				restore = func() { platformFixtureExec(t, db, "ALTER TABLE approvals DROP COLUMN task_attempt") }
			default:
				platformFixtureExec(t, db, "ALTER TABLE approvals RENAME COLUMN decided_by TO archived_decision_actor")
				restore = func() {
					platformFixtureExec(t, db, "ALTER TABLE approvals RENAME COLUMN archived_decision_actor TO decided_by")
				}
				if fixture == "untyped decision actor" {
					platformFixtureExec(t, db, "ALTER TABLE approvals ADD COLUMN decided_by TEXT")
					platformFixtureExec(t, db, "UPDATE approvals SET decided_by=archived_decision_actor WHERE id<>'old-operator-grant'")
				} else if fixture == "unreadable legacy actor" {
					platformFixtureExec(t, db, `ALTER TABLE approvals ADD COLUMN decided_by TEXT GENERATED ALWAYS AS
						(CASE WHEN id='historical-unreadable-args' THEN json_extract(args,'$.actor') ELSE archived_decision_actor END) VIRTUAL`)
				}
				if fixture != "missing decision actor" {
					rename := restore
					restore = func() {
						platformFixtureExec(t, db, "ALTER TABLE approvals DROP COLUMN decided_by")
						rename()
					}
				}
			}
			if err := db.Migrate(t.Context(), earlier.ID(), earlier.Migrations()[:26]); err == nil {
				t.Fatal("upgraded permission state despite unreadable approval provenance")
			}
			assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM schema_migrations WHERE module=? AND version=26", 0, earlier.ID())
			assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM pragma_table_info('approvals') WHERE name IN ('task_id','dispatch_state')", 0)
			assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_approvals_pending_task'", 0)
			assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM approval_grants WHERE session_id='main'", 2)
			assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM approvals WHERE id=? AND status='pending'", 1, pending)
			restore()
			m, mux := i95ReopenUpgradedChat(t, db, journal)
			assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants WHERE id='grant-old-task-grant'", 0)
			assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants WHERE id='grant-old-operator-grant'", 1)
			for id, wanted := range map[string]string{pending: "pending", "historical-unreadable-args": "approved"} {
				row := sol30Object(t, fiveHTTP(t, mux, "GET", "/api/approvals/"+id, nil, 200)["approval"])
				if row["id"] != id || row["status"] != wanted {
					t.Fatal(row)
				}
			}
			fresh := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", actionPath, input(prior[0].title), 409), "APPROVAL_REQUIRED")
			if stringArg(fresh, "approvalId") == "" {
				t.Fatal(fresh)
			}
			if reviewed := i95ChatObjectAction(t, mux, toolName, input(prior[1].title)); stringArg(reviewed, "id") == "" || reviewed["title"] != prior[1].title {
				t.Fatal(reviewed)
			}
			assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id='main' AND title=?", 0, prior[0].title)
			assertDeliveryCount(t, m, "SELECT COUNT(*) FROM workflows WHERE session_id='main' AND title=?", 1, prior[1].title)
		})
	}
}

func TestIntegrationI95InterruptedMessageUpgradesPreserveHistoryAndAttachmentOnReopen(t *testing.T) {
	db, earlier, journal := preparedPlatformMetricsDB(t, 9)
	ctx := t.Context()
	const original = "Keep these accepted notes"
	const bytes = "# Archived ledger\nStatus: verified"
	const attachment = "historical-ledger"
	const location = "uploads/main/historical-ledger.md"
	platformFixtureExec(t, db, `INSERT INTO messages(id,session_id,role,text,at,status) VALUES
		('old-user-note','main','user',?,1,'done'),('old-agent-note','main','agent','Stored review',2,'done'),
		('old-control-note','main','system','[内部] prior control information',3,'done')`, original)
	platformFixtureExec(t, db, `INSERT INTO uploads(id,session_id,name,rel_path,mime,size,created_at)
		VALUES (?,'main','historical-ledger.md',?,'text/markdown',?,1)`, attachment, location, len(bytes))
	platformFixtureExec(t, db, `INSERT INTO message_attachments(id,message_id,upload_id,name,rel_path,mime,size,created_at)
		VALUES ('historical-link','old-user-note',?,'historical-ledger.md',?,'text/markdown',?,1)`, attachment, location, len(bytes))
	local := filepath.Join(filepath.Dir(db.Path()), "workspace", filepath.FromSlash(location))
	if err := os.MkdirAll(filepath.Dir(local), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, []byte(bytes), 0600); err != nil {
		t.Fatal(err)
	}
	for _, stage := range []struct {
		version        int
		column, format string
	}{
		{10, "category", "TEXT NOT NULL DEFAULT ''"},
		{19, "internal", "INTEGER NOT NULL DEFAULT 0"},
		{24, "batch_id", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := db.Migrate(ctx, earlier.ID(), earlier.Migrations()[:stage.version-1]); err != nil {
			t.Fatal(err)
		}
		platformFixtureExec(t, db, "ALTER TABLE messages ADD COLUMN "+stage.column+" "+stage.format)
		if err := db.Migrate(ctx, earlier.ID(), earlier.Migrations()[:stage.version]); err == nil {
			t.Fatalf("startup accepted unreconciled migration %d", stage.version)
		}
		assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM schema_migrations WHERE module=? AND version=?", 0, earlier.ID(), stage.version)
		assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM messages WHERE id='old-user-note' AND text=?", 1, original)
		assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM message_attachments WHERE message_id='old-user-note' AND upload_id=?", 1, attachment)
		if stored, err := os.ReadFile(local); err != nil || string(stored) != bytes {
			t.Fatalf("failed schema upgrade changed the physical attachment: %q (%v)", stored, err)
		}
		platformFixtureExec(t, db, "ALTER TABLE messages DROP COLUMN "+stage.column)
	}
	m, mux := i95ReopenUpgradedChat(t, db, journal)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schema_migrations WHERE module=?", len(m.Migrations()), m.ID())
	for _, route := range []string{"/api/messages?sessionId=main", "/api/sessions/main/messages/all"} {
		rows := i95ChatItems(t, fiveHTTP(t, mux, "GET", route, nil, 200)["messages"], 2)
		user, agent := sol30Object(t, rows[0]), sol30Object(t, rows[1])
		item := sol30Object(t, i95ChatItems(t, user["attachments"], 1)[0])
		if user["id"] != "old-user-note" || user["text"] != original || item["id"] != attachment || agent["id"] != "old-agent-note" ||
			agent["category"] != "consultation" || agent["text"] != "Stored review" {
			t.Fatal(user, agent)
		}
	}
	if response := generationHTTP(t, mux, "/api/uploads/"+attachment); response.Code != 200 || response.Body.String() != bytes {
		t.Fatalf("reopened legacy file content changed: %d %q", response.Code, response.Body)
	}
	accepted := fiveHTTP(t, mux, "POST", "/api/sessions/main/tasks", coretask.BatchCreateInput{
		Mode: "plan", ClientMutationID: "work-after-history-recovery", Tasks: []coretask.BatchTaskInput{{Title: "Review the reopened ledger"}},
	}, 201)
	batchID, messageID := stringArg(accepted, "batchId"), stringArg(accepted, "messageId")
	if batchID == "" || messageID == "" {
		t.Fatal(accepted)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id=? AND batch_id=? AND session_id='main'", 1, messageID, batchID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM messages WHERE id='old-control-note' AND internal=1 AND batch_id=''", 1)
}

func TestIntegrationI95MetricsUpgradeRecoversImportedSchemaAndSkipsUnreadableUsageStamp(t *testing.T) {
	db, older, journal := preparedPlatformMetricsDB(t, 19)
	ctx := t.Context()
	at := time.Now().Add(-time.Hour).UnixMilli()
	platformFixtureExec(t, db, `INSERT INTO messages(id,session_id,role,text,at,status,category) VALUES
		('recorded-reply','main','agent','Retained measured review',?,'done','consultation')`, at)
	platformFixtureExec(t, db, "CREATE INDEX turn_metrics ON events(at)")
	if err := db.Migrate(ctx, older.ID(), older.Migrations()[:20]); err == nil {
		t.Fatal("turn metrics upgrade overwrote an existing restored journal index")
	}
	assertDeliveryCount(t, older, "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='turn_metrics'", 1)
	assertDeliveryCount(t, older, "SELECT COUNT(*) FROM schema_migrations WHERE module=? AND version=20", 0, older.ID())
	assertDeliveryCount(t, older, "SELECT COUNT(*) FROM messages WHERE id='recorded-reply' AND text='Retained measured review'", 1)
	platformFixtureExec(t, db, "DROP INDEX turn_metrics")
	if err := db.Migrate(ctx, older.ID(), older.Migrations()[:20]); err != nil {
		t.Fatal(err)
	}
	platformFixtureExec(t, db, `INSERT INTO turn_metrics(turn_id,session_id,reply_id,status,started_at,finished_at,prompt_tokens,completion_tokens,total_tokens)
		VALUES('live-before-upgrade','main','another-measured-reply','done',?,?,3,1,4)`, at, at+15)
	for _, row := range []struct {
		id    string
		total int
	}{{"recorded-reply", 9}, {"unreadable-usage-stamp", 180}} {
		if _, err := journal.Append(ctx, eventlog.TypeUsageRecorded, map[string]any{"replyId": row.id, "usage": map[string]any{
			"model": "restored-review-model", "promptTokens": row.total - 2, "completionTokens": 2, "totalTokens": row.total,
		}}); err != nil {
			t.Fatal(err)
		}
	}
	platformFixtureExec(t, db, `UPDATE events SET at='unreadable imported date'
		WHERE type='usage.recorded' AND json_extract(payload,'$.replyId')='unreadable-usage-stamp'`)
	checkRejected := func() {
		t.Helper()
		if err := db.Migrate(ctx, older.ID(), older.Migrations()[:21]); err == nil {
			t.Fatal("unusable metrics upgrade claimed a durable migration")
		}
		assertDeliveryCount(t, older, "SELECT COUNT(*) FROM schema_migrations WHERE module=? AND version=21", 0, older.ID())
		assertDeliveryCount(t, older, "SELECT COUNT(*) FROM pragma_table_info('turn_metrics') WHERE name='model'", 0)
		assertDeliveryCount(t, older, "SELECT COUNT(*) FROM turn_metrics WHERE turn_id='live-before-upgrade' AND total_tokens=4", 1)
		assertDeliveryCount(t, older, "SELECT COUNT(*) FROM turn_metrics WHERE turn_id<>'live-before-upgrade'", 0)
	}
	platformFixtureExec(t, db, "ALTER TABLE turn_metrics ADD COLUMN source TEXT NOT NULL DEFAULT 'live'")
	checkRejected()
	platformFixtureExec(t, db, "ALTER TABLE turn_metrics DROP COLUMN source")
	platformFixtureExec(t, db, "ALTER TABLE turn_metrics RENAME COLUMN reply_id TO imported_reply_reference")
	checkRejected()
	platformFixtureExec(t, db, "ALTER TABLE turn_metrics RENAME COLUMN imported_reply_reference TO reply_id")
	m, mux := i95ReopenUpgradedChat(t, db, journal)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM turn_metrics WHERE source='backfill' AND reply_id='recorded-reply' AND model='restored-review-model' AND total_tokens=9`, 1)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turn_metrics WHERE reply_id='unreadable-usage-stamp'", 0)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turn_metrics WHERE turn_id='live-before-upgrade' AND source='live' AND total_tokens=4", 1)
	summary := fiveHTTP(t, mux, "GET", "/api/metrics/dashboard?range=7d&tz=UTC", nil, 200)
	if total := sol30Object(t, summary["totals"])["totalTokens"]; total != float64(13) {
		t.Fatalf("dashboard did not preserve trusted historical usage: %v", total)
	}
	rows := i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/messages?sessionId=main", nil, 200)["messages"], 1)
	if row := sol30Object(t, rows[0]); row["id"] != "recorded-reply" || row["text"] != "Retained measured review" {
		t.Fatal(row)
	}
}

func TestIntegrationI95EarlyWorkspaceUpgradeReopensHistoryWithApprovalsAndFileAccess(t *testing.T) {
	db, earlier, journal := preparedPlatformMetricsDB(t, 0)
	ctx := t.Context()
	const childTitle = "Existing workspace review"
	oldSessions := sessions.New(store.New(db), slog.New(slog.DiscardHandler))
	child, err := oldSessions.Create(ctx, "main", childTitle)
	if err != nil {
		t.Fatal(err)
	}
	platformFixtureExec(t, db, "CREATE INDEX messages ON sessions(created_at)")
	if err := db.Migrate(ctx, earlier.ID(), earlier.Migrations()[:1]); err == nil {
		t.Fatal("the first chat upgrade replaced the imported sessions index")
	}
	assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM schema_migrations WHERE module=?", 0, earlier.ID())
	assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='messages' AND tbl_name='sessions'", 1)
	assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM sessions WHERE id=? AND title=?", 1, child.ID, childTitle)
	platformFixtureExec(t, db, "DROP INDEX messages")
	if err := db.Migrate(ctx, earlier.ID(), earlier.Migrations()[:1]); err != nil {
		t.Fatal(err)
	}
	const oldNote = "Original material was checked"
	platformFixtureExec(t, db, `INSERT INTO messages(id,session_id,role,text,at,status)
		VALUES ('first-workspace-note','main','user',?,1,'done')`, oldNote)
	for _, checkpoint := range []struct {
		version int
		object  string
	}{
		{2, "turns"}, {3, "approvals"}, {4, "uploads"}, {6, "approval_grants"},
	} {
		if err := db.Migrate(ctx, earlier.ID(), earlier.Migrations()[:checkpoint.version-1]); err != nil {
			t.Fatal(err)
		}
		platformFixtureExec(t, db, "CREATE INDEX "+checkpoint.object+" ON messages(at)")
		if err := db.Migrate(ctx, earlier.ID(), earlier.Migrations()[:checkpoint.version]); err == nil {
			t.Fatalf("early upgrade replaced the imported index %q", checkpoint.object)
		}
		assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?", 1, checkpoint.object)
		assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM schema_migrations WHERE module=? AND version=?", 0, earlier.ID(), checkpoint.version)
		assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM messages WHERE id='first-workspace-note' AND text=?", 1, oldNote)
		platformFixtureExec(t, db, "DROP INDEX "+checkpoint.object)
		if err := db.Migrate(ctx, earlier.ID(), earlier.Migrations()[:checkpoint.version]); err != nil {
			t.Fatal(err)
		}
		if checkpoint.version == 3 {
			platformFixtureExec(t, db, `INSERT INTO approvals(id,tool,args,status,created_at) VALUES
				('first-workspace-approval','write','{"file_path":"first-draft.txt"}','pending',2)`)
		}
	}
	const path = "uploads/main/reopened-first-draft.txt"
	const body = "The first imported workspace draft"
	platformFixtureExec(t, db, `INSERT INTO uploads(id,session_id,name,rel_path,mime,size,created_at)
		VALUES ('first-workspace-upload','main','first-draft.txt',?,'text/plain',?,3)`, path, len(body))
	disk := filepath.Join(filepath.Dir(db.Path()), "workspace", filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(disk), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(disk, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	m, mux := i95ReopenUpgradedChat(t, db, journal)
	children := i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/sessions/main/children", nil, 200)["children"], 1)
	if visible := sol30Object(t, children[0]); visible["id"] != child.ID || visible["title"] != childTitle {
		t.Fatal(visible)
	}
	if stored := generationHTTP(t, mux, "/api/uploads/first-workspace-upload"); stored.Code != 200 || stored.Body.String() != body {
		t.Fatalf("first attachment was missing after early workspace recovery: %d %q", stored.Code, stored.Body)
	}
	old := sol30Object(t, fiveHTTP(t, mux, "GET", "/api/approvals/first-workspace-approval", nil, 200)["approval"])
	if old["id"] != "first-workspace-approval" || old["status"] != "pending" || old["args"] != `{"file_path":"first-draft.txt"}` {
		t.Fatal(old)
	}
	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\nReviewed the reopened workspace."}})
	t.Cleanup(m.wg.Wait)
	newInput := "Read the reopened workspace"
	sent := fiveHTTP(t, mux, "POST", "/api/chat", map[string]any{"sessionId": "main", "text": newInput, "attachments": []string{"first-workspace-upload"}}, 202)
	if stringArg(sent, "messageId") == "" {
		t.Fatal(sent)
	}
	m.wg.Wait()
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id='main'", 1)
	thread := i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/messages?sessionId=main", nil, 200)["messages"], 3)
	if root, reply := sol30Object(t, thread[0]), sol30Object(t, thread[2]); root["id"] != "first-workspace-note" || root["text"] != oldNote || reply["text"] != "Reviewed the reopened workspace." {
		t.Fatal(thread)
	}
	const action = "workflow.start"
	args := map[string]any{"sessionId": "main", "title": "Continue review with explicit permission"}
	approval := sol30ErrorCode(t, fiveHTTP(t, mux, "POST", "/api/actions/"+action, args, 409), "APPROVAL_REQUIRED")
	id := stringArg(approval, "approvalId")
	if id == "" {
		t.Fatal(approval)
	}
	fiveHTTP(t, mux, "POST", "/api/approvals/"+id+"?sessionId=main", map[string]any{"decision": "allow_session"}, 200)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants WHERE session_id='main' AND tool=?", 1, coreaction.ToolName(action))
	const oldApproval = "/api/approvals/first-workspace-approval"
	deny := map[string]any{"decision": "deny"}
	if receipt := fiveHTTP(t, mux, "POST", oldApproval, deny, 200); receipt["status"] != "denied" {
		t.Fatal(receipt)
	}
	fiveHTTP(t, mux, "POST", oldApproval, deny, 409)
	thread = i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/messages?sessionId=main", nil, 200)["messages"], 5)
	var reports int
	for _, row := range thread {
		message := sol30Object(t, row)
		if message["approvalId"] == "first-workspace-approval" {
			reports++
			if message["id"] != "msg-report-first-workspace-approval" || message["text"] != "已拒绝该工具调用，未执行：write" || message["category"] != "progress" {
				t.Fatal(message)
			}
		}
	}
	if reports != 1 {
		t.Fatalf("old approval had %d notices after repeated denial: %v", reports, thread)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(db.Path()), "workspace", "first-draft.txt")); !os.IsNotExist(err) {
		t.Fatalf("denied legacy write left a file: %v", err)
	}
}

func TestIntegrationI95ReopenedScheduleRecoveryWaitsForDurableReceipt(t *testing.T) {
	db, earlier, journal := preparedPlatformMetricsDB(t, 28)
	const id = "imported-review-schedule"
	const title = "Imported inventory review"
	const prompt = "Review the inventory before the next handoff"
	platformFixtureExec(t, db, `INSERT INTO schedules(id,session_id,title,trigger_type,trigger_expr,prompt,
		enabled,last_run_at,last_status,run_count,created_at,updated_at)
		VALUES(?,'main',?,'interval','900',?,0,100,'running',1,5,100)`, id, title, prompt)
	platformFixtureExec(t, db, `INSERT INTO schedule_fires(schedule_id,due_at,created_at) VALUES(?,90,99)`, id)
	// An earlier interrupted copy reserved the intent table before v29 had
	// migrated the outcome journal. The upgrade must leave neither a partial
	// journal nor a falsely advanced migration ledger when backfill fails.
	platformFixtureExec(t, db, `CREATE TABLE schedule_run_intents (
		schedule_id TEXT NOT NULL, due_at INTEGER NOT NULL, run_at INTEGER NOT NULL,
		PRIMARY KEY(schedule_id,due_at))`)
	if err := db.Migrate(t.Context(), earlier.ID(), earlier.Migrations()[:29]); err == nil {
		t.Fatal("schedule receipt upgrade ignored an incomplete accepted-run table")
	}
	assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM schema_migrations WHERE module=? AND version=29", 0, earlier.ID())
	assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM sqlite_master WHERE name IN ('schedule_receipts','idx_schedule_receipts_pending')", 0)
	assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM schedules WHERE id=? AND last_status='running' AND run_count=1", 1, id)
	assertDeliveryCount(t, earlier, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=? AND due_at=90", 1, id)
	platformFixtureExec(t, db, "DROP TABLE schedule_run_intents")
	m, mux := i95ReopenUpgradedChat(t, db, journal)
	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"This would repeat the old scheduled work."}})
	t.Cleanup(m.wg.Wait)
	tick := func() {
		ticks := make(chan time.Time, 1)
		ticks <- time.Now()
		close(ticks)
		m.runScheduleTicks(t.Context(), ticks)
	}
	state := func(want string) {
		t.Helper()
		schedule := sol30Object(t, fiveHTTP(t, mux, "GET", "/api/schedules/"+id, nil, 200)["schedule"])
		if schedule["lastStatus"] != want || schedule["id"] != id || schedule["runCount"] != float64(1) || schedule["lastRunAt"] != float64(100) || schedule["enabled"] != false {
			t.Fatal(schedule)
		}
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_fires WHERE schedule_id=? AND due_at=90", 1, id)
		assertDeliveryCount(t, m, "SELECT COUNT(*) FROM turns WHERE session_id='main'", 0)
	}
	i95ChatExec(t, m, "ALTER TABLE schedule_run_intents RENAME TO temporarily_unavailable_schedule_intents")
	tick()
	state("running")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=?", 0, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeMessageCreated)
	i95ChatExec(t, m, "ALTER TABLE temporarily_unavailable_schedule_intents RENAME TO schedule_run_intents")
	i95ChatExec(t, m, `CREATE TRIGGER fixture_delays_recovered_schedule_receipt BEFORE INSERT ON schedule_receipts
		BEGIN SELECT RAISE(ABORT, 'receipt storage temporarily unavailable after restart'); END`)
	tick()
	state("running")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id=? AND due_at=90", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=?", 0, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=?", 0, eventlog.TypeMessageCreated)
	i95ChatExec(t, m, "DROP TRIGGER fixture_delays_recovered_schedule_receipt")
	tick()
	tick()
	state("interrupted")
	thread := i95ChatItems(t, fiveHTTP(t, mux, "GET", "/api/messages?sessionId=main", nil, 200)["messages"], 1)
	notice := sol30Object(t, thread[0])
	messageID, text := stringArg(notice, "id"), stringArg(notice, "text")
	if messageID == "" || notice["category"] != "progress" || !strings.Contains(text, title) || !strings.Contains(text, "实际结果未确认") {
		t.Fatal(notice)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_run_intents WHERE schedule_id=?", 0, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM schedule_receipts WHERE schedule_id=? AND due_at=90 AND message_id=? AND published=1", 1, id, messageID)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.id')=?", 1, eventlog.TypeMessageCreated, messageID)
}
