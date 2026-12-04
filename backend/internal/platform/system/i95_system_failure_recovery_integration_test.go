package system

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestIntegrationSystemManualBackupRetriesAfterSQLiteSnapshotFailure(t *testing.T) {
	home := t.TempDir()
	fixture := openSystemFixture(t, home, false)
	writeSystemData(t, fixture, "persisted before snapshot failure")
	const route = "/api/system/backups"
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	failed := fixture.call(t, http.MethodPost, route, nil, http.StatusInternalServerError)
	if !strings.Contains(failed.Body.String(), "backup_failed") {
		t.Fatalf("closed SQLite snapshot returned an ambiguous error: %s", failed.Body)
	}
	state := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, http.StatusOK))
	if len(state.Backups) != 0 || state.Pending != nil || state.LastResult != nil {
		t.Fatalf("failed SQLite snapshot was published as a backup: %+v", state)
	}
	if entries, err := os.ReadDir(backupDir(fixture.cfg)); err != nil || len(entries) != 0 {
		t.Fatalf("failed snapshot left temporary or partial files: %v (%v)", entries, err)
	}

	fixture = openSystemFixture(t, home, false)
	assertSystemData(t, fixture, "persisted before snapshot failure")
	created := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, http.StatusCreated)).Backup
	if !created.Available {
		t.Fatalf("backup retry did not produce an available archive: %+v", created)
	}
	download := fixture.call(t, http.MethodGet, route+"/"+created.ID+"/download", nil, http.StatusOK)
	if _, err := zip.NewReader(bytes.NewReader(download.Body.Bytes()), int64(download.Body.Len())); err != nil {
		t.Fatalf("backup retry produced a damaged archive: %v", err)
	}
	writeSystemData(t, fixture, "newer live generation")
	fixture.call(t, http.MethodPost, route+"/"+created.ID+"/restore", []byte(`{"confirm":true}`), http.StatusAccepted)
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := openSystemFixture(t, home, true)
	assertSystemData(t, restarted, "persisted before snapshot failure")
	state = decodeSystem[systemBackupResponse](t, restarted.call(t, http.MethodGet, route, nil, http.StatusOK))
	if state.Pending != nil || state.LastResult == nil || !state.LastResult.Success || state.LastResult.ID != created.ID {
		t.Fatalf("repaired snapshot could not complete the normal restore path: %+v", state)
	}
}

func TestIntegrationSystemBackupReportsInvalidWorkspacePathAndRecovers(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, fixture, "workspace recovery source")
	const route = "/api/system/backups"
	original := fixture.service.cfg.WorkspaceDir
	fixture.service.cfg.WorkspaceDir = filepath.Join(original, "\x00invalid")
	failed := fixture.call(t, http.MethodPost, route, nil, http.StatusInternalServerError)
	if !strings.Contains(failed.Body.String(), "无法检查备份数据目录") || strings.ContainsRune(failed.Body.String(), '\x00') {
		t.Fatalf("invalid workspace path was not safely explained: %q", failed.Body.String())
	}
	state := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, http.StatusOK))
	if len(state.Backups) != 0 {
		t.Fatalf("invalid workspace path published a backup: %+v", state)
	}
	if entries, err := os.ReadDir(backupDir(fixture.cfg)); err != nil || len(entries) != 0 {
		t.Fatalf("invalid path failure left an archive or staging directory: %v (%v)", entries, err)
	}
	fixture.service.cfg.WorkspaceDir = original
	created := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, http.StatusCreated)).Backup
	if !created.Available {
		t.Fatalf("backup did not recover when the real workspace path was restored: %+v", created)
	}
	assertSystemData(t, fixture, "workspace recovery source")
}

func TestIntegrationSystemConcurrentPortableDownloadReturnsOneVerifiedPackage(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	const route = "/api/system/package"
	info := decodeSystem[struct{ Package packageInfo }](t, fixture.call(t, http.MethodGet, route, nil, http.StatusOK)).Package
	if !info.Available || info.DownloadURL == "" {
		t.Fatalf("local package is unavailable before the concurrent request: %+v", info)
	}
	originalWriter := fixture.service.writePortable
	started := make(chan struct{})
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	fixture.service.writePortable = func(ctx context.Context, out io.Writer, info packageInfo, executable string) error {
		close(started)
		<-resume
		return originalWriter(ctx, out, info, executable)
	}
	firstResult := make(chan *httptest.ResponseRecorder, 1)
	firstRequest := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787"+info.DownloadURL, nil)
	firstRequest.RemoteAddr = "127.0.0.1:9330"
	go func() {
		recorder := httptest.NewRecorder()
		fixture.mux.ServeHTTP(recorder, firstRequest)
		firstResult <- recorder
	}()
	select {
	case <-started:
	case <-firstResult:
		t.Fatal("first package request completed before its archive writer started")
	case <-time.After(5 * time.Second):
		t.Fatal("first package request did not enter its protected archive writer")
	}
	busy := fixture.call(t, http.MethodGet, info.DownloadURL, nil, http.StatusConflict)
	if !strings.Contains(busy.Body.String(), "package_busy") || busy.Header().Get("Content-Disposition") != "" {
		t.Fatalf("overlapping download returned package bytes or the wrong error: %s %+v", busy.Body, busy.Header())
	}
	release()
	var first *httptest.ResponseRecorder
	select {
	case first = <-firstResult:
	case <-time.After(5 * time.Second):
		t.Fatal("released portable package writer did not return")
	}
	if first.Code != http.StatusOK || first.Header().Get("Content-Type") != "application/zip" ||
		!strings.Contains(first.Header().Get("Content-Disposition"), info.Filename) {
		t.Fatalf("the winning portable download did not complete with advertised metadata: %d %+v", first.Code, first.Header())
	}
	if _, err := zip.NewReader(bytes.NewReader(first.Body.Bytes()), int64(first.Body.Len())); err != nil {
		t.Fatalf("the winning package was not a valid archive: %v", err)
	}
	fixture.service.writePortable = originalWriter
	retry := fixture.call(t, http.MethodGet, info.DownloadURL, nil, http.StatusOK)
	if retry.Header().Get("Content-Type") != "application/zip" || !bytes.Equal(retry.Body.Bytes(), first.Body.Bytes()) {
		t.Fatalf("the next request did not recover the same verified package: %d %+v", retry.Code, retry.Header())
	}
}
