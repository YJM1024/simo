package chat

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func migrationMatch(fragment string) string { return regexp.QuoteMeta(fragment) }

func TestUnitSol95ChatMigrationVersionsAndDatabaseBoundaries(t *testing.T) {
	// These fragments identify the public schema dependencies of each step,
	// including the constraints that prevent duplicate mutations and receipts.
	versions := []struct {
		version int
		sql     []string
	}{
		{1, []string{"CREATE TABLE IF NOT EXISTS messages", "idx_messages_session_at ON messages(session_id, at)"}},
		{2, []string{"CREATE TABLE IF NOT EXISTS turns", "idx_turns_session ON turns(session_id, started_at)",
			"CREATE TABLE IF NOT EXISTS decisions", "idx_decisions_turn ON decisions(turn_id, created_at)"}},
		{3, []string{"CREATE TABLE IF NOT EXISTS approvals", "idx_approvals_status ON approvals(status, created_at)"}},
		{4, []string{"CREATE TABLE IF NOT EXISTS uploads", "idx_uploads_session ON uploads(session_id, created_at)",
			"CREATE TABLE IF NOT EXISTS message_attachments", "idx_message_attachments_message ON message_attachments(message_id, created_at)"}},
		{5, []string{"approvals ADD COLUMN risk TEXT NOT NULL DEFAULT ''", "approvals ADD COLUMN sandbox TEXT NOT NULL DEFAULT ''",
			"approvals ADD COLUMN session_id TEXT NOT NULL DEFAULT ''", "approvals ADD COLUMN decision TEXT NOT NULL DEFAULT ''"}},
		{6, []string{"#CREATE TABLE IF NOT EXISTS approval_grants.*UNIQUE\\(session_id, tool, grant_key\\)"}},
		{7, []string{"messages ADD COLUMN task_id TEXT NOT NULL DEFAULT ''", "messages ADD COLUMN workflow_id TEXT NOT NULL DEFAULT ''"}},
		{8, []string{"messages ADD COLUMN tool TEXT NOT NULL DEFAULT ''", "messages ADD COLUMN approval_id TEXT NOT NULL DEFAULT ''"}},
		{9, []string{"CREATE TABLE IF NOT EXISTS schedules", "idx_schedules_due ON schedules(enabled, next_run_at)",
			"#CREATE TABLE IF NOT EXISTS schedule_fires.*PRIMARY KEY\\(schedule_id, due_at\\)"}},
		{10, []string{"messages ADD COLUMN category TEXT NOT NULL DEFAULT ''", "SET category = 'consultation' WHERE role = 'agent'"}},
		{11, []string{"messages ADD COLUMN reply_to_id TEXT NOT NULL DEFAULT ''"}},
		{12, []string{"CREATE TABLE IF NOT EXISTS tool_effects", "idx_tool_effects_session ON tool_effects",
			"#CREATE TABLE IF NOT EXISTS runtime_checkpoints.*UNIQUE\\(scope, ref_id, attempt, at\\)",
			"CREATE TABLE IF NOT EXISTS recovery_actions", "CREATE TABLE IF NOT EXISTS report_log", "approvals ADD COLUMN expires_at",
			"approvals ADD COLUMN timeout_action TEXT NOT NULL DEFAULT 'deny_and_pause'", "approvals ADD COLUMN context_json",
			"approvals ADD COLUMN notified_at", "approvals ADD COLUMN decided_by"}},
		{13, []string{"CREATE TABLE IF NOT EXISTS teams", "idx_teams_lead ON teams", "CREATE TABLE IF NOT EXISTS team_members",
			"idx_team_members_team ON team_members", "CREATE TABLE IF NOT EXISTS team_messages", "idx_team_messages_to ON team_messages",
			"CREATE TABLE IF NOT EXISTS team_triggers", "CREATE TABLE IF NOT EXISTS team_deliverables"}},
		{14, []string{"CREATE TABLE IF NOT EXISTS team_templates", "#CREATE TABLE IF NOT EXISTS team_template_roles.*UNIQUE\\(template_id, role_key\\)",
			"CREATE TABLE IF NOT EXISTS team_member_roles", "teams ADD COLUMN template_id TEXT NOT NULL DEFAULT ''",
			"teams ADD COLUMN template_version INTEGER NOT NULL DEFAULT 0"}},
		{15, []string{"CREATE TABLE IF NOT EXISTS view_pages", "idx_view_pages_session ON view_pages",
			"#CREATE TABLE IF NOT EXISTS view_versions.*PRIMARY KEY\\(page_id, version\\)", "idx_view_versions_page ON view_versions"}},
		{16, []string{"CREATE TABLE IF NOT EXISTS message_cards", "idx_message_cards_session ON message_cards",
			"idx_message_cards_message ON message_cards", "#CREATE TABLE IF NOT EXISTS card_versions.*PRIMARY KEY\\(card_id, version\\)",
			"#CREATE TABLE IF NOT EXISTS card_action_receipts.*PRIMARY KEY\\(card_id, action_id, payload_hash\\)"}},
		{17, []string{"CREATE TABLE IF NOT EXISTS message_routes", "idx_message_routes_to ON message_routes"}},
		{18, []string{"messages ADD COLUMN finished_at INTEGER NOT NULL DEFAULT 0"}},
		{19, []string{"messages ADD COLUMN internal INTEGER NOT NULL DEFAULT 0",
			"#UPDATE messages SET internal = 1 WHERE role IN \\('user','system'\\).*text LIKE '\\[卡片操作\\]%'"}},
		{20, []string{"CREATE TABLE IF NOT EXISTS turn_metrics", "idx_turn_metrics_started ON turn_metrics", "idx_turn_metrics_session ON turn_metrics"}},
		{22, []string{"CREATE TABLE IF NOT EXISTS client_mutations", "idx_client_mutations_created ON client_mutations"}},
		{23, []string{"session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE", "idx_session_read_cursors_updated ON session_read_cursors"}},
		{24, []string{"messages ADD COLUMN batch_id TEXT NOT NULL DEFAULT ''", "idx_messages_batch ON messages"}},
		{25, []string{"messages ADD COLUMN reasoning_content TEXT NOT NULL DEFAULT ''"}},
		{27, []string{"#CREATE TABLE view_action_receipts.*request_hash TEXT NOT NULL.*response_status INTEGER NOT NULL DEFAULT 0"}},
		{28, []string{"#ALTER TABLE messages ADD COLUMN sequence INTEGER; UPDATE messages SET sequence = rowid; CREATE UNIQUE INDEX idx_messages_sequence.*CREATE TRIGGER assign_message_sequence AFTER INSERT ON messages.*WHEN NEW.sequence IS NULL"}},
		{29, []string{`#CREATE TABLE IF NOT EXISTS schedule_receipts.*REFERENCES schedules\(id\) ON DELETE CASCADE.*PRIMARY KEY \(schedule_id, due_at\)`,
			"idx_schedule_receipts_pending ON schedule_receipts(created_at, message_id) WHERE published=0",
			`#CREATE TABLE IF NOT EXISTS schedule_run_intents.*FOREIGN KEY \(schedule_id, due_at\)`,
			"INSERT INTO schedule_run_intents (schedule_id,due_at,run_at,worker_id)"}},
		{32, []string{"ALTER TABLE approval_grants ADD COLUMN expires_at", "UPDATE approval_grants SET expires_at", "CREATE INDEX idx_approval_grants_expiry"}},
		{33, []string{"CREATE TABLE action_execution_receipts"}},
		{34, []string{"CREATE TABLE IF NOT EXISTS action_approval_receipts"}},
		{31, []string{"UPDATE messages AS echo SET internal=1", "UPDATE events SET payload=json_set(payload,'$.internal',json('true'))"}},
	}
	m := New(nil, nil, nil, nil, nil, nil, nil, Options{})
	migrations := m.Migrations()
	if len(migrations) != 34 || m.ID() != "chat" || !reflect.DeepEqual(m.DependsOn(), []string{"sessions"}) {
		t.Fatalf("chat migration registration does not match module identity and dependencies")
	}
	for i, m := range migrations {
		if m.Version != i+1 || m.Name == "" || m.Up == nil {
			t.Fatalf("migration #%d is not registered consecutively: %+v", i+1, m)
		}
	}
	for _, spec := range versions {
		migration := migrations[spec.version-1]
		t.Run(fmt.Sprintf("%d/%s", migration.Version, migration.Name), func(t *testing.T) {
			faults := []int{-1, 0}
			if len(spec.sql) > 1 {
				faults = append(faults, len(spec.sql)-1)
			}
			for _, errorAt := range faults {
				t.Run(fmt.Sprintf("fault@%d", errorAt), func(t *testing.T) {
					f := unitLoop(t)
					f.sql.ExpectBegin()
					fault := errors.New("simulated schema write fault")
					for i, q := range spec.sql {
						pattern, raw := strings.CutPrefix(q, "#")
						if !raw {
							pattern = migrationMatch(q)
						}
						stmt := f.sql.ExpectExec(pattern)
						if i == errorAt {
							stmt.WillReturnError(fault)
							break
						}
						stmt.WillReturnResult(sqlmock.NewResult(1, 1))
					}
					if errorAt >= 0 {
						f.sql.ExpectRollback()
					} else {
						f.sql.ExpectCommit()
					}
					err := f.m.store.Write(t.Context(), func(tx *sql.Tx) error { return migration.Up(t.Context(), tx) })
					if errorAt == -1 && err != nil || errorAt >= 0 && !errors.Is(err, fault) {
						t.Fatalf("migration failure boundary = %v", err)
					}
				})
			}
		})
	}
}

func TestUnitSol95ChatMetricsBackfillUsesOriginalReplyIdentity(t *testing.T) {
	f := unitLoop(t)
	migration := f.m.Migrations()[20]
	f.sql.ExpectBegin()
	f.record("ALTER TABLE turn_metrics ADD COLUMN model")
	f.record("ALTER TABLE turn_metrics ADD COLUMN source")
	f.sql.ExpectQuery("SELECT at, payload FROM events WHERE type='usage.recorded'").
		WillReturnRows(sqlmock.NewRows([]string{"at", "payload"}).
			AddRow(nil, "bad timestamp").AddRow(100, "{broken").AddRow(110, `{"taskId":"ignored"}`).
			AddRow(120, `{"replyId":"stored","usage":{"totalTokens":4}}`).
			AddRow(140, `{"replyId":"new","usage":{"promptTokens":4,"completionTokens":5,"reasoningTokens":2,"totalTokens":3,"model":"provider"}}`).
			AddRow(150, `{"replyId":"orphan","usage":{"totalTokens":6}}`)).
		RowsWillBeClosed()
	f.sql.ExpectQuery("SELECT COUNT.*FROM turn_metrics WHERE reply_id =").WithArgs("stored").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	for _, id := range []string{"new", "orphan"} {
		f.sql.ExpectQuery("SELECT COUNT.*FROM turn_metrics WHERE reply_id =").WithArgs(id).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		wantSession := "owner"
		wantAt := int64(135)
		prompt, completion, reasoning, total, model := 4, 5, 2, 3, "provider"
		message := f.sql.ExpectQuery("SELECT session_id, at FROM messages").WithArgs(id)
		if id == "orphan" {
			message.WillReturnError(sql.ErrNoRows)
			wantSession, wantAt = "main", 150
			prompt, completion, reasoning, total, model = 0, 0, 0, 6, ""
		} else {
			message.WillReturnRows(sqlmock.NewRows([]string{"session", "at"}).AddRow("owner", 135))
		}
		f.record("INSERT OR IGNORE INTO turn_metrics", "backfill:"+id, wantSession, id, wantAt, wantAt,
			prompt, completion, reasoning, total, model)
	}
	f.sql.ExpectCommit()
	if err := f.m.store.Write(t.Context(), func(tx *sql.Tx) error { return migration.Up(t.Context(), tx) }); err != nil {
		t.Fatal(err)
	}
}

func TestUnitSol95ChatMetricsBackfillHandlesMissingEventJournalAndWriteError(t *testing.T) {
	for _, label := range []string{"standalone without event journal", "cannot read projection", "cannot persist projection", "alter table fails"} {
		t.Run(label, func(t *testing.T) {
			f := unitLoop(t)
			migration := f.m.Migrations()[20]
			fault := errors.New("simulated migration failure")
			f.sql.ExpectBegin()
			if label == "alter table fails" {
				f.sql.ExpectExec("ALTER TABLE turn_metrics ADD COLUMN model").WillReturnError(fault)
				f.sql.ExpectRollback()
			} else {
				f.record("ALTER TABLE turn_metrics ADD COLUMN model")
				f.record("ALTER TABLE turn_metrics ADD COLUMN source")
				usage := f.sql.ExpectQuery("SELECT at, payload FROM events")
				if label == "standalone without event journal" {
					usage.WillReturnError(errors.New("no such table: events"))
					f.sql.ExpectCommit()
				} else {
					usage.WillReturnRows(sqlmock.NewRows([]string{"at", "payload"}).AddRow(250, `{"replyId":"new"}`)).RowsWillBeClosed()
					count := f.sql.ExpectQuery("SELECT COUNT.*FROM turn_metrics WHERE reply_id").WithArgs("new")
					if label == "cannot read projection" {
						count.WillReturnError(fault)
					} else {
						count.WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
						f.sql.ExpectQuery("SELECT session_id, at FROM messages").WithArgs("new").WillReturnError(sql.ErrNoRows)
						f.sql.ExpectExec("INSERT OR IGNORE INTO turn_metrics").WillReturnError(fault)
					}
					f.sql.ExpectRollback()
				}
			}
			err := f.m.store.Write(t.Context(), func(tx *sql.Tx) error { return migration.Up(t.Context(), tx) })
			if label == "standalone without event journal" {
				if err != nil {
					t.Fatalf("standalone schema could not create metrics columns: %v", err)
				}
			} else if !errors.Is(err, fault) {
				t.Fatalf("migration did not propagate schema or authoritative backfill failure: %v", err)
			}
		})
	}
}

func TestUnitSol95ChatApprovalMigrationRevokesOnlyAutomaticGrants(t *testing.T) {
	f := unitLoop(t)
	f.sql.ExpectBegin()
	for _, pattern := range []string{"ADD COLUMN task_id", "ADD COLUMN task_attempt", "ADD COLUMN dispatch_state",
		"CREATE UNIQUE INDEX idx_approvals_pending_task", "CREATE INDEX idx_approvals_task"} {
		f.record(pattern)
	}
	f.sql.ExpectQuery("SELECT session_id,tool,args,decided_by FROM approvals").
		WillReturnRows(sqlmock.NewRows([]string{"session_id", "tool", "args", "decided_by"}).
			AddRow("one", "write_file", `{"file_path":"workspace/draft.md"}`, "task_confirmation").
			AddRow("one", "edit", `{"file_path":"workspace/preserved.md"}`, "task_confirmation").
			AddRow("one", "edit", `{"file_path":"preserved.md"}`, "user").
			AddRow("other", "write", `{"file_path":"draft.md"}`, "user").AddRow("other", "edit", "{broken", "task_confirmation")).
		RowsWillBeClosed()
	f.record("DELETE FROM approval_grants WHERE", "one", "write", "path:draft.md")
	f.sql.ExpectCommit()
	if err := f.m.store.Write(t.Context(), func(tx *sql.Tx) error { return f.m.Migrations()[25].Up(t.Context(), tx) }); err != nil {
		t.Fatal(err)
	}
}
