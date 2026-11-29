package chat

import (
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"simo/internal/core/eventlog"
)

func TestUnitSol95CardActionUpdateValidatesLegacyCardAndRollsBackFailedRevision(t *testing.T) {
	const path = "/api/actions/ui.update_card"
	f := unitLoop(t)
	previous := fiveCardSchema("")
	next := fiveCardSchema("")
	next["title"] = "验收记录"
	previousJSON, nextJSON := sol30JSON(t, previous), sol30JSON(t, next)
	for _, tc := range []struct {
		name, writeError string
	}{
		{"history store error", "history"},
		{"current card write error", "current"},
		{"successful revision", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sol30CardRow(t, f, "owner", "active", previous)
			f.sql.ExpectBegin()
			history := f.sql.ExpectExec("INSERT INTO card_versions").WithArgs("card", 3, nextJSON, "旧文本", "repair card", sqlmock.AnyArg())
			if tc.writeError == "history" {
				history.WillReturnError(errors.New("history unavailable"))
				f.sql.ExpectRollback()
			} else {
				history.WillReturnResult(sqlmock.NewResult(1, 1))
				update := f.sql.ExpectExec("UPDATE message_cards SET schema_json").WithArgs(nextJSON, "旧文本", 3, "active", sqlmock.AnyArg(), "card")
				if tc.writeError == "current" {
					update.WillReturnError(errors.New("current card unavailable"))
					f.sql.ExpectRollback()
				} else {
					update.WillReturnResult(sqlmock.NewResult(1, 1))
					f.sql.ExpectCommit()
				}
			}
			body := sol30JSON(t, map[string]any{"sessionId": "owner", "cardId": "card", "baseVersion": 2, "card": next, "reason": " repair card "})
			if tc.writeError != "" {
				ret := sol30Request(t, f.m, "POST", path, body, "", 500)
				sol30ErrorCode(t, ret, "ACTION_INTERNAL")
				if len(f.events.entries) != 0 {
					t.Fatalf("rolled back card version emitted events: %v", f.events.kinds())
				}
				f.sql.ExpectQuery("SELECT version,schema_json").WithArgs("card").
					WillReturnRows(sqlmock.NewRows([]string{"version", "schema_json", "fallback_text", "reason", "created_at"}).
						AddRow(2, previousJSON, "旧文本", "original", 1)).RowsWillBeClosed()
				res := sol30Request(t, f.m, "GET", "/api/cards/card/versions", "", "", 200)
				rows := res["versions"].([]any)
				if len(rows) != 1 || sol30Object(t, rows[0])["version"] != float64(2) {
					t.Fatalf("failed revision represented in history: %v", res)
				}
				return
			}
			ret := sol30Request(t, f.m, "POST", path, body, "", 200)
			data := sol30Object(t, ret["data"])
			if data["version"] != float64(3) || data["title"] != "验收记录" ||
				data["fallbackText"] != "旧文本" || data["status"] != "active" ||
				!reflect.DeepEqual(f.events.kinds(), []string{eventlog.TypeCardUpdated, eventlog.TypeActionExecuted}) {
				t.Fatalf("legacy card update lost current revision or fallback: %v, %v", ret, f.events.kinds())
			}
		})
	}
}

func TestUnitSol95CardActionUpdateRejectsUnpopulatedFallbackAndMalformedSchema(t *testing.T) {
	f := unitLoop(t)
	const path = "/api/actions/ui.update_card"
	f.sql.ExpectQuery("SELECT id,session_id,message_id,schema_json").WithArgs("missing").WillReturnError(sql.ErrNoRows)
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", path, `{"sessionId":"owner","cardId":"missing"}`, "", 404), "CARD_NOT_FOUND")
	for _, shape := range []string{"schema", "card"} {
		sol30CardRow(t, f, "owner", "active", fiveCardSchema(""))
		body := sol30JSON(t, map[string]any{"sessionId": "owner", "cardId": "card", shape: map[string]any{"blocks": []any{}}})
		sol30ErrorCode(t, sol30Request(t, f.m, "POST", path, body, "", 400), "CARD_SCHEMA_INVALID")
	}
	f.sql.ExpectQuery("SELECT id,session_id,message_id,schema_json").WithArgs("card").
		WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "message_id", "schema_json", "fallback_text", "version", "status",
			"expires_at", "created_at", "updated_at"}).
			AddRow("card", "owner", "message", sol30JSON(t, fiveCardSchema("")), " ", 2, "active", 0, 10, 10))
	sol30ErrorCode(t, sol30Request(t, f.m, "POST", path, `{"sessionId":"owner","cardId":"card","baseVersion":2}`, "", 400), "CARD_FALLBACK_REQUIRED")
	if len(f.events.entries) != 0 {
		t.Fatalf("rejected card change published revision: %v", f.events.kinds())
	}
}

func TestUnitSol95CardEndpointRejectsInactiveActionsBeforeClaimingReceipt(t *testing.T) {
	for _, state := range []string{"disabled", "expired", "submitted", "missing"} {
		t.Run(state, func(t *testing.T) {
			f := unitLoop(t)
			if state == "missing" {
				f.sql.ExpectQuery("SELECT id,session_id,message_id,schema_json").WithArgs("card").WillReturnError(sql.ErrNoRows)
				sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/cards/card/actions/inspect", "{}", "", 404), "CARD_NOT_FOUND")
			} else {
				sol30CardRow(t, f, "owner", state, fiveCardSchema("session.get"))
				hash := hashCardPayload([]byte("{}"))
				f.sql.ExpectQuery("SELECT status,result_json FROM card_action_receipts").WithArgs("card", "inspect", hash).WillReturnError(sql.ErrNoRows)
				sol30ErrorCode(t, sol30Request(t, f.m, "POST", "/api/cards/card/actions/inspect", "{}", "", 409), "CARD_NOT_ACTIONABLE")
			}
			if len(f.events.entries) != 0 {
				t.Fatalf("inactive card action had side effects: %v", f.events.kinds())
			}
		})
	}
}
