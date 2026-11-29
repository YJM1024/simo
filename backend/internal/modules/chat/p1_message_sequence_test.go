package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/platform/llm"
	"simo/internal/platform/sqlite"
)

func TestIntegrationP1MessageSequenceBreaksTimestampTies(t *testing.T) {
	ctx := context.Background()
	s := newFollowupSite(t, llm.NewMock())
	for _, row := range []struct {
		id, scope string
		at        int
	}{{"z-root", "main", 1000}, {"z-child", s.work, 1000}, {"a-root", "main", 1000}, {"old-import", s.work, 900}} {
		loopExec(t, s, "INSERT INTO messages(id,session_id,role,text,at,status) VALUES(?,?,'user','关键字',?,'done')", row.id, row.scope, row.at)
	}
	read := func(path string) []Message {
		t.Helper()
		mux := http.NewServeMux()
		s.chat.Register(mux)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		var body struct{ Messages []Message }
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String(), err)
		}
		return body.Messages
	}
	seqs := map[string]int64{}
	for _, m := range read("/api/messages?sessionId=main&includeChildren=1") {
		if m.Sequence <= 0 {
			t.Fatal(m)
		}
		seqs[m.ID] = m.Sequence
	}
	if !(seqs["z-root"] < seqs["z-child"] && seqs["z-child"] < seqs["a-root"] && seqs["a-root"] < seqs["old-import"]) {
		t.Fatal(seqs)
	}
	for _, tc := range []struct {
		path string
		ids  []string
	}{
		{"/api/messages?sessionId=main&includeChildren=1", []string{"old-import", "z-root", "z-child", "a-root"}},
		{"/api/messages?sessionId=main&includeChildren=1&limit=2", []string{"z-child", "a-root"}},
		{"/api/messages?sessionId=main&includeChildren=1&limit=2&before=z-child", []string{"old-import", "z-root"}},
		{"/api/sessions/main/messages/all", []string{"z-root", "a-root"}},
		{"/api/sessions/" + s.work + "/messages/all", []string{"old-import", "z-child"}},
		{"/api/messages/search?sessionId=main&includeChildren=1&q=关键字", []string{"old-import", "z-root", "z-child", "a-root"}},
	} {
		messages := read(tc.path)
		var ids []string
		for _, msg := range messages {
			ids = append(ids, msg.ID)
			if msg.Sequence != seqs[msg.ID] {
				t.Fatal(msg, seqs)
			}
		}
		if !reflect.DeepEqual(ids, tc.ids) {
			t.Fatalf("%s got %v want %v", tc.path, ids, tc.ids)
		}
	}
	// A sparse historical task notice has messageId but no at. Replay fills
	// precisely the same timestamp and sequence as the current message API.
	for _, kind := range []string{eventlog.TypeMessageCreated, eventlog.TypeReplyCreated} {
		env := s.chat.scopedEventEnvelope(ctx, eventlog.Event{Type: kind, Payload: []byte(`{"messageId":"z-child","taskId":"reference"}`)})
		var m struct {
			MessageID, TaskID string
			At, Sequence      int64
		}
		if err := json.Unmarshal(env.Data.(json.RawMessage), &m); err != nil || m.At != 1000 || m.Sequence != seqs["z-child"] || m.TaskID != "reference" {
			t.Fatal(m, err)
		}
	}
}
func TestIntegrationP1MessageSequenceSurvivesHistoricalMigration(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := sqlite.Open(filepath.Join(dir, "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(ctx, "eventlog", eventlog.Migrations()); err != nil {
		t.Fatal(err)
	}
	all := migrations()
	old := all[:0:0]
	for _, m := range all {
		if m.Version < 28 {
			old = append(old, m)
		}
	}
	if err := db.Migrate(ctx, "chat", old); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO messages(rowid,id,session_id,role,text,at,status) VALUES(5,'z','main','user','first',100,'done'),(11,'a','main','agent','second',100,'done')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, "chat", all); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO messages(id,session_id,role,text,at,status) VALUES('new','main','agent','third',100,'done')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int64{"z": 5, "a": 11, "new": 12} {
		var actual int64
		if err := db.QueryRow(ctx, "SELECT sequence FROM messages WHERE id=?", id).Scan(&actual); err != nil || actual != want {
			t.Fatal(id, actual, want, err)
		}
	}
}
