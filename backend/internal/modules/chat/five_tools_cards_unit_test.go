package chat

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	"simo/internal/platform/workspace"
)

func unitToolModule(t *testing.T) *Module {
	t.Helper()
	root := t.TempDir()
	sandbox, err := workspace.New(root, filepath.Join(root, "workspace"), filepath.Join(root, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	return &Module{sandbox: sandbox, reads: newReadGuard(), perms: newPermissionState()}
}

func TestUnitFiveToolsPermissionsAndLegacyArguments(t *testing.T) {
	m := unitToolModule(t)
	const session = "quote"
	for _, tc := range []struct {
		old, new  string
		args      map[string]any
		key, want string
	}{
		{"read_file", "read", map[string]any{"path": "notes.txt"}, "file_path", "notes.txt"},
		{"list_dir", "glob", map[string]any{"path": "docs", "pattern": "*.md"}, "pattern", "*.md"},
		{"search_text", "grep", map[string]any{"query": "价格"}, "pattern", "价格"},
		{"write_file", "write", map[string]any{"path": "old", "file_path": "new"}, "file_path", "new"},
	} {
		if tool := canonicalToolName(tc.old); tool != tc.new {
			t.Errorf("canonical name %s = %s", tc.old, tool)
		}
		normalizeToolArgs(tc.new, tc.args)
		if tc.args[tc.key] != tc.want {
			t.Errorf("argument %s=%v", tc.key, tc.args)
		}
	}
	for _, mode := range []string{sandboxReadOnly, sandboxWorkspaceWrite} {
		for _, policy := range []string{approvalAuto, approvalAsk, approvalNever} {
			m.perms.set(session, permissionSettings{Sandbox: mode, Approval: policy})
			for _, name := range []string{"read", "grep", "glob", "actions_describe"} {
				got := m.authorizeTool(session, name, map[string]any{"file_path": "evidence.txt"})
				if toolDecision(got) != "allow" || got.risk != "R0" || got.sandbox != mode {
					t.Fatalf("read-only tool %s under %s/%s: %+v", name, mode, policy, got)
				}
			}
			for _, name := range []string{"edit", "write", "make_docx", "run_python"} {
				got := m.authorizeTool(session, name, map[string]any{"file_path": "evidence.txt"})
				want := "ask"
				if mode == sandboxReadOnly || policy == approvalNever {
					want = "deny"
				}
				if toolDecision(got) != want {
					t.Errorf("%s in %s/%s expected %s got %+v", name, mode, policy, want, got)
				}
			}
		}
	}
	bad := m.authorizeTool(session, "not_registered", nil)
	if toolDecision(bad) != "deny" || bad.code != "unknown_tool" {
		t.Fatal(bad)
	}
	for _, tc := range []struct{ name, want string }{
		{"chat.list", "allow"}, {"session.list", "allow"}, {"file.delete", "deny"}, {"missing.action", "deny"},
	} {
		got := m.authorizeTool(session, "actions_invoke", map[string]any{"name": tc.name})
		if toolDecision(got) != tc.want {
			t.Fatalf("invoke %s = %+v", tc.name, got)
		}
	}
	declared := map[string]bool{}
	for _, tool := range toolDefinitions() {
		if !json.Valid(tool.Function.Parameters) || tool.Type != "function" || declared[tool.Function.Name] {
			t.Fatalf("invalid/duplicate tool %q", tool.Function.Name)
		}
		declared[tool.Function.Name] = true
	}
	for _, newName := range []string{"read", "edit", "glob", "grep", "write", "actions_describe", "actions_invoke"} {
		if !declared[newName] {
			t.Errorf("missing tool %s", newName)
		}
	}
}

func TestUnitFiveToolsReadSearchEditAndFiles(t *testing.T) {
	m := unitToolModule(t)
	ctx := t.Context()
	const mode = sandboxWorkspaceWrite
	rel := "资料/核对.md"
	call := func(tool string, args map[string]any) string { return m.runTool(ctx, "报价", tool, args, mode) }
	args := func(k, v string) map[string]any { return map[string]any{k: v} }
	write := map[string]any{"file_path": rel, "content": "一行\n报价甲\n报价乙"}
	if r := call("write", write); !strings.HasPrefix(r, "OK:") {
		t.Fatal(r)
	}
	if r := call("read", map[string]any{"file_path": rel, "offset": 2, "limit": 1}); r != "报价甲" {
		t.Fatal(r)
	}
	if r := m.toolRead(ctx, "报价", map[string]any{"file_path": rel, "offset": 100}, mode); r != "" {
		t.Fatal(r)
	}
	if r := call("glob", map[string]any{"path": "资料", "pattern": "**/*.md"}); r != rel {
		t.Fatal(r)
	}
	if r := call("grep", map[string]any{"pattern": "报价", "include": "*.md"}); !strings.Contains(r, rel+":2: 报价甲") || !strings.Contains(r, rel+":3: 报价乙") {
		t.Fatal(r)
	}
	for _, tc := range []struct {
		name  string
		data  map[string]any
		match string
	}{
		{"glob", nil, "bad_arguments"}, {"glob", map[string]any{"pattern": "*.md", "path": "absent"}, "not_found"},
		{"glob", args("pattern", "*.xlsx"), "无匹配"}, {"grep", args("pattern", "["), "bad_pattern"},
		{"grep", nil, "bad_arguments"}, {"grep", map[string]any{"pattern": "报价", "include": "*.pdf"}, "无匹配"},
		{"read", args("file_path", "missing.txt"), "read_failed"}, {"read", nil, "path_denied"},
		{"edit", map[string]any{"file_path": rel}, "bad_arguments"},
		{"edit", map[string]any{"file_path": rel, "old_string": "无此项"}, "edit_no_match"},
		{"edit", map[string]any{"file_path": rel, "old_string": "报价", "new_string": "预算"}, "edit_ambiguous"},
	} {
		if r := call(tc.name, tc.data); !strings.Contains(r, tc.match) {
			t.Errorf("%s %+v -> %s", tc.name, tc.data, r)
		}
	}
	edit := map[string]any{"file_path": rel, "old_string": "报价", "new_string": "预算", "replace_all": true}
	if r := m.toolEdit(ctx, "其他会话", edit, mode); !strings.Contains(r, "FS_NOT_OBSERVED") {
		t.Fatal(r)
	}
	if r := call("edit", edit); !strings.Contains(r, "2 处替换") {
		t.Fatal(r)
	}
	if r := call("read", args("file_path", rel)); r != "一行\n预算甲\n预算乙" {
		t.Fatal(r)
	}
	if err := os.WriteFile(filepath.Join(m.sandbox.Workspace, filepath.FromSlash(rel)), []byte("外部更新"), 0600); err != nil {
		t.Fatal(err)
	}
	if r := call("edit", edit); !strings.Contains(r, "FS_STALE_VERSION") {
		t.Fatal(r)
	}
	if r := call("write", write); !strings.Contains(r, "FS_STALE_VERSION") {
		t.Fatal(r)
	}
	if r := m.toolWrite(ctx, "另一会话", write, mode); !strings.Contains(r, "FS_NOT_OBSERVED") {
		t.Fatal(r)
	}
	if r := call("read", args("file_path", rel)); r != "外部更新" {
		t.Fatal(r)
	}
	edit = map[string]any{"file_path": rel, "old_string": "外部", "new_string": "确认"}
	if r := call("edit", edit); !strings.Contains(r, "1 处替换") {
		t.Fatal(r)
	}
}

func TestUnitFiveToolsSearchUsesConfiguredWorkspaceAlias(t *testing.T) {
	m := unitToolModule(t)
	alias := filepath.Join(m.sandbox.Home, "shared-workspace")
	if err := os.Symlink(m.sandbox.Workspace, alias); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		// Junction creation does not require Windows Developer Mode.
		if output, junctionErr := exec.Command("cmd", "/c", "mklink", "/J", alias, m.sandbox.Workspace).CombinedOutput(); junctionErr != nil {
			t.Fatalf("cannot create a workspace alias: %v; junction: %v %s", err, junctionErr, output)
		}
	}
	m.sandbox.Workspace = alias
	data := map[string]any{"file_path": "note.txt", "content": "报价明细"}
	if r := m.toolWrite(t.Context(), "main", data, sandboxWorkspaceWrite); !strings.HasPrefix(r, "OK:") {
		t.Fatal(r)
	}
	if r := m.toolGlob(map[string]any{"pattern": "*.txt"}, sandboxWorkspaceWrite); r != "note.txt" {
		t.Fatal(r)
	}
	if r := m.toolGrep(map[string]any{"pattern": "报价"}, sandboxWorkspaceWrite); r != "note.txt:1: 报价明细\n" {
		t.Fatal(r)
	}
}

func TestUnitFiveToolsUnicodeOutputPreservedOnDisk(t *testing.T) {
	m := unitToolModule(t)
	short := "核对完毕"
	if got := m.limitToolOutput(short); got != short {
		t.Fatal(got)
	}
	text := strings.Repeat("a", maxToolOutputBytes-3) + "📝报价\n[exit code: 0]"
	got := m.limitToolOutput(text)
	if !utf8.ValidString(got) || !strings.HasSuffix(got, "[exit code: 0]") || !strings.Contains(got, "full result at ") {
		t.Fatal("truncated output lost UTF-8, result reference, or exit status")
	}
	files, err := filepath.Glob(filepath.Join(m.sandbox.Artifacts, "spill", "*.txt"))
	if err != nil || len(files) != 1 {
		t.Fatalf("spill outputs %v, %v", files, err)
	}
	bytes, err := os.ReadFile(files[0])
	if err != nil || string(bytes) != text {
		t.Fatal("original output not recoverable", err)
	}
	m.sandbox = nil
	if r := m.limitToolOutput(text); !utf8.ValidString(r) || !strings.Contains(r, "code=output_truncated") {
		t.Fatal("no full result on disk and inline fallback was invalid")
	}
}

func fiveCardSchema(actionName string) map[string]any {
	s := map[string]any{"title": "报价回单", "blocks": []any{map[string]any{"id": "summary", "type": "text", "props": map[string]any{"text": "报价共两项"}}}}
	if actionName != "" {
		s["actions"] = []any{map[string]any{"id": "inspect", "action": actionName, "label": "查看", "route": "action"}}
		s["equivalence"] = map[string]any{"chatPrompt": "查看本会话信息"}
	}
	return s
}

func TestUnitFiveCardsSchemaBindingsAndReceipts(t *testing.T) {
	m := &Module{}
	static := fiveCardSchema("")
	if cardHasActions(static) {
		t.Fatal("read-only card classified as interactive")
	}
	if _, _, err := m.validateCardSchema(t.Context(), "main", static, "报价"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name           string
		schema         any
		fallback, want string
	}{
		{"missing", nil, "报价", "CARD_SCHEMA_INVALID"}, {"no_blocks", map[string]any{}, "报价", "CARD_SCHEMA_INVALID"},
		{"fallback", static, strings.Repeat("字", 4001), "CARD_LIMIT_EXCEEDED"},
		{"missing_equivalent", map[string]any{"blocks": static["blocks"], "actions": fiveCardSchema("chat.list")["actions"]}, "报价", "VIEW_EQUIVALENCE_MISSING"},
		{"unknown_action", fiveCardSchema("unknown.action"), "报价", "CARD_ACTION_INVALID"},
		{"unknown_field", map[string]any{"blocks": static["blocks"], "notAField": 7}, "报价", "VIEW_UNKNOWN_FIELD"},
	} {
		_, _, err := m.validateCardSchema(t.Context(), "main", tc.schema, tc.fallback)
		var ce *cardError
		if !errors.As(err, &ce) || ce.Code != tc.want {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	with := fiveCardSchema("session.list")
	want := deepCopyMap(with)
	_, _, err := m.validateCardSchema(t.Context(), "main", with, "回单")
	if err != nil || !reflect.DeepEqual(want, with) {
		t.Fatal("schema validation changed source", err)
	}
	if got, ok := findCardAction(with, "inspect"); !ok || got["action"] != "session.list" {
		t.Fatal(got)
	}
	if _, ok := findCardAction(with, "absent"); ok {
		t.Fatal("unexpected action")
	}
	form := map[string]any{"blocks": []any{map[string]any{"id": "quote", "type": "form"}, map[string]any{"id": "plain", "type": "text"}}}
	ensureFormConfirmActions(form)
	ensureFormConfirmActions(form)
	if action, ok := findCardAction(form, "confirm"); !ok || action["action"] != "chat.send" {
		t.Fatal(form)
	}
	if cardBlocksDepth(map[string]any{"blocks": []any{map[string]any{"blocks": []any{map[string]any{"blocks": []any{static}}}}}}, 0) != 4 {
		t.Fatal("card nesting not counted")
	}
	for _, status := range []int{200, 202, 409} {
		data, _ := json.Marshal(cardActionResult{Status: status, Route: "action"})
		r, ok := decodeCardReceipt("card", "inspect", string(data))
		if !ok || r.CardID != "card" || r.ActionID != "inspect" || !r.Idempotent || r.OK != (status == 200 || status == 202) {
			t.Fatal(r)
		}
	}
	if _, ok := decodeCardReceipt("card", "action", "invalid"); ok {
		t.Fatal("corrupt receipt accepted")
	}
}

func expectFiveCard(f loopFixture, status string, expires int64) {
	data, _ := json.Marshal(fiveCardSchema("session.get"))
	f.sql.ExpectQuery("SELECT id,session_id,message_id,schema_json").WithArgs("card").WillReturnRows(sqlmock.NewRows([]string{"id", "session", "message", "schema", "fallback", "version", "status", "expires", "created", "updated"}).AddRow("card", "main", "msg", string(data), "报价", 2, status, expires, 1, 2))
}

func TestUnitFiveCardsAbortPartialWrites(t *testing.T) {
	stages := []string{"INSERT INTO messages", "INSERT INTO message_cards", "INSERT INTO card_versions"}
	for i, stage := range stages {
		t.Run(stage, func(t *testing.T) {
			f := unitLoop(t)
			fault := errors.New("simulated write failure")
			f.sql.ExpectBegin()
			for _, successful := range stages[:i] {
				f.sql.ExpectExec(successful).WillReturnResult(sqlmock.NewResult(1, 1))
			}
			f.sql.ExpectExec(stage).WillReturnError(fault)
			f.sql.ExpectRollback()
			data, err := f.m.sendCard(t.Context(), "main", map[string]any{"card": fiveCardSchema(""), "fallback_text": "报价", "messageId": "msg"})
			if !errors.Is(err, fault) || data != nil || len(f.events.entries) != 0 {
				t.Fatalf("card escaped rollback: %v %v %+v", data, err, f.events.entries)
			}
		})
	}
	for _, tc := range []struct {
		name string
		body map[string]any
		code string
	}{
		{"conflicting revision", map[string]any{"baseVersion": 1}, "CARD_BASE_CONFLICT"},
		{"invalid state", map[string]any{"status": "done"}, "CARD_STATUS_INVALID"},
		{"bad replacement", map[string]any{"schema": map[string]any{}}, "CARD_SCHEMA_INVALID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			expectFiveCard(f, "active", 0)
			_, err := f.m.updateCard(t.Context(), "card", tc.body)
			var ce *cardError
			if !errors.As(err, &ce) || ce.Code != tc.code || len(f.events.entries) != 0 {
				t.Fatalf("unexpected patch result: %v %+v", err, f.events.entries)
			}
		})
	}
	t.Run("version row rolls back if latest pointer fails", func(t *testing.T) {
		f := unitLoop(t)
		expectFiveCard(f, "active", 0)
		f.sql.ExpectBegin()
		f.sql.ExpectExec("INSERT INTO card_versions").WillReturnResult(sqlmock.NewResult(1, 1))
		fault := errors.New("cannot update latest revision")
		f.sql.ExpectExec("UPDATE message_cards SET schema_json=").WillReturnError(fault)
		f.sql.ExpectRollback()
		_, err := f.m.updateCard(t.Context(), "card", map[string]any{"baseVersion": 2, "card": fiveCardSchema("chat.list")})
		if !errors.Is(err, fault) || len(f.events.entries) != 0 {
			t.Fatalf("published failed revision: %v %+v", err, f.events.entries)
		}
	})
}

func TestUnitFiveCardsStoredDecisionsAndOldData(t *testing.T) {
	t.Run("stored submission survives a closed card", func(t *testing.T) {
		f := unitLoop(t)
		expectFiveCard(f, "submitted", 0)
		data := map[string]any{"choice": "报价"}
		payload, _ := json.Marshal(data)
		result, _ := json.Marshal(cardActionResult{OK: true, Route: "agent", Status: 202, MessageID: "original"})
		f.sql.ExpectQuery("SELECT status,result_json FROM card_action_receipts").WithArgs("card", "inspect", hashCardPayload(payload)).WillReturnRows(sqlmock.NewRows([]string{"status", "result"}).AddRow("done", string(result)))
		r, err := f.m.runCardAction(t.Context(), "card", "inspect", map[string]any{"payload": data})
		if err != nil || !r.Idempotent || r.Status != 202 || r.MessageID != "original" || len(f.events.entries) != 0 {
			t.Fatal(r, err)
		}
	})
	t.Run("old active card expires on lookup", func(t *testing.T) {
		f := unitLoop(t)
		expectFiveCard(f, "active", 1)
		f.sql.ExpectBegin()
		f.sql.ExpectExec("UPDATE message_cards SET status='expired'").WillReturnResult(sqlmock.NewResult(1, 1))
		f.sql.ExpectCommit()
		c, err := f.m.loadCard(t.Context(), "card")
		if err != nil || c.Status != "expired" || c.Title != "报价回单" || !reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeCardUpdated}) {
			t.Fatalf("expiry %+v %v %v", c, err, f.events.kinds())
		}
	})
	t.Run("partially corrupt historic card can still show fallback", func(t *testing.T) {
		f := unitLoop(t)
		f.sql.ExpectQuery("SELECT id,session_id,message_id,schema_json").WillReturnRows(sqlmock.NewRows([]string{"id", "session", "message", "schema", "fallback", "version", "status", "expires", "created", "updated"}).AddRow("card", "main", "msg", "{", "旧文本", 1, "disabled", 0, 1, 2))
		c, err := f.m.loadCard(t.Context(), "card")
		if err != nil || c.FallbackText != "旧文本" || c.Schema == nil || len(c.Schema) != 0 {
			t.Fatal(c, err)
		}
	})
	t.Run("missing card is distinguishable from unavailable database", func(t *testing.T) {
		f := unitLoop(t)
		f.sql.ExpectQuery("SELECT id,session_id,message_id,schema_json").WillReturnError(sql.ErrNoRows)
		_, err := f.m.loadCard(t.Context(), "absent")
		var ce *cardError
		if !errors.As(err, &ce) || ce.Code != "CARD_NOT_FOUND" {
			t.Fatal(err)
		}
		fault := errors.New("database temporarily unavailable")
		f.sql.ExpectQuery("SELECT id,session_id,message_id,schema_json").WillReturnError(fault)
		_, err = f.m.loadCard(t.Context(), "card")
		if !errors.Is(err, fault) {
			t.Fatal(err)
		}
	})
}
