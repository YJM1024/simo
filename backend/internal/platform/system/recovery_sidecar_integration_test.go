package system

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simo/internal/platform/sqlite"
)

func TestIntegrationP8RecoveryPreservesThePreviousDatabaseWhenItsJournalIsAnAlias(t *testing.T) {
	home := t.TempDir()
	fixture := openSystemFixture(t, home, false)
	const route, confirm = "/api/system/backups", `{"confirm":true}`
	writeSystemData(t, fixture, "archive generation")
	backup := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodPost, route, nil, http.StatusCreated)).Backup
	download := route + "/" + backup.ID + "/download"
	zipBytes := fixture.call(t, http.MethodGet, download, nil, http.StatusOK).Body.Bytes()
	writeSystemData(t, fixture, "current generation")
	restore := route + "/" + backup.ID + "/restore"
	fixture.call(t, http.MethodPost, restore, []byte(confirm), http.StatusAccepted)
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	const external = "unrelated operator-owned file"
	target := filepath.Join(t.TempDir(), "unrelated.txt")
	if err := os.WriteFile(target, []byte(external), 0600); err != nil {
		t.Fatal(err)
	}
	journal := fixture.cfg.DBPath + "-journal"
	if err := os.Symlink(target, journal); err != nil {
		t.Fatal(err)
	}

	// Startup should record the rejected recovery before opening SQLite. Inspect
	// the rejected sidecar in the maintenance phase before SQLite can use it.
	recovery := NewRecovery(fixture.cfg)
	opened, err := sqlite.OpenAfterLock(fixture.cfg.DBPath, func(path string) error {
		if err := recovery.Apply(t.Context(), path); err != nil {
			return err
		}
		alias, linkErr := os.Lstat(journal)
		linked, resolvedErr := os.Stat(journal)
		original, originalErr := os.Stat(target)
		if linkErr != nil || resolvedErr != nil || originalErr != nil || alias.Mode()&os.ModeSymlink == 0 || !os.SameFile(linked, original) {
			t.Fatalf("maintenance consumed or replaced the unapproved sidecar alias: %v / %v / %v", linkErr, resolvedErr, originalErr)
		}
		if body, err := os.ReadFile(target); err != nil || string(body) != external {
			t.Fatalf("maintenance changed the operator's unrelated file: %q (%v)", body, err)
		}
		return os.Remove(journal)
	})
	if err != nil {
		t.Fatal(err)
	}
	fixture.db = opened
	assertSystemData(t, fixture, "current generation")
	if err := opened.Close(); err != nil {
		t.Fatal(err)
	}
	fixture = openSystemFixture(t, home, true)
	assertSystemData(t, fixture, "current generation")
	state := decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, http.StatusOK))
	if state.Pending != nil || state.LastResult == nil || state.LastResult.ID != backup.ID || state.LastResult.Success ||
		!strings.Contains(state.LastResult.Error, "恢复目标不是普通文件或目录") {
		t.Fatalf("rejected recovery did not leave a truthful settings receipt: %+v", state)
	}
	if currentZip := fixture.call(t, http.MethodGet, download, nil, http.StatusOK).Body.Bytes(); !bytes.Equal(currentZip, zipBytes) {
		t.Fatal("sidecar failure changed the confirmed backup")
	}
	fixture.call(t, http.MethodPost, restore, []byte(confirm), http.StatusAccepted)
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	fixture = openSystemFixture(t, home, true)
	assertSystemData(t, fixture, "archive generation")
	state = decodeSystem[systemBackupResponse](t, fixture.call(t, http.MethodGet, route, nil, http.StatusOK))
	if state.Pending != nil || state.LastResult == nil || !state.LastResult.Success || state.LastResult.ID != backup.ID {
		t.Fatalf("the same approved backup did not apply after repair: %+v", state)
	}
}
