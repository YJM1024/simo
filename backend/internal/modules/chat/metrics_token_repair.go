package chat

import (
	"context"
	"database/sql"

	"simo/internal/core/eventlog"
)

func repairLegacyTokenTotals(ctx context.Context, tx *sql.Tx) error {
	// These two legacy writers inflated totals only as far as this exact sum.
	const inflated = `source IN ('live', 'backfill') AND reasoning_tokens > 0
		AND total_tokens = prompt_tokens + completion_tokens + reasoning_tokens`
	var hasEvents bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sqlite_master
		WHERE type = 'table' AND name = 'events')`).Scan(&hasEvents); err != nil {
		return err
	}
	if !hasEvents {
		_, err := tx.ExecContext(ctx, `UPDATE turn_metrics SET total_tokens = prompt_tokens + completion_tokens WHERE `+inflated)
		return err
	}
	_, err := tx.ExecContext(ctx, `WITH reports AS (
		SELECT id, json_extract(body, '$.replyId') AS reply_id, COALESCE(json_extract(body, '$.sessionId'), '') AS session_id,
			COALESCE(json_extract(body, '$.usage.promptTokens'), 0) AS prompt,
			COALESCE(json_extract(body, '$.usage.completionTokens'), 0) AS completion,
			COALESCE(json_extract(body, '$.usage.reasoningTokens'), 0) AS reasoning,
			CASE WHEN json_type(body, '$.usage.totalTokens') = 'integer'
				THEN json_extract(body, '$.usage.totalTokens') ELSE 0 END AS total
		FROM (
			SELECT id, CASE WHEN json_valid(payload) THEN payload ELSE '{}' END AS body
			FROM events WHERE type = ?
		)
		WHERE json_type(body, '$.usage') = 'object' AND json_type(body, '$.replyId') = 'text'
	), reported_usage AS MATERIALIZED (
		SELECT id, reply_id, session_id, prompt, completion, reasoning,
			CASE WHEN total > 0 THEN total ELSE prompt + completion END AS total
		FROM reports WHERE reply_id <> ''
	)
	UPDATE turn_metrics AS metric
	SET total_tokens = COALESCE(CASE metric.source
		WHEN 'live' THEN (
			SELECT SUM(usage.total) FROM reported_usage AS usage
			WHERE usage.reply_id = metric.reply_id AND (usage.session_id = '' OR usage.session_id = metric.session_id)
			GROUP BY usage.reply_id
			HAVING SUM(usage.prompt) = metric.prompt_tokens AND SUM(usage.completion) = metric.completion_tokens
				AND SUM(usage.reasoning) = metric.reasoning_tokens
		)
		WHEN 'backfill' THEN (
			SELECT usage.total FROM reported_usage AS usage
			WHERE usage.reply_id = metric.reply_id AND (usage.session_id = '' OR usage.session_id = metric.session_id)
				AND usage.prompt = metric.prompt_tokens AND usage.completion = metric.completion_tokens
				AND usage.reasoning = metric.reasoning_tokens
			ORDER BY usage.id ASC LIMIT 1
		)
	END, prompt_tokens + completion_tokens)
	WHERE `+inflated, eventlog.TypeUsageRecorded)
	return err
}
