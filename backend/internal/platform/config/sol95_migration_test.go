package config

import (
	"database/sql"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func sol95UserHome(path string) func() (string, error) {
	return func() (string, error) { return path, nil }
}

func sol95File(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o640); err != nil {
		t.Fatal(err)
	}
}

func sol95Contents(t *testing.T, path, want string) {
	t.Helper()
	if data, err := os.ReadFile(path); err != nil || string(data) != want {
		t.Fatalf("%s = %q, %v, want %q", path, data, err, want)
	}
}

func sol95Absent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s should be absent, got %v", path, err)
	}
}

func sol95NoMigrationStages(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".simo-home-") || strings.HasPrefix(entry.Name(), ".simo-db-") {
			t.Errorf("unpublished migration stage left at %s", filepath.Join(root, entry.Name()))
		}
	}
}

func TestUnitLegacyHomePublishesSnapshotAndUserFilesOnlyAfterTheCopyCompletes(t *testing.T) {
	for _, stage := range []string{"published", "snapshot failed", "copy failed after snapshot", "another startup published first"} {
		t.Run(stage, func(t *testing.T) {
			base := t.TempDir()
			old := filepath.Join(base, legacyHomeDirName)
			want := filepath.Join(base, ".simo")
			data := filepath.Join(old, legacyDBName)
			sol95File(t, data, "legacy file")
			sol95File(t, filepath.Join(old, legacyDBName+"-wal"), "committed records")
			sol95File(t, filepath.Join(old, legacyDBName+"-shm"), "transient")
			sol95File(t, filepath.Join(old, legacyDBName+"-journal"), "transient")
			sol95File(t, filepath.Join(old, "notes", "monthly.txt"), "owner-note")
			if runtime.GOOS != "windows" {
				if err := os.Symlink("monthly.txt", filepath.Join(old, "notes", "current.txt")); err != nil {
					t.Fatal(err)
				}
			}
			fault := errors.New("snapshot unavailable")
			calls := 0
			err := migrateLegacyHomeWithSnapshot(want, sol95UserHome(base), func(src, dst string) error {
				calls++
				if src != data || filepath.Base(dst) != legacyDBName || !strings.HasPrefix(filepath.Base(filepath.Dir(dst)), ".simo-home-") {
					t.Fatalf("legacy snapshot source %s and stage %s", src, dst)
				}
				sol95Absent(t, want)
				sol95File(t, dst, "complete image")
				switch stage {
				case "snapshot failed":
					return fault
				case "copy failed after snapshot":
					// A file where the directory should go forces the next copy to stop.
					sol95File(t, filepath.Join(filepath.Dir(dst), "notes"), "blocking file")
				case "another startup published first":
					sol95File(t, filepath.Join(want, "owner-note"), "first publisher")
				}
				return nil
			})
			if calls != 1 {
				t.Fatalf("snapshot calls = %d", calls)
			}
			switch stage {
			case "snapshot failed":
				if !errors.Is(err, fault) {
					t.Errorf("snapshot error = %v", err)
				}
				sol95Absent(t, want)
			case "copy failed after snapshot":
				if err == nil {
					t.Error("later copy failure published an incomplete home")
				}
				sol95Absent(t, want)
			case "another startup published first":
				if err != nil {
					t.Fatal(err)
				}
				sol95Contents(t, filepath.Join(want, "owner-note"), "first publisher")
				sol95Absent(t, filepath.Join(want, legacyDBName))
			default:
				if err != nil {
					t.Fatal(err)
				}
				sol95Contents(t, filepath.Join(want, legacyDBName), "complete image")
				sol95Contents(t, filepath.Join(want, "notes", "monthly.txt"), "owner-note")
				if runtime.GOOS != "windows" {
					if link, err := os.Readlink(filepath.Join(want, "notes", "current.txt")); err != nil || link != "monthly.txt" {
						t.Fatalf("published symlink = %q, %v", link, err)
					}
				}
				for _, suffix := range []string{"-wal", "-shm", "-journal"} {
					sol95Absent(t, filepath.Join(want, legacyDBName+suffix))
				}
			}
			sol95Contents(t, data, "legacy file")
			sol95Contents(t, data+"-wal", "committed records")
			sol95NoMigrationStages(t, base)
		})
	}
}

func TestUnitLegacySQLiteSnapshotReadsCommittedWALIntoIndependentImage(t *testing.T) {
	root := filepath.Join(t.TempDir(), "研究 100%20 #")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, legacyDBName)
	destination := filepath.Join(t.TempDir(), "separate archive", "snapshot.db")
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := openLegacyFixture(t, source)
	defer legacy.Close()

	if err := copySQLiteSnapshot(source, destination); err != nil {
		t.Fatalf("real SQLite WAL snapshot failed for escaped Windows/macOS path: %v", err)
	}
	if count := notesCount(t, destination); count != 2 {
		t.Fatalf("snapshot omitted a committed WAL row: got %d rows", count)
	}
	if _, err := legacy.Exec(`INSERT INTO notes(n) VALUES('after snapshot')`); err != nil {
		t.Fatal(err)
	}
	if count := notesCount(t, destination); count != 2 {
		t.Fatalf("snapshot destination followed later writes to the source: %d rows", count)
	}
	var sourceCount int
	if err := legacy.QueryRow(`SELECT count(*) FROM notes`).Scan(&sourceCount); err != nil || sourceCount != 3 {
		t.Fatalf("snapshot mutated the legacy source: rows=%d error=%v", sourceCount, err)
	}
	if tmp, err := filepath.Glob(filepath.Join(filepath.Dir(destination), ".simo-db-*")); err != nil || len(tmp) != 0 {
		t.Fatalf("snapshot left migration stage files: %v / %v", tmp, err)
	}
}

func TestUnitConfigParseRejectsCorruptSavedStateBeforeOpeningServices(t *testing.T) {
	home := sol30ConfigEnv(t)
	modelPath := filepath.Join(home, ModelSelectionFile)
	sol95File(t, modelPath, `{"mode":"real","name":`)
	if cfg, err := Parse([]string{"-model=mock"}); err == nil || !strings.Contains(err.Error(), "读取本地模型设置失败") || cfg.Home != "" {
		t.Fatalf("startup accepted corrupt model selection: cfg=%+v err=%v", cfg, err)
	}
	if _, err := os.Stat(filepath.Join(home, "workspace")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("invalid persisted state created runtime directories: %v", err)
	}

	// The recoverable archive case keeps the corrupt source untouched and does
	// not publish a partial target before its SQLite image can be validated.
	if err := os.Remove(modelPath); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(home, legacyDBName)
	sol95File(t, legacy, "interrupted legacy SQLite image")
	if cfg, err := Parse([]string{"-model=mock"}); err == nil || !strings.Contains(err.Error(), "迁移旧数据库失败") || cfg.Home != "" {
		t.Fatalf("startup accepted an unreadable legacy database: cfg=%+v err=%v", cfg, err)
	}
	sol95Contents(t, legacy, "interrupted legacy SQLite image")
	sol95Absent(t, filepath.Join(home, "simo.db"))
	if _, err := os.Stat(filepath.Join(home, "workspace")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("failed migration created runtime directories: %v", err)
	}
}

func TestUnitLegacyDatabasePublishesOnceAndRemovesFailedTemporarySnapshot(t *testing.T) {
	for _, name := range []string{"first startup", "concurrent publisher", "snapshot failed", "cannot publish", "cannot prepare directory"} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			old := filepath.Join(home, legacyDBName)
			sol95File(t, old, "legacy")
			dst := filepath.Join(home, "store", "simo.db")
			fault := errors.New("incomplete image")
			calls := 0
			if name == "cannot prepare directory" {
				sol95File(t, filepath.Dir(dst), "blocked")
			}
			err := migrateLegacyDBWithSnapshot(home, dst, func(src, stage string) error {
				calls++
				if src != old || filepath.Dir(stage) != filepath.Dir(dst) || !strings.HasPrefix(filepath.Base(stage), ".simo-db-") {
					t.Fatalf("snapshot source = %s, stage = %s", src, stage)
				}
				sol95Absent(t, dst)
				sol95File(t, stage, "complete image")
				switch name {
				case "concurrent publisher":
					sol95File(t, dst, "first publisher")
				case "snapshot failed":
					return fault
				case "cannot publish":
					// The snapshot disappeared before publication.
					return os.Remove(stage)
				}
				return nil
			})
			switch name {
			case "cannot prepare directory":
				if err == nil || calls != 0 {
					t.Fatalf("blocked parent was used: %v, calls %d", err, calls)
				}
			default:
				if calls != 1 {
					t.Errorf("snapshot calls = %d", calls)
				}
				sol95NoMigrationStages(t, filepath.Dir(dst))
				switch name {
				case "snapshot failed":
					if !errors.Is(err, fault) {
						t.Errorf("snapshot failure = %v", err)
					}
					sol95Absent(t, dst)
				case "cannot publish":
					if !errors.Is(err, fs.ErrNotExist) {
						t.Errorf("publish returned %v", err)
					}
					sol95Absent(t, dst)
				default:
					if err != nil {
						t.Fatal(err)
					}
					want := "complete image"
					if name == "concurrent publisher" {
						want = "first publisher"
					}
					sol95Contents(t, dst, want)
					if err := migrateLegacyDBWithSnapshot(home, dst, func(string, string) error {
						t.Fatal("existing published database was copied again")
						return nil
					}); err != nil {
						t.Fatal(err)
					}
				}
			}
			sol95Contents(t, old, "legacy")
		})
	}
}

func TestUnitLegacyMigrationRejectsInvalidPathsAndInterruptedPublication(t *testing.T) {
	base := t.TempDir()
	called := false
	never := func(string, string) error {
		called = true
		return nil
	}

	// Embedded NUL is rejected by the operating system on both supported host
	// families and must not be mistaken for a missing location.
	badDestination := filepath.Join(base, "invalid\x00home")
	if err := migrateLegacyHomeWithSnapshot(badDestination, sol95UserHome(base), never); err == nil || errors.Is(err, fs.ErrNotExist) || called {
		t.Fatalf("invalid target inspection = %v; snapshot called=%v", err, called)
	}
	if err := migrateLegacyHomeWithSnapshot(filepath.Join(base, "new-home"), sol95UserHome(base+"\x00"), never); err == nil || errors.Is(err, fs.ErrNotExist) || called {
		t.Fatalf("invalid legacy-home inspection = %v; snapshot called=%v", err, called)
	}
	if err := migrateLegacyDBWithSnapshot(base, filepath.Join(base, "invalid\x00path", "simo.db"), never); err == nil || errors.Is(err, fs.ErrNotExist) || called {
		t.Fatalf("invalid database destination inspection = %v; snapshot called=%v", err, called)
	}
	if err := migrateLegacyDBWithSnapshot(base+"\x00", filepath.Join(base, "simo.db"), never); err == nil || errors.Is(err, fs.ErrNotExist) || called {
		t.Fatalf("invalid legacy database inspection = %v; snapshot called=%v", err, called)
	}

	oldHome := filepath.Join(base, legacyHomeDirName)
	legacyFile := filepath.Join(oldHome, legacyDBName)
	sol95File(t, legacyFile, "source remains intact")
	newHome := filepath.Join(base, ".simo")
	err := migrateLegacyHomeWithSnapshot(newHome, sol95UserHome(base), func(_, stagedDB string) error {
		// Simulate the source stage disappearing after its SQLite image was
		// produced but before the atomic directory rename.
		sol95File(t, stagedDB, "complete snapshot")
		return os.RemoveAll(filepath.Dir(stagedDB))
	})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lost stage was published or returned an unrelated error: %v", err)
	}
	sol95Absent(t, newHome)
	sol95Contents(t, legacyFile, "source remains intact")
	sol95NoMigrationStages(t, base)
}

func TestUnitLegacySnapshotUsesReadonlyURIAndSyncsOnlyAfterSuccessfulVacuum(t *testing.T) {
	for _, name := range []string{"complete", "connect failed", "vacuum failed", "missing image"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			src, dst := filepath.Join(root, "legacy 100% #01.db"), filepath.Join(root, "staged.db")
			fault := errors.New("snapshot unavailable")
			var db *sql.DB
			if name != "connect failed" {
				var mock sqlmock.Sqlmock
				var err error
				db, mock, err = sqlmock.New()
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					_ = db.Close()
					if err := mock.ExpectationsWereMet(); err != nil {
						t.Error(err)
					}
				})
				vacuum := mock.ExpectExec("VACUUM INTO .").WithArgs(dst)
				if name == "vacuum failed" {
					vacuum.WillReturnError(fault)
				} else {
					vacuum.WillReturnResult(sqlmock.NewResult(0, 0))
				}
				mock.ExpectClose()
			}
			if name == "complete" {
				sol95File(t, dst, "snapshot image")
			}
			err := copySQLiteSnapshotWithConnector(src, dst, func(driver, dsn string) (*sql.DB, error) {
				file, err := url.Parse(dsn)
				if err != nil || driver != "sqlite" || file.Scheme != "file" ||
					!strings.HasSuffix(file.Path, filepath.ToSlash(src)) ||
					file.Query().Get("mode") != "ro" || file.Query().Get("_pragma") != "busy_timeout(5000)" ||
					!strings.Contains(dsn, "%25") || !strings.Contains(dsn, "%23") {
					t.Fatalf("snapshot connection URI = %q, driver %q, parse error %v", dsn, driver, err)
				}
				if name == "connect failed" {
					return nil, fault
				}
				return db, nil
			})
			switch name {
			case "complete":
				if err != nil {
					t.Fatal(err)
				}
				sol95Contents(t, dst, "snapshot image")
			case "missing image":
				if !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("missing staged result = %v", err)
				}
			default:
				if !errors.Is(err, fault) {
					t.Fatalf("snapshot error = %v", err)
				}
				if name == "vacuum failed" && !strings.Contains(err.Error(), "复制旧 SQLite 快照") {
					t.Errorf("vacuum cause does not describe the failed phase: %v", err)
				}
			}
		})
	}
}

func TestUnitLegacyHomeAndDatabasePreflightNeverCopyMissingOrExistingLocations(t *testing.T) {
	base := t.TempDir()
	never := func(string, string) error {
		t.Fatal("unnecessary snapshot")
		return nil
	}
	for _, path := range []string{"", base, filepath.Join(base, ".simo"), filepath.Join(base, legacyHomeDirName)} {
		if err := migrateLegacyHomeWithSnapshot(path, sol95UserHome(base), never); err != nil {
			t.Fatalf("ignored home %s returned %v", path, err)
		}
	}
	if err := migrateLegacyDBWithSnapshot(base, filepath.Join(base, "simo.db"), never); err != nil {
		t.Fatalf("missing legacy database returned %v", err)
	}
	if got := legacyDefaultHome(sol95UserHome("")); got != "" {
		t.Fatalf("legacy home without user root = %q", got)
	}
	if err := migrateLegacyHomeWithSnapshot(filepath.Join(base, "another"), sol95UserHome(""), never); err != nil {
		t.Fatalf("migration without user root = %v", err)
	}
}

func TestUnitConfigDefaultsToUserHomeAndPublishesLegacyNonDatabaseFiles(t *testing.T) {
	base := t.TempDir()
	t.Setenv("SIMO_HOME", " ")
	old := filepath.Join(base, legacyHomeDirName, "notes", "monthly.txt")
	sol95File(t, old, "old data")
	home, err := homeDir(sol95UserHome(base))
	want := filepath.Join(base, ".simo")
	if err != nil || home != want {
		t.Fatalf("HomeDir = %q, %v", home, err)
	}
	sol95Contents(t, filepath.Join(want, "notes", "monthly.txt"), "old data")
	sol95Contents(t, old, "old data")
	sol95NoMigrationStages(t, base)
}

func TestUnitConfigHomeErrorsAndPreflightPreserveTheRequestedPath(t *testing.T) {
	t.Run("missing user home", func(t *testing.T) {
		t.Setenv("SIMO_HOME", "")
		missing := errors.New("user profile is unavailable")
		home, err := homeDir(func() (string, error) { return "", missing })
		if home != "" || !errors.Is(err, missing) || !strings.Contains(err.Error(), "无法定位用户目录") {
			t.Fatalf("HomeDir = %q, %v", home, err)
		}
	})
	t.Run("legacy directory cannot be read", func(t *testing.T) {
		base := t.TempDir()
		t.Setenv("SIMO_HOME", "")
		old := filepath.Join(base, legacyHomeDirName)
		sol95File(t, old, "not a legacy directory")
		got, err := homeDir(sol95UserHome(base))
		if got != "" || err == nil || !strings.Contains(err.Error(), "迁移旧数据目录失败") {
			t.Fatalf("HomeDir = %q, %v", got, err)
		}
		sol95Contents(t, old, "not a legacy directory")
		sol95Absent(t, filepath.Join(base, ".simo"))
		sol95NoMigrationStages(t, base)
	})
	t.Run("blank database flag", func(t *testing.T) {
		home := sol30ConfigEnv(t)
		got, err := Parse([]string{"-model", "mock", "-db", " "})
		if err != nil || got.DBPath != filepath.Join(home, "simo.db") {
			t.Fatalf("default database = %q, %v", got.DBPath, err)
		}
		sol95Absent(t, got.DBPath)
	})
	t.Run("workspace path is a file", func(t *testing.T) {
		home := sol30ConfigEnv(t)
		blocked := filepath.Join(home, "workspace")
		sol95File(t, blocked, "keep")
		got, err := Parse([]string{"-model", "mock", "-db", "work.db"})
		if got.Home != "" || err == nil || !strings.Contains(err.Error(), "创建目录") || !strings.Contains(err.Error(), blocked) {
			t.Fatalf("blocked workspace preflight = %+v, %v", got, err)
		}
		sol95Contents(t, blocked, "keep")
	})
	t.Run("probe parent missing", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "unavailable")
		if err := ensureWritable(path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("probe returned %v", err)
		}
		sol95Absent(t, path)
	})
}

func TestUnitLegacyFileTreeDoesNotCreatePartialDestinationWhenSourceOrParentIsInvalid(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "source.txt")
	dst := filepath.Join(root, "missing", "target.txt")
	if err := copyTree(src, dst); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing tree = %v", err)
	}
	if err := copyFile(src, dst); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file = %v", err)
	}
	sol95File(t, src, "keep source")
	if err := copyFile(src, dst); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing destination parent = %v", err)
	}
	sol95Absent(t, filepath.Dir(dst))
	sol95Contents(t, src, "keep source")
	if runtime.GOOS != "windows" {
		if err := copyTree(os.DevNull, filepath.Join(root, "device")); err == nil || !strings.Contains(err.Error(), "无法迁移特殊文件") {
			t.Errorf("non-regular file accepted: %v", err)
		}
		sol95Absent(t, filepath.Join(root, "device"))
	}
}

func TestUnitLegacyMigrationReportsUnavailableParentsAndLeavesSourcesIntact(t *testing.T) {
	base := t.TempDir()
	old := filepath.Join(base, legacyHomeDirName)
	data := filepath.Join(old, legacyDBName)
	sol95File(t, data, "old")
	if err := migrateLegacyHome(filepath.Join(base, "missing", "new"), sol95UserHome(base)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing new parent = %v", err)
	}
	sol95Contents(t, data, "old")
	sol95NoMigrationStages(t, base)
	if runtime.GOOS == "windows" {
		return
	}
	blocked := filepath.Join(base, "blocked")
	if err := os.Symlink("blocked", blocked); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyHome(blocked, sol95UserHome(base)); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("home path inspection failure = %v", err)
	}
	if err := migrateLegacyDB(base, filepath.Join(blocked, "simo.db")); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("database target inspection failure = %v", err)
	}
	home := sol30ConfigEnv(t)
	if err := os.Symlink(legacyDBName, filepath.Join(home, legacyDBName)); err != nil {
		t.Fatal(err)
	}
	got, err := Parse([]string{"-model", "mock"})
	if got.Home != "" || err == nil || !strings.Contains(err.Error(), "迁移旧数据库失败") {
		t.Fatalf("invalid legacy source = %+v, %v", got, err)
	}
	sol95Absent(t, filepath.Join(home, "simo.db"))
}

func TestUnitConfigRefusesUnwritablePreflightAndDoesNotStartLegacyCopy(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permission assertions require Unix file modes and a non-root user")
	}
	home := sol30ConfigEnv(t)
	blocked := filepath.Join(home, "workspace")
	if err := os.MkdirAll(blocked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(blocked, 0o700) })
	got, err := Parse([]string{"-model", "mock", "-db", "work.db"})
	if got.Home != "" || !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), "SIMO_HOME 不可写") ||
		!strings.Contains(err.Error(), blocked) {
		t.Fatalf("unwritable workspace = %+v, %v", got, err)
	}
	sol95File(t, filepath.Join(home, legacyDBName), "saved history")
	dst := filepath.Join(blocked, "simo.db")
	err = migrateLegacyDBWithSnapshot(home, dst, func(string, string) error {
		t.Fatal("legacy copy started without a writable stage")
		return nil
	})
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("failed snapshot stage = %v", err)
	}
	sol95Contents(t, filepath.Join(home, legacyDBName), "saved history")
	sol95Absent(t, dst)
	target := filepath.Join(blocked, "new-directory", "simo.db")
	if err := migrateLegacyDBWithSnapshot(home, target, func(string, string) error {
		t.Fatal("legacy copy started without a destination parent")
		return nil
	}); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("cannot create snapshot parent: %v", err)
	}
	sol95Absent(t, filepath.Dir(target))
}

func TestUnitLegacyHomeMigrationReportsUnreadableSourceAndCannotReplaceBrokenDestination(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("legacy path checks use Unix symbolic links")
	}
	base := t.TempDir()
	old := filepath.Join(base, legacyHomeDirName)
	target := filepath.Join(base, ".simo")
	if err := os.Symlink(legacyHomeDirName, old); err != nil {
		t.Fatal(err)
	}
	err := migrateLegacyHomeWithSnapshot(target, sol95UserHome(base), func(string, string) error {
		t.Fatal("unreadable legacy home attempted snapshot")
		return nil
	})
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("legacy source read error = %v", err)
	}
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	sol95File(t, filepath.Join(old, legacyDBName), "legacy")
	err = migrateLegacyHomeWithSnapshot(target, sol95UserHome(base), func(_, stage string) error {
		sol95File(t, stage, "complete")
		return os.Symlink("no-entry", target)
	})
	if err == nil {
		t.Fatal("publishing over a broken destination was accepted")
	}
	if link, err := os.Readlink(target); err != nil || link != "no-entry" {
		t.Fatalf("existing destination entry = %q, %v", link, err)
	}
	sol95NoMigrationStages(t, base)
}

func TestUnitLegacyFileCopyErrorsDoNotReadUnreadableDirectoryEntries(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "source"), filepath.Join(root, "output")
	if err := os.Mkdir(src, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(src, dst); err == nil {
		t.Fatal("copyFile read directory contents as regular bytes")
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		sol95File(t, filepath.Join(src, "private.txt"), "private")
		if err := os.Chmod(src, 0o000); err != nil {
			t.Fatal(err)
		}
		area := filepath.Join(root, "tree")
		t.Cleanup(func() { _ = os.Chmod(src, 0o700); _ = os.Chmod(area, 0o700) })
		if err := copyTree(src, area); !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("listing an unreadable source tree = %v", err)
		}
	}
	for _, candidate := range configCandidates("") {
		if candidate == "" {
			t.Fatal("empty config filename was considered")
		}
	}
}

func TestUnitLegacyTreePropagatesNestedCopyFailuresWithoutReplacingDirectories(t *testing.T) {
	base := t.TempDir()
	source, dst := filepath.Join(base, "source"), filepath.Join(base, "target")
	name := "owned.txt"
	sol95File(t, filepath.Join(source, name), "legacy bytes")
	sol95File(t, filepath.Join(dst, name, "untouched.txt"), "existing bytes")
	if err := copyTree(source, dst); err == nil {
		t.Fatal("nested copy reported success over a directory")
	}
	sol95Contents(t, filepath.Join(source, name), "legacy bytes")
	sol95Contents(t, filepath.Join(dst, name, "untouched.txt"), "existing bytes")
}

type sol95SnapshotFile struct {
	steps             []string
	syncErr, closeErr error
}

func (f *sol95SnapshotFile) Sync() error {
	f.steps = append(f.steps, "sync")
	return f.syncErr
}

func (f *sol95SnapshotFile) Close() error {
	f.steps = append(f.steps, "close")
	return f.closeErr
}

func TestUnitStagedSnapshotMustSyncAndCloseBeforePublication(t *testing.T) {
	syncErr := errors.New("snapshot could not be synced")
	closeErr := errors.New("snapshot could not be closed")
	for _, tc := range []struct {
		name                    string
		syncErr, closeErr, want error
	}{
		{"synced and closed", nil, nil, nil},
		{"sync failure has priority", syncErr, closeErr, syncErr},
		{"close failure after successful sync", nil, closeErr, closeErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := &sol95SnapshotFile{syncErr: tc.syncErr, closeErr: tc.closeErr}
			if err := syncSnapshotFile(file); !errors.Is(err, tc.want) || strings.Join(file.steps, ",") != "sync,close" {
				t.Fatalf("snapshot durability = %v, calls = %v, want error %v", err, file.steps, tc.want)
			}
		})
	}
}
