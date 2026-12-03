package system

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/core/eventlog"
	"simo/internal/platform/config"
)

func TestUnitSystemBackupRoutesReportIncompleteInputAndStorageWithoutEvents(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{Home: home, DBPath: filepath.Join(home, "simo.db"), WorkspaceDir: filepath.Join(home, "workspace"), ArtifactsDir: filepath.Join(home, "artifacts")}
	s := New(cfg, nil, nil)
	s.appendEvent = func(context.Context, string, any) (eventlog.Event, error) {
		t.Error("a rejected operation emitted a successful maintenance audit")
		return eventlog.Event{}, nil
	}
	fixture := systemFixture{cfg: cfg, service: s, mux: http.NewServeMux()}
	s.Register(fixture.mux)
	const route = "/api/system/backups"
	const id = "manual-0123456789abcdef01234567"
	const confirm = `{"confirm":true}`
	for _, tc := range []struct {
		method, suffix, body, reason string
		status                       int
	}{
		{http.MethodPost, "", "", "数据库快照存储不可用", 500},
		{http.MethodPost, "/import", "", "备份为空", 400},
		{http.MethodPost, "/import", "invalid archive", "备份校验失败", 400},
		{http.MethodGet, "/invalid/download", "", "备份不存在", 404},
		{http.MethodGet, "/" + id + "/download", "", "备份不存在", 404},
		{http.MethodPost, "/" + id + "/restore", `{}`, "需要明确确认", 400},
		{http.MethodPost, "/" + id + "/restore", confirm + ` {}`, "需要明确确认", 400},
		{http.MethodPost, "/" + id + "/unknown", confirm, "备份或操作不存在", 404},
		{http.MethodPost, "/" + id + "/rollback", confirm, "不能用于此操作", 400},
		{http.MethodPost, "/" + id + "/restore", confirm, "备份不存在", 404},
	} {
		out := fixture.call(t, tc.method, route+tc.suffix, []byte(tc.body), tc.status)
		if !strings.Contains(out.Body.String(), tc.reason) {
			t.Fatalf("%s %s: expected %q in %s", tc.method, tc.suffix, tc.reason, out.Body)
		}
	}
	dir := backupDir(cfg)
	if err := os.WriteFile(filepath.Join(dir, id+".zip"), []byte("a damaged archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixture.call(t, http.MethodPost, route+"/"+id+"/restore", []byte(confirm), http.StatusBadRequest)
	result := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, http.StatusOK))
	if len(result.Backups) != 1 || result.Backups[0].Available || result.Pending != nil {
		t.Fatalf("invalid candidates or requests appeared ready to apply: %+v", result)
	}
	pending := filepath.Join(dir, "pending.json")
	if err := os.Mkdir(pending, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(pending, "keep")
	if err := os.WriteFile(marker, []byte("retained"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixture.call(t, http.MethodDelete, route+"/pending", nil, http.StatusInternalServerError)
	if body, err := os.ReadFile(marker); err != nil || string(body) != "retained" {
		t.Fatalf("failed cancellation modified the existing path: %q %v", body, err)
	}
}

func TestUnitSystemBackupRoutesKeepOneLeaseAcrossMaintenanceActions(t *testing.T) {
	service := New(config.Config{Home: t.TempDir()}, nil, nil)
	fixture := systemFixture{service: service, mux: http.NewServeMux()}
	service.Register(fixture.mux)
	service.mu.Lock()
	defer service.mu.Unlock()
	const route = "/api/system/backups"
	for _, request := range []struct{ method, suffix, body string }{
		{http.MethodPost, "", ""},
		{http.MethodPost, "/import", ""},
		{http.MethodPost, "/manual-0123456789abcdef01234567/restore", `{"confirm":true}`},
		{http.MethodDelete, "/pending", ""},
	} {
		out := fixture.call(t, request.method, route+request.suffix, []byte(request.body), http.StatusConflict)
		if !strings.Contains(out.Body.String(), `"code":"backup_busy"`) {
			t.Fatalf("%s did not report the operation holding the lease: %s", request.suffix, out.Body)
		}
	}
	if _, err := os.Stat(backupDir(service.cfg)); !os.IsNotExist(err) {
		t.Fatalf("a competing request touched storage: %v", err)
	}
}

func TestUnitP8BackupRoutesSortStableInventoryAndRejectIncompleteImportAndRestage(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	db, _ := openUnitSystemDatabase(t, cfg.DBPath)
	service := New(cfg, db, nil)
	fixture := systemFixture{cfg: cfg, db: db, service: service, mux: http.NewServeMux()}
	service.Register(fixture.mux)
	const route = "/api/system/backups"
	dir, err := ensureBackupDir(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{
		"manual-000000000000000000000001",
		"manual-000000000000000000000002",
		"manual-000000000000000000000003",
	}
	for index, id := range ids {
		file, err := os.Create(filepath.Join(dir, id+".zip"))
		if err != nil {
			t.Fatal(err)
		}
		archive := zip.NewWriter(file)
		if _, err := archive.Create("simo.db"); err != nil {
			t.Fatal(err)
		}
		manifest, err := archive.Create("manifest.json")
		if err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(manifest).Encode(backupManifest{Format: backupFormat,
			CreatedAt: 100 - int64(index/2), Files: []backupFile{{Path: "simo.db"}}}); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(archive.Close(), file.Close()); err != nil {
			t.Fatal(err)
		}
	}
	pending := pendingBackup{ID: ids[0], Kind: "restore", DB: cfg.DBPath, Roots: []string{"private-root"}}
	if err := writeLocalJSON(filepath.Join(dir, "pending.json"), pending); err != nil {
		t.Fatal(err)
	}
	if err := writeLocalJSON(filepath.Join(dir, "last-result.json"), recoveryResult{
		ID: ids[2], Kind: "restore", Success: true, Attempt: "private-attempt",
	}); err != nil {
		t.Fatal(err)
	}
	response := fixture.call(t, "GET", route, nil, 200)
	body := decodeSystem[systemBackupResponse](t, response)
	if len(body.Backups) != 3 || body.Backups[0].ID != ids[1] || body.Backups[1].ID != ids[0] || body.Backups[2].ID != ids[2] ||
		body.Pending == nil || body.Pending.ID != ids[0] || body.LastResult == nil || !body.LastResult.Success {
		t.Fatalf("archive inventory lost a row, stable tie order, or confirmed operation: %+v", body)
	}
	if strings.Contains(response.Body.String(), "private-") || strings.Contains(response.Body.String(), "database") {
		t.Fatalf("inventory exposed private storage paths or operation IDs: %s", response.Body)
	}
	const confirm = `{"confirm":true}`
	fixture.call(t, "POST", route+"/"+ids[1]+"/restore", []byte(confirm), 409)
	if conflict := fixture.call(t, "POST", route+"/"+ids[0]+"/restore", []byte(confirm), 409); !strings.Contains(conflict.Body.String(), "backup_layout_incompatible") {
		t.Fatalf("layout change did not block restaging a confirmed file: %s", conflict.Body)
	}
	pendingFile := filepath.Join(dir, "pending.json")
	pending.DB = filepath.Join(t.TempDir(), "previous.sqlite")
	pending.Roots = nil
	if err := writeLocalJSON(pendingFile, pending); err != nil {
		t.Fatal(err)
	}
	if conflict := fixture.call(t, http.MethodPost, route+"/"+ids[0]+"/restore", []byte(confirm), http.StatusConflict); !strings.Contains(conflict.Body.String(), "待恢复操作属于其他数据库") ||
		strings.Contains(conflict.Body.String(), "previous.sqlite") {
		t.Fatalf("repeat confirmation did not preserve the original database boundary: %s", conflict.Body)
	}
	if saved, err := readLocalJSON[pendingBackup](pendingFile); err != nil || saved == nil || saved.DB != pending.DB {
		t.Fatalf("repeat confirmation changed the approved database: %v (%v)", saved, err)
	}
	fixture.call(t, "DELETE", route+"/pending", nil, 200)
	if denied := fixture.call(t, "POST", route+"/"+ids[1]+"/restore", []byte(confirm), 400); !strings.Contains(denied.Body.String(), "备份校验失败") {
		t.Fatalf("incomplete archive did not fail its full content check before being staged: %s", denied.Body)
	}
	cancel, stop := context.WithCancel(t.Context())
	stop()
	for _, limit := range []int64{maxBackupBytes + maxManifest + 1, 3} {
		req := httptest.NewRequestWithContext(cancel, "POST", "http://127.0.0.1:8787"+route+"/import", strings.NewReader("zip"))
		req.RemoteAddr, req.ContentLength = "127.0.0.1:3100", limit
		recorded := httptest.NewRecorder()
		fixture.mux.ServeHTTP(recorded, req)
		expected := 500
		if limit > maxBackupBytes {
			expected = 413
		}
		if recorded.Code != expected {
			t.Fatalf("invalid upload length %d reported status %d: %s", limit, recorded.Code, recorded.Body)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 4 {
		t.Fatalf("failed operations left a temporary directory or extra completed archive: %v (%v)", entries, err)
	}
}
