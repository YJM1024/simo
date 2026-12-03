package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
)

// Snapshot captures a consistent standalone SQLite image while writes clear
// the same serialization boundary as ordinary transactions. The consumer can
// capture associated files before writers resume.
func (d *DB) Snapshot(ctx context.Context, target string, withImage func() error) error {
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	if err := vacuumSnapshot(ctx, d.db, target); err != nil {
		return err
	}
	return withImage()
}

// SnapshotLocked captures an existing database that the caller has exclusively
// locked with OpenAfterLock. SQLite includes any committed WAL records.
func SnapshotLocked(ctx context.Context, source, target string) error {
	return snapshotLockedWithConnector(ctx, source, target, sql.Open)
}

func snapshotLockedWithConnector(ctx context.Context, source, target string, connect func(string, string) (*sql.DB, error)) error {
	db, err := connect("sqlite", databaseURI(source)+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	return vacuumSnapshot(ctx, db, target)
}

func vacuumSnapshot(ctx context.Context, db *sql.DB, target string) error {
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", target); err != nil {
		return fmt.Errorf("生成 SQLite 快照失败: %w", err)
	}
	return nil
}

// VerifySnapshot checks the full SQLite image before it can be staged.
func VerifySnapshot(ctx context.Context, path string) error {
	return verifySnapshotWithConnector(ctx, path, sql.Open)
}

func verifySnapshotWithConnector(ctx context.Context, path string, connect func(string, string) (*sql.DB, error)) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	db, err := connect("sqlite", databaseURI(abs)+"?mode=ro&immutable=1")
	if err != nil {
		return err
	}
	defer db.Close()
	var integrity string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return errors.New("SQLite 快照完整性检查失败")
	}
	var platform int
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(version),0) FROM schema_migrations WHERE module='__platform__'").Scan(&platform); err != nil {
		return err
	}
	if platform != 1 {
		return errors.New("备份的 SQLite 平台版本不兼容")
	}
	return nil
}

// VerifyCompatibleSnapshot rejects an image that contains a newer schema than
// the currently running service supports for any installed module.
func VerifyCompatibleSnapshot(ctx context.Context, snapshot, current string) error {
	return verifyCompatibleSnapshotWithConnector(ctx, snapshot, current, sql.Open)
}

func verifyCompatibleSnapshotWithConnector(ctx context.Context, snapshot, current string, connect func(string, string) (*sql.DB, error)) error {
	if snapshot == current {
		return errors.New("恢复镜像必须独立于当前数据库")
	}
	reference, err := connect("sqlite", databaseURI(current)+"?mode=ro")
	if err != nil {
		return err
	}
	defer reference.Close()
	image, err := connect("sqlite", databaseURI(snapshot)+"?mode=ro&immutable=1")
	if err != nil {
		return err
	}
	defer image.Close()
	rows, err := image.QueryContext(ctx, "SELECT module, MAX(version) FROM schema_migrations GROUP BY module")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var namespace string
		var archived, installed int
		if err := rows.Scan(&namespace, &archived); err != nil {
			return err
		}
		err := reference.QueryRowContext(ctx, "SELECT COALESCE(MAX(version),0) FROM schema_migrations WHERE module=?", namespace).Scan(&installed)
		if err != nil {
			return err
		}
		if installed != 0 && archived > installed {
			return fmt.Errorf("备份的 %s schema 版本比当前程序更新", namespace)
		}
	}
	return rows.Err()
}
