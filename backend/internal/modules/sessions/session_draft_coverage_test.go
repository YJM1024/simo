package sessions

import (
	"bytes"
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"simo/internal/core/eventlog"
)

func expectDraftParent(f sessionUnit, parent Session, lineage ...Session) {
	f.find(parent.ID, parent)
	f.find(parent.ID, parent)
	for _, ancestor := range lineage {
		f.find(ancestor.ID, ancestor)
	}
}

func TestUnitDraftSessionReusesOnlyItsConversationTreeAndMaterializesOnDemand(t *testing.T) {
	f := newSessionUnit(t, Options{})
	root, child := rootAndChild()
	other := Session{ID: "other-root", Title: "另一棵树"}
	expectDraftParent(f, root)
	f.has("messages", false)
	first := sol30Decode[sessionHTTPMutation](t, f.request(t, "POST", "/api/sessions", `{}`, ""), 201)
	if !first.OK || !first.Draft || first.Session.Title != "子会话" || first.Session.ParentID != root.ID || !f.IsDraft(t.Context(), first.Session.ID) {
		t.Fatalf("default creation did not retain a draft outside storage: %+v", first)
	}
	expectDraftParent(f, child, root)
	f.has("messages", false)
	reused := sol30Decode[sessionHTTPMutation](t, f.request(t, "POST", "/api/sessions", `{"parentId":" child ","title":" 复核回执 ","draft":true}`, ""), 201)
	if reused.Session.ID != first.Session.ID || reused.Session.ParentID != child.ID || reused.Session.Title != "复核回执" || reused.Session.CreatedAt != first.Session.CreatedAt {
		t.Fatalf("same conversation tree did not reuse and retitle draft: %+v", reused)
	}
	expectDraftParent(f, other)
	detached, err := f.CreateDraft(t.Context(), other.ID, "独立草稿")
	if err != nil || detached.ID == reused.Session.ID || detached.ParentID != other.ID || !f.IsDraft(t.Context(), detached.ID) {
		t.Fatalf("draft reused across roots: %+v %v", detached, err)
	}
	f.list(child, root, other)
	f.has("messages", false)
	listed := sol30Decode[sessionHTTPViews](t, f.request(t, "GET", "/api/sessions", "", ""), 200)
	if len(listed.Sessions) != 3 || slices.ContainsFunc(listed.Sessions, func(s sessionView) bool { return s.ID == reused.Session.ID || s.ID == detached.ID }) {
		t.Fatalf("unmaterialized draft exposed as persisted row: %+v", listed)
	}
	id := reused.Session.ID
	f.find(id)
	f.mock.ExpectBegin()
	f.find(child.ID, child)
	f.exec("INSERT INTO sessions(", id, child.ID, "复核回执", reused.Session.CreatedAt, "simo").WillReturnResult(sqlmock.NewResult(0, 1))
	f.insertSpec(id, reused.Session.CreatedAt).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	if saved, ok, err := f.MaterializeDraft(t.Context(), " "+id+" "); err != nil || !ok || saved.ID != id || saved.ParentID != child.ID || f.IsDraft(t.Context(), id) || !f.IsDraft(t.Context(), detached.ID) {
		t.Fatalf("materialization changed scope or another draft: %+v %v %v", saved, ok, err)
	}
	if _, ok, err := f.MaterializeDraft(t.Context(), id); err != nil || ok {
		t.Fatalf("materialized draft attempted a replay: %v %v", ok, err)
	}
}

func TestUnitDraftMaterializationPreservesRetryAndRecognizesAnotherWriter(t *testing.T) {
	for _, mode := range []string{"already persisted", "parent removed", "insert failed", "concurrent writer"} {
		t.Run(mode, func(t *testing.T) {
			f := newSessionUnit(t, Options{})
			root, _ := rootAndChild()
			expectDraftParent(f, root)
			draft, err := f.CreateDraft(t.Context(), root.ID, "待物化")
			if err != nil {
				t.Fatal(err)
			}
			persisted := draft
			persisted.Title = "数据库中的版本"
			cause := errors.New("write rejected")
			switch mode {
			case "already persisted":
				f.find(draft.ID, persisted)
			case "parent removed":
				f.find(draft.ID)
				f.mock.ExpectBegin()
				f.find(root.ID)
				f.mock.ExpectRollback()
				f.find(draft.ID)
			case "insert failed", "concurrent writer":
				f.find(draft.ID)
				f.mock.ExpectBegin()
				f.find(root.ID, root)
				f.exec("INSERT INTO sessions(", draft.ID, root.ID, draft.Title, draft.CreatedAt, draft.OwnerAgentID).WillReturnError(cause)
				f.mock.ExpectRollback()
				if mode == "concurrent writer" {
					f.find(draft.ID, persisted)
				} else {
					f.find(draft.ID)
				}
			}
			saved, ok, err := f.MaterializeDraft(t.Context(), draft.ID)
			if mode == "already persisted" || mode == "concurrent writer" {
				if err != nil || !ok || saved.Title != persisted.Title || f.IsDraft(t.Context(), draft.ID) {
					t.Fatalf("persisted session did not win over local draft: %+v %v %v", saved, ok, err)
				}
				return
			}
			want := cause
			if mode == "parent removed" {
				want = ErrNotFound
			}
			if !errors.Is(err, want) || ok || saved.ID != "" || !f.IsDraft(t.Context(), draft.ID) {
				t.Fatalf("failed materialization discarded retry state or cause: %+v %v %v", saved, ok, err)
			}
		})
	}
}

func TestUnitDraftMaterializationRejectsArchivedParentAndRetriesAfterRestore(t *testing.T) {
	f := newSessionUnit(t, Options{})
	root, parent := rootAndChild()
	expectDraftParent(f, parent, root)
	draft, err := f.CreateDraft(t.Context(), parent.ID, "保留草稿原文")
	if err != nil {
		t.Fatal(err)
	}
	archived := parent
	archived.Archived = 1
	f.find(draft.ID)
	f.mock.ExpectBegin()
	f.find(parent.ID, archived)
	f.mock.ExpectRollback()
	f.find(draft.ID)
	if got, saved, err := f.MaterializeDraft(t.Context(), draft.ID); !errors.Is(err, ErrArchived) || saved || got.ID != "" || !f.IsDraft(t.Context(), draft.ID) {
		t.Fatalf("archived parent materialized or discarded draft: %+v, saved=%v, err=%v", got, saved, err)
	}

	f.find(draft.ID)
	f.mock.ExpectBegin()
	f.find(parent.ID, parent)
	f.exec("INSERT INTO sessions(", draft.ID, parent.ID, draft.Title, draft.CreatedAt, draft.OwnerAgentID).WillReturnResult(sqlmock.NewResult(0, 1))
	f.insertSpec(draft.ID, draft.CreatedAt).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	got, saved, err := f.MaterializeDraft(t.Context(), draft.ID)
	if err != nil || !saved || got.ID != draft.ID || got.ParentID != draft.ParentID || got.Title != draft.Title ||
		got.CreatedAt != draft.CreatedAt || got.OwnerAgentID != draft.OwnerAgentID || f.IsDraft(t.Context(), draft.ID) {
		t.Fatalf("restored parent did not materialize the original draft: %+v, saved=%v, err=%v", got, saved, err)
	}
}

func TestUnitSessionTreeAndNavigationBoundCyclesOrphanAndDepth(t *testing.T) {
	f := newSessionUnit(t, Options{})
	root, child := rootAndChild()
	grand := Session{ID: "deep", ParentID: child.ID, CreatedAt: 30}
	orphan := Session{ID: "orphan", ParentID: "deleted-parent", CreatedAt: 5}
	f.list(grand, child, root, orphan)
	got, err := f.Tree(t.Context())
	if err != nil || len(got) != 2 || got[0].ID != root.ID || got[1].ID != orphan.ID || len(got[0].Children) != 1 || len(got[0].Children[0].Children) != 1 || got[0].Children[0].Children[0].ID != grand.ID {
		t.Fatalf("tree lost lineage or unattached legacy row: %+v %v", got, err)
	}
	for _, tc := range []struct {
		depth int
		want  []string
	}{{1, []string{root.ID, child.ID}}, {0, []string{root.ID, child.ID, grand.ID}}, {maxTreeDepth + 1, []string{root.ID, child.ID, grand.ID}}} {
		f.list(grand, child, root, orphan)
		ids, err := f.DescendantIDs(t.Context(), " main ", tc.depth)
		if err != nil || !slices.Equal(ids, tc.want) {
			t.Fatalf("depth %d gave %v / %v, want %v", tc.depth, ids, err, tc.want)
		}
	}
	if ids, err := f.DescendantIDs(t.Context(), " ", 1); err != nil || ids == nil || len(ids) != 0 {
		t.Fatalf("empty navigation should have no descendants: %v, %v", ids, err)
	}
	f.list(grand, child, root, orphan)
	if ids, err := f.DescendantIDs(t.Context(), "unknown", 1); err != nil || ids == nil || len(ids) != 0 {
		t.Fatalf("deleted scope should not traverse any other sessions: %v, %v", ids, err)
	}
	cause := errors.New("session data unavailable")
	f.query(sessionSelect).WillReturnError(cause)
	if ids, err := f.DescendantIDs(t.Context(), root.ID, 1); !errors.Is(err, cause) || len(ids) != 0 {
		t.Fatalf("directory failure invented descendants: %v, %v", ids, err)
	}
	root.ParentID = child.ID
	f.list(child, root)
	cycle, err := f.Tree(t.Context())
	if err != nil || len(cycle) != 1 || cycle[0].ID != root.ID || len(cycle[0].Children) != 1 || len(cycle[0].Children[0].Children) != 0 {
		t.Fatalf("legacy cycle was not contained: %+v %v", cycle, err)
	}
	f.list(child, root)
	if ids, err := f.DescendantIDs(t.Context(), root.ID, 0); err != nil || !slices.Equal(ids, []string{root.ID, child.ID}) {
		t.Fatalf("legacy navigation loop: %v %v", ids, err)
	}
}

func TestUnitSessionTreeTruncatesADeepChainWithoutCrossingRoots(t *testing.T) {
	f := newSessionUnit(t, Options{})
	root, _ := rootAndChild()
	chain := []Session{root}
	for i := 1; i <= maxTreeDepth+2; i++ {
		chain = append(chain, Session{ID: fmt.Sprintf("depth-%d", i), ParentID: chain[i-1].ID})
	}
	f.list(chain...)
	tree, err := f.Tree(t.Context())
	if err != nil || len(tree) != 1 {
		t.Fatalf("tree root lost: %+v %v", tree, err)
	}
	for i := 0; i < maxTreeDepth; i++ {
		if tree[0].ID != chain[i].ID || len(tree[0].Children) != 1 {
			t.Fatalf("unexpected edge at depth %d: %+v", i, tree[0])
		}
		tree = tree[0].Children
	}
	if tree[0].ID != chain[maxTreeDepth].ID || len(tree[0].Children) > 0 {
		t.Fatalf("main tree leaked past max depth: %+v", tree[0])
	}
}

func (f sessionUnit) cleanupRefs(tables map[string]string) {
	for _, table := range []string{"messages", "tasks", "workflows", "schedules", "teams", "team_members"} {
		id := tables[table]
		f.has(table, id != "")
		if id == "" {
			continue
		}
		column := "session_id"
		if table == "teams" {
			column = "lead_session_id"
		}
		f.query("SELECT DISTINCT " + column + " FROM " + table).WillReturnRows(sqlmock.NewRows([]string{column}).AddRow(id)).RowsWillBeClosed()
	}
}

func (f sessionUnit) cleanupDelete(ids ...driver.Value) {
	for _, table := range []string{"spec_transitions", "spec_evidence", "specs", "session_overviews"} {
		if table == "spec_evidence" {
			f.has(table, false) // installations from before the evidence table
			continue
		}
		f.has(table, true)
		f.exec("DELETE FROM "+table+" WHERE session_id IN (", ids...).WillReturnResult(sqlmock.NewResult(0, int64(len(ids))))
	}
}

func TestUnitSessionStartPrunesOrphansAndRepairsMissingSpecsBeforeSubscription(t *testing.T) {
	events := eventlog.New(nil)
	defer events.Close()
	f := newSessionUnit(t, Options{Events: events})
	all := sqlmock.NewRows([]string{"id", "parent_id"}).AddRow("main", "").AddRow("parent", "main").AddRow("message", "parent").
		AddRow("task", "main").AddRow("workflow", "main").AddRow("schedule", "main").AddRow("team", "main").
		AddRow("member", "main").AddRow("unreferenced", "main").AddRow("new-empty", "parent")
	f.mock.ExpectBegin()
	f.query("SELECT id, parent_id FROM sessions").WillReturnRows(all).RowsWillBeClosed()
	f.cleanupRefs(map[string]string{"messages": "message", "tasks": "task", "workflows": "workflow", "schedules": "schedule", "teams": "team", "team_members": "member"})
	f.cleanupDelete("unreferenced", "new-empty")
	f.exec("DELETE FROM sessions WHERE id IN (?,?)", "unreferenced", "new-empty").WillReturnResult(sqlmock.NewResult(0, 2))
	f.mock.ExpectCommit()
	f.query("LEFT JOIN specs p ON p.session_id = s.id WHERE p.id IS NULL").WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow("parent", 11)).RowsWillBeClosed()
	f.mock.ExpectBegin()
	f.exec("INSERT OR IGNORE INTO specs(", "spec-parent", "parent", "draft", 11, 11).WillReturnResult(sqlmock.NewResult(0, 1))
	f.mock.ExpectCommit()
	if err := f.Start(nil); err != nil || f.ctx == nil || f.unsub == nil {
		t.Fatalf("start failed to open subscription after cleanup: %v", err)
	}
	if err := f.Stop(t.Context()); err != nil || !errors.Is(f.ctx.Err(), context.Canceled) {
		t.Fatalf("stop did not release subscription: %v / %v", err, f.ctx.Err())
	}
}

func TestUnitSessionStartupCleanupRollsBackWhenDeletingOldProjectionFails(t *testing.T) {
	f := newSessionUnit(t, Options{})
	f.mock.ExpectBegin()
	f.query("SELECT id, parent_id FROM sessions").WillReturnRows(sqlmock.NewRows([]string{"id", "parent_id"}).AddRow("main", "").AddRow("empty", "main"))
	f.cleanupRefs(nil)
	f.has("spec_transitions", true)
	f.exec("DELETE FROM spec_transitions WHERE session_id IN (?)", "empty").WillReturnError(errors.New("temporary projection lock"))
	f.mock.ExpectRollback()
	f.cleanupEmptySessions(t.Context())
}

func TestUnitSessionStartupDoesNotPruneWhenSessionReadFailsOrPrimaryTreeIsEmpty(t *testing.T) {
	f := newSessionUnit(t, Options{})
	f.mock.ExpectBegin()
	f.query("SELECT id, parent_id FROM sessions").WillReturnError(errors.New("read operation unavailable"))
	f.mock.ExpectRollback()
	f.cleanupEmptySessions(t.Context())
	f.mock.ExpectBegin()
	f.query("SELECT id, parent_id FROM sessions").WillReturnRows(sqlmock.NewRows([]string{"id", "parent_id"}).AddRow("main", ""))
	f.cleanupRefs(nil)
	f.mock.ExpectCommit()
	f.cleanupEmptySessions(t.Context())
	if len(f.drafts) != 0 {
		t.Fatalf("startup cleanup introduced drafts: %v", f.drafts)
	}
}

func TestUnitSessionStartupRetainsCandidateOnIncompleteReferenceRead(t *testing.T) {
	const candidate = "has-work"
	fault := errors.New("database unavailable for scan")
	for _, tc := range []struct{ table, stage, diagnostic string }{
		{"sessions", "bad row", "读取 sessions 记录"},
		{"sessions", "cursor", "遍历 sessions"},
		{"messages", "table lookup", "检查 messages 表"},
		{"messages", "query", "查询 messages"},
		{"tasks", "bad row", "读取 tasks 记录"},
		{"workflows", "cursor", "遍历 workflows"},
		{"schedules", "query", "查询 schedules"},
		{"teams", "cursor", "遍历 teams"},
		{"team_members", "bad row", "读取 team_members 记录"},
	} {
		t.Run(tc.table+"/"+tc.stage, func(t *testing.T) {
			f := newSessionUnit(t, Options{})
			var output bytes.Buffer
			f.log = slog.New(slog.NewTextHandler(&output, nil))
			load := func() *sqlmock.ExpectedQuery {
				return f.query("SELECT id, parent_id FROM sessions")
			}
			sessions := func() *sqlmock.Rows {
				return sqlmock.NewRows([]string{"id", "parent_id"}).AddRow("main", "").AddRow(candidate, "main")
			}
			f.mock.ExpectBegin()
			rows := sessions()
			if tc.table == "sessions" {
				if tc.stage == "bad row" {
					rows.AddRow(nil, "main")
				} else {
					rows.AddRow("another", candidate).RowError(2, fault)
				}
			}
			load().WillReturnRows(rows).RowsWillBeClosed()
			if tc.table != "sessions" {
				for _, name := range []string{"messages", "tasks", "workflows", "schedules", "teams", "team_members"} {
					if name != tc.table {
						f.has(name, false)
						continue
					}
					if tc.stage == "table lookup" {
						f.query("FROM sqlite_master WHERE type='table' AND name", name).WillReturnError(fault)
						break
					}
					f.has(name, true)
					column := "session_id"
					if name == "teams" {
						column = "lead_session_id"
					}
					read := f.query("SELECT DISTINCT " + column + " FROM " + name)
					switch tc.stage {
					case "query":
						read.WillReturnError(fault)
					case "bad row":
						read.WillReturnRows(sqlmock.NewRows([]string{column}).AddRow(nil)).RowsWillBeClosed()
					case "cursor":
						read.WillReturnRows(sqlmock.NewRows([]string{column}).AddRow("main").AddRow(candidate).RowError(1, fault)).RowsWillBeClosed()
					}
					break
				}
			}
			f.mock.ExpectRollback()
			f.cleanupEmptySessions(t.Context())
			if !strings.Contains(output.String(), tc.diagnostic) || strings.Contains(output.String(), "已清理空会话") {
				t.Fatalf("incomplete reference read was misreported or hid its source: %s", &output)
			}

			output.Reset()
			f.mock.ExpectBegin()
			load().WillReturnRows(sessions()).RowsWillBeClosed()
			f.cleanupRefs(nil)
			f.cleanupDelete(candidate)
			f.exec("DELETE FROM sessions WHERE id IN (?)", candidate).WillReturnResult(sqlmock.NewResult(0, 1))
			f.mock.ExpectCommit()
			f.cleanupEmptySessions(t.Context())
			if !strings.Contains(output.String(), "已清理空会话") || !strings.Contains(output.String(), candidate) {
				t.Fatalf("complete retry did not prune the unreferenced candidate: %s", &output)
			}
		})
	}
}
