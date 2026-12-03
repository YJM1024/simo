//go:build unix

package system

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationP8BackupRejectsUnportableWorkspaceEntriesAndRetriesWithTheSameData(t *testing.T) {
	fixture := openSystemFixture(t, t.TempDir(), false)
	writeSystemData(t, fixture, "verified local contents")
	const route = "/api/system/backups"
	private := filepath.Join(fixture.cfg.Home, "config-unrelated.json")
	if err := os.WriteFile(private, []byte("outside portable data directories"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, reason string
		makeEntry    func(string) error
	}{
		{"local-alias", "只接受普通文件", func(path string) error { return os.Symlink(private, path) }},
		{"unportable.", "无法跨平台使用的路径", func(path string) error { return os.WriteFile(path, []byte("unportable file name"), 0600) }},
	} {
		path := filepath.Join(fixture.cfg.WorkspaceDir, c.name)
		if err := c.makeEntry(path); err != nil {
			t.Fatal(err)
		}
		rejected := fixture.call(t, http.MethodPost, route, nil, 500)
		if !strings.Contains(rejected.Body.String(), c.reason) {
			t.Fatalf("export admitted an unsupported workspace entry: %s", rejected.Body.String())
		}
		entries, err := os.ReadDir(backupDir(fixture.cfg))
		if err != nil || len(entries) != 0 {
			t.Fatalf("failed source scan published a partial backup: %v (%v)", entries, err)
		}
		assertSystemData(t, fixture, "verified local contents")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	result := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, 201)).Backup
	download := fixture.call(t, http.MethodGet, route+"/"+result.ID+"/download", nil, 200)
	imported := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route+"/import", download.Body.Bytes(), 201)).Backup
	if !result.Available || !imported.Available || imported.ID == result.ID || imported.Kind != "import" {
		t.Fatalf("operator could not use the repaired portable archive: %+v %+v", result, imported)
	}
	if body, err := os.ReadFile(private); err != nil || string(body) != "outside portable data directories" {
		t.Fatalf("archive attempts changed unrelated owner data: %q (%v)", body, err)
	}
}
