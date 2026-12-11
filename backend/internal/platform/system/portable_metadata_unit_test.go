package system

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"simo/internal/platform/config"
)

func TestUnitSystemPortableMetadataReportsTheCurrentBinaryAndRejectsInvalidVersion(t *testing.T) {
	service := New(config.Config{}, nil, nil)
	fixture := systemFixture{service: service, mux: http.NewServeMux()}
	service.Register(fixture.mux)
	const route = "/api/system/package"
	out := fixture.call(t, http.MethodGet, route, nil, http.StatusOK)
	metadata := decodeSystem[struct{ Package packageInfo }](t, out).Package
	if !metadata.Available || metadata.Filename != "simo-"+Version+"-"+runtime.GOOS+"-"+runtime.GOARCH+".zip" ||
		metadata.DownloadURL != route+"/download" || metadata.Version != Version || metadata.OS != runtime.GOOS || metadata.Arch != runtime.GOARCH {
		t.Fatalf("wrong manifest advertised for the executable: %+v", metadata)
	}
	_, path := portableInfo()
	entry, err := os.Stat(path)
	if err != nil || !entry.Mode().IsRegular() || !filepath.IsAbs(path) {
		t.Fatalf("portable source was not the running program file: %s %v", path, err)
	}
	previous := Version
	t.Cleanup(func() { Version = previous })
	Version = "../invalid release"
	out = fixture.call(t, http.MethodGet, route, nil, http.StatusOK)
	metadata = decodeSystem[struct{ Package packageInfo }](t, out).Package
	if metadata.Available || metadata.Filename != "" || metadata.DownloadURL != "" || metadata.Reason == "" {
		t.Fatalf("invalid version still advertised a downloadable name: %+v", metadata)
	}
	fixture.call(t, http.MethodGet, route+"/download", nil, http.StatusServiceUnavailable)
}

func TestUnitSystemPortableDownloadNeverAdvertisesAnIncompleteArchive(t *testing.T) {
	parent := t.TempDir()
	scratch := filepath.Join(parent, "package-staging")
	if runtime.GOOS == "windows" {
		t.Setenv("TMP", scratch)
		t.Setenv("TEMP", scratch)
	} else {
		t.Setenv("TMPDIR", scratch)
	}
	binary := filepath.Join(parent, "installed-simo")
	service := New(config.Config{}, nil, nil)
	service.portableSource = func() (packageInfo, string) {
		return packageInfo{Available: true, Version: "1.0.0", OS: runtime.GOOS, Arch: runtime.GOARCH, Filename: "simo-1.0.0.zip"}, binary
	}
	fixture := systemFixture{service: service, mux: http.NewServeMux()}
	service.Register(fixture.mux)
	const path = "/api/system/package/download"
	assertFailure := func(reason string) {
		t.Helper()
		reply := fixture.call(t, http.MethodGet, path, nil, http.StatusInternalServerError)
		if reply.Header().Get("Content-Disposition") != "" || reply.Header().Get("Content-Type") == "application/zip" ||
			!strings.Contains(reply.Body.String(), reason) {
			t.Fatalf("an incomplete download advertised an archive: %v %s", reply.Result().Header, reply.Body)
		}
	}
	assertFailure("无法准备便携包")
	if err := os.Mkdir(scratch, 0700); err != nil {
		t.Fatal(err)
	}
	assertFailure("生成便携包失败")
	if files, err := os.ReadDir(scratch); err != nil || len(files) != 0 {
		t.Fatalf("a failed open left a portable archive behind: %v (%v)", files, err)
	}
	if err := os.WriteFile(binary, []byte("installed executable fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if reply := fixture.call(t, http.MethodGet, path, nil, http.StatusOK); reply.Header().Get("Content-Type") != "application/zip" ||
		reply.Header().Get("Content-Disposition") == "" {
		t.Fatalf("repaired binary could not be downloaded after temporary failures: %v", reply.Result().Header)
	}
}
