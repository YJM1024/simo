package system

import (
	"context"
	"net/http"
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
