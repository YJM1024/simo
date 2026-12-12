package chat

import (
	"context"
	"database/sql"
	"encoding/json"

	"simo/internal/platform/sqlite"
)

// migrations 创建 messages 表（v1）与 M2 的 turns/decisions（v2）。
func migrations() []sqlite.Migration {
	return []sqlite.Migration{
		{
			Version: 1,
			Name:    "create messages",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS messages (
					id TEXT PRIMARY KEY,
					session_id TEXT NOT NULL,
					role TEXT NOT NULL,
					text TEXT NOT NULL,
					at INTEGER NOT NULL,
					status TEXT NOT NULL
				)`); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_messages_session_at ON messages(session_id, at)`)
				return err
			},
		},
		{
			Version: 2,
			Name:    "create turns and decisions",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS turns (
					id TEXT PRIMARY KEY,
					session_id TEXT NOT NULL,
					status TEXT NOT NULL,
					started_at INTEGER NOT NULL,
					ended_at INTEGER NOT NULL DEFAULT 0
				)`); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_turns_session ON turns(session_id, started_at)`); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS decisions (
					id TEXT PRIMARY KEY,
					turn_id TEXT NOT NULL,
					kind TEXT NOT NULL,
					payload TEXT NOT NULL,
					created_at INTEGER NOT NULL
				)`); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_decisions_turn ON decisions(turn_id, created_at)`)
				return err
			},
		},
		{
			Version: 3,
			Name:    "create tool approvals",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS approvals (
					id TEXT PRIMARY KEY,
					tool TEXT NOT NULL,
					args TEXT NOT NULL,
					status TEXT NOT NULL,
					result TEXT NOT NULL DEFAULT '',
					created_at INTEGER NOT NULL,
					decided_at INTEGER NOT NULL DEFAULT 0
				)`); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_approvals_status ON approvals(status, created_at)`)
				return err
			},
		},
		{
			Version: 4,
			Name:    "create uploads and message attachments",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS uploads (
					id TEXT PRIMARY KEY,
					session_id TEXT NOT NULL,
					name TEXT NOT NULL,
					rel_path TEXT NOT NULL,
					mime TEXT NOT NULL,
					size INTEGER NOT NULL,
					created_at INTEGER NOT NULL
				)`); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_uploads_session ON uploads(session_id, created_at)`); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS message_attachments (
					id TEXT PRIMARY KEY,
					message_id TEXT NOT NULL,
					upload_id TEXT NOT NULL,
					name TEXT NOT NULL,
					rel_path TEXT NOT NULL,
					mime TEXT NOT NULL,
					size INTEGER NOT NULL,
					created_at INTEGER NOT NULL
				)`); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_message_attachments_message ON message_attachments(message_id, created_at)`)
				return err
			},
		},
		{
			Version: 5,
			Name:    "extend approvals for M9 sandbox",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				columns := []string{
					`ALTER TABLE approvals ADD COLUMN risk TEXT NOT NULL DEFAULT ''`,
					`ALTER TABLE approvals ADD COLUMN sandbox TEXT NOT NULL DEFAULT ''`,
					`ALTER TABLE approvals ADD COLUMN session_id TEXT NOT NULL DEFAULT ''`,
					`ALTER TABLE approvals ADD COLUMN decision TEXT NOT NULL DEFAULT ''`,
				}
				for _, statement := range columns {
					if _, err := tx.ExecContext(ctx, statement); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version: 6,
			Name:    "create session approval grants",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS approval_grants (
					id TEXT PRIMARY KEY,
					session_id TEXT NOT NULL,
					tool TEXT NOT NULL,
					grant_key TEXT NOT NULL,
					created_at INTEGER NOT NULL,
					UNIQUE(session_id, tool, grant_key)
				)`); err != nil {
					return err
				}
				return nil
			},
		},
		{
			Version: 7,
			Name:    "add message task and workflow metadata",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				for _, stmt := range []string{
					`ALTER TABLE messages ADD COLUMN task_id TEXT NOT NULL DEFAULT ''`,
					`ALTER TABLE messages ADD COLUMN workflow_id TEXT NOT NULL DEFAULT ''`,
				} {
					if _, err := tx.ExecContext(ctx, stmt); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version: 8,
			Name:    "add message approval report metadata",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				for _, stmt := range []string{
					`ALTER TABLE messages ADD COLUMN tool TEXT NOT NULL DEFAULT ''`,
					`ALTER TABLE messages ADD COLUMN approval_id TEXT NOT NULL DEFAULT ''`,
				} {
					if _, err := tx.ExecContext(ctx, stmt); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version: 9,
			Name:    "create schedules",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				for _, stmt := range []string{
					`CREATE TABLE IF NOT EXISTS schedules (
						id TEXT PRIMARY KEY,
						session_id TEXT NOT NULL,
						title TEXT NOT NULL DEFAULT '',
						trigger_type TEXT NOT NULL,
						trigger_expr TEXT NOT NULL,
						timezone TEXT NOT NULL DEFAULT '',
						prompt TEXT NOT NULL,
						enabled INTEGER NOT NULL DEFAULT 1,
						next_run_at INTEGER NOT NULL DEFAULT 0,
						last_run_at INTEGER NOT NULL DEFAULT 0,
						last_status TEXT NOT NULL DEFAULT 'pending',
						run_count INTEGER NOT NULL DEFAULT 0,
						created_at INTEGER NOT NULL,
						updated_at INTEGER NOT NULL
					)`,
					`CREATE INDEX IF NOT EXISTS idx_schedules_due ON schedules(enabled, next_run_at)`,
					`CREATE TABLE IF NOT EXISTS schedule_fires (
						schedule_id TEXT NOT NULL,
						due_at INTEGER NOT NULL,
						created_at INTEGER NOT NULL,
						PRIMARY KEY(schedule_id, due_at)
					)`,
				} {
					if _, err := tx.ExecContext(ctx, stmt); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version: 10,
			Name:    "add message category",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, `ALTER TABLE messages ADD COLUMN category TEXT NOT NULL DEFAULT ''`); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `UPDATE messages SET category = 'consultation' WHERE role = 'agent'`)
				return err
			},
		},
		{
			Version: 11,
			Name:    "add message reply_to",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `ALTER TABLE messages ADD COLUMN reply_to_id TEXT NOT NULL DEFAULT ''`)
				return err
			},
		},
		{
			Version: 12,
			Name:    "M19 long runtime",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				for _, stmt := range []string{
					`CREATE TABLE IF NOT EXISTS tool_effects (
						effect_key TEXT PRIMARY KEY,
						session_id TEXT NOT NULL,
						task_id TEXT NOT NULL DEFAULT '',
						attempt INTEGER NOT NULL DEFAULT 1,
						tool TEXT NOT NULL,
						result_ref TEXT NOT NULL DEFAULT '',
						status TEXT NOT NULL,
						created_at INTEGER NOT NULL
					)`,
					`CREATE INDEX IF NOT EXISTS idx_tool_effects_session ON tool_effects(session_id)`,
					`CREATE TABLE IF NOT EXISTS runtime_checkpoints (
						id TEXT PRIMARY KEY,
						scope TEXT NOT NULL,
						ref_id TEXT NOT NULL,
						attempt INTEGER NOT NULL DEFAULT 1,
						at INTEGER NOT NULL,
						event_seq INTEGER NOT NULL DEFAULT 0,
						state_json TEXT NOT NULL DEFAULT '{}',
						reason TEXT NOT NULL DEFAULT '',
						created_at INTEGER NOT NULL,
						UNIQUE(scope, ref_id, attempt, at)
					)`,
					`CREATE TABLE IF NOT EXISTS recovery_actions (
						id TEXT PRIMARY KEY,
						at INTEGER NOT NULL,
						scope TEXT NOT NULL,
						ref_id TEXT NOT NULL,
						action TEXT NOT NULL,
						detail_json TEXT NOT NULL DEFAULT '{}',
						event_seq INTEGER NOT NULL DEFAULT 0
					)`,
					`CREATE TABLE IF NOT EXISTS report_log (
						report_key TEXT PRIMARY KEY,
						session_id TEXT NOT NULL,
						workflow_id TEXT NOT NULL DEFAULT '',
						task_id TEXT NOT NULL DEFAULT '',
						kind TEXT NOT NULL,
						message_id TEXT NOT NULL DEFAULT '',
						at INTEGER NOT NULL
					)`,
					`ALTER TABLE approvals ADD COLUMN expires_at INTEGER NOT NULL DEFAULT 0`,
					`ALTER TABLE approvals ADD COLUMN timeout_action TEXT NOT NULL DEFAULT 'deny_and_pause'`,
					`ALTER TABLE approvals ADD COLUMN context_json TEXT NOT NULL DEFAULT '{}'`,
					`ALTER TABLE approvals ADD COLUMN notified_at INTEGER NOT NULL DEFAULT 0`,
					`ALTER TABLE approvals ADD COLUMN decided_by TEXT NOT NULL DEFAULT ''`,
				} {
					if _, err := tx.ExecContext(ctx, stmt); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version: 13,
			Name:    "M24 team v1",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				for _, stmt := range []string{
					`CREATE TABLE IF NOT EXISTS teams (
						id TEXT PRIMARY KEY, name TEXT NOT NULL, lead_session_id TEXT NOT NULL,
						status TEXT NOT NULL DEFAULT 'active', created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
					)`,
					`CREATE INDEX IF NOT EXISTS idx_teams_lead ON teams(lead_session_id)`,
					`CREATE TABLE IF NOT EXISTS team_members (
						id TEXT PRIMARY KEY, team_id TEXT NOT NULL, session_id TEXT NOT NULL UNIQUE,
						role_key TEXT NOT NULL DEFAULT '', role_type TEXT NOT NULL DEFAULT 'generic',
						agent_id TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active', created_at INTEGER NOT NULL
					)`,
					`CREATE INDEX IF NOT EXISTS idx_team_members_team ON team_members(team_id, status)`,
					`CREATE TABLE IF NOT EXISTS team_messages (
						id TEXT PRIMARY KEY, team_id TEXT NOT NULL, from_session_id TEXT NOT NULL,
						to_session_id TEXT NOT NULL, kind TEXT NOT NULL DEFAULT 'direct',
						payload_json TEXT NOT NULL DEFAULT '{}', status TEXT NOT NULL DEFAULT 'queued',
						correlation_id TEXT NOT NULL DEFAULT '', idempotency_key TEXT NOT NULL UNIQUE,
						created_at INTEGER NOT NULL, delivered_at INTEGER NOT NULL DEFAULT 0
					)`,
					`CREATE INDEX IF NOT EXISTS idx_team_messages_to ON team_messages(to_session_id, status, created_at)`,
					`CREATE TABLE IF NOT EXISTS team_triggers (
						id TEXT PRIMARY KEY, team_id TEXT NOT NULL, from_member_id TEXT NOT NULL DEFAULT '',
						to_member_id TEXT NOT NULL DEFAULT '', on_event TEXT NOT NULL DEFAULT '',
						condition_json TEXT NOT NULL DEFAULT '{}', action_json TEXT NOT NULL DEFAULT '{}',
						status TEXT NOT NULL DEFAULT 'active', retry_count INTEGER NOT NULL DEFAULT 0,
						max_retries INTEGER NOT NULL DEFAULT 2, idempotency_key TEXT NOT NULL UNIQUE,
						created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
					)`,
					`CREATE TABLE IF NOT EXISTS team_deliverables (
						id TEXT PRIMARY KEY, team_id TEXT NOT NULL, from_member_id TEXT NOT NULL DEFAULT '',
						to_member_id TEXT NOT NULL DEFAULT '', kind TEXT NOT NULL DEFAULT 'summary',
						artifact_id TEXT NOT NULL DEFAULT '', ref_path TEXT NOT NULL DEFAULT '',
						summary TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'ready',
						created_at INTEGER NOT NULL
					)`,
				} {
					if _, err := tx.ExecContext(ctx, stmt); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version: 14,
			Name:    "M25 team v2 templates/triggers",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				for _, stmt := range []string{
					`CREATE TABLE IF NOT EXISTS team_templates (
						id TEXT PRIMARY KEY, name TEXT NOT NULL, version INTEGER NOT NULL DEFAULT 1,
						inherits_from TEXT NOT NULL DEFAULT '', base_persona TEXT NOT NULL DEFAULT 'simo',
						status TEXT NOT NULL DEFAULT 'active', created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
					)`,
					`CREATE TABLE IF NOT EXISTS team_template_roles (
						id TEXT PRIMARY KEY, template_id TEXT NOT NULL, role_key TEXT NOT NULL,
						title TEXT NOT NULL, role_type TEXT NOT NULL DEFAULT 'generic',
						agent_id TEXT NOT NULL DEFAULT '', persona_override TEXT NOT NULL DEFAULT '',
						tools_json TEXT NOT NULL DEFAULT '[]', model TEXT NOT NULL DEFAULT '',
						responsibilities TEXT NOT NULL DEFAULT '', inputs_json TEXT NOT NULL DEFAULT '[]',
						outputs_json TEXT NOT NULL DEFAULT '[]', inherits_from TEXT NOT NULL DEFAULT '',
						order_index INTEGER NOT NULL DEFAULT 0,
						UNIQUE(template_id, role_key)
					)`,
					`CREATE TABLE IF NOT EXISTS team_member_roles (
						team_id TEXT NOT NULL, member_id TEXT NOT NULL, template_id TEXT NOT NULL DEFAULT '',
						role_key TEXT NOT NULL DEFAULT '', persona_version TEXT NOT NULL DEFAULT 'v1',
						PRIMARY KEY(team_id, member_id)
					)`,
				} {
					if _, err := tx.ExecContext(ctx, stmt); err != nil {
						return err
					}
				}
				// V2 团队可挂模板；V1 团队为空。
				for _, stmt := range []string{
					`ALTER TABLE teams ADD COLUMN template_id TEXT NOT NULL DEFAULT ''`,
					`ALTER TABLE teams ADD COLUMN template_version INTEGER NOT NULL DEFAULT 0`,
				} {
					if _, err := tx.ExecContext(ctx, stmt); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version: 15,
			Name:    "M26 view schema pages",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				for _, stmt := range []string{
					`CREATE TABLE IF NOT EXISTS view_pages (
						id TEXT PRIMARY KEY, session_id TEXT NOT NULL, title TEXT NOT NULL DEFAULT '',
						schema_json TEXT NOT NULL, current_version INTEGER NOT NULL DEFAULT 0,
						status TEXT NOT NULL DEFAULT 'active', created_by TEXT NOT NULL DEFAULT 'agent',
						created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
					)`,
					`CREATE INDEX IF NOT EXISTS idx_view_pages_session ON view_pages(session_id, status, updated_at DESC)`,
					`CREATE TABLE IF NOT EXISTS view_versions (
						page_id TEXT NOT NULL, version INTEGER NOT NULL, schema_json TEXT NOT NULL,
						created_by TEXT NOT NULL, created_at INTEGER NOT NULL, base_version INTEGER NOT NULL DEFAULT 0,
						reason TEXT NOT NULL DEFAULT '', schema_hash TEXT NOT NULL DEFAULT '',
						PRIMARY KEY(page_id, version)
					)`,
					`CREATE INDEX IF NOT EXISTS idx_view_versions_page ON view_versions(page_id, version DESC)`,
				} {
					if _, err := tx.ExecContext(ctx, stmt); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version: 16,
			Name:    "M41 interactive cards",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				for _, stmt := range []string{
					`CREATE TABLE IF NOT EXISTS message_cards (
						id TEXT PRIMARY KEY, session_id TEXT NOT NULL, message_id TEXT NOT NULL,
						schema_json TEXT NOT NULL, fallback_text TEXT NOT NULL,
						version INTEGER NOT NULL DEFAULT 1, status TEXT NOT NULL DEFAULT 'active',
						expires_at INTEGER NOT NULL DEFAULT 0,
						created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
					)`,
					`CREATE INDEX IF NOT EXISTS idx_message_cards_session ON message_cards(session_id, updated_at DESC)`,
					`CREATE INDEX IF NOT EXISTS idx_message_cards_message ON message_cards(message_id)`,
					`CREATE TABLE IF NOT EXISTS card_versions (
						card_id TEXT NOT NULL, version INTEGER NOT NULL, schema_json TEXT NOT NULL,
						fallback_text TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL,
						PRIMARY KEY(card_id, version)
					)`,
					`CREATE TABLE IF NOT EXISTS card_action_receipts (
						card_id TEXT NOT NULL, action_id TEXT NOT NULL, payload_hash TEXT NOT NULL,
						idempotency_key TEXT NOT NULL UNIQUE, status TEXT NOT NULL DEFAULT 'processing',
						result_json TEXT NOT NULL DEFAULT '{}', created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
						PRIMARY KEY(card_id, action_id, payload_hash)
					)`,
				} {
					if _, err := tx.ExecContext(ctx, stmt); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version: 17,
			Name:    "M43 message auto route audit",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				for _, stmt := range []string{
					`CREATE TABLE IF NOT EXISTS message_routes (
						message_id TEXT PRIMARY KEY, from_session_id TEXT NOT NULL DEFAULT '',
						to_session_id TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '',
						created_at INTEGER NOT NULL
					)`,
					`CREATE INDEX IF NOT EXISTS idx_message_routes_to ON message_routes(to_session_id, created_at)`,
				} {
					if _, err := tx.ExecContext(ctx, stmt); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version: 18,
			Name:    "M55 streaming recovery finished_at",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `ALTER TABLE messages ADD COLUMN finished_at INTEGER NOT NULL DEFAULT 0`)
				return err
			},
		},
		{
			Version: 19,
			Name:    "M79 hide legacy internal control messages",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, `ALTER TABLE messages ADD COLUMN internal INTEGER NOT NULL DEFAULT 0`); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `UPDATE messages SET internal = 1
					WHERE role IN ('user','system') AND (
						text LIKE '[卡片操作]%' OR text LIKE '[系统]%' OR text LIKE '[内部]%'
						OR text LIKE '[tool]%' OR text LIKE '[工具]%'
					)`)
				return err
			},
		},
		{
			Version: 20,
			Name:    "M90 per-turn metrics",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS turn_metrics (
					turn_id TEXT PRIMARY KEY,
					session_id TEXT NOT NULL,
					reply_id TEXT NOT NULL DEFAULT '',
					status TEXT NOT NULL,
					started_at INTEGER NOT NULL,
					first_token_at INTEGER NOT NULL DEFAULT 0,
					finished_at INTEGER NOT NULL,
					ttft_ms INTEGER NOT NULL DEFAULT 0,
					duration_ms INTEGER NOT NULL DEFAULT 0,
					prompt_tokens INTEGER NOT NULL DEFAULT 0,
					completion_tokens INTEGER NOT NULL DEFAULT 0,
					reasoning_tokens INTEGER NOT NULL DEFAULT 0,
					total_tokens INTEGER NOT NULL DEFAULT 0
				)`); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_turn_metrics_started
					ON turn_metrics(started_at)`); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_turn_metrics_session
					ON turn_metrics(session_id, started_at)`)
				return err
			},
		},
		{
			Version: 21,
			Name:    "M91 metrics model/source and usage backfill",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				for _, stmt := range []string{
					`ALTER TABLE turn_metrics ADD COLUMN model TEXT NOT NULL DEFAULT ''`,
					`ALTER TABLE turn_metrics ADD COLUMN source TEXT NOT NULL DEFAULT 'live'`,
				} {
					if _, err := tx.ExecContext(ctx, stmt); err != nil {
						return err
					}
				}
				rows, err := tx.QueryContext(ctx, `SELECT at, payload FROM events WHERE type='usage.recorded' ORDER BY id ASC`)
				if err != nil {
					// chat 独立迁移测试没有 eventlog 表；正式启动时 eventlog 已存在，
					// 此时跳过回填，API 仍以 usage.recorded 为 token 权威。
					return nil
				}
				type usagePayload struct {
					ReplyID string `json:"replyId"`
					Usage   struct {
						PromptTokens     int64  `json:"promptTokens"`
						CompletionTokens int64  `json:"completionTokens"`
						ReasoningTokens  int64  `json:"reasoningTokens"`
						TotalTokens      int64  `json:"totalTokens"`
						Model            string `json:"model"`
					} `json:"usage"`
				}
				type usageRow struct {
					at      int64
					payload usagePayload
				}
				usageRows := make([]usageRow, 0, 16)
				for rows.Next() {
					var at int64
					var raw string
					if err := rows.Scan(&at, &raw); err != nil {
						continue
					}
					var payload usagePayload
					if json.Unmarshal([]byte(raw), &payload) == nil && payload.ReplyID != "" {
						usageRows = append(usageRows, usageRow{at: at, payload: payload})
					}
				}
				_ = rows.Close()
				for _, item := range usageRows {
					var exists int
					if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM turn_metrics WHERE reply_id = ?`, item.payload.ReplyID).Scan(&exists); err != nil {
						return err
					}
					if exists > 0 {
						continue
					}
					var sessionID string
					var messageAt int64
					lookupErr := tx.QueryRowContext(ctx, `SELECT session_id, at FROM messages WHERE id = ?`, item.payload.ReplyID).Scan(&sessionID, &messageAt)
					if lookupErr != nil {
						sessionID = "main"
						messageAt = item.at
					}
					total := countedModelTokens(item.payload.Usage.TotalTokens, item.payload.Usage.PromptTokens, item.payload.Usage.CompletionTokens)
					if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO turn_metrics(
						turn_id, session_id, reply_id, status, started_at, first_token_at, finished_at,
						ttft_ms, duration_ms, prompt_tokens, completion_tokens, reasoning_tokens, total_tokens,
						model, source)
						VALUES (?, ?, ?, 'done', ?, 0, ?, 0, 0, ?, ?, ?, ?, ?, 'backfill')`,
						"backfill:"+item.payload.ReplyID, sessionID, item.payload.ReplyID, messageAt, messageAt,
						item.payload.Usage.PromptTokens, item.payload.Usage.CompletionTokens,
						item.payload.Usage.ReasoningTokens, total, item.payload.Usage.Model); err != nil {
						return err
					}
				}
				return nil
			},
		},
		{
			Version: 22,
			Name:    "chat client mutation idempotency",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS client_mutations (
					id TEXT PRIMARY KEY,
					session_id TEXT NOT NULL,
					message_id TEXT NOT NULL DEFAULT '',
					created_at INTEGER NOT NULL,
					updated_at INTEGER NOT NULL
				)`); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_client_mutations_created
					ON client_mutations(created_at)`)
				return err
			},
		},
		{
			Version: 23,
			Name:    "session read cursors",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				// 会话级未读游标：last_read_at 与 messages.at 同为 Unix 毫秒，
				// 判定直接比较消息时间，口径唯一（跨时区/时钟由同一时钟源写入）。
				if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS session_read_cursors (
					session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
					last_read_at INTEGER NOT NULL,
					last_read_message_id TEXT,
					updated_at TEXT NOT NULL
				)`); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_session_read_cursors_updated
					ON session_read_cursors(updated_at)`)
				return err
			},
		},
		{
			// P1-CONV-009：任务卡片批次列。spec 记为 chat v23，但 v23 已被
			// session_read_cursors 占用，故顺延为 v24（只加列，行为与 spec 一致）。
			Version: 24,
			Name:    "message batch id for task cards",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, `ALTER TABLE messages ADD COLUMN batch_id TEXT NOT NULL DEFAULT ''`); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_messages_batch ON messages(batch_id)`)
				return err
			},
		},
		{
			// 思考模式的历史重放：assistant 消息的 reasoning_content 必须随请求回传，
			// 所以把它和消息一起持久化。旧行默认空串，重放时由 provider 补占位。
			Version: 25,
			Name:    "message reasoning content",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `ALTER TABLE messages ADD COLUMN reasoning_content TEXT NOT NULL DEFAULT ''`)
				return err
			},
		},
		{
			Version: 26,
			Name:    "task approval ownership and single execution",
			Up:      migrateTaskApprovals,
		},
		{
			Version: 27, Name: "custom view action receipts",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `CREATE TABLE view_action_receipts (
					id TEXT PRIMARY KEY, page_id TEXT NOT NULL, request_hash TEXT NOT NULL,
					response_status INTEGER NOT NULL DEFAULT 0,
					response_json TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL
				)`)
				return err
			},
		},
		{
			Version: 28, Name: "durable message insertion order",
			Up: func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `
					ALTER TABLE messages ADD COLUMN sequence INTEGER;
					UPDATE messages SET sequence = rowid;
					CREATE UNIQUE INDEX idx_messages_sequence ON messages(sequence);
					CREATE INDEX idx_messages_session_time_sequence ON messages(session_id, at, sequence);
					CREATE TRIGGER assign_message_sequence AFTER INSERT ON messages
					WHEN NEW.sequence IS NULL BEGIN
						UPDATE messages SET sequence = (SELECT COALESCE(MAX(sequence), 0) + 1 FROM messages)
						WHERE id = NEW.id;
					END;`)
				return err
			},
		},
		{
			Version: 29, Name: "scheduled delivery intents and receipts",
			Up: migrateScheduleDelivery,
		},
		{Version: 30, Name: "correct historical reasoning token totals", Up: repairLegacyTokenTotals},
		{Version: 31, Name: "hide historical card control echoes", Up: hideLegacyCardEchoes},
		{Version: 32, Name: "expire session grants from their original approval time", Up: addGrantDeadlines},
		{Version: 33, Name: "store action results by request key", Up: migrateActionReceipts},
		{Version: 34, Name: "bind approval requests to action receipts", Up: migrateActionApprovalReceipts},
	}
}
