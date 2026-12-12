package system

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"simo/internal/core/eventlog"
	"simo/internal/platform/config"
	"simo/internal/platform/httpserver"
)

var backupID = regexp.MustCompile(`^(manual|rollback|import)-[0-9a-f]{24}$`)

type pendingBackup struct {
	ID              string   `json:"id"`
	Kind            string   `json:"kind"`
	DB              string   `json:"database,omitempty"`
	Roots           []string `json:"roots,omitempty"`
	ArchiveIdentity string   `json:"archiveIdentity,omitempty"`
}

type recoveryResult struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
	Attempt string `json:"attempt,omitempty"`
}

func (s *Service) registerBackups(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/system/backups", httpserver.RequireOperator(s.listBackups))
	mux.HandleFunc("POST /api/system/backups", httpserver.RequireOperator(s.createBackup))
	mux.HandleFunc("POST /api/system/backups/import", httpserver.RequireOperator(s.importBackup))
	mux.HandleFunc("GET /api/system/backups/{id}/download", httpserver.RequireOperator(s.downloadBackup))
	mux.HandleFunc("POST /api/system/backups/{id}/{operation}", httpserver.RequireOperator(s.stageBackup))
	mux.HandleFunc("DELETE /api/system/backups/pending", httpserver.RequireOperator(s.cancelBackup))
}

func backupDir(cfg config.Config) string { return filepath.Join(cfg.Home, "backups") }

func ensureBackupDir(cfg config.Config) (string, error) {
	dir := backupDir(cfg)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("备份目录必须是普通目录")
	}
	return dir, nil
}

func backupRoots(cfg config.Config) []archiveRoot {
	return []archiveRoot{{"workspace", cfg.WorkspaceDir}, {"artifacts", cfg.ArtifactsDir}, {"skills", filepath.Join(cfg.Home, "skills")}}
}

func checkBackupLayout(cfg config.Config) error {
	_, err := backupLayout(cfg)
	return err
}

type backupStorageError struct {
	message string
	cause   error
}

func (err *backupStorageError) Error() string { return err.message }
func (err *backupStorageError) Unwrap() error { return err.cause }

func backupLayoutPath(path string) (string, error) {
	resolved, err := resolvedBackupPath(path)
	if err != nil {
		return "", &backupStorageError{message: "无法检查备份数据目录，请检查目录设置和访问权限", cause: err}
	}
	return resolved, nil
}

func backupLayout(cfg config.Config) ([]string, error) {
	database, err := backupLayoutPath(cfg.DBPath)
	if err != nil {
		return nil, err
	}
	databaseDir, err := backupLayoutPath(filepath.Dir(cfg.DBPath))
	if err != nil {
		return nil, err
	}
	lease := filepath.Join(databaseDir, filepath.Base(cfg.DBPath)+".lock")
	home, err := backupLayoutPath(cfg.Home)
	if err != nil {
		return nil, err
	}
	storage, err := backupLayoutPath(backupDir(cfg))
	if err != nil {
		return nil, err
	}
	roots := make([]string, 0, len(backupRoots(cfg)))
	for _, root := range backupRoots(cfg) {
		dir, err := backupLayoutPath(root.path)
		if err != nil {
			return nil, err
		}
		if backupContainsPath(dir, database) || backupContainsPath(dir, lease) {
			return nil, errors.New("数据库必须位于工作区、产物和技能目录之外，才能安全备份与恢复")
		}
		if backupContainsPath(dir, home) || backupPathsOverlap(dir, storage) {
			return nil, errors.New("工作区、产物和技能目录不能包含配置目录或与备份目录重叠")
		}
		for _, previous := range roots {
			if backupPathsOverlap(dir, previous) {
				return nil, errors.New("工作区、产物和技能目录必须彼此独立")
			}
		}
		roots = append(roots, dir)
	}
	return roots, nil
}

// Resolve the parent so the database lease and each recovery target are bound
// to the same physical directory, even before a target has been created.
func resolvedBackupPath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := resolveExistingBackupPath(absolute)
	if !errors.Is(err, os.ErrNotExist) {
		return resolved, err
	}
	parent := filepath.Dir(absolute)
	if parent == absolute {
		return "", err
	}
	resolved, err = resolvedBackupPath(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, filepath.Base(absolute)), nil
}

func backupContainsPath(root, target string) bool {
	relative, err := filepath.Rel(root, target)
	if err == nil && filepath.IsLocal(relative) {
		return true
	}
	// On a case-insensitive volume, different names can identify the same
	// directory even when filepath.Rel treats them as unrelated.
	rootInfo, err := os.Stat(root)
	if err != nil {
		return false
	}
	for parent := target; ; parent = filepath.Dir(parent) {
		info, err := os.Stat(parent)
		if err == nil && os.SameFile(rootInfo, info) {
			return true
		}
		if filepath.Dir(parent) == parent {
			return false
		}
	}
}

func backupPathsOverlap(first, second string) bool {
	return backupContainsPath(first, second) || backupContainsPath(second, first)
}

func operationID(kind string) string {
	var seed [12]byte
	rand.Read(seed[:])
	return kind + "-" + hex.EncodeToString(seed[:])
}

func readLocalJSON[T any](file string) (*T, error) {
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func writeLocalJSON(file string, state any) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return config.WritePrivateFile(file, raw)
}

func archiveMetadata(dir, id string) (backupSummary, error) {
	if !backupID.MatchString(id) {
		return backupSummary{}, os.ErrNotExist
	}
	return archiveMetadataAt(filepath.Join(dir, id+".zip"), id)
}

func archiveMetadataAt(file, id string) (backupSummary, error) {
	info, err := os.Lstat(file)
	if err != nil {
		return backupSummary{}, err
	}
	if !info.Mode().IsRegular() {
		return backupSummary{}, os.ErrNotExist
	}
	archive, err := zip.OpenReader(file)
	if err != nil {
		return backupSummary{}, err
	}
	defer archive.Close()
	manifest, err := readBackupManifest(archive)
	if err != nil {
		return backupSummary{}, err
	}
	kind, _, _ := strings.Cut(id, "-")
	return backupSummary{ID: id, Kind: kind, CreatedAt: manifest.CreatedAt, Size: info.Size(), Available: true, identity: manifest.identity}, nil
}

// Inspect the completed file while it is still private. Only publish the same
// file that was written or verified; an error must not create a visible ZIP.
func publishBackup(file, directory, id string, original os.FileInfo, identity string) (backupSummary, error) {
	metadata, err := archiveMetadataAt(file, id)
	if err != nil {
		return backupSummary{}, err
	}
	current, err := os.Lstat(file)
	if err != nil {
		return backupSummary{}, err
	}
	if original == nil || !os.SameFile(original, current) || original.Size() != current.Size() ||
		!original.ModTime().Equal(current.ModTime()) || (identity != "" && identity != metadata.identity) {
		return backupSummary{}, errors.New("备份文件在校验后发生变化，请重试")
	}
	if err := os.Rename(file, filepath.Join(directory, id+".zip")); err != nil {
		return backupSummary{}, err
	}
	return metadata, nil
}

func makeBackup(ctx context.Context, cfg config.Config, directory, kind string, snapshot func(string, func() error) error) (backupSummary, error) {
	if err := checkBackupLayout(cfg); err != nil {
		return backupSummary{}, err
	}
	temp, err := os.MkdirTemp(directory, ".build-")
	if err != nil {
		return backupSummary{}, &backupStorageError{message: "无法准备备份暂存目录，请检查备份目录和访问权限", cause: err}
	}
	defer os.RemoveAll(temp)
	id := operationID(kind)
	image, file := filepath.Join(temp, "image.db"), filepath.Join(temp, "backup.zip")
	var original os.FileInfo
	err = snapshot(image, func() error {
		if _, err := writeBackup(ctx, file, image, backupRoots(cfg)); err != nil {
			return err
		}
		info, err := os.Lstat(file)
		original = info
		return err
	})
	if err != nil {
		return backupSummary{}, err
	}
	return publishBackup(file, directory, id, original, "")
}

func (s *Service) listBackups(w http.ResponseWriter, _ *http.Request) {
	dir, err := ensureBackupDir(s.cfg)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "无法访问备份目录")
		return
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取备份清单失败")
		return
	}
	backups := make([]backupSummary, 0)
	for _, file := range files {
		id, found := strings.CutSuffix(file.Name(), ".zip")
		if !found || !backupID.MatchString(id) {
			continue
		}
		summary, err := archiveMetadata(dir, id)
		if err != nil {
			// Damaged archives stay visible for user diagnosis and safe rejection.
			kind, _, _ := strings.Cut(id, "-")
			summary = backupSummary{ID: id, Kind: kind, Reason: "备份损坏或不可读取"}
		}
		backups = append(backups, summary)
	}
	sort.Slice(backups, func(i, j int) bool {
		if backups[i].CreatedAt == backups[j].CreatedAt {
			return backups[i].ID > backups[j].ID
		}
		return backups[i].CreatedAt > backups[j].CreatedAt
	})
	pending, pendingErr := readLocalJSON[pendingBackup](filepath.Join(dir, "pending.json"))
	last, resultErr := readLocalJSON[recoveryResult](filepath.Join(dir, "last-result.json"))
	if errors.Join(pendingErr, resultErr) != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取恢复状态失败")
		return
	}
	if pending != nil {
		pending = &pendingBackup{ID: pending.ID, Kind: pending.Kind}
	}
	if last != nil {
		last.Attempt = ""
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "backups": backups, "pending": pending, "lastResult": last})
}

func (s *Service) createBackup(w http.ResponseWriter, r *http.Request) {
	if !s.mu.TryLock() {
		httpserver.WriteErrorCode(w, http.StatusConflict, "backup_busy", "另一个维护操作正在进行")
		return
	}
	defer s.mu.Unlock()
	dir, err := ensureBackupDir(s.cfg)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "无法访问备份目录")
		return
	}
	backup, err := makeBackup(r.Context(), s.cfg, dir, "manual", func(image string, consume func() error) error {
		if s.backupSnapshot == nil {
			return errors.New("数据库快照存储不可用")
		}
		return s.backupSnapshot(r.Context(), image, consume)
	})
	if err != nil {
		httpserver.WriteErrorCode(w, http.StatusInternalServerError, "backup_failed", "生成备份失败: "+err.Error())
		return
	}
	s.record(r.Context(), eventlog.TypeBackupCreated, map[string]any{"decision": "created", "action": "backup.create"})
	httpserver.WriteJSON(w, http.StatusCreated, map[string]any{"ok": true, "backup": backup})
}

func (s *Service) importBackup(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength > maxBackupBytes+maxManifest {
		httpserver.WriteError(w, http.StatusRequestEntityTooLarge, "备份超过数据容量上限")
		return
	}
	if !s.mu.TryLock() {
		httpserver.WriteErrorCode(w, http.StatusConflict, "backup_busy", "另一个维护操作正在进行")
		return
	}
	defer s.mu.Unlock()
	dir, err := ensureBackupDir(s.cfg)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "无法访问备份目录")
		return
	}
	temp, err := os.MkdirTemp(dir, ".import-")
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "无法准备备份导入目录")
		return
	}
	defer os.RemoveAll(temp)
	filename := filepath.Join(temp, "archive.zip")
	out, err := os.OpenFile(filename, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "无法暂存备份")
		return
	}
	size, copyErr := io.Copy(out, contextReader{r.Context(), http.MaxBytesReader(w, r.Body, maxBackupBytes+maxManifest)})
	syncErr, closeErr := out.Sync(), out.Close()
	if httpserver.IsBodyTooLarge(copyErr) {
		httpserver.WriteError(w, http.StatusRequestEntityTooLarge, "备份超过数据容量上限")
		return
	}
	if errors.Join(copyErr, syncErr, closeErr) != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "保存上传备份失败")
		return
	}
	if size == 0 {
		httpserver.WriteErrorCode(w, http.StatusBadRequest, "invalid_backup", "备份为空")
		return
	}
	original, err := os.Lstat(filename)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "无法读取暂存备份")
		return
	}
	identity, err := s.verifyArchive(r.Context(), filename, filepath.Join(temp, "verify"))
	if err != nil {
		httpserver.WriteErrorCode(w, http.StatusBadRequest, "invalid_backup", "备份校验失败: "+err.Error())
		return
	}
	backup, err := publishBackup(filename, dir, operationID("import"), original, identity)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "导入备份失败，请检查暂存文件并重试")
		return
	}
	s.record(r.Context(), eventlog.TypeBackupCreated, map[string]any{"decision": "created", "action": "backup.import"})
	httpserver.WriteJSON(w, http.StatusCreated, map[string]any{"ok": true, "backup": backup})
}

func (s *Service) downloadBackup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !backupID.MatchString(id) {
		httpserver.WriteError(w, http.StatusNotFound, "备份不存在")
		return
	}
	dir, err := ensureBackupDir(s.cfg)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "无法访问备份目录")
		return
	}
	file := filepath.Join(dir, id+".zip")
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() {
		httpserver.WriteError(w, http.StatusNotFound, "备份不存在")
		return
	}
	body, err := os.Open(file)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "打开备份失败")
		return
	}
	defer body.Close()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", id+".zip"))
	http.ServeContent(w, r, id+".zip", info.ModTime(), body)
}

func (s *Service) stageBackup(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeJSON(r, &input); err != nil || !input.Confirm {
		httpserver.WriteErrorCode(w, http.StatusBadRequest, "confirmation_required", "恢复和回滚需要明确确认")
		return
	}
	operation, id := r.PathValue("operation"), r.PathValue("id")
	if (operation != "restore" && operation != "rollback") || !backupID.MatchString(id) {
		httpserver.WriteError(w, http.StatusNotFound, "备份或操作不存在")
		return
	}
	if (operation == "rollback") != strings.HasPrefix(id, "rollback-") {
		httpserver.WriteError(w, http.StatusBadRequest, "该备份不能用于此操作")
		return
	}
	if !s.mu.TryLock() {
		httpserver.WriteErrorCode(w, http.StatusConflict, "backup_busy", "另一个维护操作正在进行")
		return
	}
	defer s.mu.Unlock()
	dir, err := ensureBackupDir(s.cfg)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "无法访问备份目录")
		return
	}
	archive, err := archiveMetadata(dir, id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			httpserver.WriteError(w, http.StatusNotFound, "备份不存在")
			return
		}
		httpserver.WriteErrorCode(w, http.StatusBadRequest, "invalid_backup", "备份格式不正确")
		return
	}
	file := filepath.Join(dir, "pending.json")
	current, err := readLocalJSON[pendingBackup](file)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "读取恢复状态失败")
		return
	}
	if current != nil && (current.ID != id || current.Kind != operation) {
		httpserver.WriteErrorCode(w, http.StatusConflict, "recovery_pending", "已有待执行的恢复操作")
		return
	}
	if current != nil && current.DB != s.db.Path() {
		httpserver.WriteErrorCode(w, http.StatusConflict, "backup_layout_incompatible", "待恢复操作属于其他数据库")
		return
	}
	roots, err := backupLayout(s.cfg)
	if err != nil {
		httpserver.WriteErrorCode(w, http.StatusConflict, "backup_layout_incompatible", err.Error())
		return
	}
	if current != nil && len(current.Roots) != 0 && !slices.Equal(current.Roots, roots) {
		httpserver.WriteErrorCode(w, http.StatusConflict, "backup_layout_incompatible", "工作区、产物或技能目录已变化，请取消后重新确认恢复")
		return
	}
	if current != nil && current.ArchiveIdentity != "" && current.ArchiveIdentity != archive.identity {
		httpserver.WriteErrorCode(w, http.StatusConflict, "backup_contents_changed", "备份内容已变化，请取消后重新确认恢复")
		return
	}
	if current == nil {
		temp, err := os.MkdirTemp(dir, ".verify-")
		if err != nil {
			httpserver.WriteError(w, http.StatusInternalServerError, "无法准备校验目录")
			return
		}
		defer os.RemoveAll(temp)
		identity, err := s.verifyArchive(r.Context(), filepath.Join(dir, id+".zip"), temp)
		if err != nil {
			httpserver.WriteErrorCode(w, http.StatusBadRequest, "invalid_backup", "备份校验失败: "+err.Error())
			return
		}
		if identity != archive.identity {
			httpserver.WriteErrorCode(w, http.StatusConflict, "backup_contents_changed", "备份内容已变化，请重新确认恢复")
			return
		}
		if err := s.verifySchema(r.Context(), filepath.Join(temp, "simo.db"), s.db.Path()); err != nil {
			httpserver.WriteErrorCode(w, http.StatusConflict, "backup_schema_incompatible", err.Error())
			return
		}
		current = &pendingBackup{ID: id, Kind: operation, DB: s.db.Path(), Roots: roots, ArchiveIdentity: identity}
		if err := writeLocalJSON(file, current); err != nil {
			httpserver.WriteError(w, http.StatusInternalServerError, "登记恢复操作失败")
			return
		}
		s.record(r.Context(), eventlog.TypeBackupStaged, map[string]any{"decision": "staged", "action": "backup." + operation})
	}
	presentation := pendingBackup{ID: current.ID, Kind: current.Kind}
	httpserver.WriteJSON(w, http.StatusAccepted, map[string]any{"ok": true, "pending": presentation, "restartRequired": true})
}

func (s *Service) cancelBackup(w http.ResponseWriter, r *http.Request) {
	if !s.mu.TryLock() {
		httpserver.WriteErrorCode(w, http.StatusConflict, "backup_busy", "另一个维护操作正在进行")
		return
	}
	defer s.mu.Unlock()
	dir, err := ensureBackupDir(s.cfg)
	if err != nil {
		httpserver.WriteError(w, http.StatusInternalServerError, "无法访问备份目录")
		return
	}
	if err := os.Remove(filepath.Join(dir, "pending.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		httpserver.WriteError(w, http.StatusInternalServerError, "取消恢复操作失败")
		return
	}
	s.record(r.Context(), eventlog.TypeBackupStaged, map[string]any{"decision": "deny", "action": "backup.cancel"})
	now := time.Now
	if s.now != nil {
		now = s.now
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "cancelled": true, "at": now().UnixMilli()})
}
