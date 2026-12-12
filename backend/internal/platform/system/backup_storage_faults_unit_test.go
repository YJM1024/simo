package system

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnitBackupRejectsChangedSourcesAndPartialPublication(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	dir, err := ensureBackupDir(cfg)
	if err != nil {
		t.Fatal(err)
	}
	const route = "/api/system/backups"
	db, _ := openUnitSystemDatabase(t, cfg.DBPath)
	s := New(cfg, db, nil)
	f := systemFixture{cfg: cfg, db: db, service: s, mux: http.NewServeMux()}
	s.Register(f.mux)
	id := operationID("manual")
	file := filepath.Join(dir, id+".zip")
	fixtureBackupArchive(t, file, "original archive")
	original := mustRead(t, file)
	metadata, err := archiveMetadata(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	s.verifyArchive = func(_ context.Context, src, _ string) (string, error) {
		if err := os.Remove(src); err != nil {
			t.Fatal(err)
		}
		return "verified", nil
	}
	response := f.call(t, "POST", route+"/import", original, 500)
	if !strings.Contains(response.Body.String(), "导入备份失败") {
		t.Fatal(response.Body.String())
	}
	restore := route + "/" + id + "/restore"
	confirm := []byte(`{"confirm":true}`)
	s.cfg.ArtifactsDir = cfg.WorkspaceDir
	if r := f.call(t, "POST", restore, confirm, 409); !strings.Contains(r.Body.String(), "backup_layout_incompatible") {
		t.Fatal(r.Body.String())
	}
	s.cfg.ArtifactsDir = cfg.ArtifactsDir
	path := filepath.Join(dir, "pending.json")
	stale := pendingBackup{ID: id, Kind: "restore", DB: cfg.DBPath, ArchiveIdentity: "different"}
	if err := writeLocalJSON(path, stale); err != nil {
		t.Fatal(err)
	}
	if r := f.call(t, "POST", restore, confirm, 409); !strings.Contains(r.Body.String(), "backup_contents_changed") {
		t.Fatal(r.Body.String())
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	s.verifyArchive = func(context.Context, string, string) (string, error) { return metadata.identity, nil }
	s.verifySchema = func(context.Context, string, string) error { return os.Mkdir(path, 0700) }
	if r := f.call(t, "POST", restore, confirm, 500); !strings.Contains(r.Body.String(), "登记恢复操作失败") {
		t.Fatal(r.Body.String())
	}
	if string(mustRead(t, file)) != string(original) {
		t.Fatal("original damaged")
	}
}

func TestUnitBackupWriterRejectsUnavailableSourcesAtTheStorageBoundary(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	fail := func(string, func() error) error { t.Fatal("unexpected snapshot"); return nil }
	if _, err := makeBackup(t.Context(), cfg, backupDir(cfg), "manual", fail); err == nil {
		t.Fatal("missing destination accepted")
	}
	cfg.ArtifactsDir = cfg.WorkspaceDir
	if _, err := makeBackup(t.Context(), cfg, cfg.Home, "manual", fail); err == nil {
		t.Fatal("overlapping backup roots accepted")
	}
	writer := archiveWriter{zip: zip.NewWriter(io.Discard), seen: map[string]bool{}}
	defer writer.zip.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := writer.addTree(ctx, archiveRoot{"workspace", cfg.Home}); !errors.Is(err, context.Canceled) {
		t.Fatalf("walk did not honor cancellation: %v", err)
	}
	if err := writer.addTree(t.Context(), archiveRoot{"workspace", cfg.Home + "\x00"}); err == nil {
		t.Fatal("invalid source accepted")
	}
	if err := writer.add(t.Context(), cfg.Home, "missing", "simo.db"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing image accepted: %v", err)
	}
	if err := writer.add(t.Context(), cfg.Home, ".", "workspace/control\x01.txt"); err == nil {
		t.Fatal("nonportable path accepted")
	}
	if err := writer.add(t.Context(), cfg.Home, ".", "workspace/dir"); err == nil {
		t.Fatal("directory archived as a file")
	}
}
