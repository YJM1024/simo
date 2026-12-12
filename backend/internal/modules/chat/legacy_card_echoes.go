package chat

import (
	"context"
	"database/sql"
)

const legacyCardEchoPrefix = "（M2 Mock 模型）收到你的消息："
const legacyCardEchoSuffix = "。真实模型在 -model real / SIMO_LLM=deepseek 时启用。"

// Historical mock replies copied the complete card control message into a
// public message. A card action receipt and the preceding input identify that
// old echo without treating the same words in normal replies as control data.
func hideLegacyCardEchoes(ctx context.Context, tx *sql.Tx) error {
	result, err := tx.ExecContext(ctx, `UPDATE messages AS echo SET internal=1
		WHERE echo.role='agent' AND echo.status='done' AND echo.internal=0 AND echo.text LIKE ?
		AND EXISTS (
			SELECT 1 FROM messages source
			JOIN card_action_receipts receipt ON
				CASE WHEN json_valid(receipt.result_json) THEN json_extract(receipt.result_json,'$.messageId') END=source.id
			JOIN message_cards card ON card.id=receipt.card_id AND card.session_id=source.session_id
			WHERE source.id=(
				SELECT previous.id FROM messages previous
				WHERE previous.session_id=echo.session_id AND previous.role='user' AND previous.sequence<echo.sequence
				ORDER BY previous.sequence DESC LIMIT 1
			) AND source.internal=1 AND receipt.status='done'
			AND instr(source.text, '[卡片操作] cardId=' || card.id || ' actionId=' || receipt.action_id || ' action=')=1
			AND echo.text=? || source.text || ?
		)`, legacyCardEchoPrefix+"[卡片操作]%", legacyCardEchoPrefix, legacyCardEchoSuffix)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil || changed == 0 {
		return err
	}
	// Preserve original text and durable event ordering for auditing. Mark the
	// existing event payloads so every fragment can be excluded from replay.
	_, err = tx.ExecContext(ctx, `UPDATE events SET payload=json_set(payload,'$.internal',json('true'))
		WHERE type IN ('message.created','message.delta','message.done','reply.created','reply.delta','reply.done','reply.retracted','trace.reasoning')
		AND CASE WHEN json_valid(payload)
			THEN COALESCE(NULLIF(json_extract(payload,'$.id'),''),json_extract(payload,'$.messageId'))
		END IN (SELECT id FROM messages WHERE role='agent' AND internal=1 AND text LIKE ?)`, legacyCardEchoPrefix+"[卡片操作]%")
	return err
}
