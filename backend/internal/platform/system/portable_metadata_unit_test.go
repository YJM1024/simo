package system

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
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
