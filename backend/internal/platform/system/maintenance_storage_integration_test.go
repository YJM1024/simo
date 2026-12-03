package system

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
)

func TestIntegrationP8ConfirmationAndCancellationCanRecoverFromBlockedPendingStorage(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	const endpoint, confirm = "/api/system/backups", `{"confirm":true}`
	writeSystemData(t, fixture, "live across staging failure")
	created := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, endpoint, nil, 201)).Backup
	restore := endpoint + "/" + created.ID + "/restore"
	file := filepath.Join(backupDir(fixture.cfg), "pending.json")
	marker := filepath.Join(file, "local-owner-note.txt")
	blockState := func() error {
		if err := os.Mkdir(file, 0700); err != nil {
			return err
		}
		return os.WriteFile(marker, []byte("preserve operator-owned file"), 0600)
	}
	originalVerify := fixture.service.verifyArchive
	fixture.service.verifyArchive = func(ctx context.Context, path, directory string) (string, error) {
		identity, err := originalVerify(ctx, path, directory)
		if err != nil {
			return "", err
		}
		return identity, blockState()
	}
	failed := fixture.call(t, http.MethodPost, restore, []byte(confirm), 500)
	if !strings.Contains(failed.Body.String(), "登记恢复操作失败") {
		t.Fatalf("operator received the wrong confirmation failure: %s", failed.Body)
	}
	assertPreserved := func() {
		t.Helper()
		if raw, err := os.ReadFile(marker); err != nil || string(raw) != "preserve operator-owned file" {
			t.Fatalf("failed maintenance touched the existing path: %q (%v)", raw, err)
		}
		assertSystemData(t, fixture, "live across staging failure")
	}
	assertPreserved()
	failed = fixture.call(t, http.MethodDelete, endpoint+"/pending", nil, 500)
	if !strings.Contains(failed.Body.String(), "取消恢复操作失败") {
		t.Fatalf("operator received the wrong cancellation failure: %s", failed.Body)
	}
	assertPreserved()
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	fixture.service.verifyArchive = originalVerify
	fixture.call(t, http.MethodPost, restore, []byte(confirm), 202)
	fixture.call(t, http.MethodPost, restore, []byte(confirm), 202)
	state := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, endpoint, nil, 200))
	if state.Pending == nil || state.Pending.ID != created.ID || len(state.Backups) != 1 {
		t.Fatalf("repair and retry did not leave exactly one verified confirmation: %+v", state)
	}
	fixture.call(t, http.MethodDelete, endpoint+"/pending", nil, 200)
	state = decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, endpoint, nil, 200))
	if state.Pending != nil || len(state.Backups) != 1 {
		t.Fatalf("ordinary cancellation removed or duplicated the verified backup: %+v", state)
	}
	var staged, cancelled int
	if err := fixture.db.QueryRow(t.Context(), `SELECT
		count(CASE WHEN json_extract(payload,'$.action')='backup.restore' THEN 1 END),
		count(CASE WHEN json_extract(payload,'$.action')='backup.cancel' THEN 1 END)
		FROM events WHERE type='system.backup.staged'`).Scan(&staged, &cancelled); err != nil || staged != 1 || cancelled != 1 {
		t.Fatalf("failed and repeated confirmation changed audit count: %d staged, %d cancelled (%v)", staged, cancelled, err)
	}
}

func TestIntegrationP8AuditFailsCleanlyAndRecoversWhenAStoredEventIsUnreadable(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	actual, err := fixture.service.appendEvent(t.Context(), eventlog.TypeToolCall, map[string]string{
		"tool": "read", "sessionId": "main", "decision": "allow", "risk": "R0",
	})
	if err != nil {
		t.Fatal(err)
	}
	sqlChange := func(statements ...string) {
		t.Helper()
		if err := fixture.db.Write(t.Context(), func(tx *sql.Tx) error {
			for _, query := range statements {
				if _, err := tx.ExecContext(t.Context(), query); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	const route = "/api/system/audit"
	sqlChange("ALTER TABLE events RENAME TO preserved_events",
		`CREATE VIEW events AS SELECT 'unreadable fixture id' AS id, at, type, payload FROM preserved_events`)
	failed := fixture.call(t, http.MethodGet, route, nil, 500)
	if strings.Contains(failed.Body.String(), "unreadable fixture id") || !strings.Contains(failed.Body.String(), "读取审计日志失败") {
		t.Fatalf("audit did not report the unavailable history safely: %s", failed.Body)
	}
	sqlChange("DROP VIEW events", "ALTER TABLE preserved_events RENAME TO events")
	recovered := decodeSystem[struct{ Events []auditEvent }](t, fixture.call(t, http.MethodGet, route, nil, 200))
	if len(recovered.Events) != 1 || recovered.Events[0].ID != actual.ID || recovered.Events[0].Tool != "read" ||
		recovered.Events[0].SessionID != "main" || recovered.Events[0].Result != "allow" {
		t.Fatalf("schema repair lost the original durable audit event: %+v", recovered)
	}
}
