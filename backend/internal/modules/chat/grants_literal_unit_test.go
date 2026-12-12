package chat

import (
	"database/sql"
	"errors"
	"testing"

	"simo/internal/core/eventlog"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestUnitSessionGrantLiteralKeysRetainOriginalCaseAndPunctuation(t *testing.T) {
	f := unitLoop(t)
	if f.m.hasSessionGrant(t.Context(), "", "write", nil) {
		t.Fatal("unscoped permission")
	}
	for _, check := range []struct{ tool, value, key string }{
		{"write", "workspace/Report_80%.txt", "path:Report_80%.txt"},
		{"edit", "workspace/会议_纪要.md", "path:会议_纪要.md"},
	} {
		f.sql.ExpectQuery("SELECT 1 FROM approval_grants").WithArgs("owner", check.tool, check.key, check.key, sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"1"}).AddRow(1))
		if !f.m.hasSessionGrant(t.Context(), " owner ", check.tool, map[string]any{"file_path": check.value}) {
			t.Fatal(check)
		}
	}
}

func TestUnitSessionGrantExpirationUsesAuthoritativeDeadline(t *testing.T) {
	t.Setenv("SIMO_SESSION_GRANT_TTL_MS", "")
	if sessionGrantLifetime() != 86400000 {
		t.Fatal("wrong default grant lifetime")
	}
	f := unitLoop(t)
	f.m.runtimeCfg = defaultRuntimeConfig
	f.m.runtimeCfg.FakeNowMs = 5000
	for _, v := range []string{"0", "-1", "forever", "9999999999999999"} {
		t.Setenv("SIMO_SESSION_GRANT_TTL_MS", v)
		if sessionGrantLifetime() != 0 || f.m.hasSessionGrant(t.Context(), "main", "write", nil) {
			t.Fatal(v)
		}
		if err := addSessionGrantTx(t.Context(), nil, "main", "write", "path:note.txt", 5000); err == nil {
			t.Fatal("grant without a valid deadline")
		}
	}
	t.Setenv("SIMO_SESSION_GRANT_TTL_MS", "500")
	f.sql.ExpectBegin()
	f.sql.ExpectExec("INSERT OR IGNORE INTO approval_grants").WithArgs(sqlmock.AnyArg(), "main", "write", "path:note.txt", 5000, 5500).WillReturnResult(sqlmock.NewResult(1, 1))
	f.sql.ExpectCommit()
	if err := f.m.store.Write(t.Context(), func(tx *sql.Tx) error {
		return addSessionGrantTx(t.Context(), tx, "main", "write", "path:note.txt", 5000)
	}); err != nil {
		t.Fatal(err)
	}
	f.sql.ExpectQuery("SELECT 1 FROM approval_grants .*expires_at>").WithArgs("main", "write", "path:note.txt", "path:note.txt", 5000, 5000).WillReturnRows(sqlmock.NewRows([]string{"one"}).AddRow(1))
	if !f.m.hasSessionGrant(t.Context(), "main", "write", map[string]any{"file_path": "note.txt"}) {
		t.Fatal("valid grant not found")
	}
}

func TestUnitSessionGrantSweepCommitsOnlyCompleteRedactedAudits(t *testing.T) {
	for _, failure := range []string{"probe", "idle", "delete", "scan", "stream", "commit", "success"} {
		t.Run(failure, func(t *testing.T) {
			f := unitLoop(t)
			journal := &uiUnitJournal{loopEvents: f.events}
			f.m.events = journal
			offline := errors.New("storage unavailable")
			probe := f.sql.ExpectQuery("SELECT EXISTS.*approval_grants").WithArgs(700)
			if failure == "probe" {
				probe.WillReturnError(offline)
			} else {
				probe.WillReturnRows(sqlmock.NewRows([]string{"due"}).AddRow(failure != "idle"))
			}
			if failure != "probe" && failure != "idle" {
				f.sql.ExpectBegin()
				q := f.sql.ExpectQuery("DELETE FROM approval_grants.*RETURNING").WithArgs(700)
				rows := sqlmock.NewRows([]string{"id", "session_id", "tool", "expires_at"}).
					AddRow("grant-a", "owner", "write", 600).AddRow("grant-b", "coworker", "read", 700)
				switch failure {
				case "delete":
					q.WillReturnError(offline)
				case "scan":
					q.WillReturnRows(rows.AddRow("invalid", "owner", "write", nil))
				case "stream":
					q.WillReturnRows(rows.RowError(1, offline))
				default:
					q.WillReturnRows(rows)
				}
				switch failure {
				case "commit":
					f.sql.ExpectCommit().WillReturnError(offline)
				case "success":
					f.sql.ExpectCommit()
				default:
					f.sql.ExpectRollback()
				}
			}
			err := f.m.expireSessionGrants(t.Context(), 700)
			if (err == nil) != (failure == "idle" || failure == "success") {
				t.Fatalf("unexpected sweep result: %v", err)
			}
			if failure != "success" {
				if len(journal.saved) != 0 {
					t.Fatalf("early audit: %+v", journal.saved)
				}
				return
			}
			if len(journal.saved) != 2 {
				t.Fatal(journal.saved)
			}
			for i, entry := range journal.saved {
				payload, ok := entry.Payload.(map[string]any)
				if entry.Type != eventlog.TypePermissionChange || !ok || len(payload) != 6 || payload["action"] != "approval.grant_expired" ||
					payload["decision"] != "deny" || payload["sessionId"] != []string{"owner", "coworker"}[i] ||
					payload["grantId"] != []string{"grant-a", "grant-b"}[i] || payload["tool"] != []string{"write", "read"}[i] ||
					payload["expiresAt"] != int64(600+i*100) {
					t.Fatal(entry)
				}
			}
		})
	}
}

func TestUnitSessionGrantMigrationNeverResetsCreationOrExtendsOldLifetime(t *testing.T) {
	for _, check := range []struct {
		label, setting string
		cap            int64
	}{
		{"default", "", defaultGrantLifetime}, {"longer", "172800000", defaultGrantLifetime}, {"shorter", "100", 100}, {"invalid", "-1", 0},
	} {
		t.Run(check.label, func(t *testing.T) {
			t.Setenv("SIMO_SESSION_GRANT_TTL_MS", check.setting)
			for _, failAt := range []string{"alter", "backfill", "index", "success"} {
				f := unitLoop(t)
				f.sql.ExpectBegin()
				for _, q := range []struct{ name, statement string }{
					{"alter", "ALTER TABLE approval_grants ADD COLUMN expires_at"},
					{"backfill", "UPDATE approval_grants SET expires_at=created_at\\+"},
					{"index", "CREATE INDEX idx_approval_grants_expiry"},
				} {
					x := f.sql.ExpectExec(q.statement)
					if q.name == "backfill" {
						x.WithArgs(check.cap, sqlmock.AnyArg())
					}
					if q.name == failAt {
						x.WillReturnError(errors.New("read-only"))
						break
					}
					x.WillReturnResult(sqlmock.NewResult(0, 1))
				}
				if failAt == "success" {
					f.sql.ExpectCommit()
				} else {
					f.sql.ExpectRollback()
				}
				if err := f.m.store.Write(t.Context(), func(tx *sql.Tx) error { return addGrantDeadlines(t.Context(), tx) }); (err == nil) != (failAt == "success") {
					t.Fatal(failAt, err)
				}
			}
		})
	}
}

func TestUnitSessionGrantNeedsMeaningfulScopeAndKeepsNoArgTools(t *testing.T) {
	f := unitLoop(t)
	for _, v := range []struct {
		tool string
		args map[string]any
	}{
		{"write", map[string]any{"file_path": "workspace/"}},
		{"edit", map[string]any{"file_path": "  "}},
		{"web_fetch", map[string]any{}},
		{"web_search", map[string]any{"query": ""}},
		{"pwsh", map[string]any{}},
		{"", nil},
	} {
		key := approvalGrantKey(v.tool, v.args)
		if key != "" || f.m.hasSessionGrant(t.Context(), "main", v.tool, v.args) {
			t.Fatal(v.tool, key)
		}
		if err := addSessionGrantTx(t.Context(), nil, "main", v.tool, key, 1000); err == nil || err.(*actionError).Code != "GRANT_SCOPE_REQUIRED" {
			t.Fatal(v.tool, err)
		}
	}
	if key := approvalGrantKey("write", map[string]any{"path": "workspace/report.txt"}); key != "path:report.txt" {
		t.Fatal(key)
	}
	if key := approvalGrantKey("make_pdf", map[string]any{}); key != "args:{}" {
		t.Fatal(key)
	}
}

func TestUnitSessionGrantApprovalKeepsPendingStateWhenAuditIsUnavailable(t *testing.T) {
	f := unitLoop(t)
	f.m.sandbox = unitToolModule(t).sandbox
	journal := &uiUnitJournal{loopEvents: f.events}
	f.m.events = journal
	f.sql.ExpectQuery("FROM approvals WHERE id =").WithArgs("appr-unit").WillReturnRows(sol30ApprovalRows("write", `{"file_path":"notes.txt","content":"notes"}`, "main", "", 0))
	f.sql.ExpectQuery("SELECT EXISTS.*approval_grants").WillReturnError(errors.New("database offline"))
	if _, err := f.m.resolveApproval(t.Context(), "appr-unit", "allow_session", "user", "main"); err == nil || err.(*actionError).Code != "GRANT_UNAVAILABLE" || len(journal.saved) > 0 {
		t.Fatal(err, journal.saved)
	}
}
