package chat

import (
	"database/sql"
	"errors"
	"reflect"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
	coreSession "simo/internal/core/session"
)

func TestUnitSol30ReadCursorAdvancesOncePerVisibleMessage(t *testing.T) {
	f := unitLoop(t)
	f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "owner"}, {ID: "empty"}}}
	query := regexp.QuoteMeta("SELECT id, at, rowid FROM messages WHERE session_id = ? AND internal = 0 ORDER BY at DESC, rowid DESC LIMIT 1")
	f.sql.ExpectQuery(query).WithArgs("empty").WillReturnError(sql.ErrNoRows)
	empty := sol30Request(t, f.m, "POST", "/api/sessions/empty/read", "", "", 200)
	if empty["sessionId"] != "empty" || empty["hasUnread"] != false || empty["position"] != nil || len(f.events.entries) != 0 {
		t.Fatalf("marking an empty session read made a cursor: %v, %v", empty, f.events.entries)
	}
	for _, tc := range []struct {
		id       string
		order    int64
		affected int64
		events   int
	}{
		{"last", 5, 1, 1},
		{"last", 5, 0, 1},
		{"later-in-same-millisecond", 6, 1, 2},
	} {
		f.sql.ExpectQuery(query).WithArgs("owner").
			WillReturnRows(sqlmock.NewRows([]string{"id", "at", "rowid"}).AddRow(tc.id, 42, tc.order))
		f.sql.ExpectBegin()
		f.sql.ExpectExec("INSERT INTO session_read_cursors").WithArgs("owner", 42, tc.id, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, tc.affected))
		f.sql.ExpectCommit()
		resp := sol30Request(t, f.m, "POST", "/api/sessions/owner/read", "", "", 200)
		wantPosition := map[string]any{"at": float64(42), "order": float64(tc.order)}
		if resp["sessionId"] != "owner" || resp["hasUnread"] != false ||
			!reflect.DeepEqual(resp["position"], wantPosition) || len(f.events.entries) != tc.events {
			t.Fatalf("read write for %s (affected %d): %v, events %v", tc.id, tc.affected, resp, f.events.entries)
		}
		for index, entry := range f.events.entries {
			data, ok := entry.data.(sessionReadEvent)
			if !ok || entry.typ != eventlog.TypeSessionRead || data.SessionID != "owner" ||
				data.Position == nil || *data.Position != (messagePosition{At: 42, Order: int64(index + 5)}) {
				t.Fatalf("read notification leaked wrong scope: %+v", entry)
			}
		}
	}
}

func TestUnitSol30ReadCursorFailureLeavesUnreadNotificationUntouched(t *testing.T) {
	f := unitLoop(t)
	f.m.sessions = &sol30SessionPort{rows: []coreSession.Session{{ID: "owner"}}}
	for _, tc := range []struct {
		path, code string
		status     int
	}{
		{"/api/sessions/owner%2Fbad/read", "bad_request", 400},
		{"/api/sessions/absent/read", "not_found", 404},
	} {
		resp := sol30Request(t, f.m, "POST", tc.path, "", "", tc.status)
		if resp["code"] != tc.code {
			t.Fatalf("invalid session response: %v", resp)
		}
	}

	f.sql.ExpectQuery("SELECT id, at, rowid FROM messages").WithArgs("owner").
		WillReturnError(errors.New("message store offline"))
	response := sol30Request(t, f.m, "POST", "/api/sessions/owner/read", "", "", 500)
	if response["code"] != "internal" || response["hasUnread"] != nil {
		t.Fatalf("failed read incorrectly cleared unread marker: %v", response)
	}
	f.sql.ExpectQuery("SELECT id, at, rowid FROM messages").WithArgs("owner").
		WillReturnRows(sqlmock.NewRows([]string{"id", "at", "rowid"}).AddRow("last", 42, 5))
	f.sql.ExpectBegin()
	f.sql.ExpectExec("INSERT INTO session_read_cursors").WithArgs("owner", 42, "last", sqlmock.AnyArg()).
		WillReturnError(errors.New("cursor write failed"))
	f.sql.ExpectRollback()
	response = sol30Request(t, f.m, "POST", "/api/sessions/owner/read", "", "", 500)
	if response["code"] != "internal" || response["hasUnread"] != nil || len(f.events.entries) != 0 {
		t.Fatalf("failed read incorrectly emitted an event: %v, events=%v", response, f.events.entries)
	}
}

func TestUnitSol30UnreadSessionProjectionUsesVisibleAgentReplies(t *testing.T) {
	f := unitLoop(t)
	query := regexp.QuoteMeta("WHERE m.session_id = s.id AND m.role = ? AND m.internal = 0")
	f.sql.ExpectQuery(query).WithArgs(RoleAgent).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("owner").AddRow("child")).
		RowsWillBeClosed()
	items, err := f.m.UnreadSessionIDs(t.Context())
	if err != nil || !reflect.DeepEqual(items, map[string]bool{"owner": true, "child": true}) {
		t.Fatalf("unread sessions = %v (%v)", items, err)
	}
	failure := errors.New("stream stopped")
	f.sql.ExpectQuery(query).WithArgs(RoleAgent).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("owner").RowError(0, failure)).
		RowsWillBeClosed()
	if got, err := f.m.UnreadSessionIDs(t.Context()); len(got) != 0 || !errors.Is(err, failure) {
		t.Fatalf("unread projection silently ignored query failure: %v (%v)", got, err)
	}
}
