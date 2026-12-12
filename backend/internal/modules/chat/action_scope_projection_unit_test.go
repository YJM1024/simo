package chat

import (
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestUnitScopedListsRejectConflictingSessionsAndPartialReads(t *testing.T) {
	for _, name := range []string{"session.decisions", "schedule.list"} {
		t.Run(name, func(t *testing.T) {
			f := unitLoop(t)
			for _, scope := range []string{"", "child"} {
				_, err := f.m.executeAction(t.Context(), scope, name, map[string]any{"sessionId": "other"})
				var failure *actionError
				if !errors.As(err, &failure) || failure.Status != 404 {
					t.Fatalf("scope %q: %v", scope, err)
				}
			}
			for _, bad := range []bool{false, true} {
				query := "FROM decisions d"
				rows := sqlmock.NewRows([]string{"id", "turn_id", "kind", "payload", "created_at"}).AddRow("d", "t", "result", "{}", 10).AddRow("bad", "t", "result", "{}", "private damaged date")
				if name == "schedule.list" {
					query = "FROM schedules WHERE session_id = "
					rows = scheduleTestRow(Schedule{ID: "first", SessionID: "main"}).AddRow("unreadable", "main", "Second", "daily", "08:00", "UTC", "text", 1, 0, 0, "", 1, 10, "private damaged date")
				}
				if !bad {
					rows.RowError(1, errors.New("private stream error"))
				}
				f.sql.ExpectQuery(query).WithArgs("main").WillReturnRows(rows).RowsWillBeClosed()
				response := sol30Request(t, f.m, "POST", "/api/actions/"+name, "{}", "", 500)
				sol30ErrorCode(t, response, "ACTION_INTERNAL")
				if response["data"] != nil || strings.Contains(sol30JSON(t, response), "private") || len(f.events.entries) != 0 {
					t.Fatalf("partial read leaked data or received a success audit: %v", response)
				}
			}
		})
	}
}
