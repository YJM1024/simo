package system

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"

	"simo/internal/platform/sqlite"
)

func TestUnitP8VerifiedArchiveReturnsIdentityOnlyForAUsableSnapshot(t *testing.T) {
	cfg := unitRecoveryConfig(t)
	db, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	folder := t.TempDir()
	image := filepath.Join(folder, "database.snapshot")
	if err := db.Snapshot(t.Context(), image, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(folder, "confirmed.zip")
	if _, err := writeBackup(t.Context(), archive, image, nil); err != nil {
		t.Fatal(err)
	}
	zipped, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer zipped.Close()
	manifest, err := zipped.Open("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(manifest)
	manifest.Close()
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(raw)
	if identity, err := verifyBackup(t.Context(), archive, t.TempDir()); err != nil || identity != hex.EncodeToString(want[:]) {
		t.Fatalf("verified archive identity = %q (%v), want verified manifest SHA-256 %x", identity, err, want)
	}
	invalid := filepath.Join(folder, "damaged.snapshot")
	if err := os.WriteFile(invalid, []byte("not a SQLite database"), 0600); err != nil {
		t.Fatal(err)
	}
	damaged := filepath.Join(folder, "damaged.zip")
	if _, err := writeBackup(t.Context(), damaged, invalid, nil); err != nil {
		t.Fatal(err)
	}
	if identity, err := verifyBackup(t.Context(), damaged, t.TempDir()); err == nil || identity != "" {
		t.Fatalf("valid ZIP checksums approved unusable SQLite bytes: %q (%v)", identity, err)
	}
}
