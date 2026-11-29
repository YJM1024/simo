package chat

import (
	"net/http"
	"testing"

	"simo/internal/core/eventlog"
	coretask "simo/internal/core/task"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ProjectionHistoricalViewRestoresUnavailableBindingWithoutDroppingMessageRecords(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "有独立留言的归档工作台")
	other := i95ChatSession(t, mux, "main", "独立外部会话")
	m.provider = llm.NewMockWithScripts(llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n已收录当前会话。"}}, llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n外部记录独立保留。"}})
	t.Cleanup(m.wg.Wait)
	const original = "这条复核记录只在自己的会话查阅。"
	post := func(scope, text string) string {
		t.Helper()
		accepted := fiveHTTP(t, mux, "POST", "/api/chat", map[string]string{"sessionId": scope, "text": text}, http.StatusAccepted)
		m.wg.Wait()
		return stringArg(accepted, "messageId")
	}
	insideID := post(owner, original)
	outsideID := post(other, "另一条有单独归属的复核记录。")
	item, err := m.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: owner, Title: "应当重新渲染的复核任务"})
	if err != nil {
		t.Fatal(err)
	}
	tasks := i95ViewBlock("review-work", "table", nil)
	tasks["data"] = map[string]any{"action": "task.list", "fields": []string{"id", "title"}}
	thread := i95ViewBlock("review-thread", "timeline", nil)
	thread["data"] = map[string]any{"action": "chat.list", "fields": []string{"id", "role", "text"}}
	const page = "view-archived-review-work"
	i95ChatObjectAction(t, mux, "ui.set_view", map[string]any{"sessionId": owner, "pageId": page, "schema": i95ViewSchema(tasks, thread),
		"reason": "保存可重读的复核记录"})
	read := func() map[string]map[string]any {
		t.Helper()
		response := fiveHTTP(t, mux, "GET", "/api/views/"+page+"/render-state?sessionId="+owner, nil, http.StatusOK)
		bound := map[string]map[string]any{}
		for _, item := range i95ChatItems(t, response["bindings"], 2) {
			block := sol30Object(t, item)
			bound[stringArg(block, "blockId")] = block
		}
		thread := bound["review-thread"]
		if thread["status"] != "ready" {
			t.Fatalf("independent valid message source is unavailable: %v", thread)
		}
		var found bool
		for _, value := range i95ChatItems(t, thread["data"], 2) {
			row := sol30Object(t, value)
			if row["id"] == outsideID {
				t.Fatalf("view read a message outside its stored owning session: %v", row)
			}
			found = found || (row["id"] == insideID && row["text"] == original && row["role"] == RoleUser)
		}
		if !found {
			t.Fatalf("saved view could not read its original publicly supplied message: %v", thread)
		}
		return bound
	}
	verifyWork := func(binding map[string]any) {
		t.Helper()
		recovered := sol30Object(t, i95ChatItems(t, binding["data"], 1)[0])
		if binding["status"] != "ready" || recovered["id"] != item.ID || recovered["title"] != item.Title {
			t.Fatalf("restored compatible binding read the wrong stored task: %v", binding)
		}
	}
	verifyWork(read()["review-work"])
	i95ChatExec(t, m, "UPDATE view_pages SET schema_json=json_set(schema_json,'$.blocks[0].data.action','historical.unavailable-task-feed') WHERE id=?", page)
	if failed := read()["review-work"]; failed["status"] != "failed" || failed["data"] != nil || failed["message"] == nil {
		t.Fatalf("obsolete historical binding advertised a current data feed: %v", failed)
	}
	i95ChatExec(t, m, "UPDATE view_pages SET schema_json=json_set(schema_json,'$.blocks[0].data.action','task.list') WHERE id=?", page)
	verifyWork(read()["review-work"])
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_versions WHERE page_id=?", 1, page)
	assertDeliveryCount(t, m, `SELECT COUNT(*) FROM events WHERE type=? AND json_extract(payload,'$.pageId')=? AND json_extract(payload,'$.blockId')='review-work'`, 1, eventlog.TypeViewBindingFailed, page)
}

func TestIntegrationI95ProjectionCardPublishesItsNestedWorkBenchSchemaExactlyOnce(t *testing.T) {
	m, mux := generationSite(t)
	owner := i95ChatSession(t, mux, "main", "待发布的复核工作台")
	task, err := m.taskSvc.Create(t.Context(), coretask.NewTask{SessionID: owner, Title: "检查选中样本"})
	if err != nil {
		t.Fatal(err)
	}
	const page = "view-workshop-from-approved-card"
	caption := i95ViewBlock("instructions", "text", map[string]any{"text": "这里显示当前复核任务。"})
	feed := i95ViewBlock("tasks", "table", nil)
	feed["data"] = map[string]any{"action": "task.list", "fields": []string{"id", "title"}}
	workbench := i95ViewSchema(caption, feed)
	schema := fiveCardSchema("ui.set_view")
	button := sol30Object(t, schema["actions"].([]any)[0])
	button["args"] = map[string]any{"pageId": page, "schema": workbench, "reason": "已确认发布精准复核清单"}
	id, message := i95ChatActionCard(t, mux, owner, schema)
	path := "/api/views/" + page
	sol30ErrorCode(t, fiveHTTP(t, mux, "GET", path+"?sessionId="+owner, nil, http.StatusNotFound), "VIEW_NOT_FOUND")
	card := sol30Object(t, fiveHTTP(t, mux, "GET", "/api/cards/"+id, nil, http.StatusOK)["card"])
	if card["messageId"] != message || card["status"] != "active" {
		t.Fatalf("card with a nested workbench descriptor did not stay open for confirmation: %v", card)
	}
	endpoint := "/api/cards/" + id + "/actions/inspect"
	clicked := fiveHTTP(t, mux, "POST", endpoint, nil, http.StatusOK)
	published := sol30Object(t, clicked["result"])
	if published["pageId"] != page || published["version"] != float64(1) {
		t.Fatalf("user click did not publish the actual nested workbench: %v", clicked)
	}
	if replay := fiveHTTP(t, mux, "POST", endpoint, nil, http.StatusOK); replay["idempotent"] != true || sol30Object(t, replay["result"])["pageId"] != page {
		t.Fatalf("same card click did not load its existing view receipt: %v", replay)
	}
	stored := fiveHTTP(t, mux, "GET", path+"?sessionId="+owner, nil, http.StatusOK)
	blocks := i95ChatItems(t, sol30Object(t, stored["schema"])["blocks"], 2)
	if caption := sol30Object(t, blocks[0]); caption["id"] != "instructions" || sol30Object(t, caption["props"])["text"] != "这里显示当前复核任务。" {
		t.Fatalf("card lost the nested workbench instructions: %v", stored)
	}
	projected := fiveHTTP(t, mux, "GET", path+"/render-state?sessionId="+owner, nil, http.StatusOK)
	feedState := sol30Object(t, i95ChatItems(t, projected["bindings"], 2)[1])
	item := sol30Object(t, i95ChatItems(t, feedState["data"], 1)[0])
	if feedState["status"] != "ready" || item["id"] != task.ID || item["title"] != task.Title {
		t.Fatalf("nested descriptor did not render the actual selected task: %v", feedState)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM view_versions WHERE page_id=?", 1, page)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM card_action_receipts WHERE card_id=?", 1, id)
}
