package chat

import (
	"database/sql"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestUnitP1PublicCardRecoveryKeepsFailedDirectActionReceipt(t *testing.T) {
	f := unitLoop(t)
	port := &sol30SessionPort{err: errors.New("会话已经归档")}
	f.m.sessions = port
	schema := fiveCardSchema("session.rename")
	sol30CardRow(t, f, "owner", "active", schema)
	const body = `{"id":"owner","title":"准备确认的新标题"}`
	hash := hashCardPayload([]byte(body))
	sol30LookupUnclaimedCardAction(f, "inspect", hash)
	sol30ClaimCardAction(f, "inspect", hash)
	receipt := sol30FinishCardAction(f, "error", "inspect", hash)
	result := sol30Request(t, f.m, http.MethodPost, "/api/cards/card/actions/inspect", `{"payload":`+body+`}`, sol30Loopback, http.StatusInternalServerError)
	public := sol30ErrorCode(t, result, "CARD_ACTION_FAILED")
	if len(f.events.entries) != 0 || receipt.result.OK || receipt.result.Status != http.StatusInternalServerError ||
		!reflect.DeepEqual(receipt.result.Error, public) || receipt.result.MessageID != "" || receipt.result.Result != nil ||
		!reflect.DeepEqual(port.calls, []string{"rename:owner"}) {
		t.Fatalf("failed direct action reported a submitted card or stored a different receipt: %+v / %v", receipt.result, result)
	}
}

func TestUnitP1PublicCardRecoveryRefusesPrivilegeBeforeClaimingAnAction(t *testing.T) {
	for _, tc := range []struct {
		name string
		args map[string]any
		body string
	}{
		{"binding asks for unrestricted permissions", map[string]any{"sandbox_permissions": "require_escalated"}, `{"payload":{"id":"owner","title":"应保留原名"}}`},
		{"user payload asks to bypass the current grant", nil, `{"payload":{"id":"owner","title":"应保留原名","justification":"未经批准"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			schema := fiveCardSchema("session.rename")
			if tc.args != nil {
				sol30Object(t, schema["actions"].([]any)[0])["args"] = tc.args
			}
			sol30CardRow(t, f, "owner", "active", schema)
			result := sol30Request(t, f.m, http.MethodPost, "/api/cards/card/actions/inspect", tc.body, sol30Loopback, http.StatusForbidden)
			sol30ErrorCode(t, result, "CARD_FORBIDDEN")
			if len(f.events.entries) != 0 || result["result"] != nil || result["approvalId"] != nil {
				t.Fatalf("refused action left a receipt or presented an unauthorized result: %v", result)
			}
		})
	}
}

func TestUnitP1PublicCardRecoveryDistinguishesRejectedClaimFromUnreadableReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, code, userHint string
		readError            error
	}{
		{"definitely unaccepted", "CARD_ACTION_UNAVAILABLE", "稍后重试", sql.ErrNoRows},
		{"outcome cannot be determined", "CARD_ACTION_OUTCOME_UNVERIFIED", "先刷新查看", errors.New("private storage diagnostic")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			sol30CardRow(t, f, "owner", "active", fiveCardSchema("session.rename"))
			hash := hashCardPayload([]byte("{}"))
			sol30LookupUnclaimedCardAction(f, "inspect", hash)
			f.sql.ExpectBegin()
			f.sql.ExpectExec("INSERT INTO card_action_receipts").WithArgs("card", "inspect", hash,
				"card:inspect:"+hash, sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnError(errors.New("private write diagnostic"))
			f.sql.ExpectRollback()
			f.sql.ExpectQuery("SELECT status,result_json FROM card_action_receipts").WithArgs("card", "inspect", hash).
				WillReturnError(tc.readError)
			result := sol30Request(t, f.m, http.MethodPost, "/api/cards/card/actions/inspect", "{}", sol30Loopback, http.StatusServiceUnavailable)
			err := sol30ErrorCode(t, result, tc.code)
			if len(f.events.entries) != 0 || !strings.Contains(stringArg(err, "message"), tc.userHint) ||
				strings.Contains(stringArg(err, "message"), "private") || result["result"] != nil {
				t.Fatalf("failed claim reported committed work or exposed a storage diagnostic: %v", result)
			}
		})
	}
}

func TestUnitP1PublicCardRecoveryPreservesAKnownDamagedReceipt(t *testing.T) {
	for _, tc := range []struct {
		name       string
		claimRace  bool
		wantWrites int
	}{
		{"initial lookup", false, 0},
		{"after a competing claim", true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			counter := &slotCountWrites{chatStore: f.m.store}
			f.m.store = counter
			sol30CardRow(t, f, "owner", "active", fiveCardSchema("session.rename"))
			hash := hashCardPayload([]byte("{}"))
			if tc.claimRace {
				sol30LookupUnclaimedCardAction(f, "inspect", hash)
				f.sql.ExpectBegin()
				f.sql.ExpectExec("INSERT INTO card_action_receipts").WithArgs("card", "inspect", hash,
					"card:inspect:"+hash, sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnError(errors.New("receipt already exists"))
				f.sql.ExpectRollback()
			}
			f.sql.ExpectQuery("SELECT status,result_json FROM card_action_receipts").WithArgs("card", "inspect", hash).
				WillReturnRows(sqlmock.NewRows([]string{"status", "result"}).AddRow("done", "{incomplete saved response"))
			result := sol30Request(t, f.m, http.MethodPost, "/api/cards/card/actions/inspect", "{}", sol30Loopback, http.StatusInternalServerError)
			err := sol30ErrorCode(t, result, "CARD_INTERNAL")
			if counter.total != tc.wantWrites || len(f.events.entries) != 0 || result["approvalId"] != nil || result["result"] != nil ||
				!strings.Contains(stringArg(err, "message"), "回执损坏") || strings.Contains(stringArg(err, "message"), "incomplete saved response") {
				t.Fatalf("damaged receipt was overwritten, dispatched, or reclassified: writes=%d response=%v", counter.total, result)
			}
		})
	}
}
