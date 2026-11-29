package sessions

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	corespec "simo/internal/core/spec"
	coretask "simo/internal/core/task"
)

type sessionUnitTasks struct {
	coretask.Service
	list      func(context.Context, string) ([]coretask.Task, error)
	artifacts func(context.Context, string, bool) ([]coretask.Artifact, error)
}

func (p sessionUnitTasks) List(ctx context.Context, id string) ([]coretask.Task, error) {
	return p.list(ctx, id)
}

func (p sessionUnitTasks) ListArtifactsForSession(ctx context.Context, id string, children bool) ([]coretask.Artifact, error) {
	return p.artifacts(ctx, id, children)
}

func (f sessionUnit) projectSources(id string, messages, approvals, cards, children *sqlmock.Rows) {
	f.query("WHERE session_id = ? AND task_id <> '' AND internal = 0", id).WillReturnRows(messages).RowsWillBeClosed()
	f.query("WHERE session_id = ? AND status = 'pending' ORDER BY created_at DESC LIMIT 50", id).WillReturnRows(approvals).RowsWillBeClosed()
	f.query("WHERE session_id = ? AND status = 'active' ORDER BY created_at DESC LIMIT 50", id).WillReturnRows(cards).RowsWillBeClosed()
	f.query("SELECT id FROM sessions WHERE parent_id = ? ORDER BY created_at ASC, id ASC", id).WillReturnRows(children).RowsWillBeClosed()
}

const projectionEndpoint = "/api/sessions/main/spec-projection"

func TestUnitSpecProjectionKeepsTaskGroupsDirectChildrenAndPublicReferences(t *testing.T) {
	var queries, artifactQueries int
	f := newSessionUnit(t, Options{Tasks: sessionUnitTasks{
		list: func(_ context.Context, id string) ([]coretask.Task, error) {
			queries++
			if id != "main" {
				t.Fatalf("task projection got unrelated scope %q", id)
			}
			return []coretask.Task{
				{ID: "done-1", Status: coretask.StatusDone, Title: "核对", UpdatedAt: 10},
				{ID: "done-2", Status: coretask.StatusDone},
				{ID: "running-1", Status: coretask.StatusRunning},
				{ID: "running-2", Status: coretask.StatusRunning},
				{ID: "pending-1", Status: coretask.StatusQueued},
				{ID: "pending-2", Status: coretask.StatusBlocked},
				{ID: "failed", Status: coretask.StatusFailed},
				{ID: "cancelled", Status: coretask.StatusCancelled},
			}, nil
		},
		artifacts: func(_ context.Context, id string, children bool) ([]coretask.Artifact, error) {
			artifactQueries++
			if id != "main" || children {
				t.Fatalf("deliverable list included child artifacts: %s / %v", id, children)
			}
			return []coretask.Artifact{
				{ID: "p", Name: "账图.png", Mime: "image/png", Size: 18, CreatedAt: 55, PreviewURL: "/preview/p", DownloadURL: "/download/p"},
				{ID: "t", Name: "work.MD", Mime: "application/octet-stream"},
				{ID: "f", Name: "p.pdf", Mime: "application/pdf"},
				{ID: "more", Name: "p2.pdf"},
			}, nil
		},
	}})
	root, _ := rootAndChild()
	spec := corespec.Spec{ID: "spec-main", SessionID: root.ID, Status: corespec.StatusVerified, Version: 6, CreatedAt: 10, UpdatedAt: 66, Goal: " 收齐可对账凭证 "}
	prepare := func(oldest int64) {
		f.find(root.ID, root)
		f.spec(spec, `[]`, `[]`, `["仅校验公开凭证","  "," 遵守账期 "]`)
		f.projectSources(root.ID,
			sqlmock.NewRows([]string{"task_id", "id"}).AddRow("done-1", "m-first").AddRow("done-1", "m-duplicate").AddRow("running-1", "m-running").AddRow(nil, "m-corrupt"),
			sqlmock.NewRows([]string{"id", "tool", "created_at"}).AddRow("approval-1", "write", 44).AddRow("bad", "read", "not-at"),
			sqlmock.NewRows([]string{"id", "schema_json", "created_at"}).
				AddRow("selector", `{"title":" 选择账期 "}`, 43).AddRow("missing-title", `{}`, 42).
				AddRow("confirm", `{"title":"Confirm destination"}`, 41).AddRow("bad", `{}`, "not-at"),
			sqlmock.NewRows([]string{"id"}).AddRow("child").AddRow(nil).AddRow("another"))
		f.has("task_plans", true)
		f.query("WHERE session_id = ? AND status = 'pending'", root.ID).WillReturnRows(sqlmock.NewRows([]string{"oldest"}).AddRow(oldest))
	}
	prepare(1000)
	res := f.request(t, "GET", projectionEndpoint+"?taskLimit=1", "", "")
	got := sol30Decode[specProjection](t, res, 200)
	if got.SessionID != root.ID || got.Status != "completed" || got.Revision != 6 || got.UpdatedAt != 66 || got.Goal == nil || *got.Goal != (specGoalView{Text: "收齐可对账凭证", Achieved: true}) {
		t.Fatalf("wrong verified spec projection: %+v", got)
	}
	if !slices.Equal(got.Constraints, []specEntryView{{ID: "c1", Text: "仅校验公开凭证", Source: "user", CreatedAt: 10}, {ID: "c3", Text: "遵守账期", Source: "user", CreatedAt: 10}}) || got.Inputs == nil {
		t.Fatalf("constraints lost order, source, or blank filtering: %+v", got.Constraints)
	}
	for _, tc := range []struct {
		got                specGroup[specTaskView]
		id, state, message string
	}{
		{got.Tasks.Done, "done-1", "done", "m-first"}, {got.Tasks.Running, "running-1", "running", "m-running"}, {got.Tasks.Pending, "pending-1", "pending", ""},
	} {
		if tc.got.Total != 2 || !tc.got.HasMore || len(tc.got.Items) != 1 || tc.got.Items[0].ID != tc.id || tc.got.Items[0].State != tc.state || tc.got.Items[0].MessageID != tc.message {
			t.Errorf("task group %s missed scope, public message, or limit: %+v", tc.state, tc.got)
		}
	}
	wantFlat := slices.Concat(got.Tasks.Running.Items, got.Tasks.Pending.Items, got.Tasks.Done.Items)
	if got.TaskItems == nil || !slices.Equal(*got.TaskItems, wantFlat) {
		t.Fatalf("flat preview does not match grouped items in display order: %+v / %+v", got.TaskItems, wantFlat)
	}
	if got.ChildSessionCount != 2 || !slices.Equal(got.ChildSessionIDs, []string{"child", "another"}) {
		t.Errorf("direct children not reflected: %+v", got.ChildSessionIDs)
	}
	files := got.Deliverables
	if files.Total != 4 || !files.HasMore || len(files.Items) != 3 || files.Items[0] != (specDeliverableView{ID: "p", Name: "账图.png", Kind: "image", Size: 18, CreatedAt: 55, DownloadRef: "artifact:p", PreviewURL: "/preview/p", DownloadURL: "/download/p"}) || files.Items[1].Kind != "text" || files.Items[2].Kind != "file" {
		t.Errorf("deliverable preview or its contract links changed: %+v", files)
	}
	pending := got.PendingConfirmations
	if pending.Total != 4 || !pending.HasMore || !slices.Equal(pending.Items, []specPendingView{
		{ID: "approval-1", Kind: "approval", Title: "write", CreatedAt: 44},
		{ID: "card:selector", Kind: "choice", Title: "选择账期", CardID: "selector", CreatedAt: 43},
		{ID: "card:missing-title", Kind: "confirm", Title: "待确认", CardID: "missing-title", CreatedAt: 42},
	}) {
		t.Errorf("invalid pending summary: %+v", pending)
	}
	if got.OldestPendingPlanAt == nil || *got.OldestPendingPlanAt != 1000 || got.Links != (specProjectionLinks{FullSpec: "/sessions/main/spec", Self: projectionEndpoint + "?taskLimit=1"}) {
		t.Fatalf("pending window or navigation links changed: %+v", got)
	}
	etag := res.Header().Get("ETag")
	if etag == "" || res.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("projection validator missing: %v", res.Header())
	}
	prepare(1000)
	unchanged := f.request(t, "GET", projectionEndpoint+"?taskLimit=1", "", etag)
	if unchanged.Code != 304 || unchanged.Body.Len() != 0 || unchanged.Header().Get("ETag") != etag {
		t.Fatalf("unchanged projection returned HTTP %d: %s", unchanged.Code, unchanged.Body.String())
	}
	prepare(1050)
	changed := f.request(t, "GET", projectionEndpoint+"?taskLimit=1", "", etag)
	next := sol30Decode[specProjection](t, changed, 200)
	if next.Revision != spec.Version || next.OldestPendingPlanAt == nil || *next.OldestPendingPlanAt != 1050 || changed.Header().Get("ETag") == etag || queries != 3 || artifactQueries != 3 {
		t.Fatalf("pending age changed under same revision but validator stayed stale or optional reads skipped: %+v", next)
	}
}

func (f sessionUnit) unavailableProjectionSources(id string) {
	for _, q := range []string{"WHERE session_id = ? AND task_id <> ''", "FROM approvals", "FROM message_cards", "SELECT id FROM sessions WHERE parent_id = ?"} {
		f.query(q, id).WillReturnError(errors.New("optional projection source unavailable"))
	}
}

func TestUnitArchivedOrLegacyProjectionDegradesOptionalSourcesAndKeepsCollections(t *testing.T) {
	cause := errors.New("optional task source unavailable")
	f := newSessionUnit(t, Options{Tasks: sessionUnitTasks{
		list:      func(context.Context, string) ([]coretask.Task, error) { return nil, cause },
		artifacts: func(context.Context, string, bool) ([]coretask.Artifact, error) { return nil, cause },
	}})
	root, _ := rootAndChild()
	root.ID = "case name"
	root.Archived = 1
	f.find(root.ID, root)
	f.spec(corespec.Spec{ID: "spec-case name", SessionID: root.ID, Status: corespec.StatusExecuting, Version: 0}, `null`, `null`, `null`)
	f.unavailableProjectionSources(root.ID)
	f.has("task_plans", false)
	res := f.request(t, "GET", "/api/sessions/case%20name/spec-projection", "", "")
	got := sol30Decode[specProjection](t, res, 200)
	if got.Status != "archived" || got.Revision != 1 || got.Goal != nil || got.OldestPendingPlanAt != nil || got.Links.Self != "/api/sessions/case%20name/spec-projection?taskLimit=3" {
		t.Fatalf("legacy revision fallback or read-only/archive links lost: %+v", got)
	}
	if got.Tasks.Done.Items == nil || got.Tasks.Running.Items == nil || got.Tasks.Pending.Items == nil || got.Deliverables.Items == nil || got.ChildSessionIDs == nil || got.PendingConfirmations.Items == nil || got.Constraints == nil || got.Tasks.Pending.Total != 0 {
		t.Fatalf("optional failures should leave empty public collections: %+v", got)
	}
	if got.TaskItems != nil || !strings.Contains(res.Body.String(), `"taskItems":null`) {
		t.Fatalf("unavailable task source was published as a known empty preview: %s", res.Body)
	}
	root.Archived = 0
	f.find(root.ID, root)
	f.missingSpec(root.ID)
	f.unavailableProjectionSources(root.ID)
	f.has("task_plans", true)
	f.query("WHERE session_id = ? AND status = 'pending'", root.ID).WillReturnRows(sqlmock.NewRows([]string{"oldest"}).AddRow(nil))
	legacy := sol30Decode[specProjection](t, f.request(t, "GET", "/api/sessions/case%20name/spec-projection", "", ""), 200)
	if legacy.Status != "draft" || legacy.Revision != 1 || legacy.OldestPendingPlanAt != nil || legacy.ChildSessionCount != 0 {
		t.Fatalf("empty durable schema should remain readable as draft: %+v", legacy)
	}
}

func TestUnitSpecProjectionErrorsDoNotOfferCacheValidators(t *testing.T) {
	for _, dim := range []string{"unknown session", "invalid limit", "spec read", "plan read"} {
		t.Run(dim, func(t *testing.T) {
			f := newSessionUnit(t, Options{})
			r, _ := rootAndChild()
			url, status, want := projectionEndpoint, 500, "读取会话规格失败"
			cause := errors.New("private projection read failure")
			switch dim {
			case "unknown session":
				f.find(r.ID)
				status, want = 404, "会话不存在"
			case "invalid limit":
				for _, limit := range []string{"0", "51", "wrong"} {
					f.find(r.ID, r)
					res := f.request(t, "GET", url+"?taskLimit="+limit, "", "*")
					if res.Code != 400 || !strings.Contains(res.Body.String(), "invalid_task_limit") || res.Header().Get("ETag") != "" {
						t.Fatalf("invalid task limit %s returned %d %s", limit, res.Code, res.Body.String())
					}
				}
				return
			case "spec read":
				f.find(r.ID, r)
				f.query(specLookup, r.ID).WillReturnError(cause)
			case "plan read":
				f.find(r.ID, r)
				f.missingSpec(r.ID)
				f.unavailableProjectionSources(r.ID)
				f.has("task_plans", true)
				f.query("WHERE session_id = ? AND status = 'pending'", r.ID).WillReturnError(cause)
			}
			res := f.request(t, "GET", url, "", "*")
			got := sol30Decode[sol30SessionError](t, res, status)
			if got.OK || got.Error != want || strings.Contains(res.Body.String(), cause.Error()) || res.Header().Get("ETag") != "" {
				t.Fatalf("failure disclosed private projection or cache data: %+v", got)
			}
		})
	}
}

func TestUnitChildSessionHTTPScopesRowsAndMapsUnavailableCounts(t *testing.T) {
	root, child := rootAndChild()
	const route = "/api/sessions/main/children"
	const childSQL = "(SELECT COUNT(*) FROM tasks t WHERE t.session_id = s.id) AS task_count FROM sessions s WHERE s.parent_id = ? ORDER BY s.created_at ASC, s.id ASC"
	row := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "title", "created_at", "archived", "task_count"})
	}
	for _, tc := range []struct {
		name string
		code int
	}{{"scoped", 200}, {"empty", 200}, {"unknown", 404}, {"count unavailable", 500}, {"corrupt row", 500}, {"cursor failed", 500}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSessionUnit(t, Options{})
			if tc.name == "unknown" {
				f.find(root.ID)
			} else {
				f.find(root.ID, root)
				query := f.query(childSQL, root.ID)
				cause := errors.New("child counts unavailable")
				switch tc.name {
				case "scoped":
					query.WillReturnRows(row().AddRow(child.ID, child.Title, child.CreatedAt, 1, 4)).RowsWillBeClosed()
				case "empty":
					query.WillReturnRows(row()).RowsWillBeClosed()
				case "count unavailable":
					query.WillReturnError(cause)
				case "corrupt row":
					query.WillReturnRows(row().AddRow(child.ID, child.Title, child.CreatedAt, 1, "broken count"))
				case "cursor failed":
					query.WillReturnRows(row().AddRow(child.ID, child.Title, child.CreatedAt, 1, 4).RowError(0, cause))
				}
			}
			res := f.request(t, "GET", route, "", "")
			if tc.code != 200 {
				got := sol30Decode[sol30SessionError](t, res, tc.code)
				if got.OK || got.Error == "" || strings.Contains(res.Body.String(), "child counts unavailable") {
					t.Fatalf("child failure exposed storage data: %+v", got)
				}
				return
			}
			got := sol30Decode[struct {
				OK        bool
				SessionID string
				Count     int
				Children  []ChildSessionView
			}](t, res, 200)
			if !got.OK || got.SessionID != root.ID || got.Children == nil || got.Count != len(got.Children) {
				t.Fatalf("invalid children contract: %+v", got)
			}
			if tc.name == "scoped" && !slices.Equal(got.Children, []ChildSessionView{{ID: child.ID, Title: child.Title, CreatedAt: child.CreatedAt, Archived: 1, TaskCount: 4}}) {
				t.Fatalf("scoped child lost its archival state or own count: %+v", got.Children)
			}
		})
	}
}

func TestUnitSpecTaskPageUsesScopeAndStableCursor(t *testing.T) {
	f := newSessionUnit(t, Options{})
	root, _ := rootAndChild()
	f.find(root.ID, root)
	rows := sqlmock.NewRows([]string{"id", "title", "updated_at", "message_id"})
	for i := 1; i <= maxSpecTaskLimit+1; i++ {
		rows.AddRow(fmt.Sprintf("t%02d", i), fmt.Sprintf("task %d", i), i, fmt.Sprintf("m%02d", i))
	}
	f.query("FROM tasks t WHERE t.session_id=? AND t.status = ? ORDER BY t.created_at, t.id LIMIT ?", root.ID, "done", maxSpecTaskLimit+1).WillReturnRows(rows).RowsWillBeClosed()
	type taskPage struct {
		Items     []specTaskView
		NextAfter string
	}
	first := sol30Decode[taskPage](t, f.request(t, "GET", projectionEndpoint+"/tasks/done", "", ""), 200)
	if first.NextAfter != "t50" || len(first.Items) != 50 || first.Items[0] != (specTaskView{ID: "t01", Title: "task 1", UpdatedAt: 1, State: "done", MessageID: "m01"}) || first.Items[49].ID != first.NextAfter {
		t.Fatalf("unstable pagination or message link: %+v", first)
	}
	f.find(root.ID, root)
	f.query("SELECT created_at FROM tasks WHERE session_id=? AND id=?", root.ID, first.NextAfter).WillReturnRows(sqlmock.NewRows([]string{"created_at"}).AddRow(45))
	f.query("t.status = ? AND (t.created_at, t.id) > (?, ?) ORDER BY t.created_at, t.id LIMIT ?", root.ID, "done", 45, first.NextAfter, maxSpecTaskLimit+1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "title", "updated_at", "message_id"}).AddRow("t51", "task 51", 51, "m51"))
	last := sol30Decode[taskPage](t, f.request(t, "GET", projectionEndpoint+"/tasks/done?after="+first.NextAfter, "", ""), 200)
	if last.NextAfter != "" || len(last.Items) != 1 || last.Items[0].ID != "t51" || last.Items[0].MessageID != "m51" {
		t.Fatalf("second page replayed or dropped task: %+v", last)
	}
	f.find(root.ID, root)
	f.query("t.status IN (?, 'queued', 'blocked')", root.ID, "pending", maxSpecTaskLimit+1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "title", "updated_at", "message_id"}).AddRow("blocked", "等待外部材料", 88, ""))
	pending := sol30Decode[taskPage](t, f.request(t, "GET", projectionEndpoint+"/tasks/pending", "", ""), 200)
	if len(pending.Items) != 1 || pending.Items[0].ID != "blocked" || pending.Items[0].State != "pending" || pending.Items[0].MessageID != "" {
		t.Fatalf("pending group lost blocked membership: %+v", pending)
	}
}

func TestUnitSpecTaskPageRejectsUnknownScopeInvalidCursorAndUnreadablePages(t *testing.T) {
	root, _ := rootAndChild()
	cause := errors.New("private task page failure")
	for _, tc := range []struct {
		name, group, cursor, message string
		status                       int
	}{
		{"missing session", "done", "", "会话不存在", 404},
		{"invalid group", "failed", "", "未知任务分组", 400},
		{"cursor outside scope", "running", "other-task", "分页位置已失效", 400},
		{"cursor failed", "done", "my-task", "读取任务位置失败", 500},
		{"query failed", "pending", "", "读取任务分组失败", 500},
		{"invalid row", "pending", "", "读取任务分组失败", 500},
		{"iterator failed", "pending", "", "读取任务分组失败", 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSessionUnit(t, Options{})
			if tc.name == "missing session" {
				f.find(root.ID)
			} else {
				f.find(root.ID, root)
			}
			if tc.cursor != "" {
				var fault error = cause
				if tc.status == 400 {
					fault = sql.ErrNoRows
				}
				f.query("SELECT created_at FROM tasks WHERE session_id=? AND id=?", root.ID, tc.cursor).WillReturnError(fault)
			} else if tc.status == 500 {
				query := f.query("t.status IN (?, 'queued', 'blocked')", root.ID, "pending", maxSpecTaskLimit+1)
				rows := sqlmock.NewRows([]string{"id", "title", "updated_at", "message_id"})
				switch tc.name {
				case "query failed":
					query.WillReturnError(cause)
				case "invalid row":
					query.WillReturnRows(rows.AddRow("good", "先例", 12, "m").AddRow("bad", "坏行", "wrong date", ""))
				case "iterator failed":
					query.WillReturnRows(rows.AddRow("good", "先例", 12, "m").AddRow("bad", "坏行", 13, "").RowError(1, cause))
				}
			}
			res := f.request(t, http.MethodGet, projectionEndpoint+"/tasks/"+tc.group+"?after="+tc.cursor, "", "")
			got := sol30Decode[sol30SessionError](t, res, tc.status)
			if got.OK || !strings.Contains(got.Error, tc.message) || strings.Contains(res.Body.String(), "先例") || strings.Contains(res.Body.String(), cause.Error()) {
				t.Fatalf("HTTP page returned partial task data: %+v", got)
			}
		})
	}
}

func sol30EmptyRow(columns string) *sqlmock.Rows { return sqlmock.NewRows(strings.Fields(columns)) }

func sol30SingleRow(columns string, values ...driver.Value) *sqlmock.Rows {
	return sol30EmptyRow(columns).AddRow(values...)
}
