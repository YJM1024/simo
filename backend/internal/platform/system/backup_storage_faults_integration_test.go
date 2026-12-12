package system

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestIntegrationBackupOnlyPublishesTheVerifiedPayloadAndCanRestoreAfterStorageRepair(t *testing.T) {
	home := t.TempDir()
	f := openSystemFixture(t, home, false)
	const route = "/api/system/backups"
	save := func(value string) []byte {
		t.Helper()
		writeSystemData(t, f, value)
		id := decodeSystem[systemBackupResponse](t, f.call(t, "POST", route, nil, 201)).Backup.ID
		return f.call(t, "GET", route+"/"+id+"/download", nil, 200).Body.Bytes()
	}
	approved := save("approved")
	other := save("unrelated revision")
	writeSystemData(t, f, "in use")
	verify := f.service.verifyArchive
	check := func() {
		t.Helper()
		state := decodeSystem[systemBackupResponse](t, f.call(t, "GET", route, nil, 200))
		files, err := os.ReadDir(backupDir(f.cfg))
		if err != nil || len(files) != 2 || len(state.Backups) != 2 || state.Pending != nil {
			t.Fatalf("failed import changed inventory: %+v / %v / %v", state, files, err)
		}
		assertSystemData(t, f, "in use")
	}
	for _, replacement := range [][]byte{[]byte("incomplete"), other} {
		f.service.verifyArchive = func(ctx context.Context, path, scratch string) (string, error) {
			identity, err := verify(ctx, path, scratch)
			if err != nil {
				return "", err
			}
			return identity, os.WriteFile(path, replacement, 0600)
		}
		f.call(t, "POST", route+"/import", approved, 500)
		check()
	}
	f.service.verifyArchive = verify
	snapshot := f.service.backupSnapshot
	f.service.backupSnapshot = func(ctx context.Context, image string, consume func() error) error {
		if err := snapshot(ctx, image, consume); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(filepath.Dir(image), "backup.zip"), []byte("truncated"), 0600)
	}
	f.call(t, "POST", route, nil, 500)
	check()
	f.service.backupSnapshot = snapshot
	imported := decodeSystem[systemBackupResponse](t, f.call(t, "POST", route+"/import", approved, 201)).Backup
	if !bytes.Equal(f.call(t, "GET", route+"/"+imported.ID+"/download", nil, 200).Body.Bytes(), approved) {
		t.Fatal("published different bytes")
	}
	f.call(t, "POST", route+"/"+imported.ID+"/restore", []byte(`{"confirm":true}`), 202)
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	restart := openSystemFixture(t, home, true)
	assertSystemData(t, restart, "approved")
}
