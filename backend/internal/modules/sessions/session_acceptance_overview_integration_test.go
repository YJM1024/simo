package sessions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"

	coreagent "simo/internal/core/agent"
	coresession "simo/internal/core/session"
)

func TestIntegrationSessionAcceptanceChildBatchCommitsSpecsAndRelatedWorkTogether(t *testing.T) {
	app := i95OpenSessions(t, t.TempDir())
	ctx := t.Context()
	app.exec(t, "CREATE TABLE child_work_receipts(session_id TEXT NOT NULL UNIQUE)")
	type candidate = coresession.ChildCreation
	numbers := func(table string) int {
		t.Helper()
		var n int
		if err := app.db.QueryRow(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := numbers("sessions")
	write := func(tx *sql.Tx, created []coresession.Session) error {
		for _, session := range created {
			if _, err := tx.ExecContext(ctx, "INSERT INTO child_work_receipts VALUES (?)", session.ID); err != nil {
				return err
			}
		}
		return nil
	}
	for _, tc := range []struct {
		name, parent   string
		children       []candidate
		failAfterFirst bool
	}{
		{"unknown owner prevents even the first child", "main", []candidate{{Title: "有效"}, {Title: "错误", OwnerAgentID: "unknown-member"}}, false},
		{"unknown parent creates no orphan", "nonexistent-parent", []candidate{{}}, false},
		{"later work failure rolls back all children and specs", "", []candidate{{}, {Title: "后续"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var proposed []string
			created, err := app.session.CreateChildrenWith(ctx, tc.parent, tc.children, func(tx *sql.Tx, ss []coresession.Session) error {
				for _, s := range ss {
					proposed = append(proposed, s.ID)
				}
				if !tc.failAfterFirst {
					t.Fatal("invalid candidate reached caller write")
				}
				if err := write(tx, ss); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, "INSERT INTO child_work_receipts VALUES (?)", ss[0].ID)
				return err
			})
			if err == nil || len(created) > 0 || numbers("sessions") != before || numbers("child_work_receipts") != 0 {
				t.Fatalf("partial children: %+v %v", created, err)
			}
			if tc.failAfterFirst && len(proposed) != 2 {
				t.Fatalf("missing provisional children: %v", proposed)
			}
			for _, id := range proposed {
				if _, err := app.session.GetBySession(ctx, id); err == nil {
					t.Fatalf("spec leaked for rolled-back child %v", id)
				}
			}
		})
	}
	created, err := app.session.CreateChildrenWith(ctx, "", []candidate{{}, {Title: "下一步", OwnerAgentID: "agent:reviewer"}}, write)
	if err != nil || len(created) != 2 || numbers("sessions") != before+2 || numbers("child_work_receipts") != 2 {
		t.Fatalf("retry: %+v %v", created, err)
	}
	for i, s := range created {
		if s.ParentID != "main" || app.session.OwnerAgentID(ctx, s.ID) != s.OwnerAgentID {
			t.Fatalf("child owner or parent changed: %+v", s)
		}
		if _, err := app.session.GetBySession(ctx, s.ID); err != nil {
			t.Errorf("missing committed spec for child %s: %v", s.ID, err)
		}
		if i == 0 && (s.Title != "子会话" || s.OwnerAgentID != coreagent.DefaultID) {
			t.Fatalf("default child: %+v", s)
		}
	}
	if got := app.session.OwnerAgentID(ctx, "no-longer-present"); got != coreagent.DefaultID {
		t.Errorf("missing owner fallback: %v", got)
	}
}

func TestIntegrationSessionAcceptanceLegacyOverviewKeepsRecentTimelineAndReadableSummary(t *testing.T) {
	app := i95OpenSessions(t, t.TempDir())
	session := app.create(t, "main", "旧版数据的会话", false)
	var timeline []TimelineItem
	var pending []string
	for i := 8; i >= 1; i-- {
		timeline = append(timeline, TimelineItem{At: int64(i), Text: fmt.Sprintf("第%d次核对", i)})
		pending = append(pending, fmt.Sprintf("第%d项", i))
	}
	timeline = append(timeline, TimelineItem{At: 99, Text: " "})
	timelineJSON, err := json.Marshal(timeline)
	if err != nil {
		t.Fatal(err)
	}
	pendingJSON, err := json.Marshal(pending)
	if err != nil {
		t.Fatal(err)
	}
	app.exec(t, `INSERT INTO session_overviews(session_id,goal,constraints,current,completed,pending,notes,timeline,version,updated_at) VALUES(?,'遗留目标','日程；纸件','处理中','',''||?,'',?,27,400)`, session.ID, string(pendingJSON), string(timelineJSON))
	var got struct{ Overview Overview }
	app.request(t, http.MethodGet, "/api/sessions/"+session.ID+"/overview", "", 200, &got)
	o := got.Overview
	if o.Goal != "遗留目标" || o.Version != 27 || !slices.Equal(o.Constraints, []string{"日程", "纸件"}) || len(o.Completed) != 0 || len(o.Pending) != 6 || len(o.Timeline) != 6 {
		t.Fatalf("visible legacy overview: %+v", o)
	}
	if o.Pending[0] != "第8项。" || o.Pending[len(o.Pending)-1] == "第3项。" {
		t.Fatalf("pending summary silently dropped excess entries: %v", o.Pending)
	}
	for i, item := range o.Timeline {
		if item.At != int64(i+3) || item.Text != fmt.Sprintf("第%d次核对。", i+3) {
			t.Fatalf("wrong visible timeline: %v", o.Timeline)
		}
	}
	var stored string
	if err := app.db.QueryRow(context.Background(), "SELECT timeline FROM session_overviews WHERE session_id=?", session.ID).Scan(&stored); err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if stored != string(timelineJSON) {
		t.Error("read rewrote the old session timeline")
	}
}
