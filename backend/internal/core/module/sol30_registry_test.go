package module

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"simo/internal/platform/sqlite"
)

type sol30Module struct {
	id         string
	deps       []string
	calls      *[]string
	migrations []Migration
	start      func(context.Context) error
	stop       func(context.Context) error
}

func (m *sol30Module) ID() string          { return m.id }
func (m *sol30Module) DependsOn() []string { return m.deps }
func (m *sol30Module) Migrations() []Migration {
	*m.calls = append(*m.calls, "migrate:"+m.id)
	return m.migrations
}
func (m *sol30Module) Register(mux *http.ServeMux) {
	*m.calls = append(*m.calls, "route:"+m.id)
	mux.HandleFunc("GET /"+m.id, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(m.id)) })
}
func (m *sol30Module) Start(ctx context.Context) error {
	*m.calls = append(*m.calls, "start:"+m.id)
	if m.start != nil {
		return m.start(ctx)
	}
	return nil
}
func (m *sol30Module) Stop(ctx context.Context) error {
	*m.calls = append(*m.calls, "stop:"+m.id)
	if m.stop != nil {
		return m.stop(ctx)
	}
	return nil
}

func sol30Registry(t *testing.T, modules ...*sol30Module) *Registry {
	t.Helper()
	r := NewRegistry()
	for _, m := range modules {
		if err := r.Register(m); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func TestUnitSol30RegistryRegistrationProtectsIdentityAndSnapshot(t *testing.T) {
	r := NewRegistry()
	if r.Ready() || len(r.IDs()) > 0 || len(r.StartedIDs()) > 0 {
		t.Fatal("empty registry reported modules or readiness")
	}
	for _, tc := range []struct {
		module Module
		text   string
	}{
		{nil, "nil"},
		{&sol30Module{id: "  "}, "不能为空"},
	} {
		if err := r.Register(tc.module); err == nil || !strings.Contains(err.Error(), tc.text) {
			t.Fatalf("invalid registration returned %v", err)
		}
	}
	one := &sol30Module{id: "agent"}
	if err := r.Register(one); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(&sol30Module{id: " agent "}); err == nil || !strings.Contains(err.Error(), "重复注册") {
		t.Fatalf("duplicate registration returned %v", err)
	}
	snapshot := r.Modules()
	if len(snapshot) != 1 || snapshot[0] != one {
		t.Fatalf("registered modules %v", snapshot)
	}
	snapshot[0] = nil
	if !reflect.DeepEqual(r.IDs(), []string{"agent"}) || r.Modules()[0] != one {
		t.Fatal("outside mutation changed registry membership")
	}
}

func TestUnitSol30RegistryDependencyOrderForRoutesMigrationsAndWorkers(t *testing.T) {
	var calls []string
	report := &sol30Module{id: "report", deps: []string{" rows ", "audit"}, calls: &calls}
	rows := &sol30Module{id: "rows", deps: []string{"", "clock"}, calls: &calls}
	audit := &sol30Module{id: "audit", deps: []string{"clock"}, calls: &calls}
	clock := &sol30Module{id: "clock", calls: &calls}
	r := sol30Registry(t, report, rows, audit, clock)
	if err := r.Validate(); err != nil || r.Ready() || len(calls) != 0 {
		t.Fatalf("validation produced %v, readiness %v, calls %v", err, r.Ready(), calls)
	}
	if !reflect.DeepEqual(r.IDs(), []string{"report", "rows", "audit", "clock"}) {
		t.Fatalf("registration order %v", r.IDs())
	}
	r.RegisterRoutes(nil)
	if len(calls) != 0 {
		t.Fatalf("nil mux caused registrations %v", calls)
	}
	mux := http.NewServeMux()
	r.RegisterRoutes(mux)
	got := httptest.NewRecorder()
	mux.ServeHTTP(got, httptest.NewRequest(http.MethodGet, "/report", nil))
	if got.Code != http.StatusOK || got.Body.String() != "report" {
		t.Fatalf("mounted handler returned HTTP %d %s", got.Code, got.Body.String())
	}
	// An unopened wrapper is sufficient for modules without migrations.
	if err := r.Migrate(t.Context(), new(sqlite.DB)); err != nil {
		t.Fatal(err)
	}
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !r.Ready() || !reflect.DeepEqual(r.StartedIDs(), []string{"clock", "rows", "audit", "report"}) {
		t.Fatalf("readiness %v, started %v", r.Ready(), r.StartedIDs())
	}
	if err := r.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := r.Stop(t.Context()); err != nil {
		t.Fatalf("repeated stop: %v", err)
	}
	want := []string{
		"route:clock", "route:rows", "route:audit", "route:report",
		"migrate:clock", "migrate:rows", "migrate:audit", "migrate:report",
		"start:clock", "start:rows", "start:audit", "start:report",
		"stop:report", "stop:audit", "stop:rows", "stop:clock",
	}
	if r.Ready() || len(r.StartedIDs()) != 0 || !reflect.DeepEqual(calls, want) {
		t.Fatalf("registry calls %v, readiness %v", calls, r.Ready())
	}
}

func TestUnitSol30RegistryRejectsInvalidDependencyGraphBeforeSideEffects(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		a, b       []string
	}{
		{"missing module", "未注册", []string{"missing"}, nil},
		{"self edge", "不能依赖自己", []string{" a "}, nil},
		{"cycle", "存在环", []string{"b"}, []string{"a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			r := sol30Registry(t, &sol30Module{id: "a", deps: tc.a, calls: &calls}, &sol30Module{id: "b", deps: tc.b, calls: &calls})
			for _, got := range []error{r.Validate(), r.Start(t.Context()), r.Migrate(t.Context(), new(sqlite.DB))} {
				if got == nil || !strings.Contains(got.Error(), tc.want) {
					t.Fatalf("invalid %s graph returned %v", tc.name, got)
				}
			}
			func() {
				defer func() {
					got, _ := recover().(string)
					if !strings.Contains(got, tc.want) {
						t.Errorf("route setup panic %q, want %q", got, tc.want)
					}
				}()
				r.RegisterRoutes(http.NewServeMux())
			}()
			if len(calls) != 0 || r.Ready() {
				t.Fatalf("side effects on invalid graph %v", calls)
			}
		})
	}
}

func TestUnitSol30RegistryRollsBackSuccessfulStartsAfterCancellation(t *testing.T) {
	var calls []string
	startErr := errors.New("deadline from upstream")
	type key struct{}
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), key{}, "request"))
	defer cancel()
	verifyStop := func(rollback context.Context) error {
		if rollback.Err() != nil || rollback.Value(key{}) != "request" {
			t.Errorf("rollback context cancelled or lost request value")
		}
		return nil
	}
	base := &sol30Module{id: "base", calls: &calls, stop: verifyStop}
	middle := &sol30Module{id: "middle", deps: []string{"base"}, calls: &calls, stop: verifyStop}
	broken := &sol30Module{id: "broken", deps: []string{"middle"}, calls: &calls, start: func(got context.Context) error {
		if got != ctx {
			t.Errorf("startup context lost")
		}
		cancel()
		return startErr
	}}
	waiting := &sol30Module{id: "waiting", deps: []string{"broken"}, calls: &calls}
	r := sol30Registry(t, waiting, broken, middle, base)
	err := r.Start(ctx)
	if !errors.Is(err, startErr) || !strings.Contains(err.Error(), "broken") {
		t.Fatalf("startup failure %v", err)
	}
	if err := r.Stop(t.Context()); err != nil {
		t.Fatalf("redundant stop after rollback: %v", err)
	}
	want := []string{"start:base", "start:middle", "start:broken", "stop:middle", "stop:base"}
	if r.Ready() || len(r.StartedIDs()) != 0 || !reflect.DeepEqual(calls, want) {
		t.Fatalf("rollback calls %v, started %v", calls, r.StartedIDs())
	}

	broken.start, middle.stop, base.stop = nil, nil, nil
	calls = nil
	if err := r.Start(t.Context()); err != nil || !r.Ready() {
		t.Fatalf("startup retry readiness %v, err %v", r.Ready(), err)
	}
	if err := r.Stop(t.Context()); err != nil || r.Ready() {
		t.Fatalf("stop after retry readiness %v, err %v", r.Ready(), err)
	}
}

func TestUnitSol30RegistryAggregatesStopErrorsAndClearsReadiness(t *testing.T) {
	var calls []string
	frontErr, baseErr := errors.New("front failed to stop"), errors.New("base failed to stop")
	r := sol30Registry(t,
		&sol30Module{id: "front", deps: []string{"base"}, calls: &calls, stop: func(context.Context) error { return frontErr }},
		&sol30Module{id: "base", calls: &calls, stop: func(context.Context) error { return baseErr }},
	)
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	err := r.Stop(t.Context())
	if !errors.Is(err, frontErr) || !errors.Is(err, baseErr) || r.Ready() || len(r.StartedIDs()) != 0 {
		t.Fatalf("stop errors %v, ready %v", err, r.Ready())
	}
	if !reflect.DeepEqual(calls, []string{"start:base", "start:front", "stop:front", "stop:base"}) {
		t.Fatalf("stop order %v", calls)
	}
}

func TestUnitSol30RegistryMigrationPreflightStopsAtInvalidStep(t *testing.T) {
	var calls []string
	r := sol30Registry(t,
		&sol30Module{id: "later", deps: []string{"broken"}, calls: &calls},
		&sol30Module{id: "broken", deps: []string{"first"}, calls: &calls, migrations: []Migration{{Version: 1, Name: "missing callback"}}},
		&sol30Module{id: "first", calls: &calls},
	)
	if err := r.Migrate(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "需要数据库") || len(calls) != 0 {
		t.Fatalf("nil database caused %v, calls %v", err, calls)
	}
	err := r.Migrate(t.Context(), new(sqlite.DB))
	if err == nil || !strings.Contains(err.Error(), "broken v1 缺少 Up") || !reflect.DeepEqual(calls, []string{"migrate:first", "migrate:broken"}) {
		t.Fatalf("migration preflight returned %v, calls %v", err, calls)
	}
}
