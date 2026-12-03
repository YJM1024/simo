package chat

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	corememory "simo/internal/core/memory"
	coreTask "simo/internal/core/task"
)

func sol30ViewSchema(page, owner string) map[string]any {
	return map[string]any{
		"schemaVersion": 1, "id": page, "sessionId": owner, "title": "Quote checklist",
		"meta": map[string]any{"createdBy": "agent"},
		"layout": map[string]any{"kind": "grid", "columns": 2, "areas": []any{
			map[string]any{"block": "summary", "row": 1, "column": 1},
		}},
		"blocks": []any{
			map[string]any{"id": "summary", "type": "text", "props": map[string]any{"text": "check pricing"}},
		},
	}
}

func sol30ViewCurrent(t *testing.T, f loopFixture, page, owner, state string, version int, schema map[string]any) {
	t.Helper()
	f.sql.ExpectBegin()
	f.sql.ExpectQuery("SELECT session_id,status,schema_json,current_version FROM view_pages").WithArgs(page).
		WillReturnRows(sqlmock.NewRows([]string{"session_id", "status", "schema_json", "current_version"}).
			AddRow(owner, state, sol30JSON(t, schema), version))
}

func TestUnitSol30ViewCreateDryRunAndVersionedPatch(t *testing.T) {
	f := unitLoop(t)
	const page, owner = "view-quote-checklist", "owner"
	first := sol30ViewSchema(page, owner)
	initial := sol30JSON(t, first)
	initialHash := fmt.Sprintf("%x", sha256.Sum256([]byte(initial)))
	create := func(dryRun bool) map[string]any {
		t.Helper()
		f.sql.ExpectBegin()
		f.sql.ExpectQuery("SELECT session_id,status,schema_json,current_version FROM view_pages").
			WithArgs(page).WillReturnError(sql.ErrNoRows)
		if !dryRun {
			f.sql.ExpectExec("INSERT INTO view_pages").WithArgs(page, owner, "Quote checklist", initial,
				1, "agent", sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
			f.sql.ExpectExec("INSERT INTO view_versions").WithArgs(page, 1, initial, "agent", sqlmock.AnyArg(),
				0, "Set up checklist", initialHash).WillReturnResult(sqlmock.NewResult(1, 1))
		}
		f.sql.ExpectCommit()
		response := sol30Request(t, f.m, "POST", "/api/actions/ui.set_view", sol30JSON(t, map[string]any{
			"sessionId": owner, "schema": first, "reason": "Set up checklist", "dryRun": dryRun,
		}), "", 200)
		return sol30Object(t, response["data"])
	}
	dry := create(true)
	if dry["dryRun"] != true || dry["version"] != float64(0) || dry["pageId"] != page {
		t.Fatalf("dry run did not validate the current revision: %v", dry)
	}
	for _, ev := range f.events.entries {
		if ev.typ == eventlog.TypeViewUpdated {
			t.Fatal("dry run reported a persisted view update")
		}
	}
	created := create(false)
	if created["schemaHash"] != initialHash || created["version"] != float64(1) || created["pageId"] != page {
		t.Fatalf("created view did not return stored initial revision: %v", created)
	}

	next := sol30ViewSchema(page, owner)
	action := map[string]any{"id": "references", "type": "text", "props": map[string]any{"text": "collect evidence"}}
	next["blocks"] = append(next["blocks"].([]any), action)
	layout := sol30Object(t, next["layout"])
	layout["areas"] = append(layout["areas"].([]any), map[string]any{"block": "references"})
	nextRaw := sol30JSON(t, next)
	nextHash := fmt.Sprintf("%x", sha256.Sum256([]byte(nextRaw)))
	patch := sol30JSON(t, map[string]any{
		"mode": "patch", "sessionId": owner, "pageId": page, "reason": "Add references", "baseVersion": 1,
		"patch": map[string]any{"ops": []any{map[string]any{"op": "add_block", "after": "summary", "block": action}}},
	})

	sol30ViewCurrent(t, f, page, owner, "active", 1, first)
	f.sql.ExpectExec("UPDATE view_pages SET schema_json=").WithArgs(nextRaw, 2, "Quote checklist", sqlmock.AnyArg(), page, owner).
		WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectExec("INSERT INTO view_versions").WithArgs(page, 2, nextRaw, "agent", sqlmock.AnyArg(),
		1, "Add references", nextHash).WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectCommit()
	patched := sol30Object(t, sol30Request(t, f.m, "POST", "/api/actions/ui.set_view", patch, "", 200)["data"])
	if patched["version"] != float64(2) || patched["schemaHash"] != nextHash {
		t.Fatalf("patch did not preserve retained layout or write new schema: %v", patched)
	}

	sol30ViewCurrent(t, f, page, owner, "active", 2, next)
	f.sql.ExpectQuery("SELECT schema_json FROM view_versions").WithArgs(page, 1).
		WillReturnRows(sqlmock.NewRows([]string{"schema_json"}).AddRow(initial))
	f.sql.ExpectCommit()
	replayed := sol30Object(t, sol30Request(t, f.m, "POST", "/api/actions/ui.set_view", patch, "", 200)["data"])
	if replayed["idempotent"] != true || replayed["version"] != float64(2) {
		t.Fatalf("structural patch retry appended the same block: %v", replayed)
	}
	var versions []int
	for _, ev := range f.events.entries {
		if ev.typ == eventlog.TypeViewUpdated {
			versions = append(versions, sol30Object(t, ev.data)["version"].(int))
		}
	}
	if !reflect.DeepEqual(versions, []int{1, 2}) {
		t.Fatalf("view updates published for wrong revisions: %v", versions)
	}
}

func TestUnitSol30ViewRollbackWritesNewRevisionFromHistory(t *testing.T) {
	f := unitLoop(t)
	const page, owner = "view-restore", "owner"
	old := sol30ViewSchema(page, owner)
	now := sol30ViewSchema(page, owner)
	now["title"] = "New checklist"
	rawOld := sol30JSON(t, old)
	oldHash := fmt.Sprintf("%x", sha256.Sum256([]byte(rawOld)))

	sol30ViewCurrent(t, f, page, owner, "active", 2, now)
	f.sql.ExpectQuery("SELECT schema_json FROM view_versions").WithArgs(page, 1).
		WillReturnRows(sqlmock.NewRows([]string{"schema_json"}).AddRow(rawOld))
	f.sql.ExpectExec("UPDATE view_pages SET schema_json=").WithArgs(rawOld, 3, "Quote checklist",
		sqlmock.AnyArg(), page, owner).WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectExec("INSERT INTO view_versions").WithArgs(page, 3, rawOld, "user", sqlmock.AnyArg(), 2, "Restore original", oldHash).
		WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectCommit()
	args := sol30JSON(t, map[string]any{
		"pageId": page, "sessionId": owner, "targetVersion": 1, "baseVersion": 2, "reason": "Restore original", "createdBy": "user",
	})
	payload := sol30Request(t, f.m, "POST", "/api/actions/ui.view.rollback", args, "", 200)
	result := sol30Object(t, payload["data"])
	if result["schemaHash"] != oldHash || result["version"] != float64(3) {
		t.Fatalf("rollback overwrote existing history: %v", payload)
	}
	if len(f.events.entries) != 2 || f.events.entries[0].typ != eventlog.TypeViewUpdated {
		t.Fatalf("rollback audit and update = %v", f.events.entries)
	}
	update := sol30Object(t, f.events.entries[0].data)
	if update["mode"] != "rollback" || update["baseVersion"] != 2 || update["hash"] != oldHash {
		t.Fatalf("rollback update = %v", update)
	}

	sol30ViewCurrent(t, f, page, owner, "active", 2, now)
	f.sql.ExpectQuery("SELECT schema_json FROM view_versions").WithArgs(page, 99).WillReturnError(sql.ErrNoRows)
	f.sql.ExpectRollback()
	notFound := sol30JSON(t, map[string]any{"pageId": page, "sessionId": owner, "targetVersion": 99,
		"baseVersion": 2, "reason": "Restore missing"})
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/actions/ui.view.rollback", notFound, "", 404), "VIEW_NOT_FOUND")
	if len(f.events.entries) != 2 {
		t.Fatalf("missing rollback target emitted an update: %v", f.events.entries)
	}
}

func TestUnitSol30ViewDeleteChecksScopeAndVersionBeforeWriting(t *testing.T) {
	const page = "view-archivable"
	for _, tc := range []struct {
		label, owner, caller, state, code string
		base, status                      int
	}{
		{"foreign owner", "owner", "outside", "active", "VIEW_CROSS_SESSION_DENIED", 2, 403},
		{"obsolete version", "owner", "owner", "active", "VIEW_BASE_CONFLICT", 1, 409},
		{"already deleted", "owner", "owner", "deleted", "VIEW_DELETED", 2, 410},
		{"missing page", "", "owner", "", "VIEW_NOT_FOUND", 2, 404},
		{"current owner can delete", "owner", "owner", "active", "", 2, 200},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := unitLoop(t)
			f.sql.ExpectBegin()
			query := f.sql.ExpectQuery("SELECT session_id,current_version,status FROM view_pages").WithArgs(page)
			if tc.owner == "" {
				query.WillReturnError(sql.ErrNoRows)
			} else {
				query.WillReturnRows(sqlmock.NewRows([]string{"session_id", "current_version", "status"}).AddRow(tc.owner, 2, tc.state))
			}
			if tc.code == "" {
				f.sql.ExpectExec("UPDATE view_pages SET status='deleted'").WithArgs(sqlmock.AnyArg(), page).
					WillReturnResult(sqlmock.NewResult(1, 1))
				f.sql.ExpectCommit()
			} else {
				f.sql.ExpectRollback()
			}

			args := sol30JSON(t, map[string]any{"sessionId": tc.caller, "pageId": page, "baseVersion": tc.base, "reason": "obsolete"})
			response := sol30Request(t, f.m, "POST", "/api/actions/ui.delete_view", args, "", tc.status)
			if tc.code != "" {
				sol30ErrorCode(t, response, tc.code)
				if len(f.events.entries) != 0 {
					t.Fatalf("rejected deletion emitted events: %v", f.events.entries)
				}
				return
			}
			result := sol30Object(t, response["data"])
			if result["deleted"] != true || result["pageId"] != page ||
				!reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeViewUpdated, eventlog.TypeActionExecuted}) {
				t.Fatalf("deleted view not reflected in events or response: %v, %v", response, f.events.kinds())
			}
			update := sol30Object(t, f.events.entries[0].data)
			if update["version"] != 2 || update["deleted"] != true || update["reason"] != "obsolete" {
				t.Fatalf("view deletion update = %v", update)
			}
		})
	}
}

func TestUnitSol30ViewHTTPVersionsAndReadIsolation(t *testing.T) {
	f := unitLoop(t)
	const page, owner = "view-audit", "owner"
	schema := sol30ViewSchema(page, owner)
	const path = "/api/views/" + page

	sol30ViewRow(t, f, page, owner, "active", 3, schema)
	payload := sol30Request(t, f.m, "GET", path+"?sessionId=owner", "", "", 200)
	view := sol30Object(t, payload["view"])
	if payload["id"] != page || payload["version"] != float64(3) || view["sessionId"] != owner ||
		!reflect.DeepEqual(view["schema"], payload["schema"]) || len(f.events.entries) != 1 ||
		f.events.entries[0].typ != eventlog.TypeViewRender {
		t.Fatalf("view projection or render event lost: %v, %v", payload, f.events.entries)
	}
	sol30ViewRow(t, f, page, owner, "active", 3, schema)
	sol30ErrorCode(t, sol30Request(t, f.m, "GET", path+"/versions?sessionId=foreign", "", "", 403), "VIEW_CROSS_SESSION_DENIED")
	sol30ViewRow(t, f, page, owner, "deleted", 3, schema)
	sol30ErrorCode(t, sol30Request(t, f.m, "GET", path+"?sessionId=owner", "", "", 410), "VIEW_DELETED")

	sol30ViewRow(t, f, page, owner, "active", 3, schema)
	f.sql.ExpectQuery("SELECT version,created_by,created_at,base_version,reason,schema_hash").WithArgs(page).
		WillReturnRows(sqlmock.NewRows([]string{"version", "created_by", "created_at", "base_version", "reason", "hash"}).
			AddRow(3, "user", 19, 2, "Review", "new").AddRow(2, "agent", 10, 1, "Initial", "old")).
		RowsWillBeClosed()
	versions := sol30Request(t, f.m, "GET", path+"/versions?sessionId=owner", "", "", 200)
	list := versions["versions"].([]any)
	if versions["total"] != float64(2) || sol30Object(t, list[0])["baseVersion"] != float64(2) ||
		sol30Object(t, list[1])["hash"] != "old" {
		t.Fatalf("history missing version metadata: %v", versions)
	}

	sol30ViewRow(t, f, page, owner, "active", 3, schema)
	f.sql.ExpectQuery("SELECT schema_json,created_at,created_by,reason,base_version").WithArgs(page, 2).
		WillReturnRows(sqlmock.NewRows([]string{"schema_json", "created_at", "created_by", "reason", "base_version"}).
			AddRow(sol30JSON(t, schema), 10, "agent", "Initial", 1))
	revision := sol30Request(t, f.m, "GET", path+"/versions/2?sessionId=owner", "", "", 200)
	if revision["version"] != float64(2) || revision["createdBy"] != "agent" ||
		revision["baseVersion"] != float64(1) || sol30Object(t, revision["schema"])["id"] != page {
		t.Fatalf("previous revision lost schema or provenance: %v", revision)
	}

	sol30ViewRow(t, f, page, owner, "active", 3, schema)
	f.sql.ExpectQuery("SELECT schema_json,created_at,created_by,reason,base_version").WithArgs(page, 99).
		WillReturnError(sql.ErrNoRows)
	sol30ErrorCode(t, sol30Request(t, f.m, "GET", path+"/versions/99?sessionId=owner", "", "", 404), "VIEW_NOT_FOUND")
}

func TestUnitSol30ViewListScopesOutputAndDiscardsMalformedRows(t *testing.T) {
	f := unitLoop(t)
	query := "SELECT id,title,current_version,status,created_at,updated_at FROM view_pages WHERE session_id="
	rows := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"id", "title", "version", "status", "created_at", "updated_at"})
	}
	f.sql.ExpectQuery(query).WithArgs("owner").
		WillReturnRows(rows().AddRow("view-summary", "Summary", 2, "active", 1, 10)).
		RowsWillBeClosed()
	payload := sol30Request(t, f.m, "GET", "/api/views?sessionId=%20owner%20", "", "", 200)
	pages := payload["views"].([]any)
	if payload["total"] != float64(1) || len(pages) != 1 || sol30Object(t, pages[0])["id"] != "view-summary" ||
		!reflect.DeepEqual(payload["pages"], pages) || !reflect.DeepEqual(payload["items"], pages) {
		t.Fatalf("view list aliases or rows = %v", payload)
	}

	for _, tc := range []struct {
		name string
		rows *sqlmock.Rows
	}{
		{"malformed version", rows().AddRow("bad", "Bad", "wrong", "active", 1, 10)},
		{"stream interrupted", rows().AddRow("good", "Good", 1, "active", 1, 1).RowError(0, errors.New("stream offline"))},
		{"query failed", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expect := f.sql.ExpectQuery(query).WithArgs("owner")
			if tc.rows != nil {
				expect.WillReturnRows(tc.rows).RowsWillBeClosed()
			} else {
				expect.WillReturnError(errors.New("view listing unavailable"))
			}
			data := sol30Request(t, f.m, "GET", "/api/views?sessionId=owner", "", "", 500)
			if data["code"] != "internal" || data["views"] != nil {
				t.Fatalf("failed view listing emitted partial data: %v", data)
			}
		})
	}
}

func sol30ViewRenderBoundary(f loopFixture, page, owner string, version, seq int, currentVersion bool, updates int) {
	f.sql.ExpectQuery("SELECT COALESCE").WillReturnRows(sqlmock.NewRows([]string{"as_of"}).AddRow(seq))
	f.sql.ExpectQuery(`SELECT EXISTS.*COUNT\(\*\) FILTER`).
		WithArgs(page, version, owner, owner, seq, eventlog.TypeViewRender, eventlog.TypeViewBindingFailed,
			eventlog.TypeViewBindingDenied, eventlog.TypeViewRendererError, eventlog.TypeActionExecuted).
		WillReturnRows(sqlmock.NewRows([]string{"current_version", "updates"}).AddRow(currentVersion, updates))
}

func TestUnitSol30ViewRenderRetriesAtNewWatermark(t *testing.T) {
	const page, owner = "view-render-checklist", "owner"
	for _, stable := range []bool{true, false} {
		name := "newer snapshot stable"
		if !stable {
			name = "both snapshots changed"
		}
		t.Run(name, func(t *testing.T) {
			f := unitLoop(t)
			older := map[string]any{"blocks": []any{map[string]any{"id": "previous", "type": "text"}}}
			newer := map[string]any{"blocks": []any{
				map[string]any{"id": "active", "type": "table", "data": map[string]any{
					"action": "task.list", "args": map[string]any{"sessionId": "$session", "status": []any{"running"}},
					"fields": []any{"id", "title"}, "select": "items",
				}},
				map[string]any{"id": "others", "type": "table", "data": map[string]any{
					"action": "task.get", "args": map[string]any{"taskId": "private-task"},
				}},
			}}
			taskPort := &sol30Tasks{rows: []coreTask.Task{
				{ID: "active-task", Title: "Gather quote", SessionID: "owner", Status: "running"},
				{ID: "queued-task", Title: "Review", SessionID: "owner", Status: "pending"},
				{ID: "private-task", Title: "Private", SessionID: "other", Status: "running"},
			}}
			f.m.taskSvc = taskPort
			sol30ViewRow(t, f, page, owner, "active", 1, older)
			sol30ViewRenderBoundary(f, page, owner, 1, 7, false, 0)
			sol30ViewRow(t, f, page, owner, "active", 2, newer)
			updates := 0
			if !stable {
				updates = 1
			}
			sol30ViewRenderBoundary(f, page, owner, 2, 10, true, updates)

			path := "/api/views/" + page + "/render-state?sessionId=owner"
			if !stable {
				sol30ErrorCode(t, sol30Request(t, f.m, "GET", path, "", "", 409), "VIEW_RENDER_CHANGED")
				return
			}
			payload := sol30Request(t, f.m, "GET", path, "", "", 200)
			bindings := payload["bindings"].([]any)
			active, denied := sol30Object(t, bindings[0]), sol30Object(t, bindings[1])
			if payload["asOfSeq"] != float64(10) || payload["version"] != float64(2) || active["blockId"] != "active" ||
				active["status"] != "ready" ||
				!reflect.DeepEqual(active["data"], []any{map[string]any{"id": "active-task", "title": "Gather quote"}}) ||
				denied["status"] != "denied" || denied["data"] != nil ||
				!reflect.DeepEqual(taskPort.listScopes, []string{owner}) {
				t.Fatalf("render snapshot did not enforce filters, field selection, and owner scope: %v", payload)
			}
			if got := f.events.kinds(); !reflect.DeepEqual(got, []string{eventlog.TypeViewBindingDenied}) {
				t.Fatalf("expected denied binding event, got %v", got)
			}
			audit := sol30Object(t, f.events.entries[0].data)
			if audit["pageId"] != page || audit["sessionId"] != owner || audit["blockId"] != "others" {
				t.Fatalf("scope audit = %v", audit)
			}
		})
	}
}

func TestUnitSol30ViewMemoryBindingLimitsSearchToPageOwnerTasks(t *testing.T) {
	f := unitLoop(t)
	f.m.taskSvc = &sol30Tasks{rows: []coreTask.Task{
		{ID: "public-task", SessionID: "owner"},
		{ID: "private-task", SessionID: "outsider"},
	}}
	memory := &sol30MemoryPort{items: []corememory.Item{{ID: "mem-1", Scope: "task:public-task", Content: "agreed price"}}}
	f.m.memory = memory
	block := map[string]any{"id": "notes", "type": "table", "data": map[string]any{
		"action": "memory.search",
		"args":   map[string]any{"sessionId": "$session", "q": "price", "limit": 7},
		"select": "items", "fields": []any{"scope", "content"},
	}}
	data := f.m.resolveViewBinding(t.Context(), "owner", "view-notes", block)
	if data["status"] != "ready" ||
		!reflect.DeepEqual(data["data"], []any{map[string]any{"scope": "task:public-task", "content": "agreed price"}}) ||
		!reflect.DeepEqual(memory.search.Scopes, []string{corememory.ScopeGlobal, "task:public-task"}) ||
		memory.search.Query != "price" || memory.search.Limit != 7 {
		t.Fatalf("memory binding merged foreign scope or lost projection: %+v, data=%v", memory.search, data)
	}
	if len(f.events.entries) != 0 {
		t.Fatalf("successful binding emitted failure audit: %v", f.events.entries)
	}

	f.m.taskSvc = &sol30Tasks{err: errors.New("private storage details")}
	data = f.m.resolveViewBinding(t.Context(), "owner", "view-notes", block)
	if data["status"] != "failed" || data["message"] != "数据暂时不可用" || data["data"] != nil ||
		!reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeViewBindingFailed}) {
		t.Fatalf("failed scoped search leaked details or data: %v, events=%v", data, f.events.entries)
	}
}

func TestUnitSol30ViewWorkflowBindingUsesOwnedWorkflowAndProjection(t *testing.T) {
	f := unitLoop(t)
	port := &sol30WorkflowControls{known: coreTask.Workflow{ID: "wf", SessionID: "owner", Status: "running", Title: "Evidence review"}}
	f.m.taskSvc = port
	row := map[string]any{"action": "workflow.get", "args": map[string]any{"workflowId": "wf"},
		"fields": []any{"title", "status"}}
	result, err := f.m.viewData(t.Context(), "owner", "view-flow", row)
	if err != nil || !reflect.DeepEqual(result, map[string]any{"title": "Evidence review", "status": "running"}) {
		t.Fatalf("workflow binding result = %v (%v)", result, err)
	}
	if data, err := f.m.viewData(t.Context(), "foreign", "view-elsewhere", row); data != nil {
		t.Fatalf("workflow escaped session ownership: %v (%v)", data, err)
	} else if ve := new(viewValidationError); !errors.As(err, &ve) || ve.Code != "VIEW_CROSS_SESSION_DENIED" {
		t.Fatalf("foreign workflow error = %v", err)
	}
	list := map[string]any{"action": "workflow.list", "args": map[string]any{"sessionId": "$session"}, "select": "items[0].id"}
	data, err := f.m.viewData(t.Context(), "owner", "view-flow", list)
	if err != nil || data != "wf" || !reflect.DeepEqual(port.calls, []string{"get:wf", "get:wf", "list:owner"}) {
		t.Fatalf("workflow listing ignored owning session: %v (%v), calls=%v", data, err, port.calls)
	}
}

func TestUnitSol30ViewSaveRejectsConflictsAndAbortsFailedRevision(t *testing.T) {
	const page, owner = "view-revision-check", "owner"
	schema := sol30ViewSchema(page, owner)
	f := unitLoop(t)
	replace := func(base any, title string) string {
		t.Helper()
		next := sol30ViewSchema(page, owner)
		next["title"] = title
		return sol30JSON(t, map[string]any{"pageId": page, "sessionId": owner, "reason": "Update title",
			"baseVersion": base, "mode": "replace", "schema": next})
	}
	path := "/api/actions/ui.set_view"
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", path, replace(2.5, "Update"), "", 400), "VIEW_SCHEMA_INVALID")
	sol30ViewCurrent(t, f, page, owner, "active", 3, schema)
	f.sql.ExpectRollback()
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", path, replace(1, "Stale title"), "", 409), "VIEW_BASE_CONFLICT")

	sol30ViewCurrent(t, f, page, owner, "active", 3, schema)
	next := sol30ViewSchema(page, owner)
	next["title"] = "Update failed"
	raw := sol30JSON(t, next)
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
	f.sql.ExpectExec("UPDATE view_pages SET schema_json=").WithArgs(raw, 4, "Update failed", sqlmock.AnyArg(), page, owner).
		WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectExec("INSERT INTO view_versions").WithArgs(page, 4, raw, "agent", sqlmock.AnyArg(),
		3, "Update title", hash).WillReturnError(errors.New("version history offline"))
	f.sql.ExpectRollback()
	out := sol30Request(t, f.m, "POST", path, replace(3, "Update failed"), "", 500)
	sol30ErrorCode(t, out, "ACTION_INTERNAL")
	if len(f.events.entries) != 0 {
		t.Fatalf("invalid or rolled-back saves were published: %v", f.events.entries)
	}

	sol30ViewRow(t, f, page, owner, "active", 3, schema)
	result := sol30Request(t, f.m, "POST", "/api/actions/ui.get_view",
		`{"sessionId":"owner","pageId":"view-revision-check"}`, "", 200)
	data := sol30Object(t, result["data"])
	if data["version"] != float64(3) || sol30Object(t, data["schema"])["title"] != "Quote checklist" {
		t.Fatalf("failed update exposed a revision that has not committed: %v", result)
	}
}

func TestUnitSol30ViewRenderFailsClosedOnUnreadableWatermark(t *testing.T) {
	const page, owner = "view-unstable", "owner"
	for _, tc := range []struct{ label, query string }{
		{"watermark capture failed", "SELECT COALESCE"},
		{"snapshot verification failed", "SELECT EXISTS"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := unitLoop(t)
			sol30ViewRow(t, f, page, owner, "active", 1, sol30ViewSchema(page, owner))
			if tc.query == "SELECT EXISTS" {
				f.sql.ExpectQuery("SELECT COALESCE").WillReturnRows(sqlmock.NewRows([]string{"as_of"}).AddRow(7))
			}
			f.sql.ExpectQuery(tc.query).WillReturnError(errors.New("snapshot storage unavailable"))
			response := sol30Request(t, f.m, "GET", "/api/views/"+page+"/render-state?sessionId="+owner, "", "", 500)
			if response["ok"] != false || response["code"] != "internal" || response["bindings"] != nil || response["asOfSeq"] != nil {
				t.Fatalf("unstable render leaked unverified snapshot data: %v", response)
			}
		})
	}
}
