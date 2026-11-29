package sessions

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"simo/internal/core/eventlog"
	corespec "simo/internal/core/spec"
	"simo/internal/platform/llm"
)

func TestIntegrationI95ChatContinuesWithoutUnreadableSpecAndRestoresScopedContext(t *testing.T) {
	t.Setenv("SIMO_AUTO_ROUTE", "0")
	t.Setenv("SIMO_MEMORY_CONSOLIDATE", "0")
	provider := llm.NewMockWithScripts(
		llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n\n第一份核对已完成。"}},
		llm.MockScript{Deltas: []string{"@@CATEGORY: consultation\n\n第二份核对已完成。"}},
	)
	a := i95OpenSessionsWithProvider(t, t.TempDir(), provider)
	i95StartModule(t, a.chat)
	owner := a.create(t, "main", "蓝色出库记录", false)
	neighbor := a.create(t, "main", "另一套归档", false)
	const goal = "核对蓝色验收单的签章 H-217"
	const foreignGoal = "另一会话的原始财务记录 H-419"
	a.exec(t, `UPDATE specs SET goal=?,constraints='["保留原纸件"]' WHERE session_id=?`, goal, owner.ID)
	a.exec(t, `UPDATE specs SET goal=? WHERE session_id=?`, foreignGoal, neighbor.ID)
	confirm := fmt.Sprintf(`{"sessionId":%q,"to":"confirmed","reason":"清单已核对"}`, owner.ID)
	a.request(t, http.MethodPost, "/api/debug/spec/transition", confirm, 200, nil)
	path := "/api/debug/spec?sessionId=" + owner.ID
	read := func() corespec.Spec {
		t.Helper()
		var envelope struct{ Spec corespec.Spec }
		a.request(t, http.MethodGet, path, "", 200, &envelope)
		return envelope.Spec
	}
	before := read()
	if before.Status != corespec.StatusConfirmed || before.Version != 2 || before.Goal != goal {
		t.Fatalf("fixture did not persist the authoritative specification: %+v", before)
	}
	events, unsubscribe := a.journal.Subscribe(t.Context())
	defer unsubscribe()
	send := func(text, want string) {
		t.Helper()
		body := fmt.Sprintf(`{"sessionId":%q,"text":%q}`, owner.ID, text)
		a.request(t, http.MethodPost, "/api/chat", body, http.StatusAccepted, nil)
		timeout := time.NewTimer(5 * time.Second)
		defer timeout.Stop()
		for {
			select {
			case event, open := <-events:
				if !open {
					t.Fatal("event journal closed before reply")
				}
				var completed struct{ ID, SessionID, Status string }
				if event.Type != eventlog.TypeMessageDone || json.Unmarshal(event.Payload, &completed) != nil || completed.SessionID != owner.ID {
					continue
				}
				var history struct {
					Messages []struct{ ID, Role, Text string }
				}
				a.request(t, http.MethodGet, "/api/messages?sessionId="+owner.ID, "", 200, &history)
				for _, message := range history.Messages {
					if message.Role == "agent" && message.ID == completed.ID && completed.Status == "done" && strings.Contains(message.Text, want) {
						return
					}
				}
				t.Fatalf("reply completion did not persist usable history: %+v / %+v", completed, history)
			case <-timeout.C:
				t.Fatalf("no completed reply for %q", text)
			}
		}
	}

	a.exec(t, `UPDATE specs SET version='unreadable previous revision' WHERE session_id=?`, owner.ID)
	var rejected map[string]any
	a.request(t, http.MethodPost, "/api/debug/spec/transition", fmt.Sprintf(`{"sessionId":%q,"to":"planning"}`, owner.ID),
		http.StatusBadRequest, &rejected)
	if rejected["ok"] != false || rejected["spec"] != nil ||
		i95RowCount(t, a, `SELECT count(*) FROM spec_transitions WHERE session_id=?`, owner.ID) != 1 {
		t.Fatalf("failed read produced a replacement version or new transition: %#v", rejected)
	}
	send("请核对第一份签收回执", "第一份核对已完成")
	a.exec(t, `UPDATE specs SET version=? WHERE session_id=?`, before.Version, owner.ID)
	if restored := read(); !reflect.DeepEqual(restored, before) {
		t.Fatalf("restoring the unreadable revision replaced persisted spec or ownership: before %+v / after %+v", before, restored)
	}
	send("请复核第二份签收回执", "第二份核对已完成")
	requests := provider.Requests()
	if len(requests) != 2 {
		t.Fatalf("expected two actual chat completions, got %d", len(requests))
	}
	contextAt := func(index int) string {
		var lines []string
		for _, msg := range requests[index].Messages {
			if msg.Role == "system" && strings.HasPrefix(msg.Content, "[spec:internal]") {
				lines = append(lines, msg.Content)
			}
		}
		return strings.Join(lines, "\n")
	}
	if bad, repaired := contextAt(0), contextAt(1); bad != "" || !strings.Contains(repaired, goal) ||
		!strings.Contains(repaired, "version=2  status=confirmed") || !strings.Contains(repaired, "保留原纸件") || strings.Contains(repaired, foreignGoal) {
		t.Fatalf("unexpected deployed model context under fault or recovery: before %q / after %q", bad, repaired)
	}
}

func TestIntegrationI95ChildCreationDoesNotLoseAnUnreadableParent(t *testing.T) {
	a := i95OpenSessions(t, t.TempDir())
	parent := a.create(t, "main", "保留父会话归属", false)
	const childTitle = "附属验收记录"
	body := fmt.Sprintf(`{"parentId":%q,"title":%q,"draft":false}`, parent.ID, childTitle)
	a.exec(t, `UPDATE sessions SET created_at='unreadable imported date' WHERE id=?`, parent.ID)
	var rejected map[string]any
	a.request(t, http.MethodPost, "/api/sessions", body, 500, &rejected)
	if rejected["ok"] != false || rejected["session"] != nil ||
		i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE title=?`, childTitle) != 0 ||
		i95RowCount(t, a, `SELECT count(*) FROM specs`) != 2 {
		t.Fatalf("unreadable parent published an orphaned session or specification: %#v", rejected)
	}
	a.exec(t, `UPDATE sessions SET created_at=? WHERE id=?`, parent.CreatedAt, parent.ID)
	var retried struct{ Session Session }
	a.request(t, http.MethodPost, "/api/sessions", body, 201, &retried)
	if retried.Session.ID == "" || retried.Session.ParentID != parent.ID || retried.Session.Title != childTitle ||
		i95RowCount(t, a, `SELECT count(*) FROM specs WHERE session_id=?`, retried.Session.ID) != 1 ||
		i95RowCount(t, a, `SELECT count(*) FROM sessions WHERE parent_id=?`, parent.ID) != 1 {
		t.Fatalf("retry after repairing the parent did not persist a single correctly scoped child: %+v", retried)
	}
	var children struct{ Children []Session }
	a.request(t, http.MethodGet, "/api/sessions/"+parent.ID+"/children", "", 200, &children)
	if len(children.Children) != 1 || children.Children[0].ID != retried.Session.ID {
		t.Fatalf("ordinary session listing could not read back the child: %+v", children)
	}
}
