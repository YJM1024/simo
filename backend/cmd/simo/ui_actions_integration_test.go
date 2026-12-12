package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"simo/internal/platform/llm"
	platformlog "simo/internal/platform/log"
	platformsystem "simo/internal/platform/system"
)

func TestIntegrationRuntimeActionUsesConfiguredDatabaseAndReleaseReadiness(t *testing.T) {
	cfg := i95IsolatedConfig(t)
	cfg.DBPath = filepath.Join(cfg.Home, "custom.sqlite")
	instance, err := buildApp(t.Context(), cfg, platformlog.Discard())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	site := i95LiveSite{app: instance, Server: httptest.NewServer(instance.handler)}
	defer site.Server.Close()
	health := func(want int) {
		t.Helper()
		probe := i95Decode[struct {
			Ready  bool
			Checks struct{ DB string }
		}](t, i95HTTP(t, site, "GET", "/api/health", nil, want))
		raw := i95HTTP(t, site, "POST", "/api/actions/system.health", nil, want)
		action := i95Decode[struct {
			OK   bool
			Data struct {
				Ready bool
				DB    string
			}
			Error struct{ Code string }
		}](t, raw)
		if probe.Ready != (want == 200) || action.OK != probe.Ready || action.Data.Ready != probe.Ready ||
			want == 200 && action.Data.DB != probe.Checks.DB || want == 503 && action.Error.Code != "SYSTEM_NOT_READY" || strings.Contains(string(raw), cfg.Home) {
			t.Fatalf("health mismatch %+v / %s", probe, raw)
		}
	}
	health(503)
	if err := site.registry.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	health(200)
	info, err := os.Stat(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	type snapshot struct {
		Version     string
		DBBytes     int64
		ActiveTasks int
	}
	runtime := i95Decode[snapshot](t, i95HTTP(t, site, "GET", "/api/runtime/status", nil, 200))
	version := i95Decode[snapshot](t, i95HTTP(t, site, "GET", "/api/system/info", nil, 200))
	if runtime.Version != platformsystem.Version || version.Version != runtime.Version || runtime.DBBytes != info.Size() || runtime.DBBytes <= 0 {
		t.Fatalf("status differs from the running build: %+v, %+v file=%d", runtime, version, info.Size())
	}
	t.Setenv("SIMO_BASE_URL", site.URL)
	for _, cmd := range []string{"version", "runtime"} {
		response := i95Command(t, "system", cmd, "--json")
		response.require(t, 0, version.Version)
		data := i95Decode[struct{ Data snapshot }](t, []byte(response.stdout)).Data
		if data.Version != version.Version || cmd == "runtime" && (data.DBBytes <= 0 || data.ActiveTasks != runtime.ActiveTasks) {
			t.Fatalf("%s differs: %+v", cmd, data)
		}
	}
	i95ExecSQL(t, site.db, "ALTER TABLE tasks RENAME TO unavailable_runtime_tasks")
	i95HTTP(t, site, "GET", "/api/runtime/status", nil, 503)
	i95HTTP(t, site, "POST", "/api/actions/system.runtime", nil, 503)
	i95ExecSQL(t, site.db, "ALTER TABLE unavailable_runtime_tasks RENAME TO tasks")
	if err := site.registry.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	health(503)
}

func TestIntegrationUIActionsDeliverToSelectedSessionAndRestoreOnlyPreferences(t *testing.T) {
	t.Setenv("SIMO_HOME", t.TempDir())
	s := startP1SessionServer(t, llm.NewMock())
	t.Setenv("SIMO_BASE_URL", s.server.URL)
	child := s.draft(t, "main", "Independent UI")
	socket := p1SubscribeTo(t, s, child, true)
	s.send(t, child, "保留这个会话", "ui-session")
	p1Until(t, socket, func(frame p1WireFrame) bool { return frame.Type == "status" && frame.Data.State == "idle" })
	_ = socket.CloseNow()
	type state struct {
		SessionID, Theme, Layout, Page, Panel, Changed string
		Revision, ThemeRevision                        int
	}
	next := func(conn *websocket.Conn, session string) state {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		for {
			var frame struct {
				Type string
				Data state
			}
			if err := wsjson.Read(ctx, conn, &frame); err != nil {
				t.Fatal(err)
			}
			if frame.Type == "ui.state.changed" {
				if frame.Data.SessionID != session {
					t.Fatalf("out of scope %+v", frame)
				}
				return frame.Data
			}
		}
	}
	main := p1SubscribeTo(t, s, "main", true)
	other := p1SubscribeTo(t, s, child, true)
	get := func(session string) state {
		site := i95LiveSite{app: s.app, Server: s.server}
		return i95Decode[state](t, i95HTTP(t, site, "GET", "/api/ui/state?sessionId="+session, nil, 200))
	}
	if got := get("main"); got != (state{SessionID: "main"}) {
		t.Fatal(got)
	}
	i95Command(t, "ui", "theme", "set", "light-tech", "--json").require(t, 0, "ui.theme.set")
	if got := next(main, "main"); got.Theme != "light" || got.ThemeRevision != 1 || got.Revision != 1 {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		action, key, value string
		revision           int
	}{
		{"ui.panel.toggle", "panel", "task", 2}, {"ui.open", "page", "tools", 3}, {"ui.layout.set", "layout", "compact", 4},
	} {
		s.request(t, "POST", "/api/actions/"+tc.action, map[string]string{tc.key: tc.value}, 200, "")
		got := next(main, "main")
		if got.Revision != tc.revision || got.Changed != tc.key || got.ThemeRevision != 1 || tc.revision == 2 && got.Panel != "tasks" || tc.revision == 3 && got.Page != "tools" || tc.revision == 4 && got.Layout != "compact" {
			t.Fatal(got)
		}
	}
	s.request(t, "POST", "/api/actions/ui.theme.set", map[string]string{"sessionId": child, "theme": "dark"}, 200, "")
	if got := next(other, child); got.Theme != "dark" || got.Layout != "" || got.Revision != 1 {
		t.Fatal(got)
	}
	replay := p1SubscribeTo(t, s, "main", true)
	if first, last := next(replay, "main"), next(replay, "main"); first.Revision != 1 || last.Revision != 4 {
		t.Fatalf("replayed transient navigation: %+v / %+v", first, last)
	}
	before := get("main")
	if before.Theme != "light" || before.Layout != "compact" || before.Revision != 4 || before.Panel != "" || before.Page != "" || before.Changed != "" {
		t.Fatal(before)
	}
	s.request(t, "POST", "/api/actions/ui.open", map[string]string{"page": "not-a-page"}, 400, "")
	s.request(t, "POST", "/api/actions/ui.open", map[string]string{"sessionId": "missing", "page": "tools"}, 404, "")
	site := i95LiveSite{app: s.app, Server: s.server}
	i95ExecSQL(t, site.db, `CREATE TRIGGER reject_ui BEFORE INSERT ON events WHEN NEW.type='ui.state.changed'
		BEGIN SELECT RAISE(ABORT,'private storage problem'); END`)
	raw := i95HTTP(t, site, "POST", "/api/actions/ui.theme.set", map[string]string{"theme": "system"}, 503)
	if strings.Contains(string(raw), "private storage") || get("main") != before {
		t.Fatalf("failed write changed state or exposed details: %s", raw)
	}
	i95ExecSQL(t, site.db, "DROP TRIGGER reject_ui")
	for _, socket := range []*websocket.Conn{main, other, replay} {
		_ = socket.CloseNow()
	}
	s.close(t)
	s = startP1SessionServer(t, llm.NewMock())
	if got := get("main"); got != before {
		t.Fatalf("restart changed preferences %+v / %+v", got, before)
	}
	if got := get(child); got.Theme != "dark" || got.ThemeRevision != 1 {
		t.Fatal(got)
	}
}

func TestIntegrationUIActionsSerializeConcurrentThemeAndLayout(t *testing.T) {
	site := i95OpenSite(t, i95IsolatedConfig(t))
	const writers = 12
	done := make(chan int, writers)
	for i := range writers {
		go func() {
			path, args := "ui.theme.set", map[string]string{"theme": "dark"}
			if i%2 == 1 {
				path, args = "ui.layout.set", map[string]string{"layout": "compact"}
			}
			args["idempotencyKey"] = "ui-write-" + strconv.Itoa(i)
			status, body, err := i95HTTPCall(t.Context(), site, "POST", "/api/actions/"+path, args)
			var answer struct{ Data struct{ Revision int } }
			if err != nil || status != 200 || json.Unmarshal(body, &answer) != nil {
				t.Errorf("concurrent write: %d / %v / %s", status, err, body)
			}
			done <- answer.Data.Revision
		}()
	}
	seen := map[int]bool{}
	for range writers {
		n := <-done
		if n < 1 || n > writers || seen[n] {
			t.Fatalf("lost or repeated UI revision %d", n)
		}
		seen[n] = true
	}
	state := i95Decode[struct {
		Revision      int
		Theme, Layout string
	}](t, i95HTTP(t, site, "GET", "/api/ui/state", nil, 200))
	if state.Revision != writers || state.Theme != "dark" || state.Layout != "compact" {
		t.Fatal(state)
	}
}
