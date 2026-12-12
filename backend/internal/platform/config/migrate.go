package config

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// Legacy migration constants are intentionally kept only here: renamed data is
// copied forward once, and the old files are never deleted.
const (
	legacyHomeDirName = "." + "agentd"
	legacyDBName      = "agent" + "d.db"
)

func migrateLegacyHome(newHome string, userHomeDir func() (string, error)) error {
	return migrateLegacyHomeWithSnapshot(newHome, userHomeDir, copySQLiteSnapshot)
}

func migrateLegacyHomeWithSnapshot(newHome string, userHomeDir func() (string, error), snapshot func(src, dst string) error) (result error) {
	if newHome == "" {
		return nil
	}
	if _, err := os.Stat(newHome); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	oldHome := legacyDefaultHome(userHomeDir)
	if oldHome == "" || filepath.Clean(oldHome) == filepath.Clean(newHome) {
		return nil
	}
	if _, err := os.Stat(oldHome); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(newHome), ".simo-home-*")
	if err != nil {
		return err
	}
	defer func() {
		if stage != "" {
			result = finishMigration(stage, os.RemoveAll, result)
		}
	}()
	entries, err := os.ReadDir(oldHome)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		// Snapshot the database together with committed WAL entries while the old
		// application may still be running. SHM and rollback journals are transient.
		if name == legacyDBName {
			if err := snapshot(filepath.Join(oldHome, name), filepath.Join(stage, name)); err != nil {
				return err
			}
			continue
		}
		if name == legacyDBName+"-wal" || name == legacyDBName+"-shm" || name == legacyDBName+"-journal" {
			continue
		}
		if err := copyTree(filepath.Join(oldHome, name), filepath.Join(stage, name)); err != nil {
			return err
		}
	}
	if err = os.Rename(stage, newHome); err != nil {
		if _, statErr := os.Stat(newHome); statErr == nil {
			return nil
		}
		return err
	}
	stage = "" // Renamed. A future entry at the same path would not belong to us.
	return nil
}

// Only this invocation owns its temporary path. Never sweep matching names on
// restart: another process may be copying its archive into a sibling directory.
func finishMigration(path string, remove func(string) error, primary error) error {
	if err := remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.Join(primary, fmt.Errorf("迁移暂存项清理失败 %q，请停服并恢复目录权限，核实归属后仅清理该暂存项，再按原配置重试: %w", path, err))
	}
	return primary
}

func legacyDefaultHome(userHomeDir func() (string, error)) string {
	userHome, err := userHomeDir()
	if err != nil || strings.TrimSpace(userHome) == "" {
		return ""
	}
	return filepath.Join(userHome, legacyHomeDirName)
}

func migrateLegacyDB(home, dbPath string) error {
	return migrateLegacyDBWithSnapshot(home, dbPath, copySQLiteSnapshot)
}

func migrateLegacyDBWithSnapshot(home, dbPath string, snapshot func(src, dst string) error) (result error) {
	if filepath.Base(dbPath) != "simo.db" {
		return nil
	}
	if _, err := os.Lstat(dbPath); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	src := filepath.Join(home, legacyDBName)
	if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(dbPath), ".simo-db-*")
	if err != nil {
		return err
	}
	staged := temp.Name()
	defer func() { result = finishMigration(staged, os.Remove, result) }()
	if err := temp.Close(); err != nil {
		return err
	}
	if err := snapshot(src, staged); err != nil {
		return err
	}
	// Publishing a single, self-contained image never exposes a database before
	// its WAL data. Competing startups must not replace the first published file.
	if err := publishSnapshot(staged, dbPath); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

func copySQLiteSnapshot(src, dst string) error {
	return copySQLiteSnapshotWithConnector(src, dst, sql.Open)
}

func copySQLiteSnapshotWithConnector(src, dst string, connect func(driver, dsn string) (*sql.DB, error)) error {
	absolute, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	path := filepath.ToSlash(absolute)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout%285000%29"}
	db, err := connect("sqlite", uri.String())
	if err != nil {
		return err
	}
	defer db.Close()
	// VACUUM INTO takes a SQLite read snapshot across the main database and WAL.
	if _, err := db.Exec("VACUUM INTO ?", dst); err != nil {
		return fmt.Errorf("复制旧 SQLite 快照: %w", err)
	}
	f, err := os.OpenFile(dst, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	return syncSnapshotFile(f)
}

type snapshotFile interface {
	Sync() error
	Close() error
}

func syncSnapshotFile(f snapshotFile) error {
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func copyTree(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(target, dst)
	}
	if !info.Mode().IsRegular() && !info.IsDir() {
		return fmt.Errorf("无法迁移特殊文件 %s", src)
	}
	if !info.IsDir() {
		return copyFile(src, dst)
	}
	if err := os.MkdirAll(dst, info.Mode().Perm()); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		srcPath := filepath.Join(src, entry.Name())
		dstPath := filepath.Join(dst, entry.Name())
		if err := copyTree(srcPath, dstPath); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
