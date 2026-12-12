package chat

import (
	"database/sql"
	"strings"
	"testing"
	"time"
)

func TestIntegrationSessionGrantLiteralNamesStayWithinApprovedScope(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	child, err := m.sessions.Create(ctx, "main", "归档记录")
	if err != nil {
		t.Fatal(err)
	}
	const file = "Report_80%.txt"
	args := map[string]any{"file_path": file, "content": "工作记录"}
	ap, err := m.createApproval(ctx, child.ID, "write", args, "R3", sandboxWorkspaceWrite)
	if err != nil {
		t.Fatal(err)
	}
	decision := fiveHTTP(t, mux, "POST", "/api/approvals/"+ap.ID+"?sessionId="+child.ID, map[string]string{"decision": "allow_session"}, 200)
	if decision["status"] != "approved" || !strings.Contains(stringArg(decision, "result"), "OK:") {
		t.Fatal(decision)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants WHERE session_id=? AND tool='write' AND grant_key=?", 1, child.ID, "path:"+file)
	for _, item := range []struct {
		session, tool, name string
		allowed             bool
	}{
		{child.ID, "write", file, true},
		{child.ID, "write", "workspace/" + file, true},
		{child.ID, "write", file + ".bak", true},
		{child.ID, "write", "report_80%.txt", false},
		{child.ID, "write", "Report_80.txt", false},
		{child.ID, "write", "Report-80%.txt", false},
		{child.ID, "edit", file, false},
		{"main", "write", file, false},
	} {
		if got := m.hasSessionGrant(ctx, item.session, item.tool, map[string]any{"file_path": item.name}); got != item.allowed {
			t.Errorf("%s %s %s: allowed=%t, want %t", item.session, item.tool, item.name, got, item.allowed)
		}
	}
}

func TestIntegrationSessionGrantMigrationExpiryOnReopenAndConcurrentAudit(t *testing.T) {
	ctx := t.Context()
	t.Setenv("SIMO_SESSION_GRANT_TTL_MS", "172800000")
	db, m, journal := preparedPlatformMetricsDB(t, 31)
	at := time.Now().Add(-time.Minute).UnixMilli()
	for _, row := range []struct {
		id      string
		created int64
	}{{"active", at}, {"stale", at - defaultGrantLifetime}, {"unknown", 0}, {"future", at + defaultGrantLifetime}} {
		platformFixtureExec(t, db, `INSERT INTO approval_grants(id,session_id,tool,grant_key,created_at) VALUES (?,'main','write',?,?)`, row.id, "path:"+row.id+".txt", row.created)
	}
	platformFixtureExec(t, db, `INSERT INTO approvals(id,tool,args,status,session_id,decision,created_at,decided_at,decided_by) VALUES ('prior','write','{}','approved','main','allow_session',?,?,'user')`, at-1, at)
	platformFixtureExec(t, db, `CREATE TRIGGER no_upgrade BEFORE UPDATE ON approval_grants BEGIN SELECT RAISE(ABORT,'busy'); END`)
	if db.Migrate(ctx, m.ID(), m.Migrations()) == nil {
		t.Fatal("partially migrated grants")
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM pragma_table_info('approval_grants') WHERE name='expires_at'", 0)
	platformFixtureExec(t, db, "DROP TRIGGER no_upgrade")
	if err := db.Migrate(ctx, m.ID(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants WHERE id='active' AND created_at=? AND expires_at=?", 1, at, at+defaultGrantLifetime)
	if err := db.Migrate(ctx, m.ID(), m.Migrations()[:31]); err == nil || !strings.Contains(err.Error(), "恢复旧版") {
		t.Fatalf("old version accepted newer data: %v", err)
	}
	t.Setenv("SIMO_SESSION_GRANT_TTL_MS", "259200000")
	m, mux := i95ReopenUpgradedChat(t, db, journal)
	clock := func(now int64) {
		m.runtimeMu.Lock()
		m.runtimeCfg = defaultRuntimeConfig
		m.runtimeCfg.FakeNowMs = now
		m.runtimeMu.Unlock()
	}
	check := func(file string, want bool) {
		t.Helper()
		if m.hasSessionGrant(ctx, "main", "write", map[string]any{"file_path": file + ".txt"}) != want {
			t.Fatal("grant", file, want)
		}
	}
	clock(at + defaultGrantLifetime - 1)
	check("active", true)
	for _, name := range []string{"stale", "unknown", "future"} {
		check(name, false)
	}
	clock(at + defaultGrantLifetime)
	check("active", false)
	const countAudit = "SELECT COUNT(*) FROM events WHERE type='permission.changed' AND json_extract(payload,'$.action')='approval.grant_expired'"
	if err := m.store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER no_grant_audit BEFORE INSERT ON events WHEN new.type='permission.changed' BEGIN SELECT RAISE(ABORT,'unavailable'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if m.expireSessionGrants(ctx, at+defaultGrantLifetime) == nil {
		t.Fatal("missing audit accepted")
	}
	assertDeliveryCount(t, m, countAudit, 0)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants", 4)
	check("active", false)
	if err := m.store.Write(ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(ctx, "DROP TRIGGER no_grant_audit"); return err }); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 4)
	for range 4 {
		go func() { done <- m.expireSessionGrants(ctx, at+defaultGrantLifetime) }()
	}
	for range 4 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	assertDeliveryCount(t, m, countAudit, 4)
	assertDeliveryCount(t, m, countAudit+" AND json_extract(payload,'$.grantId')='active' AND payload NOT LIKE '%.txt%'", 1)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants", 0)
	if row := sol30Object(t, fiveHTTP(t, mux, "GET", "/api/approvals/prior", nil, 200)["approval"]); row["decision"] != "allow_session" || row["status"] != "approved" {
		t.Fatal(row)
	}
}

func TestIntegrationSessionGrantCanBeExplicitlyRenewedBeforeSweep(t *testing.T) {
	t.Setenv("SIMO_SESSION_GRANT_TTL_MS", "120000")
	m, mux := generationSite(t)
	ctx := t.Context()
	args := map[string]any{"file_path": "renewal.txt", "content": "session scope"}
	setNow := func(at int64) {
		m.runtimeMu.Lock()
		m.runtimeCfg = defaultRuntimeConfig
		m.runtimeCfg.FakeNowMs = at
		m.runtimeMu.Unlock()
	}
	approve := func() {
		t.Helper()
		ap, err := m.createApproval(ctx, "main", "write", args, "R3", sandboxWorkspaceWrite)
		if err != nil {
			t.Fatal(err)
		}
		got := fiveHTTP(t, mux, "POST", "/api/approvals/"+ap.ID+"?sessionId=main", map[string]string{"decision": "allow_session"}, 200)
		if sol30Object(t, got["approval"])["decision"] != "allow_session" || got["status"] != "approved" {
			t.Fatal(got)
		}
	}
	at := time.Now().UnixMilli()
	setNow(at)
	approve()
	setNow(at + 120000)
	if m.hasSessionGrant(ctx, "main", "write", args) {
		t.Fatal("grant still active at expiry")
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants WHERE expires_at=?", 1, at+120000)
	approve()
	if !m.hasSessionGrant(ctx, "main", "write", args) {
		t.Fatal("new grant not effective")
	}
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM approval_grants WHERE created_at=? AND expires_at=?", 1, at+120000, at+240000)
	assertDeliveryCount(t, m, "SELECT COUNT(*) FROM events WHERE type='permission.changed' AND json_extract(payload,'$.action')='approval.grant_expired'", 1)
}

func TestIntegrationSessionGrantOldBlankScopeStaysInactiveAndCanBeReplaced(t *testing.T) {
	m, mux := generationSite(t)
	ctx := t.Context()
	now := time.Now().UnixMilli()
	i95ChatExec(t, m, "INSERT INTO approval_grants(id,session_id,tool,grant_key,created_at,expires_at) VALUES('old-scope','main','write','path:',?,?)", now, now+120000)
	args := map[string]any{"file_path": "notes.txt", "content": "notes"}
	if m.hasSessionGrant(ctx, "main", "write", args) {
		t.Fatal("incomplete legacy scope is active")
	}
	bad, err := m.createApproval(ctx, "main", "web_search", map[string]any{}, "R2", sandboxWorkspaceWrite)
	if err != nil {
		t.Fatal(err)
	}
	reply := fiveHTTP(t, mux, "POST", "/api/approvals/"+bad.ID+"?sessionId=main", map[string]string{"decision": "allow_session"}, 400)
	if !strings.Contains(stringArg(reply, "error"), "授权范围") {
		t.Fatal(reply)
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM approvals WHERE id=? AND status='pending'", 1, bad.ID)
	fiveHTTP(t, mux, "POST", "/api/approvals/"+bad.ID+"?sessionId=main", map[string]string{"decision": "deny"}, 200)
	ap, err := m.createApproval(ctx, "main", "write", args, "R3", sandboxWorkspaceWrite)
	if err != nil {
		t.Fatal(err)
	}
	fiveHTTP(t, mux, "POST", "/api/approvals/"+ap.ID+"?sessionId=main", map[string]string{"decision": "allow_session"}, 200)
	if !m.hasSessionGrant(ctx, "main", "write", args) {
		t.Fatal("valid approval did not take effect")
	}
	assertDeliveryCount(t, m, "SELECT count(*) FROM approval_grants WHERE session_id='main' AND tool='write' AND grant_key='path:notes.txt'", 1)
}
