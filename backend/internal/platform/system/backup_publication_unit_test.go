package system

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnitBackupPublicationRejectsChangedIdentityAndBlockedOutput(t *testing.T) {
	dir := t.TempDir()
	id := operationID("manual")
	temp := filepath.Join(dir, ".private.zip")
	out := filepath.Join(dir, id+".zip")
	fixtureBackupArchive(t, temp, "verified database")
	info, err := os.Stat(temp)
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := archiveMetadataAt(temp, id)
	if err != nil {
		t.Fatal(err)
	}
	if published, err := publishBackup(temp, dir, id, info, "other"); err == nil || published.Available || !strings.Contains(err.Error(), "校验后") {
		t.Fatal(published, err)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("published an unverified archive: %v", err)
	}
	if err := os.Mkdir(out, 0700); err != nil {
		t.Fatal(err)
	}
	if published, err := publishBackup(temp, dir, id, info, metadata.identity); err == nil || published.Available {
		t.Fatal(published, err)
	}
	if _, err := archiveMetadata(dir, id); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("output directory counted as an archive: %v", err)
	}
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	published, err := publishBackup(temp, dir, id, info, metadata.identity)
	if err != nil || published != metadata {
		t.Fatal(published, metadata, err)
	}
	if current, err := os.Stat(out); err != nil || !os.SameFile(info, current) {
		t.Fatal("published an unrelated file", err)
	}
}

func TestUnitBackupVerificationRejectsIncompatibleAndAmbiguousInventories(t *testing.T) {
	for _, tc := range []struct {
		label  string
		format int
		names  []string
		cause  string
	}{
		{"unknown version", backupFormat + 1, []string{"simo.db"}, "备份格式或清单不兼容"},
		{"conflicting directories", backupFormat, []string{"simo.db", "workspace/Reports/a", "workspace/reports/b"}, "路径"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "input.zip")
			f, err := os.Create(src)
			if err != nil {
				t.Fatal(err)
			}
			arch := zip.NewWriter(f)
			manifest := backupManifest{Format: tc.format, CreatedAt: 1000}
			for _, name := range tc.names {
				if _, err := arch.Create(name); err != nil {
					t.Fatal(err)
				}
				manifest.Files = append(manifest.Files, backupFile{Path: name, SHA256: strings.Repeat("0", 64)})
			}
			header, err := arch.Create("manifest.json")
			if err != nil {
				t.Fatal(err)
			}
			if err := json.NewEncoder(header).Encode(manifest); err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(arch.Close(), f.Close()); err != nil {
				t.Fatal(err)
			}
			dest := t.TempDir()
			if digest, err := verifyBackup(t.Context(), src, dest); err == nil || digest != "" || !strings.Contains(err.Error(), tc.cause) {
				t.Fatal(digest, err)
			}
			if files, err := os.ReadDir(dest); err != nil || len(files) != 0 {
				t.Fatal(files, err)
			}
		})
	}
}
