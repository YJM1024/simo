package sessions

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	coresession "simo/internal/core/session"
)

type sessionHTTPViews struct {
	Sessions []sessionView `json:"sessions"`
	Tree     []sessionView `json:"tree"`
}

type sessionHTTPMutation struct {
	OK      bool        `json:"ok"`
	Draft   bool        `json:"draft"`
	Session sessionView `json:"session"`
}

func TestUnitSessionViewTreeAndListKeepOwnMessageCountsAndUnreadETags(t *testing.T) {
	f := newSessionUnit(t, Options{})
	root, child := rootAndChild()
	child.Pinned = true
	grand := Session{ID: "grand", ParentID: child.ID, Title: "第三层", CreatedAt: 30}
	unread := map[string]bool{grand.ID: true}
	f.SetUnreadSource(sol30UnreadSource(func(context.Context) (map[string]bool, error) { return unread, nil }))
	counts := func() {
		f.has("messages", true)
		f.query("WHERE internal = 0 GROUP BY session_id").WillReturnRows(sqlmock.NewRows([]string{"session_id", "count"}).AddRow(child.ID, 4).AddRow(grand.ID, 2)).RowsWillBeClosed()
	}
	f.list(child, grand, root)
	counts()
	tree := sol30Decode[sessionHTTPViews](t, f.request(t, "GET", "/api/sessions/tree", "", ""), http.StatusOK)
	if len(tree.Tree) != 1 || tree.Tree[0].ID != root.ID || len(tree.Tree[0].Children) != 1 || len(tree.Tree[0].Children[0].Children) != 1 {
		t.Fatalf("wrong ownership in returned tree: %+v", tree)
	}
	got := tree.Sessions
	if len(got) != 3 || got[0].MessageCount != 0 || got[1].MessageCount != 4 || got[1].HasUnread || got[2].MessageCount != 2 || !got[2].HasUnread {
		t.Fatalf("scope or unread marker leaked to ancestor: %+v", got)
	}
	f.list(child, grand, root)
	counts()
	res := f.request(t, "GET", "/api/sessions", "", "")
	list := sol30Decode[sessionHTTPViews](t, res, http.StatusOK)
	if len(list.Sessions) != 3 || list.Sessions[0].ID != child.ID || len(list.Sessions[0].Children) != 0 || !list.Sessions[1].HasUnread {
		t.Fatalf("flat list included nested rows or lost unread: %+v", list)
	}
	etag := res.Header().Get("ETag")
	if etag == "" || res.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("missing validator: %v", res.Header())
	}
	f.list(child, grand, root)
	counts()
	same := f.request(t, "GET", "/api/sessions", "", `"older", W/`+etag)
	if same.Code != 304 || same.Body.Len() != 0 || same.Header().Get("ETag") != etag {
		t.Fatalf("same data should reuse validator: HTTP %d %s", same.Code, same.Body.String())
	}
	unread = nil
	f.list(child, grand, root)
	counts()
	cleared := f.request(t, "GET", "/api/sessions", "", etag)
	updated := sol30Decode[sessionHTTPViews](t, cleared, 200)
	if cleared.Header().Get("ETag") == etag || updated.Sessions[1].HasUnread {
		t.Fatalf("old list validator masked read change: %s", cleared.Body.String())
	}
}

func TestUnitSessionTitleAndPinFiltersStayScoped(t *testing.T) {
	for _, tc := range []struct {
		name, query, predicate string
		args                   []driver.Value
		count                  int
	}{
		{"title and pinned", "?q=+复核+&pinned=TRUE", "AND title LIKE ? AND pinned = ?", []driver.Value{"%复核%", 1}, 1},
		{"unpinned", "?pinned=false", "AND pinned = ?", []driver.Value{0}, 0},
		{"title only", "?q=复核", "AND title LIKE ?", []driver.Value{"%复核%"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSessionUnit(t, Options{})
			_, child := rootAndChild()
			child.Pinned = tc.name == "title and pinned"
			rows := sessionRows()
			if tc.count != 0 {
				rows = sessionRows(child)
			}
			f.query("WHERE 1=1 "+tc.predicate+" ORDER BY pinned DESC, created_at DESC, id DESC", tc.args...).WillReturnRows(rows).RowsWillBeClosed()
			f.has("messages", false)
			got := sol30Decode[sessionHTTPViews](t, f.request(t, "GET", "/api/sessions"+tc.query, "", ""), 200)
			if got.Sessions == nil || len(got.Sessions) != tc.count {
				t.Fatalf("incorrect filter response: %+v", got)
			}
			if tc.count == 1 && (got.Sessions[0].ID != child.ID || got.Sessions[0].ParentID != child.ParentID || got.Sessions[0].Pinned != child.Pinned || got.Sessions[0].MessageCount != 0) {
				t.Fatalf("title search lost child ownership, pin, or legacy 0 count: %+v", got.Sessions)
			}
		})
	}
}

func TestUnitSessionHTTPDoesNotReturnPartialListsOnStorageFailure(t *testing.T) {
	fail := errors.New("private fixture storage detail")
	for _, tc := range []struct {
		name, path, message string
		prepare             func(sessionUnit)
	}{
		{"list query", "/api/sessions", "读取会话失败", func(f sessionUnit) { f.query(sessionSelect).WillReturnError(fail) }},
		{"search query", "/api/sessions?q=x", "读取会话失败", func(f sessionUnit) { f.query("AND title LIKE ?", "%x%").WillReturnError(fail) }},
		{"search row corrupt", "/api/sessions?q=x", "读取会话失败", func(f sessionUnit) {
			f.query("AND title LIKE ?", "%x%").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("only-id"))
		}},
		{"tree cursor", "/api/sessions/tree", "读取会话树失败", func(f sessionUnit) {
			root, _ := rootAndChild()
			f.query(sessionSelect).WillReturnRows(sessionRows(root).RowError(0, fail))
		}},
		{"tree row corrupt", "/api/sessions/tree", "读取会话树失败", func(f sessionUnit) {
			f.query(sessionSelect).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("only-id"))
		}},
		{"list count query", "/api/sessions", "读取会话失败", func(f sessionUnit) {
			f.list()
			f.has("messages", true)
			f.query("WHERE internal = 0 GROUP BY session_id").WillReturnError(fail)
		}},
		{"tree count row", "/api/sessions/tree", "读取会话树失败", func(f sessionUnit) {
			f.list()
			f.has("messages", true)
			f.query("WHERE internal = 0 GROUP BY session_id").WillReturnRows(sqlmock.NewRows([]string{"id", "count"}).AddRow("main", "bad count"))
		}},
		{"list count cursor", "/api/sessions", "读取会话失败", func(f sessionUnit) {
			f.list()
			f.has("messages", true)
			f.query("WHERE internal = 0 GROUP BY session_id").WillReturnRows(sqlmock.NewRows([]string{"id", "count"}).AddRow("main", 1).RowError(0, fail))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSessionUnit(t, Options{})
			tc.prepare(f)
			res := f.request(t, "GET", tc.path, "", "")
			got := sol30Decode[sol30SessionError](t, res, 500)
			if got.OK || got.Error != tc.message || strings.Contains(res.Body.String(), fail.Error()) || res.Header().Get("ETag") != "" {
				t.Fatalf("storage failure leaked data or validator: %+v %v", got, res.Header())
			}
		})
	}
}

type newSessionArg struct{ id string }

func (a *newSessionArg) Match(v driver.Value) bool {
	id, ok := v.(string)
	if !ok || !strings.HasPrefix(id, "sess-") || len(id) == len("sess-") {
		return false
	}
	if a.id == "" {
		a.id = id
	}
	return a.id == id
}

type linkedSpecArg struct{ session *newSessionArg }

func (a linkedSpecArg) Match(v driver.Value) bool { return v == "spec-"+a.session.id }

func TestUnitImmediateSessionCreationWritesSessionAndSpecAtomically(t *testing.T) {
	f := newSessionUnit(t, Options{})
	root, _ := rootAndChild()
	f.find(root.ID, root)
	id := &newSessionArg{}
	f.mock.ExpectBegin()
	f.exec("INSERT INTO sessions(id, parent_id, title, created_at, archived, pinned, owner_agent_id)", id, root.ID, "子会话", sqlmock.AnyArg(), "simo").WillReturnResult(sqlmock.NewResult(0, 1))
	f.exec("INSERT OR IGNORE INTO specs(", linkedSpecArg{id}, id, "draft", 1, "[]", "[]", sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	f.has("messages", false)
	got := sol30Decode[sessionHTTPMutation](t, f.request(t, "POST", "/api/sessions", `{"parentId":" ","title":" ","draft":false}`, ""), 201)
	if !got.OK || got.Draft || id.id == "" || got.Session.ID != id.id || got.Session.ParentID != root.ID || got.Session.Title != "子会话" || f.IsDraft(t.Context(), id.id) {
		t.Fatalf("immediate creation returned wrong session: %+v", got)
	}
}

func TestUnitSessionAtomicChildBatchIncludesOwnerSpecsAndCallerRows(t *testing.T) {
	t.Run("commit", func(t *testing.T) {
		f := newSessionUnit(t, Options{})
		parent, _ := rootAndChild()
		id := &newSessionArg{}
		f.mock.ExpectBegin()
		f.query("SELECT archived FROM sessions WHERE id=?", parent.ID).
			WillReturnRows(sqlmock.NewRows([]string{"archived"}).AddRow(0))
		f.exec("INSERT INTO sessions(id, parent_id, title, created_at, archived, pinned, owner_agent_id)",
			id, parent.ID, "Analyst", sqlmock.AnyArg(), "agent:analyst-team-7").WillReturnResult(sqlmock.NewResult(0, 1))
		f.exec("INSERT OR IGNORE INTO specs(", linkedSpecArg{id}, id, "draft", 1, "[]", "[]", sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		f.exec("INSERT INTO team_members(session_id)", id).WillReturnResult(sqlmock.NewResult(0, 1))
		f.mock.ExpectCommit()
		created, err := f.CreateChildrenWith(t.Context(), parent.ID,
			[]coresession.ChildCreation{{Title: "Analyst", OwnerAgentID: "agent:analyst-team-7"}},
			func(tx *sql.Tx, sessions []coresession.Session) error {
				if len(sessions) != 1 || sessions[0].OwnerAgentID != "agent:analyst-team-7" {
					t.Fatalf("transaction callback received wrong session owner: %+v", sessions)
				}
				_, err := tx.ExecContext(t.Context(), "INSERT INTO team_members(session_id) VALUES (?)", sessions[0].ID)
				return err
			})
		if err != nil || len(created) != 1 || created[0].ID != id.id || created[0].OwnerAgentID != "agent:analyst-team-7" {
			t.Fatalf("atomic child batch result=%+v err=%v", created, err)
		}
	})
	t.Run("callback rollback", func(t *testing.T) {
		f := newSessionUnit(t, Options{})
		parent, _ := rootAndChild()
		id := &newSessionArg{}
		f.mock.ExpectBegin()
		f.query("SELECT archived FROM sessions WHERE id=?", parent.ID).
			WillReturnRows(sqlmock.NewRows([]string{"archived"}).AddRow(0))
		f.exec("INSERT INTO sessions(id, parent_id, title, created_at, archived, pinned, owner_agent_id)",
			id, parent.ID, "Reviewer", sqlmock.AnyArg(), "agent:reviewer").WillReturnResult(sqlmock.NewResult(0, 1))
		f.exec("INSERT OR IGNORE INTO specs(", linkedSpecArg{id}, id, "draft", 1, "[]", "[]", sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
		f.exec("INSERT INTO teams").WillReturnError(errors.New("team row rejected"))
		f.mock.ExpectRollback()
		created, err := f.CreateChildrenWith(t.Context(), parent.ID,
			[]coresession.ChildCreation{{Title: "Reviewer", OwnerAgentID: "agent:reviewer"}},
			func(tx *sql.Tx, _ []coresession.Session) error {
				_, err := tx.ExecContext(t.Context(), "INSERT INTO teams(id) VALUES ('team-failed')")
				return err
			})
		if err == nil || created != nil {
			t.Fatalf("failed callback returned committed children: %+v, %v", created, err)
		}
	})
}

func TestUnitSessionAtomicChildBatchRejectsInvalidOwnerParentAndWriteFailures(t *testing.T) {
	t.Run("invalid owner", func(t *testing.T) {
		f := newSessionUnit(t, Options{})
		created, err := f.CreateChildrenWith(t.Context(), "main",
			[]coresession.ChildCreation{{Title: "Bad owner", OwnerAgentID: "not-a-known-agent"}}, nil)
		if err == nil || created != nil || !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid owner result=%+v err=%v", created, err)
		}
	})
	t.Run("missing parent", func(t *testing.T) {
		f := newSessionUnit(t, Options{})
		f.mock.ExpectBegin()
		f.query("SELECT archived FROM sessions WHERE id=?", "missing").
			WillReturnRows(sqlmock.NewRows([]string{"archived"}))
		f.mock.ExpectRollback()
		created, err := f.CreateChildrenWith(t.Context(), "missing",
			[]coresession.ChildCreation{{Title: "Reviewer", OwnerAgentID: "reviewer"}}, nil)
		if err == nil || created != nil || !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing parent result=%+v err=%v", created, err)
		}
	})
	t.Run("archived parent", func(t *testing.T) {
		f := newSessionUnit(t, Options{})
		f.mock.ExpectBegin()
		f.query("SELECT archived FROM sessions WHERE id=?", "main").
			WillReturnRows(sqlmock.NewRows([]string{"archived"}).AddRow(1))
		f.mock.ExpectRollback()
		created, err := f.CreateChildrenWith(t.Context(), "main",
			[]coresession.ChildCreation{{Title: "Reviewer", OwnerAgentID: "reviewer"}}, nil)
		if err == nil || created != nil || !errors.Is(err, ErrArchived) {
			t.Fatalf("archived parent result=%+v err=%v", created, err)
		}
	})
	for _, tc := range []struct{ name, failAt string }{{"session insert", "session"}, {"spec insert", "spec"}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSessionUnit(t, Options{})
			id := &newSessionArg{}
			f.mock.ExpectBegin()
			f.query("SELECT archived FROM sessions WHERE id=?", "main").
				WillReturnRows(sqlmock.NewRows([]string{"archived"}).AddRow(0))
			if tc.failAt == "session" {
				f.exec("INSERT INTO sessions(id, parent_id, title, created_at, archived, pinned, owner_agent_id)",
					id, "main", "Reviewer", sqlmock.AnyArg(), "reviewer").
					WillReturnError(errors.New("session write unavailable"))
			} else {
				f.exec("INSERT INTO sessions(id, parent_id, title, created_at, archived, pinned, owner_agent_id)",
					id, "main", "Reviewer", sqlmock.AnyArg(), "reviewer").WillReturnResult(sqlmock.NewResult(0, 1))
				f.exec("INSERT OR IGNORE INTO specs(", linkedSpecArg{id}, id, "draft", 1, "[]", "[]", sqlmock.AnyArg(), sqlmock.AnyArg()).
					WillReturnError(errors.New("spec write unavailable"))
			}
			f.mock.ExpectRollback()
			created, err := f.CreateChildrenWith(t.Context(), "main",
				[]coresession.ChildCreation{{Title: "Reviewer", OwnerAgentID: "reviewer"}}, nil)
			if err == nil || created != nil {
				t.Fatalf("failed %s returned committed child rows: %+v, %v", tc.failAt, created, err)
			}
		})
	}
}

func TestUnitSessionCreationRejectsParentWithNoWritesAndRollsBackFailedSpec(t *testing.T) {
	for _, tc := range []struct {
		name, draft, fault, message string
		want                        int
	}{
		{"draft missing parent", "true", "missing", "会话不存在", 404},
		{"actual missing parent", "false", "missing", "会话不存在", 404},
		{"draft archived parent", "true", "archived", "会话已归档（只读）", 409},
		{"actual archived parent", "false", "archived", "会话已归档（只读）", 409},
		{"draft storage failure", "true", "read", "会话操作失败", 500},
		{"actual storage failure", "false", "read", "会话操作失败", 500},
		{"actual spec failure", "false", "write-spec", "会话操作失败", 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSessionUnit(t, Options{})
			root, _ := rootAndChild()
			switch tc.fault {
			case "missing":
				f.find(root.ID)
			case "archived":
				root.Archived = 1
				f.find(root.ID, root)
			case "read":
				f.query(sessionSelect+" WHERE id = ?", root.ID).WillReturnError(errors.New("storage unavailable"))
			case "write-spec":
				f.find(root.ID, root)
				id := &newSessionArg{}
				f.mock.ExpectBegin()
				f.exec("INSERT INTO sessions(", id, root.ID, "核对", sqlmock.AnyArg(), "simo").WillReturnResult(sqlmock.NewResult(0, 1))
				f.exec("INSERT OR IGNORE INTO specs(", linkedSpecArg{id}, id, "draft", 1, "[]", "[]", sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnError(errors.New("spec insert failed"))
				f.mock.ExpectRollback()
			}
			got := sol30Decode[sol30SessionError](t, f.request(t, "POST", "/api/sessions", `{"parentId":"main","title":"核对","draft":`+tc.draft+`}`, ""), tc.want)
			if got.OK || got.Error != tc.message || len(f.drafts) != 0 {
				t.Fatalf("failed create left a draft or wrong error: %+v drafts=%v", got, f.drafts)
			}
		})
	}
}

func TestUnitSessionHTTPUpdatesRenamePinAndOwnerWithoutChangingParent(t *testing.T) {
	f := newSessionUnit(t, Options{})
	_, child := rootAndChild()
	steps := []struct {
		method, path, body, stmt string
		arg                      driver.Value
		apply                    func(*Session)
	}{
		{"PATCH", "/api/sessions/child", `{"title":" 月末核验 "}`, "UPDATE sessions SET title = ? WHERE id = ?", "月末核验", func(s *Session) { s.Title = "月末核验" }},
		{"POST", "/api/sessions/child/pin", "", "UPDATE sessions SET pinned = ? WHERE id = ?", 1, func(s *Session) { s.Pinned = true }},
		{"POST", "/api/sessions/child/unpin", "", "UPDATE sessions SET pinned = ? WHERE id = ?", 0, func(s *Session) { s.Pinned = false }},
		{"PUT", "/api/sessions/child/owner", `{"agentId":" agent:project-auditor "}`, "UPDATE sessions SET owner_agent_id = ? WHERE id = ?", "agent:project-auditor", func(s *Session) { s.OwnerAgentID = "agent:project-auditor" }},
		{"PUT", "/api/sessions/child/owner", `{"agentId":"  "}`, "UPDATE sessions SET owner_agent_id = ? WHERE id = ?", "simo", func(s *Session) { s.OwnerAgentID = "simo" }},
	}
	for _, step := range steps {
		f.find(child.ID, child)
		f.mock.ExpectBegin()
		f.exec(step.stmt, step.arg, child.ID).WillReturnResult(sqlmock.NewResult(0, 1))
		f.mock.ExpectCommit()
		step.apply(&child)
		f.find(child.ID, child)
		if step.method == "PUT" {
			got := sol30Decode[map[string]any](t, f.request(t, step.method, step.path, step.body, ""), 200)
			if got["ok"] != true || got["sessionId"] != child.ID || got["ownerAgentId"] != child.OwnerAgentID {
				t.Fatalf("owner mutation changed target or returned stale data: %+v", got)
			}
			continue
		}
		f.oneCount(child.ID, 7)
		got := sol30Decode[sessionHTTPMutation](t, f.request(t, step.method, step.path, step.body, ""), 200)
		if !got.OK || got.Session.ID != child.ID || got.Session.ParentID != child.ParentID || got.Session.Title != child.Title || got.Session.Pinned != child.Pinned || got.Session.MessageCount != 7 {
			t.Fatalf("rename/pin mutated the wrong user-visible fields: %+v", got)
		}
	}
	f.find(child.ID, child)
	owner := sol30Decode[map[string]any](t, f.request(t, "GET", "/api/sessions/child/owner", "", ""), 200)
	if owner["sessionId"] != child.ID || owner["ownerAgentId"] != "simo" || owner["agent"] == nil {
		t.Fatalf("missing owner directory projection: %+v", owner)
	}
	f.find(child.ID, child)
	if got := f.OwnerAgentID(t.Context(), child.ID); got != "simo" {
		t.Fatalf("owner used by dependent module = %s", got)
	}
	f.find("unknown")
	if got := f.OwnerAgentID(t.Context(), "unknown"); got != "simo" {
		t.Fatalf("unknown scope owner fallback = %s", got)
	}
}

func TestUnitSessionHTTPProtectsArchivedAndMissingRowsAndSurfacesWriteFailure(t *testing.T) {
	for _, tc := range []struct {
		method, path, body, failure string
		code                        int
	}{
		{"PATCH", "/api/sessions/child", `{"title":"更新"}`, "archived", 409},
		{"POST", "/api/sessions/child/pin", "", "archived", 409},
		{"PUT", "/api/sessions/child/owner", `{"agentId":"simo"}`, "archived", 409},
		{"GET", "/api/sessions/child/owner", "", "missing", 404},
		{"PUT", "/api/sessions/child/owner", `{"agentId":"simo"}`, "missing", 404},
		{"POST", "/api/sessions/child/unpin", "", "missing", 404},
		{"PATCH", "/api/sessions/child", `{"title":"更新"}`, "missing", 404},
		{"PATCH", "/api/sessions/child", `{"title":"更新"}`, "write", 500},
		{"POST", "/api/sessions/child/unpin", "", "write", 500},
		{"PUT", "/api/sessions/child/owner", `{"agentId":"simo"}`, "write", 500},
	} {
		t.Run(tc.method+tc.path+":"+tc.failure, func(t *testing.T) {
			f := newSessionUnit(t, Options{})
			_, child := rootAndChild()
			switch tc.failure {
			case "missing":
				f.find(child.ID)
			case "archived":
				child.Archived = 1
				f.find(child.ID, child)
			case "write":
				// Unpin must exercise a real write failure, not the same-value
				// no-op path introduced by M20.
				if tc.path == "/api/sessions/child/unpin" {
					child.Pinned = true
				}
				f.find(child.ID, child)
				f.mock.ExpectBegin()
				var query string
				var arg driver.Value
				switch tc.method {
				case "PATCH":
					query, arg = "title", "更新"
				case "POST":
					query, arg = "pinned", 0
				case "PUT":
					query, arg = "owner_agent_id", "simo"
				}
				f.exec("UPDATE sessions SET "+query+" = ? WHERE id = ?", arg, child.ID).WillReturnError(errors.New("private write failure"))
				f.mock.ExpectRollback()
			}
			res := f.request(t, tc.method, tc.path, tc.body, "")
			got := sol30Decode[sol30SessionError](t, res, tc.code)
			if got.OK || got.Error == "" || strings.Contains(res.Body.String(), "private write failure") {
				t.Fatalf("write failure not translated: %+v", got)
			}
			if tc.failure == "archived" && tc.method == "POST" && (got.Code != "session_archived" || !slices.Equal(got.Blockers, []string{"归档会话不能置顶或取消置顶"})) {
				t.Fatalf("archived pin requires structured explanation: %+v", got)
			}
		})
	}
}
