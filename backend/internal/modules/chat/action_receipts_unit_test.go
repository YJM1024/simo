package chat

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestUnitActionRequestIdentityNormalizesOnlyTransportAndScopesToActor(t *testing.T) {
	policy := permissionSettings{Approval: "on-request", Sandbox: "workspace-write"}
	input := map[string]any{"idempotencyKey": "ref-1", "title": "report", "sessionId": "main", "session": "main", "dryRun": false, "dry_run": false, "_positional": []string{"report"}}
	key, fp, err := actionRequestIdentity("main", "operator:session.create", input, policy)
	if err != nil || len(key) != 64 || key == fp {
		t.Fatal(key, fp, err)
	}
	for _, tc := range []struct {
		scope, name string
		perms       permissionSettings
		same        bool
	}{
		{"main", "operator:session.create", policy, true}, {"other", "operator:session.create", policy, false}, {"main", "agent:session.create", policy, false}, {"main", "operator:session.create", permissionSettings{Approval: "never"}, false},
	} {
		other, h, err := actionRequestIdentity(tc.scope, tc.name, map[string]any{"title": "report", "idempotencyKey": "ref-1"}, tc.perms)
		if err != nil || (key == other) != tc.same || (h == fp) != tc.same {
			t.Fatal(tc, other, h, err)
		}
	}
	k2, h2, err := actionRequestIdentity("main", "operator:session.create", map[string]any{"title": "report"}, policy)
	if err != nil || k2 != fp || h2 != fp {
		t.Fatal(k2, h2, err)
	}
	for _, args := range []map[string]any{{"idempotencyKey": " "}, {"title": make(chan string)}} {
		if _, _, err := actionRequestIdentity("main", "session.create", args, policy); err == nil {
			t.Fatal(args)
		}
	}
}
func TestUnitActionReceiptRefusesUnconfirmedResultsAndAllowsSafeCorrections(t *testing.T) {
	for _, tc := range []struct{ name, code string }{
		{"claim", "ACTION_RECEIPT_UNAVAILABLE"}, {"rows", "ACTION_RECEIPT_UNAVAILABLE"}, {"success", ""}, {"replay", ""}, {"conflict", "ACTION_KEY_CONFLICT"}, {"corrupt", "ACTION_OUTCOME_UNKNOWN"}, {"save", "ACTION_OUTCOME_UNKNOWN"}, {"lost", "ACTION_OUTCOME_UNKNOWN"}, {"uncertain", "ERROR_AFTER_ACTION"}, {"encoding", "ACTION_OUTCOME_UNKNOWN"}, {"invalid", "INVALID_ACTION_ARGS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := unitLoop(t)
			fault := errors.New("storage offline")
			f.sql.ExpectBegin()
			insert := f.sql.ExpectExec("INSERT INTO action_execution_receipts").WithArgs("key", "hash", sqlmock.AnyArg())
			executed := true
			switch tc.name {
			case "claim", "rows":
				executed = false
				if tc.name == "claim" {
					insert.WillReturnError(fault)
				} else {
					insert.WillReturnResult(sqlmock.NewErrorResult(fault))
				}
				f.sql.ExpectRollback()
			case "replay", "corrupt", "conflict":
				executed = false
				insert.WillReturnResult(sqlmock.NewResult(0, 0))
				hash, payload := "hash", `{"id":"original"}`
				if tc.name == "conflict" {
					hash = "other"
				}
				if tc.name == "corrupt" {
					payload = "{"
				}
				f.sql.ExpectQuery("SELECT request_hash,response_json FROM action_execution_receipts").WithArgs("key").WillReturnRows(sqlmock.NewRows([]string{"hash", "body"}).AddRow(hash, payload))
				f.sql.ExpectCommit()
			default:
				insert.WillReturnResult(sqlmock.NewResult(1, 1))
				f.sql.ExpectCommit()
				if tc.name != "encoding" && tc.name != "uncertain" {
					f.sql.ExpectBegin()
					var save *sqlmock.ExpectedExec
					if tc.name == "invalid" {
						save = f.sql.ExpectExec("DELETE FROM action_execution_receipts").WithArgs("key")
					} else {
						save = f.sql.ExpectExec("UPDATE action_execution_receipts").WithArgs(`{"id":"original"}`, "key")
					}
					switch tc.name {
					case "save":
						save.WillReturnError(fault)
						f.sql.ExpectRollback()
					case "lost":
						save.WillReturnResult(sqlmock.NewResult(0, 0))
						f.sql.ExpectRollback()
					default:
						save.WillReturnResult(sqlmock.NewResult(1, 1))
						f.sql.ExpectCommit()
					}
				}
			}
			called := false
			data, err := f.m.performActionOnce(t.Context(), "key", "hash", func() (any, error) {
				called = true
				switch tc.name {
				case "encoding":
					return make(chan struct{}), nil
				case "invalid":
					return nil, &actionError{Code: "INVALID_ACTION_ARGS", Status: 400}
				case "uncertain":
					return nil, &actionError{Code: "ERROR_AFTER_ACTION", Status: 500}
				}
				return map[string]string{"id": "original"}, nil
			})
			if called != executed {
				t.Fatal("unexpected effect", called)
			}
			if tc.code == "" {
				if raw, _ := json.Marshal(data); err != nil || string(raw) != `{"id":"original"}` {
					t.Fatal(data, err)
				}
			} else if varErr := new(actionError); !errors.As(err, &varErr) || varErr.Code != tc.code {
				t.Fatal(err)
			}
		})
	}
}

func TestUnitActionReceiptUsesBoundContextForExplicitRequests(t *testing.T) {
	f := unitLoop(t)
	ctx := t.Context()
	args := map[string]any{"theme": "dark", "idempotencyKey": "test"}
	if _, err := f.m.executeAction(ctx, "main", "ui.theme.set", map[string]any{"idempotencyKey": false}); err == nil {
		t.Fatal("invalid key accepted")
	}
	key, h, _ := actionRequestIdentity("main", "agent:ui.theme.set", args, f.m.currentPermissions("main"))
	f.sql.ExpectBegin()
	f.sql.ExpectExec("INSERT INTO action_execution_receipts").WithArgs(key, h, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectCommit()
	if _, err := f.m.executeAction(ctx, "main", "ui.theme.set", args); err == nil {
		t.Fatal("missing journal accepted")
	}
	if args["idempotencyKey"] != "test" {
		t.Fatal("mutated caller")
	}
}

func TestUnitActionRequestIdentityBindsTeamOwnerTargetWithinLeadScope(t *testing.T) {
	p := permissionSettings{Approval: "ask", Sandbox: "workspace-write"}
	sign := func(target string) (string, string, error) {
		return actionRequestIdentity("lead", "agent:team.owner.set", map[string]any{"sessionId": target, "teamId": "alpha", "agentId": "builder", "idempotencyKey": "step"}, p)
	}
	key1, fp1, err := sign("member-one")
	if err != nil {
		t.Fatal(err)
	}
	key2, fp2, err := sign("member-two")
	if err != nil || key1 != key2 || fp1 == fp2 {
		t.Fatal(key1, key2, fp1, fp2, err)
	}
	if _, _, err := sign(""); err == nil {
		t.Fatal("missing member could replay a legacy result")
	}
}
