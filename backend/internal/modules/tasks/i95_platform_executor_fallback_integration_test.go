package tasks_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"simo/internal/core/store"
	coretask "simo/internal/core/task"
	"simo/internal/modules/tasks"
	platformlog "simo/internal/platform/log"
	"simo/internal/platform/sqlite"
)

func TestIntegrationStandaloneTaskProjectionFallsBackWithoutSessionSchema(t *testing.T) {
	t.Setenv("SIMO_TASK_EXECUTOR", "simo")
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "standalone.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	module := tasks.New(store.New(db), nil, platformlog.Discard(), nil)
	if err := db.Migrate(t.Context(), module.ID(), module.Migrations()); err != nil {
		t.Fatal(err)
	}
	var sessionSchema bool
	if err := db.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='specs')`).Scan(&sessionSchema); err != nil || sessionSchema {
		t.Fatalf("standalone fixture unexpectedly contains the session schema: %v / %v", sessionSchema, err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO tasks(id,session_id,title,kind,status,payload,created_at,updated_at)
			VALUES ('standalone-old','isolated','离线留存','mock','interrupted','',1,1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := module.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := module.Stop(ctx); err != nil {
			t.Error(err)
		}
	})
	mux := http.NewServeMux()
	module.Register(mux)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	route := server.URL + "/api/sessions/isolated/tasks/standalone-old"
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, route, nil)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer reply.Body.Close()
	var answer struct{ Task coretask.Task }
	if err := json.NewDecoder(reply.Body).Decode(&answer); err != nil || reply.StatusCode != 200 ||
		answer.Task.Status != coretask.StatusInterrupted || answer.Task.ExecutorAgentID != "agent:simo" ||
		answer.Task.ID != "standalone-old" {
		t.Fatalf("default task executor for the standalone module = %+v / %d / %v", answer.Task, reply.StatusCode, err)
	}
}
