package system

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"simo/internal/core/eventlog"
	"simo/internal/platform/config"
	"simo/internal/platform/sqlite"
)

type Recovery struct {
	cfg            config.Config
	result         *recoveryResult
	active         *activeRecovery
	verifyArchive  func(context.Context, string, string) (string, error)
	verifySchema   func(context.Context, string, string) error
	snapshotLocked func(context.Context, string, string) error
}

func NewRecovery(cfg config.Config) *Recovery {
	return &Recovery{cfg: cfg, verifyArchive: verifyBackup, verifySchema: sqlite.VerifyCompatibleSnapshot, snapshotLocked: sqlite.SnapshotLocked}
}

type activeRecovery struct {
	dir     string
	items   []restoreItem
	journal *recoveryJournal
}

type recoveryJournal struct {
	Pending   pendingBackup `json:"pending"`
	Token     string        `json:"token"`
	Committed bool          `json:"committed"`
	Existing  []bool        `json:"existing"`
}

type restoreItem struct {
	target string
	entry  string
}

// Apply completes recovery with the database lease held in offline clients.
func (r *Recovery) Apply(ctx context.Context, dbPath string) error {
	if err := r.Prepare(ctx, dbPath); err != nil {
		return err
	}
	return r.Commit()
}

// Prepare installs a candidate before SQLite opens it. The caller decides
// whether to keep the candidate after running normal startup migrations.
func (r *Recovery) Prepare(ctx context.Context, dbPath string) error {
	dir := backupDir(r.cfg)
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("备份目录必须是普通目录")
	}
	journalPath := filepath.Join(dir, "recovery.json")
	journal, err := readLocalJSON[recoveryJournal](journalPath)
	if err != nil {
		return err
	}
	items := r.restoreItems(dbPath)
	if journal != nil {
		if !backupID.MatchString(journal.Token) || len(journal.Existing) != len(items) || journal.Pending.DB != dbPath {
			return errors.New("恢复日志与当前数据目录不匹配")
		}
		if err := r.matchLayout(journal.Pending.Roots); err != nil {
			return err
		}
		if !journal.Committed {
			if err := rollbackSwaps(items, journal); err != nil {
				return err
			}
			return r.finish(dir, journal, items, errors.New("上次恢复中断，已保留原数据"))
		}
		return r.finish(dir, journal, items, nil)
	}
	pending, err := readLocalJSON[pendingBackup](filepath.Join(dir, "pending.json"))
	if err != nil || pending == nil {
		return err
	}
	if pending.DB != dbPath {
		return errors.New("待恢复操作属于其他数据库")
	}
	if pending.Kind != "restore" && pending.Kind != "rollback" {
		return errors.New("待恢复操作的类型无效")
	}
	journal = &recoveryJournal{Pending: *pending, Token: operationID("manual")}
	if err := r.prepare(ctx, dir, dbPath, items, journal); err != nil {
		return r.finish(dir, journal, items, err)
	}
	if err := writeLocalJSON(journalPath, journal); err != nil {
		cleanupErr := cleanupSwaps(items, journal)
		return errors.Join(err, cleanupErr)
	}
	if err := swapData(items, journal); err != nil {
		if rollbackErr := rollbackSwaps(items, journal); rollbackErr != nil {
			return errors.Join(err, rollbackErr)
		}
		return r.finish(dir, journal, items, err)
	}
	r.active = &activeRecovery{dir: dir, items: items, journal: journal}
	return nil
}

// Commit records that the application could initialize successfully with the candidate.
func (r *Recovery) Commit() error {
	current := r.active
	if current == nil {
		return nil
	}
	committed := *current.journal
	committed.Committed = true
	if err := writeLocalJSON(filepath.Join(current.dir, "recovery.json"), committed); err != nil {
		return err
	}
	r.active = nil
	return r.finish(current.dir, &committed, current.items, nil)
}

// RollbackUncommitted runs after the candidate connection closes but before the
// original lock releases. Interrupted startup is safe to retry on next boot.
func (r *Recovery) RollbackUncommitted() error {
	current := r.active
	if current == nil {
		return nil
	}
	if err := rollbackSwaps(current.items, current.journal); err != nil {
		return err
	}
	r.active = nil
	return r.finish(current.dir, current.journal, current.items, errors.New("恢复后的服务未能启动，已保留原数据"))
}

func (r *Recovery) restoreItems(dbPath string) []restoreItem {
	items := []restoreItem{{dbPath, "simo.db"}, {dbPath + "-wal", ""}, {dbPath + "-shm", ""}, {dbPath + "-journal", ""}}
	for _, root := range backupRoots(r.cfg) {
		items = append(items, restoreItem{root.path, root.name})
	}
	return items
}

func (r *Recovery) prepare(ctx context.Context, dir, dbPath string, items []restoreItem, journal *recoveryJournal) error {
	if err := r.matchLayout(journal.Pending.Roots); err != nil {
		return err
	}
	id := journal.Pending.ID
	if _, err := archiveMetadata(dir, id); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("备份文件不存在")
		}
		return err
	}
	temp, err := os.MkdirTemp(dir, ".apply-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	identity, err := r.verifyArchive(ctx, filepath.Join(dir, id+".zip"), temp)
	if err != nil {
		return err
	}
	if journal.Pending.ArchiveIdentity != "" && journal.Pending.ArchiveIdentity != identity {
		return errors.New("备份内容自确认以来已变化，已保留原数据")
	}
	for _, item := range items {
		info, err := os.Lstat(item.target)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil && !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("恢复目标不是普通文件或目录: %s", item.target)
		}
		journal.Existing = append(journal.Existing, err == nil)
		if item.entry == "" {
			continue
		}
		stage := item.privatePath(journal.Token, "new")
		source := filepath.Join(temp, item.entry)
		if item.entry != "simo.db" {
			if err := os.MkdirAll(source, 0o700); err != nil {
				return err
			}
			if err := os.Mkdir(stage, 0o700); err != nil {
				return err
			}
			if err := os.CopyFS(stage, os.DirFS(source)); err != nil {
				return err
			}
		} else if err := copySnapshot(ctx, source, stage); err != nil {
			return err
		}
	}
	if journal.Existing[0] {
		if err := r.verifySchema(ctx, filepath.Join(temp, "simo.db"), dbPath); err != nil {
			return err
		}
		_, err := makeBackup(ctx, r.cfg, dir, "rollback", func(image string, consume func() error) error {
			if err := r.snapshotLocked(ctx, dbPath, image); err != nil {
				return err
			}
			return consume()
		})
		return err
	}
	return nil
}

func (r *Recovery) matchLayout(expected []string) error {
	current, err := backupLayout(r.cfg)
	if err != nil {
		return err
	}
	if len(expected) != 0 && !slices.Equal(expected, current) {
		return errors.New("工作区、产物或技能目录自确认恢复以来已变化")
	}
	return nil
}

func copySnapshot(ctx context.Context, from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, contextReader{ctx, in})
	return errors.Join(copyErr, out.Sync(), out.Close())
}

func (item restoreItem) privatePath(token, suffix string) string {
	name := "." + filepath.Base(item.target) + ".simo-" + token + "-" + suffix
	return filepath.Join(filepath.Dir(item.target), name)
}

func swapData(items []restoreItem, journal *recoveryJournal) error {
	for i, item := range items {
		if journal.Existing[i] {
			if err := os.Rename(item.target, item.privatePath(journal.Token, "old")); err != nil {
				return err
			}
		}
		if item.entry != "" {
			if err := os.Rename(item.privatePath(journal.Token, "new"), item.target); err != nil {
				return err
			}
		}
	}
	return nil
}

func rollbackSwaps(items []restoreItem, journal *recoveryJournal) error {
	var result error
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		old := item.privatePath(journal.Token, "old")
		info, err := os.Lstat(old)
		if err == nil {
			removeErr := os.RemoveAll(item.target)
			if removeErr == nil {
				removeErr = os.Rename(old, item.target)
			}
			result = errors.Join(result, removeErr)
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, err)
			continue
		}
		if !journal.Existing[i] && item.entry == "" {
			// SQLite may have created candidate sidecars after the swap.
			result = errors.Join(result, os.RemoveAll(item.target))
			continue
		}
		if info == nil && !journal.Existing[i] {
			// Without a prior object, a consumed stage means the new object was installed.
			stage := item.privatePath(journal.Token, "new")
			if _, err := os.Lstat(stage); errors.Is(err, os.ErrNotExist) {
				result = errors.Join(result, os.RemoveAll(item.target))
			} else if err != nil {
				result = errors.Join(result, err)
			}
		}
	}
	return result
}

func cleanupSwaps(items []restoreItem, journal *recoveryJournal) error {
	var result error
	for _, item := range items {
		result = errors.Join(result, os.RemoveAll(item.privatePath(journal.Token, "old")), os.RemoveAll(item.privatePath(journal.Token, "new")))
	}
	return result
}

func (r *Recovery) finish(dir string, journal *recoveryJournal, items []restoreItem, applyErr error) error {
	result := recoveryResult{ID: journal.Pending.ID, Kind: journal.Pending.Kind, Success: applyErr == nil, Attempt: journal.Token}
	if applyErr != nil {
		result.Error = applyErr.Error()
	}
	if err := writeLocalJSON(filepath.Join(dir, "last-result.json"), result); err != nil {
		return err
	}
	if err := cleanupSwaps(items, journal); err != nil {
		return err
	}
	for _, name := range []string{"pending.json", "recovery.json"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	r.result = &result
	return nil
}

func (r *Recovery) Record(ctx context.Context, events *eventlog.Logger) error {
	result := r.result
	if result == nil && r.cfg.Home != "" {
		var err error
		result, err = readLocalJSON[recoveryResult](filepath.Join(backupDir(r.cfg), "last-result.json"))
		if err != nil {
			return err
		}
		if result != nil && !backupID.MatchString(result.Attempt) {
			return nil
		}
	}
	if result == nil {
		return nil
	}
	decision := "applied"
	if !result.Success {
		decision = "failed"
	}
	payload := map[string]any{"decision": decision, "action": "backup." + result.Kind}
	if result.Attempt == "" {
		_, err := events.Append(ctx, eventlog.TypeBackupApplied, payload)
		return err
	}
	payload["attempt"] = result.Attempt
	alreadyRecorded := errors.New("恢复审计已存在")
	_, err := events.AppendWith(ctx, []eventlog.Entry{{Type: eventlog.TypeBackupApplied, Payload: payload}}, func(tx *sql.Tx) error {
		var exists bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM events WHERE type=? AND json_valid(payload)
			AND json_extract(payload,'$.attempt')=?)`, eventlog.TypeBackupApplied, result.Attempt).Scan(&exists)
		if err == nil && exists {
			return alreadyRecorded
		}
		return err
	})
	if errors.Is(err, alreadyRecorded) {
		return nil
	}
	return err
}
