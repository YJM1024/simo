package chat

import (
	"net/http"
	"reflect"
	"testing"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
)

func TestIntegrationI95ProjectionWorkbenchReadActionRecoversWithTheSamePublishedView(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "财务复核工作台")
	other := i95ChatSession(t, mux, "main", "独立待办")
	local, err := m.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: owner, Title: "检查对账金额"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: other, Title: "另一会话的任务"}); err != nil {
		t.Fatal(err)
	}
	const page = "view-confirmed-finance-work"
	board := i95ViewBlock("work", "table", nil)
	board["data"] = map[string]any{"action": "task.list", "fields": []string{"id", "title", "sessionId"}}
	control := i95ViewBlock("controls", "action", nil)
	control["actions"] = []any{map[string]any{"id": "inspect", "action": "task.list"}}
	schema := i95ViewSchema(board, control)
	schema["equivalence"] = map[string]any{"chatPrompt": "查看本会话当前待办"}
	created := i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": owner, "pageId": page, "reason": "显示复核工作", "schema": schema})
	if created["version"] != float64(1) {
		t.Fatalf("view creation returned no original version: %v", created)
	}
	path := "/api/views/" + page
	action := map[string]any{"sessionId": owner, "source": map[string]any{"kind": "view", "pageId": page, "blockId": "controls", "actionId": "inspect"}}
	read := func() map[string]any {
		t.Helper()
		items := i95ChatItems(t, i95ChatAction(t, mux, "task.list", action), 1)
		got := sol30Object(t, items[0])
		if got["id"] != local.ID || got["sessionId"] != owner || got["title"] != local.Title {
			t.Fatalf("read button did not use the saved view's task owner: %v", got)
		}
		return got
	}
	original := read()
	i95ChatExec(t, m, "ALTER TABLE tasks RENAME TO retained_workbench_tasks")
	failed := fiveHTTP(t, mux, "POST", "/api/actions/task.list", action, http.StatusInternalServerError)
	if failed["error"] == nil || failed["data"] != nil || failed["ok"] == true {
		t.Fatalf("workbench read exposed a pretend empty result: %v", failed)
	}
	persisted := fiveHTTP(t, mux, "GET", path+"?sessionId="+owner, nil, http.StatusOK)
	if persisted["version"] != float64(1) || persisted["sessionId"] != owner {
		t.Fatalf("failed data read altered the underlying user view: %v", persisted)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_action_receipts WHERE page_id=?", 0, page)
	i95ChatExec(t, m, "ALTER TABLE retained_workbench_tasks RENAME TO tasks")
	if restored := read(); !reflect.DeepEqual(restored, original) {
		t.Fatalf("same view's read button returned a different task after recovery: before=%v after=%v", original, restored)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.source.pageId')=? AND json_extract(payload,'$.action')='task.list'", 2, eventlog.TypeActionExecuted, page)
}

func TestIntegrationI95ProjectionCardEditingAndActionSurviveUnreachableStateAndJournal(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "待复核表")
	id, message := i95ChatActionCard(t, mux, owner, fiveCardSchema("session.rename"))
	path := "/api/cards/" + id
	edit := map[string]any{"baseVersion": 1, "fallbackText": "第二版复核说明", "reason": "补充现有表格信息"}
	i95ChatExec(t, m, "ALTER TABLE message_cards RENAME TO retained_editable_cards")
	sol30ErrorCode(t, fiveHTTP(t, mux, "PATCH", path, edit, http.StatusInternalServerError), "CARD_INTERNAL")
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_versions WHERE card_id=?", 1, id)
	i95ChatExec(t, m, "ALTER TABLE retained_editable_cards RENAME TO message_cards")
	// Keep the update and its revision durable even if the independent event
	// source is temporarily unable to notify connected clients.
	i95ChatExec(t, m, `CREATE TRIGGER no_live_card_event BEFORE INSERT ON events
		WHEN NEW.type='card.updated' BEGIN SELECT RAISE(ABORT,'event stream unavailable'); END`)
	updated := sol30Object(t, fiveHTTP(t, mux, "PATCH", path, edit, http.StatusOK)["card"])
	if updated["version"] != float64(2) || updated["messageId"] != message || updated["fallbackText"] != edit["fallbackText"] {
		t.Fatalf("card update response lost the committed version: %v", updated)
	}
	sol30ErrorCode(t, fiveHTTP(t, mux, "PATCH", path, edit, http.StatusConflict), "CARD_BASE_CONFLICT")
	versions := i95ChatItems(t, fiveHTTP(t, mux, "GET", path+"/versions", nil, http.StatusOK)["versions"], 2)
	latest := sol30Object(t, versions[0])
	if latest["version"] != float64(2) || latest["reason"] != edit["reason"] || latest["fallbackText"] != edit["fallbackText"] {
		t.Fatalf("refresh did not recover the live update from the saved revision: %v", versions)
	}
	i95ChatExec(t, m, "DROP TRIGGER no_live_card_event")
	newTitle := "已复核表格"
	request := map[string]any{"baseVersion": 2, "payload": map[string]any{"id": owner, "title": newTitle}}
	first := fiveHTTP(t, mux, "POST", path+"/actions/inspect", request, http.StatusOK)
	second := fiveHTTP(t, mux, "POST", path+"/actions/inspect", request, http.StatusOK)
	if first["ok"] != true || second["idempotent"] != true || !reflect.DeepEqual(first["result"], second["result"]) {
		t.Fatalf("reopened card did not replay its actual saved action: first=%v second=%v", first, second)
	}
	read := i95ChatObjectAction(t, mux, "session.get", map[string]any{"id": owner})
	if read["title"] != newTitle || read["id"] != owner {
		t.Fatalf("card action success was not reflected on the real session: %v", read)
	}
	current := sol30Object(t, fiveHTTP(t, mux, "GET", path, nil, http.StatusOK)["card"])
	if current["version"] != float64(2) || current["status"] != "submitted" {
		t.Fatalf("retried action changed or repeated the card revision: %v", current)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=? AND status='done'", 1, id)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.cardId')=?", 1, eventlog.TypeCardUpdated, id)
}
