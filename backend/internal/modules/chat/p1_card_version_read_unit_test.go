package chat

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestUnitP1CardVersionReadNeverReturnsPartialHistory(t *testing.T) {
	for _, failure := range []string{"row could not be scanned", "cursor failed after one revision"} {
		t.Run(failure, func(t *testing.T) {
			f := unitLoop(t)
			f.sql.ExpectQuery(`FROM message_cards WHERE id=\? AND session_id=\?`).WithArgs("card", "owner").
				WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "message_id", "schema_json", "fallback_text", "version", "status", "expires_at", "created_at", "updated_at"}).
					AddRow("card", "owner", "msg", `{"title":"月末凭证"}`, "凭证", 2, "active", 0, 1, 2))
			versions := sqlmock.NewRows([]string{"version", "schema_json", "fallback_text", "reason", "created_at"}).
				AddRow(2, `{"title":"修订"}`, "带修订", "原修订说明", 2)
			if failure == "row could not be scanned" {
				versions.AddRow("bad index", "{}", "", "", 1)
			} else {
				versions.AddRow(1, "{}", "", "", 1).RowError(1, errors.New("cursor interrupted"))
			}
			f.sql.ExpectQuery("FROM card_versions WHERE card_id=").WithArgs("card").WillReturnRows(versions).RowsWillBeClosed()
			result, err := f.m.executeConversationAction(t.Context(), "owner", "ui.card.versions", map[string]any{"id": "card"})
			if result != nil || err == nil || len(f.events.entries) != 0 {
				t.Fatalf("unreadable historical revision exposed partial data: %v / %v", result, err)
			}
		})
	}
}
