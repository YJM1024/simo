//go:build windows

package config

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func assertWindowsFileBytes(t *testing.T, path string, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("file content = %q, want %q", got, want)
	}
}

func exerciseWindowsFilePublication(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	from := filepath.Join(dir, "staged.json")
	dst := filepath.Join(dir, "published.json")
	if err := os.WriteFile(from, []byte("new durable setting"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := publishSnapshot(from, dst); err != nil {
		t.Fatalf("publish initial snapshot: %v", err)
	}
	assertWindowsFileBytes(t, dst, "new durable setting")
	if err := os.WriteFile(from, []byte("must not replace"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := publishSnapshot(from, dst); err == nil {
		t.Fatal("publishing an existing snapshot unexpectedly replaced it")
	}
	assertWindowsFileBytes(t, dst, "new durable setting")

	if err := os.WriteFile(from, []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := replaceFile(from, dst); err != nil {
		t.Fatalf("replace existing setting: %v", err)
	}
	assertWindowsFileBytes(t, dst, "replacement")
}

func TestUnitWindowsFilePublicationPreservesReplaceAndNoReplaceSemantics(t *testing.T) {
	exerciseWindowsFilePublication(t)
}

func TestUnitWindowsFilePublicationRejectsNulPaths(t *testing.T) {
	if err := publishSnapshot("bad\x00source", "target"); err == nil {
		t.Fatal("snapshot publisher accepted an invalid Windows source path")
	}
	if err := publishSnapshot("source", "bad\x00target"); err == nil {
		t.Fatal("snapshot publisher accepted an invalid Windows target path")
	}
	if err := replaceFile("bad\x00source", "target"); err == nil {
		t.Fatal("replacement accepted an invalid Windows source path")
	}
	if err := replaceFile("source", "bad\x00target"); err == nil {
		t.Fatal("replacement accepted an invalid Windows target path")
	}
}

func TestUnitWindowsLegacyHomeReadFailureLeavesSourceAndDestinationUntouched(t *testing.T) {
	base := t.TempDir()
	legacy := filepath.Join(base, legacyHomeDirName)
	if err := os.WriteFile(legacy, []byte("legacy path blocker"), 0o600); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(base, ".simo")
	err := migrateLegacyHomeWithSnapshot(destination, sol95UserHome(base), func(string, string) error {
		t.Fatal("snapshot started when the legacy home is not a directory")
		return nil
	})
	if err == nil {
		t.Fatal("migration accepted a regular file as the legacy home")
	}
	assertWindowsFileBytes(t, legacy, "legacy path blocker")
	if _, err := os.Lstat(destination); !os.IsNotExist(err) {
		t.Fatalf("failed migration published a destination: %v", err)
	}
	sol95NoMigrationStages(t, base)
}

func TestUnitWindowsLegacyHomePreservesAvailableFileSymlink(t *testing.T) {
	base := t.TempDir()
	legacy := filepath.Join(base, legacyHomeDirName)
	target := filepath.Join(legacy, "owner-note.txt")
	link := filepath.Join(legacy, "current-note.txt")
	sol95File(t, target, "owner note")
	if err := os.Symlink("owner-note.txt", link); err != nil {
		t.Skipf("file symlink creation is unavailable: %v", err)
	}
	destination := filepath.Join(base, ".simo")
	if err := migrateLegacyHomeWithSnapshot(destination, sol95UserHome(base), func(string, string) error {
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(filepath.Join(destination, "current-note.txt")); err != nil || got != "owner-note.txt" {
		t.Fatalf("migrated symbolic link = %q, %v", got, err)
	}
	assertWindowsFileBytes(t, filepath.Join(destination, "current-note.txt"), "owner note")
}

func TestIntegrationWindowsSettingsPublishCompleteReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), ModelSelectionFile)
	if err := SaveModelSelection(filepath.Dir(path), ModelSelection{Mode: ModelReal, Name: "provider/model-v2"}); err != nil {
		t.Fatal(err)
	}
	got, err := ReadModelSelection(filepath.Dir(path))
	if err != nil || got != (ModelSelection{Mode: ModelReal, Name: "provider/model-v2"}) {
		t.Fatalf("persisted model selection = %#v (%v)", got, err)
	}
	if err := SaveModelSelection(filepath.Dir(path), ModelSelection{Mode: ModelMock, Name: "mock:team"}); err != nil {
		t.Fatal(err)
	}
	got, err = ReadModelSelection(filepath.Dir(path))
	if err != nil || got != (ModelSelection{Mode: ModelMock, Name: "mock:team"}) {
		t.Fatalf("atomically replaced model selection = %#v (%v)", got, err)
	}
}

func TestIntegrationWindowsHomeMigrationPublishesACompleteSnapshotAndRetainsLegacyFiles(t *testing.T) {
	// HomeDir must derive the destination from the supplied user home and run
	// the legacy import. An inherited SIMO_HOME overrides that path and would
	// make this test pass without exercising startup migration at all.
	t.Setenv("SIMO_HOME", "")
	base := t.TempDir()
	legacy := filepath.Join(base, legacyHomeDirName)
	database := filepath.Join(legacy, legacyDBName)
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	oldDB, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	defer oldDB.Close()
	if _, err := oldDB.ExecContext(t.Context(), `PRAGMA journal_mode=WAL`); err != nil {
		t.Fatal(err)
	}
	if _, err := oldDB.ExecContext(t.Context(), `PRAGMA wal_autocheckpoint=0`); err != nil {
		t.Fatal(err)
	}
	if _, err := oldDB.ExecContext(t.Context(), `CREATE TABLE receipts(value TEXT); INSERT INTO receipts VALUES ('legacy database image')`); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(database + "-wal"); err != nil {
		t.Fatalf("fixture did not retain committed WAL data: %v", err)
	}
	sol95File(t, filepath.Join(legacy, "preferences.json"), "legacy preferences")
	home, err := homeDir(sol95UserHome(base))
	wantHome := filepath.Join(base, ".simo")
	if err != nil || home != wantHome {
		t.Fatalf("migrated home = %q (%v), want %q", home, err, wantHome)
	}
	assertSQLiteReceipt := func(path string) {
		t.Helper()
		migratedDB, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer migratedDB.Close()
		var receipt string
		if err := migratedDB.QueryRowContext(context.Background(), `SELECT value FROM receipts`).Scan(&receipt); err != nil || receipt != "legacy database image" {
			t.Fatalf("SQLite receipt at %s = %q (%v)", path, receipt, err)
		}
	}
	assertSQLiteReceipt(filepath.Join(home, legacyDBName))
	assertWindowsFileBytes(t, filepath.Join(home, "preferences.json"), "legacy preferences")
	if _, err := os.Lstat(filepath.Join(home, legacyDBName+"-wal")); !os.IsNotExist(err) {
		t.Fatalf("transient WAL file was copied separately: %v", err)
	}
	assertSQLiteReceipt(database)
}

func TestIntegrationWindowsStartupReportsAndRecoversFromReadOnlyArtifactsDirectory(t *testing.T) {
	base := t.TempDir()
	artifacts := filepath.Join(base, "artifacts")
	if err := os.MkdirAll(artifacts, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(artifacts, "operator-note.txt")
	if err := os.WriteFile(marker, []byte("keep this operator note"), 0o600); err != nil {
		t.Fatal(err)
	}
	username := os.Getenv("USERNAME")
	if username == "" {
		t.Fatal("Windows test runner has no USERNAME for scoped ACL fixture")
	}
	setDeny := exec.Command("icacls.exe", artifacts, "/deny", username+":(W)")
	if output, err := setDeny.CombinedOutput(); err != nil {
		t.Fatalf("apply isolated artifact write denial: %v: %s", err, output)
	}
	removeDeny := func() {
		t.Helper()
		if output, err := exec.Command("icacls.exe", artifacts, "/remove:d", username).CombinedOutput(); err != nil {
			t.Fatalf("restore isolated artifact ACL: %v: %s", err, output)
		}
	}
	t.Cleanup(removeDeny)
	t.Setenv("SIMO_HOME", base)
	t.Setenv("SIMO_CONFIG", "")
	args := []string{"-model", "mock", "-addr", "127.0.0.1:0"}
	if _, err := Parse(args); err == nil || !strings.Contains(err.Error(), "SIMO_HOME 不可写") {
		t.Fatalf("startup did not report the read-only artifacts directory: %v", err)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "keep this operator note" {
		t.Fatalf("failed startup altered existing operator data: %q (%v)", got, err)
	}
	removeDeny()
	if cfg, err := Parse(args); err != nil || cfg.Home != base || cfg.ArtifactsDir != artifacts {
		t.Fatalf("startup did not recover after fixing directory permissions: %#v (%v)", cfg, err)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "keep this operator note" {
		t.Fatalf("recovered startup altered existing operator data: %q (%v)", got, err)
	}
}

func TestIntegrationWindowsLegacyHomeRetryAfterBackupReaderReleasesFile(t *testing.T) {
	username := os.Getenv("USERNAME")
	if username == "" {
		t.Fatal("Windows test runner has no USERNAME for scoped ACL fixture")
	}
	for _, mode := range []string{"exclusive file reader", "unreadable nested directory"} {
		t.Run(mode, func(t *testing.T) {
			base := t.TempDir()
			legacy := filepath.Join(base, legacyHomeDirName)
			nested := filepath.Join(legacy, "workspace", "signed")
			if err := os.MkdirAll(nested, 0o700); err != nil {
				t.Fatal(err)
			}
			writeArchiveReceipt(t, filepath.Join(legacy, legacyDBName), "keep signed history")
			const payload = "backup software held this evidence during startup"
			evidence := filepath.Join(nested, "receipt.txt")
			if err := os.WriteFile(evidence, []byte(payload), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SIMO_HOME", "")
			locate := func() (string, error) { return base, nil }
			var release func()
			released := false
			releaseOnce := func() {
				if released {
					return
				}
				released = true
				if release != nil {
					release()
				}
			}
			blockedPath := evidence
			switch mode {
			case "exclusive file reader":
				name, err := windows.UTF16PtrFromString(evidence)
				if err != nil {
					t.Fatal(err)
				}
				handle, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
				if err != nil {
					t.Fatalf("open a real exclusive backup-reader handle: %v", err)
				}
				release = func() {
					if err := windows.CloseHandle(handle); err != nil {
						t.Errorf("close exclusive backup-reader handle: %v", err)
					}
				}
				t.Cleanup(releaseOnce)
			case "unreadable nested directory":
				blockedPath = filepath.Dir(evidence)
				release = func() {
					if output, err := exec.Command("icacls.exe", blockedPath, "/remove:d", username).CombinedOutput(); err != nil {
						t.Errorf("restore the exact legacy directory ACL: %v: %s", err, output)
					}
				}
				t.Cleanup(releaseOnce)
				denyRead := exec.Command("icacls.exe", blockedPath, "/deny", username+":(R)")
				if output, err := denyRead.CombinedOutput(); err != nil {
					t.Fatalf("deny backup-reader traversal of one legacy subdirectory: %v: %s", err, output)
				}
			}
			if mode == "exclusive file reader" {
				probe, err := os.Open(evidence)
				if err == nil {
					_ = probe.Close()
					t.Fatal("exclusive backup-reader handle still allowed a second read handle")
				}
			} else if _, err := os.ReadDir(blockedPath); err == nil {
				t.Fatal("temporary ACL did not block traversal of the nested directory")
			}

			if active, err := homeDir(locate); err == nil || active != "" ||
				!strings.Contains(err.Error(), "迁移旧数据目录失败") || !strings.Contains(err.Error(), blockedPath) {
				t.Fatalf("startup activated an incomplete backup copy: home=%q err=%v", active, err)
			}
			if _, err := os.Lstat(filepath.Join(base, ".simo")); !os.IsNotExist(err) {
				t.Fatalf("failed migration published an incomplete home: %v", err)
			}
			if stages, err := filepath.Glob(filepath.Join(base, ".simo-home-*")); err != nil || len(stages) != 0 {
				t.Fatalf("failed migration left staging homes: %v / %v", stages, err)
			}
			releaseOnce()
			if source, err := os.ReadFile(evidence); err != nil || string(source) != payload {
				t.Fatalf("blocked import altered the only original receipt: %q / %v", source, err)
			}
			if active, err := homeDir(locate); err != nil || active != filepath.Join(base, ".simo") {
				t.Fatalf("home migration did not recover after the backup read was released: %q / %v", active, err)
			}
			t.Setenv("SIMO_HOME", filepath.Join(base, ".simo"))
			cfg, err := Parse([]string{"-model", "mock", "-addr", "127.0.0.1:0"})
			if err != nil {
				t.Fatal(err)
			}
			copied := filepath.Join(cfg.WorkspaceDir, "signed", "receipt.txt")
			if imported, err := os.ReadFile(copied); err != nil || string(imported) != payload {
				t.Fatalf("recovered startup did not import the original document: %q / %v", imported, err)
			}
			checkArchiveReceipt(t, cfg.DBPath, "keep signed history")
		})
	}
}
