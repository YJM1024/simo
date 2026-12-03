package system

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestIntegrationSystemPortableDownloadRecoversAfterTemporaryStorageIsUnavailable(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	const route = "/api/system/package"
	info := decodeSystem[struct{ Package packageInfo }](t, fixture.call(t, "GET", route, nil, 200)).Package
	if !info.Available {
		t.Fatalf("installed binary must be available before changing temporary storage: %+v", info)
	}
	func() {
		release := Version
		defer func() { Version = release }()
		Version = "invalid release tag"
		blocked := decodeSystem[struct{ Package packageInfo }](t, fixture.call(t, "GET", route, nil, 200)).Package
		if blocked.Available || blocked.DownloadURL != "" || blocked.Filename != "" || blocked.Reason == "" {
			t.Fatalf("missing release provenance was presented as a usable download: %+v", blocked)
		}
		failure := fixture.call(t, "GET", info.DownloadURL, nil, http.StatusServiceUnavailable)
		if failure.Header().Get("Content-Disposition") != "" || !strings.Contains(failure.Body.String(), "package_unavailable") {
			t.Fatalf("an invalid installed release appeared downloadable: %s %+v", failure.Body, failure.Header())
		}
	}()
	parent := t.TempDir()
	scratch := filepath.Join(parent, "portable-download-scratch")
	if runtime.GOOS == "windows" {
		t.Setenv("TMP", scratch)
		t.Setenv("TEMP", scratch)
	} else {
		t.Setenv("TMPDIR", scratch)
	}
	failure := fixture.call(t, "GET", info.DownloadURL, nil, http.StatusInternalServerError)
	if failure.Header().Get("Content-Disposition") != "" || !strings.Contains(failure.Body.String(), "无法准备便携包") {
		t.Fatalf("unavailable staging produced an ambiguous download: %s %+v", failure.Body, failure.Header())
	}
	if err := os.Mkdir(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	request := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:8787"+info.DownloadURL, nil)
	request.RemoteAddr = "127.0.0.1:3100"
	aborted := httptest.NewRecorder()
	fixture.mux.ServeHTTP(aborted, request)
	if aborted.Code != http.StatusInternalServerError || aborted.Header().Get("Content-Disposition") != "" ||
		!strings.Contains(aborted.Body.String(), "生成便携包失败") {
		t.Fatalf("canceled package was published as a download: %d %s", aborted.Code, aborted.Body.String())
	}
	if entries, err := os.ReadDir(scratch); err != nil || len(entries) != 0 {
		t.Fatalf("canceled download left temporary output: %v (%v)", entries, err)
	}
	source := fixture.service.portableSource
	fixture.service.portableSource = func() (packageInfo, string) {
		return info, filepath.Join(parent, "missing-executable")
	}
	missing := fixture.call(t, "GET", info.DownloadURL, nil, http.StatusInternalServerError)
	if missing.Header().Get("Content-Disposition") != "" || !strings.Contains(missing.Body.String(), "生成便携包失败") {
		t.Fatalf("unavailable executable produced an ambiguous download: %s", missing.Body)
	}
	fixture.service.portableSource = source
	response := fixture.call(t, "GET", info.DownloadURL, nil, http.StatusOK)
	if response.Header().Get("Content-Type") != "application/zip" || !strings.Contains(response.Header().Get("Content-Disposition"), info.Filename) {
		t.Fatalf("recovered package did not preserve original metadata: %+v", response.Header())
	}
	archive, err := zip.NewReader(bytes.NewReader(response.Body.Bytes()), int64(response.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	executable := "simo"
	launcher := "start.sh"
	if runtime.GOOS == "windows" {
		executable, launcher = "simo.exe", "start.cmd"
	}
	fileHashes := map[string]backupFile{}
	var manifest packageManifest
	for _, entry := range archive.File {
		file, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		if entry.Name == "manifest.json" {
			err := json.NewDecoder(file).Decode(&manifest)
			_ = file.Close()
			if err != nil {
				t.Fatal(err)
			}
			continue
		}
		digest := sha256.New()
		size, err := io.Copy(digest, file)
		_ = file.Close()
		if err != nil {
			t.Fatal(err)
		}
		fileHashes[entry.Name] = backupFile{Path: entry.Name, Size: size, SHA256: hex.EncodeToString(digest.Sum(nil))}
	}
	if manifest.Version != info.Version || manifest.OS != info.OS || manifest.Arch != info.Arch ||
		len(manifest.Files) != len(fileHashes) || manifest.ExeSHA256 != fileHashes[executable].SHA256 || fileHashes[launcher].Size == 0 {
		t.Fatalf("portable package did not match the advertised release: %+v", manifest)
	}
	for _, declared := range manifest.Files {
		if actual := fileHashes[declared.Path]; declared != actual {
			t.Fatalf("packaged file did not match its recorded digest: %+v / %+v", declared, actual)
		}
	}
	entries, err := os.ReadDir(scratch)
	if err != nil || len(entries) != 0 {
		t.Fatalf("temporary output remained after successful download: %v (%v)", entries, err)
	}
}
