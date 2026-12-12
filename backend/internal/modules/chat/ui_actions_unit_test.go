package chat

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coreaction "simo/internal/core/action"
	"simo/internal/core/eventlog"
	"simo/internal/platform/httpserver"
	platformsystem "simo/internal/platform/system"
)

type uiUnitJournal struct {
	*loopEvents
	saved []eventlog.Entry
}

func (j *uiUnitJournal) AppendPrepared(ctx context.Context, prepare func(*sql.Tx) ([]eventlog.Entry, error)) ([]eventlog.Event, error) {
	var pending []eventlog.Entry
	err := j.store.Write(ctx, func(tx *sql.Tx) error {
		var err error
		pending, err = prepare(tx)
		return err
	})
	if err == nil {
		j.saved = append(j.saved, pending...)
	}
	return nil, err
}

func TestUnitUIActionJournalAndSnapshot(t *testing.T) {
	f := unitLoop(t)
	call := func(raw string, status int) map[string]any {
		return sol30Request(t, f.m, "POST", "/api/actions/ui.theme.set", raw, "", status)
	}
	sol30ErrorCode(t, call(`{"theme":"dark"}`, 503), "UI_UNAVAILABLE")
	j := &uiUnitJournal{loopEvents: f.events}
	f.m.events = j
	query := func(raw string) {
		rows := sqlmock.NewRows([]string{"payload"})
		if raw != "" {
			rows.AddRow(raw)
		}
		f.sql.ExpectQuery("SELECT payload FROM events").WithArgs(eventlog.TypeUIStateChanged, "main").WillReturnRows(rows)
	}
	for _, fault := range []string{"query", "missing", "snapshot", "invalid", "commit", ""} {
		f.sql.ExpectBegin()
		exists := f.sql.ExpectQuery("SELECT EXISTS").WithArgs("main")
		if fault == "query" {
			exists.WillReturnError(errors.New("sensitive storage details"))
		} else {
			exists.WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(fault != "missing"))
		}
		if fault == "snapshot" {
			query(`{"revision":"corrupt"}`)
		} else if fault != "query" && fault != "missing" {
			query("")
		}
		body, status, code := `{"theme":"dark"}`, 503, "UI_UNAVAILABLE"
		switch fault {
		case "":
			status = 200
			f.sql.ExpectCommit()
		case "commit":
			f.sql.ExpectCommit().WillReturnError(errors.New("disk unavailable"))
		default:
			f.sql.ExpectRollback()
			if fault == "missing" {
				status, code = 404, "SESSION_NOT_FOUND"
			}
			if fault == "invalid" {
				body, status, code = `{"theme":"unknown"}`, 400, "INVALID_ACTION_ARGS"
			}
		}
		got := call(body, status)
		if status != 200 {
			sol30ErrorCode(t, got, code)
			if len(j.saved) != 0 {
				t.Fatalf("%s published %+v", fault, j.saved)
			}
		} else if len(j.saved) != 1 || j.saved[0].Type != eventlog.TypeUIStateChanged || j.saved[0].Payload.(uiState).Theme != "dark" {
			t.Fatal(j.saved)
		}
	}
	get := func(code int) map[string]any { return sol30Request(t, f.m, "GET", "/api/ui/state", "", "", code) }
	query("")
	if got := get(200); got["revision"] != float64(0) || got["sessionId"] != "main" {
		t.Fatal(got)
	}
	query(`{"sessionId":"main","revision":2,"theme":"dark","themeRevision":1,"changed":"page","page":"tools"}`)
	if got := get(200); got["theme"] != "dark" || got["page"] != nil || got["changed"] != nil {
		t.Fatal(got)
	}
	f.sql.ExpectQuery("SELECT payload FROM events").WillReturnError(errors.New("offline"))
	if got := get(503); got["ok"] != false {
		t.Fatal(got)
	}
}

func TestUnitUIActionCompatibilityScopeAndTransientReplay(t *testing.T) {
	s := uiState{SessionID: "main"}
	for i, item := range []struct{ name, key, raw string }{
		{"ui.theme.set", "theme", "light-tech"}, {"ui.layout.set", "layout", "compact"},
		{"ui.panel.toggle", "panel", "task"}, {"ui.open", "page", "workbench"},
	} {
		if err := s.change(item.name, map[string]any{item.key: item.raw}); err != nil || s.Revision != int64(i+1) || s.Changed != item.key {
			t.Fatal(s, err)
		}
		if err := s.change(item.name, map[string]any{item.key: "unknown"}); err == nil || s.Revision != int64(i+1) {
			t.Fatal("accepted unknown value", s)
		}
	}
	if s.Theme != "light" || s.ThemeRevision != 1 || s.Layout != "compact" || s.Panel != "tasks" || s.Page != "workbench" {
		t.Fatal(s)
	}
	const ui = eventlog.TypeUIStateChanged
	if !isWSEventType(ui) || !eventlog.IsPersistedType(ui) {
		t.Fatal("UI command not registered")
	}
	j := newWSEventScript()
	m := &Module{events: j}
	for id, raw := range []string{
		`{"sessionId":"other","changed":"theme"}`, `{"sessionId":"main","changed":"theme"}`,
		`{"sessionId":"main","changed":"panel"}`, `{"sessionId":"main","changed":"page"}`,
		`{"sessionId":"main","changed":"layout"}`, `{`,
	} {
		j.events = append(j.events, eventlog.Event{ID: int64(id + 1), Type: ui, Payload: []byte(raw)})
	}
	if m.inSubscription(t.Context(), j.events[1], "") {
		t.Fatal("unscoped socket received a UI action")
	}
	out := make(chan wsEnvelope, 8)
	live := make(chan eventlog.Event, 2)
	live <- eventlog.Event{ID: 7, Type: ui, Payload: j.events[3].Payload}
	close(live)
	m.pumpWSEvents(t.Context(), 0, true, "main", out, live)
	if len(out) != 3 || (<-out).ID != 2 || (<-out).ID != 5 || (<-out).ID != 7 {
		t.Fatal("incorrect live or replay selection")
	}
}

func TestUnitRuntimeActionsFailClosedAndRespectRegisteredReadiness(t *testing.T) {
	f := unitRuntimeAt(t)
	call := func(name string, code int) map[string]any {
		return sol30Request(t, f.m, "POST", "/api/actions/system."+name, "{}", "", code)
	}
	f.sql.ExpectQuery("SELECT 1").WillReturnRows(sqlmock.NewRows([]string{"one"}).AddRow(1))
	if got := sol30Object(t, call("health", 200)["data"]); got["ready"] != true || got["db"] != "ok" {
		t.Fatal(got)
	}
	f.m.SetHealthProbe(func(ctx context.Context) httpserver.HealthReport {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("health probe has no bound")
		}
		return httpserver.HealthReport{Ready: false, DB: "error", Error: "private diagnostic"}
	})
	failed := sol30ErrorCode(t, call("health", 503), "SYSTEM_NOT_READY")
	if strings.Contains(failed["message"].(string), "private") {
		t.Fatal(failed)
	}
	if got := sol30Object(t, call("version", 200)["data"]); got["version"] != platformsystem.Version {
		t.Fatal(got)
	}
	home := t.TempDir()
	t.Setenv("SIMO_HOME", home)
	sol30ErrorCode(t, call("runtime", 503), "RUNTIME_UNAVAILABLE")
	if err := os.WriteFile(filepath.Join(home, "simo.db"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := sol30Object(t, call("runtime", 200)["data"]); got["dbBytes"] != float64(4) || got["activeTasks"] != float64(0) {
		t.Fatal(got)
	}
	f.m.taskSvc = &sol30Tasks{}
	f.sql.ExpectQuery("SELECT COUNT").WillReturnError(errors.New("unreadable"))
	sol30Request(t, f.m, "GET", "/api/runtime/status", "", "", 503)
}

func TestUnitRestrictedActionDescriptionsStayDiscoverable(t *testing.T) {
	store := &capabilityStore{nodes: map[string]capability{}}
	store.addActionNodes()
	for _, name := range []string{"session.move", "chat.search", "session.delete", "file.delete", "chat.correct", "system.health", "ui.panel.toggle"} {
		def, ok := coreaction.Find(name)
		if !ok {
			t.Fatal(name)
		}
		detail := actionPayload(def)
		node := store.nodes[name]
		if name == "system.health" || name == "ui.panel.toggle" {
			if !node.Available || detail["available"] != true || name == "ui.panel.toggle" && def.Idempotent {
				t.Fatal(detail, node)
			}
		} else if detail["available"] != false || detail["reason"] == "" || node.Available || !def.Disabled && node.Reason != detail["reason"] {
			t.Fatal(detail, node)
		}
	}
}
