package sessions

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"simo/internal/core/store"
	"simo/internal/platform/sqlite"
)

func TestUnitProjectionTaskStateExcludesTerminalFailuresFromUnstarted(t *testing.T) {
	for status, want := range map[string]string{"queued": "pending", "blocked": "pending", "pending": "pending", "done": "done", "running": "running", "failed": "", "cancelled": "", "interrupted": "", "unknown": ""} {
		if got := projectionTaskState(status); got != want {
			t.Errorf("status %s: %q", status, got)
		}
	}
}

func TestIntegrationProjectionTaskPagesAreOrderedScopedAndLinkVisibleMessages(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "pages.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st := store.New(db)
	m := New(st, slog.Default())
	if err = db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	if err = st.Write(ctx, func(tx *sql.Tx) error {
		for _, query := range []string{
			"CREATE TABLE tasks (id TEXT PRIMARY KEY,session_id TEXT,status TEXT,title TEXT,created_at INTEGER,updated_at INTEGER)",
			"CREATE TABLE messages (id TEXT PRIMARY KEY,session_id TEXT,task_id TEXT,at INTEGER, internal INTEGER)",
			"INSERT INTO tasks VALUES ('foreign','sibling','done','another owner',0,1), ('old','main','failed','out of scope',0,1), ('queued','main','queued','pending',1,2)",
			"INSERT INTO messages VALUES ('internal','main','0100',0,1),('wrong-owner','sibling','0100',1,0),('public','main','0100',2,0),('other','main','0100',3,0)",
		} {
			if _, e := tx.Exec(query); e != nil {
				return e
			}
		}
		for i := 1; i <= 113; i++ {
			id := fmt.Sprintf("%04d", i)
			if _, e := tx.Exec("INSERT INTO tasks VALUES (?,'main','done',?,1,1)", id, id); e != nil {
				return e
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	m.Register(mux)
	get := func(path string, code int) ([]specTaskView, string) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != code {
			t.Fatalf("%s returned %d: %s", path, w.Code, w.Body.String())
		}
		var result struct {
			Items     []specTaskView
			NextAfter string
		}
		if code == 200 {
			if e := json.Unmarshal(w.Body.Bytes(), &result); e != nil {
				t.Fatal(e)
			}
		}
		return result.Items, result.NextAfter
	}
	const base = "/api/sessions/main/spec-projection/tasks/"
	first, next := get(base+"done", 200)
	if len(first) != 50 || next != "0050" || first[0].ID != "0001" {
		t.Fatalf("first page %d %s", len(first), next)
	}
	second, next := get(base+"done?after="+next, 200)
	if len(second) != 50 || next != "0100" || second[49].MessageID != "public" {
		t.Fatalf("second page %d %s %s", len(second), next, second[49].MessageID)
	}
	last, next := get(base+"done?after="+next, 200)
	if len(last) != 13 || last[0].ID != "0101" || next != "" {
		t.Fatalf("last page %d %s", len(last), next)
	}
	pending, _ := get(base+"pending", 200)
	if len(pending) != 1 || pending[0].ID != "queued" {
		t.Fatalf("pending %+v", pending)
	}
	get(base+"unknown", 400)
	get(base+"done?after=foreign", 400)
	get("/api/sessions/missing/spec-projection/tasks/done", 404)
}
