package sessions

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	corespec "simo/internal/core/spec"
	"simo/internal/core/store"
	coretask "simo/internal/core/task"
	"simo/internal/platform/sqlite"
)

func TestUnitP1SessionTreeCountsUnreadAndValidators(t *testing.T) {
	nodes := []Session{{ID: "main", Children: []Session{{ID: "child", ParentID: "main", Children: []Session{{ID: "leaf", ParentID: "child"}}}}}}
	applyUnread(nodes, map[string]bool{"leaf": true})
	views := toSessionViewTree(nodes, map[string]int{"leaf": 3, "child": 1})
	flat := flattenSessionViews(views)
	if len(flat) != 3 || flat[0].MessageCount != 0 || flat[1].MessageCount != 1 || flat[2].MessageCount != 3 || flat[0].HasUnread || flat[1].HasUnread || !flat[2].HasUnread {
		t.Fatalf("counts or unread leaked to ancestors: %+v", flat)
	}
	if len(nodes[0].Children) != 1 || len(nodes[0].Children[0].Children) != 1 {
		t.Fatal("projection mutated source tree")
	}
	base := listETag(flat)
	slices.Reverse(flat)
	if listETag(flat) != base {
		t.Fatal("same data in reverse SQL row order changed ETag")
	}
	for _, change := range []func(*sessionView){
		func(v *sessionView) { v.HasUnread = !v.HasUnread }, func(v *sessionView) { v.Pinned = true }, func(v *sessionView) { v.MessageCount++ },
		func(v *sessionView) { v.Archived = 1 }, func(v *sessionView) { v.ParentID = "elsewhere" }, func(v *sessionView) { v.Title = "重命名" },
		func(v *sessionView) { v.OwnerAgentID = "other" },
	} {
		v := slices.Clone(flat)
		change(&v[0])
		if listETag(v) == base {
			t.Fatalf("changed data reused ETag: %+v", v[0])
		}
	}
	for _, h := range []string{base, "*", `"old", W/` + base} {
		if !etagMatches(h, base) {
			t.Errorf("ETag %s did not satisfy %s", base, h)
		}
	}
	for _, h := range []string{"", `"old"`, strings.Trim(base, `"`)} {
		if etagMatches(h, base) {
			t.Errorf("ETag %s incorrectly satisfied %s", base, h)
		}
	}
	applyUnread(nodes, nil)
	if flattenSessionViews(toSessionViewTree(nodes, nil))[2].HasUnread {
		t.Fatal("read update left stale leaf badge")
	}
}

func TestUnitP1SessionOverviewTaskHistory(t *testing.T) {
	session := Session{ID: "s", Title: "报价核查", CreatedAt: 1}
	spec := corespec.Spec{Status: corespec.StatusExecuting}
	tasks := []coretask.Task{{Title: "金额", Status: coretask.StatusDone, CreatedAt: 9, UpdatedAt: 15}, {Title: "币种", Status: coretask.StatusRunning, CreatedAt: 5}, {Title: "签字", Status: coretask.StatusFailed, CreatedAt: 2, UpdatedAt: 18}}
	got := composeOverview(session, spec, tasks, []string{"检查报价单位。"})
	if len(got.Completed) != 1 || !strings.Contains(got.Completed[0], "金额") || len(got.Pending) != 2 || !strings.Contains(got.Pending[0], "币种") || !strings.Contains(got.Pending[1], "签字") || !strings.Contains(got.Notes, "检查报价单位") {
		t.Fatalf("wrong overview grouping: %+v", got)
	}
	if len(got.Timeline) != 5 || !slices.IsSortedFunc(got.Timeline, func(a, b TimelineItem) int { return int(a.At - b.At) }) {
		t.Fatalf("wrong timeline: %+v", got.Timeline)
	}
	if !strings.Contains(got.Timeline[3].Text, "完成") || !strings.Contains(got.Timeline[4].Text, "未完成") {
		t.Fatalf("missing outcomes: %+v", got.Timeline)
	}
	session.Archived = 1
	historical := composeOverview(session, corespec.Spec{}, nil, nil)
	if !strings.Contains(historical.Goal, "归档") || len(historical.Timeline) != 1 || historical.Timeline[0].At != session.CreatedAt {
		t.Fatalf("wrong archived session overview: %+v", historical)
	}
}

func TestIntegrationP1SessionProjectionWithoutOptionalModules(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "session.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	m := New(store.New(db), slog.Default())
	if err := db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	m.Register(mux)
	req := httptest.NewRequest("GET", "/api/sessions/main/spec-projection", nil)
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, req)
	var wire map[string]json.RawMessage
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &wire) != nil || wire["oldestPendingPlanAt"] != nil ||
		wire["tasks"] == nil || string(wire["taskItems"]) != "[]" {
		t.Fatalf("old schema projection: %d %s", res.Code, res.Body.String())
	}
	etag := res.Header().Get("ETag")
	if etag == "" {
		t.Fatal("no validator for stable response")
	}
	req.Header.Set("If-None-Match", etag)
	conditional := httptest.NewRecorder()
	mux.ServeHTTP(conditional, req)
	if conditional.Code != 304 || conditional.Body.Len() != 0 {
		t.Fatalf("conditional response=%d %s", conditional.Code, conditional.Body.String())
	}
}

func TestUnitP1SessionProjectionETagTracksStalePlanAndLimit(t *testing.T) {
	empty := specProjection{SessionID: "main"}
	base, err := projectionETag(empty, 3)
	if err != nil {
		t.Fatal(err)
	}
	age := int64(1000)
	empty.OldestPendingPlanAt = &age
	pending, err := projectionETag(empty, 3)
	if err != nil || etagMatches(base, pending) {
		t.Fatalf("new pending plan retained stale validator: %v %s", err, pending)
	}
	age++
	later, err := projectionETag(empty, 3)
	if err != nil || etagMatches(pending, later) {
		t.Fatalf("updated earliest plan time retained validator: %v %s", err, later)
	}
	more, err := projectionETag(empty, 5)
	if err != nil || etagMatches(later, more) {
		t.Fatalf("different task limit reused validator: %v %s", err, more)
	}
}

func TestUnitP1SessionLegacyOverviewPreservesReadableHistory(t *testing.T) {
	old := Overview{Completed: decodeList(" 现场验证；归档资料\r\n", 42), Pending: decodeList(`["复核材料"]`, 42), Timeline: decodeTimeline("立项；上报", 42)}
	view := normalizeOverview(old)
	if !slices.Equal(view.Completed, []string{"现场验证。", "归档资料。"}) || !slices.Equal(view.Pending, []string{"复核材料。"}) || len(view.Timeline) != 2 || view.Timeline[1].At != 42 || view.Timeline[1].Text != "上报。" {
		t.Fatalf("lost legacy prose: %+v", view)
	}
	if !slices.Equal(view.Completed, decodeList(encodeList(view.Completed), 0)) || !slices.Equal(view.Timeline, decodeTimeline(encodeTimeline(view.Timeline), 0)) {
		t.Fatal("normalizing existing history did not round trip")
	}
	if encodeTimeline(nil) != "[]" || encodeList(nil) != "[]" {
		t.Fatal("empty storage should use JSON arrays for old clients")
	}
	large := Overview{}
	for i := int64(10); i > 0; i-- {
		large.Completed = append(large.Completed, "完成报价与凭证核查")
		large.Timeline = append(large.Timeline, TimelineItem{At: i, Text: "报价与凭证核查"})
	}
	trimmed := normalizeOverview(large)
	if len(trimmed.Completed) != overviewMaxListItems || !strings.Contains(trimmed.Completed[len(trimmed.Completed)-1], "另有") || len(trimmed.Timeline) != 6 || trimmed.Timeline[0].At != 5 || trimmed.Timeline[5].At != 10 {
		t.Fatalf("oversized history lost recent events or summary: %+v", trimmed)
	}
}
