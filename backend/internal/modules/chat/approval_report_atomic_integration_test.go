package chat

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/platform/sqlite"
)

func TestIntegrationApprovalReportRecoversOnlyTheMissingNotification(t *testing.T) {
	for _, mode := range []string{"deferred commit failure", "event journal failure"} {
		t.Run(mode, func(t *testing.T) {
			var db *sqlite.DB
			m, mux := generationSiteWithDatabase(t, func(file string) (*sqlite.DB, error) { var err error; db, err = sqlite.Open(file); return db, err })
			s := i95ChatSession(t, mux, "main", "Record recoverable approval")
			pending := fiveCall(t, m, s, "write", map[string]any{"file_path": "proposal.txt", "content": "Reviewed only"})
			var id string
			if err := m.store.QueryRow(t.Context(), "SELECT id FROM approvals WHERE session_id=? AND status='pending'", s).Scan(&id); err != nil || !strings.Contains(pending, id) {
				t.Fatal(pending, err)
			}
			if mode == "deferred commit failure" {
				i95ChatExec(t, m, `CREATE TABLE report_volume (id TEXT PRIMARY KEY)`)
				i95ChatExec(t, m, `CREATE TABLE report_commit (id TEXT REFERENCES report_volume(id) DEFERRABLE INITIALLY DEFERRED)`)
				i95ChatExec(t, m, `CREATE TRIGGER unavailable_report AFTER INSERT ON messages WHEN NEW.approval_id <> '' BEGIN INSERT INTO report_commit VALUES (NEW.id); END`)
			} else {
				i95ChatExec(t, m, `CREATE TRIGGER unavailable_report BEFORE INSERT ON events WHEN NEW.type='message.created' BEGIN SELECT RAISE(ABORT,'read only journal'); END`)
			}
			const countMsg = "SELECT count(*) FROM messages WHERE approval_id=?"
			const countEvents = `SELECT count(*) FROM events WHERE type='message.created' AND json_extract(payload,'$.approvalId')=?`
			address := "/api/approvals/" + id + "?sessionId=" + s
			body := map[string]string{"decision": "deny"}
			ch, cancel := m.events.Subscribe(t.Context())
			result := fiveHTTP(t, mux, "POST", address, body, 200)
			if result["status"] != "denied" {
				t.Fatal(result)
			}
			cancel()
			for ev := range ch {
				if ev.Type == eventlog.TypeMessageCreated {
					t.Errorf("uncommitted approval report reached a subscriber: %s", ev.Payload)
				}
			}
			assertDeliveryCount(t, m, countMsg, 0, id)
			assertDeliveryCount(t, m, countEvents, 0, id)
			i95ChatExec(t, m, "DROP TRIGGER unavailable_report")
			m, mux = i95ReopenUpgradedChat(t, db, m.events.(*eventlog.Logger))
			fiveHTTP(t, mux, "POST", "/api/approvals/"+id+"?sessionId=main", body, 404)
			fiveHTTP(t, mux, "POST", address, map[string]string{"decision": "allow_once"}, 409)
			assertDeliveryCount(t, m, countMsg, 0, id)
			done := make(chan int, 4)
			for range cap(done) {
				go func() {
					w := httptest.NewRecorder()
					request := httptest.NewRequest(http.MethodPost, address, strings.NewReader(`{"decision":"deny"}`))
					request.RemoteAddr = sol30Loopback
					mux.ServeHTTP(w, request)
					done <- w.Code
				}()
			}
			for range cap(done) {
				if status := <-done; status != 409 {
					t.Fatalf("decision was unexpectedly accepted twice: %d", status)
				}
			}
			fiveHTTP(t, mux, "POST", address, body, 409)
			assertDeliveryCount(t, m, countMsg, 1, id)
			assertDeliveryCount(t, m, countEvents, 1, id)
			assertDeliveryCount(t, m, `SELECT count(*) FROM events WHERE type='approval.resolved' AND json_extract(payload,'$.id')=?`, 1, id)
			assertDeliveryCount(t, m, `SELECT count(*) FROM approvals WHERE id=? AND dispatch_state='done' AND status='denied' AND decision='deny'`, 1, id)
			assertDeliveryCount(t, m, `SELECT count(*) FROM task_artifacts WHERE name=?`, 0, "proposal.txt")
			if _, err := os.Stat(filepath.Join(m.sandbox.Workspace, "proposal.txt")); !os.IsNotExist(err) {
				t.Fatalf("denied proposal was written: %v", err)
			}
			history := fiveHTTP(t, mux, "GET", "/api/sessions/"+s+"/messages", nil, 200)
			report := sol30Object(t, i95ChatItems(t, history["messages"], 1)[0])
			if report["id"] != "msg-report-"+id || report["approvalId"] != id || report["text"] != "已拒绝该工具调用，未执行：write" || report["category"] != "progress" {
				t.Fatalf("approval history after reconnect: %v", report)
			}
		})
	}
}

func TestIntegrationApprovalReportRetryNeverReplaysAnApprovedWrite(t *testing.T) {
	for _, fault := range []string{"notification missing", "outcome unknown"} {
		t.Run(fault, func(t *testing.T) {
			m, mux := generationSite(t)
			owner := i95ChatSession(t, mux, "main", "Reviewed file")
			const name = "release-notes.txt"
			pending := fiveCall(t, m, owner, "write", map[string]any{"file_path": name, "content": "Approved draft"})
			var id string
			if err := m.store.QueryRow(t.Context(), "SELECT id FROM approvals WHERE session_id=? AND status='pending'", owner).Scan(&id); err != nil || !strings.Contains(pending, id) {
				t.Fatal(pending, err)
			}
			address := "/api/approvals/" + id + "?sessionId=" + owner
			decision := map[string]string{"decision": "allow_once"}
			want, recoverable := 200, 1
			if fault == "outcome unknown" {
				i95ChatExec(t, m, `CREATE TRIGGER interrupted_write BEFORE UPDATE OF dispatch_state ON approvals WHEN NEW.dispatch_state='done'
					BEGIN SELECT RAISE(ABORT,'approval volume offline'); END`)
				want, recoverable = 500, 0
			} else {
				i95ChatExec(t, m, `CREATE TRIGGER interrupted_write BEFORE INSERT ON messages WHEN NEW.approval_id<>''
					BEGIN SELECT RAISE(ABORT,'notification volume offline'); END`)
			}
			first := fiveHTTP(t, mux, "POST", address, decision, want)
			file := filepath.Join(m.sandbox.Workspace, name)
			if data, err := os.ReadFile(file); err != nil || string(data) != "Approved draft" {
				t.Fatal(string(data), err, first)
			}
			const messages = "SELECT count(*) FROM messages WHERE approval_id=?"
			assertDeliveryCount(t, m, messages, 0, id)
			i95ChatExec(t, m, "DROP TRIGGER interrupted_write")
			if err := os.WriteFile(file, []byte("New user edit"), 0600); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				fiveHTTP(t, mux, "POST", address, decision, 409)
			}
			assertDeliveryCount(t, m, messages, recoverable, id)
			assertDeliveryCount(t, m, `SELECT count(*) FROM events WHERE type='message.created' AND json_extract(payload,'$.approvalId')=?`, recoverable, id)
			assertDeliveryCount(t, m, `SELECT count(*) FROM approval_grants WHERE session_id=?`, 0, owner)
			if recoverable == 1 {
				result := stringArg(first, "result")
				if !strings.HasPrefix(result, "OK:") {
					t.Fatal(first)
				}
				assertDeliveryCount(t, m, `SELECT count(*) FROM messages WHERE approval_id=? AND instr(text,?)>0`, 1, id, result)
				assertDeliveryCount(t, m, `SELECT count(*) FROM approvals WHERE id=? AND status='approved' AND dispatch_state='done' AND result=?`, 1, id, result)
			} else {
				assertDeliveryCount(t, m, `SELECT count(*) FROM approvals WHERE id=? AND status='approved' AND dispatch_state='executing'`, 1, id)
			}
			if data, err := os.ReadFile(file); err != nil || string(data) != "New user edit" {
				t.Fatal(string(data), err)
			}
		})
	}
}
