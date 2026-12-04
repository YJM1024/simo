//go:build unix || windows

package system

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestIntegrationP8BackupRejectsUnportableWorkspaceEntriesAndRetriesWithTheSameData(t *testing.T) {
	home := t.TempDir()
	fixture := openSystemFixture(t, home, false)
	const route, content, repairedName = "/api/system/backups", "verified local contents", "repaired-source.txt"
	writeSystemData(t, fixture, content)
	previous := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, http.StatusCreated)).Backup
	previousPath := route + "/" + previous.ID + "/download"
	previousArchive := fixture.call(t, http.MethodGet, previousPath, nil, http.StatusOK).Body.Bytes()
	private := filepath.Join(fixture.cfg.Home, "config-unrelated.json")
	if err := os.WriteFile(private, []byte("outside portable data directories"), 0600); err != nil {
		t.Fatal(err)
	}
	var extendedRoot string
	unportable := "unportable."
	if runtime.GOOS == "windows" {
		// Each component is a valid Windows name. The full archive path is
		// longer than the portable format's 2048-byte limit.
		const longTree = "workspace-long-source"
		unportable = filepath.Join(longTree, strings.Repeat(strings.Repeat("a", 128)+string(filepath.Separator), 16), "source.txt")
		extendedRoot = filepath.Join(fixture.cfg.WorkspaceDir, longTree)
	}
	const repairedContent = "local document under an unportable archive name"
	for _, c := range []struct {
		name, reason string
		makeEntry    func(string) error
		repair       func(string) error
	}{
		{"local-alias", "只接受普通文件", func(path string) error { return os.Symlink(private, path) }, os.Remove},
		{unportable, "无法跨平台使用的路径", func(path string) error {
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				return err
			}
			return os.WriteFile(path, []byte(repairedContent), 0600)
		}, func(path string) error { return os.Rename(path, filepath.Join(fixture.cfg.WorkspaceDir, repairedName)) }},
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
		if err != nil || len(entries) != 1 || entries[0].Name() != previous.ID+".zip" {
			t.Fatalf("failed source scan changed the archive inventory or left partial output: %v (%v)", entries, err)
		}
		if body := fixture.call(t, http.MethodGet, previousPath, nil, http.StatusOK).Body.Bytes(); !bytes.Equal(body, previousArchive) {
			t.Fatal("refused source scan changed the original backup bytes")
		}
		assertSystemData(t, fixture, content)
		if err := c.repair(path); err != nil {
			t.Fatal(err)
		}
	}
	if extendedRoot != "" {
		if err := os.RemoveAll(extendedRoot); err != nil {
			t.Fatal(err)
		}
	}
	result := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, 201)).Backup
	download := fixture.call(t, http.MethodGet, route+"/"+result.ID+"/download", nil, 200)
	imported := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route+"/import", download.Body.Bytes(), 201)).Backup
	if !result.Available || !imported.Available || imported.ID == result.ID || imported.Kind != "import" {
		t.Fatalf("operator could not use the repaired portable archive: %+v %+v", result, imported)
	}
	writeSystemData(t, fixture, "subsequent working data")
	if err := os.WriteFile(filepath.Join(fixture.cfg.WorkspaceDir, repairedName), []byte("subsequent draft"), 0600); err != nil {
		t.Fatal(err)
	}
	fixture.call(t, http.MethodPost, route+"/"+imported.ID+"/restore", []byte(`{"confirm":true}`), http.StatusAccepted)
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	fixture = openSystemFixture(t, home, true)
	assertSystemData(t, fixture, content)
	state := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, http.StatusOK))
	if state.Pending != nil || state.LastResult == nil || state.LastResult.ID != imported.ID || !state.LastResult.Success {
		t.Fatalf("the repaired backup could not be restored through the ordinary startup path: %+v", state)
	}
	if body, err := os.ReadFile(filepath.Join(fixture.cfg.WorkspaceDir, repairedName)); err != nil || string(body) != repairedContent {
		t.Fatalf("the renamed source was lost from its repaired backup: %q (%v)", body, err)
	}
	if body := fixture.call(t, http.MethodGet, previousPath, nil, http.StatusOK).Body.Bytes(); !bytes.Equal(body, previousArchive) {
		t.Fatal("successful restoration changed the original backup bytes")
	}
	if body, err := os.ReadFile(private); err != nil || string(body) != "outside portable data directories" {
		t.Fatalf("archive attempts changed unrelated owner data: %q (%v)", body, err)
	}
}
