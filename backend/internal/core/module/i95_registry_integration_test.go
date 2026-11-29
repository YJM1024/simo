package module_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"simo/internal/core/module"
	"simo/internal/platform/sqlite"
)

// A small module whose lifecycle and HTTP route depend on its actual schema.
type i95LifecycleModule struct {
	id   string
	deps []string
	db   *sqlite.DB
}

func (m *i95LifecycleModule) ID() string          { return m.id }
func (m *i95LifecycleModule) DependsOn() []string { return m.deps }
func (m *i95LifecycleModule) Migrations() []module.Migration {
	return []module.Migration{{Version: 1, Name: "persistent lifecycle", Up: func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lifecycle(n INTEGER PRIMARY KEY,module TEXT,phase TEXT)`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO lifecycle(module,phase) VALUES(?,'migrate')`, m.id)
		return err
	}}}
}
func (m *i95LifecycleModule) record(ctx context.Context, phase string) error {
	return m.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO lifecycle(module,phase) VALUES(?,?)`, m.id, phase)
		return err
	})
}
func (m *i95LifecycleModule) Start(ctx context.Context) error { return m.record(ctx, "start") }
func (m *i95LifecycleModule) Stop(ctx context.Context) error  { return m.record(ctx, "stop") }
func (m *i95LifecycleModule) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /"+m.id, func(w http.ResponseWriter, r *http.Request) {
		var count int
		if err := m.db.QueryRow(r.Context(), `SELECT count(*) FROM lifecycle WHERE module=? AND phase='start'`, m.id).Scan(&count); err != nil {
			w.WriteHeader(500)
			return
		}
		_ = json.NewEncoder(w).Encode(count)
	})
}

func i95Exec(t *testing.T, db *sqlite.DB, sqlText string) {
	t.Helper()
	if err := db.Write(t.Context(), func(tx *sql.Tx) error { _, err := tx.ExecContext(t.Context(), sqlText); return err }); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationI95RegistryJoinsPersistentModulesAndRollsBackInDependencyOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "modules.db")
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	r := module.NewRegistry()
	for _, m := range []*i95LifecycleModule{
		{id: "frontend", deps: []string{"projection", "database"}, db: db},
		{id: "projection", deps: []string{"  ", "database", "database"}, db: db},
		{id: "database", db: db},
	} {
		if err := r.Register(m); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.Modules()) != 3 || r.Register(nil) == nil || r.Register(&i95LifecycleModule{}) == nil || r.Register(&i95LifecycleModule{id: "database"}) == nil {
		t.Fatal("invalid registrations modified composition")
	}
	i95Exec(t, db, `CREATE TRIGGER reject_upgrade BEFORE INSERT ON schema_migrations WHEN NEW.module='projection' BEGIN SELECT RAISE(ABORT,'projection schema unavailable'); END`)
	if err := r.Migrate(t.Context(), db); err == nil || !strings.Contains(err.Error(), "projection schema unavailable") {
		t.Fatalf("failed migration was reported as a usable registry: %v", err)
	}
	var prior string
	if err := db.QueryRow(t.Context(), `SELECT group_concat(module,',') FROM lifecycle`).Scan(&prior); err != nil || prior != "database" {
		t.Fatalf("upgrade attempted later dependencies or published a partial namespace: %q, %v", prior, err)
	}
	i95Exec(t, db, `DROP TRIGGER reject_upgrade`)
	if err := r.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	r.RegisterRoutes(mux)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	read := func() int {
		t.Helper()
		res, err := server.Client().Get(server.URL + "/frontend")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var count int
		if err := json.NewDecoder(res.Body).Decode(&count); err != nil || res.StatusCode != 200 {
			t.Fatalf("registered module could not read its database: %d, %v", res.StatusCode, err)
		}
		return count
	}
	i95Exec(t, db, `CREATE TRIGGER reject_start BEFORE INSERT ON lifecycle WHEN NEW.module='frontend' AND NEW.phase='start' BEGIN SELECT RAISE(ABORT,'frontend startup blocked'); END`)
	if err := r.Start(t.Context()); err == nil || !strings.Contains(err.Error(), "frontend startup blocked") || r.Ready() || len(r.StartedIDs()) != 0 || read() != 0 {
		t.Fatalf("failed startup reported readiness or published frontend: %v", err)
	}
	i95Exec(t, db, `DROP TRIGGER reject_start`)
	if err := r.Start(t.Context()); err != nil || !r.Ready() || !reflect.DeepEqual(r.StartedIDs(), []string{"database", "projection", "frontend"}) || read() != 1 {
		t.Fatalf("runtime did not recover in dependency order: %v", err)
	}
	i95Exec(t, db, `CREATE TRIGGER reject_stop BEFORE INSERT ON lifecycle WHEN NEW.module='frontend' AND NEW.phase='stop' BEGIN SELECT RAISE(ABORT,'frontend stop blocked'); END`)
	if err := r.Stop(t.Context()); err == nil || !strings.Contains(err.Error(), "frontend stop blocked") || r.Ready() || len(r.StartedIDs()) != 0 {
		t.Fatalf("stop failure did not stop dependency modules: %v", err)
	}
	if err := r.Stop(t.Context()); err != nil {
		t.Fatalf("repeat stop: %v", err)
	}
	server.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	rows, err := reopened.Query(t.Context(), `SELECT module||':'||phase FROM lifecycle ORDER BY n`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var trace []string
	for rows.Next() {
		var marker string
		if err := rows.Scan(&marker); err != nil {
			t.Fatal(err)
		}
		trace = append(trace, marker)
	}
	want := []string{"database:migrate", "projection:migrate", "frontend:migrate", "database:start", "projection:start", "projection:stop", "database:stop",
		"database:start", "projection:start", "frontend:start", "projection:stop", "database:stop"}
	if !reflect.DeepEqual(trace, want) || rows.Err() != nil {
		t.Fatalf("durable lifecycle: %v, want %v", trace, want)
	}
}

func TestIntegrationI95RegistryRejectsBrokenCompositionBeforeOpeningModules(t *testing.T) {
	for _, tc := range []struct{ name, first, second, match string }{
		{"missing", "outside", "", "未注册"}, {"self", "a", "", "不能依赖自己"}, {"cycle", "b", "a", "存在环"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := sqlite.Open(filepath.Join(t.TempDir(), "empty.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			r := module.NewRegistry()
			for _, m := range []*i95LifecycleModule{{id: "a", deps: []string{tc.first}, db: db}, {id: "b", deps: []string{tc.second}, db: db}} {
				if err := r.Register(m); err != nil {
					t.Fatal(err)
				}
			}
			for _, err := range []error{r.Validate(), r.Migrate(t.Context(), db), r.Start(t.Context())} {
				if err == nil || !strings.Contains(err.Error(), tc.match) {
					t.Fatalf("unexpected failure for %s: %v", tc.name, err)
				}
			}
			mux := http.NewServeMux()
			func() {
				defer func() {
					got := recover()
					message, _ := got.(string)
					if !strings.Contains(message, tc.match) {
						t.Fatalf("invalid graph panic omitted the dependency error: %v", got)
					}
				}()
				r.RegisterRoutes(mux)
			}()
			server := httptest.NewServer(mux)
			defer server.Close()
			res, err := server.Client().Get(server.URL + "/a")
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != http.StatusNotFound {
				t.Fatalf("invalid dependency graph partially registered routes: %d", res.StatusCode)
			}
			var count int
			if err := db.QueryRow(t.Context(), `SELECT count(*) FROM sqlite_master WHERE name='lifecycle'`).Scan(&count); err != nil || count != 0 || r.Ready() {
				t.Fatalf("invalid composition created runtime state: %d %v", count, err)
			}
		})
	}
}
