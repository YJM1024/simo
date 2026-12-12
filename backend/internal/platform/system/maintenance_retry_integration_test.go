package system

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/platform/sqlite"
)

func TestIntegrationMaintenanceBackupInterruptedTransportKeepsConfirmedData(t *testing.T) {
	f := openSystemFixture(t, t.TempDir(), false)
	const base = "/api/system/backups"
	writeSystemData(t, f, "original")
	offline := systemFixture{cfg: f.cfg, service: New(f.cfg, nil, nil), mux: http.NewServeMux()}
	offline.service.Register(offline.mux)
	if response := offline.call(t, "POST", base, nil, 500); !strings.Contains(response.Body.String(), "数据库快照存储不可用") {
		t.Fatalf("storage unavailable: %s", response.Body)
	}
	f.service.cfg.DBPath = filepath.Join(f.cfg.Home, "private-\x00db")
	if response := f.call(t, "POST", base, nil, 500); !strings.Contains(response.Body.String(), "无法检查备份数据目录") || strings.Contains(response.Body.String(), "private-") {
		t.Fatalf("database error must identify the problem without disclosing the private path: %s", response.Body)
	}
	f.service.cfg = f.cfg
	f.service.auditRead = nil
	if records := decodeSystem[struct{ Events []auditEvent }](t, f.call(t, "GET", "/api/system/audit", nil, 200)); len(records.Events) != 0 {
		t.Fatalf("failed attempts recorded as successful: %+v", records)
	}
	saved := decodeSystem[systemBackupResponse](t, f.call(t, "POST", base, nil, 201)).Backup
	download := base + "/" + saved.ID + "/download"
	original := f.call(t, "GET", download, nil, 200).Body.Bytes()
	// A transport may enforce a smaller limit than the handler. Reproduce a
	// chunked request whose real archive crosses that limit after a partial write.
	request := httptest.NewRequest("POST", "http://127.0.0.1:8787"+base+"/import", bytes.NewReader(original))
	request.RemoteAddr = "127.0.0.1:9021"
	request.ContentLength = -1
	result := httptest.NewRecorder()
	request.Body = http.MaxBytesReader(result, request.Body, int64(len(original)/2))
	f.mux.ServeHTTP(result, request)
	if result.Code != 413 || !strings.Contains(result.Body.String(), "备份超过数据容量上限") {
		t.Fatalf("unexpected streaming limit response: %d %s", result.Code, result.Body)
	}
	if entries, err := os.ReadDir(backupDir(f.cfg)); err != nil || len(entries) != 1 || entries[0].Name() != saved.ID+".zip" {
		t.Fatalf("partial import left public or private files: %v, %v", entries, err)
	}
	if after := f.call(t, "GET", download, nil, 200); !bytes.Equal(after.Body.Bytes(), original) {
		t.Fatal("original archive changed")
	}
	if records := decodeSystem[struct{ Events []auditEvent }](t, f.call(t, "GET", "/api/system/audit", nil, 200)); len(records.Events) != 1 || records.Events[0].Action != "backup.create" {
		t.Fatalf("wrong publication history: %+v", records)
	}
	imported := decodeSystem[systemBackupResponse](t, f.call(t, "POST", base+"/import", original, 201)).Backup
	if !imported.Available || imported.ID == saved.ID {
		t.Fatalf("retry did not publish a separate verified import: %+v", imported)
	}
	writeSystemData(t, f, "after import")
	route := base + "/" + imported.ID + "/restore"
	confirm := []byte(`{"confirm":true}`)
	f.call(t, "POST", route, confirm, 202)
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	changed := f.cfg
	changed.WorkspaceDir = changed.ArtifactsDir
	recovery := NewRecovery(changed)
	db, err := sqlite.OpenAfterLock(changed.DBPath, func(locked string) error { return recovery.Apply(t.Context(), locked) })
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	live := openSystemFixture(t, f.cfg.Home, false)
	assertSystemData(t, live, "after import")
	state := decodeSystem[systemBackupResponse](t, live.call(t, "GET", base, nil, 200))
	if state.Pending != nil || state.LastResult == nil || state.LastResult.Success || state.LastResult.ID != imported.ID || !strings.Contains(state.LastResult.Error, "彼此独立") {
		t.Fatalf("unsafe restore status: %+v", state.LastResult)
	}
	live.call(t, "POST", route, confirm, 202)
	if err := live.db.Close(); err != nil {
		t.Fatal(err)
	}
	recovered := openSystemFixture(t, f.cfg.Home, true)
	assertSystemData(t, recovered, "original")
}

func TestIntegrationMaintenancePortableDownloadDoesNotPublishUnreadableStage(t *testing.T) {
	f := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, f, "independent")
	f.service.portableSource = nil
	info := decodeSystem[struct{ Package packageInfo }](t, f.call(t, "GET", "/api/system/package", nil, 200)).Package
	if !info.Available || info.DownloadURL == "" {
		t.Fatalf("missing local release: %+v", info)
	}
	// The archive writer can finish after its output has become unreadable.
	// Closing the real staging handle reproduces that failure on Windows too.
	var filename string
	f.service.writePortable = func(ctx context.Context, w io.Writer, info packageInfo, exe string) error {
		out := w.(*os.File)
		filename = out.Name()
		if err := writePortableZip(ctx, out, info, exe); err != nil {
			return err
		}
		return out.Close()
	}
	response := f.call(t, "GET", info.DownloadURL, nil, 500)
	if response.Header().Get("Content-Disposition") != "" || !strings.Contains(response.Body.String(), "无法读取便携包") || strings.Contains(response.Body.String(), filename) {
		t.Fatalf("published unreadable package or private path: %v %s", response.Header(), response.Body)
	}
	if _, err := os.Stat(filename); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale archive: %v", err)
	}
	f.service.writePortable = nil
	retry := f.call(t, "GET", info.DownloadURL, nil, 200)
	if !strings.Contains(retry.Header().Get("Content-Disposition"), info.Filename) {
		t.Fatalf("unexpected filename: %s", retry.Header().Get("Content-Disposition"))
	}
	reader, err := zip.NewReader(bytes.NewReader(retry.Body.Bytes()), int64(retry.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := reader.Open("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	defer manifest.Close()
	var contents packageManifest
	if err := json.NewDecoder(manifest).Decode(&contents); err != nil {
		t.Fatal(err)
	}
	name := "simo"
	if info.OS == "windows" {
		name += ".exe"
	}
	binary, err := reader.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer binary.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, binary); err != nil {
		t.Fatal(err)
	}
	if contents.Version != info.Version || contents.ExeSHA256 != hex.EncodeToString(hash.Sum(nil)) {
		t.Fatalf("retry produced the wrong build: %+v", contents)
	}
	assertSystemData(t, f, "independent")
}

// A well-formed ZIP can still lack the backup manifest. Losing an archive
// between confirmation and restart must not replace live data.
func TestIntegrationMaintenanceRestoreKeepsLiveDataAfterManifestLoss(t *testing.T) {
	f := openSystemFixture(t, t.TempDir(), false)
	const base = "/api/system/backups"
	writeSystemData(t, f, "snapshot")
	saved := decodeSystem[systemBackupResponse](t, f.call(t, "POST", base, nil, 201)).Backup
	writeSystemData(t, f, "current")
	f.call(t, "POST", base+"/"+saved.ID+"/restore", []byte(`{"confirm":true}`), 202)
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(backupDir(f.cfg), saved.ID+".zip")
	original, err := os.ReadFile(disk)
	if err != nil {
		t.Fatal(err)
	}
	var empty bytes.Buffer
	if err := zip.NewWriter(&empty).Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(disk, empty.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	next := openSystemFixture(t, f.cfg.Home, true)
	assertSystemData(t, next, "current")
	status := decodeSystem[systemBackupResponse](t, next.call(t, "GET", base, nil, 200))
	if len(status.Backups) != 1 || status.Backups[0].Available || status.Backups[0].ID != saved.ID || status.Backups[0].Reason == "" || status.Pending != nil || status.LastResult == nil || status.LastResult.Success || status.LastResult.ID != saved.ID || status.LastResult.Error == "" {
		t.Fatalf("damaged archive reported as valid: %+v", status)
	}
	if err := os.WriteFile(disk, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := next.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := openSystemFixture(t, f.cfg.Home, true)
	assertSystemData(t, reopened, "current")
	healthy := decodeSystem[systemBackupResponse](t, reopened.call(t, "GET", base, nil, 200))
	if len(healthy.Backups) != 1 || !healthy.Backups[0].Available || healthy.Pending != nil {
		t.Fatalf("repair must make the archive available without triggering another restore: %+v", healthy)
	}
}
