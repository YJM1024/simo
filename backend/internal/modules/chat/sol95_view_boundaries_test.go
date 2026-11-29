package chat

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestUnitSol95ViewValidationRejectsUnrenderablePageBeforeWriting(t *testing.T) {
	const page, owner = "view-boundaries", "owner"
	const invalid = "VIEW_SCHEMA_INVALID"
	const limit = "VIEW_LIMIT_EXCEEDED"
	type edit func(schema, layout, block map[string]any)
	pageBlocks := func(kind string, count int) edit {
		return func(schema, layout, _ map[string]any) {
			delete(layout, "areas")
			blocks := make([]any, 0, count)
			for i := range count {
				blocks = append(blocks, map[string]any{"id": fmt.Sprintf("block-%d", i), "type": kind})
			}
			schema["blocks"] = blocks
		}
	}
	for _, tc := range []struct {
		name, code, message string
		edit                edit
	}{
		{"serialized bytes", limit, "256KB", func(s, _, _ map[string]any) { s["title"] = strings.Repeat("备", 90_000) }},
		{"unsupported version", "VIEW_SCHEMA_VERSION_UNSUPPORTED", "schemaVersion", func(s, _, _ map[string]any) { s["schemaVersion"] = 2 }},
		{"unknown top-level field", "VIEW_UNKNOWN_FIELD", "color", func(s, _, _ map[string]any) { s["color"] = "blue" }},
		{"title rune count", invalid, "title", func(s, _, _ map[string]any) { s["title"] = strings.Repeat("价", 81) }},
		{"metadata wrong shape", invalid, "meta", func(s, _, _ map[string]any) { s["meta"] = []any{} }},
		{"unsupported creator", invalid, "createdBy", func(s, _, _ map[string]any) { s["meta"] = map[string]any{"createdBy": "import"} }},
		{"missing blocks", invalid, "blocks", func(s, _, _ map[string]any) { s["blocks"] = []any{} }},
		{"too many blocks", limit, "200", pageBlocks("text", 201)},
		{"layout wrong shape", invalid, "layout", func(s, _, _ map[string]any) { s["layout"] = []any{} }},
		{"unsupported layout", invalid, "layout.kind", func(_, l, _ map[string]any) { l["kind"] = "freeform" }},
		{"column budget", limit, "grid.columns", func(_, l, _ map[string]any) { l["columns"] = 13 }},
		{"block wrong shape", invalid, "block", func(s, _, _ map[string]any) { s["blocks"] = []any{"summary"} }},
		{"unregistered block", "VIEW_UNKNOWN_BLOCK", "legend", func(_, _, b map[string]any) { b["type"] = "legend" }},
		{"duplicate block id", invalid, "block.id", func(s, _, b map[string]any) { s["blocks"] = []any{b, b} }},
		{"unknown block property", "VIEW_UNKNOWN_FIELD", "audience", func(_, _, b map[string]any) { b["audience"] = "team" }},
		{"props wrong shape", invalid, "props", func(_, _, b map[string]any) { b["props"] = []any{} }},
		{"data wrong shape", invalid, "data", func(_, _, b map[string]any) { b["data"] = []any{} }},
		{"actions wrong shape", invalid, "actions", func(_, _, b map[string]any) { b["actions"] = map[string]any{} }},
		{"layout areas wrong shape", invalid, "layout.areas", func(_, l, _ map[string]any) { l["areas"] = map[string]any{} }},
		{"too many layout areas", limit, "layout.areas", func(_, l, _ map[string]any) { l["areas"] = make([]any, 201) }},
		{"area names unknown block", invalid, "layout.areas", func(_, l, _ map[string]any) { l["areas"] = []any{map[string]any{"block": "unplaced"}} }},
		{"area omits block", invalid, "layout.areas", func(_, l, _ map[string]any) { l["areas"] = []any{} }},
		{"area duplicates block", invalid, "layout.areas", func(_, l, _ map[string]any) {
			area := map[string]any{"block": "summary"}
			l["areas"] = []any{area, area}
		}},
		{"multiple ask blocks on page", limit, "1 个 ask", pageBlocks("ask", 2)},
		{"image needs text alternative", invalid, "替代文本", func(_, _, b map[string]any) {
			b["type"], b["props"] = "image", map[string]any{"src": "attachment:diagram"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			schema := sol30ViewSchema(page, owner)
			tc.edit(schema, sol30Object(t, schema["layout"]), sol30Object(t, schema["blocks"].([]any)[0]))
			f.sql.ExpectBegin()
			f.sql.ExpectQuery("SELECT session_id,status,schema_json,current_version FROM view_pages").WithArgs(page).WillReturnError(sql.ErrNoRows)
			f.sql.ExpectRollback()

			body := sol30JSON(t, map[string]any{"sessionId": owner, "schema": schema, "reason": "Prepare report"})
			out := sol30Request(t, f.m, "POST", "/api/actions/ui.set_view", body, "", 400)
			info := sol30ErrorCode(t, out, tc.code)
			if !strings.Contains(stringArg(info, "message"), tc.message) || len(f.events.entries) != 0 {
				t.Fatalf("validation = %v, events = %v", info, f.events.kinds())
			}
		})
	}
}

func TestUnitSol95ViewBindingValidationAndChatEquivalence(t *testing.T) {
	const page, owner = "view-billing", "owner"
	const invalid = "VIEW_SCHEMA_INVALID"
	const mismatch = "VIEW_EQUIVALENCE_MISMATCH"
	for _, tc := range []struct {
		name, code, message string
		edit                func(schema, block, binding, equivalence map[string]any)
	}{
		{"binding must be read only", "VIEW_BINDING_INVALID", "只读", func(_, _, d, _ map[string]any) { d["action"] = "task.cancel" }},
		{"binding args shape", "VIEW_BINDING_INVALID", "args", func(_, _, d, _ map[string]any) { d["args"] = []any{} }},
		{"refresh shape", "VIEW_BINDING_INVALID", "refresh", func(_, _, d, _ map[string]any) { d["refresh"] = []any{} }},
		{"empty refresh triggers", "VIEW_BINDING_INVALID", "非空事件列表", func(_, _, d, _ map[string]any) { d["refresh"] = map[string]any{"on": []any{}} }},
		{"unknown refresh trigger", "VIEW_BINDING_INVALID", "不支持的事件", func(_, _, d, _ map[string]any) { d["refresh"] = map[string]any{"on": []any{"view.print"}} }},
		{"zero refresh throttle", "VIEW_BINDING_INVALID", "maxEverySec", func(_, _, d, _ map[string]any) { d["refresh"] = map[string]any{"maxEverySec": 0} }},
		{"fractional refresh throttle", "VIEW_BINDING_INVALID", "maxEverySec", func(_, _, d, _ map[string]any) { d["refresh"] = map[string]any{"maxEverySec": 1.5} }},
		{"unsupported refresh option", "VIEW_UNKNOWN_FIELD", "until", func(_, _, d, _ map[string]any) { d["refresh"] = map[string]any{"until": 5} }},
		{"action shape", invalid, "action", func(_, b, _, _ map[string]any) { b["actions"] = []any{"task.cancel"} }},
		{"missing action id", invalid, "action.id", func(_, b, _, _ map[string]any) { b["actions"] = []any{map[string]any{"action": "task.cancel"}} }},
		{"unknown action", "VIEW_ACTION_UNKNOWN", "task.invoice", func(_, b, _, _ map[string]any) { b["actions"].([]any)[0].(map[string]any)["action"] = "task.invoice" }},
		{"invalid confirmation policy", invalid, "confirm", func(_, b, _, _ map[string]any) { b["actions"].([]any)[0].(map[string]any)["confirm"] = "automatic" }},
		{"cannot lower a destructive confirmation", "VIEW_ACTION_NOT_ALLOWED", "确认", func(_, b, _, _ map[string]any) {
			b["type"] = "action"
			b["actions"] = []any{map[string]any{"id": "delete", "action": "file.delete", "confirm": "none"}}
		}},
		{"chat prompt budget", "VIEW_LIMIT_EXCEEDED", "chatPrompt", func(_, _, _, e map[string]any) { e["chatPrompt"] = strings.Repeat("核", 501) }},
		{"chat prompt must be actionable without UI", "VIEW_EQUIVALENCE_MISSING", "UI", func(_, _, _, e map[string]any) { e["chatPrompt"] = "点击按钮" }},
		{"equivalent action must exist", "VIEW_ACTION_UNKNOWN", "task.invoice", func(_, _, _, e map[string]any) {
			e["actionSequence"] = []any{map[string]any{"action": "task.invoice"}}
		}},
		{"equivalent action must be bound", mismatch, "未绑定", func(_, _, _, e map[string]any) {
			e["actionSequence"] = []any{map[string]any{"action": "task.get"}}
		}},
		{"equivalence includes all bound actions", mismatch, "缺少绑定", func(_, _, _, e map[string]any) {
			e["actionSequence"] = []any{map[string]any{"action": "task.list"}}
		}},
		{"equivalent tasks and refresh are accepted", "", "", func(_, _, d, e map[string]any) {
			d["refresh"] = map[string]any{"on": []any{"view.open", "ws:task.updated"}, "maxEverySec": 10}
			e["actionSequence"] = []any{map[string]any{"action": "task.list"}, map[string]any{"action": "task.cancel"}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			schema := sol30ViewSchema(page, owner)
			block := sol30Object(t, schema["blocks"].([]any)[0])
			data := map[string]any{"action": "task.list", "args": map[string]any{"sessionId": "$session"}}
			equivalence := map[string]any{"chatPrompt": "Show open invoices and cancel the duplicate task"}
			block["type"], block["data"] = "table", data
			block["actions"] = []any{map[string]any{"id": "cancel", "action": "task.cancel", "confirm": "always"}}
			schema["equivalence"] = equivalence
			tc.edit(schema, block, data, equivalence)
			f.sql.ExpectBegin()
			f.sql.ExpectQuery("SELECT session_id,status,schema_json,current_version FROM view_pages").WithArgs(page).WillReturnError(sql.ErrNoRows)
			status := 400
			if tc.code == "" {
				status = 200
				f.sql.ExpectCommit()
			} else {
				f.sql.ExpectRollback()
			}
			body := sol30JSON(t, map[string]any{"sessionId": owner, "schema": schema, "reason": "Preview invoice tasks", "dryRun": true})
			out := sol30Request(t, f.m, "POST", "/api/actions/ui.set_view", body, "", status)
			if tc.code == "" {
				result := sol30Object(t, out["data"])
				if result["dryRun"] != true || result["version"] != float64(0) || result["pageId"] != page {
					t.Fatalf("validation preview = %v", result)
				}
			} else {
				info := sol30ErrorCode(t, out, tc.code)
				if !strings.Contains(stringArg(info, "message"), tc.message) {
					t.Fatalf("validation = %v, want %q", info, tc.message)
				}
			}
			for _, ev := range f.events.kinds() {
				if ev == "view.updated" {
					t.Fatalf("dry run published a revision: %v", f.events.kinds())
				}
			}
		})
	}
}

func TestUnitSol95ViewHistoryFailuresDoNotReturnPartialHistory(t *testing.T) {
	const page, owner = "view-invoice-review", "owner"
	const query = "SELECT version,created_by,created_at,base_version,reason,schema_hash"
	const path = "/api/views/" + page + "/versions?sessionId=" + owner
	rows := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"version", "created_by", "created_at", "base_version", "reason", "schema_hash"}).
			AddRow(3, "user", 1710, 2, "reviewed", "recent")
	}
	for _, tc := range []struct {
		name string
		rows *sqlmock.Rows
	}{
		{"query failed", nil},
		{"one corrupt revision", rows().AddRow("non-numeric", "agent", 1500, 1, "import", "invalid")},
		{"cursor failed after a valid revision", rows().AddRow(2, "agent", 1500, 1, "import", "previous").RowError(1, errors.New("history interrupted"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			sol30ViewRow(t, f, page, owner, "active", 3, sol30ViewSchema(page, owner))
			expect := f.sql.ExpectQuery(query).WithArgs(page)
			if tc.rows == nil {
				expect.WillReturnError(errors.New("storage offline"))
			} else {
				expect.WillReturnRows(tc.rows).RowsWillBeClosed()
			}
			out := sol30Request(t, f.m, "GET", path, "", "", 500)
			if out["ok"] != false || out["code"] != "internal" || out["versions"] != nil || out["total"] != nil || len(f.events.entries) != 0 {
				t.Fatalf("history failure exposed partial results or render audit: %v, %v", out, f.events.kinds())
			}
		})
	}
}

func TestUnitSol95ViewReadBoundariesNeverReturnUntypedStoredData(t *testing.T) {
	const page, owner = "view-review-paths", "owner"
	const path = "/api/views/" + page
	const query = "SELECT schema_json,session_id,status,title,current_version,updated_at"
	failure := errors.New("read source unavailable")
	current := func(body string) *sqlmock.Rows {
		return sqlmock.NewRows([]string{"schema_json", "session_id", "status", "title", "current_version", "updated_at"}).
			AddRow(body, owner, "active", "Review", 3, 8)
	}
	for _, tc := range []struct {
		label      string
		queryError error
		schema     string
		code       string
		status     int
	}{
		{"missing page", sql.ErrNoRows, "", "VIEW_NOT_FOUND", 404},
		{"storage failed", failure, "", "", 500},
		{"unreadable stored page", nil, `{"id":`, "", 500},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := unitLoop(t)
			lookup := f.sql.ExpectQuery(query).WithArgs(page)
			if tc.queryError != nil {
				lookup.WillReturnError(tc.queryError)
			} else {
				lookup.WillReturnRows(current(tc.schema))
			}
			out := sol30Request(t, f.m, "GET", path+"?sessionId=owner", "", "", tc.status)
			if tc.code != "" {
				sol30ErrorCode(t, out, tc.code)
			} else if out["code"] != "internal" || out["error"] != "视图操作失败" {
				t.Fatalf("error failed to explain unavailable view: %v", out)
			}
			if out["schema"] != nil || out["view"] != nil || len(f.events.entries) != 0 {
				t.Fatalf("failed page published a schema or render event: %v, %v", out, f.events.kinds())
			}
		})
	}
	f := unitLoop(t)
	schema := sol30ViewSchema(page, owner)
	for _, route := range []string{"/versions/2", "/render-state"} {
		sol30ViewRow(t, f, page, owner, "active", 3, schema)
		sol30ErrorCode(t, sol30Request(t, f.m, "GET", path+route+"?sessionId=other", "", "", 403), "VIEW_CROSS_SESSION_DENIED")
	}
	sol30ViewRow(t, f, page, owner, "active", 3, schema)
	f.sql.ExpectQuery("SELECT schema_json,created_at,created_by,reason,base_version").WithArgs(page, 2).
		WillReturnRows(sqlmock.NewRows([]string{"schema_json", "created_at", "created_by", "reason", "base_version"}).
			AddRow(`{"title":`, 8, "owner", "immutable", 1))
	corrupt := sol30Request(t, f.m, "GET", path+"/versions/2?sessionId=owner", "", "", 500)
	if corrupt["error"] != "无法读取版本内容" || corrupt["schema"] != nil {
		t.Fatalf("history unpacking error leaked stored schema: %v", corrupt)
	}

	sol30ViewRow(t, f, page, owner, "active", 3, schema)
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/actions/ui.get_view",
		`{"sessionId":"other","pageId":"view-review-paths"}`, "", 403), "VIEW_CROSS_SESSION_DENIED")
	f.sql.ExpectQuery(query).WithArgs(page).WillReturnError(sql.ErrNoRows)
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/actions/ui.get_view",
		`{"sessionId":"owner","pageId":"view-review-paths"}`, "", 404), "VIEW_NOT_FOUND")
	if len(f.events.entries) != 0 {
		t.Fatalf("unavailable or denied views received successful render events: %v", f.events.kinds())
	}
}

func TestUnitSol95ViewSaveDoesNotOverwriteCurrentPageOnUnavailableHistory(t *testing.T) {
	const page, owner = "view-review", "owner"
	const previousQuery = "SELECT schema_json FROM view_versions"
	type requestSetup func(*testing.T, loopFixture, map[string]any)
	rollbackTarget := func(raw string, problem error) requestSetup {
		return func(_ *testing.T, f loopFixture, _ map[string]any) {
			q := f.sql.ExpectQuery(previousQuery).WithArgs(page, 2)
			if problem != nil {
				q.WillReturnError(problem)
			} else {
				q.WillReturnRows(sqlmock.NewRows([]string{"schema_json"}).AddRow(raw))
			}
		}
	}
	for _, tc := range []struct {
		label, mode, currentOwner, state, code string
		version, status                        int
		setup                                  requestSetup
	}{
		{"replace missing page", "replace", owner, "", "VIEW_NOT_FOUND", 0, 404, nil},
		{"replace another session", "replace", "foreign", "active", "VIEW_CROSS_SESSION_DENIED", 3, 403, nil},
		{"replace deleted page", "replace", owner, "deleted", "VIEW_DELETED", 3, 410, nil},
		{"create changed page with occupied ID", "create", owner, "active", "VIEW_BASE_CONFLICT", 3, 409, nil},
		{"rollback invalid target", "rollback", owner, "active", "VIEW_SCHEMA_INVALID", 3, 400,
			func(_ *testing.T, _ loopFixture, args map[string]any) { args["targetVersion"] = 0 }},
		{"rollback storage unavailable", "rollback", owner, "active", "ACTION_INTERNAL", 3, 500, rollbackTarget("", errors.New("version store unavailable"))},
		{"rollback damaged revision", "rollback", owner, "active", "ACTION_INTERNAL", 3, 500, rollbackTarget(`{"title":`, nil)},
		{"patch more than one revision behind", "patch", owner, "active", "VIEW_BASE_CONFLICT", 3, 409,
			func(_ *testing.T, _ loopFixture, args map[string]any) { args["baseVersion"] = 1 }},
		{"patch original revision unreadable", "patch", owner, "active", "ACTION_INTERNAL", 3, 500,
			func(_ *testing.T, f loopFixture, args map[string]any) {
				args["baseVersion"] = 2
				f.sql.ExpectQuery(previousQuery).WithArgs(page, 2).WillReturnError(errors.New("version store unavailable"))
			}},
		{"patch unsupported edit", "patch", owner, "active", "VIEW_SCHEMA_INVALID", 3, 400,
			func(_ *testing.T, _ loopFixture, args map[string]any) {
				args["patch"] = map[string]any{"ops": []any{map[string]any{"op": "remove_block", "blockId": "missing"}}}
			}},
		{"update write failed", "replace", owner, "active", "ACTION_INTERNAL", 3, 500,
			func(t *testing.T, f loopFixture, args map[string]any) {
				f.sql.ExpectExec("UPDATE view_pages SET schema_json=").WithArgs(sol30JSON(t, args["schema"]), 4, "Review complete", sqlmock.AnyArg(), page, owner).
					WillReturnError(errors.New("current revision unavailable"))
			}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := unitLoop(t)
			schema := sol30ViewSchema(page, owner)
			if tc.state == "" {
				f.sql.ExpectBegin()
				f.sql.ExpectQuery("SELECT session_id,status,schema_json,current_version").WithArgs(page).WillReturnError(sql.ErrNoRows)
			} else {
				sol30ViewCurrent(t, f, page, tc.currentOwner, tc.state, tc.version, schema)
			}
			next := sol30ViewSchema(page, owner)
			next["title"] = "Review complete"
			args := map[string]any{"sessionId": owner, "mode": tc.mode, "schema": next, "reason": "update summary", "pageId": page, "targetVersion": 2}
			if tc.setup != nil {
				tc.setup(t, f, args)
			}
			f.sql.ExpectRollback()
			out := sol30Request(t, f.m, "POST", "/api/actions/ui.set_view", sol30JSON(t, args), "", tc.status)
			sol30ErrorCode(t, out, tc.code)
			if out["data"] != nil || len(f.events.entries) != 0 {
				t.Fatalf("unsuccessful view mutation was reported as committed: %v, events=%v", out, f.events.kinds())
			}
		})
	}
}

func TestUnitSol95ViewCreatePreviewAllocatesValidIDAndWarnsOnDenseLayout(t *testing.T) {
	f := unitLoop(t)
	schema := sol30ViewSchema("", "owner")
	schema["layout"] = map[string]any{"kind": "rows"}
	var blocks []any
	for i := range 51 {
		blocks = append(blocks, map[string]any{"id": fmt.Sprintf("line-%02d", i), "type": "text", "props": map[string]any{"text": "Review summary"}})
	}
	schema["blocks"] = blocks
	id := &sol30GeneratedID{prefix: "view-"}
	f.sql.ExpectBegin()
	f.sql.ExpectQuery("SELECT session_id,status,schema_json,current_version").WithArgs(id).WillReturnError(sql.ErrNoRows)
	f.sql.ExpectCommit()
	body := sol30JSON(t, map[string]any{"sessionId": "owner", "schema": schema, "reason": "view planning", "dryRun": true})
	out := sol30Object(t, sol30Request(t, f.m, "POST", "/api/actions/ui.set_view", body, "", 200)["data"])
	warnings := out["warnings"].([]any)
	if !viewIDPattern.MatchString(id.id) || out["pageId"] != id.id || out["version"] != float64(0) ||
		out["dryRun"] != true || len(warnings) != 1 || warnings[0] != "块数较多，建议拆分页面" {
		t.Fatalf("preview did not return an allocated page and layout warning: %v", out)
	}
}

func TestUnitSol95ViewPatchRejectsMissingNeighborsAndUnknownTargets(t *testing.T) {
	const page, owner = "view-patch", "owner"
	for _, tc := range []struct {
		name, message string
		op            map[string]any
	}{
		{"replacement missing blocks", "replace_blocks.blocks", map[string]any{"op": "replace_blocks", "blocks": "summary"}},
		{"properties target missing", "patch 目标块不存在", map[string]any{"op": "set_block_props", "blockId": "missing", "props": map[string]any{"text": "Final"}}},
		{"actions target missing", "patch 目标块不存在", map[string]any{"op": "set_block_actions", "blockId": "missing", "actions": []any{}}},
		{"add wrong block shape", "add_block.block", map[string]any{"op": "add_block", "block": "summary"}},
		{"add after unknown neighbor", "patch 前置块不存在", map[string]any{"op": "add_block", "after": "unavailable", "block": map[string]any{"id": "next", "type": "text"}}},
		{"unsupported operation", "不支持的 patch op", map[string]any{"op": "reorder_blocks"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			schema := sol30ViewSchema(page, owner)
			sol30ViewCurrent(t, f, page, owner, "active", 1, schema)
			f.sql.ExpectRollback()
			body := sol30JSON(t, map[string]any{"sessionId": owner, "pageId": page, "mode": "patch", "reason": "Edit summary", "baseVersion": 1,
				"patch": map[string]any{"ops": []any{tc.op}}})
			out := sol30Request(t, f.m, "POST", "/api/actions/ui.set_view", body, "", 400)
			if reason := sol30ErrorCode(t, out, "VIEW_SCHEMA_INVALID"); !strings.Contains(stringArg(reason, "message"), tc.message) ||
				out["data"] != nil || len(f.events.entries) != 0 {
				t.Fatalf("invalid revision produced wrong error or update: %v, %v", out, f.events.kinds())
			}
		})
	}
}

func TestUnitSol95ViewDeleteRejectsInvalidRevisionOrUnconfirmedStorage(t *testing.T) {
	f := unitLoop(t)
	const path = "/api/actions/ui.delete_view"
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", path, `{"sessionId":"owner","pageId":"view-clean","baseVersion":1.25}`, "", 400), "VIEW_SCHEMA_INVALID")
	f.sql.ExpectBegin()
	f.sql.ExpectQuery("SELECT session_id,current_version,status FROM view_pages").WithArgs("view-clean").
		WillReturnError(errors.New("current revision unavailable"))
	f.sql.ExpectRollback()
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", path, `{"sessionId":"owner","pageId":"view-clean","baseVersion":1}`, "", 500), "ACTION_INTERNAL")
	if len(f.events.entries) != 0 {
		t.Fatalf("failed view deletion published update: %v", f.events.kinds())
	}
}

func TestUnitSol95ViewPatchStopsWhenStoredBaseCannotBeRead(t *testing.T) {
	const page, owner = "view-unreadable", "owner"
	const body = `{"sessionId":"owner","pageId":"view-unreadable","mode":"patch","baseVersion":3,"reason":"Update title","patch":{"ops":[{"op":"set_page_props","title":"New title"}]}}`
	for _, stage := range []string{"lookup", "decode"} {
		t.Run(stage, func(t *testing.T) {
			f := unitLoop(t)
			f.sql.ExpectBegin()
			query := f.sql.ExpectQuery("SELECT session_id,status,schema_json,current_version").WithArgs(page)
			if stage == "lookup" {
				query.WillReturnError(errors.New("view store unavailable"))
			} else {
				query.WillReturnRows(sqlmock.NewRows([]string{"session_id", "status", "schema_json", "current_version"}).
					AddRow(owner, "active", `{"blocks":[`, 3))
			}
			f.sql.ExpectRollback()
			out := sol30Request(t, f.m, "POST", "/api/actions/ui.set_view", body, "", 500)
			sol30ErrorCode(t, out, "ACTION_INTERNAL")
			if len(f.events.entries) != 0 || out["data"] != nil {
				t.Fatalf("missing revision produced new schema or update event: %v (%v)", out, f.events.kinds())
			}
		})
	}
}
