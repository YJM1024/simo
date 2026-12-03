package chat

import (
	"net/http"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
)

func TestIntegrationWorkflowRecoveryKeepsScopedReceiptsAfterAdmission(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "0")
	for _, tc := range []struct {
		text, checkpoint, status, recovery, report, note string
	}{
		{"mock:stall", "stall", "paused", "stall_paused", "stall", "暂停工作流"},
		{"mock:budget-burn", "breaker", "partial", "marked_partial", "final_summary", "部分完成"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			site := newFollowupSite(t, llm.NewMock())
			mux := http.NewServeMux()
			site.chat.Register(mux)
			site.tasks.Register(mux)
			post := func(text string) Message {
				t.Helper()
				reply := fiveHTTP(t, mux, http.MethodPost, "/api/chat", map[string]any{"sessionId": site.work, "text": text}, http.StatusAccepted)
				userID := stringArg(reply, "messageId")
				if userID == "" {
					t.Fatalf("chat request was not durably accepted: %v", reply)
				}
				site.chat.wg.Wait()
				var agent Message
				if err := site.db.QueryRow(t.Context(), `SELECT m.id,m.status,m.text FROM events user_event JOIN events reply_event
					ON reply_event.id>user_event.id JOIN messages m ON m.id=json_extract(reply_event.payload,'$.id')
					WHERE user_event.type=? AND json_extract(user_event.payload,'$.id')=? AND reply_event.type=? AND m.session_id=?
					ORDER BY reply_event.id LIMIT 1`, eventlog.TypeMessageCreated, userID, eventlog.TypeReplyCreated, site.work).
					Scan(&agent.ID, &agent.Status, &agent.Text); err != nil {
					t.Fatalf("accepted request %s has no durable reply: %v", userID, err)
				}
				return agent
			}

			i95ChatExec(t, site.chat, `CREATE TRIGGER fixture_block_workflow_admission BEFORE INSERT ON workflows
				BEGIN SELECT RAISE(ABORT, 'temporary workflow storage fault'); END`)
			fallback := post(tc.text)
			if fallback.Status != StatusDone || fallback.Text == "" || strings.Contains(fallback.Text, tc.note) {
				t.Fatalf("failed workflow admission reported an uncommitted recovery: %+v", fallback)
			}
			assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM workflows WHERE session_id=?", 0, site.work)
			assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM report_log WHERE session_id=?", 0, site.work)
			i95ChatExec(t, site.chat, "DROP TRIGGER fixture_block_workflow_admission")

			confirmed := post(tc.text)
			if confirmed.Status != StatusDone || !strings.Contains(confirmed.Text, tc.note) || confirmed.ID == fallback.ID {
				t.Fatalf("repaired workflow did not produce the corresponding recovery notice: %+v", confirmed)
			}
			response := fiveHTTP(t, mux, http.MethodGet, "/api/workflows?sessionId="+site.work, nil, http.StatusOK)
			workflow := sol30Object(t, i95ChatItems(t, response["workflows"], 1)[0])
			id := stringArg(workflow, "id")
			if id == "" || workflow["sessionId"] != site.work || workflow["status"] != tc.status {
				t.Fatalf("recovery escaped the authorized conversation or persisted the wrong state: %v", workflow)
			}
			assertDeliveryCount(t, site.chat, `SELECT COUNT(*) FROM runtime_checkpoints
				WHERE scope='workflow' AND ref_id=? AND reason=? AND json_extract(state_json,'$.status')=?`, 1, id, tc.checkpoint, tc.status)
			assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM recovery_actions WHERE scope='workflow' AND ref_id=? AND action=?", 1, id, tc.recovery)
			assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM report_log WHERE session_id=? AND workflow_id=? AND kind=?", 1, site.work, id, tc.report)
			assertDeliveryCount(t, site.chat, "SELECT COUNT(*) FROM report_log WHERE session_id<>? AND workflow_id=?", 0, site.work, id)
		})
	}
}
