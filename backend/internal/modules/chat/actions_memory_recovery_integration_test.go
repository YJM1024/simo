package chat

import (
	"reflect"
	"strings"
	"testing"
)

func TestIntegrationMemoryGetRecoversAllPartsOfTheSameRecord(t *testing.T) {
	_, m, mux := memoryActionsSite(t)
	work := i95ChatSession(t, mux, "main", "Project notes")
	other := i95ChatSession(t, mux, "main", "Independent notes")
	i95ChatExec(t, m, `INSERT INTO memories(id,type,owner_agent,assertion,content,canonical_refs_json,raw_refs_json,source,authority,confidence,status,legacy_scope,created_at,updated_at)
       VALUES ('proposal','semantic','simo','fact','Approved wording','["current-note"]','[]','user','user_confirmed',1,'active',?,20,20),
       ('previous','semantic','simo','fact','Alternative proposal','[]','[]','user','user_confirmed',1,'active','global',1,1)`, "domain:session-"+work)
	i95ChatExec(t, m, `INSERT INTO memory_item_history(item_id,kind,scope,content,source,authority,confidence,status,version,created_at,updated_at)
       VALUES ('proposal','semantic',?,'Draft wording','user','user_confirmed',1,'active',1,10,10)`, "domain:session-"+work)
	i95ChatExec(t, m, `INSERT INTO attribution(memory_id,attributed_to,stance,confidence,source,created_at) VALUES ('proposal','reviewer','supports',0.9,'user',20)`)
	i95ChatExec(t, m, `INSERT INTO conflicts(id,type,memory_a,memory_b,status,reason,created_at,updated_at) VALUES ('wording','semantic','proposal','previous','open','Editorial review',20,20)`)
	i95ChatExec(t, m, `INSERT INTO raw_messages(id,session_id,role,text,canonical_state,created_at) VALUES ('original',?,'user','Agreed draft','complete',10)`, work)
	i95ChatExec(t, m, `INSERT INTO canonical_units(id,canonical_key,canonical_text,raw_refs_json,created_at) VALUES ('current-note','current','Current version','["original"]',20)`)
	read := func(session, id string, want int) map[string]any {
		t.Helper()
		body := sol30JSON(t, map[string]string{"sessionId": session, "id": id})
		return i95ChatRaw(t, mux, "POST", "/api/actions/memory.get", strings.NewReader(body), false, want)
	}
	sol30ErrorCode(t, read(work, "", 400), "INVALID_ACTION_ARGS")
	baseline := sol30Object(t, read(work, "proposal", 200)["data"])
	if baseline["id"] != "proposal" || sol30Object(t, baseline["item"])["content"] != "Approved wording" || i95ChatItems(t, baseline["canonicalRefs"], 1)[0] != "current-note" {
		t.Fatal(baseline)
	}
	for _, field := range []string{"history", "attribution", "conflicts"} {
		i95ChatItems(t, baseline[field], 1)
	}
	for _, table := range []string{"memories", "canonical_units", "memory_entities", "memory_item_history", "attribution", "conflicts"} {
		t.Run(table, func(t *testing.T) {
			i95ChatExec(t, m, "ALTER TABLE "+table+" RENAME TO temporarily_offline")
			failed := read(work, "proposal", 500)
			sol30ErrorCode(t, failed, "ACTION_INTERNAL")
			if _, ok := failed["data"]; ok {
				t.Fatalf("partial data from %s: %v", table, failed)
			}
			text := sol30JSON(t, failed)
			for _, fragment := range []string{"Approved wording", "Draft wording", "reviewer", "Editorial review", "current-note", "SQL", "no such table", "temporarily_offline"} {
				if strings.Contains(text, fragment) {
					t.Fatal(text)
				}
			}
			i95ChatExec(t, m, "ALTER TABLE temporarily_offline RENAME TO "+table)
			if actual := read(work, "proposal", 200)["data"]; !reflect.DeepEqual(actual, baseline) {
				t.Fatalf("repaired record changed: %v", actual)
			}
			unavailable := read(other, "proposal", 404)
			sol30ErrorCode(t, unavailable, "NOT_FOUND")
			if strings.Contains(sol30JSON(t, unavailable), "wording") {
				t.Fatal(unavailable)
			}
		})
	}
}
